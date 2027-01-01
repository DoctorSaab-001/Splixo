package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type downloadResumeRecord struct {
	Version                int               `json:"version"`
	ID                     string            `json:"id"`
	URL                    string            `json:"url"`
	Name                   string            `json:"name"`
	TargetPath             string            `json:"targetPath,omitempty"`
	Size                   int64             `json:"size"`
	AddedAt                time.Time         `json:"addedAt,omitempty"`
	ChunkSize              int64             `json:"chunkSize"`
	ETag                   string            `json:"etag,omitempty"`
	LastModified           string            `json:"lastModified,omitempty"`
	SHA256                 string            `json:"sha256,omitempty"`
	Completed              []bool            `json:"completed"`
	Headers                map[string]string `json:"headers,omitempty"`
	Streaming              bool              `json:"streaming,omitempty"`
	AutoRetry              bool              `json:"autoRetry,omitempty"`
	AddressRefreshRequired bool              `json:"addressRefreshRequired,omitempty"`
	RetryCount             int               `json:"retryCount,omitempty"`
	ReplaceID              string            `json:"replaceId,omitempty"`
	ReplaceTo              string            `json:"replaceTo,omitempty"`
	// History/persistence fields.
	State           string    `json:"state,omitempty"`
	Error           string    `json:"error,omitempty"`
	BytesDownloaded int64     `json:"bytesDownloaded,omitempty"`
	ErrorReason     string    `json:"errorReason,omitempty"`
	UpdatedAt       time.Time `json:"updatedAt,omitempty"`
}

func (m *DownloadManager) restore() error {
	entries, err := os.ReadDir(m.resumeDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list saved downloads: %w", err)
	}
	var restoreErrors []error
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		path := filepath.Join(m.resumeDir, entry.Name())
		var record downloadResumeRecord
		if err := readResumeState(path, &record); err != nil {
			restoreErrors = append(restoreErrors, fmt.Errorf("%s: %w", entry.Name(), err))
			continue
		}
		if err := m.restoreRecord(path, record); err != nil {
			restoreErrors = append(restoreErrors, fmt.Errorf("%s: %w", entry.Name(), err))
		}
	}
	return errors.Join(restoreErrors...)
}

func (m *DownloadManager) restoreRecord(path string, record downloadResumeRecord) error {
	if record.Version != 1 || !validDownloadID(record.ID) || filepath.Base(path) != record.ID+".json" {
		return errors.New("resume record has an invalid version or ID")
	}
	target, err := url.ParseRequestURI(record.URL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return errors.New("resume record has an invalid download URL")
	}
	name := sanitizeDownloadFilename(record.Name)
	if name != record.Name || record.Size < 0 || record.ChunkSize < 0 || record.ChunkSize > maxDownloadChunkSize {
		return errors.New("resume record has invalid file details")
	}
	finalPath := record.TargetPath
	if finalPath == "" {
		finalPath = filepath.Join(m.outputDir, name)
	}
	if !filepath.IsAbs(finalPath) {
		return errors.New("resume record has an invalid destination path")
	}
	finalPath = filepath.Clean(finalPath)
	if record.ReplaceID != "" && !validDownloadID(record.ReplaceID) {
		return errors.New("resume record has an invalid replacement ID")
	}
	if record.ReplaceTo != "" {
		if !filepath.IsAbs(record.ReplaceTo) ||
			filepath.Base(filepath.Clean(record.ReplaceTo)) != name ||
			filepath.Clean(record.ReplaceTo) == finalPath ||
			filepath.Clean(filepath.Dir(record.ReplaceTo)) != filepath.Clean(filepath.Dir(finalPath)) ||
			filepath.Base(finalPath) != ".splixo-"+record.ID+".replacement" ||
			record.ReplaceID == "" {
			return errors.New("resume record has an invalid replacement path")
		}
	} else if filepath.Base(finalPath) != name || record.ReplaceID != "" {
		return errors.New("resume record has an invalid destination path")
	}
	if record.RetryCount < 0 {
		return errors.New("resume record has an invalid retry count")
	}

	state := strings.TrimSpace(record.State)
	if state == "" {
		// Legacy record: infer state.
		if record.AutoRetry || record.AddressRefreshRequired {
			state = "failed"
		} else {
			state = "paused"
		}
	}

	// Completed/terminal history entries do not require a partial file.
	if state == "completed" {
		addedAt := record.AddedAt
		if addedAt.IsZero() {
			if info, statErr := os.Stat(path); statErr == nil {
				addedAt = info.ModTime()
			} else {
				addedAt = time.Now()
			}
		}
		taskCtx, cancel := context.WithCancel(context.Background())
		task := &downloadTask{
			id:                     record.ID,
			name:                   name,
			addedAt:                addedAt,
			state:                  "completed",
			size:                   record.Size,
			partPath:               finalPath + "." + record.ID + ".part",
			final:                  finalPath,
			target:                 target.String(),
			etag:                   record.ETag,
			modified:               record.LastModified,
			sha256:                 record.SHA256,
			resumePath:             path,
			ctx:                    taskCtx,
			cancel:                 cancel,
			streaming:              record.Streaming,
			replaceID:              record.ReplaceID,
			replaceTo:              record.ReplaceTo,
			autoRetry:              false,
			addressRefreshRequired: false,
			retryCount:             record.RetryCount,
			chunkSize:              record.ChunkSize,
			completed:              append([]bool(nil), record.Completed...),
			rangeProgress:          make(map[int64]int64),
			lastSample:             time.Now(),
		}
		if len(record.Headers) > 0 {
			task.headers = make(http.Header)
			for name, value := range record.Headers {
				task.headers.Set(name, value)
			}
		}
		// Completed means full size.
		if task.size > 0 {
			task.downloaded.Store(task.size)
		} else {
			task.downloaded.Store(task.completedBytes())
		}
		return m.registerRestoredTask(task, finalPath)
	}

	// For non-completed entries, try to open partial file. If missing, keep history as failed/paused.
	partPath := finalPath + "." + record.ID + ".part"
	part, err := os.OpenFile(partPath, os.O_RDWR, 0600)
	if err != nil {
		addedAt := record.AddedAt
		if addedAt.IsZero() {
			if info, statErr := os.Stat(path); statErr == nil {
				addedAt = info.ModTime()
			} else {
				addedAt = time.Now()
			}
		}
		taskCtx, cancel := context.WithCancel(context.Background())
		historyState := state
		if historyState == "downloading" || historyState == "resuming" || historyState == "cancelling" || historyState == "verifying" {
			historyState = "paused"
		}
		if historyState != "failed" && historyState != "paused" && historyState != "cancelled" {
			historyState = "failed"
		}
		task := &downloadTask{
			id:                     record.ID,
			name:                   name,
			addedAt:                addedAt,
			state:                  historyState,
			size:                   record.Size,
			err:                    record.Error,
			partPath:               partPath,
			final:                  finalPath,
			target:                 target.String(),
			etag:                   record.ETag,
			modified:               record.LastModified,
			sha256:                 record.SHA256,
			resumePath:             path,
			ctx:                    taskCtx,
			cancel:                 cancel,
			streaming:              record.Streaming,
			replaceID:              record.ReplaceID,
			replaceTo:              record.ReplaceTo,
			autoRetry:              false,
			addressRefreshRequired: record.AddressRefreshRequired,
			retryCount:             record.RetryCount,
			chunkSize:              record.ChunkSize,
			completed:              append([]bool(nil), record.Completed...),
			rangeProgress:          make(map[int64]int64),
			lastSample:             time.Now(),
		}
		if task.err == "" && historyState == "failed" {
			task.err = "Download data is missing from disk; history kept."
		}
		task.errorReason = record.ErrorReason
		if len(record.Headers) > 0 {
			task.headers = make(http.Header)
			for name, value := range record.Headers {
				task.headers.Set(name, value)
			}
		}
		if record.BytesDownloaded > 0 {
			task.downloaded.Store(record.BytesDownloaded)
		} else {
			task.downloaded.Store(task.completedBytes())
		}
		err := m.registerRestoredTask(task, finalPath)
		return err
	}
	info, err := part.Stat()
	if err != nil {
		_ = part.Close()
		return fmt.Errorf("inspect partial file: %w", err)
	}
	if record.Size > 0 && info.Size() != record.Size {
		_ = part.Close()
		return fmt.Errorf("partial file size is %d, expected %d", info.Size(), record.Size)
	}
	addedAt := record.AddedAt
	if addedAt.IsZero() {
		addedAt = info.ModTime()
	}

	// Validate chunk map only when we have a real ranged download.
	if record.Size > 0 && record.ChunkSize > 0 {
		chunkCount := (record.Size + record.ChunkSize - 1) / record.ChunkSize
		if chunkCount <= 0 || chunkCount > 16<<20 || int64(len(record.Completed)) != chunkCount {
			_ = part.Close()
			return errors.New("resume record has an invalid completed-chunk map")
		}
	}

	taskCtx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		id:                     record.ID,
		name:                   name,
		addedAt:                addedAt,
		state:                  "paused",
		size:                   record.Size,
		file:                   part,
		partPath:               partPath,
		final:                  finalPath,
		target:                 target.String(),
		etag:                   record.ETag,
		modified:               record.LastModified,
		sha256:                 record.SHA256,
		resumePath:             path,
		ctx:                    taskCtx,
		cancel:                 cancel,
		streaming:              record.Streaming,
		replaceID:              record.ReplaceID,
		replaceTo:              record.ReplaceTo,
		autoRetry:              record.AutoRetry,
		addressRefreshRequired: record.AddressRefreshRequired,
		retryCount:             record.RetryCount,
		chunkSize:              record.ChunkSize,
		completed:              append([]bool(nil), record.Completed...),
		rangeProgress:          make(map[int64]int64),
		lastSample:             time.Now(),
	}
	task.errorReason = record.ErrorReason
	// Never auto-prune failed/paused history; but keep auto-retry metadata.
	// On startup, mark interrupted active states as paused (not auto-resumed).
	switch state {
	case "failed":
		task.state = "failed"
		task.err = record.Error
		// Keep autoRetry flag only if it was set; actual auto-resume loop handles it.
	case "paused", "cancelled":
		task.state = "paused"
		task.err = record.Error
		task.autoRetry = false
	case "downloading", "resuming", "cancelling", "verifying":
		task.state = "paused"
		task.err = record.Error
		task.autoRetry = false
	default:
		task.state = "paused"
		task.err = record.Error
	}
	// Preserve explicit address-refresh-needed failures.
	if task.addressRefreshRequired {
		task.state = "failed"
		if task.err == "" {
			task.err = "The server rejected this address or its file changed. Enter a fresh URL to verify and resume."
		}
	}
	// If it was an auto-retry failure, keep it failed with autoRetry so retry loop can pick up.
	if record.AutoRetry && task.state == "failed" {
		task.autoRetry = true
		task.retryAfter = time.Now().Add(time.Second)
	}
	if len(record.Headers) > 0 {
		task.headers = make(http.Header)
		for name, value := range record.Headers {
			task.headers.Set(name, value)
		}
	}
	for index, complete := range task.completed {
		if complete {
			bytes := task.chunkLength(int64(index))
			task.downloaded.Add(bytes)
		}
	}
	return m.registerRestoredTask(task, finalPath)
}

func (m *DownloadManager) registerRestoredTask(task *downloadTask, finalPath string) error {
	err := withUniqueTransferCreate(
		m.creationLocks(),
		task.target,
		task.name,
		task.id,
		true,
		m.FindDuplicates,
		func() error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if _, exists := m.tasks[task.id]; exists {
				return errors.New("duplicate restored download ID")
			}
			if _, exists := m.reserved[finalPath]; exists {
				// Do not fail restore; keep history visible with unique path reservation skipped.
				// This can happen when same destination appears in stale records.
			} else {
				m.reserved[finalPath] = struct{}{}
			}
			m.tasks[task.id] = task
			return nil
		},
	)
	if err != nil {
		if task.file != nil {
			_ = task.file.Close()
			task.file = nil
		}
		task.cancel()
		return err
	}
	return nil
}

func validDownloadID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, value := range id {
		if (value < '0' || value > '9') && (value < 'a' || value > 'f') {
			return false
		}
	}
	return true
}

func (task *downloadTask) chunkLength(index int64) int64 {
	start := index * task.chunkSize
	if start >= task.size || task.chunkSize <= 0 {
		return 0
	}
	return min(task.chunkSize, task.size-start)
}

func (task *downloadTask) persistResumeState() error {
	task.checkpointMu.Lock()
	defer task.checkpointMu.Unlock()
	task.mu.Lock()
	// Do not sync/flush file handle here under no lock assumptions except we hold checkpointMu;
	// caller may hold file open. Sync is best-effort for durability.
	file := task.file
	headers := make(map[string]string)
	for _, name := range []string{"Cookie", "User-Agent", "Referer", "Authorization"} {
		if value := task.headers.Get(name); value != "" {
			headers[name] = value
		}
	}
	record := downloadResumeRecord{
		Version:                1,
		ID:                     task.id,
		URL:                    task.target,
		Name:                   task.name,
		TargetPath:             task.final,
		Size:                   task.size,
		AddedAt:                task.addedAt,
		ChunkSize:              task.chunkSize,
		ETag:                   task.etag,
		LastModified:           task.modified,
		SHA256:                 task.sha256,
		Completed:              append([]bool(nil), task.completed...),
		Headers:                headers,
		Streaming:              task.streaming,
		AutoRetry:              task.autoRetry,
		AddressRefreshRequired: task.addressRefreshRequired,
		RetryCount:             task.retryCount,
		ReplaceID:              task.replaceID,
		ReplaceTo:              task.replaceTo,
		State:                  task.state,
		Error:                  task.err,
		BytesDownloaded:        task.downloaded.Load(),
		ErrorReason:            task.errorReason,
		UpdatedAt:              time.Now(),
	}
	resumePath := task.resumePath
	task.mu.Unlock()

	if file != nil {
		if err := file.Sync(); err != nil {
			return fmt.Errorf("flush partial download: %w", err)
		}
	}
	if strings.TrimSpace(resumePath) == "" {
		return nil
	}
	if err := writeResumeState(resumePath, record); err != nil {
		return fmt.Errorf("save download checkpoint: %w", err)
	}
	next := task.completedBytesForState()
	if task.state != "completed" && next == 0 {
		// Preserve a history-only download that has a recorded byte count but
		// no completed chunks or partial file on disk. Overwriting it with 0
		// would lose bytesDownloaded/errorReason on the next restart.
		next = task.downloaded.Load()
	}
	task.downloaded.Store(next)
	return nil
}

func (task *downloadTask) completedBytesForState() int64 {
	task.mu.Lock()
	state := task.state
	size := task.size
	task.mu.Unlock()
	if state == "completed" && size > 0 {
		return size
	}
	if state == "completed" {
		return task.downloaded.Load()
	}
	return task.completedBytes()
}

func (task *downloadTask) completeChunk(index int64) error {
	task.checkpointMu.Lock()
	defer task.checkpointMu.Unlock()
	task.mu.Lock()
	file := task.file
	if index < 0 || index >= int64(len(task.completed)) {
		task.mu.Unlock()
		return fmt.Errorf("download range index %d is out of bounds", index)
	}
	task.completed[index] = true
	headers := make(map[string]string)
	for _, name := range []string{"Cookie", "User-Agent", "Referer", "Authorization"} {
		if value := task.headers.Get(name); value != "" {
			headers[name] = value
		}
	}
	record := downloadResumeRecord{
		Version:                1,
		ID:                     task.id,
		URL:                    task.target,
		Name:                   task.name,
		TargetPath:             task.final,
		Size:                   task.size,
		AddedAt:                task.addedAt,
		ChunkSize:              task.chunkSize,
		ETag:                   task.etag,
		LastModified:           task.modified,
		SHA256:                 task.sha256,
		Completed:              append([]bool(nil), task.completed...),
		Headers:                headers,
		Streaming:              task.streaming,
		AutoRetry:              task.autoRetry,
		AddressRefreshRequired: task.addressRefreshRequired,
		RetryCount:             task.retryCount,
		ReplaceID:              task.replaceID,
		ReplaceTo:              task.replaceTo,
		State:                  task.state,
		Error:                  task.err,
		BytesDownloaded:        task.downloaded.Load(),
		ErrorReason:            task.errorReason,
		UpdatedAt:              time.Now(),
	}
	resumePath := task.resumePath
	task.mu.Unlock()

	if file != nil {
		if err := file.Sync(); err != nil {
			return fmt.Errorf("flush completed range: %w", err)
		}
	}
	if err := writeResumeState(resumePath, record); err != nil {
		return fmt.Errorf("save download checkpoint: %w", err)
	}
	return nil
}

func (task *downloadTask) completedBytes() int64 {
	task.mu.Lock()
	defer task.mu.Unlock()
	var total int64
	for index, complete := range task.completed {
		if complete {
			total += task.chunkLength(int64(index))
		}
	}
	return total
}

func (task *downloadTask) removeResumeState() error {
	if task.resumePath == "" {
		return nil
	}
	if err := os.Remove(task.resumePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove download checkpoint: %w", err)
	}
	return nil
}
