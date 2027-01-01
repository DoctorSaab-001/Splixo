package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestWSAEACCESFailsOverAndCoolsAdapterWithoutUnboundFallback(t *testing.T) {
	target, err := url.Parse("https://downloads.example/file.zip")
	if err != nil {
		t.Fatal(err)
	}
	health := &downloadRouteHealth{}
	task := &downloadTask{ctx: context.Background(), routeHealth: health}
	routes := []downloadRangeRoute{
		{meter: &downloadNetworkMeter{network: DownloadNetwork{InterfaceIndex: 14, Name: "Wi-Fi"}}},
		{meter: &downloadNetworkMeter{network: DownloadNetwork{InterfaceIndex: 19, Name: "Ethernet"}}},
	}
	attempts := map[int]int{}
	unboundFallbacks := 0
	fetch := func(_ *http.Client, _ *url.URL, meter *downloadNetworkMeter, _, _ int64) error {
		index := meter.network.InterfaceIndex
		if index == 0 {
			unboundFallbacks++
			return errors.New("unbound dial must not be attempted")
		}
		attempts[index]++
		if index == 14 {
			return &adapterAccessDeniedError{adapter: meter.network.Name, err: syscall.Errno(10013)}
		}
		return nil
	}

	for attempt := 0; attempt < 2; attempt++ {
		if err := task.fetchRangeWithFallbackUsing(routes, 0, target, 0, 0, fetch); err != nil {
			t.Fatalf("fetch %d failed: %v", attempt+1, err)
		}
	}
	if attempts[14] != 1 {
		t.Fatalf("blocked Wi-Fi attempts = %d, want 1 total before cooldown", attempts[14])
	}
	if attempts[19] != 2 {
		t.Fatalf("Ethernet failover attempts = %d, want 2", attempts[19])
	}
	if unboundFallbacks != 0 {
		t.Fatalf("unbound fallback attempts = %d, want 0", unboundFallbacks)
	}
}

func TestWARPSystemRouteRecoveryContinuesWithMissingRanges(t *testing.T) {
	const payload = "abcdefgh"
	var requestedRanges []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := r.Header.Get("Range")
		requestedRanges = append(requestedRanges, rangeHeader)
		var start, end int
		if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end); err != nil {
			t.Errorf("unexpected full-body request: %q", rangeHeader)
			http.Error(w, "range required", http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, payload[start:end+1])
	}))
	defer server.Close()

	file, err := os.CreateTemp(t.TempDir(), "partial-*.part")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteAt([]byte(payload[:4]), 0); err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}
	task := &downloadTask{
		file:       file,
		id:         "warp-range-resume",
		target:     server.URL + "/file.bin",
		final:      filepath.Join(filepath.Dir(file.Name()), "file.bin"),
		resumePath: filepath.Join(filepath.Dir(file.Name()), "resume.json"),
		ctx:        context.Background(),
		size:       int64(len(payload)),
		etag:       `"v1"`,
		chunkSize:  4,
		completed:  []bool{true, false},
	}
	task.downloaded.Store(4)
	target, err := url.Parse(server.URL + "/file.bin")
	if err != nil {
		t.Fatal(err)
	}
	manager := &DownloadManager{}
	if err := manager.recoverDownloadWithWARPSystemRouteUsing(task, target, server.Client()); err != nil {
		t.Fatalf("recoverDownloadWithWARPSystemRouteUsing() error = %v", err)
	}
	got, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != payload {
		t.Fatalf("recovered file = %q, want %q", got, payload)
	}
	if len(requestedRanges) != 2 || requestedRanges[0] != "bytes=0-0" || requestedRanges[1] != "bytes=4-7" {
		t.Fatalf("requested ranges = %v, want probe plus only missing range", requestedRanges)
	}
	if !task.singlePath.Load() || len(task.networks) != 1 || task.networks[0].network.Name != "Single path" {
		t.Fatal("recovery did not record the single-path transfer mode")
	}
}

func TestWARPSystemRouteRecoveryRestartsWhenValidatorChanges(t *testing.T) {
	const payload = "NEWVALUE"
	var requestedRanges []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := r.Header.Get("Range")
		requestedRanges = append(requestedRanges, rangeHeader)
		var start, end int
		if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end); err != nil {
			t.Errorf("unexpected full-body request: %q", rangeHeader)
			http.Error(w, "range required", http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", `"v2"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, payload[start:end+1])
	}))
	defer server.Close()

	file, err := os.CreateTemp(t.TempDir(), "partial-*.part")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteAt([]byte("old-data"), 0); err != nil {
		t.Fatal(err)
	}
	task := &downloadTask{
		file:       file,
		id:         "warp-range-restart",
		target:     server.URL + "/file.bin",
		final:      filepath.Join(filepath.Dir(file.Name()), "file.bin"),
		resumePath: filepath.Join(filepath.Dir(file.Name()), "resume.json"),
		ctx:        context.Background(),
		size:       8,
		etag:       `"v1"`,
		chunkSize:  4,
		completed:  []bool{true, false},
	}
	task.downloaded.Store(4)
	target, err := url.Parse(server.URL + "/file.bin")
	if err != nil {
		t.Fatal(err)
	}
	manager := &DownloadManager{}
	if err := manager.recoverDownloadWithWARPSystemRouteUsing(task, target, server.Client()); err != nil {
		t.Fatalf("recoverDownloadWithWARPSystemRouteUsing() error = %v", err)
	}
	got, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != payload {
		t.Fatalf("recovered file = %q, want clean restart %q", got, payload)
	}
	if len(requestedRanges) != 3 || requestedRanges[0] != "bytes=0-0" ||
		requestedRanges[1] != "bytes=0-3" || requestedRanges[2] != "bytes=4-7" {
		t.Fatalf("requested ranges = %v, want a probe and a full safe restart", requestedRanges)
	}
}

func TestDownloadAdapterCooldownExpires(t *testing.T) {
	target, err := url.Parse("https://downloads.example/file.zip")
	if err != nil {
		t.Fatal(err)
	}
	network := DownloadNetwork{InterfaceIndex: 14, Name: "Wi-Fi"}
	health := &downloadRouteHealth{}
	now := time.Now()
	health.markUnhealthy(target, network, &adapterAccessDeniedError{adapter: network.Name, err: syscall.Errno(10013)}, now)
	if _, ok := health.failure(target, network, now.Add(time.Second)); !ok {
		t.Fatal("adapter was not marked unhealthy during its cooldown")
	}
	if _, ok := health.failure(target, network, now.Add(downloadAdapterCooldown+time.Second)); ok {
		t.Fatal("adapter remained unhealthy after its cooldown expired")
	}
}

func TestUserFacingDownloadError(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		want        string
		wantContain string
	}{
		{
			name:        "Windows access denied",
			err:         &adapterAccessDeniedError{adapter: "Wi-Fi", err: fmt.Errorf("dial tcp4 192.0.2.1:0->198.51.100.2:443: %w", syscall.Errno(10013))},
			wantContain: `Windows or a security/VPN filter blocked adapter "Wi-Fi" (WSAEACCES (10013))`,
			want:        "adapter",
		},
		{
			name:        "socket permissions message",
			err:         errors.New("dial tcp4: access permissions"),
			wantContain: "Windows or a security/VPN filter blocked adapter",
			want:        "WSAEACCES (10013)",
		},
		{name: "unrelated error", err: errors.New("connection refused"), want: "connection refused"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := userFacingDownloadError(test.err)
			if test.wantContain != "" && !strings.Contains(got, test.wantContain) {
				t.Fatalf("userFacingDownloadError() = %q, want it to contain %q", got, test.wantContain)
			}
			if !strings.Contains(got, test.want) {
				t.Fatalf("userFacingDownloadError() = %q, want it to contain original error %q", got, test.want)
			}
			if strings.Contains(got, "192.0.2.1") || strings.Contains(got, "198.51.100.2") {
				t.Fatalf("user-facing error leaked socket addresses: %q", got)
			}
		})
	}
}

func TestUserFacingDownloadErrorNamesBlockedAdapterWithoutWARPWarning(t *testing.T) {
	err := &adapterAccessDeniedError{adapter: "Wi-Fi", err: syscall.Errno(10013)}
	got := userFacingDownloadError(err)
	for _, want := range []string{
		`adapter "Wi-Fi"`,
		"WSAEACCES (10013)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("userFacingDownloadError() = %q, want it to contain %q", got, want)
		}
	}
	if strings.Contains(got, "Cloudflare WARP") {
		t.Fatalf("download error contains a WARP warning: %q", got)
	}
}

func TestNetworkBindingStatusTracksWARPWithoutDownloaderWarning(t *testing.T) {
	tests := []struct {
		name               string
		servicePresent     bool
		adapterPresent     bool
		adapterActive      bool
		cliConnected       bool
		cliConnecting      bool
		stateKnown         bool
		wantDetected       bool
		wantConnected      bool
		wantConnecting     bool
		wantRouterConflict bool
	}{
		{
			name:           "installed but disconnected",
			servicePresent: true,
			stateKnown:     true,
			wantDetected:   true,
		},
		{
			name:           "adapter present but inactive",
			servicePresent: true,
			adapterPresent: true,
			stateKnown:     true,
			wantDetected:   true,
		},
		{
			name:               "connected",
			servicePresent:     true,
			adapterPresent:     true,
			adapterActive:      true,
			cliConnected:       true,
			stateKnown:         true,
			wantDetected:       true,
			wantConnected:      true,
			wantRouterConflict: true,
		},
		{
			name:               "connecting",
			servicePresent:     true,
			adapterPresent:     true,
			adapterActive:      true,
			cliConnecting:      true,
			stateKnown:         true,
			wantDetected:       true,
			wantConnecting:     true,
			wantRouterConflict: true,
		},
		{
			name:          "unknown state is not treated as connecting",
			cliConnecting: true,
			stateKnown:    false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := networkBindingStatusFor(test.servicePresent, test.adapterPresent, test.adapterActive, test.cliConnected, test.cliConnecting, test.stateKnown)
			if got.CloudflareWARPDetected != test.wantDetected {
				t.Fatalf("detected = %t, want %t", got.CloudflareWARPDetected, test.wantDetected)
			}
			if got.CloudflareWARPConnected != test.wantConnected {
				t.Fatalf("connected = %t, want %t", got.CloudflareWARPConnected, test.wantConnected)
			}
			if got.CloudflareWARPConnecting != test.wantConnecting {
				t.Fatalf("connecting = %t, want %t", got.CloudflareWARPConnecting, test.wantConnecting)
			}
			if gotRouterConflict := warpRouterConflictActive(got); gotRouterConflict != test.wantRouterConflict {
				t.Fatalf("router conflict = %t, want %t", gotRouterConflict, test.wantRouterConflict)
			}
			if got.CheckError != "" {
				t.Fatalf("status should not carry a downloader warning: %q", got.CheckError)
			}
		})
	}
}

func TestWARPConnectingRouterMessageNamesUnderlay(t *testing.T) {
	got := warpRouterConnectingMessage("Wi-Fi")
	want := "Multi-WAN Router can't run while Cloudflare WARP is connecting. Your connection keeps working normally on Wi-Fi. Turn WARP off to use the router."
	if got != want {
		t.Fatalf("warpRouterConnectingMessage() = %q, want %q", got, want)
	}
}

func TestDownloadNeedsAddressRefreshForExpiredOrChangedAddress(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "unauthorized URL", err: downloadHTTPError(http.StatusUnauthorized, "HTTP 401"), want: true},
		{name: "expired signed URL", err: fmt.Errorf("download range: %w", downloadHTTPError(http.StatusForbidden, "HTTP 403")), want: true},
		{name: "missing URL", err: downloadHTTPError(http.StatusNotFound, "HTTP 404"), want: true},
		{name: "removed URL", err: downloadHTTPError(http.StatusGone, "HTTP 410"), want: true},
		{name: "server outage", err: downloadHTTPError(http.StatusServiceUnavailable, "HTTP 503"), want: false},
		{name: "network outage", err: &url.Error{Op: "Get", URL: "https://example.test/file", Err: errors.New("connection refused")}, want: false},
		{name: "changed file validator", err: changedDownloadRepresentationError("server changed the file ETag"), want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := downloadNeedsAddressRefresh(test.err); got != test.want {
				t.Fatalf("downloadNeedsAddressRefresh() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestFailedDownloadMarksExpiredAddressForRefresh(t *testing.T) {
	payload := []byte("expired")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("Content-Length", "1")
			w.Header().Set("ETag", `"expired-version"`)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:1])
			return
		}
		http.Error(w, "signed URL expired", http.StatusForbidden)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/expired.bin")
	if err != nil {
		t.Fatal(err)
	}

	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close expired URL manager: %v", err)
		}
	})
	loopback := testLoopbackInterfaceIndex(t)
	started, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopback, Name: "loopback", Address: "127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("start download before URL expiry: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var failed DownloadSnapshot
	for time.Now().Before(deadline) {
		tasks := manager.List()
		if len(tasks) == 1 && tasks[0].ID == started.ID && tasks[0].State == "failed" {
			failed = tasks[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if failed.State != "failed" {
		t.Fatalf("download state = %q, want failure after the server rejects the URL", failed.State)
	}
	if !failed.AddressRefreshRequired || failed.AutoRetry {
		t.Fatalf("failed download flags: refresh=%t autoRetry=%t, want URL refresh only", failed.AddressRefreshRequired, failed.AutoRetry)
	}
	if !strings.Contains(failed.Error, "HTTP 403") {
		t.Fatalf("failed download error = %q, want HTTP 403", failed.Error)
	}
}

func TestDownloadRangeFallsBackToAnotherAdapter(t *testing.T) {
	payload := []byte("splixo-range-fallback-payload")
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "adapter unavailable", http.StatusServiceUnavailable)
	}))
	defer failing.Close()

	working := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	defer working.Close()

	workingURL, err := url.Parse(working.URL)
	if err != nil {
		t.Fatal(err)
	}

	file, err := os.CreateTemp(t.TempDir(), "splixo-fallback-*.part")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Errorf("close test file: %v", err)
		}
	})
	if err := file.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}

	task := &downloadTask{
		ctx:       context.Background(),
		target:    workingURL.String(),
		size:      int64(len(payload)),
		file:      file,
		chunkSize: int64(len(payload)),
		completed: []bool{false},
	}
	routes := []downloadRangeRoute{
		{
			client: failing.Client(),
			meter: &downloadNetworkMeter{
				network: DownloadNetwork{InterfaceIndex: 6, Name: "Ethernet"},
			},
		},
		{
			client: working.Client(),
			meter: &downloadNetworkMeter{
				network: DownloadNetwork{InterfaceIndex: 14, Name: "Wi-Fi"},
			},
		},
	}
	if err := task.fetchRangeWithFallback(routes, 0, workingURL, 0, int64(len(payload)-1)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, len(payload))
	if _, err := file.ReadAt(buffer, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buffer, payload) {
		t.Fatalf("fallback payload = %q, want %q", buffer, payload)
	}
}

func TestDownloadRangeRetriesTransientConnectionFailure(t *testing.T) {
	payload := []byte("splixo-range-retry-payload")
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack first range request: %v", err)
				return
			}
			_ = connection.Close()
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(t.TempDir(), "splixo-retry-*.part")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Errorf("close test file: %v", err)
		}
	})
	if err := file.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}
	task := &downloadTask{
		ctx:       context.Background(),
		size:      int64(len(payload)),
		file:      file,
		completed: []bool{false},
	}
	routes := []downloadRangeRoute{{
		client: server.Client(),
		meter: &downloadNetworkMeter{
			network: DownloadNetwork{InterfaceIndex: 6, Name: "Wi-Fi"},
		},
	}}

	if err := task.fetchRangeWithFallback(routes, 0, target, 0, int64(len(payload)-1)); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("range requests = %d, want one retry after transient failure", got)
	}
	buffer := make([]byte, len(payload))
	if _, err := file.ReadAt(buffer, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buffer, payload) {
		t.Fatalf("retried payload = %q, want %q", buffer, payload)
	}
}

func TestDownloadManagerAcceptsSingleAdapterForManagedDownloads(t *testing.T) {
	payload := []byte("single-adapter-download")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bounds := strings.Split(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-")
		if len(bounds) != 2 {
			http.Error(w, "invalid range", http.StatusBadRequest)
			return
		}
		start, err := strconv.Atoi(bounds[0])
		if err != nil {
			http.Error(w, "invalid range start", http.StatusBadRequest)
			return
		}
		end, err := strconv.Atoi(bounds[1])
		if err != nil || start < 0 || end < start || end >= len(payload) {
			http.Error(w, "invalid range end", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/file.bin")
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "Downloads")
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	if _, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"},
	}); err != nil {
		t.Fatalf("start single-adapter download: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "completed" {
			actual, err := os.ReadFile(filepath.Join(directory, snapshots[0].Name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatalf("downloaded file = %q, want %q", actual, payload)
			}
			if info, err := os.Stat(directory); err != nil || !info.IsDir() {
				t.Fatalf("download directory was not created: info=%v err=%v", info, err)
			}
			return
		}
		if len(snapshots) == 1 && snapshots[0].State == "failed" {
			t.Fatalf("single-adapter download failed: %s", snapshots[0].Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("single-adapter download did not complete")
}

func TestDownloadManagerUsesConfiguredFilenameAndDirectory(t *testing.T) {
	payload := []byte("download-to-selected-folder")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		if rangeHeader == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		bounds := strings.Split(rangeHeader, "-")
		start, startErr := strconv.Atoi(bounds[0])
		end, endErr := strconv.Atoi(bounds[1])
		if startErr != nil || endErr != nil || start < 0 || end < start || end >= len(payload) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/original.bin")
	if err != nil {
		t.Fatal(err)
	}
	defaultDirectory := filepath.Join(t.TempDir(), "default")
	selectedDirectory := filepath.Join(t.TempDir(), "selected", "Compressed")
	manager := NewDownloadManager(defaultDirectory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	initial, err := manager.startWithNetworksAndHeadersAndOptions(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"},
	}, nil, DownloadStartOptions{
		Filename:        "renamed archive.zip",
		OutputDirectory: selectedDirectory,
	})
	if err != nil {
		t.Fatalf("start configured download: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "completed" {
			wantPath := filepath.Join(selectedDirectory, "renamed archive.zip")
			if snapshots[0].Name != "renamed archive.zip" || snapshots[0].Location != wantPath {
				t.Fatalf("download name/location = %q / %q, want %q / %q", snapshots[0].Name, snapshots[0].Location, "renamed archive.zip", wantPath)
			}
			actual, err := os.ReadFile(wantPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatalf("downloaded file = %q, want %q", actual, payload)
			}
			if _, err := os.Stat(filepath.Join(defaultDirectory, "renamed archive.zip")); !os.IsNotExist(err) {
				t.Fatalf("download unexpectedly appeared in the default folder: %v", err)
			}
			return
		}
		if len(snapshots) == 1 && snapshots[0].State == "failed" {
			t.Fatalf("configured download failed: %s", snapshots[0].Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("configured download did not complete; initial state %q", initial.State)
}

func TestNormalizeDownloadStartOptionsValidatesDestinationAndFilename(t *testing.T) {
	defaultDirectory := t.TempDir()
	options, err := normalizeDownloadStartOptions(DownloadStartOptions{}, defaultDirectory)
	if err != nil {
		t.Fatal(err)
	}
	if options.OutputDirectory != defaultDirectory {
		t.Fatalf("default output directory = %q, want %q", options.OutputDirectory, defaultDirectory)
	}

	for _, invalid := range []DownloadStartOptions{
		{Filename: "file.bin", OutputDirectory: "relative-folder"},
		{Filename: "../outside.bin", OutputDirectory: defaultDirectory},
	} {
		if _, err := normalizeDownloadStartOptions(invalid, defaultDirectory); err == nil {
			t.Errorf("normalizeDownloadStartOptions(%+v) unexpectedly succeeded", invalid)
		}
	}
}

func TestDownloadManagerForwardsValidatedBrowserHeaders(t *testing.T) {
	payload := []byte("authenticated-browser-download")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var invalidHeader atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=valid" ||
			r.Header.Get("User-Agent") != "Splixo browser test" ||
			r.Header.Get("Authorization") != "Bearer short-lived-token" ||
			(r.URL.Path == "/redirect" && r.Header.Get("Referer") != "https://example.test/page") ||
			(r.URL.Path != "/redirect" && r.Referer() == "") {
			invalidHeader.Store(true)
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/protected.bin", http.StatusFound)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="server-name.bin"`)
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		bounds := strings.Split(rangeHeader, "-")
		start, startErr := strconv.Atoi(bounds[0])
		end, endErr := strconv.Atoi(bounds[1])
		if startErr != nil || endErr != nil || start < 0 || end < start || end >= len(payload) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	headers, err := validateDownloadHeaders(map[string]string{
		"cookie":        "session=valid",
		"user-agent":    "Splixo browser test",
		"referer":       "https://example.test/page",
		"authorization": "Bearer short-lived-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateDownloadHeaders(map[string]string{"Authorization": "secret\r\nInjected: true"}); err == nil {
		t.Fatal("authorization header line break was accepted")
	}
	if _, err := validateDownloadHeaders(map[string]string{"Cookie": "x\r\nInjected: true"}); err == nil {
		t.Fatal("header line break was accepted")
	}
	if _, err := validateDownloadHeaders(map[string]string{"Cookie": "one", "cookie": "two"}); err == nil {
		t.Fatal("duplicate case-insensitive header was accepted")
	}

	target, err := url.Parse(server.URL + "/redirect")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	initial, err := manager.startWithNetworksAndHeaders(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"},
	}, headers)
	if err != nil {
		t.Fatalf("start authenticated download: %v", err)
	}
	if initial.Name != "server-name.bin" {
		t.Fatalf("download name = %q, want Content-Disposition filename", initial.Name)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "completed" {
			actual, err := os.ReadFile(filepath.Join(directory, snapshots[0].Name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatalf("downloaded file = %q, want %q", actual, payload)
			}
			if invalidHeader.Load() {
				t.Fatal("a download request omitted or altered a browser header")
			}
			return
		}
		if len(snapshots) == 1 && snapshots[0].State == "failed" {
			t.Fatalf("authenticated download failed: %s", snapshots[0].Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("authenticated download did not complete; initial state %q", initial.State)
}

func TestDownloadManagerFallsBackToSingleAdapterGetOnRange416(t *testing.T) {
	payload := []byte("complete-download-without-range-support")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var rangeRequests, fullRequests int
	var requestsMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestsMu.Lock()
		if r.Header.Get("Range") != "" {
			rangeRequests++
			requestsMu.Unlock()
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		fullRequests++
		requestsMu.Unlock()
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/unranged.bin")
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "Downloads")
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	initial, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("start fallback download: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "completed" {
			actual, err := os.ReadFile(filepath.Join(directory, snapshots[0].Name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatalf("downloaded file = %q, want %q", actual, payload)
			}
			if snapshots[0].CanResume {
				t.Fatal("single-request fallback unexpectedly reports resumability")
			}
			requestsMu.Lock()
			defer requestsMu.Unlock()
			if rangeRequests != 1 || fullRequests != 1 {
				t.Fatalf("server saw %d range and %d full requests, want 1 each", rangeRequests, fullRequests)
			}
			return
		}
		if len(snapshots) == 1 && snapshots[0].State == "failed" {
			t.Fatalf("fallback download failed: %s", snapshots[0].Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("single-adapter fallback did not complete; initial state %q", initial.State)
}

func TestDownloadManagerFallsBackWhenAllAdaptersReturnRange416(t *testing.T) {
	payload := []byte("multi-adapter-range-fallback")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var rangeRequests, fullRequests int
	var requestsMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestsMu.Lock()
		if r.Header.Get("Range") != "" {
			rangeRequests++
			requestsMu.Unlock()
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		fullRequests++
		requestsMu.Unlock()
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/unranged.bin")
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "Downloads")
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	initial, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "loopback A", Address: "127.0.0.1"},
		{InterfaceIndex: loopbackIndex, Name: "loopback B", Address: "127.0.0.2"},
	})
	if err != nil {
		t.Fatalf("start multi-adapter fallback download: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "completed" {
			actual, err := os.ReadFile(filepath.Join(directory, snapshots[0].Name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatalf("downloaded file = %q, want %q", actual, payload)
			}
			requestsMu.Lock()
			defer requestsMu.Unlock()
			if rangeRequests != 2 || fullRequests != 1 {
				t.Fatalf("server saw %d range and %d full requests, want 2 and 1", rangeRequests, fullRequests)
			}
			if len(snapshots[0].Networks) != 1 {
				t.Fatalf("fallback networks = %v, want one selected adapter", snapshots[0].Networks)
			}
			return
		}
		if len(snapshots) == 1 && snapshots[0].State == "failed" {
			t.Fatalf("multi-adapter fallback download failed: %s", snapshots[0].Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("multi-adapter fallback did not complete; initial state %q", initial.State)
}

func TestDownloadManagerRecoversWhenRangeGets416MidTransfer(t *testing.T) {
	payload := bytes.Repeat([]byte("recover-range-"), (maxDownloadChunkSize+128)/len("recover-range-")+1)
	payload = payload[:maxDownloadChunkSize+128]
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var fullRequests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		if rangeHeader == "" {
			fullRequests.Add(1)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		bounds := strings.Split(rangeHeader, "-")
		start, startErr := strconv.Atoi(bounds[0])
		end, endErr := strconv.Atoi(bounds[1])
		if startErr != nil || endErr != nil || start < 0 || end < start || end >= len(payload) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if start > 0 {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/range-drop.bin")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	initial, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("start range-drop download: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "completed" {
			actual, err := os.ReadFile(filepath.Join(directory, snapshots[0].Name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatal("recovered file does not match server content")
			}
			if fullRequests.Load() != 1 {
				t.Fatalf("server received %d recovery streams, want 1", fullRequests.Load())
			}
			return
		}
		if len(snapshots) == 1 && snapshots[0].State == "failed" {
			t.Fatalf("range-drop recovery failed: %s; full streams %d", snapshots[0].Error, fullRequests.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("range-drop recovery did not complete; initial state %q", initial.State)
}

func TestDownloadManagerCombinesBoundInterfaces(t *testing.T) {
	payload := bytes.Repeat([]byte("splixo-range-data-"), 16384)
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var seen sync.Map
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err == nil {
			seen.Store(host, struct{}{})
		}
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		bounds := strings.Split(rangeHeader, "-")
		if len(bounds) != 2 {
			http.Error(w, "range required", http.StatusBadRequest)
			return
		}
		start, err := strconv.Atoi(bounds[0])
		if err != nil {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		end, err := strconv.Atoi(bounds[1])
		if err != nil || start < 0 || end < start || end >= len(payload) {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	initial, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "Wi-Fi test", Address: "127.0.0.1"},
		{InterfaceIndex: loopbackIndex, Name: "Ethernet test", Address: "127.0.0.2"},
	})
	if err != nil {
		t.Fatalf("start combined download: %v", err)
	}

	var completed DownloadSnapshot
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "completed" {
			completed = snapshots[0]
			break
		}
		if len(snapshots) == 1 && snapshots[0].State == "failed" {
			t.Fatalf("download failed: %s", snapshots[0].Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if completed.State != "completed" {
		t.Fatalf("download did not complete; initial state %q", initial.State)
	}

	actual, err := os.ReadFile(filepath.Join(directory, completed.Name))
	if err != nil {
		t.Fatalf("read completed file: %v", err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatal("downloaded file does not match server content")
	}
	seenCount := 0
	seen.Range(func(_, _ any) bool {
		seenCount++
		return true
	})
	if seenCount < 2 {
		t.Fatalf("server observed %d source addresses, want both bound interfaces", seenCount)
	}
	if completed.Downloaded != int64(len(payload)) || completed.Progress != 100 {
		t.Fatalf("download stats = %d bytes, %.1f%%; want %d bytes, 100%%", completed.Downloaded, completed.Progress, len(payload))
	}
}

func TestDownloadManagerRetriesStalledRangeOnAnotherAdapter(t *testing.T) {
	previousIdleTimeout := downloadReadIdleTimeout
	downloadReadIdleTimeout = 100 * time.Millisecond
	t.Cleanup(func() {
		downloadReadIdleTimeout = previousIdleTimeout
	})

	payload := bytes.Repeat([]byte("stalled-range-retry-"), 4096)
	var stalledRanges sync.Map
	var completedRanges sync.Map
	var stalledRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "invalid source address", http.StatusBadRequest)
			return
		}
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		bounds := strings.Split(rangeHeader, "-")
		if len(bounds) != 2 {
			http.Error(w, "range required", http.StatusBadRequest)
			return
		}
		start, err := strconv.Atoi(bounds[0])
		if err != nil {
			http.Error(w, "invalid range start", http.StatusBadRequest)
			return
		}
		end, err := strconv.Atoi(bounds[1])
		if err != nil || start < 0 || end < start || end >= len(payload) {
			http.Error(w, "invalid range end", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if start == 0 && end == 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:1])
			return
		}

		key := fmt.Sprintf("%d-%d", start, end)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		if host == "127.0.0.1" {
			stalledRequests.Add(1)
			stalledRanges.Store(key, struct{}{})
			_, _ = w.Write(payload[start : start+1])
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
			return
		}
		if host == "127.0.0.2" {
			completedRanges.Store(key, struct{}{})
		}
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/stalled.bin")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	loopbackIndex := testLoopbackInterfaceIndex(t)
	initial, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "Stalled adapter", Address: "127.0.0.1"},
		{InterfaceIndex: loopbackIndex, Name: "Available adapter", Address: "127.0.0.2"},
	})
	if err != nil {
		t.Fatalf("start download: %v", err)
	}
	waitForDownloadState(t, manager, initial.ID, "completed")

	if got := stalledRequests.Load(); got == 0 {
		t.Fatal("server did not observe a stalled range request")
	}
	reassigned := false
	stalledRanges.Range(func(key, _ any) bool {
		if _, ok := completedRanges.Load(key); ok {
			reassigned = true
			return false
		}
		return true
	})
	if !reassigned {
		t.Fatal("no stalled range was completed through the other adapter")
	}
	actual, err := os.ReadFile(filepath.Join(directory, initial.Name))
	if err != nil {
		t.Fatalf("read completed download: %v", err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatal("downloaded file does not match server content")
	}
}

func TestUsableDownloadAddressAcceptsPrivateAndLinkLocalIPv4(t *testing.T) {
	tests := []struct {
		address string
		want    bool
	}{
		{address: "192.168.1.20", want: true},
		{address: "10.0.0.12", want: true},
		{address: "169.254.1.4", want: true},
		{address: "127.0.0.1", want: false},
		{address: "0.0.0.0", want: false},
		{address: "224.0.0.1", want: false},
		{address: "255.255.255.255", want: false},
		{address: "2001:db8::1", want: false},
	}
	for _, test := range tests {
		t.Run(test.address, func(t *testing.T) {
			address, err := netip.ParseAddr(test.address)
			if err != nil {
				t.Fatal(err)
			}
			if got := isUsableDownloadAddress(address); got != test.want {
				t.Fatalf("isUsableDownloadAddress(%s) = %v, want %v", address, got, test.want)
			}
		})
	}
}

func TestListDownloadNetworksReturnsActiveIPv4Interfaces(t *testing.T) {
	networks, err := ListDownloadNetworks()
	if err != nil {
		t.Fatalf("list download networks: %v", err)
	}
	seen := make(map[int]struct{}, len(networks))
	for _, network := range networks {
		if network.InterfaceIndex <= 0 || network.Name == "" {
			t.Fatalf("network has no stable interface identity: %+v", network)
		}
		if _, exists := seen[network.InterfaceIndex]; exists {
			t.Fatalf("interface %d was listed more than once", network.InterfaceIndex)
		}
		seen[network.InterfaceIndex] = struct{}{}
		address, err := netip.ParseAddr(network.Address)
		if err != nil || !isUsableDownloadAddress(address) {
			t.Fatalf("network has unusable address %q: %v", network.Address, err)
		}
		iface, err := net.InterfaceByIndex(network.InterfaceIndex)
		if err != nil {
			t.Fatalf("interface %d disappeared during enumeration: %v", network.InterfaceIndex, err)
		}
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			t.Fatalf("reported interface is not active and non-loopback: %+v", iface)
		}
	}
}

func TestDownloadManagerFallsBackToSingleAdapterWithoutRangeSupport(t *testing.T) {
	loopbackIndex := testLoopbackInterfaceIndex(t)
	const contents = "not ranged"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, contents)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/sample.bin")
	if err != nil {
		t.Fatal(err)
	}

	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	snapshot, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "Wi-Fi test", Address: "127.0.0.1"},
		{InterfaceIndex: loopbackIndex, Name: "Ethernet test", Address: "127.0.0.2"},
	})
	if err != nil {
		t.Fatalf("start download: %v", err)
	}
	manager.mu.RLock()
	streaming := manager.tasks[snapshot.ID].streaming
	manager.mu.RUnlock()
	if !streaming {
		t.Fatal("snapshot.Streaming = false, want single-adapter fallback")
	}
	waitForDownloadState(t, manager, snapshot.ID, "completed")
	got, err := os.ReadFile(filepath.Join(manager.outputDir, snapshot.Name))
	if err != nil {
		t.Fatalf("read completed download: %v", err)
	}
	if string(got) != contents {
		t.Fatalf("download contents = %q, want %q", got, contents)
	}
}

func TestDownloadProgressUsesUniqueBytesAndNeverExceedsSize(t *testing.T) {
	task := &downloadTask{
		size:          100,
		downloaded:    atomic.Int64{},
		rangeProgress: make(map[int64]int64),
	}
	task.updateRangeProgress(0, 60)
	task.updateRangeProgress(0, 25)
	task.updateRangeProgress(0, 80)
	if got := task.downloaded.Load(); got != 80 {
		t.Fatalf("downloaded = %d after retry progress, want 80 unique bytes", got)
	}
	task.downloaded.Store(107)
	snapshot := task.snapshot()
	if snapshot.Downloaded != 100 || snapshot.Progress != 100 {
		t.Fatalf("snapshot progress = %d bytes, %.1f%%; want 100 bytes, 100%%", snapshot.Downloaded, snapshot.Progress)
	}
}

func TestUpdatedDownloadAddressOnlyReusesProgressForSameRepresentation(t *testing.T) {
	tests := []struct {
		name        string
		oldURL      string
		newURL      string
		oldETag     string
		newETag     string
		oldModified string
		newModified string
		wantReuse   bool
	}{
		{
			name:   "same URL without validators requires chunk verification",
			oldURL: "https://example.test/file?token=old",
			newURL: "https://example.test/file?token=old",
		},
		{
			name:      "new signed URL with matching ETag",
			oldURL:    "https://example.test/file?token=old",
			newURL:    "https://example.test/file?token=new",
			oldETag:   `"same"`,
			newETag:   `"same"`,
			wantReuse: true,
		},
		{
			name:    "new URL with changed ETag",
			oldURL:  "https://example.test/file?token=old",
			newURL:  "https://example.test/file?token=new",
			oldETag: `"old"`,
			newETag: `"new"`,
		},
		{
			name:        "matching Last-Modified is insufficient",
			oldURL:      "https://example.test/file?token=old",
			newURL:      "https://example.test/file?token=new",
			oldModified: "Mon, 02 Jan 2006 15:04:05 GMT",
			newModified: "Mon, 02 Jan 2006 15:04:05 GMT",
		},
		{
			name:    "weak matching ETags are insufficient",
			oldURL:  "https://example.test/file?token=old",
			newURL:  "https://example.test/file?token=new",
			oldETag: `W/"same"`,
			newETag: `W/"same"`,
		},
		{
			name:   "new URL without validators",
			oldURL: "https://example.test/file?token=old",
			newURL: "https://example.test/file?token=new",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := canReuseDownloadProgress(
				test.oldURL,
				test.newURL,
				test.oldETag,
				test.oldModified,
				test.newETag,
				test.newModified,
			); got != test.wantReuse {
				t.Fatalf("canReuseDownloadProgress() = %v, want %v", got, test.wantReuse)
			}
		})
	}
}

func TestAddressRefreshVerifiesSavedChunksAsynchronously(t *testing.T) {
	for _, test := range []struct {
		name                 string
		remoteFirstChunk     string
		wantExistingRetained bool
	}{
		{name: "matching chunk", remoteFirstChunk: "abcdefgh", wantExistingRetained: true},
		{name: "changed chunk", remoteFirstChunk: "ABCDEFGH", wantExistingRetained: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			loopbackIndex := testLoopbackInterfaceIndex(t)
			payload := []byte(test.remoteFirstChunk + "ijklmnop")
			rangeVerified := make(chan struct{}, 1)
			releaseVerification := make(chan struct{})
			var firstChunkRangeCalls atomic.Int32
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseVerification) }) }
			defer release()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start, end, ok := parseTestRange(r.Header.Get("Range"))
				if !ok || end >= int64(len(payload)) {
					http.Error(w, "invalid range", http.StatusBadRequest)
					return
				}
				if start == 0 && end == 7 {
					firstChunkRangeCalls.Add(1)
					select {
					case rangeVerified <- struct{}{}:
					default:
					}
					<-releaseVerification
				}
				w.Header().Set("ETag", `"new-representation"`)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
			}))
			defer server.Close()

			manager := NewDownloadManager(t.TempDir())
			t.Cleanup(func() {
				if err := manager.Close(); err != nil {
					t.Errorf("close download manager: %v", err)
				}
			})
			id := "refresh-verification"
			partPath := filepath.Join(manager.outputDir, id+".part")
			file, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteAt([]byte("abcdefgh"), 0); err != nil {
				t.Fatal(err)
			}
			if err := file.Truncate(int64(len(payload))); err != nil {
				t.Fatal(err)
			}
			task := &downloadTask{
				id:         id,
				name:       "payload.bin",
				state:      "paused",
				size:       int64(len(payload)),
				file:       file,
				partPath:   partPath,
				final:      filepath.Join(manager.outputDir, "payload.bin"),
				target:     "https://old.example/payload.bin",
				etag:       `"old-representation"`,
				headers:    make(http.Header),
				resumePath: filepath.Join(manager.resumeDir, id+".json"),
				completed:  []bool{true, false},
				chunkSize:  8,
			}
			manager.tasks[id] = task
			target, err := url.Parse(server.URL + "/payload.bin")
			if err != nil {
				t.Fatal(err)
			}
			networks := []DownloadNetwork{{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"}}
			initial, err := manager.startAddressRefresh(id, target, networks, make(http.Header))
			if err != nil {
				t.Fatalf("start async address refresh: %v", err)
			}
			if initial.State != "verifying" || initial.VerificationStatus == "" {
				t.Fatalf("initial refresh snapshot = %+v, want visible verifying state", initial)
			}
			select {
			case <-rangeVerified:
			case <-time.After(5 * time.Second):
				t.Fatal("address refresh did not start verifying the saved chunk")
			}
			inProgress := task.snapshot()
			if inProgress.State != "verifying" || inProgress.VerificationTotal != 8 {
				t.Fatalf("in-progress snapshot = %+v, want 8 bytes being verified asynchronously", inProgress)
			}
			release()

			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				current := task.snapshot()
				if current.State == "completed" || current.State == "failed" || current.State == "paused" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			current := task.snapshot()
			if current.State != "completed" {
				t.Fatalf("refreshed download state = %q, error %q; want completed", current.State, current.Error)
			}
			got, err := os.ReadFile(task.final)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("refreshed file = %q, want %q", got, payload)
			}
			wantRangeCalls := int32(1)
			if !test.wantExistingRetained {
				wantRangeCalls = 2
			}
			if got := firstChunkRangeCalls.Load(); got != wantRangeCalls {
				t.Fatalf("first chunk range requests = %d, want %d", got, wantRangeCalls)
			}
			if current.RestartedFromStart != !test.wantExistingRetained {
				t.Fatalf("restartedFromStart = %v, want %v", current.RestartedFromStart, !test.wantExistingRetained)
			}
		})
	}
}

func TestRetryFailedDownloadAfterNetworkReturns(t *testing.T) {
	payload := bytes.Repeat([]byte("resume-after-network-return"), 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeValue := r.Header.Get("Range")
		start, end, ok := parseTestRange(rangeValue)
		if !ok || end >= int64(len(payload)) {
			http.Error(w, "invalid range", http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", `"stable"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	root := t.TempDir()
	target, err := url.Parse(server.URL + "/resume.bin")
	if err != nil {
		t.Fatal(err)
	}
	id := "0123456789abcdef"
	finalPath := filepath.Join(root, "resume.bin")
	partPath := finalPath + "." + id + ".part"
	part, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := part.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		id:            id,
		name:          "resume.bin",
		addedAt:       time.Now(),
		state:         "failed",
		size:          int64(len(payload)),
		file:          part,
		partPath:      partPath,
		final:         finalPath,
		target:        target.String(),
		etag:          `"stable"`,
		resumePath:    filepath.Join(root, id+".json"),
		ctx:           ctx,
		cancel:        cancel,
		autoRetry:     true,
		retryAfter:    time.Now().Add(-time.Second),
		chunkSize:     int64(len(payload)),
		completed:     []bool{false},
		rangeProgress: make(map[int64]int64),
		lastSample:    time.Now(),
	}
	manager := &DownloadManager{
		tasks:     map[string]*downloadTask{id: task},
		reserved:  map[string]struct{}{finalPath: {}},
		outputDir: root,
		resumeDir: root,
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	if err := task.persistResumeState(); err != nil {
		t.Fatal(err)
	}

	loopback := testLoopbackInterfaceIndex(t)
	manager.retryFailedDownloads(context.Background(), []DownloadNetwork{
		{InterfaceIndex: loopback, Name: "test loopback", Address: "127.0.0.1"},
	}, time.Now())
	waitForDownloadState(t, manager, id, "completed")
	got, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("automatic retry did not produce the expected file")
	}
}

func TestAutomaticRetryBackoffGrowsAcrossRepeatedNetworkFailures(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	target := server.URL + "/unavailable.bin"
	server.Close()

	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close retry-backoff manager: %v", err)
		}
	})
	id := "0123456789abcdef"
	finalPath := filepath.Join(directory, "unavailable.bin")
	partPath := finalPath + "." + id + ".part"
	part, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := part.Truncate(16); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		id:         id,
		name:       "unavailable.bin",
		addedAt:    time.Now(),
		state:      "failed",
		size:       16,
		file:       part,
		partPath:   partPath,
		final:      finalPath,
		target:     target,
		resumePath: filepath.Join(manager.resumeDir, id+".json"),
		ctx:        ctx,
		cancel:     cancel,
		autoRetry:  true,
		retryCount: 2,
		chunkSize:  16,
		completed:  []bool{false},
	}
	manager.tasks[id] = task
	manager.reserved[finalPath] = struct{}{}
	if err := task.persistResumeState(); err != nil {
		t.Fatal(err)
	}

	loopback := testLoopbackInterfaceIndex(t)
	manager.retryFailedDownloads(context.Background(), []DownloadNetwork{
		{InterfaceIndex: loopback, Name: "loopback", Address: "127.0.0.1"},
	}, time.Now())

	snapshot := manager.List()[0]
	if snapshot.State != "failed" || !snapshot.AutoRetry || snapshot.AddressRefreshRequired {
		t.Fatalf("failed retry snapshot = %+v, want pending network retry only", snapshot)
	}
	task.mu.Lock()
	retryCount := task.retryCount
	retryDelay := time.Until(task.retryAfter)
	task.mu.Unlock()
	if retryCount != 3 {
		t.Fatalf("retry count = %d, want 3 after carrying forward previous attempts", retryCount)
	}
	if retryDelay < 7*time.Second || retryDelay > 8*time.Second {
		t.Fatalf("next retry delay = %s, want capped exponential delay near 8s", retryDelay)
	}
}

func TestAddressRefreshRequiredSurvivesRestart(t *testing.T) {
	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	id := "0123456789abcdef"
	finalPath := filepath.Join(directory, "expired.bin")
	partPath := finalPath + "." + id + ".part"
	part, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := part.Truncate(16); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		id:                     id,
		name:                   "expired.bin",
		addedAt:                time.Now(),
		state:                  "failed",
		size:                   16,
		file:                   part,
		partPath:               partPath,
		final:                  finalPath,
		target:                 "https://example.test/expired.bin",
		resumePath:             filepath.Join(manager.resumeDir, id+".json"),
		ctx:                    ctx,
		cancel:                 cancel,
		addressRefreshRequired: true,
		chunkSize:              16,
		completed:              []bool{false},
	}
	manager.tasks[id] = task
	manager.reserved[finalPath] = struct{}{}
	if err := task.persistResumeState(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Close(); err != nil {
		t.Fatalf("close manager before restart: %v", err)
	}

	restarted := NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := restarted.Close(); err != nil {
			t.Errorf("close restarted manager: %v", err)
		}
	})
	tasks := restarted.List()
	if len(tasks) != 1 || tasks[0].State != "failed" ||
		!tasks[0].AddressRefreshRequired ||
		tasks[0].Error != "The server rejected this address or its file changed. Enter a fresh URL to verify and resume." {
		t.Fatalf("restored failed task = %+v, want failed state and update-URL prompt marker", tasks)
	}
}

func parseTestRange(value string) (int64, int64, bool) {
	if !strings.HasPrefix(value, "bytes=") {
		return 0, 0, false
	}
	parts := strings.Split(strings.TrimPrefix(value, "bytes="), "-")
	if len(parts) != 2 {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	end, err := strconv.ParseInt(parts[1], 10, 64)
	return start, end, err == nil
}

func TestSelectDownloadProbeAllowsUnknownSizeStreamFallback(t *testing.T) {
	probe, err := selectDownloadProbe([]downloadNetworkProbe{
		{
			network: DownloadNetwork{Name: "stream adapter"},
			probe:   downloadProbe{filename: "stream.bin"},
			err:     errDownloadRangeUnsupported,
		},
	})
	if err != nil {
		t.Fatalf("select non-range probe: %v", err)
	}
	if probe.supportsRange || probe.filename != "stream.bin" {
		t.Fatalf("selected probe = %+v, want unknown-size single-stream fallback", probe)
	}
}

func TestSingleAdapterFallbackResumesAfterRestart(t *testing.T) {
	payload := bytes.Repeat([]byte("resume-stream-"), 8192)
	loopbackIndex := testLoopbackInterfaceIndex(t)
	started := make(chan struct{}, 1)
	var pauseInitial atomic.Bool
	pauseInitial.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if r.Header.Get("Range") != "" {
			_, _ = w.Write(payload)
			return
		}
		if pauseInitial.CompareAndSwap(true, false) {
			_, _ = w.Write(payload[:16*1024])
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			started <- struct{}{}
			<-r.Context().Done()
			return
		}
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/stream-resume.bin")
	if err != nil {
		t.Fatal(err)
	}
	network := []DownloadNetwork{{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"}}
	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	created, err := manager.startWithNetworks(context.Background(), target, network)
	if err != nil {
		t.Fatalf("start fallback download: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("single-adapter stream did not start")
	}
	if err := manager.Cancel(created.ID); err != nil {
		t.Fatalf("pause stream: %v", err)
	}
	waitForDownloadState(t, manager, created.ID, "paused")
	if err := manager.Close(); err != nil {
		t.Fatalf("close first manager: %v", err)
	}

	manager = NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close resumed manager: %v", err)
		}
	})
	recovered := manager.List()
	if len(recovered) != 1 || recovered[0].ID != created.ID || !recovered[0].CanResume {
		t.Fatalf("recovered streaming downloads = %+v, want one resumable task", recovered)
	}
	if _, err := manager.resumeWithNetworks(context.Background(), created.ID, network); err != nil {
		t.Fatalf("resume streaming download: %v", err)
	}
	waitForDownloadState(t, manager, created.ID, "completed")
	actual, err := os.ReadFile(filepath.Join(directory, created.Name))
	if err != nil {
		t.Fatalf("read resumed stream: %v", err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatal("resumed streaming download does not match server content")
	}
}

func TestDownloadManagerSkipsUnreachableAdapterWhenAnotherProbeSucceeds(t *testing.T) {
	payload := []byte("working adapter")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bounds := strings.Split(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-")
		if len(bounds) != 2 {
			http.Error(w, "invalid range", http.StatusBadRequest)
			return
		}
		start, err := strconv.Atoi(bounds[0])
		if err != nil {
			http.Error(w, "invalid range start", http.StatusBadRequest)
			return
		}
		end, err := strconv.Atoi(bounds[1])
		if err != nil || start < 0 || end < start || end >= len(payload) {
			http.Error(w, "invalid range end", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/fallback.bin")
	if err != nil {
		t.Fatal(err)
	}

	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})
	snapshot, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "unreachable adapter", Address: "192.0.2.1"},
		{InterfaceIndex: loopbackIndex, Name: "working adapter", Address: "127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("start download with one reachable adapter: %v", err)
	}
	waitForDownloadState(t, manager, snapshot.ID, "completed")
	manager.mu.RLock()
	task := manager.tasks[snapshot.ID]
	manager.mu.RUnlock()
	download := task.snapshot()
	if len(download.Networks) != 1 || download.Networks[0].Name != "working adapter" {
		t.Fatalf("download networks = %+v, want only working adapter", download.Networks)
	}
	actual, err := os.ReadFile(download.Location)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatalf("downloaded file = %q, want %q", actual, payload)
	}
}

func TestDownloadCompletionReportsSHA256AndMatchesPayload(t *testing.T) {
	payload := []byte("splixo-integrity-test-payload")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:1])
			return
		}
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		bounds := strings.Split(rangeHeader, "-")
		if len(bounds) != 2 {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		start, _ := strconv.Atoi(bounds[0])
		end, _ := strconv.Atoi(bounds[1])
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/hash.bin")
	if err != nil {
		t.Fatal(err)
	}
	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close hash download manager: %v", err)
		}
	})
	network := []DownloadNetwork{{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"}}
	snapshot, err := manager.startWithNetworks(context.Background(), target, network)
	if err != nil {
		t.Fatal(err)
	}
	waitForDownloadState(t, manager, snapshot.ID, "completed")
	completed := manager.List()[0]
	sum := sha256.Sum256(payload)
	want := hex.EncodeToString(sum[:])
	if completed.SHA256 != want {
		t.Fatalf("reported SHA256 = %q, want %q", completed.SHA256, want)
	}
	actual, err := os.ReadFile(completed.Location)
	if err != nil {
		t.Fatal(err)
	}
	actualSum := sha256.Sum256(actual)
	if hex.EncodeToString(actualSum[:]) != want {
		t.Fatal("completed file hash does not match downloaded payload")
	}
}

func TestDownloadLinkCutPausesWithoutCorruptingFinalFile(t *testing.T) {
	payload := bytes.Repeat([]byte("link-cut-payload"), 4096)
	loopbackIndex := testLoopbackInterfaceIndex(t)
	requestStarted := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:1])
			return
		}
		select {
		case requestStarted <- struct{}{}:
		default:
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijacking unavailable", http.StatusInternalServerError)
			return
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			return
		}
		_ = conn.Close()
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/link-cut.bin")
	if err != nil {
		t.Fatal(err)
	}
	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() { _ = manager.Close() })
	snapshot, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("link-cut range request did not start")
	}
	deadline := time.Now().Add(10 * time.Second)
	var recovered *DownloadSnapshot
	for time.Now().Before(deadline) {
		for _, task := range manager.List() {
			if task.ID != snapshot.ID {
				continue
			}
			if task.State == "paused" || task.State == "failed" {
				copy := task
				recovered = &copy
			}
		}
		if recovered != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if recovered == nil {
		t.Fatal("link-cut download did not settle cleanly")
	}
	if !recovered.CanResume {
		t.Fatal("link-cut download should remain resumable")
	}
	if _, err := os.Stat(recovered.Location); err == nil {
		t.Fatal("completed destination should not exist after a link cut")
	}
}

func TestDownloadManagerCancelPreservesPartialFileForResume(t *testing.T) {
	loopbackIndex := testLoopbackInterfaceIndex(t)
	requestStarted := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", "bytes 0-0/1048576")
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("x"))
			return
		}
		select {
		case requestStarted <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/slow.bin")
	if err != nil {
		t.Fatal(err)
	}

	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	download, err := manager.startWithNetworks(context.Background(), target, []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "Wi-Fi test", Address: "127.0.0.1"},
		{InterfaceIndex: loopbackIndex, Name: "Ethernet test", Address: "127.0.0.2"},
	})
	if err != nil {
		t.Fatalf("start download: %v", err)
	}
	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("download workers did not start")
	}
	if err := manager.Cancel(download.ID); err != nil {
		t.Fatalf("cancel download: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := manager.List()
		if len(snapshots) == 1 && snapshots[0].State == "paused" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	snapshots := manager.List()
	if len(snapshots) != 1 || snapshots[0].State != "paused" || !snapshots[0].CanResume {
		t.Fatalf("download state = %v, want resumable pause", snapshots)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	hasPart := false
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			hasPart = true
			break
		}
	}
	resumeEntries, err := os.ReadDir(manager.resumeDir)
	if err != nil {
		t.Fatal(err)
	}
	hasCheckpoint := false
	for _, e := range resumeEntries {
		if strings.HasSuffix(e.Name(), ".json") {
			hasCheckpoint = true
			break
		}
	}
	if !hasPart || !hasCheckpoint {
		t.Fatalf("saved resume files: output=%v resumeDir=%v, want partial file and checkpoint", entries, resumeEntries)
	}
	if err := manager.Close(); err != nil {
		t.Fatalf("close manager: %v", err)
	}
}

func TestDownloadManagerResumesAfterRestart(t *testing.T) {
	payload := bytes.Repeat([]byte("resume-after-restart-"), 16384)
	loopbackIndex := testLoopbackInterfaceIndex(t)
	requestStarted := make(chan struct{}, 1)
	var block sync.Mutex
	blockRequests := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("Content-Length", "1")
			w.Header().Set("ETag", `"stable-version"`)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:1])
			return
		}
		block.Lock()
		shouldBlock := blockRequests
		block.Unlock()
		if shouldBlock {
			select {
			case requestStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		bounds := strings.Split(rangeHeader, "-")
		if len(bounds) != 2 {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		start, err := strconv.Atoi(bounds[0])
		if err != nil {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		end, err := strconv.Atoi(bounds[1])
		if err != nil || start < 0 || end < start || end >= len(payload) {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.Header().Set("ETag", `"stable-version"`)
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/resume.bin")
	if err != nil {
		t.Fatal(err)
	}
	networks := []DownloadNetwork{
		{InterfaceIndex: loopbackIndex, Name: "Wi-Fi test", Address: "127.0.0.1"},
		{InterfaceIndex: loopbackIndex, Name: "Ethernet test", Address: "127.0.0.2"},
	}
	directory := t.TempDir()
	manager := NewDownloadManager(directory)
	created, err := manager.startWithNetworks(context.Background(), target, networks)
	if err != nil {
		t.Fatalf("start download: %v", err)
	}
	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("download workers did not start")
	}
	if err := manager.Cancel(created.ID); err != nil {
		t.Fatalf("pause download: %v", err)
	}
	waitForDownloadState(t, manager, created.ID, "paused")
	if err := manager.Close(); err != nil {
		t.Fatalf("close first manager: %v", err)
	}

	manager = NewDownloadManager(directory)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close resumed manager: %v", err)
		}
	})
	recovered := manager.List()
	if len(recovered) != 1 || recovered[0].ID != created.ID || recovered[0].State != "paused" || !recovered[0].CanResume {
		t.Fatalf("recovered downloads = %+v, want original paused download", recovered)
	}
	block.Lock()
	blockRequests = false
	block.Unlock()
	if _, err := manager.resumeWithNetworks(context.Background(), created.ID, networks); err != nil {
		t.Fatalf("resume recovered download: %v", err)
	}
	waitForDownloadState(t, manager, created.ID, "completed")
	actual, err := os.ReadFile(filepath.Join(directory, created.Name))
	if err != nil {
		t.Fatalf("read resumed file: %v", err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatal("resumed file does not match server content")
	}
}

func waitForDownloadState(t *testing.T, manager *DownloadManager, id, state string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, snapshot := range manager.List() {
			if snapshot.ID != id {
				continue
			}
			if snapshot.State == "failed" {
				t.Fatalf("download failed while waiting for %s: %s", state, snapshot.Error)
			}
			if snapshot.State == state {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("download did not reach state %q", state)
}

func testLoopbackInterfaceIndex(t *testing.T) int {
	t.Helper()
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatalf("list interfaces: %v", err)
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 {
			return iface.Index
		}
	}
	t.Skip("loopback interface is unavailable")
	return 0
}

func TestStartPausedWithRangeSupportDoesNotStartDownload(t *testing.T) {
	payload := []byte("queued ranged download")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var bodyRequests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("Content-Length", "1")
			w.Header().Set("ETag", `"queued-version"`)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:1])
			return
		}
		rangeHeader := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		bounds := strings.Split(rangeHeader, "-")
		if len(bounds) != 2 {
			http.Error(w, "expected a ranged request", http.StatusBadRequest)
			return
		}
		start, startErr := strconv.Atoi(bounds[0])
		end, endErr := strconv.Atoi(bounds[1])
		if startErr != nil || endErr != nil || start < 0 || end < start || end >= len(payload) {
			http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		bodyRequests.Add(1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.Header().Set("ETag", `"queued-version"`)
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/queued.bin")
	if err != nil {
		t.Fatal(err)
	}
	network := []DownloadNetwork{{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"}}
	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close queued download manager: %v", err)
		}
	})

	queued, err := manager.startWithNetworksAndHeadersAndOptionsMode(
		context.Background(), target, network, nil, DownloadStartOptions{}, true,
	)
	if err != nil {
		t.Fatalf("queue ranged download: %v", err)
	}
	if queued.State != "paused" || !queued.CanResume || queued.Downloaded != 0 {
		t.Fatalf("queued download = %+v, want paused, resumable, and untouched", queued)
	}
	if got := bodyRequests.Load(); got != 0 {
		t.Fatalf("download requests before resume = %d, want 0", got)
	}

	if _, err := manager.resumeWithNetworks(context.Background(), queued.ID, network); err != nil {
		t.Fatalf("resume queued download: %v", err)
	}
	waitForDownloadState(t, manager, queued.ID, "completed")
	if got := bodyRequests.Load(); got == 0 {
		t.Fatal("resumed download did not request any file ranges")
	}
	actual, err := os.ReadFile(filepath.Join(manager.outputDir, queued.Name))
	if err != nil {
		t.Fatalf("read completed queued download: %v", err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatalf("downloaded payload = %q, want %q", actual, payload)
	}
}

func TestStartPausedWithStreamFallbackDoesNotStartDownload(t *testing.T) {
	payload := []byte("queued streamed download")
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var bodyRequests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.Header().Set("ETag", `"queued-stream-version"`)
			w.WriteHeader(http.StatusOK)
			return
		}
		bodyRequests.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.Header().Set("ETag", `"queued-stream-version"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/queued-stream.bin")
	if err != nil {
		t.Fatal(err)
	}
	network := []DownloadNetwork{{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"}}
	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close queued stream manager: %v", err)
		}
	})

	queued, err := manager.startWithNetworksAndHeadersAndOptionsMode(
		context.Background(), target, network, nil, DownloadStartOptions{}, true,
	)
	if err != nil {
		t.Fatalf("queue non-range download: %v", err)
	}
	if queued.State != "paused" || !queued.CanResume || queued.Downloaded != 0 {
		t.Fatalf("queued streamed download = %+v, want paused, resumable, and untouched", queued)
	}
	if got := bodyRequests.Load(); got != 0 {
		t.Fatalf("stream requests before resume = %d, want 0", got)
	}

	if _, err := manager.resumeWithNetworks(context.Background(), queued.ID, network); err != nil {
		t.Fatalf("resume queued stream: %v", err)
	}
	waitForDownloadState(t, manager, queued.ID, "completed")
	if got := bodyRequests.Load(); got != 1 {
		t.Fatalf("stream requests after resume = %d, want 1", got)
	}
	actual, err := os.ReadFile(filepath.Join(manager.outputDir, queued.Name))
	if err != nil {
		t.Fatalf("read completed queued stream: %v", err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatalf("streamed payload = %q, want %q", actual, payload)
	}
}

func TestStartPausedRejectsUnknownSizeStream(t *testing.T) {
	loopbackIndex := testLoopbackInterfaceIndex(t)
	var bodyRequests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Transfer-Encoding", "chunked")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("unknown-size"))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			return
		}
		bodyRequests.Add(1)
		_, _ = w.Write([]byte("unknown-size"))
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/unknown-size.bin")
	if err != nil {
		t.Fatal(err)
	}
	network := []DownloadNetwork{{InterfaceIndex: loopbackIndex, Name: "loopback", Address: "127.0.0.1"}}
	manager := NewDownloadManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close unknown-size manager: %v", err)
		}
	})

	_, err = manager.startWithNetworksAndHeadersAndOptionsMode(
		context.Background(), target, network, nil, DownloadStartOptions{}, true,
	)
	if err == nil || !strings.Contains(err.Error(), "does not report a file size") {
		t.Fatalf("queue unknown-size stream error = %v, want an actionable size requirement", err)
	}
	if got := bodyRequests.Load(); got != 0 {
		t.Fatalf("stream requests for rejected queue = %d, want 0", got)
	}
	if got := len(manager.List()); got != 0 {
		t.Fatalf("queued tasks after rejecting unknown-size stream = %d, want 0", got)
	}
}

func TestRunSingleAdapterFallbackFallsBackToWARPSystemStreamWhenAllAdaptersBlocked(t *testing.T) {
	payload := []byte("single-stream-warp-fallback-payload")
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.Header().Set("ETag", `"stream-v1"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/stream.bin")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	partPath := filepath.Join(dir, "stream.bin.part")
	finalPath := filepath.Join(dir, "stream.bin")
	file, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}

	blocked := DownloadNetwork{InterfaceIndex: 14, Name: "Wi-Fi", Address: "192.0.2.10"}
	health := &downloadRouteHealth{}
	health.markUnhealthy(target, blocked, &adapterAccessDeniedError{adapter: blocked.Name, err: syscall.Errno(10013)}, time.Now())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &downloadTask{
		id:          "stream-warp-fallback",
		name:        "stream.bin",
		state:       "downloading",
		size:        int64(len(payload)),
		streaming:   true,
		file:        file,
		partPath:    partPath,
		final:       finalPath,
		target:      target.String(),
		ctx:         ctx,
		cancel:      cancel,
		networks:    []*downloadNetworkMeter{{network: blocked}},
		routeHealth: health,
	}
	manager := &DownloadManager{
		outputDir:     dir,
		resumeDir:     t.TempDir(),
		tasks:         map[string]*downloadTask{task.id: task},
		reserved:      map[string]struct{}{finalPath: {}},
		routeHealth:   health,
		newWARPClient: func() (*http.Client, error) { return server.Client(), nil },
	}

	manager.runSingleAdapterFallback(task, target)

	if task.state != "completed" {
		t.Fatalf("task.state = %q (err=%q), want completed via WARP system-route fallback", task.state, task.err)
	}
	if !task.singlePath.Load() {
		t.Fatal("expected task.singlePath to be true after WARP stream fallback")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("WARP fallback requests = %d, want 1", got)
	}
	actual, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, payload) {
		t.Fatalf("downloaded payload = %q, want %q", actual, payload)
	}
}

func TestRecoverDownloadWithStreamFallsBackToWARPSystemStreamWhenAllAdaptersBlocked(t *testing.T) {
	payload := []byte("abcdefgh")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.Header().Set("ETag", `"ranged-v1"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	target, err := url.Parse(server.URL + "/ranged.bin")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file, err := os.CreateTemp(dir, "recover-*.part")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteAt(payload[:4], 0); err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}

	blocked := DownloadNetwork{InterfaceIndex: 14, Name: "Wi-Fi", Address: "192.0.2.10"}
	health := &downloadRouteHealth{}
	health.markUnhealthy(target, blocked, &adapterAccessDeniedError{adapter: blocked.Name, err: syscall.Errno(10013)}, time.Now())

	task := &downloadTask{
		id:          "recover-stream-warp",
		name:        "ranged.bin",
		target:      target.String(),
		final:       filepath.Join(dir, "ranged.bin"),
		resumePath:  filepath.Join(dir, "recover-stream-warp.json"),
		file:        file,
		ctx:         context.Background(),
		size:        int64(len(payload)),
		etag:        `"ranged-v1"`,
		chunkSize:   4,
		completed:   []bool{true, false},
		networks:    []*downloadNetworkMeter{{network: blocked}},
		routeHealth: health,
	}
	manager := &DownloadManager{
		routeHealth:   health,
		newWARPClient: func() (*http.Client, error) { return server.Client(), nil },
	}

	if err := manager.recoverDownloadWithStream(task, target); err != nil {
		t.Fatalf("recoverDownloadWithStream() error = %v, want WARP system-route recovery", err)
	}
	if !task.singlePath.Load() {
		t.Fatal("expected task.singlePath to be true after stream recovery fallback")
	}
	got, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("recovered payload = %q, want %q", got, payload)
	}
}
