//go:build cgo && wailsdesktop

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gen2brain/beeep"
	"github.com/getlantern/systray"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type DesktopBridge struct {
	ctx          context.Context
	ctxReady     chan struct{}
	dashboardURL string
	httpAddress  string
	quitting     atomic.Bool
}

const splixoSingleInstanceID = "org.splixo.desktop"

func (b *DesktopBridge) runtimeContext() context.Context {
	if b.ctxReady != nil {
		<-b.ctxReady
	}
	return b.ctx
}

func (b *DesktopBridge) Minimize() {
	wailsruntime.WindowMinimise(b.runtimeContext())
}

func (b *DesktopBridge) ToggleMaximize() {
	wailsruntime.WindowToggleMaximise(b.runtimeContext())
}

func (b *DesktopBridge) Hide() {
	wailsruntime.WindowHide(b.runtimeContext())
}

func (b *DesktopBridge) Quit() {
	b.quitting.Store(true)
	wailsruntime.Quit(b.runtimeContext())
}

func (b *DesktopBridge) RestartAsAdministrator() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if err := restartAsAdministrator(executable, b.httpAddress); err != nil {
		return err
	}
	if err := requestDashboardShutdown(b.dashboardURL, &http.Client{Timeout: 5 * time.Second}); err != nil {
		return err
	}
	b.quitting.Store(true)
	wailsruntime.Quit(b.runtimeContext())
	return nil
}

func requestDashboardShutdown(dashboardURL string, client *http.Client) error {
	for _, header := range []string{"X-Splixo-Request", "X-Splixo-Legacy-Request"} {
		request, err := http.NewRequest(http.MethodPost, strings.TrimRight(dashboardURL, "/")+"/api/shutdown", nil)
		if err != nil {
			return err
		}
		request.Header.Set(header, "1")
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		_ = response.Body.Close()
		if response.StatusCode == http.StatusOK {
			return nil
		}
		if response.StatusCode != http.StatusForbidden || header == "X-Splixo-Legacy-Request" {
			return fmt.Errorf("request existing Splixo instance to shut down: %s", response.Status)
		}
	}
	return fmt.Errorf("request existing Splixo instance to shut down: forbidden")
}

func (b *DesktopBridge) PickDirectory() (string, error) {
	return wailsruntime.OpenDirectoryDialog(b.runtimeContext(), wailsruntime.OpenDialogOptions{
		Title:                "Choose download folder",
		CanCreateDirectories: true,
	})
}

func (b *DesktopBridge) PickTorrentFile() (string, error) {
	return wailsruntime.OpenFileDialog(b.runtimeContext(), wailsruntime.OpenDialogOptions{
		Title:   "Open torrent file",
		Filters: []wailsruntime.FileFilter{{DisplayName: "Torrent files (*.torrent)", Pattern: "*.torrent"}},
	})
}

func (b *DesktopBridge) Notify(title, message string) error {
	return beeep.Notify(title, message, nil)
}

func (b *DesktopBridge) localRouterActive() (bool, error) {
	request, err := http.NewRequest(http.MethodGet, b.dashboardURL+"/api/local-router", nil)
	if err != nil {
		return false, err
	}
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("close Master Router status response: %v", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		return false, fmt.Errorf("read Master Router status: %s", response.Status)
	}
	var status struct {
		Active bool `json:"active"`
	}
	if err := json.NewDecoder(response.Body).Decode(&status); err != nil {
		return false, fmt.Errorf("decode Master Router status: %w", err)
	}
	return status.Active, nil
}

func (b *DesktopBridge) setLocalRouterActive(enabled bool) (bool, error) {
	body := strings.NewReader(fmt.Sprintf(`{"enabled":%t}`, enabled))
	request, err := http.NewRequest(http.MethodPost, b.dashboardURL+"/api/local-router", body)
	if err != nil {
		return false, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Splixo-Request", "1")
	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("close Master Router update response: %v", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		return false, fmt.Errorf("change Master Router state: %s", response.Status)
	}
	var status struct {
		Active bool `json:"active"`
	}
	if err := json.NewDecoder(response.Body).Decode(&status); err != nil {
		return false, fmt.Errorf("decode Master Router status: %w", err)
	}
	return status.Active, nil
}

func routerMenuTitle(active bool) string {
	if active {
		return "Turn Master Router Off"
	}
	return "Turn Master Router On"
}

func dashboardProxyErrorHandler(w http.ResponseWriter, request *http.Request, err error) {
	log.Printf("[Desktop] Dashboard request %s failed: %v", request.URL.Path, err)
	if request.URL.Path == "/" || request.URL.Path == "/index.html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
		if _, writeErr := io.WriteString(w, `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="1"><title>Starting Splixo</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#070b14;color:#dfe8f2;font:14px "Segoe UI",sans-serif}main{text-align:center}p{color:#93a2b5}</style></head>
<body><main><strong>Splixo is starting…</strong><p>Connecting to the local dashboard. This page will retry automatically.</p></main></body></html>`); writeErr != nil {
			log.Printf("[Desktop] Could not write dashboard startup page: %v", writeErr)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadGateway)
	if encodeErr := json.NewEncoder(w).Encode(map[string]string{
		"error": fmt.Sprintf("Dashboard request to %s failed: %v", request.URL.Path, err),
	}); encodeErr != nil {
		log.Printf("[Desktop] Could not write dashboard proxy error for %s: %v", request.URL.Path, encodeErr)
	}
}

func openWailsDesktopWindow(dashboardURL string, skipSingleInstance bool, initialTaskbarAction string, shutdownSignals ...<-chan os.Signal) {
	target, err := url.Parse(dashboardURL)
	if err != nil {
		log.Printf("[Desktop] Invalid dashboard URL: %v", err)
		return
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorHandler = dashboardProxyErrorHandler

	bridge := &DesktopBridge{
		ctxReady:     make(chan struct{}),
		dashboardURL: strings.TrimRight(target.String(), "/"),
		httpAddress:  target.Host,
	}
	if err := setSplixoAppUserModelID(); err != nil {
		log.Printf("[Taskbar] Could not set application ID: %v", err)
	}
	if err := setPinnedTaskbarShortcutAppID(); err != nil {
		log.Printf("[Taskbar] Could not associate the pinned shortcut: %v", err)
	}
	var singleInstanceLock *options.SingleInstanceLock
	if !skipSingleInstance {
		singleInstanceLock = &options.SingleInstanceLock{
			UniqueId: splixoSingleInstanceID,
			OnSecondInstanceLaunch: func(data options.SecondInstanceData) {
				action := normalizeTaskbarAction(taskbarActionFromArgs(data.Args))
				go func() {
					if action != "" {
						bridge.runTaskbarAction(action)
						return
					}
					ctx := bridge.runtimeContext()
					wailsruntime.WindowShow(ctx)
					if source := transferSourceArgument(data.Args); source != "" {
						if err := forwardTorrentSource(target.Host, source); err != nil {
							log.Printf("[Desktop] Could not open torrent from second launch: %v", err)
						}
					}
				}()
			},
		}
	}
	err = wails.Run(&options.App{
		Title:              "Splixo",
		Width:              1280,
		Height:             820,
		MinWidth:           840,
		MinHeight:          560,
		Frameless:          true,
		HideWindowOnClose:  true,
		BackgroundColour:   options.NewRGB(7, 11, 20),
		AssetServer:        &assetserver.Options{Handler: proxy},
		Bind:               []interface{}{bridge},
		SingleInstanceLock: singleInstanceLock,
		OnDomReady: func(context.Context) {
			if err := setDesktopWindowIcon(); err != nil {
				log.Printf("[Desktop] Could not set native window icon: %v", err)
			}
		},
		OnStartup: func(ctx context.Context) {
			bridge.ctx = ctx
			close(bridge.ctxReady)
			startTray(bridge)
			startTaskbarJumpList(bridge)
			if action := normalizeTaskbarAction(initialTaskbarAction); action != "" {
				go bridge.runTaskbarAction(action)
			}
			if len(shutdownSignals) > 0 && shutdownSignals[0] != nil {
				go func() {
					select {
					case <-ctx.Done():
					case <-shutdownSignals[0]:
						bridge.Quit()
					}
				}()
			}
		},
		OnBeforeClose: func(ctx context.Context) bool {
			if bridge.quitting.Load() {
				return false
			}
			wailsruntime.WindowHide(ctx)
			return true
		},
		OnShutdown: func(context.Context) {
			systray.Quit()
		},
	})
	if err != nil {
		log.Printf("[Desktop] Could not start native window: %v", err)
	}
}

func taskbarActionFromArgs(args []string) string {
	for i, arg := range args {
		if strings.HasPrefix(arg, "--taskbar-action=") {
			return normalizeTaskbarAction(strings.TrimPrefix(arg, "--taskbar-action="))
		}
		if arg == "--taskbar-action" && i+1 < len(args) {
			return normalizeTaskbarAction(args[i+1])
		}
	}
	return ""
}

func (b *DesktopBridge) runTaskbarAction(action string) {
	ctx := b.runtimeContext()
	switch normalizeTaskbarAction(action) {
	case taskbarActionOpen:
		wailsruntime.WindowShow(ctx)
	case taskbarActionClose:
		b.Quit()
	case taskbarActionRouterToggle:
		active, err := b.localRouterActive()
		if err == nil {
			active, err = b.setLocalRouterActive(!active)
		}
		if err != nil {
			log.Printf("[Taskbar] Could not toggle Master Router: %v", err)
			if notifyErr := b.Notify("Splixo", "Could not change Master Router state: "+err.Error()); notifyErr != nil {
				log.Printf("[Taskbar] Could not show notification: %v", notifyErr)
			}
			return
		}
		refreshTaskbarJumpList(active)
	}
}

func startTray(bridge *DesktopBridge) {
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		systray.Run(func() {
			systray.SetIcon(trayIcon())
			systray.SetTitle("Splixo")
			systray.SetTooltip("Splixo download manager")
			openItem := systray.AddMenuItem("Open Splixo", "Show the Splixo window")
			closeItem := systray.AddMenuItem("Close Splixo", "Close Splixo")
			active, err := bridge.localRouterActive()
			if err != nil {
				log.Printf("[Tray] Could not read Master Router status: %v", err)
			}
			routerItem := systray.AddMenuItem(routerMenuTitle(active), "Turn the Master Router on or off")
			systray.AddSeparator()
			resumeItem := systray.AddMenuItem("Resume All", "Resume paused transfers")
			pauseItem := systray.AddMenuItem("Pause All", "Pause active transfers")
			go func() {
				for {
					select {
					case <-openItem.ClickedCh:
						wailsruntime.WindowShow(bridge.runtimeContext())
					case <-closeItem.ClickedCh:
						bridge.Quit()
					case <-routerItem.ClickedCh:
						active, err := bridge.localRouterActive()
						if err != nil {
							log.Printf("[Tray] Could not read Master Router status: %v", err)
							if notifyErr := bridge.Notify("Splixo", "Could not read Master Router status: "+err.Error()); notifyErr != nil {
								log.Printf("[Tray] Could not show notification: %v", notifyErr)
							}
							continue
						}
						active, err = bridge.setLocalRouterActive(!active)
						if err != nil {
							log.Printf("[Tray] Could not change Master Router state: %v", err)
							if notifyErr := bridge.Notify("Splixo", "Could not change Master Router state: "+err.Error()); notifyErr != nil {
								log.Printf("[Tray] Could not show notification: %v", notifyErr)
							}
							continue
						}
						routerItem.SetTitle(routerMenuTitle(active))
						refreshTaskbarJumpList(active)
					case <-resumeItem.ClickedCh:
						ctx := bridge.runtimeContext()
						wailsruntime.EventsEmit(ctx, "splixo:tray-action", "resume-all")
						wailsruntime.WindowShow(ctx)
					case <-pauseItem.ClickedCh:
						wailsruntime.EventsEmit(bridge.runtimeContext(), "splixo:tray-action", "pause-all")
					}
				}
			}()
		}, func() {})
	}()
}

func trayIcon() []byte {
	if runtime.GOOS == "windows" {
		if executable, err := os.Executable(); err == nil {
			for _, path := range []string{
				filepath.Join(filepath.Dir(executable), "icon.ico"),
				filepath.Join(filepath.Dir(executable), "assets", "icon.ico"),
				filepath.Join("assets", "icon.ico"),
			} {
				if icon, err := os.ReadFile(path); err == nil {
					return icon
				}
			}
		}
	}
	const size = 32
	icon := image.NewRGBA(image.Rect(0, 0, size, size))
	drawRect(icon, 0, 0, size, size, color.RGBA{R: 13, G: 28, B: 40, A: 255})
	drawRect(icon, 7, 7, 22, 10, color.RGBA{R: 91, G: 222, B: 208, A: 255})
	drawRect(icon, 7, 14, 19, 17, color.RGBA{R: 91, G: 222, B: 208, A: 255})
	drawRect(icon, 7, 22, 22, 25, color.RGBA{R: 91, G: 222, B: 208, A: 255})
	drawRect(icon, 21, 13, 26, 19, color.RGBA{R: 105, G: 237, B: 176, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, icon); err != nil {
		log.Printf("[Tray] Could not encode icon: %v", err)
		return nil
	}
	return encoded.Bytes()
}

func drawRect(img *image.RGBA, left, top, right, bottom int, fill color.RGBA) {
	for y := top; y < bottom; y++ {
		for x := left; x < right; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
}
