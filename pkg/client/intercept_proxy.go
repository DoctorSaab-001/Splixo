package client

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/cert"
	mitmproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// InterceptStatus is returned by GET /api/intercept/status and consumed by the
// WPF Settings UI and the Brave extension proxy controller.
type InterceptStatus struct {
	Supported          bool     `json:"supported"`
	Enabled            bool     `json:"enabled"`
	Running            bool     `json:"running"`
	Host               string   `json:"host"`
	Port               int      `json:"port"`
	ProxyAddress       string   `json:"proxyAddress"`
	PACPath            string   `json:"pacPath"`
	CAInstalled        bool     `json:"caInstalled"`
	CATrusted          bool     `json:"caTrusted"`
	CACommonName       string   `json:"caCommonName"`
	CAThumbprint       string   `json:"caThumbprint"`
	BypassDomains      []string `json:"bypassDomains"`
	ExcludedExtensions []string `json:"excludedExtensions"`
	RangeMedia         bool     `json:"rangeMedia"`
	InterceptPDF       bool     `json:"interceptPdf"`
	LastError          string   `json:"lastError"`
}

type interceptCapture struct {
	Key           string
	URL           string
	Method        string
	Filename      string
	Headers       map[string]string
	ContentLength int64
	AcceptRanges  bool
	Reason        string
}

// InterceptManager owns the local HTTP/2-capable MITM proxy, the per-install
// Root CA, and the handoff of intercepted responses to DownloadManager.
type InterceptManager struct {
	opMu sync.Mutex
	mu   sync.RWMutex

	proxy    *mitmproxy.Proxy
	listener net.Listener
	done     chan struct{}
	ca       *interceptCA
	caDir    string

	enabled    bool
	running    bool
	port       int
	lastError  string
	settings   InterceptSettings
	downloads  *DownloadManager
	config     *ConfigStore
	dedup      *transferDedupGuard
	ctx        context.Context
	cancel     context.CancelFunc

	// Test hooks. Production leaves these nil so package defaults are used.
	trustCheck     func(*x509.Certificate) bool
	trustInstall   func(string) error
	trustUninstall func(*x509.Certificate) error
	networkLister  func() ([]DownloadNetwork, error)
	captureSink    func(interceptCapture)
}

func NewInterceptManager(downloads *DownloadManager, config *ConfigStore, dedup *transferDedupGuard) *InterceptManager {
	if dedup == nil {
		dedup = newTransferDedupGuard(defaultTransferDedupTTL)
	}
	ctx, cancel := context.WithCancel(context.Background())
	manager := &InterceptManager{
		caDir:       interceptCADirectory(),
		settings:    InterceptSettings{BypassDomains: defaultInterceptBypassDomains(), ExcludedExtensions: defaultInterceptExcludedExtensions()},
		downloads:   downloads,
		config:      config,
		dedup:       dedup,
		ctx:         ctx,
		cancel:      cancel,
		networkLister: ListDownloadNetworks,
	}
	if config != nil {
		cfg := config.InterceptConfig()
		manager.enabled = cfg.Enabled
		manager.settings = InterceptSettings{
			BypassDomains:      normalizeDomainList(cfg.BypassDomains),
			ExcludedExtensions: defaultInterceptExcludedExtensions(),
			RangeMedia:         cfg.RangeMedia,
			InterceptPDF:       cfg.InterceptPDF,
		}
		if manager.settings.BypassDomains == nil {
			manager.settings.BypassDomains = []string{}
		}
	}
	return manager
}

func (m *InterceptManager) isTrusted(cert *x509.Certificate) bool {
	if m.trustCheck != nil {
		return m.trustCheck(cert)
	}
	return isInterceptCATrusted(cert)
}

func (m *InterceptManager) installTrust(certPath string) error {
	if m.trustInstall != nil {
		return m.trustInstall(certPath)
	}
	return installInterceptCATrust(certPath)
}

func (m *InterceptManager) uninstallTrust(cert *x509.Certificate) error {
	if m.trustUninstall != nil {
		return m.trustUninstall(cert)
	}
	return uninstallInterceptCATrust(cert)
}

func (m *InterceptManager) setError(err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	m.mu.Lock()
	m.lastError = message
	m.mu.Unlock()
}

func (m *InterceptManager) caPaths() (string, string) {
	dir := m.caDir
	if strings.TrimSpace(dir) == "" {
		dir = interceptCADirectory()
	}
	return filepath.Join(dir, interceptCACertFileName), filepath.Join(dir, interceptCAKeyFileName)
}

func (m *InterceptManager) ensureCALocked() (*interceptCA, error) {
	m.mu.RLock()
	ca := m.ca
	m.mu.RUnlock()
	if ca != nil {
		return ca, nil
	}
	ca, err := loadOrCreateInterceptCA(m.caDir)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.ca = ca
	m.mu.Unlock()
	return ca, nil
}

func (m *InterceptManager) persistConfig(enabled bool) error {
	if m.config == nil {
		return nil
	}
	m.mu.RLock()
	cfg := InterceptConfig{
		Enabled:       enabled,
		BypassDomains: append([]string(nil), m.settings.BypassDomains...),
		RangeMedia:    m.settings.RangeMedia,
		InterceptPDF:  m.settings.InterceptPDF,
	}
	m.mu.RUnlock()
	if cfg.BypassDomains == nil {
		cfg.BypassDomains = []string{}
	}
	return m.config.SetInterceptConfig(cfg)
}

// RestoreOnStartup resumes the proxy when the user previously left
// Zero-Trace Browser Intercept enabled and the CA is still present and trusted.
func (m *InterceptManager) RestoreOnStartup() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.RLock()
	enabled := m.enabled
	m.mu.RUnlock()
	if !enabled {
		return
	}
	certPath, keyPath := m.caPaths()
	if _, err := os.Stat(certPath); err != nil {
		m.disableAfterStartupFailure("Local CA certificate is missing; install the Splixo Root CA again to resume interception.")
		return
	}
	if _, err := os.Stat(keyPath); err != nil {
		m.disableAfterStartupFailure("Local CA key is missing; install the Splixo Root CA again to resume interception.")
		return
	}
	ca, err := loadInterceptCA(certPath, keyPath)
	if err != nil {
		m.disableAfterStartupFailure("Local CA could not be loaded: " + err.Error())
		return
	}
	if !m.isTrusted(ca.cert) {
		m.disableAfterStartupFailure("Splixo Root CA is no longer trusted; install it again to resume interception.")
		return
	}
	m.mu.Lock()
	m.ca = ca
	m.mu.Unlock()
	if err := m.startProxyLocked(ca); err != nil {
		m.disableAfterStartupFailure("Could not start the local intercept proxy: " + err.Error())
		return
	}
	m.mu.Lock()
	m.enabled = true
	m.lastError = ""
	m.mu.Unlock()
}

func (m *InterceptManager) disableAfterStartupFailure(message string) {
	m.mu.Lock()
	m.enabled = false
	m.lastError = message
	m.mu.Unlock()
	_ = m.persistConfig(false)
}

// Enable starts the intercept proxy only if the Root CA already exists and is
// trusted. It never invokes the certutil trust prompt.
func (m *InterceptManager) Enable() (InterceptStatus, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	ca, err := m.ensureCALocked()
	if err != nil {
		m.setError(err)
		return m.Status(), err
	}
	if !m.isTrusted(ca.cert) {
		err := errors.New("Splixo Root CA is not trusted yet. Use Install CA & Enable first.")
		m.setError(err)
		return m.Status(), err
	}
	if err := m.startProxyLocked(ca); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	m.mu.Lock()
	m.enabled = true
	m.lastError = ""
	m.mu.Unlock()
	if err := m.persistConfig(true); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	return m.Status(), nil
}

// Disable stops the intercept proxy while keeping the installed Root CA.
func (m *InterceptManager) Disable() (InterceptStatus, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopProxyLocked()
	m.mu.Lock()
	m.enabled = false
	m.lastError = ""
	m.mu.Unlock()
	if err := m.persistConfig(false); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	return m.Status(), nil
}

// InstallCAAndEnable creates (or loads) the unique local Root CA, installs it
// into the Windows CurrentUser Root store via certutil's native prompt, and
// starts the loopback-only intercept proxy.
func (m *InterceptManager) InstallCAAndEnable() (InterceptStatus, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	ca, err := m.ensureCALocked()
	if err != nil {
		m.setError(err)
		return m.Status(), err
	}
	if !m.isTrusted(ca.cert) {
		if err := m.installTrust(ca.certPath); err != nil {
			m.setError(err)
			return m.Status(), err
		}
		if !m.isTrusted(ca.cert) {
			err := errors.New("Windows did not trust the Splixo Root CA. Choose Yes on the certificate prompt and try again.")
			m.setError(err)
			return m.Status(), err
		}
	}
	if err := m.startProxyLocked(ca); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	m.mu.Lock()
	m.enabled = true
	m.lastError = ""
	m.mu.Unlock()
	if err := m.persistConfig(true); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	return m.Status(), nil
}

// UninstallCA stops the proxy and removes the Splixo Root CA from the current
// user's trusted root store, then deletes the local CA files.
func (m *InterceptManager) UninstallCA() (InterceptStatus, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopProxyLocked()
	m.mu.Lock()
	m.enabled = false
	m.mu.Unlock()
	_ = m.persistConfig(false)

	m.mu.RLock()
	ca := m.ca
	m.mu.RUnlock()
	if ca == nil {
		certPath, keyPath := m.caPaths()
		if loaded, err := loadInterceptCA(certPath, keyPath); err == nil {
			ca = loaded
		}
	}
	if ca != nil && m.isTrusted(ca.cert) {
		if err := m.uninstallTrust(ca.cert); err != nil {
			m.setError(err)
			return m.Status(), err
		}
		if m.isTrusted(ca.cert) {
			err := errors.New("Windows did not remove the Splixo Root CA from the trusted root store")
			m.setError(err)
			return m.Status(), err
		}
	}
	if err := removeInterceptCAFiles(m.caDir); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	m.mu.Lock()
	m.ca = nil
	m.lastError = ""
	m.mu.Unlock()
	return m.Status(), nil
}

// SetBypassDomains replaces the bypass list and persists it.
func (m *InterceptManager) SetBypassDomains(values []string) (InterceptStatus, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	normalized := normalizeDomainList(values)
	if len(normalized) == 0 {
		// An empty bypass list resets to the default banking/auth bypass
		// domains rather than wiping them out.
		normalized = defaultInterceptBypassDomains()
	}
	m.mu.Lock()
	m.settings.BypassDomains = normalized
	enabled := m.enabled
	m.mu.Unlock()
	if err := m.persistConfig(enabled); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	return m.Status(), nil
}

// UpdateSettings applies partial Settings changes (bypass list and classifier
// flags) without changing the enabled state.
func (m *InterceptManager) UpdateSettings(bypassDomains *[]string, rangeMedia, interceptPDF *bool) (InterceptStatus, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if bypassDomains != nil {
		normalized := normalizeDomainList(*bypassDomains)
		if len(normalized) == 0 {
			// An empty bypass list resets to the default banking/auth bypass
			// domains rather than wiping them out.
			normalized = defaultInterceptBypassDomains()
		}
		m.settings.BypassDomains = normalized
	}
	if rangeMedia != nil {
		m.settings.RangeMedia = *rangeMedia
	}
	if interceptPDF != nil {
		m.settings.InterceptPDF = *interceptPDF
	}
	enabled := m.enabled
	m.mu.Unlock()
	if err := m.persistConfig(enabled); err != nil {
		m.setError(err)
		return m.Status(), err
	}
	return m.Status(), nil
}

func (m *InterceptManager) startProxyLocked(ca *interceptCA) error {
	m.mu.RLock()
	alreadyRunning := m.running && m.proxy != nil && m.ca == ca
	m.mu.RUnlock()
	if alreadyRunning {
		return nil
	}
	m.stopProxyLocked()

	p, err := mitmproxy.NewProxy(&mitmproxy.Options{
		Addr:              "127.0.0.1:0",
		StreamLargeBodies: 5 * 1024 * 1024,
		NewCaFunc: func() (cert.CA, error) {
			return ca, nil
		},
	})
	if err != nil {
		return fmt.Errorf("create local intercept proxy: %w", err)
	}
	// Never use the OS/environment upstream proxy: Splixo should connect to the
	// origin with the same direct route as its downloader, not recursively
	// through itself or another system proxy.
	p.SetUpstreamProxy(func(*http.Request) (*url.URL, error) { return nil, nil })
	p.SetShouldInterceptRule(func(req *http.Request) bool {
		return m.shouldInterceptCONNECT(req)
	})
	p.AddAddon(&interceptAddon{manager: m})

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = p.Close()
		return fmt.Errorf("bind local intercept proxy on 127.0.0.1: %w", err)
	}
	port := 0
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		port = tcpAddr.Port
	}
	done := make(chan struct{})
	m.mu.Lock()
	m.proxy = p
	m.listener = listener
	m.done = done
	m.ca = ca
	m.port = port
	m.running = true
	m.mu.Unlock()

	go func() {
		defer close(done)
		serveErr := p.Serve(listener)
		m.mu.Lock()
		if m.proxy == p {
			m.running = false
			m.port = 0
			m.proxy = nil
			m.listener = nil
			m.done = nil
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && !errors.Is(serveErr, net.ErrClosed) {
			m.lastError = "local intercept proxy stopped: " + serveErr.Error()
		}
		m.mu.Unlock()
	}()
	log.Printf("[Intercept] Local HTTPS proxy listening on 127.0.0.1:%d", port)
	return nil
}

func (m *InterceptManager) stopProxyLocked() {
	m.mu.Lock()
	p := m.proxy
	listener := m.listener
	done := m.done
	m.proxy = nil
	m.listener = nil
	m.done = nil
	m.running = false
	m.port = 0
	m.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	if p != nil {
		_ = p.Close()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

// Stop shuts the intercept proxy down during graceful client shutdown. The
// extension's PAC script falls back to DIRECT and its poll clears chrome.proxy
// once /api/intercept/status stops reporting an active proxy.
func (m *InterceptManager) Stop() {
	if m == nil {
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopProxyLocked()
}

func (m *InterceptManager) shouldInterceptCONNECT(req *http.Request) bool {
	host := ""
	if req != nil {
		host = req.Host
		if host == "" && req.URL != nil {
			host = req.URL.Host
		}
	}
	m.mu.RLock()
	bypass := append([]string(nil), m.settings.BypassDomains...)
	m.mu.RUnlock()
	return !isBypassedHost(host, bypass)
}

// Status returns a point-in-time snapshot. It reads the CA files when the
// proxy is paused so the Settings UI can still report CA presence/trust.
func (m *InterceptManager) Status() InterceptStatus {
	m.mu.RLock()
	enabled := m.enabled
	running := m.running
	port := m.port
	lastError := m.lastError
	ca := m.ca
	settings := InterceptSettings{
		BypassDomains:      append([]string(nil), m.settings.BypassDomains...),
		ExcludedExtensions: append([]string(nil), m.settings.ExcludedExtensions...),
		RangeMedia:         m.settings.RangeMedia,
		InterceptPDF:       m.settings.InterceptPDF,
	}
	m.mu.RUnlock()

	caInstalled := false
	caTrusted := false
	commonName := ""
	thumbprint := ""
	if ca == nil {
		certPath, keyPath := m.caPaths()
		if _, err := os.Stat(certPath); err == nil {
			if loaded, loadErr := loadInterceptCA(certPath, keyPath); loadErr == nil {
				ca = loaded
			}
		}
	}
	if ca != nil {
		caInstalled = true
		commonName = ca.cert.Subject.CommonName
		thumbprint = certificateThumbprint(ca.cert)
		caTrusted = m.isTrusted(ca.cert)
	}
	if settings.BypassDomains == nil {
		settings.BypassDomains = []string{}
	}
	address := ""
	if running && port > 0 {
		address = fmt.Sprintf("127.0.0.1:%d", port)
	}
	return InterceptStatus{
		Supported:          runtime.GOOS == "windows",
		Enabled:            enabled,
		Running:            running,
		Host:               "127.0.0.1",
		Port:               port,
		ProxyAddress:       address,
		PACPath:            "/api/intercept/pac",
		CAInstalled:        caInstalled,
		CATrusted:          caTrusted,
		CACommonName:       commonName,
		CAThumbprint:       thumbprint,
		BypassDomains:      settings.BypassDomains,
		ExcludedExtensions: settings.ExcludedExtensions,
		RangeMedia:         settings.RangeMedia,
		InterceptPDF:       settings.InterceptPDF,
		LastError:          lastError,
	}
}

// PACScript renders a PAC file that routes browser HTTP/HTTPS traffic through
// the loopback proxy with DIRECT fallback and local/LAN/bypass exclusions.
func (m *InterceptManager) PACScript() string {
	status := m.Status()
	port := status.Port
	active := status.Running && status.Port > 0
	bypass, _ := json.Marshal(status.BypassDomains)
	proxyRules := `"DIRECT"`
	if active {
		proxyRules = fmt.Sprintf(`"PROXY 127.0.0.1:%d; DIRECT"`, port)
	}
	return fmt.Sprintf(`function FindProxyForURL(url, host) {
  if (!host) return "DIRECT";
  host = host.toLowerCase();
  if (host === "localhost" || host === "127.0.0.1" || host === "::1" ||
      host === "[::1]" || isPlainHostName(host)) return "DIRECT";
  if (host === "local" || dnsDomainIs(host, ".localhost") || dnsDomainIs(host, ".local") ||
      dnsDomainIs(host, ".lan") || dnsDomainIs(host, ".internal") ||
      dnsDomainIs(host, ".home.arpa")) return "DIRECT";
  if (isPrivateIPv4(host)) return "DIRECT";
  var bypass = %s;
  for (var i = 0; i < bypass.length; i++) {
    var d = String(bypass[i]).toLowerCase();
    if (!d) continue;
    if (d.indexOf("/") !== -1) continue;
    if (host === d || dnsDomainIs(host, "." + d)) return "DIRECT";
  }
  return %s;
}
function isPrivateIPv4(host) {
  var parts = host.split(".");
  if (parts.length !== 4) return false;
  var a = parseInt(parts[0], 10);
  var b = parseInt(parts[1], 10);
  if (isNaN(a) || isNaN(b)) return false;
  if (a === 10 || a === 127) return true;
  if (a === 192 && b === 168) return true;
  if (a === 169 && b === 254) return true;
  if (a === 172 && b >= 16 && b <= 31) return true;
  if (a === 100 && b >= 64 && b <= 127) return true;
  return false;
}
`, string(bypass), proxyRules)
}

// interceptAddon hooks response headers before go-mitmproxy reads the response
// body, enabling the HTTP 204 hijack without ever forwarding download bytes to
// the browser.
type interceptAddon struct {
	mitmproxy.BaseAddon
	manager *InterceptManager
}

func (a *interceptAddon) Responseheaders(f *mitmproxy.Flow) {
	if a == nil || a.manager == nil || f == nil {
		return
	}
	a.manager.handleResponseHeaders(f)
}

func interceptRequestHeaders(header http.Header) map[string]string {
	out := make(map[string]string, 4)
	for _, name := range []string{"Cookie", "User-Agent", "Referer", "Authorization"} {
		value := header.Get(name)
		if strings.TrimSpace(value) == "" {
			continue
		}
		out[strings.ToLower(name)] = value
	}
	return out
}

func (m *InterceptManager) handleResponseHeaders(f *mitmproxy.Flow) {
	if f == nil || f.Request == nil || f.Response == nil {
		return
	}
	if !strings.EqualFold(f.Request.Method, http.MethodGet) || f.Response.StatusCode != http.StatusOK {
		return
	}
	m.mu.RLock()
	enabled := m.enabled
	settings := InterceptSettings{
		BypassDomains:      append([]string(nil), m.settings.BypassDomains...),
		ExcludedExtensions: append([]string(nil), m.settings.ExcludedExtensions...),
		RangeMedia:         m.settings.RangeMedia,
		InterceptPDF:       m.settings.InterceptPDF,
	}
	m.mu.RUnlock()
	if !enabled || f.Request.URL == nil {
		return
	}
	decision := classifyInterceptResponse(f.Request.Method, f.Request.Header, f.Response.Header, f.Request.URL, f.Response.StatusCode, settings)
	if !decision.Intercept {
		return
	}
	target := f.Request.URL.String()
	key := transferDedupKey(target)
	if !m.dedup.Claim(key) {
		log.Printf("[Intercept] duplicate capture ignored for %s", redactDiagnosticText(target))
		return
	}
	filename := decision.Filename
	if filename == "download.bin" {
		filename = ""
	}
	capture := interceptCapture{
		Key:           key,
		URL:           target,
		Method:        f.Request.Method,
		Filename:      filename,
		Headers:       interceptRequestHeaders(f.Request.Header),
		ContentLength: decision.ContentLength,
		AcceptRanges:  decision.AcceptRanges,
		Reason:        decision.Reason,
	}

	// Hijack before the upstream body is read: go-mitmproxy calls reply() and
	// returns as soon as Response.Body is non-nil, so no download bytes reach
	// Brave. A bare 204 prevents download bubbles, onCreated, Save As, and
	// brave://downloads history entries.
	f.Response.StatusCode = http.StatusNoContent
	f.Response.Header = http.Header{"Cache-Control": []string{"no-store"}}
	f.Response.Body = []byte{}
	f.Response.BodyReader = nil

	log.Printf("[Intercept] 204 hijack (%s -> %s) %s", decision.Reason, filename, redactDiagnosticText(target))
	m.enqueueCapture(capture)
}

func (m *InterceptManager) enqueueCapture(capture interceptCapture) {
	if m.captureSink != nil {
		m.captureSink(capture)
		return
	}
	go m.startDownloadCapture(capture)
}

func (m *InterceptManager) baseContext() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

func (m *InterceptManager) startDownloadCapture(capture interceptCapture) {
	defer m.dedup.Release(capture.Key)
	if m.downloads == nil {
		m.setError(errors.New("download manager is unavailable for intercepted browser downloads"))
		return
	}
	lister := m.networkLister
	if lister == nil {
		lister = ListDownloadNetworks
	}
	networks, err := lister()
	if err != nil || len(networks) == 0 {
		if err == nil {
			err = errors.New("no active network adapters are available")
		}
		m.setError(fmt.Errorf("intercepted download could not select a network: %w", err))
		log.Printf("[Intercept] Capture failed for %s: %v", redactDiagnosticText(capture.URL), err)
		return
	}
	indices := make([]int, 0, len(networks))
	for _, network := range networks {
		if network.InterfaceIndex > 0 {
			indices = append(indices, network.InterfaceIndex)
		}
	}
	if len(indices) == 0 {
		m.setError(errors.New("no active network adapters are available for intercepted browser downloads"))
		return
	}
	ctx, cancel := context.WithTimeout(m.baseContext(), 60*time.Second)
	defer cancel()
	options := DownloadStartOptions{}
	if capture.Filename != "" {
		options.Filename = capture.Filename
	}
	snapshot, err := m.downloads.StartWithOptions(ctx, capture.URL, indices, capture.Headers, options)
	if err != nil {
		var conflict *duplicateTransferConflict
		if errors.As(err, &conflict) {
			log.Printf("[Intercept] Download already exists in Splixo: %s", redactDiagnosticText(capture.URL))
			return
		}
		m.setError(fmt.Errorf("intercepted download failed to start: %w", err))
		log.Printf("[Intercept] Capture failed for %s: %v", redactDiagnosticText(capture.URL), err)
		return
	}
	m.mu.Lock()
	if strings.HasPrefix(m.lastError, "intercepted download") {
		m.lastError = ""
	}
	m.mu.Unlock()
	log.Printf("[Intercept] Captured %s as %s (%s)", redactDiagnosticText(capture.URL), snapshot.Name, snapshot.ID)
}
