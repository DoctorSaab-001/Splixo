package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/DoctorSaab-001/splixo/pkg/profiles"
	"github.com/DoctorSaab-001/splixo/web"
)

// UIServer serves the modern Gaming Booster Dashboard and REST API.
type UIServer struct {
	profileMgr                   *profiles.Manager
	downloads                    *DownloadManager
	torrents                     *TorrentManager
	youtube                      *YouTubeManager
	browserIntegrationMu         sync.Mutex
	browserIntegrationLastSeen   time.Time
	browserDuplicateMu           sync.Mutex
	browserDuplicateNotices      []browserDuplicateNotice
	browserDuplicatePromptMu     sync.Mutex
	browserDuplicatePrompts      []browserDuplicatePrompt
	systemTraffic                *systemTrafficMeter
	localProxy                   *LocalProxyManager
	localRouter                  localSystemRouter
	systemProxy                  *SystemProxyManager
	intercept                    *InterceptManager
	transferDedup                *transferDedupGuard
	webDir                       string
	server                       *http.Server
	configStore                  *ConfigStore
	tcpPingLimiter               tcpPingLimiter
	systemProxyMu                sync.Mutex
	systemProxyStartedLocalProxy bool
	shutdownOnce                 sync.Once
	openDesktopWindow            func()
}

// NewUIServer creates a new dashboard UI server.
func NewUIServer(pm *profiles.Manager, webDir string) *UIServer {
	if webDir == "" {
		exe, _ := os.Executable()
		candidates := []string{
			filepath.Join(filepath.Dir(exe), "web"),
			"web",
		}
		for _, c := range candidates {
			if info, err := os.Stat(c); err == nil && info.IsDir() {
				webDir = c
				break
			}
		}
	}

	if pm == nil {
		pm, _ = profiles.NewManager("")
	}

	cs := NewConfigStore("")
	if pm != nil {
		cfg := cs.Get()
		for _, g := range cfg.CustomGames {
			_ = pm.AddGame(g)
		}
	}

	router := newLocalSystemRouter()
	if router.Status().Available {
		if err := router.SetAdapterRateLimits(cs.Get().AdapterRateCaps); err != nil {
			log.Printf("[Local Router] Could not restore adapter rate limits: %v", err)
		}
	}

	downloadDir := defaultDownloadDirectory()
	if configured := strings.TrimSpace(cs.Get().DownloadDirectory); filepath.IsAbs(configured) {
		downloadDir = filepath.Clean(configured)
	} else {
		// Persist default on first run so Settings/API show a stable location.
		if err := cs.SetDownloadDirectory(downloadDir); err != nil {
			log.Printf("[Config] Could not persist default download folder %q: %v", downloadDir, err)
		}
	}
	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		log.Printf("[Config] Could not create download folder %q: %v", downloadDir, err)
	}
	torrentManager := NewTorrentManager(downloadDir)
	if err := torrentManager.SetOutputDirectory(downloadDir); err != nil {
		log.Printf("[Torrent] Could not apply configured download folder: %v", err)
	}

	downloads := NewDownloadManager(downloadDir)
	dedup := newTransferDedupGuard(defaultTransferDedupTTL)
	intercept := NewInterceptManager(downloads, cs, dedup)
	server := &UIServer{
		profileMgr:    pm,
		downloads:     downloads,
		youtube:      NewYouTubeManager(downloadDir),
		torrents:      torrentManager,
		systemTraffic: newSystemTrafficMeter(),
		localProxy:    NewLocalProxyManager(),
		localRouter:   router,
		systemProxy:   NewSystemProxyManager(),
		intercept:     intercept,
		transferDedup: dedup,
		webDir:        webDir,
		configStore:   cs,
	}
	connectTransferManagers(server.downloads, server.torrents)
	server.downloads.autoResumePaused(context.Background())
	server.torrents.autoResumePaused(context.Background())
	intercept.RestoreOnStartup()
	return server
}

// setupRoutes registers all dashboard API routes and web filesystem handlers.
func (u *UIServer) setupRoutes() *http.ServeMux {
	mux := http.NewServeMux()

	// API Routes
	mux.HandleFunc("/api/status", u.handleStatus)
	mux.HandleFunc("/api/download-networks", u.handleDownloadNetworks)
	mux.HandleFunc("/api/network-binding-status", u.handleNetworkBindingStatus)
	mux.HandleFunc("/api/download-location", u.handleDownloadLocation)
	mux.HandleFunc("/api/browser-integration", u.handleBrowserIntegration)
	mux.HandleFunc("/api/browser-integration/heartbeat", u.handleBrowserIntegrationHeartbeat)
	mux.HandleFunc("/api/preferences", u.handlePreferences)
	mux.HandleFunc("/api/browser-downloads/pending", u.handleBrowserDuplicateHandoff)
	mux.HandleFunc("/api/browser-downloads/prompt", u.handleBrowserDuplicatePrompt)
	mux.HandleFunc("/api/system-traffic", u.handleSystemTraffic)
	mux.HandleFunc("/api/downloads", u.handleDownloads)
	mux.HandleFunc("/api/youtube/formats", u.handleYouTubeFormats)
	mux.HandleFunc("/api/youtube/download", u.handleYouTubeDownload)
	mux.HandleFunc("/api/youtube/jobs", u.handleYouTubeJobs)
	mux.HandleFunc("/api/youtube/history", u.handleYouTubeHistory)
	mux.HandleFunc("/api/youtube/cancel", u.handleYouTubeCancel)
	mux.HandleFunc("/api/youtube/resume", u.handleYouTubeResume)
	mux.HandleFunc("/api/downloads/probe", u.handleDownloadProbe)
	mux.HandleFunc("/api/downloads/cancel", u.handleCancelDownload)
	mux.HandleFunc("/api/downloads/resume", u.handleResumeDownload)
	mux.HandleFunc("/api/downloads/refresh", u.handleRefreshDownloadAddress)
	mux.HandleFunc("/api/downloads/discard", u.handleDiscardDownload)
	mux.HandleFunc("/api/downloads/action", u.handleDownloadAction)
	mux.HandleFunc("/api/torrents", u.handleTorrents)
	mux.HandleFunc("/api/torrents/cancel", u.handleCancelTorrent)
	mux.HandleFunc("/api/torrents/resume", u.handleResumeTorrent)
	mux.HandleFunc("/api/torrents/discard", u.handleDiscardTorrent)
	mux.HandleFunc("/api/torrents/selection", u.handleTorrentSelection)
	mux.HandleFunc("/api/torrents/action", u.handleTorrentAction)
	mux.HandleFunc("/api/desktop/status", u.handleDesktopStatus)
	mux.HandleFunc("/api/select-transfer-folder", u.handleSelectTransferFolder)
	mux.HandleFunc("/api/local-proxy", u.handleLocalProxy)
	mux.HandleFunc("/api/local-router", u.handleLocalRouter)
	mux.HandleFunc("/api/local-router/rate-limit", u.handleLocalRouterRateLimit)
	mux.HandleFunc("/api/launch-proxy", u.handleProxyLaunch)
	mux.HandleFunc("/api/system-proxy", u.handleSystemProxy)
	mux.HandleFunc("/api/intercept/status", u.handleInterceptStatus)
	mux.HandleFunc("/api/intercept/bypass", u.handleInterceptBypass)
	mux.HandleFunc("/api/intercept/pac", u.handleInterceptPAC)
	mux.HandleFunc("/api/intercept/install-ca", u.handleInterceptInstallCA)
	mux.HandleFunc("/api/intercept/uninstall-ca", u.handleInterceptUninstallCA)
	mux.HandleFunc("/api/games", u.handleGames)
	mux.HandleFunc("/api/detected-processes", u.handleDetectedProcesses)
	mux.HandleFunc("/api/game-connections", u.handleGameConnections)
	mux.HandleFunc("/api/route-detail", u.handleRouteDetail)
	mux.HandleFunc("/api/add-game", u.handleAddGame)
	mux.HandleFunc("/api/tweak", u.handleTweak)
	mux.HandleFunc("/api/system-info", u.handleSystemInfo)
	mux.HandleFunc("/api/relaunch-admin", u.handleRelaunchAdmin)
	mux.HandleFunc("/api/shutdown", u.handleShutdown)
	mux.HandleFunc("/api/diagnose-network", u.handleNetworkDiagnostics)
	mux.HandleFunc("/api/firewall/setup", u.handleFirewallSetup)
	mux.HandleFunc("/api/tcping", u.handleTCPPing)
	mux.HandleFunc("/api/game-server-history", u.handleGameServerHistory)
	mux.HandleFunc("/api/diagnose-bufferbloat", u.handleDiagnoseBufferbloat)
	mux.HandleFunc("/api/diagnostics/export", u.handleDiagnosticsExport)
	mux.HandleFunc("/api/diagnostics/import", u.handleDiagnosticsImport)
	// Static Web Assets (disk prioritization with embedded binary fallback)
	fs := http.FileServer(web.GetFileSystem(u.webDir))
	mux.Handle("/", fs)

	return mux
}

// Start listens on the specified address (e.g. "127.0.0.1:18889").
func (u *UIServer) Start(addr string) error {
	mux := u.setupRoutes()
	if u.localProxy == nil {
		u.localProxy = NewLocalProxyManager()
	}
	if u.systemProxy == nil {
		u.systemProxy = NewSystemProxyManager()
	}
	defer u.shutdownResources()

	u.server = &http.Server{
		Addr:         addr,
		Handler:      withLocalRequestGuard(mux),
		ReadTimeout: 10 * time.Second,
		// yt-dlp probes routinely take longer than 10 seconds; keep responses
		// writable for the full probe timeout so callers receive the JSON.
		WriteTimeout: 3 * time.Minute,
	}

	log.Printf("[Dashboard] Web Dashboard active at http://%s", addr)
	err := u.server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (u *UIServer) Shutdown(ctx context.Context) error {
	if u.server == nil {
		u.shutdownResources()
		return nil
	}
	err := u.server.Shutdown(ctx)
	u.shutdownResources()
	return err
}

func (u *UIServer) shutdownResources() {
	u.shutdownOnce.Do(func() {
		u.systemProxyMu.Lock()
		defer u.systemProxyMu.Unlock()
		if u.intercept != nil {
			u.intercept.Stop()
		}
		if u.systemProxy != nil {
			if err := u.systemProxy.Restore(); err != nil {
				log.Printf("[System Proxy] Restore on exit failed: %v", err)
			}
		}
		if u.localProxy != nil {
			u.localProxy.Stop()
		}
		if u.localRouter != nil {
			if err := u.localRouter.Close(); err != nil {
				log.Printf("[Local Router] Shutdown failed: %v", err)
			}
		}
		if u.torrents != nil {
			if err := u.torrents.Close(); err != nil {
				log.Printf("[Torrent] Shutdown failed: %v", err)
			}
		}
		if u.downloads != nil {
			if err := u.downloads.Close(); err != nil {
				log.Printf("[Downloads] Shutdown failed: %v", err)
			}
		}
		u.systemProxyStartedLocalProxy = false
		u.expireBrowserDuplicatePrompts()
	})
}

func (u *UIServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"localRouter": u.routerStatus()})
}

func (u *UIServer) handleDesktopStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	freeBytes, err := freeDiskBytes(u.downloadLocation())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "read free disk space: "+err.Error())
		return
	}
	dhtNodes := 0
	if u.torrents != nil {
		for _, task := range u.torrents.List() {
			dhtNodes += task.DHTNodes
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"freeBytes": freeBytes,
		"dhtNodes":  dhtNodes,
	})
}

func (u *UIServer) SetOpenDesktopWindow(fn func()) { u.openDesktopWindow = fn }

func (u *UIServer) handlePreferences(w http.ResponseWriter, r *http.Request) {
	if u.configStore == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "preferences unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rememberedDuplicateAction": u.configStore.RememberedDuplicateAction(),
		})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		var req struct {
			RememberedDuplicateAction string `json:"rememberedDuplicateAction"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid preferences: "+err.Error())
			return
		}
		if err := u.configStore.SetRememberedDuplicateAction(req.RememberedDuplicateAction); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (u *UIServer) routerStatus() localRouterStatus {
	status := u.localRouter.Status()
	status.AdapterRateCaps = u.configStore.Get().AdapterRateCaps
	return status
}

func (u *UIServer) handleGames(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	catalog := u.profileMgr.Catalog()
	_ = json.NewEncoder(w).Encode(catalog.Games)
}

// handleDetectedProcesses reports which configured game processes are running
// right now, using a single local process-table scan. It is a detection aid
// only: it does not change routing and does not attach to any game process.
func (u *UIServer) handleDetectedProcesses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	catalog := u.profileMgr.Catalog()

	type gameProcessStatus struct {
		GameID         string   `json:"gameId"`
		Name           string   `json:"name"`
		Processes      []string `json:"processes"`
		Running        bool     `json:"running"`
		MatchedProcess string   `json:"matchedProcess,omitempty"`
		PID            int      `json:"pid,omitempty"`
	}

	var targets []string
	for _, g := range catalog.Games {
		targets = append(targets, g.ProcessNames...)
	}
	matches := findRunningProcesses(targets)

	statuses := make([]gameProcessStatus, 0, len(catalog.Games))
	for _, g := range catalog.Games {
		status := gameProcessStatus{
			GameID:    g.ID,
			Name:      g.Name,
			Processes: g.ProcessNames,
		}
		for _, p := range g.ProcessNames {
			if pid, ok := matches[p]; ok {
				status.Running = true
				status.MatchedProcess = p
				status.PID = pid
				break
			}
		}
		statuses = append(statuses, status)
	}

	_ = json.NewEncoder(w).Encode(map[string]any{
		"scannedAt": time.Now().UTC().Format(time.RFC3339),
		"games":     statuses,
	})
}

func writeJSONError(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": false,
		"status":  "error",
		"error":   message,
	})
}

func (u *UIServer) handleAddGame(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	var game profiles.GameDefinition
	if err := json.NewDecoder(r.Body).Decode(&game); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if game.ID == "" || game.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "id and name are required")
		return
	}
	if len(game.Regions) == 0 {
		writeJSONError(w, http.StatusBadRequest, "at least one game region with CIDRs is required")
		return
	}
	for ri := range game.Regions {
		region := &game.Regions[ri]
		region.ID = strings.TrimSpace(region.ID)
		region.Name = strings.TrimSpace(region.Name)
		if region.ID == "" || region.Name == "" {
			writeJSONError(w, http.StatusBadRequest, "each region needs an id and name")
			return
		}
		if len(region.CIDRs) == 0 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("region %q has no CIDRs", region.ID))
			return
		}
		valid := make([]string, 0, len(region.CIDRs))
		for _, raw := range region.CIDRs {
			cidr := strings.TrimSpace(raw)
			if cidr == "" {
				continue
			}
			if _, err := netip.ParsePrefix(cidr); err != nil {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid CIDR %q", cidr))
				return
			}
			valid = append(valid, cidr)
		}
		if len(valid) == 0 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("region %q has no valid CIDRs", region.ID))
			return
		}
		region.CIDRs = valid
	}

	if err := u.profileMgr.AddGame(game); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if u.configStore != nil {
		u.configStore.AddCustomGame(game)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "game": game})
}

type tweakReq struct {
	TCPNoDelay    bool `json:"tcpNoDelay"`
	DisableNagle  bool `json:"disableNagle"`
	MMCSSPriority bool `json:"mmcssPriority"`
	MTUClamping   bool `json:"mtuClamping"`
}

func (u *UIServer) handleTweak(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	var req tweakReq
	_ = json.NewDecoder(r.Body).Decode(&req)

	applied := []string{}
	failed := []string{}
	preferences := []string{}

	switch runtime.GOOS {
	case "windows":
		// 1. Flush DNS cache
		if err := execHidden("ipconfig", "/flushdns").Run(); err == nil {
			applied = append(applied, "DNS resolver cache flushed")
		} else {
			failed = append(failed, "DNS resolver cache flush")
		}

		// 2. TCP Window Auto-Tuning
		if err := execHidden("netsh", "int", "tcp", "set", "global", "autotuninglevel=normal").Run(); err == nil {
			applied = append(applied, "TCP window auto-tuning set to normal")
		} else {
			failed = append(failed, "TCP window auto-tuning (requires administrator)")
		}

		// 3. MMCSS Gaming Priority & Network Throttling
		if req.MMCSSPriority {
			throttleErr := execHidden("reg", "add", `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`, "/v", "NetworkThrottlingIndex", "/t", "REG_DWORD", "/d", "0xffffffff", "/f").Run()
			responseErr := execHidden("reg", "add", `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile`, "/v", "SystemResponsiveness", "/t", "REG_DWORD", "/d", "0", "/f").Run()
			if throttleErr == nil && responseErr == nil {
				applied = append(applied, "MMCSS network throttling disabled")
			} else {
				failed = append(failed, "MMCSS registry tuning (requires administrator)")
			}
		}
	case "darwin":
		if err := execHidden("dscacheutil", "-flushcache").Run(); err == nil {
			applied = append(applied, "macOS DNS cache flushed")
		} else {
			failed = append(failed, "macOS DNS cache flush")
		}
		_ = execHidden("killall", "-HUP", "mDNSResponder").Run()

		if req.TCPNoDelay || req.DisableNagle {
			if err := execHidden("sysctl", "-w", "net.inet.tcp.delayed_ack=0").Run(); err == nil {
				applied = append(applied, "TCP delayed ACK disabled")
			} else {
				failed = append(failed, "TCP delayed ACK change (requires root)")
			}
		}
	case "linux":
		if resolvePath, err := exec.LookPath("resolvectl"); err == nil {
			if err := execHidden(resolvePath, "flush-caches").Run(); err == nil {
				applied = append(applied, "systemd-resolved DNS cache flushed")
			} else {
				failed = append(failed, "systemd-resolved DNS cache flush")
			}
		} else if resolvePath, err := exec.LookPath("systemd-resolve"); err == nil {
			if err := execHidden(resolvePath, "--flush-caches").Run(); err == nil {
				applied = append(applied, "systemd-resolve DNS cache flushed")
			} else {
				failed = append(failed, "systemd-resolve DNS cache flush")
			}
		}

		if req.TCPNoDelay || req.DisableNagle {
			lowLatencyErr := execHidden("sysctl", "-w", "net.ipv4.tcp_low_latency=1").Run()
			slowStartErr := execHidden("sysctl", "-w", "net.ipv4.tcp_slow_start_after_idle=0").Run()
			if lowLatencyErr == nil && slowStartErr == nil {
				applied = append(applied, "Linux TCP low-latency sysctls applied")
			} else {
				failed = append(failed, "Linux TCP sysctls (requires root)")
			}
		}
	}

	// TCP_NODELAY and MTU clamping are not global OS switches. Record them as
	// preferences and describe exactly where they take effect.
	if req.TCPNoDelay || req.DisableNagle {
		preferences = append(preferences, "TCP_NODELAY preference saved; it applies to TCP sockets owned by the client, not system-wide.")
	}
	if req.MTUClamping {
		preferences = append(preferences, "MTU clamping preference saved; this request does not change traffic routing.")
	}

	if u.configStore != nil {
		u.configStore.SetTweaks(map[string]bool{
			"tcpNoDelay":    req.TCPNoDelay,
			"disableNagle":  req.DisableNagle,
			"mmcssPriority": req.MMCSSPriority,
			"mtuClamping":   req.MTUClamping,
		})
	}

	status := "No changes requested"
	switch {
	case len(applied) > 0 && len(failed) == 0:
		status = "Optimizations applied"
	case len(applied) > 0:
		status = "Partially applied"
	case len(preferences) > 0:
		status = "Preferences saved; no system commands succeeded"
	case len(failed) > 0:
		status = "No system command succeeded"
	}

	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":          true,
		"status":           status,
		"applied":          applied,
		"failed":           failed,
		"savedPreferences": preferences,
	})
}

func (u *UIServer) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	hostname, _ := os.Hostname()
	username := os.Getenv("USERNAME")
	if username == "" {
		username = os.Getenv("USER")
	}
	if username == "" {
		username = "Player"
	}

	// Compute deterministic 4-digit discriminator from hostname & username
	hashInput := fmt.Sprintf("%s:%s", hostname, username)
	crc := crc32.ChecksumIEEE([]byte(hashInput))
	discriminator := 1000 + int(crc%9000)

	// Clean suggested nickname avoiding generic collisions
	suggestedNickname := fmt.Sprintf("%s#%d", username, discriminator)
	uLower := strings.ToLower(username)
	if uLower == "admin" || uLower == "administrator" || uLower == "user" || uLower == "pc" || uLower == "owner" || uLower == "gamer" || uLower == "player" {
		if hostname != "" {
			cleanHost := strings.TrimPrefix(hostname, "DESKTOP-")
			if len(cleanHost) > 8 {
				cleanHost = cleanHost[:8]
			}
			suggestedNickname = fmt.Sprintf("%s#%d", cleanHost, discriminator)
		}
	}

	if u.configStore != nil {
		savedNick := u.configStore.Get().Nickname
		if savedNick != "" && savedNick != "Gamer" && savedNick != "Player" {
			suggestedNickname = savedNick
		}
	}

	driverName := "WinTun NDIS"
	switch runtime.GOOS {
	case "darwin":
		driverName = "macOS utun"
	case "linux":
		driverName = "Linux dev/net/tun"
	}

	res := map[string]any{
		"hostname":          hostname,
		"username":          username,
		"suggestedNickname": suggestedNickname,
		"discriminator":     discriminator,
		"isAdmin":           isProcessElevated(),
		"os":                runtime.GOOS,
		"arch":              runtime.GOARCH,
		"driverName":        driverName,
	}
	if u.configStore != nil {
		res["savedTweaks"] = u.configStore.Get().Tweaks
	}
	_ = json.NewEncoder(w).Encode(res)
}

func (u *UIServer) handleNetworkDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	// 1. Measure real RTT to public DNS resolvers via TCP dial.
	var ispPingMs float64
	for _, target := range []string{"1.1.1.1:53", "8.8.8.8:53"} {
		t0 := time.Now()
		conn, err := net.DialTimeout("tcp", target, 1200*time.Millisecond)
		if err == nil {
			ispPingMs = float64(time.Since(t0).Microseconds()) / 1000.0
			_ = conn.Close()
			break
		}
	}

	// 2. Measure the real default-gateway LAN RTT. No fabricated fallback.
	gateway := detectDefaultGateway()
	var lanPingMs float64
	if gateway != "" {
		tG := time.Now()
		gConn, gErr := net.DialTimeout("tcp", net.JoinHostPort(gateway, "80"), 400*time.Millisecond)
		if gErr == nil {
			lanPingMs = float64(time.Since(tG).Microseconds()) / 1000.0
			_ = gConn.Close()
		}
	}

	res := map[string]any{
		"gateway":     gateway,
		"lanPingMs":   math.Round(lanPingMs*10) / 10,
		"ispPingMs":   math.Round(ispPingMs*10) / 10,
		"dnsServer":   detectDNSServer(),
		"networkType": "",
		"measured":    ispPingMs > 0,
	}
	_ = json.NewEncoder(w).Encode(res)
}

// detectDefaultGateway returns the host's LAN default gateway, or "" when it
// cannot be determined. It never invents an address.
func detectDefaultGateway() string {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	switch runtime.GOOS {
	case "linux":
		out, err := execHiddenContext(ctx, "ip", "route", "show", "default").Output()
		if err == nil {
			fields := strings.Fields(string(out))
			for i, field := range fields {
				if field == "via" && i+1 < len(fields) {
					return fields[i+1]
				}
			}
		}
	case "darwin":
		out, err := execHiddenContext(ctx, "route", "-n", "get", "default").Output()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "gateway:") {
					return strings.TrimSpace(strings.TrimPrefix(line, "gateway:"))
				}
			}
		}
	case "windows":
		out, err := execHiddenContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
			"(Get-NetRoute -DestinationPrefix '0.0.0.0/0' | Sort-Object RouteMetric | Select-Object -First 1).NextHop").Output()
		if err == nil {
			gw := strings.TrimSpace(string(out))
			if net.ParseIP(gw) != nil {
				return gw
			}
		}
	}
	return ""
}

// detectDNSServer reads the configured resolver without assuming a provider.
func detectDNSServer() string {
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		defer cancel()
		out, err := execHiddenContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
			"(Get-DnsClientServerAddress -AddressFamily IPv4 | Where-Object { $_.ServerAddresses } | Select-Object -First 1).ServerAddresses[0]").Output()
		if err == nil {
			if dns := strings.TrimSpace(string(out)); dns != "" {
				return dns
			}
		}
		return ""
	}

	if runtime.GOOS == "darwin" {
		// macOS does not use /etc/resolv.conf; scutil reads the live
		// SystemConfiguration resolver list.
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		defer cancel()
		out, err := execHiddenContext(ctx, "scutil", "--dns").Output()
		if err != nil {
			return ""
		}
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			// Lines look like: nameserver[0] : 192.168.1.1
			if !strings.HasPrefix(line, "nameserver[") {
				continue
			}
			if _, value, found := strings.Cut(line, ":"); found {
				if dns := strings.TrimSpace(value); dns != "" {
					return dns
				}
			}
		}
		return ""
	}

	data, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			return fields[1]
		}
	}
	return ""
}

func (u *UIServer) handleRelaunchAdmin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	if isProcessElevated() {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "status": "Already Elevated", "isAdmin": true})
		return
	}

	if runtime.GOOS == "windows" {
		exe, err := os.Executable()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		address := "127.0.0.1:18889"
		if u.server != nil && u.server.Addr != "" {
			address = u.server.Addr
		}
		if err := relaunchAsAdministrator(exe, address); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "status": "UAC Prompt Triggered", "isAdmin": false})
		go func() {
			time.Sleep(200 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := u.Shutdown(ctx); err != nil {
				log.Printf("[Dashboard] Shutdown for elevated restart failed: %v", err)
			}
		}()
		return
	}

	if runtime.GOOS == "darwin" {
		exe, err := os.Executable()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// On macOS, trigger native graphical TouchID / Password prompt via AppleScript
		script := fmt.Sprintf("do shell script \"%s\" with administrator privileges", exe)
		cmd := execHidden("osascript", "-e", script)
		if err := cmd.Start(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "status": "macOS Authorization Prompt Triggered", "isAdmin": false})
		return
	}

	if runtime.GOOS == "linux" {
		exe, err := os.Executable()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// On Linux, trigger PolicyKit graphical elevation modal (pkexec)
		if pkPath, err := exec.LookPath("pkexec"); err == nil {
			cmd := execHidden(pkPath, exe)
			if err := cmd.Start(); err == nil {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "status": "PolicyKit Elevation Prompt Triggered", "isAdmin": false})
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "status": "Please run with 'sudo ./splixo-client' in terminal", "isAdmin": false})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "status": "Unknown Platform"})
}

func (u *UIServer) handleShutdown(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "status": "Shutting down..."})

	go func() {
		time.Sleep(200 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := u.Shutdown(ctx); err != nil {
			log.Printf("[Dashboard] Shutdown failed: %v", err)
		}
	}()
}

// ── BUFFERBLOAT & LATENCY UNDER LOAD DIAGNOSTIC ──

func (u *UIServer) handleDiagnoseBufferbloat(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	// 1. Measure baseline idle RTT. If this fails, report that no measurement
	// was possible instead of inventing a value.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	basePings, _ := probeTCPGateway(ctx, "1.1.1.1:53", 4)
	if len(basePings) == 0 {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"available": false,
			"error":     "baseline RTT probe failed; no bufferbloat measurement was taken",
		})
		return
	}
	baseline := calculateMedian(basePings)

	// 2. Generate a short saturated network burst in parallel.
	burstDone := make(chan struct{})
	go func() {
		defer close(burstDone)
		tr := &http.Transport{DisableKeepAlives: true}
		client := &http.Client{Transport: tr, Timeout: 1200 * time.Millisecond}
		var wg sync.WaitGroup
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := client.Get("https://speed.cloudflare.com/__down?bytes=5000000")
				if err == nil && resp != nil {
					buf := make([]byte, 32768)
					for {
						n, rErr := resp.Body.Read(buf)
						if n == 0 || rErr != nil {
							break
						}
					}
					_ = resp.Body.Close()
				}
			}()
		}
		wg.Wait()
	}()

	// 3. Measure loaded RTT during the burst.
	time.Sleep(150 * time.Millisecond)
	loadedPings, _ := probeTCPGateway(ctx, "1.1.1.1:53", 4)
	<-burstDone

	if len(loadedPings) == 0 {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"available":  false,
			"baselineMs": math.Round(baseline*10) / 10,
			"error":      "loaded RTT probe failed; bufferbloat could not be measured",
		})
		return
	}
	loaded := calculateMedian(loadedPings)
	diff := loaded - baseline
	gradeDiff := diff
	if gradeDiff < 0 {
		gradeDiff = 0
	}

	var grade, rating, advice string
	switch {
	case gradeDiff <= 6.0:
		grade = "A+"
		rating = "Ultra Low Latency (Zero Queuing)"
		advice = "The connection kept latency flat while the test saturated the link."
	case gradeDiff <= 15.0:
		grade = "A"
		rating = "Minimal Bufferbloat"
		advice = "Negligible queue delay appeared during background downloads."
	case gradeDiff <= 30.0:
		grade = "B"
		rating = "Moderate Bufferbloat"
		advice = "Minor queue delay detected. Enabling Splixo QoS can prioritize game UDP traffic."
	case gradeDiff <= 60.0:
		grade = "C"
		rating = "Noticeable Bufferbloat"
		advice = "The router queues traffic under load. Splixo QoS and MTU tuning may help."
	default:
		grade = "D"
		rating = "Severe Bufferbloat Detected"
		advice = "Substantial queuing delay under load. Limit background downloads and enable QoS."
	}

	res := map[string]any{
		"available":  true,
		"baselineMs": math.Round(baseline*10) / 10,
		"loadedMs":   math.Round(loaded*10) / 10,
		"diffMs":     math.Round(diff*10) / 10,
		"grade":      grade,
		"rating":     rating,
		"advice":     advice,
	}
	_ = json.NewEncoder(w).Encode(res)
}
