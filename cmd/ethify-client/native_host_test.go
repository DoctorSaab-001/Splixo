package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestNativeMessagingHostRequested(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "explicit host flag", args: []string{"--native-host"}, want: true},
		{name: "Chromium parent window flag", args: []string{"--parent-window=1234"}, want: true},
		{name: "Chromium extension origin", args: []string{"chrome-extension://pafggbgldfgopipjlhmcfjohmdbkflpg/"}, want: true},
		{name: "invalid Chromium extension origin", args: []string{"chrome-extension://not-an-extension/"}, want: false},
		{name: "normal app launch", args: []string{"--no-browser"}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := nativeMessagingHostRequested(test.args); got != test.want {
				t.Fatalf("nativeMessagingHostRequested(%v) = %t, want %t", test.args, got, test.want)
			}
		})
	}
}

func TestValidNativeHostExtensionID(t *testing.T) {
	if !validNativeHostExtensionID("pafggbgldfgopipjlhmcfjohmdbkflpg") {
		t.Fatal("valid Chromium extension ID was rejected")
	}
	for _, id := range []string{"short", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"} {
		if validNativeHostExtensionID(id) {
			t.Errorf("invalid extension ID %q was accepted", id)
		}
	}
}

func TestEthifyServiceReadyRequiresBrowserIntegrationAPI(t *testing.T) {
	client := &http.Client{}
	legacy := httptest.NewServer(http.NotFoundHandler())
	defer legacy.Close()
	if ethifyServiceReady(client, legacy.URL, "abcdefghijklmnopabcdefghijklmnop") {
		t.Fatal("legacy Ethify server was treated as browser-integration capable")
	}

	current := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/browser-integration" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"supported":true,"registered":true,"extensionId":"abcdefghijklmnopabcdefghijklmnop"}`))
	}))
	defer current.Close()
	if !ethifyServiceReady(client, current.URL, "abcdefghijklmnopabcdefghijklmnop") {
		t.Fatal("current Ethify server was not recognized")
	}
	if ethifyServiceReady(client, current.URL, "ponmlkjihgfedcbaponmlkjihgfedcba") {
		t.Fatal("Ethify server registered to a different extension ID was accepted")
	}
}

func TestEthifyServiceReadyAcceptsOneOfRegisteredExtensionIDs(t *testing.T) {
	const alternateID = "palggbgldfgopipjlhmcfjohmdbklipg"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/browser-integration" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"supported":true,"registered":true,"extensionIds":["pafggbgldfgopipjlhmcfjohmdbkflpg","palggbgldfgopipjlhmcfjohmdbklipg"]}`))
	}))
	defer server.Close()
	if !ethifyServiceReady(server.Client(), server.URL, alternateID) {
		t.Fatal("registered alternate extension ID was rejected")
	}
}

func TestEthifyServiceAddressPersistsAndRejectsNonLoopback(t *testing.T) {
	configDir := filepath.Join(t.TempDir(), "config")
	t.Setenv("LOCALAPPDATA", configDir)
	const address = "127.0.0.1:49331"
	if err := writeEthifyServiceAddress(address); err != nil {
		t.Fatalf("write service address: %v", err)
	}
	got, err := readEthifyServiceAddress()
	if err != nil || got != address {
		t.Fatalf("read service address = %q, %v; want %q", got, err, address)
	}
	if err := writeEthifyServiceAddress("0.0.0.0:49331"); err == nil {
		t.Fatal("non-loopback service address was accepted")
	}
	if err := writeEthifyServiceAddress("127.0.0.1:0"); err == nil {
		t.Fatal("unspecified service port was accepted")
	}
	if _, err := os.Stat(filepath.Join(configDir, "Ethify", "active-dashboard-address")); err != nil {
		t.Fatalf("service address file missing: %v", err)
	}
}

func TestFindExistingEthifyDashboardDiscoversSavedDynamicPort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			w.WriteHeader(http.StatusOK)
		case "/api/local-router":
			_, _ = w.Write([]byte(`{"elevated":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	address := server.Listener.Addr().String()
	got := findExistingEthifyDashboardAt(server.Client(), []string{address})
	if got != server.URL {
		t.Fatalf("dashboard discovery = %q, want %q", got, server.URL)
	}
}

func TestFindEthifyServicePrefersElevatedDashboard(t *testing.T) {
	const extensionID = "pafggbgldfgopipjlhmcfjohmdbkflpg"
	newServer := func(elevated bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/browser-integration":
				_, _ = w.Write([]byte(`{"supported":true,"registered":true,"extensionIds":["pafggbgldfgopipjlhmcfjohmdbkflpg"]}`))
			case "/api/local-router":
				_, _ = fmt.Fprintf(w, `{"elevated":%t}`, elevated)
			default:
				http.NotFound(w, r)
			}
		}))
	}
	regular := newServer(false)
	defer regular.Close()
	elevated := newServer(true)
	defer elevated.Close()

	got := findEthifyServiceAt(&http.Client{}, extensionID, []string{
		regular.Listener.Addr().String(),
		elevated.Listener.Addr().String(),
	})
	if got != elevated.URL {
		t.Fatalf("selected Native Messaging service = %q, want elevated %q", got, elevated.URL)
	}
}

func TestStopStaleEthifyServicesShutsDownOnlyNonElevatedMatchingService(t *testing.T) {
	const extensionID = "pafggbgldfgopipjlhmcfjohmdbkflpg"
	var shutdown atomic.Bool
	stale := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/browser-integration":
			_, _ = w.Write([]byte(`{"supported":true,"registered":true,"extensionIds":["pafggbgldfgopipjlhmcfjohmdbkflpg"]}`))
		case "/api/local-router":
			_, _ = w.Write([]byte(`{"elevated":false}`))
		case "/api/shutdown":
			shutdown.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer stale.Close()

	stopStaleEthifyServicesAt(&http.Client{}, "http://127.0.0.1:1", extensionID, []string{
		stale.Listener.Addr().String(),
	})
	if !shutdown.Load() {
		t.Fatal("stale non-elevated service was not asked to shut down")
	}
}
