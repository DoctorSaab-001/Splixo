package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func withWARPStatus(t *testing.T, status networkBindingStatus, err error) {
	t.Helper()
	orig := cloudflareWARPStatusFn
	cloudflareWARPStatusFn = func() (networkBindingStatus, error) { return status, err }
	t.Cleanup(func() { cloudflareWARPStatusFn = orig })
}

func TestDownloadRouteHealthUsesShortWARPCooldownOnConflict(t *testing.T) {
	withWARPStatus(t, networkBindingStatus{
		CloudflareWARPDetected:   true,
		CloudflareWARPConnected:  true,
		CloudflareWARPStateKnown: true,
	}, nil)

	health := &downloadRouteHealth{}
	target, _ := url.Parse("https://example.com/file.bin")
	network := DownloadNetwork{InterfaceIndex: 7, Name: "Wi-Fi"}
	now := time.Now()

	health.markUnhealthy(target, network, &adapterAccessDeniedError{adapter: network.Name, err: syscall.Errno(10013)}, now)

	health.mu.Lock()
	failure, ok := health.failures[downloadAdapterKey{destination: "https://" + target.Host, interfaceIndex: network.InterfaceIndex}]
	health.mu.Unlock()
	if !ok {
		t.Fatal("expected WARP-tagged failure to be recorded")
	}
	if !failure.warpConnected {
		t.Fatal("expected failure to be tagged as WARP conflict")
	}
	gotCooldown := failure.until.Sub(now)
	if gotCooldown != downloadWARPConflictCooldown {
		t.Fatalf("cooldown = %v, want %v", gotCooldown, downloadWARPConflictCooldown)
	}

	// Still blocked during short cooldown.
	if err, blocked := health.failure(target, network, now.Add(5*time.Second)); !blocked || err == nil {
		t.Fatalf("expected route to remain blocked during short cooldown, blocked=%v err=%v", blocked, err)
	}
	// Expires after short cooldown (not permanent / not 2 minutes).
	if err, blocked := health.failure(target, network, now.Add(downloadWARPConflictCooldown+time.Millisecond)); blocked || err != nil {
		t.Fatalf("expected short cooldown to expire, blocked=%v err=%v", blocked, err)
	}
}

func TestDownloadRouteHealthClearsWARPCooldownWhenConflictInactive(t *testing.T) {
	target, _ := url.Parse("https://example.com/file.bin")
	network := DownloadNetwork{InterfaceIndex: 7, Name: "Wi-Fi"}
	now := time.Now()

	withWARPStatus(t, networkBindingStatus{
		CloudflareWARPDetected:   true,
		CloudflareWARPConnected:  true,
		CloudflareWARPStateKnown: true,
	}, nil)
	health := &downloadRouteHealth{}
	health.markUnhealthy(target, network, fmt.Errorf("dial: %w", syscall.Errno(10013)), now)

	// Conflict cleared (disconnected) -> WARP-tagged failures are cleared.
	withWARPStatus(t, networkBindingStatus{
		CloudflareWARPDetected:   true,
		CloudflareWARPConnected:  false,
		CloudflareWARPConnecting: false,
		CloudflareWARPStateKnown: true,
	}, nil)
	if err, blocked := health.failure(target, network, now.Add(2*time.Second)); blocked || err != nil {
		t.Fatalf("expected WARP-tagged failure to clear when conflict inactive, blocked=%v err=%v", blocked, err)
	}
}

func TestDownloadRouteHealthDoesNotClearDuringConnecting(t *testing.T) {
	target, _ := url.Parse("https://example.com/file.bin")
	network := DownloadNetwork{InterfaceIndex: 7, Name: "Wi-Fi"}
	now := time.Now()

	withWARPStatus(t, networkBindingStatus{
		CloudflareWARPDetected:   true,
		CloudflareWARPConnected:  true,
		CloudflareWARPStateKnown: true,
	}, nil)
	health := &downloadRouteHealth{}
	health.markUnhealthy(target, network, fmt.Errorf("dial: %w", syscall.Errno(10013)), now)

	// Transitioning/connecting is still an active conflict; do not clear or hammer.
	withWARPStatus(t, networkBindingStatus{
		CloudflareWARPDetected:   true,
		CloudflareWARPConnected:  false,
		CloudflareWARPConnecting: true,
		CloudflareWARPStateKnown: true,
	}, nil)
	if err, blocked := health.failure(target, network, now.Add(2*time.Second)); !blocked || err == nil {
		t.Fatalf("expected WARP-tagged failure to remain during Connecting, blocked=%v err=%v", blocked, err)
	}
}

func TestRestoreBoundNetworksAfterPreflightGuardsWARPConflict(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("test"))
	}))
	defer srv.Close()
	target, _ := url.Parse(srv.URL + "/file.bin")

	makeTask := func() *downloadTask {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return &downloadTask{
			ctx:              ctx,
			singlePath:       makeAtomicBool(true),
			fallbackNetworks: []DownloadNetwork{{InterfaceIndex: 9, Name: "Ethernet", Address: "127.0.0.1"}},
			routeHealth:      &downloadRouteHealth{},
		}
	}

	// Active conflict (connected): must not restore/rebind.
	withWARPStatus(t, networkBindingStatus{CloudflareWARPDetected: true, CloudflareWARPConnected: true, CloudflareWARPStateKnown: true}, nil)
	m := &DownloadManager{}
	task := makeTask()
	if m.restoreBoundNetworksAfterPreflight(task, target) {
		t.Fatal("expected restoreBoundNetworksAfterPreflight to refuse when WARP is connected")
	}
	if !task.singlePath.Load() {
		t.Fatal("singlePath should remain unchanged when restore is guarded")
	}

	// Transitioning (connecting): must not restore/rebind.
	withWARPStatus(t, networkBindingStatus{CloudflareWARPDetected: true, CloudflareWARPConnecting: true, CloudflareWARPStateKnown: true}, nil)
	task2 := makeTask()
	if m.restoreBoundNetworksAfterPreflight(task2, target) {
		t.Fatal("expected restoreBoundNetworksAfterPreflight to refuse when WARP is connecting")
	}

	// No conflict: guard allows evaluation (result may be false due to probe environment, but guard did not block on WARP).
	withWARPStatus(t, networkBindingStatus{CloudflareWARPDetected: true, CloudflareWARPConnected: false, CloudflareWARPConnecting: false, CloudflareWARPStateKnown: true}, nil)
	task3 := makeTask()
	_ = m.restoreBoundNetworksAfterPreflight(task3, target) // should not panic; exercises non-conflict path
}

func TestCurrentWARPStatusUsesInjectedSeam(t *testing.T) {
	withWARPStatus(t, networkBindingStatus{CloudflareWARPDetected: true, CloudflareWARPConnecting: true, CloudflareWARPStateKnown: true}, nil)
	got, err := currentWARPStatus()
	if err != nil {
		t.Fatalf("currentWARPStatus() err = %v", err)
	}
	if !got.CloudflareWARPConnecting || !warpRouterConflictActive(got) {
		t.Fatalf("expected injected connecting conflict status, got %+v", got)
	}

	withWARPStatus(t, networkBindingStatus{CloudflareWARPDetected: true, CloudflareWARPConnected: true, CloudflareWARPStateKnown: true}, nil)
	got, err = currentWARPStatus()
	if err != nil {
		t.Fatalf("currentWARPStatus() err = %v", err)
	}
	if !got.CloudflareWARPConnected || !warpRouterConflictActive(got) {
		t.Fatalf("expected injected connected conflict status, got %+v", got)
	}

	withWARPStatus(t, networkBindingStatus{CloudflareWARPDetected: true, CloudflareWARPConnected: false, CloudflareWARPConnecting: false, CloudflareWARPStateKnown: true}, nil)
	got, err = currentWARPStatus()
	if err != nil {
		t.Fatalf("currentWARPStatus() err = %v", err)
	}
	if warpRouterConflictActive(got) {
		t.Fatalf("expected inactive conflict status, got %+v", got)
	}
}


func makeAtomicBool(v bool) atomic.Bool {
	var b atomic.Bool
	b.Store(v)
	return b
}
