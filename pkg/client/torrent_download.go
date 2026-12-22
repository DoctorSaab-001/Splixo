package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/types"
)

const maxTorrentMetadataSize = 32 << 20

type TorrentSnapshot struct {
	Kind           string                `json:"kind"`
	ID             string                `json:"id"`
	Name           string                `json:"name"`
	AddedAt        time.Time             `json:"addedAt"`
	State          string                `json:"state"`
	Source         string                `json:"source"`
	Location       string                `json:"location"`
	Size           int64                 `json:"size"`
	Downloaded     int64                 `json:"downloaded"`
	SpeedBps       int64                 `json:"speedBps"`
	UploadSpeedBps int64                 `json:"uploadSpeedBps"`
	Progress       float64               `json:"progress"`
	Peers          int                   `json:"peers"`
	Error          string                `json:"error,omitempty"`
	CanResume      bool                  `json:"canResume"`
	Networks       []string              `json:"networks"`
	PiecesComplete int                   `json:"piecesComplete"`
	PiecesTotal    int                   `json:"piecesTotal"`
	Files          []TorrentFileSnapshot `json:"files"`
	Trackers       []string              `json:"trackers"`
	PeerAddresses  []string              `json:"peerAddresses"`
	DHTNodes       int                   `json:"dhtNodes"`
	InfoHashes     []string              `json:"infoHashes,omitempty"`
	MatchReason    transferMatchReason   `json:"matchReason,omitempty"`
}

type TorrentFileSnapshot struct {
	Index       int    `json:"index"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	Downloaded  int64  `json:"downloaded"`
	Downloading bool   `json:"downloading"`
}

type torrentTask struct {
	mu             sync.Mutex
	id             string
	name           string
	addedAt        time.Time
	state          string
	size           int64
	downloaded     int64
	speedBps       int64
	uploadSpeedBps int64
	peers          int
	err            string
	source         string
	outputDir      string
	resumePath     string
	metainfoPath   string
	metainfoSaved  bool
	infoHashes     []string
	networks       []string
	headers        http.Header
	client         *torrent.Client
	torrent        *torrent.Torrent
	cancel         context.CancelFunc
}

type TorrentManager struct {
	mu                      sync.RWMutex
	tasks                   map[string]*torrentTask
	createLocks             transferCreationLocks
	sharedCreateLocks       *transferCreationLocks
	crossDownloadDuplicates func(string, string, string) []DownloadSnapshot
	outputDir               string
	resumeDir               string
	ctx                     context.Context
	cancel                  context.CancelFunc
	closed                  bool
	wg                      sync.WaitGroup
}

func NewTorrentManager(outputDir string) *TorrentManager {
	if outputDir == "" {
		outputDir = defaultDownloadDirectory()
	}
	guardFilesystemPath(outputDir)
	resumeDir := filepath.Join(resumeStateDirectory(outputDir), "torrents")
	guardFilesystemPath(resumeDir)
	ctx, cancel := context.WithCancel(context.Background())
	manager := &TorrentManager{
		tasks:     make(map[string]*torrentTask),
		outputDir: outputDir,
		resumeDir: resumeDir,
		ctx:       ctx,
		cancel:    cancel,
	}
	if err := manager.restore(); err != nil {
		log.Printf("[Torrent] Resume recovery encountered errors: %v", err)
	}
	return manager
}

func (m *TorrentManager) SetOutputDirectory(outputDir string) error {
	outputDir = strings.TrimSpace(outputDir)
	if outputDir == "" {
		return errors.New("choose a torrent download folder")
	}
	outputDir, err := filepath.Abs(outputDir)
	if err != nil {
		return fmt.Errorf("resolve torrent download folder: %w", err)
	}
	guardFilesystemPath(outputDir)
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("create torrent download folder: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("torrent manager is closed")
	}
	m.outputDir = filepath.Clean(outputDir)
	return nil
}

func (m *TorrentManager) Start(ctx context.Context, source string, interfaceIndices []int) (TorrentSnapshot, error) {
	return m.StartWithHeaders(ctx, source, interfaceIndices, nil)
}

func (m *TorrentManager) StartWithHeaders(ctx context.Context, source string, interfaceIndices []int, rawHeaders map[string]string) (TorrentSnapshot, error) {
	return m.StartWithHeadersAllowDuplicate(ctx, source, interfaceIndices, rawHeaders, false)
}

func (m *TorrentManager) StartWithHeadersAllowDuplicate(ctx context.Context, source string, interfaceIndices []int, rawHeaders map[string]string, allowDuplicate bool) (TorrentSnapshot, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return TorrentSnapshot{}, errors.New("torrent manager is closed")
	}
	outputDir := m.outputDir
	resumeDir := m.resumeDir
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()
	headers, err := validateDownloadHeaders(rawHeaders)
	if err != nil {
		return TorrentSnapshot{}, err
	}
	source = strings.TrimSpace(source)
	if strings.HasPrefix(strings.ToLower(source), "file:") {
		if _, err := localTorrentPath(source); err != nil {
			return TorrentSnapshot{}, err
		}
	} else if !strings.HasPrefix(strings.ToLower(source), "magnet:") {
		parsed, err := url.ParseRequestURI(source)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return TorrentSnapshot{}, errors.New("enter a valid magnet link or HTTP(S) .torrent URL")
		}
	}
	if !allowDuplicate {
		if matches := m.FindDuplicates(source, "", ""); len(matches) > 0 {
			return TorrentSnapshot{}, &duplicateTransferConflict{matches: matches}
		}
	}
	networks, err := resolveTorrentNetworks(interfaceIndices)
	if err != nil {
		return TorrentSnapshot{}, err
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return TorrentSnapshot{}, fmt.Errorf("create torrent download folder: %w", err)
	}

	client, err := newBoundTorrentClient(networks, outputDir)
	if err != nil {
		return TorrentSnapshot{}, err
	}
	requestCtx, cancelRequest := context.WithCancel(m.ctx)
	stopRequest := context.AfterFunc(ctx, cancelRequest)
	defer func() {
		stopRequest()
		cancelRequest()
	}()
	metadataCtx, cancelMetadata := context.WithTimeout(requestCtx, 30*time.Second)
	defer cancelMetadata()
	torrentHandle, err := addTorrentSource(metadataCtx, client, source, networks[0], headers)
	if err != nil {
		return TorrentSnapshot{}, errors.Join(err, closeTorrentClient(client))
	}
	id, err := newDownloadID()
	if err != nil {
		return TorrentSnapshot{}, errors.Join(fmt.Errorf("create torrent ID: %w", err), closeTorrentClient(client))
	}

	taskCtx, cancel := context.WithCancel(m.ctx)
	task := &torrentTask{
		id:           id,
		name:         torrentHandle.Name(),
		addedAt:      time.Now(),
		state:        "metadata",
		source:       source,
		outputDir:    outputDir,
		resumePath:   filepath.Join(resumeDir, id+".json"),
		metainfoPath: filepath.Join(resumeDir, id+".torrent"),
		headers:      headers.Clone(),
		client:       client,
		torrent:      torrentHandle,
		cancel:       cancel,
		infoHashes:   torrentInfoHashesFromSource(source),
		networks:     make([]string, len(networks)),
	}
	for i, network := range networks {
		task.networks[i] = network.Name
	}
	if torrentHandle.Info() != nil {
		if err := task.persistMetainfo(); err != nil {
			cancel()
			return TorrentSnapshot{}, errors.Join(fmt.Errorf("save torrent metadata: %w", err), closeTorrentClient(client))
		}
	}
	if err := task.persistRecord(); err != nil {
		cancel()
		_ = task.removeResumeState()
		return TorrentSnapshot{}, errors.Join(fmt.Errorf("save torrent resume data: %w", err), closeTorrentClient(client))
	}
	err = withUniqueTransferCreate(
		m.creationLocks(),
		task.source,
		task.name,
		"",
		allowDuplicate,
		m.FindDuplicates,
		func() error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.closed {
				return errors.New("torrent manager is closed")
			}
			m.tasks[id] = task
			m.wg.Add(1)
			return nil
		},
	)
	if err != nil {
		cancel()
		_ = task.removeResumeState()
		return TorrentSnapshot{}, errors.Join(err, closeTorrentClient(client))
	}
	go func() {
		defer m.wg.Done()
		m.run(taskCtx, task)
	}()
	return task.snapshot(), nil
}

func (m *TorrentManager) FindDuplicates(source, filename, excludeID string) []TorrentSnapshot {
	duplicates := m.findLocalDuplicates(source, filename, excludeID)
	if m.crossDownloadDuplicates != nil {
		for _, snapshot := range m.crossDownloadDuplicates(source, filename, excludeID) {
			duplicates = append(duplicates, torrentSnapshotFromDownload(snapshot))
		}
	}
	sort.Slice(duplicates, func(i, j int) bool {
		return duplicates[i].AddedAt.After(duplicates[j].AddedAt)
	})
	return duplicates
}

func (m *TorrentManager) findLocalDuplicates(source, filename, excludeID string) []TorrentSnapshot {
	if normalizedTransferSource(source) == "" && normalizedTransferFilename(filename) == "" {
		return nil
	}
	incomingHashes := torrentInfoHashesFromSource(source)
	m.mu.RLock()
	tasks := make([]*torrentTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	m.mu.RUnlock()

	var duplicates []TorrentSnapshot
	for _, task := range tasks {
		task.mu.Lock()
		id, taskSource, taskName := task.id, task.source, task.name
		infoHashes := append([]string(nil), task.infoHashes...)
		task.mu.Unlock()
		if id == excludeID {
			continue
		}
		reason := transferIdentityMatch(source, filename, taskSource, taskName)
		if len(incomingHashes) > 0 && len(infoHashes) > 0 {
			if sameTorrentInfoHash(incomingHashes, infoHashes) {
				reason = transferMatchTorrentHash
			} else if reason == transferMatchFilename || reason == transferMatchSignedURL {
				reason = ""
			}
		}
		if reason == "" {
			continue
		}
		snapshot := task.snapshot()
		snapshot.MatchReason = reason
		duplicates = append(duplicates, snapshot)
	}
	sort.Slice(duplicates, func(i, j int) bool {
		return duplicates[i].AddedAt.After(duplicates[j].AddedAt)
	})
	return duplicates
}

func (m *TorrentManager) creationLocks() *transferCreationLocks {
	if m.sharedCreateLocks != nil {
		return m.sharedCreateLocks
	}
	return &m.createLocks
}

func resolveTorrentNetworks(interfaceIndices []int) ([]DownloadNetwork, error) {
	if len(interfaceIndices) < 1 {
		return nil, errors.New("select at least one active network for torrent downloads")
	}
	available, err := ListDownloadNetworks()
	if err != nil {
		return nil, err
	}
	wanted := make(map[int]struct{}, len(interfaceIndices))
	for _, index := range interfaceIndices {
		if _, exists := wanted[index]; exists {
			return nil, fmt.Errorf("network interface %d is selected more than once", index)
		}
		wanted[index] = struct{}{}
	}
	var selected []DownloadNetwork
	addresses := make(map[string]struct{}, len(interfaceIndices))
	for _, network := range available {
		if _, ok := wanted[network.InterfaceIndex]; !ok {
			continue
		}
		if _, duplicate := addresses[network.Address]; duplicate {
			return nil, errors.New("selected adapters have the same IPv4 address")
		}
		addresses[network.Address] = struct{}{}
		selected = append(selected, network)
		delete(wanted, network.InterfaceIndex)
	}
	if len(wanted) != 0 {
		return nil, errors.New("one or more selected networks are no longer active")
	}
	return selected, nil
}

func addTorrentSource(ctx context.Context, client *torrent.Client, source string, network DownloadNetwork, headers http.Header) (*torrent.Torrent, error) {
	if strings.HasPrefix(strings.ToLower(source), "magnet:") {
		handle, err := client.AddMagnet(source)
		if err != nil {
			return nil, fmt.Errorf("add magnet link: %w", err)
		}
		return handle, nil
	}
	if strings.HasPrefix(strings.ToLower(source), "file:") {
		path, err := localTorrentPath(source)
		if err != nil {
			return nil, err
		}
		info, err := metainfo.LoadFromFile(path)
		if err != nil {
			return nil, fmt.Errorf("read torrent file: %w", err)
		}
		handle, err := client.AddTorrent(info)
		if err != nil {
			return nil, fmt.Errorf("add torrent file: %w", err)
		}
		return handle, nil
	}

	httpClient, err := newBoundHTTPClient(network)
	if err != nil {
		return nil, err
	}
	defer httpClient.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	setDownloadRequestHeaders(request, headers)
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch torrent metadata: %w", err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Torrent] Close metadata response: %v", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch torrent metadata: server returned HTTP %d", response.StatusCode)
	}
	metadata, err := io.ReadAll(io.LimitReader(response.Body, maxTorrentMetadataSize+1))
	if err != nil {
		return nil, fmt.Errorf("read torrent metadata: %w", err)
	}
	if len(metadata) > maxTorrentMetadataSize {
		return nil, fmt.Errorf("torrent metadata exceeds %d MiB", maxTorrentMetadataSize>>20)
	}
	info, err := metainfo.Load(bytes.NewReader(metadata))
	if err != nil {
		return nil, fmt.Errorf("parse torrent metadata: %w", err)
	}
	handle, err := client.AddTorrent(info)
	if err != nil {
		return nil, fmt.Errorf("add torrent metadata: %w", err)
	}
	return handle, nil
}

func localTorrentPath(source string) (string, error) {
	parsed, err := url.Parse(source)
	if err != nil || parsed.Scheme != "file" || (parsed.Host != "" && parsed.Host != "localhost") {
		return "", errors.New("select a local .torrent file")
	}
	path, err := url.PathUnescape(parsed.Path)
	if err != nil {
		return "", fmt.Errorf("decode torrent file path: %w", err)
	}
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	if !strings.EqualFold(filepath.Ext(path), ".torrent") {
		return "", errors.New("selected file must have a .torrent extension")
	}
	return filepath.Clean(filepath.FromSlash(path)), nil
}

func (m *TorrentManager) run(ctx context.Context, task *torrentTask) {
	defer func() {
		if err := closeTorrentClient(task.client); err != nil {
			task.finish("failed", fmt.Errorf("close torrent client: %w", err))
			return
		}
		task.mu.Lock()
		wasCancelling := task.state == "cancelling"
		task.mu.Unlock()
		if wasCancelling {
			task.finish("paused", nil)
		}
	}()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	var lastRead, lastWritten int64
	lastSample := time.Now()
	downloadEnabled := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if task.torrent.Info() == nil {
				task.updateMetadata()
				continue
			}
			task.mu.Lock()
			metainfoSaved := task.metainfoSaved
			task.mu.Unlock()
			if !metainfoSaved {
				if err := task.persistMetainfo(); err != nil {
					task.finish("failed", fmt.Errorf("save torrent metadata: %w", err))
					return
				}
			}
			if !downloadEnabled {
				task.torrent.DownloadAll()
				downloadEnabled = true
			}
			stats := task.torrent.Stats()
			now := time.Now()
			elapsed := now.Sub(lastSample).Seconds()
			if elapsed <= 0 {
				elapsed = 0.001
			}
			read := stats.BytesReadData.Int64()
			written := stats.BytesWrittenData.Int64()
			downloadRate, uploadRate := int64(0), int64(0)
			if read >= lastRead {
				downloadRate = int64(float64(read-lastRead) / elapsed)
			}
			if written >= lastWritten {
				uploadRate = int64(float64(written-lastWritten) / elapsed)
			}
			lastRead, lastWritten, lastSample = read, written, now

			info := task.torrent.Info()
			size := info.TotalLength()
			downloaded := task.torrent.BytesCompleted()
			task.mu.Lock()
			task.name = sanitizeDownloadFilename(task.torrent.Name())
			task.state = "downloading"
			task.size = size
			task.downloaded = downloaded
			task.speedBps = downloadRate
			task.uploadSpeedBps = uploadRate
			task.peers = stats.ActivePeers
			task.mu.Unlock()
			if size > 0 && downloaded >= size {
				task.finish("completed", nil)
				return
			}
		}
	}
}

func (task *torrentTask) updateMetadata() {
	task.mu.Lock()
	task.name = sanitizeDownloadFilename(task.torrent.Name())
	task.state = "metadata"
	task.peers = task.torrent.Stats().ActivePeers
	task.mu.Unlock()
}

func (task *torrentTask) finish(state string, err error) {
	task.cancel()
	task.mu.Lock()
	task.state = state
	task.speedBps = 0
	task.uploadSpeedBps = 0
	if err != nil {
		task.err = err.Error()
	} else if state == "completed" {
		task.err = ""
	}
	task.mu.Unlock()
	// Persist terminal/paused states atomically so history survives restart.
	// Never auto-prune completed/failed entries, even if target files are missing later.
	if persistErr := task.persistRecord(); persistErr != nil {
		log.Printf("[Torrent] Could not persist state for %q: %v", task.name, persistErr)
	}
}

func (task *torrentTask) snapshot() TorrentSnapshot {
	task.mu.Lock()
	defer task.mu.Unlock()
	progress := float64(0)
	if task.size > 0 {
		progress = float64(task.downloaded) * 100 / float64(task.size)
	}
	location, _ := torrentDataPath(task.outputDir, task.name)
	piecesComplete := 0
	piecesTotal := 0
	files := make([]TorrentFileSnapshot, 0)
	trackers := make([]string, 0)
	peerAddresses := make([]string, 0)
	dhtNodes := 0
	if task.torrent != nil && task.torrent.Info() != nil {
		piecesComplete = task.torrent.Stats().PiecesComplete
		piecesTotal = task.torrent.NumPieces()
		for index, file := range task.torrent.Files() {
			files = append(files, TorrentFileSnapshot{
				Index:       index,
				Path:        file.DisplayPath(),
				Size:        file.Length(),
				Downloaded:  file.BytesCompleted(),
				Downloading: file.Priority() != types.PiecePriorityNone,
			})
		}
		meta := task.torrent.Metainfo()
		for _, tier := range meta.AnnounceList {
			for _, tracker := range tier {
				if tracker != "" {
					trackers = append(trackers, tracker)
				}
			}
		}
		if tracker := meta.Announce; tracker != "" {
			trackers = append(trackers, tracker)
		}
		for _, peer := range task.torrent.KnownSwarm() {
			if peer.Addr != nil {
				peerAddresses = append(peerAddresses, peer.Addr.String())
			}
		}
		for _, server := range task.client.DhtServers() {
			switch stats := server.Stats().(type) {
			case dht.ServerStats:
				dhtNodes += stats.GoodNodes
			case *dht.ServerStats:
				if stats != nil {
					dhtNodes += stats.GoodNodes
				}
			}
		}
	}
	return TorrentSnapshot{
		Kind:           "torrent",
		ID:             task.id,
		Name:           task.name,
		AddedAt:        task.addedAt,
		State:          task.state,
		Source:         task.source,
		Location:       location,
		Size:           task.size,
		Downloaded:     task.downloaded,
		SpeedBps:       task.speedBps,
		UploadSpeedBps: task.uploadSpeedBps,
		Progress:       progress,
		Peers:          task.peers,
		Error:          task.err,
		CanResume:      (task.state == "paused" || task.state == "failed") && task.resumePath != "",
		Networks:       append([]string(nil), task.networks...),
		PiecesComplete: piecesComplete,
		PiecesTotal:    piecesTotal,
		Files:          files,
		Trackers:       trackers,
		PeerAddresses:  peerAddresses,
		DHTNodes:       dhtNodes,
		InfoHashes:     append([]string(nil), task.infoHashes...),
	}
}

func (m *TorrentManager) SetFileSelection(id string, indices []int, downloading bool) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("torrent not found")
	}
	task.mu.Lock()
	defer task.mu.Unlock()
	if task.torrent == nil || task.torrent.Info() == nil {
		return errors.New("torrent metadata is not ready")
	}
	selected := make(map[int]struct{}, len(indices))
	for _, index := range indices {
		selected[index] = struct{}{}
	}
	for index, file := range task.torrent.Files() {
		_, enabled := selected[index]
		if enabled != downloading {
			continue
		}
		if downloading {
			file.SetPriority(types.PiecePriorityNormal)
		} else {
			file.SetPriority(types.PiecePriorityNone)
		}
	}
	return nil
}

func (m *TorrentManager) SetSequential(id string, enabled bool) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("torrent not found")
	}
	task.mu.Lock()
	defer task.mu.Unlock()
	if task.torrent == nil || task.torrent.Info() == nil {
		return errors.New("torrent metadata is not ready")
	}
	pieces := task.torrent.NumPieces()
	if enabled && pieces > 0 {
		task.torrent.DownloadPieces(0, pieces)
		for index := pieces - 1; index >= pieces/2 && index >= 0; index-- {
			task.torrent.DownloadPieces(index, index+1)
		}
	} else if pieces > 0 {
		task.torrent.DownloadPieces(0, pieces)
	}
	return nil
}

func (m *TorrentManager) List() []TorrentSnapshot {
	m.mu.RLock()
	tasks := make([]*torrentTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	m.mu.RUnlock()
	snapshots := make([]TorrentSnapshot, 0, len(tasks))
	for _, task := range tasks {
		snapshots = append(snapshots, task.snapshot())
	}
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].ID < snapshots[j].ID })
	return snapshots
}

func (m *TorrentManager) Cancel(id string) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("torrent not found")
	}
	task.mu.Lock()
	defer task.mu.Unlock()
	if task.state != "metadata" && task.state != "downloading" {
		return fmt.Errorf("torrent is %s and cannot be cancelled", task.state)
	}
	task.state = "cancelling"
	task.cancel()
	return nil
}

func (m *TorrentManager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.cancel()
	tasks := make([]*torrentTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	m.mu.Unlock()

	for _, task := range tasks {
		task.mu.Lock()
		if task.state == "metadata" || task.state == "downloading" || task.state == "resuming" {
			task.state = "cancelling"
			if task.cancel != nil {
				task.cancel()
			}
		}
		task.mu.Unlock()
	}
	m.wg.Wait()

	var closeErrors []error
	for _, task := range tasks {
		task.mu.Lock()
		if task.state == "cancelling" || task.state == "metadata" || task.state == "downloading" || task.state == "resuming" {
			task.state = "paused"
			if task.err == "" {
				task.err = "Splixo was closed before the transfer finished."
			}
		}
		state := task.state
		name := task.name
		task.mu.Unlock()
		if err := task.persistRecord(); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("save torrent state %q: %w", name, err))
		}
		if state == "failed" && task.err != "" {
			// not a close error; keep history
		}
	}
	return errors.Join(closeErrors...)
}

func closeTorrentClient(client *torrent.Client) error {
	errs := client.Close()
	if len(errs) == 0 {
		return nil
	}
	return errors.Join(errs...)
}

type torrentDialerPool struct {
	networks []DownloadNetwork
	next     atomic.Uint64
}

func (pool *torrentDialerPool) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	index := int((pool.next.Add(1) - 1) % uint64(len(pool.networks)))
	return dialTorrentTCP(ctx, pool.networks[index], address)
}

type boundTorrentDialer struct {
	network DownloadNetwork
}

func (dialer boundTorrentDialer) DialContext(ctx context.Context, _, address string) (net.Conn, error) {
	return dialTorrentTCP(ctx, dialer.network, address)
}

func newBoundTorrentClient(networks []DownloadNetwork, outputDir string) (*torrent.Client, error) {
	if !torrentNetworkBindingSupported {
		return nil, errors.New("adapter-bound torrent downloads are not supported on this platform")
	}
	pool := &torrentDialerPool{networks: networks}
	config := torrent.NewDefaultClientConfig()
	config.DataDir = outputDir
	config.DisableIPv6 = true
	config.DisableUTP = true
	config.NoUpload = true
	config.AcceptPeerConnections = false
	config.NoDefaultPortForwarding = true
	config.ListenPort = 0
	config.DialForPeerConns = false
	config.ListenHost = func(string) string { return networks[0].Address }
	config.ListenPacket = func(network, address string) (net.PacketConn, error) {
		return listenTorrentPacket(network, address, networks[0])
	}
	config.TrackerListenPacket = func(network, address string) (net.PacketConn, error) {
		return listenTorrentPacket(network, address, networks[0])
	}
	config.TrackerDialContext = pool.DialContext
	config.HTTPDialContext = pool.DialContext
	client, err := torrent.NewClient(config)
	if err != nil {
		return nil, fmt.Errorf("start torrent client: %w", err)
	}
	for _, network := range networks {
		client.AddDialer(torrent.NetworkDialer{
			Network: "tcp4",
			Dialer:  boundTorrentDialer{network: network},
		})
	}
	return client, nil
}
