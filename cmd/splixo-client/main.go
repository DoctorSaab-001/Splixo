package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/DoctorSaab-001/splixo/pkg/client"
	"github.com/DoctorSaab-001/splixo/pkg/profiles"
	"github.com/gen2brain/beeep"
)

var (
	version = "1.3.0"
)

func main() {
	if err := configureFileLogging(); err != nil {
		log.Printf("[Logging] Could not configure file logging: %v", err)
	}

	if hasArgument(os.Args[1:], "--cleanup-routes") {
		if err := client.CleanupStaleLocalRouterRoutes(); err != nil {
			fmt.Fprintf(os.Stderr, "Local-router route cleanup failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Local-router route cleanup completed.")
		return
	}

	if hasArgument(os.Args[1:], "--firewall-setup") {
		if err := client.InstallWindowsFirewallRules(); err != nil {
			showFirewallSetupError(err.Error())
			log.Printf("Windows Firewall setup failed: %v", err)
			os.Exit(1)
		}
		return
	}

	if nativeMessagingHostRequested(os.Args[1:]) {
		if err := runNativeMessagingHost(); err != nil {
			log.Printf("Native Messaging host failed: %v", err)
			os.Exit(1)
		}
		return
	}

	attachParentConsole()

	profileFlag := flag.String("profiles", "", "Path to profiles.json")
	httpFlag := flag.String("http", "127.0.0.1:18889", "HTTP address for Web UI Dashboard")
	noBrowserFlag := flag.Bool("no-browser", false, "Do not auto-open browser on startup")
	daemonFlag := flag.Bool("daemon", false, "Run Splixo in the background")
	daemonShortFlag := flag.Bool("d", false, "Run Splixo in the background (alias for -daemon)")
	restartAsAdminFlag := flag.Bool("restart-as-admin", false, "Restart after the current instance exits for Windows elevation")
	serviceModeFlag := flag.Bool("service", false, "Run a dedicated local service without attaching to an existing instance")
	taskbarActionFlag := flag.String("taskbar-action", "", "Run a Splixo taskbar action")

	versionFlag := flag.Bool("version", false, "Print version")

	flag.Parse()
	transferSource := transferSourceArgument(flag.Args())
	taskbarAction := normalizeTaskbarAction(*taskbarActionFlag)

	if *versionFlag {
		fmt.Printf("Splixo v%s\n", version)
		return
	}
	if *restartAsAdminFlag {
		if err := waitForExistingInstanceShutdown(*httpFlag); err != nil {
			log.Fatalf("Elevated restart could not take over the existing Splixo instance: %v", err)
		}
	}

	// Detached background daemon mode
	if *daemonFlag || *daemonShortFlag {
		var filteredArgs []string
		for _, arg := range os.Args[1:] {
			if arg != "-daemon" && arg != "--daemon" && arg != "-d" && arg != "--d" {
				filteredArgs = append(filteredArgs, arg)
			}
		}
		exe, err := os.Executable()
		if err != nil {
			log.Fatalf("Failed to resolve executable path: %v", err)
		}
		cmd := exec.Command(exe, filteredArgs...)
		hideChildWindow(cmd)
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err != nil {
			log.Fatalf("Failed to start daemon: %v", err)
		}
		fmt.Printf("Splixo started in background (PID: %d)\n", cmd.Process.Pid)
		return
	}

	// Reuse a running service on any Splixo dashboard port, preferring elevated instances.
	if !*restartAsAdminFlag && !*serviceModeFlag {
		checkClient := &http.Client{Timeout: 400 * time.Millisecond}
		if serviceURL := findExistingSplixoDashboard(checkClient); serviceURL != "" {
			address := strings.TrimPrefix(serviceURL, "http://")
			if err := writeSplixoServiceAddress(address); err != nil {
				log.Printf("[Splixo] Could not update active service address: %v", err)
			}
			log.Printf("[Splixo] Reusing running service on %s.", serviceURL)
			if transferSource != "" {
				if err := forwardTorrentSource(address, transferSource); err != nil {
					log.Printf("[Splixo] Could not open torrent: %v", err)
				}
			}
			if taskbarAction == taskbarActionRouterToggle {
				active, err := toggleExistingLocalRouter(serviceURL, &http.Client{Timeout: 30 * time.Second})
				if err != nil {
					log.Printf("[Taskbar] Could not toggle Master Router: %v", err)
					if notifyErr := beeep.Notify("Splixo", "Could not change Master Router state: "+err.Error(), nil); notifyErr != nil {
						log.Printf("[Taskbar] Could not show notification: %v", notifyErr)
					}
				} else {
					refreshTaskbarJumpList(active)
				}
				return
			}
			if taskbarAction == taskbarActionClose {
				openDesktopWindow(serviceURL, false, taskbarAction)
				if err := requestExistingServiceShutdown(serviceURL, &http.Client{Timeout: 5 * time.Second}); err != nil {
					log.Printf("[Taskbar] Could not close running Splixo service: %v", err)
				}
				return
			}
			if !*noBrowserFlag || taskbarAction != "" {
				openDesktopWindow(serviceURL, false, taskbarAction)
			}
			return
		}
	}
	if taskbarAction == taskbarActionClose {
		return
	}

	// Locate profiles.json
	profilePath := *profileFlag
	if profilePath == "" {
		exe, _ := os.Executable()
		candidates := []string{
			filepath.Join(filepath.Dir(exe), "configs", "profiles.json"),
			"configs/profiles.json",
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				profilePath = c
				break
			}
		}
	}

	pm, err := profiles.NewManager(profilePath)
	if err != nil {
		log.Printf("[Warning] Failed loading profiles: %v", err)
	} else {
		cat := pm.Catalog()
		modeStr := "custom disk config"
		if profilePath == "" {
			modeStr = "embedded zero-config"
		}
		log.Printf("[Profiles] Loaded %d game profiles (%s)", len(cat.Games), modeStr)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	// Web Dashboard Mode
	uiServer := client.NewUIServer(pm, "")
	if !*noBrowserFlag {
		dashboardURL := fmt.Sprintf("http://%s", *httpFlag)
		uiServer.SetOpenDesktopWindow(func() {
			// Best-effort nudge when a desktop UI is expected.
			openDesktopWindow(dashboardURL, false, "", nil)
		})
	}
	if transferSource != "" {
		forwardTorrentWhenReady(*httpFlag, transferSource)
	}

	serverErr := make(chan error, 1)
	if err := writeSplixoServiceAddress(*httpFlag); err != nil {
		log.Printf("[Splixo] Could not save local service address: %v", err)
	}
	go func() {
		serverErr <- uiServer.Start(*httpFlag)
	}()

	serverStopped := false
	if !*noBrowserFlag {
		dashboardURL := fmt.Sprintf("http://%s", *httpFlag)
		if err := waitForDashboardReady(dashboardURL, 20*time.Second); err != nil {
			log.Printf("[Desktop] Dashboard did not become ready: %v", err)
			serverStopped = true
		} else {
			openDesktopWindow(dashboardURL, *restartAsAdminFlag, taskbarAction, sigChan)
		}
	} else {
		select {
		case sig := <-sigChan:
			log.Printf("[Client] Received signal %v, shutting down dashboard...", sig)
		case err := <-serverErr:
			serverStopped = true
			if err != nil {
				log.Printf("[Client] Dashboard server failed: %v", err)
			}
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := uiServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("[Client] Dashboard shutdown failed: %v", err)
	}
	if !serverStopped {
		if err := <-serverErr; err != nil {
			log.Printf("UI server failed: %v", err)
		}
	}
	log.Printf("==================================================")
	log.Printf("  Splixo v%s", version)
	log.Printf("  Dashboard: http://%s", *httpFlag)
	log.Printf("  [Notice] Educational & network research use only.")
	log.Printf("==================================================")

}

func hasArgument(args []string, target string) bool {
	for _, arg := range args {
		if arg == target {
			return true
		}
	}
	return false
}

const (
	taskbarActionOpen         = "open"
	taskbarActionClose        = "close"
	taskbarActionRouterToggle = "router-toggle"
)

func normalizeTaskbarAction(action string) string {
	switch action {
	case taskbarActionOpen, taskbarActionClose, taskbarActionRouterToggle:
		return action
	default:
		return ""
	}
}

func toggleExistingLocalRouter(serviceURL string, httpClient *http.Client) (bool, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	baseURL := strings.TrimRight(serviceURL, "/")
	readRequest, err := http.NewRequest(http.MethodGet, baseURL+"/api/local-router", nil)
	if err != nil {
		return false, fmt.Errorf("create Master Router status request: %w", err)
	}
	readResponse, err := httpClient.Do(readRequest)
	if err != nil {
		return false, fmt.Errorf("read Master Router status: %w", err)
	}
	if readResponse.StatusCode != http.StatusOK {
		_ = readResponse.Body.Close()
		return false, fmt.Errorf("read Master Router status: %s", readResponse.Status)
	}
	var current struct {
		Active bool `json:"active"`
	}
	if err := json.NewDecoder(readResponse.Body).Decode(&current); err != nil {
		_ = readResponse.Body.Close()
		return false, fmt.Errorf("decode Master Router status: %w", err)
	}
	_ = readResponse.Body.Close()

	body := strings.NewReader(fmt.Sprintf(`{"enabled":%t}`, !current.Active))
	toggleRequest, err := http.NewRequest(http.MethodPost, baseURL+"/api/local-router", body)
	if err != nil {
		return false, fmt.Errorf("create Master Router toggle request: %w", err)
	}
	toggleRequest.Header.Set("Content-Type", "application/json")
	toggleRequest.Header.Set("X-Splixo-Request", "1")
	toggleResponse, err := httpClient.Do(toggleRequest)
	if err != nil {
		return false, fmt.Errorf("change Master Router state: %w", err)
	}
	defer func() {
		if err := toggleResponse.Body.Close(); err != nil {
			log.Printf("close Master Router toggle response: %v", err)
		}
	}()
	if toggleResponse.StatusCode != http.StatusOK {
		return false, fmt.Errorf("change Master Router state: %s", toggleResponse.Status)
	}
	var result struct {
		Active bool `json:"active"`
	}
	if err := json.NewDecoder(toggleResponse.Body).Decode(&result); err != nil {
		return false, fmt.Errorf("decode Master Router status: %w", err)
	}
	return result.Active, nil
}

func requestExistingServiceShutdown(serviceURL string, httpClient *http.Client) error {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	baseURL := strings.TrimRight(serviceURL, "/")
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/shutdown", nil)
	if err != nil {
		return fmt.Errorf("create shutdown request: %w", err)
	}
	req.Header.Set("X-Splixo-Request", "1")
	resp, err := httpClient.Do(req)
	if err != nil {
		// Service may already have exited when the native UI closed.
		return nil
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("shutdown returned %s", resp.Status)
	}
	return nil
}

func waitForExistingInstanceShutdown(address string) error {
	client := &http.Client{Timeout: 400 * time.Millisecond}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		response, err := client.Get(fmt.Sprintf("http://%s/api/status", address))
		if err != nil {
			return nil
		}
		_ = response.Body.Close()
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("the existing instance did not release %s", address)
}

func waitForDashboardReady(dashboardURL string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	client := &http.Client{Timeout: time.Second}
	endpoint := strings.TrimRight(dashboardURL, "/") + "/api/status"
	var lastErr error
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return fmt.Errorf("create dashboard readiness request: %w", err)
		}
		response, err := client.Do(request)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("dashboard returned %s", response.Status)
		} else {
			lastErr = err
		}

		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("dashboard at %s did not become ready: %w", dashboardURL, lastErr)
		case <-timer.C:
		}
	}
}
