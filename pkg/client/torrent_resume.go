package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

type torrentResumeRecord struct {
	Version    int               `json:"version"`
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Source     string            `json:"source"`
	InfoHashes []string          `json:"infoHashes,omitempty"`
	OutputDir  string            `json:"outputDir,omitempty"`
	AddedAt    time.Time         `json:"addedAt,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	State      string            `json:"state,omitempty"`
	Error      string            `json:"error,omitempty"`
	Size       int64             `json:"size,omitempty"`
	Downloaded int64             `json:"downloaded,omitempty"`
	UpdatedAt  time.Time         `json:"updatedAt,omitempty"`
}

func (m *TorrentManager) autoResumePaused(ctx context.Context) {
	// Intentionally no automatic resume on startup; restored tasks stay visible and user can resume.
	_ = ctx
}

func (task *torrentTask) persistRecord() error {
	task.mu.Lock()
	headers := make(map[string]string)
	for _, name := range []string{"Cookie", "User-Agent", "Referer", "Authorization"} {
		if value := task.headers.Get(name); value != "" {
			headers[name] = value
		}
	}
	record := torrentResumeRecord{
		Version:    1,
		ID:         task.id,
		Name:       task.name,
		Source:     task.source,
		InfoHashes: append([]string(nil), task.infoHashes...),
		OutputDir:  task.outputDir,
		AddedAt:    task.addedAt,
		Headers:    headers,
		State:      task.state,
		Error:      task.err,
		Size:       task.size,
		Downloaded: task.downloaded,
		UpdatedAt:  time.Now(),
	}
	path := task.resumePath
	task.mu.Unlock()
	return writeResumeState(path, record)
}

func (task *torrentTask) persistMetainfo() error {
	if task.torrent == nil || task.torrent.Info() == nil {
		return errors.New("torrent metadata is not available yet")
	}
	metainfo := task.torrent.Metainfo()
	if len(metainfo.InfoBytes) == 0 {
		return errors.New("torrent metadata is empty")
	}
	var data bytes.Buffer
	if err := metainfo.Write(&data); err != nil {
		return fmt.Errorf("encode torrent metadata: %w", err)
	}
	task.mu.Lock()
	path := task.metainfoPath
	task.mu.Unlock()
	if err := writeResumeBytes(path, data.Bytes()); err != nil {
		return err
	}
	task.mu.Lock()
	task.metainfoSaved = true
	task.infoHashes = torrentInfoHashesFromInfoBytes(metainfo.InfoBytes)
	task.mu.Unlock()
	return task.persistRecord()
}

func (task *torrentTask) removeResumeState() error {
	var errs []error
	for _, path := range []string{task.resumePath, task.metainfoPath} {
		if path == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *TorrentManager) restore() error {
	entries, err := os.ReadDir(m.resumeDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list torrent resume data: %w", err)
	}
	if err := os.MkdirAll(m.resumeDir, 0700); err != nil {
		return fmt.Errorf("secure torrent resume directory: %w", err)
	}
	var failures []error
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		path := filepath.Join(m.resumeDir, entry.Name())
		var record torrentResumeRecord
		if err := readResumeState(path, &record); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", entry.Name(), err))
			continue
		}
		if record.Version != 1 || record.ID == "" || filepath.Base(record.ID) != record.ID ||
			entry.Name() != record.ID+".json" || record.Source == "" {
			failures = append(failures, fmt.Errorf("%s: invalid torrent resume record", entry.Name()))
			continue
		}
		if record.Name != "" && sanitizeDownloadFilename(record.Name) != record.Name {
			// keep but sanitize for display
			record.Name = sanitizeDownloadFilename(record.Name)
		}
		if record.OutputDir == "" {
			record.OutputDir = m.outputDir
		} else if !filepath.IsAbs(record.OutputDir) {
			failures = append(failures, fmt.Errorf("%s: invalid torrent download directory", entry.Name()))
			continue
		}
		headers, err := validateDownloadHeaders(record.Headers)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: invalid torrent request headers: %w", entry.Name(), err))
			continue
		}
		state := strings.TrimSpace(record.State)
		if state == "" {
			state = "paused"
		}
		switch state {
		case "downloading", "metadata", "resuming", "cancelling":
			state = "paused"
		case "completed", "paused", "failed", "cancelled":
			// keep
		default:
			state = "paused"
		}
		task := &torrentTask{
			id:           record.ID,
			name:         record.Name,
			addedAt:      record.AddedAt,
			state:        state,
			err:          record.Error,
			size:         record.Size,
			downloaded:   record.Downloaded,
			source:       record.Source,
			outputDir:    filepath.Clean(record.OutputDir),
			resumePath:   path,
			metainfoPath: filepath.Join(m.resumeDir, record.ID+".torrent"),
			headers:      headers,
			infoHashes:   append([]string(nil), record.InfoHashes...),
		}
		if len(task.infoHashes) == 0 {
			task.infoHashes = torrentInfoHashesFromSource(task.source)
		}
		if task.addedAt.IsZero() {
			info, err := os.Stat(path)
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: inspect torrent resume record: %w", entry.Name(), err))
				continue
			}
			task.addedAt = info.ModTime()
		}
		if _, err := os.Stat(task.metainfoPath); err == nil {
			task.metainfoSaved = true
			metadata, loadErr := metainfo.LoadFromFile(task.metainfoPath)
			if loadErr != nil {
				// keep history but mark metadata missing
				log.Printf("[Torrent] Could not load saved metadata for %s: %v", task.id, loadErr)
				task.metainfoSaved = false
			} else {
				task.infoHashes = torrentInfoHashesFromInfoBytes(metadata.InfoBytes)
			}
		} else if !os.IsNotExist(err) {
			failures = append(failures, fmt.Errorf("%s: inspect torrent metadata: %w", entry.Name(), err))
			continue
		}
		// Never auto-prune completed/failed entries even if target file is missing.
		err = withUniqueTransferCreate(
			m.creationLocks(),
			task.source,
			task.name,
			task.id,
			true,
			m.FindDuplicates,
			func() error {
				m.mu.Lock()
				defer m.mu.Unlock()
				if _, exists := m.tasks[task.id]; exists {
					return errors.New("another saved torrent uses this ID")
				}
				m.tasks[task.id] = task
				return nil
			},
		)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", entry.Name(), err))
			continue
		}
	}
	return errors.Join(failures...)
}

func (m *TorrentManager) Resume(ctx context.Context, id string, interfaceIndices []int) (TorrentSnapshot, error) {
	networks, err := resolveTorrentNetworks(interfaceIndices)
	if err != nil {
		return TorrentSnapshot{}, err
	}
	m.mu.RLock()
	task := m.tasks[id]
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return TorrentSnapshot{}, errors.New("torrent manager is closed")
	}
	if task == nil {
		return TorrentSnapshot{}, errors.New("torrent not found")
	}
	task.mu.Lock()
	if task.state != "paused" && task.state != "failed" {
		state := task.state
		task.mu.Unlock()
		return TorrentSnapshot{}, fmt.Errorf("torrent is %s and cannot be resumed", state)
	}
	source, metaPath := task.source, task.metainfoPath
	task.state = "resuming"
	task.err = ""
	task.mu.Unlock()
	_ = task.persistRecord()
	fail := func(err error) (TorrentSnapshot, error) {
		task.mu.Lock()
		task.state = "paused"
		task.err = err.Error()
		task.mu.Unlock()
		_ = task.persistRecord()
		return TorrentSnapshot{}, err
	}
	task.mu.Lock()
	outputDir := task.outputDir
	task.mu.Unlock()
	client, err := newBoundTorrentClient(networks, outputDir)
	if err != nil {
		return fail(err)
	}
	var handle *torrent.Torrent
	if file, err := os.Open(metaPath); err == nil {
		fileInfo, statErr := file.Stat()
		if statErr != nil {
			_ = file.Close()
			return fail(errors.Join(fmt.Errorf("inspect saved torrent metadata: %w", statErr), closeTorrentClient(client)))
		}
		if fileInfo.Size() > maxTorrentMetadataSize {
			_ = file.Close()
			return fail(errors.Join(errors.New("saved torrent metadata exceeds the size limit"), closeTorrentClient(client)))
		}
		info, loadErr := metainfo.Load(file)
		closeErr := file.Close()
		if loadErr != nil {
			return fail(errors.Join(fmt.Errorf("load saved torrent metadata: %w", loadErr), closeErr, closeTorrentClient(client)))
		}
		if closeErr != nil {
			return fail(errors.Join(fmt.Errorf("close saved torrent metadata: %w", closeErr), closeTorrentClient(client)))
		}
		handle, err = client.AddTorrent(info)
		if err != nil {
			return fail(errors.Join(fmt.Errorf("restore torrent: %w", err), closeTorrentClient(client)))
		}
	} else if os.IsNotExist(err) {
		metadataCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		handle, err = addTorrentSource(metadataCtx, client, source, networks[0], task.headers)
		cancel()
		if err != nil {
			return fail(errors.Join(err, closeTorrentClient(client)))
		}
	} else {
		return fail(errors.Join(fmt.Errorf("open saved torrent metadata: %w", err), closeTorrentClient(client)))
	}
	taskCtx, cancel := context.WithCancel(m.ctx)
	task.mu.Lock()
	task.client = client
	task.torrent = handle
	task.cancel = cancel
	task.networks = make([]string, len(networks))
	for i := range networks {
		task.networks[i] = networks[i].Name
	}
	task.metainfoSaved = handle.Info() != nil && task.metainfoSaved
	task.state = "metadata"
	task.mu.Unlock()
	if err := task.persistRecord(); err != nil {
		cancel()
		return fail(errors.Join(fmt.Errorf("update torrent resume data: %w", err), closeTorrentClient(client)))
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		_ = closeTorrentClient(client)
		return fail(errors.New("torrent manager is closed"))
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		m.run(taskCtx, task)
	}()
	return task.snapshot(), nil
}


func (m *TorrentManager) Discard(id string, deleteFiles ...bool) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("torrent not found")
	}
	task.mu.Lock()
	defer task.mu.Unlock()
	if task.state != "paused" && task.state != "failed" {
		return fmt.Errorf("torrent is %s and cannot be discarded", task.state)
	}
	var dataPath string
	if len(deleteFiles) > 0 && deleteFiles[0] {
		var err error
		dataPath, err = torrentDataPath(task.outputDir, task.name)
		if err != nil {
			return fmt.Errorf("resolve torrent data for removal: %w", err)
		}
		if err := os.RemoveAll(dataPath); err != nil {
			return fmt.Errorf("remove torrent data: %w", err)
		}
	}
	if err := task.removeResumeState(); err != nil {
		return fmt.Errorf("remove torrent resume data: %w", err)
	}
	task.state = "cancelled"
	task.err = ""
	return nil
}
