package client

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
)

type downloadAddressRefresh struct {
	task          *downloadTask
	target        *url.URL
	networks      []DownloadNetwork
	headers       http.Header
	originalState string
	oldETag       string
	oldCompleted  []bool
	size          int64
}

func (m *DownloadManager) startAddressRefresh(id string, target *url.URL, networks []DownloadNetwork, headers http.Header) (DownloadSnapshot, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return DownloadSnapshot{}, errors.New("download manager is closed")
	}
	if m.verificationActive {
		m.mu.Unlock()
		return DownloadSnapshot{}, errors.New("another download address is being verified; try again when it finishes")
	}
	task := m.tasks[id]
	if task == nil {
		m.mu.Unlock()
		return DownloadSnapshot{}, errors.New("download not found")
	}
	task.mu.Lock()
	if task.state != "paused" && task.state != "failed" {
		state := task.state
		task.mu.Unlock()
		m.mu.Unlock()
		return DownloadSnapshot{}, fmt.Errorf("download is %s; pause it before refreshing its address", state)
	}
	oldState := task.state
	previousURL := task.target
	name := task.name
	task.mu.Unlock()
	m.mu.Unlock()

	unlockCreation, err := m.creationLocks().lock(target.String(), name)
	if err != nil {
		return DownloadSnapshot{}, err
	}
	if matches := m.FindDuplicates(target.String(), name, id); len(matches) > 0 {
		unlockCreation()
		return DownloadSnapshot{}, &duplicateTransferConflict{matches: matches}
	}
	unlockCreation()

	m.mu.Lock()
	if m.closed || m.tasks[id] != task {
		m.mu.Unlock()
		return DownloadSnapshot{}, errors.New("download manager is closed or the download no longer exists")
	}
	if m.verificationActive {
		m.mu.Unlock()
		return DownloadSnapshot{}, errors.New("another download address is being verified; try again when it finishes")
	}
	task.mu.Lock()
	if task.state != oldState || task.target != previousURL {
		state := task.state
		task.mu.Unlock()
		m.mu.Unlock()
		return DownloadSnapshot{}, fmt.Errorf("download changed to %s while preparing the address update", state)
	}
	job := &downloadAddressRefresh{
		task:          task,
		target:        target,
		networks:      append([]DownloadNetwork(nil), networks...),
		headers:       headers.Clone(),
		originalState: oldState,
		oldETag:       task.etag,
		oldCompleted:  append([]bool(nil), task.completed...),
		size:          task.size,
	}
	ctx, cancel := context.WithCancel(context.Background())
	task.verificationCancel = cancel
	task.verificationDone.Store(0)
	task.verificationTotal.Store(completedBytesFor(task, task.completed))
	task.verificationStatus = "Checking updated address"
	task.restartedFromStart = false
	task.addressRefreshRequired = false
	task.state = "verifying"
	task.err = ""
	m.verificationActive = true
	m.wg.Add(1)
	task.mu.Unlock()
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		defer cancel()
		m.verifyAndResumeAddress(ctx, job)
	}()
	return task.snapshot(), nil
}

func completedBytesFor(task *downloadTask, completed []bool) int64 {
	var total int64
	for index, complete := range completed {
		if complete {
			total += task.chunkLength(int64(index))
		}
	}
	return total
}

func (m *DownloadManager) verifyAndResumeAddress(ctx context.Context, job *downloadAddressRefresh) {
	task := job.task
	defer func() {
		m.mu.Lock()
		task.mu.Lock()
		if task.verificationCancel != nil {
			task.verificationCancel = nil
		}
		if task.state == "verifying" {
			task.state = job.originalState
			task.err = "Address verification was cancelled; the original URL and saved progress were kept."
		}
		task.verificationStatus = ""
		task.verificationDone.Store(0)
		task.verificationTotal.Store(0)
		task.mu.Unlock()
		m.verificationActive = false
		m.mu.Unlock()
	}()

	probe, verificationNetwork, probeErr := probeAddressRefresh(ctx, job)
	rangeUnsupported := errors.Is(probeErr, errDownloadRangeUnsupported)
	if probeErr != nil && !rangeUnsupported {
		m.failAddressRefresh(job, fmt.Errorf("check refreshed address: %w", probeErr))
		return
	}
	if probe.size != job.size {
		m.failAddressRefresh(job, errors.New("the refreshed address reports a different file size; add it as a separate download"))
		return
	}

	verified := make([]bool, len(job.oldCompleted))
	copy(verified, job.oldCompleted)
	verifiedBytes := int64(0)
	for index, complete := range verified {
		if complete {
			verifiedBytes += task.chunkLength(int64(index))
		}
	}
	task.mu.Lock()
	task.verificationTotal.Store(verifiedBytes)
	task.verificationStatus = "Verifying existing data"
	task.mu.Unlock()

	preserveAll := strongETagMatches(job.oldETag, probe.etag)
	if preserveAll {
		task.verificationDone.Store(verifiedBytes)
	} else if !rangeUnsupported && !task.streaming {
		client, err := newBoundHTTPClient(verificationNetwork)
		if err != nil {
			m.failAddressRefresh(job, err)
			return
		}
		defer client.CloseIdleConnections()
		part, err := os.Open(task.partPath)
		if err != nil {
			m.failAddressRefresh(job, fmt.Errorf("open saved partial data for verification: %w", err))
			return
		}
		defer func() {
			if err := part.Close(); err != nil {
				log.Printf("[Downloads] close partial file after URL verification: %s", redactDiagnosticText(err.Error()))
			}
		}()
		for index, complete := range job.oldCompleted {
			if !complete {
				continue
			}
			length := task.chunkLength(int64(index))
			start := int64(index) * task.chunkSize
			end := start + length - 1
			localHash, err := hashLocalRange(part, start, length)
			if err != nil {
				m.failAddressRefresh(job, fmt.Errorf("hash saved data range %d-%d: %w", start, end, err))
				return
			}
			remoteHash, valid, err := hashRemoteRange(ctx, client, job.target, job.headers, start, end, job.size, probe.etag)
			if err != nil {
				m.failAddressRefresh(job, fmt.Errorf("verify updated data range %d-%d: %w", start, end, err))
				return
			}
			verified[index] = valid && localHash == remoteHash
			task.verificationDone.Add(length)
			if ctx.Err() != nil {
				return
			}
		}
	} else {
		for index := range verified {
			verified[index] = false
		}
		task.verificationDone.Store(verifiedBytes)
	}

	unlockCreation, err := m.creationLocks().lock(job.target.String(), task.name)
	if err != nil {
		m.failAddressRefresh(job, err)
		return
	}
	defer unlockCreation()
	if matches := m.FindDuplicates(job.target.String(), task.name, task.id); len(matches) > 0 {
		m.failAddressRefresh(job, &duplicateTransferConflict{matches: matches})
		return
	}

	task.mu.Lock()
	if task.state != "verifying" || ctx.Err() != nil {
		task.mu.Unlock()
		return
	}
	oldTarget, oldETag, oldModified := task.target, task.etag, task.modified
	oldHeaders := task.headers.Clone()
	oldCompleted := append([]bool(nil), task.completed...)
	oldDownloaded := task.downloaded.Load()
	task.target = job.target.String()
	task.etag = probe.etag
	task.modified = probe.lastModified
	task.headers = job.headers.Clone()
	task.completed = verified
	task.downloaded.Store(completedBytesFor(task, verified))
	task.err = ""
	task.mu.Unlock()

	task.progressMu.Lock()
	task.rangeProgress = make(map[int64]int64)
	task.progressMu.Unlock()
	if err := task.persistResumeState(); err != nil {
		task.mu.Lock()
		task.target, task.etag, task.modified = oldTarget, oldETag, oldModified
		task.headers = oldHeaders
		task.completed = oldCompleted
		task.downloaded.Store(oldDownloaded)
		task.mu.Unlock()
		m.failAddressRefresh(job, err)
		return
	}

	task.mu.Lock()
	if task.state == "verifying" {
		task.state = "paused"
		task.verificationStatus = ""
		task.verificationCancel = nil
	}
	task.mu.Unlock()
	snapshot, err := m.resumeWithNetworks(context.Background(), task.id, job.networks)
	if err != nil {
		task.mu.Lock()
		if task.err == "" {
			task.err = userFacingDownloadError(err)
		}
		task.mu.Unlock()
		return
	}
	snapshot.RestartedFromStart = completedBytesFor(task, verified) == 0
	task.mu.Lock()
	task.restartedFromStart = snapshot.RestartedFromStart
	task.mu.Unlock()
}

func probeAddressRefresh(ctx context.Context, job *downloadAddressRefresh) (downloadProbe, DownloadNetwork, error) {
	var fallback *downloadNetworkProbe
	var probeErrors []error
	for _, result := range probeDownloadNetworks(ctx, job.target, job.networks, job.headers) {
		if result.err == nil && result.probe.supportsRange {
			return result.probe, result.network, nil
		}
		if errors.Is(result.err, errDownloadRangeUnsupported) && fallback == nil {
			fallback = &result
			continue
		}
		if result.err != nil {
			probeErrors = append(probeErrors, fmt.Errorf("%s: %w", result.network.Name, result.err))
		}
	}
	if fallback != nil {
		return fallback.probe, fallback.network, errDownloadRangeUnsupported
	}
	if len(probeErrors) == 0 {
		return downloadProbe{}, DownloadNetwork{}, errors.New("no selected adapter supports a usable HTTP download response")
	}
	return downloadProbe{}, DownloadNetwork{}, errors.Join(probeErrors...)
}

func (m *DownloadManager) failAddressRefresh(job *downloadAddressRefresh, err error) {
	task := job.task
	task.mu.Lock()
	if task.state == "verifying" {
		task.state = job.originalState
		task.err = userFacingDownloadError(err)
		task.verificationStatus = ""
	}
	task.mu.Unlock()
}

func hashLocalRange(file *os.File, start, length int64) ([sha256.Size]byte, error) {
	var result [sha256.Size]byte
	hash := sha256.New()
	if _, err := io.CopyN(hash, io.NewSectionReader(file, start, length), length); err != nil {
		return result, err
	}
	copy(result[:], hash.Sum(nil))
	return result, nil
}

func hashRemoteRange(
	ctx context.Context,
	client *http.Client,
	target *url.URL,
	headers http.Header,
	start, end, size int64,
	probeETag string,
) ([sha256.Size]byte, bool, error) {
	var result [sha256.Size]byte
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return result, false, err
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	request.Header.Set("Accept-Encoding", "identity")
	setDownloadRequestHeaders(request, headers)
	response, err := doDownloadRequest(client, request)
	if err != nil {
		return result, false, err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Downloads] close remote range verification response: %s", redactDiagnosticText(err.Error()))
		}
	}()
	if response.StatusCode != http.StatusPartialContent {
		return result, false, nil
	}
	total, err := parseContentRange(response.Header.Get("Content-Range"), start, end)
	if err != nil || total != size {
		return result, false, nil
	}
	if probeETag != "" && response.Header.Get("ETag") != "" && response.Header.Get("ETag") != probeETag {
		return result, false, errors.New("server changed its ETag during chunk verification")
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, response.Body, end-start+1); err != nil {
		return result, false, err
	}
	copy(result[:], hash.Sum(nil))
	return result, true, nil
}
