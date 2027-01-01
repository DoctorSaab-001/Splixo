package client

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	downloadWorkersPerNetwork    = 4
	downloadRangeRetries         = 2
	maxDownloadChunkSize         = 8 << 20
	downloadAdapterCooldown      = 2 * time.Minute
	downloadWARPConflictCooldown = 10 * time.Second
)

var errDownloadRangeUnsupported = errors.New("server stopped honoring byte-range requests")
var (
	downloadReadIdleTimeout          = 30 * time.Second
	errDownloadReadIdle              = fmt.Errorf("download response stalled: %w", context.DeadlineExceeded)
	errDownloadRepresentationChanged = errors.New("download representation changed")
)

// maxAutoRetryAttempts bounds automatic retries so a download that cannot resume
// (stale representation, exhausted adapters) stops instead of retrying forever
// with an ever-growing backoff.
const maxAutoRetryAttempts = 8

type downloadHTTPStatusError struct {
	statusCode int
	message    string
}

func (err *downloadHTTPStatusError) Error() string {
	return err.message
}

func downloadHTTPError(statusCode int, message string) error {
	return &downloadHTTPStatusError{statusCode: statusCode, message: message}
}

type changedDownloadRepresentationError string

func (err changedDownloadRepresentationError) Error() string {
	return string(err)
}

func (changedDownloadRepresentationError) Is(target error) bool {
	return target == errDownloadRepresentationChanged
}

func downloadNeedsAddressRefresh(err error) bool {
	if errors.Is(err, errDownloadRepresentationChanged) {
		return true
	}
	var statusErr *downloadHTTPStatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	switch statusErr.statusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	default:
		return false
	}
}

func calculateDownloadSHA256(path string) (digest string, size int64, retErr error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	hash := sha256.New()
	size, err = io.Copy(hash, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

// DownloadNetwork identifies one active IPv4 interface that can be bound for
// an independent ranged HTTP request.
type DownloadNetwork struct {
	InterfaceIndex int    `json:"interfaceIndex"`
	Name           string `json:"name"`
	Address        string `json:"address"`
	MTU            int    `json:"mtu,omitempty"`
	subnet         netip.Prefix
}

type DownloadNetworkSnapshot struct {
	InterfaceIndex int    `json:"interfaceIndex"`
	Name           string `json:"name"`
	Address        string `json:"address"`
	Downloaded     int64  `json:"downloaded"`
	SpeedBps       int64  `json:"speedBps"`
}

type downloadProbe struct {
	size          int64
	filename      string
	etag          string
	lastModified  string
	supportsRange bool
	singlePath    bool
}

type downloadNetworkProbe struct {
	network DownloadNetwork
	probe   downloadProbe
	err     error
}

type adapterAccessDeniedError struct {
	adapter string
	err     error
}

func (err *adapterAccessDeniedError) Error() string {
	return fmt.Sprintf("adapter %q: %v", err.adapter, err.err)
}

func (err *adapterAccessDeniedError) Unwrap() error {
	return err.err
}

type allAdaptersAccessDeniedError struct {
	err error
}

func (err *allAdaptersAccessDeniedError) Error() string {
	return fmt.Sprintf("all selected adapters were blocked: %v", err.err)
}

func (err *allAdaptersAccessDeniedError) Unwrap() error {
	return err.err
}

func isAllAdaptersAccessDenied(err error) bool {
	var denied *allAdaptersAccessDeniedError
	return errors.As(err, &denied)
}

type downloadAdapterKey struct {
	destination    string
	interfaceIndex int
}

type downloadAdapterFailure struct {
	until         time.Time
	err           error
	warpConnected bool
}

type downloadRouteHealth struct {
	mu       sync.Mutex
	failures map[downloadAdapterKey]downloadAdapterFailure
}

type DownloadSnapshot struct {
	Kind                   string                    `json:"kind"`
	ID                     string                    `json:"id"`
	Name                   string                    `json:"name"`
	AddedAt                time.Time                 `json:"addedAt"`
	State                  string                    `json:"state"`
	Source                 string                    `json:"source"`
	Location               string                    `json:"location"`
	Size                   int64                     `json:"size"`
	Downloaded             int64                     `json:"downloaded"`
	BytesDownloaded        int64                     `json:"bytesDownloaded"`
	SpeedBps               int64                     `json:"speedBps"`
	Progress               float64                   `json:"progress"`
	Error                  string                    `json:"error,omitempty"`
	ErrorReason            string                    `json:"errorReason,omitempty"`
	SinglePath             bool                      `json:"singlePath,omitempty"`
	CanResume              bool                      `json:"canResume"`
	AutoRetry              bool                      `json:"autoRetry"`
	AddressRefreshRequired bool                      `json:"addressRefreshRequired,omitempty"`
	RestartedFromStart     bool                      `json:"restartedFromStart,omitempty"`
	SHA256                 string                    `json:"sha256,omitempty"`
	MatchReason            transferMatchReason       `json:"matchReason,omitempty"`
	VerificationStatus     string                    `json:"verificationStatus,omitempty"`
	VerificationDone       int64                     `json:"verificationDone,omitempty"`
	VerificationTotal      int64                     `json:"verificationTotal,omitempty"`
	VerificationPct        float64                   `json:"verificationProgress,omitempty"`
	Networks               []DownloadNetworkSnapshot `json:"networks"`
}

type DownloadStartOptions struct {
	Filename        string
	OutputDirectory string
	ReplaceID       string
	AllowDuplicate  bool
}

type downloadNetworkMeter struct {
	network    DownloadNetwork
	bytes      atomic.Int64
	last       int64
	lastSample time.Time
}

type downloadTask struct {
	mu          sync.Mutex
	id          string
	name        string
	addedAt     time.Time
	state       string
	size        int64
	err         string
	errorReason string
	file        *os.File
	partPath    string
	final       string
	target      string
	etag        string
	modified    string
	replaceID   string
	replaceTo   string
	headers     http.Header
	resumePath  string
	streaming   bool
	ctx         context.Context
	cancel      context.CancelFunc
	rangeCtx    context.Context

	checkpointMu     sync.Mutex
	progressMu       sync.Mutex
	rangeProgress    map[int64]int64
	completed        []bool
	nextChunk        atomic.Int64
	downloaded       atomic.Int64
	chunkSize        int64
	networks         []*downloadNetworkMeter
	fallbackNetworks []DownloadNetwork
	routeHealth      *downloadRouteHealth
	singlePath       atomic.Bool

	lastSample             time.Time
	lastBytes              int64
	speedBps               int64
	sha256                 string
	autoRetry              bool
	addressRefreshRequired bool
	retryAfter             time.Time
	retryCount             int
	restartedFromStart     bool
	verificationCancel     context.CancelFunc
	verificationDone       atomic.Int64
	verificationTotal      atomic.Int64
	verificationStatus     string
}

type DownloadManager struct {
	mu                     sync.RWMutex
	tasks                  map[string]*downloadTask
	reserved               map[string]struct{}
	createLocks            transferCreationLocks
	sharedCreateLocks      *transferCreationLocks
	crossTorrentDuplicates func(string, string, string) []TorrentSnapshot
	outputDir              string
	resumeDir              string
	routeHealthMu          sync.Mutex
	routeHealth            *downloadRouteHealth
	wg                     sync.WaitGroup
	closed                 bool
	retryStarted           bool
	retryCancel            context.CancelFunc
	verificationActive     bool
	newWARPClient          func() (*http.Client, error)
}

func NewDownloadManager(outputDir string) *DownloadManager {
	if outputDir == "" {
		outputDir = defaultDownloadDirectory()
	}
	guardFilesystemPath(outputDir)
	resumeDir := filepath.Join(resumeStateDirectory(outputDir), "downloads")
	guardFilesystemPath(resumeDir)
	manager := &DownloadManager{
		tasks:       make(map[string]*downloadTask),
		reserved:    make(map[string]struct{}),
		outputDir:   outputDir,
		resumeDir:   resumeDir,
		routeHealth: &downloadRouteHealth{failures: make(map[downloadAdapterKey]downloadAdapterFailure)},
	}
	if err := manager.restore(); err != nil {
		log.Printf("[Downloads] Resume recovery encountered errors: %s", redactDiagnosticText(err.Error()))
	}
	for _, task := range manager.tasks {
		task.mu.Lock()
		autoRetry := task.autoRetry
		state := task.state
		task.mu.Unlock()
		// Persist normalized restored state (e.g. interrupted downloading -> paused) so history survives restart.
		if state != "" {
			if err := task.persistResumeState(); err != nil {
				log.Printf("[Downloads] Could not persist restored state for %s: %s", task.id, redactDiagnosticText(err.Error()))
			}
		}
		if autoRetry {
			manager.startRetryLoop()
			// don't break; we still want to persist others above
		}
	}
	return manager
}

func (m *DownloadManager) routeHealthStore() *downloadRouteHealth {
	m.routeHealthMu.Lock()
	defer m.routeHealthMu.Unlock()
	if m.routeHealth == nil {
		m.routeHealth = &downloadRouteHealth{failures: make(map[downloadAdapterKey]downloadAdapterFailure)}
	}
	return m.routeHealth
}

func (m *DownloadManager) SetOutputDirectory(outputDir string) error {
	outputDir = strings.TrimSpace(outputDir)
	if outputDir == "" {
		return errors.New("choose a download folder")
	}
	abs, err := filepath.Abs(outputDir)
	if err != nil {
		return fmt.Errorf("resolve download folder: %w", err)
	}
	guardFilesystemPath(abs)
	if err := os.MkdirAll(abs, 0755); err != nil {
		return fmt.Errorf("create download folder: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("download manager is closed")
	}
	m.outputDir = filepath.Clean(abs)
	return nil
}

func (health *downloadRouteHealth) failure(target *url.URL, network DownloadNetwork, now time.Time) (error, bool) {
	if health == nil || target == nil {
		return nil, false
	}
	status, statusErr := currentWARPStatus()
	// Only clear WARP-tagged failures when WARP conflict is no longer active.
	// Do not clear during Connecting; that would hammer blocked routes mid-transition.
	if statusErr == nil && status.CloudflareWARPStateKnown && !warpRouterConflictActive(status) {
		health.clearWARPFailures()
	}
	key := downloadAdapterKey{
		destination:    strings.ToLower(target.Scheme + "://" + target.Host),
		interfaceIndex: network.InterfaceIndex,
	}
	health.mu.Lock()
	defer health.mu.Unlock()
	failure, ok := health.failures[key]
	if !ok {
		return nil, false
	}
	if !now.Before(failure.until) {
		delete(health.failures, key)
		return nil, false
	}
	return failure.err, true
}

func (health *downloadRouteHealth) markUnhealthy(target *url.URL, network DownloadNetwork, err error, now time.Time) {
	if health == nil || target == nil || !isSocketAccessDenied(err) {
		return
	}
	key := downloadAdapterKey{
		destination:    strings.ToLower(target.Scheme + "://" + target.Host),
		interfaceIndex: network.InterfaceIndex,
	}
	var adapterErr *adapterAccessDeniedError
	if !errors.As(err, &adapterErr) {
		err = &adapterAccessDeniedError{adapter: network.Name, err: err}
	}
	status, statusErr := currentWARPStatus()
	warpConflict := statusErr == nil && status.CloudflareWARPStateKnown && warpRouterConflictActive(status)
	cooldown := downloadAdapterCooldown
	if warpConflict {
		// Short WARP-tagged cooldown: avoid permanent poison and avoid hammering while conflict is active.
		cooldown = downloadWARPConflictCooldown
	}
	health.mu.Lock()
	if health.failures == nil {
		health.failures = make(map[downloadAdapterKey]downloadAdapterFailure)
	}
	for key, failure := range health.failures {
		if !now.Before(failure.until) {
			delete(health.failures, key)
		}
	}
	health.failures[key] = downloadAdapterFailure{
		until:         now.Add(cooldown),
		err:           err,
		warpConnected: warpConflict,
	}
	health.mu.Unlock()
}

func (health *downloadRouteHealth) clearWARPFailures() {
	if health == nil {
		return
	}
	health.mu.Lock()
	for key, failure := range health.failures {
		if failure.warpConnected {
			delete(health.failures, key)
		}
	}
	health.mu.Unlock()
}

func (health *downloadRouteHealth) markHealthy(target *url.URL, network DownloadNetwork) {
	if health == nil || target == nil {
		return
	}
	key := downloadAdapterKey{
		destination:    strings.ToLower(target.Scheme + "://" + target.Host),
		interfaceIndex: network.InterfaceIndex,
	}
	health.mu.Lock()
	delete(health.failures, key)
	health.mu.Unlock()
}
func (m *DownloadManager) healthyNetworks(target *url.URL, networks []DownloadNetwork) ([]DownloadNetwork, []error) {
	health := m.routeHealthStore()
	now := time.Now()
	available := make([]DownloadNetwork, 0, len(networks))
	var skipped []error
	for _, network := range networks {
		if err, unhealthy := health.failure(target, network, now); unhealthy {
			skipped = append(skipped, fmt.Errorf("temporarily skipping adapter %q for %s: %w", network.Name, target.Host, err))
			continue
		}
		available = append(available, network)
	}
	return available, skipped
}

func (m *DownloadManager) startRetryLoop() {
	m.mu.Lock()
	if m.closed || m.retryStarted {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.retryCancel = cancel
	m.retryStarted = true
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				networks, err := ListDownloadNetworks()
				if err != nil || len(networks) == 0 {
					continue
				}
				m.retryFailedDownloads(ctx, networks, now)
			}
		}
	}()
}

func (m *DownloadManager) retryFailedDownloads(ctx context.Context, networks []DownloadNetwork, now time.Time) {
	m.mu.RLock()
	tasks := make([]*downloadTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	m.mu.RUnlock()

	for _, task := range tasks {
		task.mu.Lock()
		eligible := task.state == "failed" && task.autoRetry && !now.Before(task.retryAfter)
		id := task.id
		task.mu.Unlock()
		if !eligible {
			continue
		}
		if _, err := m.resumeWithNetworksMode(ctx, id, networks, true); err != nil {
			log.Printf("[Downloads] Automatic retry for %s failed: %s", id, redactDiagnosticText(err.Error()))
		}
	}
}

func (m *DownloadManager) autoResumePaused(ctx context.Context) {
	m.mu.RLock()
	ids := make([]string, 0, len(m.tasks))
	for id, task := range m.tasks {
		task.mu.Lock()
		autoRetry := task.state == "failed" && task.autoRetry
		task.mu.Unlock()
		if autoRetry {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	if len(ids) == 0 {
		return
	}
	networks, err := ListDownloadNetworks()
	if err != nil || len(networks) == 0 {
		log.Printf("[Downloads] Automatic retries remain pending because no active network is available")
		return
	}
	for _, id := range ids {
		if _, err := m.resumeWithNetworksMode(ctx, id, networks, true); err != nil {
			log.Printf("[Downloads] Could not auto-resume %s: %s", id, redactDiagnosticText(err.Error()))
		}
	}
}

// ListDownloadNetworks returns active interfaces with a usable IPv4 address.
// Windows download sockets are pinned by both source address and interface index.
func ListDownloadNetworks() ([]DownloadNetwork, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	eligible, err := eligibleDownloadInterfaceIndices()
	if err != nil {
		return nil, err
	}

	var networks []DownloadNetwork
	for _, iface := range interfaces {
		if iface.Index <= 0 || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if eligible != nil {
			if _, ok := eligible[iface.Index]; !ok {
				continue
			}
		}
		if strings.Contains(strings.ToLower(iface.Name), "splixo") {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addresses {
			var address netip.Addr
			var subnet netip.Prefix
			switch value := raw.(type) {
			case *net.IPNet:
				address, _ = netip.ParseAddr(value.IP.String())
				if value.Mask != nil {
					prefixLength, _ := value.Mask.Size()
					if prefixLength >= 0 && address.Is4() {
						subnet = netip.PrefixFrom(address, prefixLength).Masked()
					}
				}
			case *net.IPAddr:
				address, _ = netip.ParseAddr(value.IP.String())
			}
			if !isUsableDownloadAddress(address) {
				continue
			}
			networks = append(networks, DownloadNetwork{
				InterfaceIndex: iface.Index,
				Name:           iface.Name,
				Address:        address.String(),
				MTU:            iface.MTU,
				subnet:         subnet,
			})
			break
		}
	}
	sort.Slice(networks, func(i, j int) bool {
		return networks[i].InterfaceIndex < networks[j].InterfaceIndex
	})
	return networks, nil
}

func isUsableDownloadAddress(address netip.Addr) bool {
	return address.IsValid() && address.Is4() && !address.IsLoopback() &&
		(address.IsGlobalUnicast() || address.IsLinkLocalUnicast())
}

func (m *DownloadManager) Start(ctx context.Context, rawURL string, interfaceIndices []int) (DownloadSnapshot, error) {
	return m.StartWithHeaders(ctx, rawURL, interfaceIndices, nil)
}

func (m *DownloadManager) Probe(ctx context.Context, rawURL string, interfaceIndices []int) (downloadProbe, error) {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return downloadProbe{}, errors.New("enter a valid HTTP or HTTPS download URL")
	}
	if len(interfaceIndices) < 1 {
		return downloadProbe{}, errors.New("select at least one active network")
	}
	networks, err := resolveDownloadNetworks(interfaceIndices)
	if err != nil {
		return downloadProbe{}, err
	}
	networks, skipped := m.healthyNetworks(parsed, networks)
	if len(networks) == 0 {
		if allErrorsAreAccessDenied(skipped) {
			probe, warpErr := probeWARPSystemRoute(ctx, parsed, nil)
			if warpErr == nil || errors.Is(warpErr, errDownloadRangeUnsupported) {
				return probe, nil
			}
			return downloadProbe{}, fmt.Errorf("selected adapters are blocked and a safe system route is unavailable: %w", warpErr)
		}
		return downloadProbe{}, fmt.Errorf("all selected adapters are temporarily unavailable for %s: %w", parsed.Host, errors.Join(skipped...))
	}
	results := probeDownloadNetworks(ctx, parsed, networks, nil)
	for _, result := range results {
		m.routeHealthStore().markUnhealthy(parsed, result.network, result.err, time.Now())
	}
	probe, err := selectDownloadProbe(results)
	if err == nil || !allProbeErrorsAreAccessDenied(results) {
		return probe, err
	}
	probe, warpErr := probeWARPSystemRoute(ctx, parsed, nil)
	if warpErr == nil || errors.Is(warpErr, errDownloadRangeUnsupported) {
		return probe, nil
	}
	return downloadProbe{}, fmt.Errorf("selected adapters are blocked and a safe system route is unavailable: %w", warpErr)
}

func selectDownloadProbe(results []downloadNetworkProbe) (downloadProbe, error) {
	var fallback *downloadProbe
	var probeErrors []error
	for _, result := range results {
		if result.err == nil {
			if result.probe.supportsRange {
				return result.probe, nil
			}
			if fallback == nil {
				fallback = &result.probe
			}
			continue
		}
		if errors.Is(result.err, errDownloadRangeUnsupported) {
			if fallback == nil {
				fallback = &result.probe
			}
			continue
		}
		probeErrors = append(probeErrors, fmt.Errorf("%s: %w", result.network.Name, result.err))
	}
	if fallback != nil {
		return *fallback, nil
	}
	if len(probeErrors) == 0 {
		return downloadProbe{}, errors.New("no selected adapter supports a usable HTTP download response")
	}
	return downloadProbe{}, fmt.Errorf("no selected adapter could probe this download: %w", errors.Join(probeErrors...))
}

func (m *DownloadManager) StartWithHeaders(ctx context.Context, rawURL string, interfaceIndices []int, rawHeaders map[string]string) (DownloadSnapshot, error) {
	return m.StartWithOptions(ctx, rawURL, interfaceIndices, rawHeaders, DownloadStartOptions{})
}

func (m *DownloadManager) StartWithOptions(ctx context.Context, rawURL string, interfaceIndices []int, rawHeaders map[string]string, options DownloadStartOptions) (DownloadSnapshot, error) {
	return m.startWithOptions(ctx, rawURL, interfaceIndices, rawHeaders, options, false)
}

func (m *DownloadManager) startWithOptions(ctx context.Context, rawURL string, interfaceIndices []int, rawHeaders map[string]string, options DownloadStartOptions, startPaused bool) (DownloadSnapshot, error) {
	m.mu.RLock()
	closed := m.closed
	defaultDirectory := m.outputDir
	m.mu.RUnlock()
	if closed {
		return DownloadSnapshot{}, errors.New("download manager is closed")
	}
	parsed, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return DownloadSnapshot{}, errors.New("enter a valid HTTP or HTTPS download URL")
	}
	options, err = normalizeDownloadStartOptions(options, defaultDirectory)
	if err != nil {
		return DownloadSnapshot{}, err
	}
	if !options.AllowDuplicate {
		filename := options.Filename
		if filename == "" {
			filename = safeDownloadFilename(parsed)
		}
		matches := m.FindDuplicates(parsed.String(), filename, options.ReplaceID)
		if len(matches) > 0 {
			return DownloadSnapshot{}, &duplicateTransferConflict{matches: matches}
		}
	}
	if len(interfaceIndices) < 1 {
		return DownloadSnapshot{}, errors.New("select at least one active network")
	}
	headers, err := validateDownloadHeaders(rawHeaders)
	if err != nil {
		return DownloadSnapshot{}, err
	}

	available, err := ListDownloadNetworks()
	if err != nil {
		return DownloadSnapshot{}, err
	}
	wanted := make(map[int]struct{}, len(interfaceIndices))
	for _, index := range interfaceIndices {
		if _, exists := wanted[index]; exists {
			return DownloadSnapshot{}, fmt.Errorf("network interface %d is selected more than once", index)
		}
		wanted[index] = struct{}{}
	}
	var selected []DownloadNetwork
	seenAddresses := make(map[string]struct{}, len(interfaceIndices))
	for _, network := range available {
		if _, ok := wanted[network.InterfaceIndex]; ok {
			if _, duplicate := seenAddresses[network.Address]; duplicate {
				return DownloadSnapshot{}, errors.New("selected adapters have the same IPv4 address")
			}
			seenAddresses[network.Address] = struct{}{}
			selected = append(selected, network)
			delete(wanted, network.InterfaceIndex)
		}
	}
	if len(wanted) != 0 {
		return DownloadSnapshot{}, errors.New("one or more selected networks are no longer active")
	}
	return m.startWithNetworksAndHeadersAndOptionsMode(ctx, parsed, selected, headers, options, startPaused)
}

func (m *DownloadManager) StartPaused(ctx context.Context, rawURL string, interfaceIndices []int, rawHeaders map[string]string) (DownloadSnapshot, error) {
	return m.StartPausedWithOptions(ctx, rawURL, interfaceIndices, rawHeaders, DownloadStartOptions{})
}

func (m *DownloadManager) StartPausedWithOptions(ctx context.Context, rawURL string, interfaceIndices []int, rawHeaders map[string]string, options DownloadStartOptions) (DownloadSnapshot, error) {
	return m.startWithOptions(ctx, rawURL, interfaceIndices, rawHeaders, options, true)
}

func (m *DownloadManager) startWithNetworks(ctx context.Context, target *url.URL, networks []DownloadNetwork) (DownloadSnapshot, error) {
	return m.startWithNetworksAndHeaders(ctx, target, networks, nil)
}

func (m *DownloadManager) startWithNetworksAndHeaders(ctx context.Context, target *url.URL, networks []DownloadNetwork, headers http.Header) (DownloadSnapshot, error) {
	return m.startWithNetworksAndHeadersAndOptions(ctx, target, networks, headers, DownloadStartOptions{})
}

func (m *DownloadManager) startWithNetworksAndHeadersAndOptions(ctx context.Context, target *url.URL, networks []DownloadNetwork, headers http.Header, options DownloadStartOptions) (DownloadSnapshot, error) {
	return m.startWithNetworksAndHeadersAndOptionsMode(ctx, target, networks, headers, options, false)
}

func (m *DownloadManager) startWithNetworksAndHeadersAndOptionsMode(ctx context.Context, target *url.URL, networks []DownloadNetwork, headers http.Header, options DownloadStartOptions, startPaused bool) (DownloadSnapshot, error) {
	var err error
	options, err = normalizeDownloadStartOptions(options, m.outputDir)
	if err != nil {
		return DownloadSnapshot{}, err
	}
	if len(networks) < 1 {
		return DownloadSnapshot{}, errors.New("at least one active network is required")
	}
	originalNetworks := append([]DownloadNetwork(nil), networks...)
	var skippedNetworks []error
	networks, skippedNetworks = m.healthyNetworks(target, networks)
	var probeResults []downloadNetworkProbe
	singlePath := false
	if len(networks) == 0 {
		if !allErrorsAreAccessDenied(skippedNetworks) {
			return DownloadSnapshot{}, fmt.Errorf("all selected adapters are temporarily unavailable for %s: %w", target.Host, errors.Join(skippedNetworks...))
		}
		probe, warpErr := probeWARPSystemRoute(ctx, target, headers)
		if warpErr != nil && !errors.Is(warpErr, errDownloadRangeUnsupported) {
			return DownloadSnapshot{}, fmt.Errorf("selected adapters are blocked and a safe system route is unavailable: %w", warpErr)
		}
		networks = []DownloadNetwork{singlePathDownloadNetwork()}
		probeResults = []downloadNetworkProbe{{network: networks[0], probe: probe, err: warpErr}}
		singlePath = true
	} else {
		seenAddresses := make(map[string]struct{}, len(networks))
		for _, network := range networks {
			address, err := netip.ParseAddr(network.Address)
			if err != nil || !address.Is4() || address.IsUnspecified() {
				return DownloadSnapshot{}, fmt.Errorf("network %q has no usable IPv4 address", network.Name)
			}
			if _, duplicate := seenAddresses[address.String()]; duplicate {
				return DownloadSnapshot{}, errors.New("selected adapters have the same IPv4 address")
			}
			seenAddresses[address.String()] = struct{}{}
		}
		probeResults = probeDownloadNetworks(ctx, target, networks, headers)
		if allProbeErrorsAreAccessDenied(probeResults) {
			probe, warpErr := probeWARPSystemRoute(ctx, target, headers)
			if warpErr == nil || errors.Is(warpErr, errDownloadRangeUnsupported) {
				networks = []DownloadNetwork{singlePathDownloadNetwork()}
				probeResults = []downloadNetworkProbe{{network: networks[0], probe: probe, err: warpErr}}
				singlePath = true
			}
		}
	}

	rangedNetworks := make([]DownloadNetwork, 0, len(networks))
	rangedResults := make([]downloadNetworkProbe, 0, len(networks))
	streamNetworks := make([]downloadNetworkProbe, 0, len(networks))
	var probeErrors []error
	for _, result := range probeResults {
		if result.network.InterfaceIndex > 0 {
			m.routeHealthStore().markUnhealthy(target, result.network, result.err, time.Now())
		}
		if errors.Is(result.err, errDownloadRangeUnsupported) {
			streamNetworks = append(streamNetworks, result)
			continue
		}
		if result.err != nil {
			probeErrors = append(probeErrors, fmt.Errorf("%s cannot reach this download: %w", result.network.Name, result.err))
			continue
		}
		rangedNetworks = append(rangedNetworks, result.network)
		rangedResults = append(rangedResults, result)
	}
	if len(rangedNetworks) == 0 {
		if len(streamNetworks) > 0 {
			streamCandidates := []DownloadNetwork{streamNetworks[0].network}
			for _, candidate := range streamNetworks[1:] {
				if candidate.probe.size == streamNetworks[0].probe.size &&
					sameDownloadRepresentation(
						streamNetworks[0].probe.etag,
						streamNetworks[0].probe.lastModified,
						candidate.probe.etag,
						candidate.probe.lastModified,
					) {
					streamCandidates = append(streamCandidates, candidate.network)
				}
			}
			return m.startSingleAdapterFallback(target, streamCandidates, headers, streamNetworks[0].probe, options, startPaused, originalNetworks, singlePath)
		}
		if len(probeErrors) == 0 {
			return DownloadSnapshot{}, errors.New("no selected adapter supports a usable HTTP download response")
		}
		return DownloadSnapshot{}, fmt.Errorf("no selected adapter can reach this download: %w", errors.Join(probeErrors...))
	}
	size := rangedResults[0].probe.size
	filename := rangedResults[0].probe.filename
	etag := rangedResults[0].probe.etag
	lastModified := rangedResults[0].probe.lastModified
	compatibleNetworks := []DownloadNetwork{rangedResults[0].network}
	for _, result := range rangedResults[1:] {
		if result.probe.size != size {
			continue
		}
		if !sameDownloadRepresentation(etag, lastModified, result.probe.etag, result.probe.lastModified) {
			continue
		}
		if filename == "" && result.probe.filename != "" {
			filename = result.probe.filename
		}
		compatibleNetworks = append(compatibleNetworks, result.network)
	}
	networks = compatibleNetworks
	if size <= 0 {
		return DownloadSnapshot{}, errors.New("download server did not report a positive file size")
	}
	if filename == "" {
		filename = safeDownloadFilename(target)
	}
	if options.Filename != "" {
		filename = options.Filename
	}
	filename = sanitizeDownloadFilename(filename)

	if err := os.MkdirAll(options.OutputDirectory, 0755); err != nil {
		return DownloadSnapshot{}, fmt.Errorf("create download folder: %w", err)
	}
	id, err := newDownloadID()
	if err != nil {
		return DownloadSnapshot{}, fmt.Errorf("create download ID: %w", err)
	}
	finalPath, replaceTo, err := m.reserveStartPath(options.OutputDirectory, filename, id, options.ReplaceID)
	if err != nil {
		return DownloadSnapshot{}, err
	}
	partPath := finalPath + "." + id + ".part"
	file, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		m.releaseOutputPath(finalPath)
		return DownloadSnapshot{}, fmt.Errorf("create partial download: %w", err)
	}
	if err := file.Truncate(size); err != nil {
		_ = file.Close()
		_ = os.Remove(partPath)
		m.releaseOutputPath(finalPath)
		return DownloadSnapshot{}, fmt.Errorf("prepare download file: %w", err)
	}

	taskCtx, cancel := context.WithCancel(context.Background())
	chunkSize := max(int64(1), min(int64(maxDownloadChunkSize), (size+int64(len(networks)*downloadWorkersPerNetwork)-1)/int64(len(networks)*downloadWorkersPerNetwork)))
	state := "downloading"
	if startPaused {
		state = "paused"
	}
	task := &downloadTask{
		id:               id,
		name:             filename,
		addedAt:          time.Now(),
		state:            state,
		size:             size,
		file:             file,
		partPath:         partPath,
		final:            finalPath,
		target:           target.String(),
		etag:             etag,
		modified:         lastModified,
		replaceID:        options.ReplaceID,
		replaceTo:        replaceTo,
		headers:          headers.Clone(),
		resumePath:       filepath.Join(m.resumeDir, id+".json"),
		ctx:              taskCtx,
		cancel:           cancel,
		chunkSize:        chunkSize,
		completed:        make([]bool, (size+chunkSize-1)/chunkSize),
		lastSample:       time.Now(),
		networks:         make([]*downloadNetworkMeter, len(networks)),
		fallbackNetworks: originalNetworks,
		routeHealth:      m.routeHealthStore(),
		singlePath:       atomic.Bool{},
	}
	task.singlePath.Store(singlePath)
	for i, network := range networks {
		task.networks[i] = &downloadNetworkMeter{network: network, lastSample: task.lastSample}
	}

	err = withUniqueTransferCreate(
		m.creationLocks(),
		task.target,
		task.name,
		options.ReplaceID,
		options.AllowDuplicate,
		m.FindDuplicates,
		func() error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.closed {
				return errors.New("download manager is closed")
			}
			if err := task.persistResumeState(); err != nil {
				return err
			}
			m.tasks[id] = task
			if !startPaused {
				m.wg.Add(1)
			}
			return nil
		},
	)
	if err != nil {
		cancel()
		_ = file.Close()
		_ = os.Remove(partPath)
		m.releaseOutputPath(finalPath)
		return DownloadSnapshot{}, err
	}
	if !startPaused {
		go func() {
			defer m.wg.Done()
			m.run(task, target)
		}()
	}
	return task.snapshot(), nil
}

func sameDownloadRepresentation(leftETag, leftModified, rightETag, rightModified string) bool {
	if leftETag != "" || rightETag != "" {
		if leftETag == rightETag && leftETag != "" {
			return leftModified == "" || rightModified == "" || leftModified == rightModified
		}
		return leftModified != "" && leftModified == rightModified
	}
	if leftModified != "" || rightModified != "" {
		return leftModified == rightModified
	}
	return true
}

func canReuseDownloadProgress(oldURL, newURL, oldETag, oldModified, newETag, newModified string) bool {
	return strongETagMatches(oldETag, newETag)
}

func strongETagMatches(left, right string) bool {
	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	return left != "" && right != "" && !strings.HasPrefix(strings.ToUpper(left), "W/") && left == right
}

func probeRangedURL(ctx context.Context, target *url.URL, network DownloadNetwork, headers http.Header) (downloadProbe, error) {
	client, err := newBoundHTTPClient(network)
	if err != nil {
		return downloadProbe{}, err
	}
	defer client.CloseIdleConnections()
	return probeRangedURLWithClient(ctx, target, client, headers)
}

func probeRangedURLWithClient(ctx context.Context, target *url.URL, client *http.Client, headers http.Header) (downloadProbe, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return downloadProbe{}, err
	}
	request.Header.Set("Range", "bytes=0-0")
	setDownloadRequestHeaders(request, headers)
	request.Header.Set("Accept-Encoding", "identity")
	response, err := doDownloadRequest(client, request)
	if err != nil {
		return downloadProbe{}, err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Downloads] Close range probe response: %s", redactDiagnosticText(err.Error()))
		}
	}()
	if response.StatusCode != http.StatusPartialContent {
		if response.StatusCode == http.StatusRequestedRangeNotSatisfiable || response.StatusCode == http.StatusOK {
			size := response.ContentLength
			if response.StatusCode == http.StatusRequestedRangeNotSatisfiable {
				if total, ok := parseUnsatisfiedContentRange(response.Header.Get("Content-Range")); ok {
					size = total
				}
			}
			return downloadProbe{
				size:         size,
				filename:     responseFilename(response.Header, target),
				etag:         response.Header.Get("ETag"),
				lastModified: response.Header.Get("Last-Modified"),
			}, errDownloadRangeUnsupported
		}
		// Some non-resumable servers (notably Google Drive multi-part ZIPs)
		// reject a byte-range probe with HTTP 400 instead of answering 200 or
		// 416. Probe once more without Range to collect size/name metadata, then
		// signal single-stream fallback instead of failing the download.
		if response.StatusCode == http.StatusBadRequest ||
			response.StatusCode == http.StatusMethodNotAllowed ||
			response.StatusCode == http.StatusNotImplemented {
			_ = response.Body.Close()
			return probeRangedFallbackWithoutRange(ctx, target, client, headers)
		}
		return downloadProbe{}, downloadHTTPError(
			response.StatusCode,
			fmt.Sprintf("server did not honor byte ranges (HTTP %d)", response.StatusCode),
		)
	}
	size, err := parseContentRange(response.Header.Get("Content-Range"), 0, 0)
	if err != nil {
		return downloadProbe{}, err
	}
	if response.ContentLength >= 0 && response.ContentLength != 1 {
		return downloadProbe{}, errors.New("server returned an invalid one-byte range probe")
	}
	var probe [1]byte
	if _, err := io.ReadFull(response.Body, probe[:]); err != nil {
		return downloadProbe{}, err
	}
	return downloadProbe{
		size:          size,
		filename:      responseFilename(response.Header, target),
		etag:          response.Header.Get("ETag"),
		lastModified:  response.Header.Get("Last-Modified"),
		supportsRange: true,
	}, nil
}

// probeRangedFallbackWithoutRange retries a download metadata probe without a
// Range header after the server rejected byte ranges with an error status. The
// returned errDownloadRangeUnsupported routes the manager into the existing
// single-stream fallback path.
func probeRangedFallbackWithoutRange(ctx context.Context, target *url.URL, client *http.Client, headers http.Header) (downloadProbe, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return downloadProbe{}, err
	}
	setDownloadRequestHeaders(request, headers)
	request.Header.Set("Accept-Encoding", "identity")
	response, err := doDownloadRequest(client, request)
	if err != nil {
		return downloadProbe{}, err
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			log.Printf("[Downloads] Close fallback probe response: %s", redactDiagnosticText(closeErr.Error()))
		}
	}()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return downloadProbe{}, downloadHTTPError(
			response.StatusCode,
			fmt.Sprintf("server did not honor byte ranges (HTTP %d)", response.StatusCode),
		)
	}
	size := response.ContentLength
	if size < 0 {
		size = 0
	}
	return downloadProbe{
		size:         size,
		filename:     responseFilename(response.Header, target),
		etag:         response.Header.Get("ETag"),
		lastModified: response.Header.Get("Last-Modified"),
	}, errDownloadRangeUnsupported
}

func singlePathDownloadNetwork() DownloadNetwork {
	return DownloadNetwork{Name: "Single path"}
}

func probeWARPSystemRoute(ctx context.Context, target *url.URL, headers http.Header) (downloadProbe, error) {
	client, err := newWARPSystemRouteHTTPClient()
	if err != nil {
		return downloadProbe{}, err
	}
	defer client.CloseIdleConnections()
	probe, err := probeRangedURLWithClient(ctx, target, client, headers)
	if err == nil || errors.Is(err, errDownloadRangeUnsupported) {
		probe.singlePath = true
	}
	return probe, err
}

func allProbeErrorsAreAccessDenied(results []downloadNetworkProbe) bool {
	if len(results) == 0 {
		return false
	}
	for _, result := range results {
		if !isSocketAccessDenied(result.err) {
			return false
		}
	}
	return true
}

func allErrorsAreAccessDenied(errs []error) bool {
	if len(errs) == 0 {
		return false
	}
	for _, err := range errs {
		if !isSocketAccessDenied(err) {
			return false
		}
	}
	return true
}

func isWARPRouteUnavailable(err error) bool {
	return errors.Is(err, errWARPNotConfirmed) ||
		errors.Is(err, errDestinationNotViaWARP) ||
		errors.Is(err, errWARPRouteLookupUnavailable)
}

func (m *DownloadManager) restoreBoundNetworksAfterPreflight(task *downloadTask, target *url.URL) bool {
	status, statusErr := currentWARPStatus()
	// Guard: do not restore/re-bind into an active WARP conflict (connected or connecting).
	if statusErr != nil || !status.CloudflareWARPStateKnown || warpRouterConflictActive(status) {
		return false
	}
	task.mu.Lock()
	networks := append([]DownloadNetwork(nil), task.fallbackNetworks...)
	oldSize, oldETag, oldModified, wasStreaming := task.size, task.etag, task.modified, task.streaming
	task.mu.Unlock()
	if len(networks) == 0 {
		return false
	}

	results := probeDownloadNetworks(task.ctx, target, networks, task.headers)
	var candidates []downloadNetworkProbe
	for _, result := range results {
		if result.err != nil && !errors.Is(result.err, errDownloadRangeUnsupported) {
			task.routeHealth.markUnhealthy(target, result.network, result.err, time.Now())
			continue
		}
		if result.probe.size <= 0 {
			continue
		}
		task.routeHealth.markHealthy(target, result.network)
		candidates = append(candidates, result)
	}
	if len(candidates) == 0 {
		return false
	}

	primary := candidates[0]
	canReuse := !wasStreaming && primary.probe.supportsRange &&
		resumeContinuityMatches(oldSize, oldETag, oldModified,
			primary.probe.size, primary.probe.etag, primary.probe.lastModified)
	selected := []DownloadNetwork{primary.network}
	if canReuse {
		selected = selected[:0]
		for _, candidate := range candidates {
			if candidate.probe.supportsRange &&
				sameDownloadRepresentation(primary.probe.etag, primary.probe.lastModified,
					candidate.probe.etag, candidate.probe.lastModified) {
				selected = append(selected, candidate.network)
			}
		}
	} else if err := resetDownloadProgress(task, primary.probe.size, primary.probe.etag, primary.probe.lastModified); err != nil {
		return false
	}

	now := time.Now()
	task.mu.Lock()
	task.networks = make([]*downloadNetworkMeter, len(selected))
	for index, network := range selected {
		task.networks[index] = &downloadNetworkMeter{network: network, lastSample: now}
	}
	task.streaming = !primary.probe.supportsRange
	task.rangeCtx = nil
	task.singlePath.Store(false)
	task.mu.Unlock()
	resetDownloadRangeCursor(task)
	return true
}

func probeBoundNetworksAvailable(task *downloadTask, target *url.URL) bool {
	task.mu.Lock()
	networks := append([]DownloadNetwork(nil), task.fallbackNetworks...)
	task.mu.Unlock()
	if len(networks) == 0 {
		return false
	}
	available := false
	for _, result := range probeDownloadNetworks(task.ctx, target, networks, task.headers) {
		if result.err == nil || errors.Is(result.err, errDownloadRangeUnsupported) {
			available = available || result.probe.size > 0
			task.routeHealth.markHealthy(target, result.network)
		} else {
			task.routeHealth.markUnhealthy(target, result.network, result.err, time.Now())
		}
	}
	return available
}

func resetDownloadRangeCursor(task *downloadTask) {
	task.nextChunk.Store(0)
	task.downloaded.Store(task.completedBytes())
	task.progressMu.Lock()
	task.rangeProgress = make(map[int64]int64)
	task.progressMu.Unlock()
}

func probeDownloadNetworks(ctx context.Context, target *url.URL, networks []DownloadNetwork, headers http.Header) []downloadNetworkProbe {
	results := make([]downloadNetworkProbe, len(networks))
	var probes sync.WaitGroup
	for index, network := range networks {
		probes.Add(1)
		go func(index int, network DownloadNetwork) {
			defer probes.Done()
			probe, err := probeRangedURL(ctx, target, network, headers)
			results[index] = downloadNetworkProbe{network: network, probe: probe, err: err}
		}(index, network)
	}
	probes.Wait()
	return results
}

func parseUnsatisfiedContentRange(value string) (int64, bool) {
	const prefix = "bytes */"
	if !strings.HasPrefix(value, prefix) {
		return 0, false
	}
	total, err := strconv.ParseInt(strings.TrimPrefix(value, prefix), 10, 64)
	return total, err == nil && total > 0
}

func validateDownloadHeaders(raw map[string]string) (http.Header, error) {
	headers := make(http.Header)
	for name, value := range raw {
		canonicalName := ""
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "cookie":
			if len(value) > 8192 {
				return nil, errors.New("browser cookie header exceeds the 8 KiB limit")
			}
			canonicalName = "Cookie"
		case "user-agent":
			if len(value) > 1024 {
				return nil, errors.New("browser user-agent exceeds the 1 KiB limit")
			}
			canonicalName = "User-Agent"
		case "referer":
			if len(value) > 4096 {
				return nil, errors.New("browser referer exceeds the 4 KiB limit")
			}
			canonicalName = "Referer"
		case "authorization":
			if len(value) > 8192 {
				return nil, errors.New("browser authorization header exceeds the 8 KiB limit")
			}
			canonicalName = "Authorization"
		default:
			return nil, fmt.Errorf("browser download header %q is not allowed", name)
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("browser download header %q contains invalid line breaks", name)
		}
		for _, character := range value {
			if (character < 0x20 && character != '\t') || character == 0x7f {
				return nil, fmt.Errorf("browser download header %q contains invalid control characters", name)
			}
		}
		if _, exists := headers[canonicalName]; exists {
			return nil, fmt.Errorf("browser download header %q was provided more than once", canonicalName)
		}
		headers.Set(canonicalName, value)
	}
	return headers, nil
}

func setDownloadRequestHeaders(request *http.Request, headers http.Header) {
	request.Header.Set("User-Agent", "Splixo/1.0")
	for _, name := range []string{"Cookie", "User-Agent", "Referer", "Authorization"} {
		if value := headers.Get(name); value != "" {
			request.Header.Set(name, value)
		}
	}
}

func isSocketAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EACCES) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == syscall.Errno(10013) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "access permissions") || strings.Contains(message, "wsaeacces")
}

func userFacingDownloadError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errWARPNotConfirmed) || errors.Is(err, errDestinationNotViaWARP) ||
		errors.Is(err, errWARPRouteLookupUnavailable) {
		return "Selected adapters could not reach the download, and a safe single-path route was unavailable."
	}
	if isSocketAccessDenied(err) {
		return formatAdapterAccessDenied(err)
	}
	return redactDiagnosticText(err.Error())
}

func newBoundHTTPClient(network DownloadNetwork) (*http.Client, error) {
	address, err := netip.ParseAddr(network.Address)
	if err != nil || !address.Is4() || address.IsUnspecified() {
		return nil, fmt.Errorf("invalid local IPv4 address %q", network.Address)
	}
	if network.InterfaceIndex <= 0 {
		return nil, fmt.Errorf("invalid interface index %d for network %q", network.InterfaceIndex, network.Name)
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		LocalAddr: &net.TCPAddr{IP: net.IP(address.AsSlice())},
		Control: func(_, _ string, raw syscall.RawConn) error {
			if err := bindTCPInterface(raw, network.InterfaceIndex); err != nil {
				return fmt.Errorf("bind selected adapter %q: %w", network.Name, err)
			}
			return nil
		},
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, remoteAddress string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, "tcp4", remoteAddress)
			if err != nil {
				if isSocketAccessDenied(err) {
					return nil, &adapterAccessDeniedError{adapter: network.Name, err: err}
				}
				return nil, fmt.Errorf("connect via adapter %q: %w", network.Name, err)
			}
			return conn, nil
		},
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   downloadWorkersPerNetwork,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 45 * time.Second,
	}
	return &http.Client{Transport: transport}, nil
}

type downloadIdleTimeoutBody struct {
	io.ReadCloser
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timer   *time.Timer
	timeout time.Duration
}

func doDownloadRequest(client *http.Client, request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(request.Context())
	response, err := client.Do(request.WithContext(ctx))
	if err != nil {
		cancel(nil)
		return nil, err
	}
	idleTimeout := downloadReadIdleTimeout
	response.Body = &downloadIdleTimeoutBody{
		ReadCloser: response.Body,
		ctx:        ctx,
		cancel:     cancel,
		timeout:    idleTimeout,
		timer: time.AfterFunc(idleTimeout, func() {
			cancel(errDownloadReadIdle)
		}),
	}
	return response, nil
}

func (body *downloadIdleTimeoutBody) Read(buffer []byte) (int, error) {
	n, err := body.ReadCloser.Read(buffer)
	if n > 0 && context.Cause(body.ctx) == nil {
		body.timer.Reset(body.timeout)
	}
	if errors.Is(context.Cause(body.ctx), errDownloadReadIdle) {
		return n, errDownloadReadIdle
	}
	return n, err
}

func (body *downloadIdleTimeoutBody) Close() error {
	body.timer.Stop()
	body.cancel(nil)
	return body.ReadCloser.Close()
}

func (m *DownloadManager) run(task *downloadTask, target *url.URL) {
	defer m.releaseOutputPath(task.final)
	task.routeHealth = m.routeHealthStore()
	if task.streaming {
		m.runSingleAdapterFallback(task, target)
		return
	}
	rangeCtx, cancelRanges := context.WithCancel(task.ctx)
	task.rangeCtx = rangeCtx
	defer cancelRanges()
	boundModeSwitch := make(chan struct{}, 1)
	if task.singlePath.Load() {
		go func() {
			ticker := time.NewTicker(downloadAdapterCooldown)
			defer ticker.Stop()
			for {
				select {
				case <-rangeCtx.Done():
					return
				case <-ticker.C:
					if probeBoundNetworksAvailable(task, target) {
						select {
						case boundModeSwitch <- struct{}{}:
						default:
						}
						cancelRanges()
						return
					}
				}
			}
		}()
	}

	var workers sync.WaitGroup
	var failureOnce sync.Once
	failure := make(chan error, 1)

	fail := func(err error) {
		failureOnce.Do(func() {
			failure <- err
			if errors.Is(err, errDownloadRangeUnsupported) || isAllAdaptersAccessDenied(err) ||
				(task.singlePath.Load() && isWARPRouteUnavailable(err)) {
				cancelRanges()
			} else {
				task.cancel()
			}
		})
	}

	routes := make([]downloadRangeRoute, 0, len(task.networks))
	for _, meter := range task.networks {
		var client *http.Client
		var err error
		if task.singlePath.Load() {
			client, err = newWARPSystemRouteHTTPClient()
		} else {
			client, err = newBoundHTTPClient(meter.network)
		}
		if err != nil {
			fail(err)
			continue
		}
		routes = append(routes, downloadRangeRoute{client: client, meter: meter})
	}
	defer func() {
		for _, route := range routes {
			route.client.CloseIdleConnections()
		}
	}()

	for routeIndex := range routes {
		for i := 0; i < downloadWorkersPerNetwork; i++ {
			workers.Add(1)
			go func(primaryIndex int) {
				defer workers.Done()
				for {
					if rangeCtx.Err() != nil {
						return
					}
					chunk := task.nextChunk.Add(1) - 1
					start := chunk * task.chunkSize
					if start >= task.size {
						return
					}
					task.mu.Lock()
					completed := task.completed[chunk]
					task.mu.Unlock()
					if completed {
						continue
					}
					end := min(start+task.chunkSize-1, task.size-1)
					if err := task.fetchRangeWithFallback(routes, primaryIndex, target, start, end); err != nil {
						if rangeCtx.Err() == nil {
							fail(err)
						}
						return
					}
					if err := task.completeChunk(chunk); err != nil {
						fail(err)
						return
					}
					task.clearRangeProgress(chunk)
				}

			}(routeIndex)
		}
	}

	workers.Wait()
	task.downloaded.Store(task.completedBytes())
	select {
	case <-boundModeSwitch:
		if !m.restoreBoundNetworksAfterPreflight(task, target) {
			resetDownloadRangeCursor(task)
		}
		m.run(task, target)
		return
	default:
	}
	if len(failure) > 0 {
		err := <-failure
		if isAllAdaptersAccessDenied(err) {
			// Avoid mid-handshake/transition leaks: while WARP is Connecting, do not
			// emit fallback state or tear down/restore; pause and let caller retry after state settles.
			if status, statusErr := currentWARPStatus(); statusErr == nil && status.CloudflareWARPStateKnown && status.CloudflareWARPConnecting {
				m.finish(task, "paused", errors.New("cloudflare WARP is connecting; download paused until the connection stabilizes"))
				return
			}
			err = m.recoverDownloadWithWARPSystemRoute(task, target)
			if err != nil {
				if isWARPRouteUnavailable(err) && m.restoreBoundNetworksAfterPreflight(task, target) {
					m.run(task, target)
					return
				}
				if task.ctx.Err() != nil {
					m.finish(task, "paused", nil)
				} else {
					m.finish(task, "failed", err)
				}
				return
			}
		} else if task.singlePath.Load() && isWARPRouteUnavailable(err) &&
			m.restoreBoundNetworksAfterPreflight(task, target) {
			m.run(task, target)
			return
		} else if !errors.Is(err, errDownloadRangeUnsupported) {
			m.finish(task, "failed", err)
			return
		} else {
			task.downloaded.Store(task.completedBytes())
			err = m.recoverDownloadWithStream(task, target)
			if err != nil {
				if task.ctx.Err() != nil {
					m.finish(task, "paused", nil)
				} else {
					m.finish(task, "failed", err)
				}
				return
			}
		}
	}
	if task.ctx.Err() != nil {
		m.finish(task, "paused", nil)
		return
	}
	if task.downloaded.Load() != task.size {
		m.finish(task, "failed", fmt.Errorf("download incomplete: received %d of %d bytes", task.downloaded.Load(), task.size))
		return
	}
	if err := task.file.Sync(); err != nil {
		m.finish(task, "failed", fmt.Errorf("flush download: %w", err))
		return
	}
	sha256sum, actualSize, err := calculateDownloadSHA256(task.partPath)
	if err != nil {
		m.finish(task, "failed", fmt.Errorf("verify downloaded file: %w", err))
		return
	}
	if actualSize != task.size {
		m.finish(task, "failed", fmt.Errorf("download size mismatch after verification: got %d, want %d", actualSize, task.size))
		return
	}
	task.mu.Lock()
	task.sha256 = sha256sum
	task.mu.Unlock()
	if err := task.file.Close(); err != nil {
		m.finish(task, "failed", fmt.Errorf("close download: %w", err))
		return
	}
	if err := os.Rename(task.partPath, task.final); err != nil {
		m.finish(task, "failed", fmt.Errorf("save completed download: %w", err))
		return
	}
	if err := m.finalizeReplacement(task); err != nil {
		m.finish(task, "failed", err)
		return
	}
	task.mu.Lock()
	task.file = nil
	task.mu.Unlock()
	m.finish(task, "completed", nil)
}

func (m *DownloadManager) startSingleAdapterFallback(target *url.URL, networks []DownloadNetwork, headers http.Header, probe downloadProbe, options DownloadStartOptions, startPaused bool, fallbackNetworks []DownloadNetwork, singlePath bool) (DownloadSnapshot, error) {
	if startPaused && probe.size <= 0 {
		return DownloadSnapshot{}, errors.New("this server does not report a file size, so the download cannot be queued for later")
	}
	if err := os.MkdirAll(options.OutputDirectory, 0755); err != nil {
		return DownloadSnapshot{}, fmt.Errorf("create download folder: %w", err)
	}
	id, err := newDownloadID()
	if err != nil {
		return DownloadSnapshot{}, fmt.Errorf("create download ID: %w", err)
	}
	filename := probe.filename
	if filename == "" {
		filename = safeDownloadFilename(target)
	}
	if options.Filename != "" {
		filename = options.Filename
	}
	filename = sanitizeDownloadFilename(filename)
	finalPath, replaceTo, err := m.reserveStartPath(options.OutputDirectory, filename, id, options.ReplaceID)
	if err != nil {
		return DownloadSnapshot{}, err
	}
	partPath := finalPath + "." + id + ".part"
	file, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		m.releaseOutputPath(finalPath)
		return DownloadSnapshot{}, fmt.Errorf("create partial download: %w", err)
	}

	taskCtx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	state := "downloading"
	if startPaused {
		state = "paused"
	}
	var resumePath string
	if probe.size > 0 {
		resumePath = filepath.Join(m.resumeDir, id+".json")
	}
	task := &downloadTask{
		id:               id,
		name:             filename,
		addedAt:          now,
		state:            state,
		size:             probe.size,
		file:             file,
		partPath:         partPath,
		final:            finalPath,
		target:           target.String(),
		etag:             probe.etag,
		modified:         probe.lastModified,
		replaceID:        options.ReplaceID,
		replaceTo:        replaceTo,
		headers:          headers.Clone(),
		resumePath:       resumePath,
		ctx:              taskCtx,
		cancel:           cancel,
		streaming:        true,
		chunkSize:        maxDownloadChunkSize,
		lastSample:       now,
		routeHealth:      m.routeHealthStore(),
		networks:         make([]*downloadNetworkMeter, len(networks)),
		fallbackNetworks: append([]DownloadNetwork(nil), fallbackNetworks...),
	}
	task.singlePath.Store(singlePath)
	for index, network := range networks {
		task.networks[index] = &downloadNetworkMeter{network: network, lastSample: now}
	}
	if probe.size > 0 {
		task.completed = make([]bool, (probe.size+task.chunkSize-1)/task.chunkSize)
		if err := file.Truncate(probe.size); err != nil {
			cancel()
			_ = file.Close()
			_ = os.Remove(partPath)
			m.releaseOutputPath(finalPath)
			return DownloadSnapshot{}, fmt.Errorf("prepare streamed download: %w", err)
		}
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		_ = file.Close()
		_ = os.Remove(partPath)
		m.releaseOutputPath(finalPath)
		return DownloadSnapshot{}, errors.New("download manager is closed")
	}
	if probe.size > 0 {
		if err := task.persistResumeState(); err != nil {
			m.mu.Unlock()
			cancel()
			_ = file.Close()
			_ = os.Remove(partPath)
			m.releaseOutputPath(finalPath)
			return DownloadSnapshot{}, err
		}
	}
	m.tasks[id] = task
	if !startPaused {
		m.wg.Add(1)
	}
	m.mu.Unlock()
	if !startPaused {
		go func() {
			defer m.wg.Done()
			m.run(task, target)
		}()
	}
	return task.snapshot(), nil
}

func (m *DownloadManager) runSingleAdapterFallback(task *downloadTask, target *url.URL) {
	response, client, network, err := m.openBoundStreamResponse(task, target)
	if err != nil {
		if task.singlePath.Load() && m.restoreBoundNetworksAfterPreflight(task, target) {
			m.run(task, target)
			return
		}
		if task.ctx.Err() != nil {
			m.finish(task, "paused", nil)
		} else {
			m.finish(task, "failed", fmt.Errorf("start single-adapter download: %w", err))
		}
		return
	}
	defer client.CloseIdleConnections()
	task.mu.Lock()
	task.networks = []*downloadNetworkMeter{network}
	task.mu.Unlock()
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Downloads] Close single-adapter response: %s", redactDiagnosticText(err.Error()))
		}
	}()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		m.finish(task, "failed", downloadHTTPError(
			response.StatusCode,
			fmt.Sprintf("server rejected the single-adapter download (HTTP %d)", response.StatusCode),
		))
		return
	}
	expectedSize := response.ContentLength
	task.mu.Lock()
	if task.size > 0 && expectedSize >= 0 && task.size != expectedSize {
		task.mu.Unlock()
		m.finish(task, "failed", changedDownloadRepresentationError("server changed the file size after the download probe"))
		return
	}
	if expectedSize < 0 {
		expectedSize = task.size
	} else {
		task.size = expectedSize
	}
	task.etag = response.Header.Get("ETag")
	task.modified = response.Header.Get("Last-Modified")
	if task.size > 0 {
		if err := task.file.Truncate(task.size); err != nil {
			task.mu.Unlock()
			m.finish(task, "failed", fmt.Errorf("prepare streamed download: %w", err))
			return
		}
		if task.chunkSize <= 0 {
			task.chunkSize = maxDownloadChunkSize
		}
		if task.resumePath == "" {
			task.resumePath = filepath.Join(m.resumeDir, task.id+".json")
		}
		chunkCount := (task.size + task.chunkSize - 1) / task.chunkSize
		if int64(len(task.completed)) != chunkCount {
			task.completed = make([]bool, chunkCount)
		}
	}
	task.mu.Unlock()
	if task.size > 0 && task.resumePath != "" {
		if err := task.persistResumeState(); err != nil {
			m.finish(task, "failed", err)
			return
		}
	}

	writer := &downloadStreamWriter{file: task.file, task: task, meter: network}
	if _, err := io.Copy(writer, response.Body); err != nil {
		if task.singlePath.Load() && task.ctx.Err() == nil &&
			m.restoreBoundNetworksAfterPreflight(task, target) {
			m.run(task, target)
			return
		}
		if task.ctx.Err() != nil {
			m.finish(task, "paused", nil)
		} else {
			m.finish(task, "failed", fmt.Errorf("read single-adapter download: %w", err))
		}
		return
	}
	if expectedSize > 0 && task.downloaded.Load() != expectedSize {
		m.finish(task, "failed", fmt.Errorf("download ended at %d of %d bytes", task.downloaded.Load(), expectedSize))
		return
	}
	if task.ctx.Err() != nil {
		m.finish(task, "paused", nil)
		return
	}
	task.mu.Lock()
	if task.size <= 0 {
		task.size = task.downloaded.Load()
	}
	task.mu.Unlock()
	if err := task.file.Sync(); err != nil {
		m.finish(task, "failed", fmt.Errorf("flush download: %w", err))
		return
	}
	sha256sum, actualSize, err := calculateDownloadSHA256(task.partPath)
	if err != nil {
		m.finish(task, "failed", fmt.Errorf("verify downloaded file: %w", err))
		return
	}
	if actualSize != task.size {
		m.finish(task, "failed", fmt.Errorf("download size mismatch after verification: got %d, want %d", actualSize, task.size))
		return
	}
	task.mu.Lock()
	task.sha256 = sha256sum
	task.mu.Unlock()
	if err := task.file.Close(); err != nil {
		m.finish(task, "failed", fmt.Errorf("close download: %w", err))
		return
	}
	task.mu.Lock()
	task.file = nil
	task.mu.Unlock()
	if err := os.Rename(task.partPath, task.final); err != nil {
		m.finish(task, "failed", fmt.Errorf("save completed download: %w", err))
		return
	}
	if err := m.finalizeReplacement(task); err != nil {
		m.finish(task, "failed", err)
		return
	}
	m.finish(task, "completed", nil)
}

func (m *DownloadManager) warpSystemRouteClient() (*http.Client, error) {
	if m != nil && m.newWARPClient != nil {
		return m.newWARPClient()
	}
	return newWARPSystemRouteHTTPClient()
}

func (m *DownloadManager) openWARPStreamResponse(task *downloadTask, target *url.URL) (*http.Response, *http.Client, *downloadNetworkMeter, error) {
	client, err := m.warpSystemRouteClient()
	if err != nil {
		return nil, nil, nil, err
	}
	request, err := http.NewRequestWithContext(task.ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		client.CloseIdleConnections()
		return nil, nil, nil, err
	}
	setDownloadRequestHeaders(request, task.headers)
	request.Header.Set("Accept-Encoding", "identity")
	response, err := doDownloadRequest(client, request)
	if err != nil {
		client.CloseIdleConnections()
		return nil, nil, nil, err
	}
	meter := &downloadNetworkMeter{network: singlePathDownloadNetwork(), lastSample: time.Now()}
	return response, client, meter, nil
}

func (m *DownloadManager) openBoundStreamResponse(task *downloadTask, target *url.URL) (*http.Response, *http.Client, *downloadNetworkMeter, error) {
	if task.singlePath.Load() {
		return m.openWARPStreamResponse(task, target)
	}
	var adapterErrors []error
	for _, network := range task.networks {
		if err, unhealthy := task.routeHealth.failure(target, network.network, time.Now()); unhealthy {
			adapterErrors = append(adapterErrors, err)
			continue
		}
		client, err := newBoundHTTPClient(network.network)
		if err != nil {
			if isSocketAccessDenied(err) {
				task.routeHealth.markUnhealthy(target, network.network, err, time.Now())
				adapterErrors = append(adapterErrors, err)
				continue
			}
			return nil, nil, nil, err
		}
		request, err := http.NewRequestWithContext(task.ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			client.CloseIdleConnections()
			return nil, nil, nil, err
		}
		setDownloadRequestHeaders(request, task.headers)
		request.Header.Set("Accept-Encoding", "identity")
		response, err := doDownloadRequest(client, request)
		if err == nil {
			return response, client, network, nil
		}
		client.CloseIdleConnections()
		if task.ctx.Err() != nil {
			return nil, nil, nil, task.ctx.Err()
		}
		if !isSocketAccessDenied(err) {
			return nil, nil, nil, err
		}
		task.routeHealth.markUnhealthy(target, network.network, err, time.Now())
		adapterErrors = append(adapterErrors, err)
	}
	if len(adapterErrors) == 0 {
		return nil, nil, nil, errors.New("no healthy selected adapter is available for this download")
	}
	if allErrorsAreAccessDenied(adapterErrors) {
		// Avoid mid-handshake/transition leak: don't emit WARP fallback while WARP is still connecting.
		if status, statusErr := currentWARPStatus(); statusErr == nil && status.CloudflareWARPStateKnown && status.CloudflareWARPConnecting {
			return nil, nil, nil, fmt.Errorf("all selected adapters were blocked while Cloudflare WARP is connecting: %w", errors.Join(adapterErrors...))
		}
		response, client, meter, warpErr := m.openWARPStreamResponse(task, target)
		if warpErr == nil {
			task.singlePath.Store(true)
			return response, client, meter, nil
		}
		return nil, nil, nil, fmt.Errorf("all selected adapters were blocked (%w) and a safe system route is unavailable: %w", errors.Join(adapterErrors...), warpErr)
	}
	return nil, nil, nil, fmt.Errorf("all selected adapters were blocked: %w", errors.Join(adapterErrors...))
}

func (m *DownloadManager) recoverDownloadWithStream(task *downloadTask, target *url.URL) error {
	response, client, network, err := m.openBoundStreamResponse(task, target)
	if err != nil {
		return fmt.Errorf("restart download as a single-adapter stream: %w", err)
	}
	defer client.CloseIdleConnections()
	task.mu.Lock()
	task.networks = []*downloadNetworkMeter{network}
	task.mu.Unlock()
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Downloads] Close recovery response: %s", redactDiagnosticText(err.Error()))
		}
	}()
	if response.StatusCode != http.StatusOK {
		return downloadHTTPError(
			response.StatusCode,
			fmt.Sprintf("server rejected the single-adapter recovery stream (HTTP %d)", response.StatusCode),
		)
	}
	if response.ContentLength >= 0 && response.ContentLength != task.size {
		return changedDownloadRepresentationError("server changed the file size during the download")
	}
	if task.etag != "" && response.Header.Get("ETag") != "" && task.etag != response.Header.Get("ETag") {
		return changedDownloadRepresentationError("server changed the file ETag during the download")
	}
	if task.modified != "" && response.Header.Get("Last-Modified") != "" && task.modified != response.Header.Get("Last-Modified") {
		return changedDownloadRepresentationError("server changed the file timestamp during the download")
	}
	writer := &downloadRecoveryWriter{file: task.file, task: task, meter: network}
	written, err := io.Copy(writer, response.Body)
	if err != nil {
		return fmt.Errorf("read recovery stream: %w", err)
	}
	if written != task.size {
		return fmt.Errorf("recovery stream ended at %d of %d bytes", written, task.size)
	}
	return nil
}

func (m *DownloadManager) recoverDownloadWithWARPSystemRoute(task *downloadTask, target *url.URL) error {
	client, err := newWARPSystemRouteHTTPClient()
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	return m.recoverDownloadWithWARPSystemRouteUsing(task, target, client)
}

func (m *DownloadManager) recoverDownloadWithWARPSystemRouteUsing(task *downloadTask, target *url.URL, client *http.Client) error {
	for restart := 0; restart < 2; restart++ {
		probe, probeErr := probeRangedURLWithClient(task.ctx, target, client, task.headers)
		if probeErr != nil && !errors.Is(probeErr, errDownloadRangeUnsupported) {
			return fmt.Errorf("verify file continuity on the system route: %w", probeErr)
		}
		if !probe.supportsRange {
			return m.recoverDownloadWithWARPSystemStream(task, target, client, probe)
		}
		if probe.size <= 0 {
			return errors.New("server did not report a positive file size for safe single-path recovery")
		}

		task.mu.Lock()
		oldSize, oldETag, oldModified := task.size, task.etag, task.modified
		task.mu.Unlock()
		if restart > 0 || !resumeContinuityMatches(oldSize, oldETag, oldModified, probe.size, probe.etag, probe.lastModified) {
			if err := resetDownloadProgress(task, probe.size, probe.etag, probe.lastModified); err != nil {
				return fmt.Errorf("restart safely on the single path: %w", err)
			}
		}

		now := time.Now()
		meter := &downloadNetworkMeter{network: singlePathDownloadNetwork(), lastSample: now}
		task.mu.Lock()
		task.singlePath.Store(true)
		task.rangeCtx = nil
		task.streaming = false
		task.networks = []*downloadNetworkMeter{meter}
		task.mu.Unlock()

		chunkCount := int64(len(task.completed))
		var changed error
		for chunk := int64(0); chunk < chunkCount; chunk++ {
			task.mu.Lock()
			completed := task.completed[chunk]
			task.mu.Unlock()
			if completed {
				continue
			}
			start := chunk * task.chunkSize
			end := min(start+task.chunkSize-1, task.size-1)
			if err := task.fetchRange(client, target, meter, start, end); err != nil {
				if errors.Is(err, errDownloadRangeUnsupported) {
					return m.recoverDownloadWithWARPSystemStream(task, target, client, downloadProbe{})
				}
				if errors.Is(err, errDownloadRepresentationChanged) && restart == 0 {
					changed = err
					break
				}
				return fmt.Errorf("resume range %d-%d on the single path: %w", start, end, err)
			}
			if err := task.completeChunk(chunk); err != nil {
				return err
			}
			task.clearRangeProgress(chunk)
		}
		if changed != nil {
			continue
		}
		task.downloaded.Store(task.completedBytes())
		return nil
	}
	return changedDownloadRepresentationError("the server file changed repeatedly during single-path recovery")
}

func (m *DownloadManager) recoverDownloadWithWARPSystemStream(task *downloadTask, target *url.URL, client *http.Client, probe downloadProbe) error {
	request, err := http.NewRequestWithContext(task.ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	setDownloadRequestHeaders(request, task.headers)
	request.Header.Set("Accept-Encoding", "identity")
	response, err := doDownloadRequest(client, request)
	if err != nil {
		return err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Downloads] Close WARP system-route response: %s", redactDiagnosticText(err.Error()))
		}
	}()
	if response.StatusCode != http.StatusOK {
		return downloadHTTPError(
			response.StatusCode,
			fmt.Sprintf("server rejected the single-path recovery stream (HTTP %d)", response.StatusCode),
		)
	}

	responseSize := response.ContentLength
	if responseSize < 0 {
		responseSize = probe.size
	}
	if responseSize <= 0 {
		return errors.New("server did not report a positive file size for safe single-path recovery")
	}
	if err := resetDownloadProgress(task, responseSize, response.Header.Get("ETag"), response.Header.Get("Last-Modified")); err != nil {
		return fmt.Errorf("restart safely on the single path: %w", err)
	}
	now := time.Now()
	meter := &downloadNetworkMeter{network: singlePathDownloadNetwork(), lastSample: now}
	task.mu.Lock()
	task.singlePath.Store(true)
	task.streaming = true
	task.rangeCtx = nil
	task.networks = []*downloadNetworkMeter{meter}
	task.mu.Unlock()

	writer := &downloadRecoveryWriter{file: task.file, task: task, meter: meter}
	written, err := io.Copy(writer, response.Body)
	if err != nil {
		return fmt.Errorf("read single-path recovery stream: %w", err)
	}
	if written != responseSize {
		return fmt.Errorf("single-path recovery ended at %d of %d bytes", written, responseSize)
	}
	return nil
}

func resumeContinuityMatches(oldSize int64, oldETag, oldModified string, newSize int64, newETag, newModified string) bool {
	if oldSize <= 0 || oldSize != newSize {
		return false
	}
	oldStrongETag := strings.TrimSpace(oldETag)
	newStrongETag := strings.TrimSpace(newETag)
	if strings.HasPrefix(strings.ToUpper(oldStrongETag), "W/") {
		oldStrongETag = ""
	}
	if strings.HasPrefix(strings.ToUpper(newStrongETag), "W/") {
		newStrongETag = ""
	}
	if oldStrongETag != "" || newStrongETag != "" {
		return oldStrongETag != "" && oldStrongETag == newStrongETag
	}
	return oldModified != "" && newModified != "" && oldModified == newModified
}

func resetDownloadProgress(task *downloadTask, size int64, etag, modified string) error {
	if size < 0 {
		return errors.New("invalid restart size")
	}
	task.mu.Lock()
	if task.file == nil {
		task.mu.Unlock()
		return errors.New("partial download file is unavailable")
	}
	if err := task.file.Truncate(size); err != nil {
		task.mu.Unlock()
		return err
	}
	if _, err := task.file.Seek(0, io.SeekStart); err != nil {
		task.mu.Unlock()
		return err
	}
	if task.chunkSize <= 0 {
		task.chunkSize = maxDownloadChunkSize
	}
	chunkCount := int64(0)
	if size > 0 {
		chunkCount = (size + task.chunkSize - 1) / task.chunkSize
	}
	task.size = size
	task.etag = etag
	task.modified = modified
	task.completed = make([]bool, chunkCount)
	task.downloaded.Store(0)
	task.nextChunk.Store(0)
	task.restartedFromStart = true
	task.mu.Unlock()

	task.progressMu.Lock()
	task.rangeProgress = make(map[int64]int64)
	task.progressMu.Unlock()
	if task.resumePath != "" {
		return task.persistResumeState()
	}
	return nil
}

type downloadStreamWriter struct {
	file  *os.File
	task  *downloadTask
	meter *downloadNetworkMeter
}

func (writer *downloadStreamWriter) Write(data []byte) (int, error) {
	written, err := writer.file.Write(data)
	if written > 0 {
		writer.task.downloaded.Add(int64(written))
		writer.meter.bytes.Add(int64(written))
	}
	return written, err
}

type downloadRecoveryWriter struct {
	file   *os.File
	task   *downloadTask
	meter  *downloadNetworkMeter
	offset int64
}

func (writer *downloadRecoveryWriter) Write(data []byte) (int, error) {
	written := 0
	for written < len(data) {
		chunk := writer.offset / writer.task.chunkSize
		chunkEnd := min((chunk+1)*writer.task.chunkSize, writer.task.size)
		count := min(int64(len(data)-written), chunkEnd-writer.offset)

		writer.task.mu.Lock()
		completed := writer.task.completed[chunk]
		writer.task.mu.Unlock()
		if !completed {
			n, err := writer.file.WriteAt(data[written:written+int(count)], writer.offset)
			if n > 0 {
				writer.meter.bytes.Add(int64(n))
			}
			if err != nil {
				return written + n, err
			}
			if int64(n) != count {
				return written + n, io.ErrShortWrite
			}
			if writer.offset+count == chunkEnd {
				if err := writer.task.completeChunk(chunk); err != nil {
					return written, err
				}
				writer.task.downloaded.Store(writer.task.completedBytes())
			}
		}
		writer.offset += count
		written += int(count)
	}
	return written, nil
}

func (task *downloadTask) fetchRange(client *http.Client, target *url.URL, meter *downloadNetworkMeter, start, end int64) error {
	ctx := task.rangeCtx
	if ctx == nil {
		ctx = task.ctx
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	if task.etag != "" && !strings.HasPrefix(strings.TrimSpace(task.etag), "W/") {
		request.Header.Set("If-Range", task.etag)
	} else if task.modified != "" {
		request.Header.Set("If-Range", task.modified)
	}
	setDownloadRequestHeaders(request, task.headers)
	request.Header.Set("Accept-Encoding", "identity")
	response, err := doDownloadRequest(client, request)
	if err != nil {
		return err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Downloads] Close ranged response: %s", redactDiagnosticText(err.Error()))
		}
	}()

	if response.StatusCode != http.StatusPartialContent {
		if response.StatusCode == http.StatusRequestedRangeNotSatisfiable || response.StatusCode == http.StatusOK {
			return errDownloadRangeUnsupported
		}
		return downloadHTTPError(
			response.StatusCode,
			fmt.Sprintf("server stopped honoring byte ranges (HTTP %d)", response.StatusCode),
		)
	}
	if task.etag != "" && task.etag != response.Header.Get("ETag") {
		return changedDownloadRepresentationError("server changed or omitted the file ETag during the download")
	}
	if task.etag == "" && task.modified != "" && task.modified != response.Header.Get("Last-Modified") {
		return changedDownloadRepresentationError("server changed or omitted the file timestamp during the download")
	}
	total, err := parseContentRange(response.Header.Get("Content-Range"), start, end)
	if err != nil {
		return err
	}
	if total != task.size {
		return changedDownloadRepresentationError("server changed the file size during the download")
	}

	expected := end - start + 1
	if response.ContentLength >= 0 && response.ContentLength != expected {
		return fmt.Errorf("server returned %d bytes for a %d-byte range", response.ContentLength, expected)
	}
	chunk := int64(0)
	if task.chunkSize > 0 {
		chunk = start / task.chunkSize
	}
	writer := &downloadChunkWriter{
		file:   task.file,
		offset: start,
		start:  start,
		chunk:  chunk,
		task:   task,
		meter:  meter,
	}
	written, err := io.CopyN(writer, response.Body, expected)
	if err != nil {
		return fmt.Errorf("read range: %w", err)
	}
	if written != expected {
		return fmt.Errorf("short range: received %d of %d bytes", written, expected)
	}
	return nil
}

type downloadRangeRoute struct {
	client *http.Client
	meter  *downloadNetworkMeter
}

func (task *downloadTask) fetchRangeWithFallback(routes []downloadRangeRoute, primaryIndex int, target *url.URL, start, end int64) error {
	return task.fetchRangeWithFallbackUsing(routes, primaryIndex, target, start, end, task.fetchRange)
}

func (task *downloadTask) fetchRangeWithFallbackUsing(
	routes []downloadRangeRoute,
	primaryIndex int,
	target *url.URL,
	start, end int64,
	fetch func(*http.Client, *url.URL, *downloadNetworkMeter, int64, int64) error,
) error {
	var errs []error
	allAccessDenied := len(routes) > 0
	ctx := task.rangeCtx
	if ctx == nil {
		ctx = task.ctx
	}
	for offset := 0; offset < len(routes); offset++ {
		index := (primaryIndex + offset) % len(routes)
		route := routes[index]
		if err, unhealthy := task.routeHealth.failure(target, route.meter.network, time.Now()); unhealthy {
			errs = append(errs, err)
			if !isSocketAccessDenied(err) {
				allAccessDenied = false
			}
			continue
		}
		accessDenied := false
		for attempt := 0; attempt <= downloadRangeRetries; attempt++ {
			err := fetch(route.client, target, route.meter, start, end)
			if err == nil {
				task.routeHealth.markHealthy(target, route.meter.network)
				return nil
			}
			errs = append(errs, fmt.Errorf("%s (attempt %d): %w", route.meter.network.Name, attempt+1, err))
			if isSocketAccessDenied(err) {
				task.routeHealth.markUnhealthy(target, route.meter.network, err, time.Now())
				accessDenied = true
				break
			}
			allAccessDenied = false
			if errors.Is(err, errDownloadRangeUnsupported) || !isRetryableDownloadRangeError(err) ||
				attempt == downloadRangeRetries {
				break
			}
			timer := time.NewTimer(time.Duration(attempt+1) * 200 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if offset+1 < len(routes) && !accessDenied {
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
			timer.Stop()
		}
	}
	if allAccessDenied && len(errs) > 0 {
		return &allAdaptersAccessDeniedError{err: errors.Join(errs...)}
	}
	return fmt.Errorf("all selected adapters failed this range: %w", errors.Join(errs...))
}

func isRetryableDownloadRangeError(err error) bool {
	if err == nil || errors.Is(err, errDownloadRangeUnsupported) || isSocketAccessDenied(err) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout")
}

func isRetryableDownloadFailure(err error) bool {
	if err == nil || isSocketAccessDenied(err) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, errDownloadReadIdle) {
		return true
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

// nextRetryPlan decides whether a failed download keeps auto-retrying and what
// the next attempt count will be. It gives up once the bounded attempt cap is
// reached so unrecoverable downloads surface a terminal error instead of looping.
func nextRetryPlan(retryCount int, err error) (autoRetry bool, nextCount int, giveUp bool) {
	if !isRetryableDownloadFailure(err) {
		return false, 0, false
	}
	nextCount = retryCount + 1
	if nextCount > maxAutoRetryAttempts {
		return false, maxAutoRetryAttempts, true
	}
	return true, nextCount, false
}

type downloadChunkWriter struct {
	file   *os.File
	offset int64
	start  int64
	chunk  int64
	task   *downloadTask
	meter  *downloadNetworkMeter
}

func (w *downloadChunkWriter) Write(data []byte) (int, error) {
	n, err := w.file.WriteAt(data, w.offset)
	w.offset += int64(n)
	w.task.updateRangeProgress(w.chunk, w.offset-w.start)
	w.meter.bytes.Add(int64(n))
	return n, err
}

func (task *downloadTask) updateRangeProgress(chunk, bytes int64) {
	task.progressMu.Lock()
	if task.rangeProgress == nil {
		task.rangeProgress = make(map[int64]int64)
	}
	previous := task.rangeProgress[chunk]
	if bytes > previous {
		task.rangeProgress[chunk] = bytes
		task.downloaded.Add(bytes - previous)
	}
	task.progressMu.Unlock()
}

func (task *downloadTask) clearRangeProgress(chunk int64) {
	task.progressMu.Lock()
	delete(task.rangeProgress, chunk)
	task.progressMu.Unlock()
}

func parseContentRange(value string, wantStart, wantEnd int64) (int64, error) {
	if !strings.HasPrefix(value, "bytes ") {
		return 0, errors.New("server returned an invalid Content-Range")
	}
	parts := strings.Split(strings.TrimPrefix(value, "bytes "), "/")
	if len(parts) != 2 {
		return 0, errors.New("server returned an invalid Content-Range")
	}
	bounds := strings.Split(parts[0], "-")
	if len(bounds) != 2 {
		return 0, errors.New("server returned an invalid Content-Range")
	}
	start, err := strconv.ParseInt(bounds[0], 10, 64)
	if err != nil {
		return 0, errors.New("server returned an invalid Content-Range start")
	}
	end, err := strconv.ParseInt(bounds[1], 10, 64)
	if err != nil {
		return 0, errors.New("server returned an invalid Content-Range end")
	}
	total, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || total <= end || start != wantStart || end != wantEnd {
		return 0, errors.New("server returned a mismatched Content-Range")
	}
	return total, nil
}

func responseFilename(header http.Header, target *url.URL) string {
	if disposition := header.Get("Content-Disposition"); disposition != "" {
		_, params, err := mime.ParseMediaType(disposition)
		if err == nil && params["filename"] != "" {
			return params["filename"]
		}
	}
	return safeDownloadFilename(target)
}

func safeDownloadFilename(target *url.URL) string {
	name, err := url.PathUnescape(filepath.Base(target.Path))
	if err != nil || name == "." || name == string(filepath.Separator) || name == "" {
		return "download.bin"
	}
	return name
}

func sanitizeDownloadFilename(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" || name == "." || name == ".." {
		return "download.bin"
	}
	return name
}

func normalizeDownloadStartOptions(options DownloadStartOptions, defaultDirectory string) (DownloadStartOptions, error) {
	directory := strings.TrimSpace(options.OutputDirectory)
	if directory == "" {
		directory = defaultDirectory
	}
	if !filepath.IsAbs(directory) {
		return DownloadStartOptions{}, errors.New("download destination must be an absolute folder path")
	}
	directory = filepath.Clean(directory)

	filename := strings.TrimSpace(options.Filename)
	if options.Filename != "" && filename == "" {
		return DownloadStartOptions{}, errors.New("download filename cannot be empty")
	}
	if filename != "" && sanitizeDownloadFilename(filename) != filename {
		return DownloadStartOptions{}, errors.New("download filename contains invalid characters or path separators")
	}
	options.OutputDirectory = directory
	options.Filename = filename
	return options, nil
}

func newDownloadID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (m *DownloadManager) reserveOutputPath(directory, name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for suffix := 0; ; suffix++ {
		candidate := name
		if suffix > 0 {
			ext := filepath.Ext(name)
			base := strings.TrimSuffix(name, ext)
			candidate = fmt.Sprintf("%s (%d)%s", base, suffix, ext)
		}
		final := filepath.Join(directory, candidate)
		if _, ok := m.reserved[final]; ok {
			continue
		}
		if _, err := os.Lstat(final); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("check download destination: %w", err)
		}
		m.reserved[final] = struct{}{}
		return final, nil
	}
}

func (m *DownloadManager) releaseOutputPath(path string) {
	m.mu.Lock()
	delete(m.reserved, path)
	m.mu.Unlock()
}

func (m *DownloadManager) reserveStartPath(directory, filename, id, replaceID string) (string, string, error) {
	if replaceID == "" {
		path, err := m.reserveOutputPath(directory, filename)
		return path, "", err
	}

	m.mu.RLock()
	existing := m.tasks[replaceID]
	m.mu.RUnlock()
	if existing == nil {
		return "", "", errors.New("the download selected for replacement no longer exists")
	}
	existing.mu.Lock()
	if existing.state != "completed" || existing.name != filename || filepath.Clean(filepath.Dir(existing.final)) != filepath.Clean(directory) {
		existing.mu.Unlock()
		return "", "", errors.New("only a completed download with the same name and folder can be overwritten")
	}
	target := existing.final
	existing.mu.Unlock()
	info, err := os.Stat(target)
	if err != nil {
		return "", "", fmt.Errorf("inspect the existing file before replacing it: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", "", errors.New("the existing download is not a regular file")
	}
	stagingName := ".splixo-" + id + ".replacement"
	stagingPath, err := m.reserveOutputPath(directory, stagingName)
	if err != nil {
		return "", "", err
	}
	return stagingPath, target, nil
}

func (m *DownloadManager) finalizeReplacement(task *downloadTask) error {
	task.mu.Lock()
	target, oldID, stagingPath := task.replaceTo, task.replaceID, task.final
	task.mu.Unlock()
	if target == "" {
		return nil
	}

	backupPath := target + ".splixo-" + task.id + ".backup"
	hadOriginal := false
	if err := os.Rename(target, backupPath); err == nil {
		hadOriginal = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("preserve the existing file before replacement: %w", err)
	}
	if err := os.Rename(stagingPath, target); err != nil {
		if hadOriginal {
			if restoreErr := os.Rename(backupPath, target); restoreErr != nil {
				return errors.Join(fmt.Errorf("install replacement file: %w", err), fmt.Errorf("restore original file: %w", restoreErr))
			}
		}
		return fmt.Errorf("install replacement file: %w", err)
	}
	if hadOriginal {
		if err := os.Remove(backupPath); err != nil {
			log.Printf("[Downloads] Replacement completed, but could not remove backup %q: %v", backupPath, err)
		}
	}

	m.mu.Lock()
	delete(m.tasks, oldID)
	delete(m.reserved, stagingPath)
	delete(m.reserved, target)
	m.reserved[target] = struct{}{}
	task.mu.Lock()
	task.final = target
	task.replaceTo = ""
	task.replaceID = ""
	task.mu.Unlock()
	m.mu.Unlock()
	return nil
}

func (m *DownloadManager) finish(task *downloadTask, state string, err error) {
	task.cancel()
	if task.file != nil {
		if syncErr := task.file.Sync(); syncErr != nil && err == nil {
			err = fmt.Errorf("flush partial download: %w", syncErr)
		}
		if closeErr := task.file.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close partial download: %w", closeErr)
		}
		task.mu.Lock()
		task.file = nil
		task.mu.Unlock()
	}
	if state != "completed" && !task.streaming {
		task.downloaded.Store(task.completedBytes())
	}
	task.mu.Lock()
	task.state = state
	if err != nil {
		task.errorReason = redactDiagnosticText(err.Error())
	} else {
		task.errorReason = ""
	}
	autoRetry, nextCount, giveUp := nextRetryPlan(task.retryCount, err)
	task.autoRetry = autoRetry
	if giveUp {
		task.retryCount = maxAutoRetryAttempts
		task.retryAfter = time.Time{}
	} else if autoRetry {
		task.retryCount = nextCount
		task.retryAfter = time.Now().Add(time.Second * time.Duration(1<<min(nextCount, 6)))
	} else {
		task.retryCount = 0
		task.retryAfter = time.Time{}
	}
	task.addressRefreshRequired = state == "failed" && !autoRetry && downloadNeedsAddressRefresh(err)
	if err != nil {
		if giveUp {
			task.err = fmt.Sprintf("Gave up after %d automatic attempts: %s", maxAutoRetryAttempts, userFacingDownloadError(err))
		} else {
			task.err = userFacingDownloadError(err)
		}
	} else if state == "completed" {
		task.err = ""
		task.addressRefreshRequired = false
		task.autoRetry = false
	}
	task.mu.Unlock()
	// Persist terminal/paused states atomically (including completed) so history survives restart.
	// Never auto-prune completed/failed entries, even if the target file is missing later.
	if task.resumePath != "" {
		if persistErr := task.persistResumeState(); persistErr != nil {
			log.Printf("[Downloads] Could not save recovery state for %q: %s", redactDiagnosticText(task.name), redactDiagnosticText(persistErr.Error()))
		}
	}
	if autoRetry {
		m.startRetryLoop()
	}
}

func (m *DownloadManager) List() []DownloadSnapshot {
	m.mu.RLock()
	tasks := make([]*downloadTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	m.mu.RUnlock()

	snapshots := make([]DownloadSnapshot, 0, len(tasks))
	for _, task := range tasks {
		snapshots = append(snapshots, task.snapshot())
	}
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].ID < snapshots[j].ID })
	return snapshots
}

func (m *DownloadManager) FindDuplicates(rawURL, filename, excludeID string) []DownloadSnapshot {
	duplicates := m.findLocalDuplicates(rawURL, filename, excludeID)
	if m.crossTorrentDuplicates != nil {
		for _, snapshot := range m.crossTorrentDuplicates(rawURL, filename, excludeID) {
			duplicates = append(duplicates, downloadSnapshotFromTorrent(snapshot))
		}
	}
	sort.Slice(duplicates, func(i, j int) bool {
		return duplicates[i].AddedAt.After(duplicates[j].AddedAt)
	})
	return duplicates
}

func (m *DownloadManager) findLocalDuplicates(rawURL, filename, excludeID string) []DownloadSnapshot {
	if normalizedTransferSource(rawURL) == "" && normalizedTransferFilename(filename) == "" {
		return nil
	}

	m.mu.RLock()
	tasks := make([]*downloadTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	m.mu.RUnlock()

	var duplicates []DownloadSnapshot
	for _, task := range tasks {
		snapshot := task.snapshot()
		if snapshot.ID != excludeID {
			reason := transferIdentityMatch(rawURL, filename, snapshot.Source, snapshot.Name)
			if reason == "" {
				continue
			}
			snapshot.MatchReason = reason
			duplicates = append(duplicates, snapshot)
		}
	}
	sort.Slice(duplicates, func(i, j int) bool {
		return duplicates[i].AddedAt.After(duplicates[j].AddedAt)
	})
	return duplicates
}

func (m *DownloadManager) creationLocks() *transferCreationLocks {
	if m.sharedCreateLocks != nil {
		return m.sharedCreateLocks
	}
	return &m.createLocks
}

func (m *DownloadManager) Cancel(id string) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("download not found")
	}
	task.mu.Lock()
	if task.state != "downloading" {
		if task.state == "verifying" && task.verificationCancel != nil {
			task.err = "Cancelling address verification..."
			task.verificationCancel()
			task.mu.Unlock()
			return nil
		}
		state := task.state
		task.mu.Unlock()
		return fmt.Errorf("download is %s and cannot be cancelled", state)
	}
	task.state = "cancelling"
	task.cancel()
	task.mu.Unlock()
	return nil
}

func (m *DownloadManager) Resume(ctx context.Context, id string, interfaceIndices []int) (DownloadSnapshot, error) {
	networks, err := resolveDownloadNetworks(interfaceIndices)
	if err != nil {
		return DownloadSnapshot{}, err
	}
	return m.resumeWithNetworks(ctx, id, networks)
}

func (m *DownloadManager) RefreshAddress(ctx context.Context, id, rawURL string, interfaceIndices []int) (DownloadSnapshot, error) {
	return m.RefreshAddressWithHeaders(ctx, id, rawURL, interfaceIndices, nil)
}

func (m *DownloadManager) RefreshAddressWithHeaders(ctx context.Context, id, rawURL string, interfaceIndices []int, rawHeaders map[string]string) (DownloadSnapshot, error) {
	target, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return DownloadSnapshot{}, errors.New("enter a valid HTTP or HTTPS download URL")
	}
	var replacementHeaders http.Header
	if rawHeaders != nil {
		replacementHeaders, err = validateDownloadHeaders(rawHeaders)
		if err != nil {
			return DownloadSnapshot{}, err
		}
	}
	networks, err := resolveDownloadNetworks(interfaceIndices)
	if err != nil {
		return DownloadSnapshot{}, err
	}
	headers := replacementHeaders
	if rawHeaders == nil {
		m.mu.RLock()
		task := m.tasks[id]
		m.mu.RUnlock()
		if task == nil {
			return DownloadSnapshot{}, errors.New("download not found")
		}
		task.mu.Lock()
		headers = task.headers.Clone()
		task.mu.Unlock()
	}
	return m.startAddressRefresh(id, target, networks, headers)
}

func (m *DownloadManager) resumeWithNetworks(ctx context.Context, id string, networks []DownloadNetwork) (DownloadSnapshot, error) {
	return m.resumeWithNetworksMode(ctx, id, networks, false)
}

func (m *DownloadManager) resumeWithNetworksMode(ctx context.Context, id string, networks []DownloadNetwork, automatic bool) (DownloadSnapshot, error) {
	m.mu.RLock()
	task := m.tasks[id]
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return DownloadSnapshot{}, errors.New("download manager is closed")
	}
	if task == nil {
		return DownloadSnapshot{}, errors.New("download not found")
	}
	task.mu.Lock()
	if task.state != "paused" && task.state != "failed" {
		state := task.state
		task.mu.Unlock()
		return DownloadSnapshot{}, fmt.Errorf("download is %s and cannot be resumed", state)
	}
	if task.file == nil {
		file, err := os.OpenFile(task.partPath, os.O_RDWR, 0600)
		if err != nil {
			task.mu.Unlock()
			return DownloadSnapshot{}, fmt.Errorf("open partial download: %w", err)
		}
		task.file = file
	}
	task.state = "resuming"
	task.err = ""
	task.addressRefreshRequired = false
	if !automatic {
		task.autoRetry = false
		task.retryAfter = time.Time{}
		task.retryCount = 0
	}
	targetString := task.target
	task.mu.Unlock()

	failResume := func(err error) (DownloadSnapshot, error) {
		task.mu.Lock()
		task.state = "paused"
		if automatic && task.autoRetry && isRetryableDownloadFailure(err) {
			task.state = "failed"
			task.retryCount++
			task.retryAfter = time.Now().Add(time.Second * time.Duration(1<<min(task.retryCount, 6)))
		} else {
			task.autoRetry = false
			task.retryAfter = time.Time{}
		}
		task.addressRefreshRequired = !task.autoRetry && downloadNeedsAddressRefresh(err)
		task.err = userFacingDownloadError(err)
		task.mu.Unlock()
		if task.resumePath != "" {
			if persistErr := task.persistResumeState(); persistErr != nil {
				log.Printf("[Downloads] Could not save retry state for %q: %s", redactDiagnosticText(task.name), redactDiagnosticText(persistErr.Error()))
			}
		}
		return DownloadSnapshot{}, err
	}
	target, err := url.ParseRequestURI(targetString)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return failResume(errors.New("saved download URL is invalid"))
	}
	if len(networks) < 1 {
		return failResume(errors.New("select at least one active network to resume this download"))
	}
	task.mu.Lock()
	task.fallbackNetworks = append([]DownloadNetwork(nil), networks...)
	task.mu.Unlock()
	var skippedNetworks []error
	networks, skippedNetworks = m.healthyNetworks(target, networks)
	var rangedNetworks []DownloadNetwork
	var streamNetworks []DownloadNetwork
	var probeErrors []error
	var changedCandidates []downloadNetworkProbe
	representationChanged := false
	singlePath := false
	var warpResult *downloadNetworkProbe
	if len(networks) == 0 {
		if !allErrorsAreAccessDenied(skippedNetworks) {
			return failResume(fmt.Errorf("all selected adapters are temporarily unavailable for %s: %w", target.Host, errors.Join(skippedNetworks...)))
		}
		probe, probeErr := probeWARPSystemRoute(ctx, target, task.headers)
		if probeErr != nil && !errors.Is(probeErr, errDownloadRangeUnsupported) {
			return failResume(fmt.Errorf("selected adapters are blocked and a safe system route is unavailable: %w", probeErr))
		}
		warpResult = &downloadNetworkProbe{network: singlePathDownloadNetwork(), probe: probe, err: probeErr}
		singlePath = true
	} else {
		probeResults := probeDownloadNetworks(ctx, target, networks, task.headers)
		for _, result := range probeResults {
			m.routeHealthStore().markUnhealthy(target, result.network, result.err, time.Now())
		}
		if allProbeErrorsAreAccessDenied(probeResults) {
			probe, probeErr := probeWARPSystemRoute(ctx, target, task.headers)
			if probeErr == nil || errors.Is(probeErr, errDownloadRangeUnsupported) {
				warpResult = &downloadNetworkProbe{network: singlePathDownloadNetwork(), probe: probe, err: probeErr}
				singlePath = true
			} else {
				probeErrors = append(probeErrors, fmt.Errorf("safe system route unavailable: %w", probeErr))
			}
		}
		if !singlePath {
			for _, result := range probeResults {
				if result.err != nil && !errors.Is(result.err, errDownloadRangeUnsupported) {
					probeErrors = append(probeErrors, fmt.Errorf("%s cannot resume this download: %w", result.network.Name, result.err))
					continue
				}
				if !resumeContinuityMatches(task.size, task.etag, task.modified,
					result.probe.size, result.probe.etag, result.probe.lastModified) {
					representationChanged = true
					changedCandidates = append(changedCandidates, result)
					continue
				}
				if result.err == nil {
					rangedNetworks = append(rangedNetworks, result.network)
				} else {
					streamNetworks = append(streamNetworks, result.network)
				}
			}
		}
	}
	selectedNetworks := rangedNetworks
	if singlePath {
		if warpResult == nil {
			return failResume(errors.New("safe system route was not available"))
		}
		task.mu.Lock()
		oldSize, oldETag, oldModified, wasStreaming := task.size, task.etag, task.modified, task.streaming
		task.mu.Unlock()
		if wasStreaming || !warpResult.probe.supportsRange ||
			!resumeContinuityMatches(oldSize, oldETag, oldModified,
				warpResult.probe.size, warpResult.probe.etag, warpResult.probe.lastModified) {
			if err := resetDownloadProgress(task, warpResult.probe.size, warpResult.probe.etag, warpResult.probe.lastModified); err != nil {
				return failResume(fmt.Errorf("restart safely on the single path: %w", err))
			}
		}
		task.mu.Lock()
		task.streaming = !warpResult.probe.supportsRange
		task.mu.Unlock()
		selectedNetworks = []DownloadNetwork{warpResult.network}
	} else if task.streaming {
		selectedNetworks = append(rangedNetworks, streamNetworks...)
	} else if len(selectedNetworks) == 0 && len(streamNetworks) > 0 {
		selectedNetworks = streamNetworks[:1]
	}
	if len(selectedNetworks) == 0 {
		if len(probeErrors) > 0 {
			return failResume(fmt.Errorf("no selected adapter can resume this download: %w", errors.Join(probeErrors...)))
		}
		if representationChanged {
			candidate := changedCandidates[0]
			if candidate.probe.size <= 0 {
				return failResume(changedDownloadRepresentationError("the server file changed and its new size is unknown"))
			}
			if err := resetDownloadProgress(task, candidate.probe.size, candidate.probe.etag, candidate.probe.lastModified); err != nil {
				return failResume(fmt.Errorf("restart safely from the beginning: %w", err))
			}
			selectedNetworks = []DownloadNetwork{candidate.network}
			task.mu.Lock()
			task.streaming = !candidate.probe.supportsRange
			task.mu.Unlock()
		}
		if len(selectedNetworks) == 0 {
			return failResume(errors.New("no selected adapter can resume this download"))
		}
	}

	task.mu.Lock()
	if task.streaming {
		if err := task.file.Truncate(0); err != nil {
			task.mu.Unlock()
			return failResume(fmt.Errorf("restart non-range download from the beginning: %w", err))
		}
		if _, err := task.file.Seek(0, io.SeekStart); err != nil {
			task.mu.Unlock()
			return failResume(fmt.Errorf("restart non-range download from the beginning: %w", err))
		}
		task.downloaded.Store(0)
		for index := range task.completed {
			task.completed[index] = false
		}
	}
	task.networks = make([]*downloadNetworkMeter, len(selectedNetworks))
	task.singlePath.Store(singlePath)
	now := time.Now()
	for index, network := range selectedNetworks {
		task.networks[index] = &downloadNetworkMeter{network: network, lastSample: now}
	}
	task.nextChunk.Store(0)
	task.progressMu.Lock()
	task.rangeProgress = make(map[int64]int64)
	task.progressMu.Unlock()
	if !task.streaming {
		var completedBytes int64
		for index, complete := range task.completed {
			if complete {
				completedBytes += task.chunkLength(int64(index))
			}
		}
		task.downloaded.Store(completedBytes)
	}
	task.lastSample = now
	task.lastBytes = task.downloaded.Load()
	task.ctx, task.cancel = context.WithCancel(context.Background())
	task.state = "downloading"
	if !automatic {
		task.retryCount = 0
		task.retryAfter = time.Time{}
	}
	task.mu.Unlock()
	if task.streaming && task.resumePath != "" {
		if err := task.persistResumeState(); err != nil {
			return failResume(err)
		}
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		task.cancel()
		return failResume(errors.New("download manager is closed"))
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		m.run(task, target)
	}()
	return task.snapshot(), nil
}

func resolveDownloadNetworks(interfaceIndices []int) ([]DownloadNetwork, error) {
	if len(interfaceIndices) < 1 {
		return nil, errors.New("select at least one active network")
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
	if len(wanted) > 0 {
		return nil, errors.New("one or more selected networks are no longer active")
	}
	return selected, nil
}

func (m *DownloadManager) Discard(id string, deleteFiles ...bool) error {
	m.mu.Lock()
	task := m.tasks[id]
	if task == nil {
		m.mu.Unlock()
		return errors.New("download not found")
	}
	task.mu.Lock()
	if task.state == "downloading" || task.state == "cancelling" || task.state == "resuming" || task.state == "verifying" {
		state := task.state
		task.mu.Unlock()
		m.mu.Unlock()
		return fmt.Errorf("download is %s; pause it before discarding", state)
	}
	if task.file != nil {
		closeErr := task.file.Close()
		task.file = nil
		if closeErr != nil {
			task.mu.Unlock()
			m.mu.Unlock()
			return fmt.Errorf("close partial download: %w", closeErr)
		}
	}
	task.mu.Unlock()
	if len(deleteFiles) > 0 && deleteFiles[0] {
		if err := os.Remove(task.final); err != nil && !errors.Is(err, os.ErrNotExist) {
			m.mu.Unlock()
			return fmt.Errorf("remove downloaded file: %w", err)
		}
	}
	if err := os.Remove(task.partPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.mu.Unlock()
		return fmt.Errorf("remove partial download: %w", err)
	}
	if err := task.removeResumeState(); err != nil {
		m.mu.Unlock()
		return err
	}
	delete(m.tasks, id)
	delete(m.reserved, task.final)
	m.mu.Unlock()
	return nil
}

func (m *DownloadManager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	if m.retryCancel != nil {
		m.retryCancel()
	}
	tasks := make([]*downloadTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	for _, task := range tasks {
		task.mu.Lock()
		if task.state == "downloading" || task.state == "resuming" {
			task.state = "cancelling"
			task.cancel()
		} else if task.state == "verifying" && task.verificationCancel != nil {
			task.verificationCancel()
		}
		task.mu.Unlock()
	}
	m.mu.Unlock()
	m.wg.Wait()
	var closeErrors []error
	for _, task := range tasks {
		task.mu.Lock()
		// Mark interrupted active tasks as paused for clean restart history.
		if task.state == "cancelling" || task.state == "downloading" || task.state == "resuming" || task.state == "verifying" {
			task.state = "paused"
			if task.err == "" {
				task.err = "Splixo was closed before the transfer finished."
			}
			task.autoRetry = false
			task.addressRefreshRequired = false
		}
		task.mu.Unlock()
		if task.file != nil {
			if err := task.file.Sync(); err != nil {
				closeErrors = append(closeErrors, fmt.Errorf("flush %q: %w", task.name, err))
			}
		}
		if task.resumePath != "" {
			if err := task.persistResumeState(); err != nil {
				closeErrors = append(closeErrors, fmt.Errorf("save state %q: %w", task.name, err))
			}
		}
		task.mu.Lock()
		if task.file != nil {
			if err := task.file.Close(); err != nil {
				closeErrors = append(closeErrors, fmt.Errorf("close %q: %w", task.name, err))
			}
			task.file = nil
		}
		task.mu.Unlock()
	}
	return errors.Join(closeErrors...)
}

func (task *downloadTask) snapshot() DownloadSnapshot {
	task.mu.Lock()
	defer task.mu.Unlock()
	now := time.Now()
	downloaded := task.downloaded.Load()
	if task.size > 0 {
		downloaded = max(0, min(downloaded, task.size))
	}
	if elapsed := now.Sub(task.lastSample); elapsed > 0 {
		task.speedBps = int64(float64(downloaded-task.lastBytes) / elapsed.Seconds())
		task.lastBytes = downloaded
		task.lastSample = now
	}
	if task.state == "completed" || task.state == "failed" || task.state == "paused" || task.state == "verifying" {
		task.speedBps = 0
	}
	snapshot := DownloadSnapshot{
		Kind:                   "download",
		ID:                     task.id,
		Name:                   task.name,
		AddedAt:                task.addedAt,
		State:                  task.state,
		Source:                 task.target,
		Location:               task.final,
		Size:                   task.size,
		Downloaded:             downloaded,
		BytesDownloaded:        downloaded,
		SpeedBps:               task.speedBps,
		Error:                  task.err,
		ErrorReason:            task.errorReason,
		SinglePath:             task.singlePath.Load(),
		CanResume:              (task.state == "paused" || task.state == "failed") && task.resumePath != "",
		AutoRetry:              task.autoRetry,
		AddressRefreshRequired: task.addressRefreshRequired,
		SHA256:                 task.sha256,
		RestartedFromStart:     task.restartedFromStart,
		VerificationDone:       task.verificationDone.Load(),
		VerificationTotal:      task.verificationTotal.Load(),
		Networks:               make([]DownloadNetworkSnapshot, 0, len(task.networks)),
	}
	if task.state == "verifying" {
		snapshot.VerificationStatus = task.verificationStatus
		if task.verificationTotal.Load() > 0 {
			snapshot.VerificationPct = min(100, float64(task.verificationDone.Load())*100/float64(task.verificationTotal.Load()))
		}
	}
	if task.replaceTo != "" {
		snapshot.Location = task.replaceTo
	}
	if task.size > 0 {
		snapshot.Progress = max(0, min(100, float64(downloaded)*100/float64(task.size)))
	}
	for _, meter := range task.networks {
		current := meter.bytes.Load()
		elapsed := now.Sub(meter.lastSample).Seconds()
		if elapsed <= 0 {
			elapsed = 0.001
		}
		rate := int64(float64(current-meter.last) / elapsed)
		if task.state == "completed" || task.state == "failed" || task.state == "cancelled" {
			rate = 0
		}
		meter.last = current
		meter.lastSample = now
		snapshot.Networks = append(snapshot.Networks, DownloadNetworkSnapshot{
			InterfaceIndex: meter.network.InterfaceIndex,
			Name:           meter.network.Name,
			Address:        meter.network.Address,
			Downloaded:     current,
			SpeedBps:       rate,
		})
	}
	return snapshot
}

func defaultDownloadDirectory() string {
	// Prefer D:\Downloads when D: exists and no configured path is set.
	// Skip this preference under the test filesystem guard so tests remain isolated.
	if runtime.GOOS == "windows" && filesystemPathGuard == nil {
		for _, root := range []string{`D:\`, `D:/`} {
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				dir := filepath.Join(`D:\`, "Downloads")
				if err := os.MkdirAll(dir, 0755); err == nil {
					return dir
				}
				// If D:\Downloads can't be created, still prefer a D:\Splixo Downloads fallback.
				fallback := filepath.Join(`D:\`, "Splixo Downloads")
				if mkErr := os.MkdirAll(fallback, 0755); mkErr == nil {
					return fallback
				}
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "Downloads")
	}
	if current, err := user.Current(); err == nil && strings.TrimSpace(current.HomeDir) != "" {
		return filepath.Join(current.HomeDir, "Downloads")
	}
	return filepath.Join(os.TempDir(), "Splixo Downloads")
}
