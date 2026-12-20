//go:build windows && cgo && wailsdesktop

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"unsafe"
)

func TestNewPropertyStringVariant(t *testing.T) {
	variant, contents, err := newPropertyStringVariant("Splixo")
	if err != nil {
		t.Fatalf("newPropertyStringVariant() error = %v", err)
	}

	if variant.valueType != propVariantTypeLPWSTR {
		t.Fatalf("property string type = %d; want %d", variant.valueType, propVariantTypeLPWSTR)
	}
	if got := syscall.UTF16ToString(unsafe.Slice(contents, len("Splixo")+1)); got != "Splixo" {
		t.Fatalf("property string = %q; want Splixo", got)
	}
	if variant.value != uintptr(unsafe.Pointer(contents)) {
		t.Fatal("property value pointer does not reference its UTF-16 string")
	}
}

func TestDesktopBridgeLocalRouterControls(t *testing.T) {
	active := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if r.Header.Get("X-Splixo-Request") != "1" {
				http.Error(w, "missing request intent header", http.StatusForbidden)
				return
			}
			var request struct {
				Enabled bool `json:"enabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode router request: %v", err)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			active = request.Enabled
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"active": active})
	}))
	defer server.Close()

	bridge := &DesktopBridge{dashboardURL: server.URL}
	if got, err := bridge.localRouterActive(); err != nil || got {
		t.Fatalf("localRouterActive() = %t, %v; want false, nil", got, err)
	}
	if got, err := bridge.setLocalRouterActive(true); err != nil || !got {
		t.Fatalf("setLocalRouterActive(true) = %t, %v; want true, nil", got, err)
	}
	if got, err := bridge.localRouterActive(); err != nil || !got {
		t.Fatalf("localRouterActive() = %t, %v; want true, nil", got, err)
	}
	if got := routerMenuTitle(active); got != "Turn Master Router Off" {
		t.Fatalf("routerMenuTitle(active) = %q; want Turn Master Router Off", got)
	}
	if got, err := bridge.setLocalRouterActive(false); err != nil || got {
		t.Fatalf("setLocalRouterActive(false) = %t, %v; want false, nil", got, err)
	}
	if got := routerMenuTitle(active); got != "Turn Master Router On" {
		t.Fatalf("routerMenuTitle(inactive) = %q; want Turn Master Router On", got)
	}
}

func TestTaskbarActionFromArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"equals form", []string{"--taskbar-action=router-toggle"}, taskbarActionRouterToggle},
		{"separate form", []string{"--taskbar-action", "close"}, taskbarActionClose},
		{"unknown action", []string{"--taskbar-action=delete"}, ""},
		{"missing value", []string{"--taskbar-action"}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := taskbarActionFromArgs(test.args); got != test.want {
				t.Fatalf("taskbarActionFromArgs(%v) = %q; want %q", test.args, got, test.want)
			}
		})
	}
}

func TestRequestDashboardShutdownRetriesLegacyHeaderAfterForbidden(t *testing.T) {
	var headers []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Splixo-Request") == "1" {
			headers = append(headers, "X-Splixo-Request")
		} else if r.Header.Get("X-Splixo-Legacy-Request") == "1" {
			headers = append(headers, "X-Splixo-Legacy-Request")
		}
		if r.Header.Get("X-Splixo-Request") == "1" {
			http.Error(w, "legacy server", http.StatusForbidden)
			return
		}
		if r.Header.Get("X-Splixo-Legacy-Request") != "1" {
			t.Errorf("shutdown request headers = %v; want a supported request header", r.Header)
			http.Error(w, "missing request header", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if err := requestDashboardShutdown(server.URL, server.Client()); err != nil {
		t.Fatalf("requestDashboardShutdown() error = %v", err)
	}
	if len(headers) != 2 || headers[0] != "X-Splixo-Request" || headers[1] != "X-Splixo-Legacy-Request" {
		t.Fatalf("request headers = %v; want current header then legacy header", headers)
	}
}

func TestRequestDashboardShutdownDoesNotRetryNonForbiddenError(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		http.Error(w, "server error", http.StatusInternalServerError)
	}))
	defer server.Close()

	if err := requestDashboardShutdown(server.URL, server.Client()); err == nil {
		t.Fatal("requestDashboardShutdown() succeeded after server error")
	}
	if requests != 1 {
		t.Fatalf("shutdown requests = %d; want 1", requests)
	}
}

func TestDashboardProxyErrorHandlerReportsFailedEndpointAndCause(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/downloads?limit=10", nil)
	recorder := httptest.NewRecorder()
	dashboardProxyErrorHandler(recorder, request, fmt.Errorf("dial tcp 127.0.0.1:18889: connect: connection refused"))

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("status = %d; want %d", recorder.Code, http.StatusBadGateway)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q; want application/json", got)
	}
	var response map[string]string
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatalf("decode proxy error response: %v", err)
	}
	const want = "Dashboard request to /api/downloads failed: dial tcp 127.0.0.1:18889: connect: connection refused"
	if response["error"] != want {
		t.Fatalf("proxy error = %q; want %q", response["error"], want)
	}
}
