//go:build windows

package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows/registry"
)

const warpStatusCacheDuration = time.Second

var warpStatusCache struct {
	mu         sync.Mutex
	expires    time.Time
	connected  bool
	connecting bool
	known      bool
	err        error
}

func detectCloudflareWARPComponents() (bool, bool, bool, error) {
	servicePresent := false
	serviceKey, serviceErr := registry.OpenKey(
		registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Services\CloudflareWARP`,
		registry.QUERY_VALUE,
	)
	if serviceErr == nil {
		servicePresent = true
		if err := serviceKey.Close(); err != nil {
			serviceErr = fmt.Errorf("close Cloudflare WARP service registry key: %w", err)
		}
	} else if errors.Is(serviceErr, registry.ErrNotExist) {
		serviceErr = nil
	}

	interfaces, adapterErr := net.Interfaces()
	adapterPresent := false
	adapterActive := false
	if adapterErr == nil {
		for _, iface := range interfaces {
			if strings.Contains(strings.ToLower(iface.Name), "cloudflarewarp") {
				adapterPresent = true
				if iface.Flags&net.FlagUp != 0 {
					adapterActive = true
				}
			}
		}
	}
	return servicePresent, adapterPresent, adapterActive, errors.Join(serviceErr, adapterErr)
}

func queryCloudflareWARPStatus() (bool, bool, bool, error) {
	warpStatusCache.mu.Lock()
	defer warpStatusCache.mu.Unlock()
	if time.Now().Before(warpStatusCache.expires) {
		return warpStatusCache.connected, warpStatusCache.connecting, warpStatusCache.known, warpStatusCache.err
	}

	path, err := findCloudflareWARPCLI()
	if err != nil {
		warpStatusCache.expires = time.Now().Add(warpStatusCacheDuration)
		warpStatusCache.connected, warpStatusCache.connecting, warpStatusCache.known, warpStatusCache.err = false, false, false, err
		return false, false, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "status")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	output, runErr := cmd.CombinedOutput()
	connected, connecting, known := parseCloudflareWARPStatus(string(output))
	if runErr != nil {
		runErr = fmt.Errorf("run Cloudflare WARP status check: %w", runErr)
	}
	if runErr == nil && !known {
		runErr = errors.New("Cloudflare WARP status was not recognized")
	}
	warpStatusCache.expires = time.Now().Add(warpStatusCacheDuration)
	warpStatusCache.connected, warpStatusCache.connecting, warpStatusCache.known, warpStatusCache.err = connected, connecting, known, runErr
	return connected, connecting, known, runErr
}

func findCloudflareWARPCLI() (string, error) {
	if path, err := exec.LookPath("warp-cli.exe"); err == nil {
		return path, nil
	}
	for _, path := range []string{
		`C:\Program Files\Cloudflare\Cloudflare WARP\warp-cli.exe`,
		`C:\Program Files (x86)\Cloudflare\Cloudflare WARP\warp-cli.exe`,
	} {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", errors.New("Cloudflare WARP CLI is unavailable")
}

func parseCloudflareWARPStatus(output string) (bool, bool, bool) {
	for _, line := range strings.Split(output, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		value, ok := strings.CutPrefix(line, "status update:")
		if !ok {
			value, ok = strings.CutPrefix(line, "status:")
		}
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "connected":
			return true, false, true
		case "connecting":
			return false, true, true
		case "disconnected":
			return false, false, true
		}
	}
	return false, false, false
}
