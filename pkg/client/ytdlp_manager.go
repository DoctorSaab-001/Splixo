package client

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// YouTubeJob is an in-flight yt-dlp download. Progress is surfaced from the
// yt-dlp process output and persisted on completion/failure.
type YouTubeJob struct {
	ID              string     `json:"id"`
	URL             string     `json:"url"`
	Title           string     `json:"title,omitempty"`
	FormatID        string     `json:"formatId"`
	Format          string     `json:"format,omitempty"`
	OutputDirectory string     `json:"outputDirectory"`
	State           string     `json:"state"`
	Downloaded      int64      `json:"bytesDownloaded"`
	Size            int64      `json:"size"`
	SpeedBps        int64      `json:"speedBps,omitempty"`
	ETA             string     `json:"eta,omitempty"`
	Error           string     `json:"error,omitempty"`
	ErrorReason     string     `json:"errorReason,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
	CompletedAt     *time.Time `json:"completedAt,omitempty"`
	OutputPath      string     `json:"outputPath,omitempty"`

	streamTotals            map[int64]struct{}
	currentStreamTotal      int64
	currentStreamDownloaded int64
	completedStreamBytes    int64
}

type youtubeHistoryEntry struct {
	Source          string     `json:"source"`
	ID              string     `json:"id"`
	URL             string     `json:"url"`
	Title           string     `json:"title"`
	FormatID        string     `json:"formatId"`
	Format          string     `json:"format"`
	OutputDirectory string     `json:"outputDirectory"`
	State           string     `json:"state"`
	BytesDownloaded int64      `json:"bytesDownloaded"`
	Size            int64      `json:"size"`
	Error           string     `json:"error,omitempty"`
	ErrorReason     string     `json:"errorReason,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
	CompletedAt     *time.Time `json:"completedAt,omitempty"`
	OutputPath      string     `json:"outputPath,omitempty"`
}

// YouTubeManager drives yt-dlp processes. It keeps its own history file so
// entries survive restarts, and supports cancel/resume through yt-dlp's --continue.
type YouTubeManager struct {
	mu          sync.Mutex
	jobs        map[string]*YouTubeJob
	procs       map[string]*os.Process
	cancels     map[string]context.CancelFunc
	history     []youtubeHistoryEntry
	historyPath string
}

func NewYouTubeManager(outputDir string) *YouTubeManager {
	manager := &YouTubeManager{
		jobs:        make(map[string]*YouTubeJob),
		procs:       make(map[string]*os.Process),
		cancels:     make(map[string]context.CancelFunc),
		historyPath: filepath.Join(outputDir, ".splixo", "youtube", "history.json"),
	}
	manager.loadHistory()
	return manager
}

func (m *YouTubeManager) historyFilePath() string { return m.historyPath }

func (m *YouTubeManager) loadHistory() {
	data, err := os.ReadFile(m.historyPath)
	if err != nil {
		return
	}
	var entries []youtubeHistoryEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return
	}
	for i := range entries {
		if strings.EqualFold(strings.TrimSpace(entries[i].State), "downloading") {
			entries[i].State = "failed"
			entries[i].ErrorReason = "backend-restarted"
			entries[i].Error = "Backend restarted while the download was in progress; resume to continue."
			entries[i].UpdatedAt = time.Now().UTC()
		}
	}
	m.history = entries
}

func (m *YouTubeManager) saveHistory() error {
	if err := os.MkdirAll(filepath.Dir(m.historyPath), 0o755); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := json.MarshalIndent(m.history, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.historyPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.historyPath)
}

func (m *YouTubeManager) recordHistory(entry youtubeHistoryEntry) error {
	m.mu.Lock()
	m.history = append(m.history, entry)
	if len(m.history) > 500 {
		m.history = append([]youtubeHistoryEntry(nil), m.history[len(m.history)-500:]...)
	}
	m.mu.Unlock()
	return m.saveHistory()
}

func (m *YouTubeManager) History() []youtubeHistoryEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]youtubeHistoryEntry, len(m.history))
	copy(out, m.history)
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (m *YouTubeManager) Jobs() []YouTubeJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]YouTubeJob, 0, len(m.jobs))
	for _, job := range m.jobs {
		out = append(out, *job)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (m *YouTubeManager) Job(id string) (YouTubeJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok {
		return YouTubeJob{}, false
	}
	return *job, true
}

// Probe returns formats for a URL.
func (m *YouTubeManager) Probe(ctx context.Context, rawURL string) (*YouTubeProbe, error) {
	return probeYtdlp(ctx, rawURL)
}

// Enqueue validates the URL/format and starts yt-dlp. It returns immediately
// with a job snapshot; callers poll Jobs or the history endpoint.
func (m *YouTubeManager) Enqueue(ctx context.Context, rawURL, formatID, outputDir string) (YouTubeJob, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return YouTubeJob{}, &YouTubeError{Reason: "invalid-url", Msg: "Enter a YouTube URL."}
	}
	videoID, err := youtubeVideoID(trimmed)
	if err != nil {
		return YouTubeJob{}, err
	}
	if strings.TrimSpace(formatID) == "" {
		formatID = "best"
	}
	if strings.TrimSpace(outputDir) == "" {
		outputDir = defaultDownloadDirectory()
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return YouTubeJob{}, fmt.Errorf("create output directory: %w", err)
	}
	binary, err := ytdlpBinary()
	if err != nil {
		return YouTubeJob{}, err
	}
	_ = binary
	probe, err := m.Probe(ctx, trimmed)
	if err != nil {
		return YouTubeJob{}, err
	}
	selector, display, _, err := resolveYouTubeFormatSelection(probe, formatID, ffmpegAvailable())
	if err != nil {
		return YouTubeJob{}, err
	}
	if strings.TrimSpace(display.FormatID) == "" {
		display = YouTubeFormat{FormatID: selector, Quality: selector}
	}
	formatLabel := display.QualityLabel()
	if strings.TrimSpace(formatLabel) == "" {
		formatLabel = display.FormatID
	}
	if strings.Contains(selector, "*") || strings.Contains(selector, "+") || strings.Contains(selector, "/b") {
		formatLabel = "best merged"
	}
	if len(probe.Formats) == 0 {
		return YouTubeJob{}, &YouTubeError{Reason: "no-formats", Msg: "No downloadable formats were found for this video."}
	}
	id := fmt.Sprintf("yt%s", videoID)
	if len(id) > 80 {
		id = id[:80]
	}
	job := &YouTubeJob{
		ID:              id,
		URL:             trimmed,
		Title:           probe.Title,
		FormatID:        display.FormatID,
		Format:          formatLabel,
		OutputDirectory: filepath.Clean(outputDir),
		State:           "downloading",
		CreatedAt:       time.Now().UTC(),
		UpdatedAt:       time.Now().UTC(),
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(jobCtx, binary,
		"--no-playlist",
		"--continue",
		"--no-warnings",
		"--ignore-config",
		"--newline",
		"-f", selector,
		"-o", filepath.Join(job.OutputDirectory, "%(title).200B [%(id)s].%(ext)s"),
		trimmed,
	)
	stdoutPipe, stdoutErr := cmd.StdoutPipe()
	if stdoutErr != nil {
		cancel()
		return YouTubeJob{}, fmt.Errorf("create yt-dlp stdout pipe: %w", stdoutErr)
	}
	stderrPipe, stderrErr := cmd.StderrPipe()
	if stderrErr != nil {
		cancel()
		return YouTubeJob{}, fmt.Errorf("create yt-dlp stderr pipe: %w", stderrErr)
	}
	m.mu.Lock()
	if existing, exists := m.jobs[job.ID]; exists {
		if !isTerminalYouTubeJobState(existing.State) {
			m.mu.Unlock()
			cancel()
			return YouTubeJob{}, &YouTubeError{Reason: "duplicate", Msg: "This video is already queued."}
		}
		// Replace a finished/failed/cancelled job so retries and resumes work.
		delete(m.jobs, job.ID)
		delete(m.procs, job.ID)
		delete(m.cancels, job.ID)
	}
	m.jobs[job.ID] = job
	m.cancels[job.ID] = cancel
	m.mu.Unlock()
	if startErr := cmd.Start(); startErr != nil {
		m.mu.Lock()
		delete(m.jobs, job.ID)
		delete(m.cancels, job.ID)
		m.mu.Unlock()
		cancel()
		return YouTubeJob{}, fmt.Errorf("start yt-dlp: %w", startErr)
	}
	m.mu.Lock()
	m.procs[job.ID] = cmd.Process
	m.mu.Unlock()
	go m.watchYouTubeJob(job.ID, cmd, jobCtx, stdoutPipe, stderrPipe, display)
	m.mu.Lock()
	job.UpdatedAt = time.Now().UTC()
	m.mu.Unlock()
	_ = m.recordHistory(youtubeHistoryEntry{
		Source:          "youtube",
		ID:              job.ID,
		URL:             job.URL,
		Title:           job.Title,
		FormatID:        job.FormatID,
		Format:          job.Format,
		OutputDirectory: job.OutputDirectory,
		State:           job.State,
		CreatedAt:       job.CreatedAt,
		UpdatedAt:       job.UpdatedAt,
	})
	return job.snapshot(), nil
}

func applyYouTubeProgress(job *YouTubeJob, downloaded, total, speed int64, eta string) {
	if total > 0 {
		if job.streamTotals == nil {
			job.streamTotals = make(map[int64]struct{})
		}
		if _, seen := job.streamTotals[total]; !seen {
			job.streamTotals[total] = struct{}{}
			if job.currentStreamTotal > 0 && job.currentStreamTotal != total {
				job.completedStreamBytes += job.currentStreamDownloaded
				job.currentStreamDownloaded = 0
			}
			job.currentStreamTotal = total
			job.Size += total
		}
		if downloaded > job.currentStreamDownloaded {
			job.currentStreamDownloaded = downloaded
		}
		job.Downloaded = job.completedStreamBytes + job.currentStreamDownloaded
		if job.Size > 0 && job.Downloaded > job.Size {
			job.Downloaded = job.Size
		}
	}
	if speed > 0 {
		job.SpeedBps = speed
	}
	if eta != "" {
		job.ETA = eta
	}
	job.UpdatedAt = time.Now().UTC()
}

func (job *YouTubeJob) snapshot() YouTubeJob {
	if job == nil {
		return YouTubeJob{}
	}
	return *job
}

func (m *YouTubeManager) watchYouTubeJob(id string, cmd *exec.Cmd, ctx context.Context, stdout, stderr io.ReadCloser, display YouTubeFormat) {
	defer stdout.Close()
	defer stderr.Close()
	var stderrMu sync.Mutex
	var stderrBuilder strings.Builder
	updateProgress := func(line string) {
		downloaded, total, speed, eta, ok := parseYtdlpProgress(line)
		if !ok {
			return
		}
		m.mu.Lock()
		if job, exists := m.jobs[id]; exists {
			applyYouTubeProgress(job, downloaded, total, speed, eta)
		}
		m.mu.Unlock()
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		scanYtdlpLines(stdout, updateProgress)
	}()
	go func() {
		defer wg.Done()
		scanYtdlpLines(stderr, func(line string) {
			stderrMu.Lock()
			stderrBuilder.WriteString(line)
			stderrBuilder.WriteByte('\n')
			stderrMu.Unlock()
			updateProgress(line)
		})
	}()
	err := cmd.Wait()
	wg.Wait()
	stderrText := stderrBuilder.String()
	job, ok := m.Job(id)
	if !ok {
		return
	}
	now := time.Now().UTC()
	job.UpdatedAt = now
	if err != nil {
		if ctx.Err() != nil {
			job.State = "cancelled"
			job.ErrorReason = "cancelled"
			job.Error = "Download cancelled."
		} else {
			youtubeErr := classifyYtdlpError(err, stderrText).(*YouTubeError)
			job.State = "failed"
			job.ErrorReason = youtubeErr.Reason
			job.Error = youtubeErr.Msg
		}
	} else {
		job.State = "completed"
		if job.Size <= 0 {
			job.Size = display.Size()
		}
		if job.Size > 0 {
			job.Downloaded = job.Size
		}
		job.ETA = ""
		job.SpeedBps = 0
		job.CompletedAt = &now
	}
	m.mu.Lock()
	if current, exists := m.jobs[id]; exists {
		*current = job
	}
	delete(m.procs, id)
	if cancel, exists := m.cancels[id]; exists {
		cancel()
		delete(m.cancels, id)
	}
	m.mu.Unlock()
	_ = m.recordHistory(youtubeHistoryEntry{
		Source:          "youtube",
		ID:              job.ID,
		URL:             job.URL,
		Title:           job.Title,
		FormatID:        job.FormatID,
		Format:          job.Format,
		OutputDirectory: job.OutputDirectory,
		State:           job.State,
		BytesDownloaded: job.Downloaded,
		Size:            job.Size,
		Error:           job.Error,
		ErrorReason:     job.ErrorReason,
		CreatedAt:       job.CreatedAt,
		UpdatedAt:       job.UpdatedAt,
		CompletedAt:     job.CompletedAt,
	})
}

// Cancel cancels an active yt-dlp process. Partial files remain on disk and
// can be resumed because the download uses --continue.
func (m *YouTubeManager) Cancel(id string) error {
	m.mu.Lock()
	_, exists := m.jobs[id]
	cancel, hasCancel := m.cancels[id]
	if !exists {
		m.mu.Unlock()
		return fmt.Errorf("YouTube job %q not found", id)
	}
	if hasCancel {
		cancel()
	}
	m.mu.Unlock()
	// The watcher transitions the job; ensure a cancelled state is visible if
	// the process has already exited.
	m.mu.Lock()
	if current, exists := m.jobs[id]; exists && current.State == "downloading" {
		current.State = "cancelling"
		current.UpdatedAt = time.Now().UTC()
	}
	m.mu.Unlock()
	return nil
}

// Resume restarts yt-dlp with --continue on the existing output directory.
func (m *YouTubeManager) Resume(ctx context.Context, id string) (YouTubeJob, error) {
	m.mu.Lock()
	job, exists := m.jobs[id]
	m.mu.Unlock()
	if !exists {
		if entries := m.History(); len(entries) > 0 {
			for _, entry := range entries {
				if entry.ID == id && (entry.State == "failed" || entry.State == "cancelled") {
					return m.Enqueue(ctx, entry.URL, entry.FormatID, entry.OutputDirectory)
				}
			}
		}
		return YouTubeJob{}, fmt.Errorf("YouTube job %q not found", id)
	}
	if job.State != "failed" && job.State != "cancelled" && job.State != "paused" {
		return *job, nil
	}
	return m.Enqueue(ctx, job.URL, job.FormatID, job.OutputDirectory)
}

func isTerminalYouTubeJobState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed", "failed", "cancelled":
		return true
	}
	return false
}

func scanYtdlpLines(reader io.Reader, onLine func(string)) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		onLine(scanner.Text())
	}
}

func youtubeVideoID(raw string) (string, error) {
	return parseYouTubeVideoID(raw)
}
