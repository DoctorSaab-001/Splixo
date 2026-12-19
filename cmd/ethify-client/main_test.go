package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestToggleExistingLocalRouter(t *testing.T) {
	active := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/local-router" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			if r.Header.Get("X-Splixo-Request") != "1" {
				http.Error(w, "missing request intent header", http.StatusForbidden)
				return
			}
			var request struct {
				Enabled bool `json:"enabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode router toggle request: %v", err)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			active = request.Enabled
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"active": active})
	}))
	defer server.Close()

	got, err := toggleExistingLocalRouter(server.URL, server.Client())
	if err != nil {
		t.Fatalf("toggleExistingLocalRouter() error = %v", err)
	}
	if got || active {
		t.Fatalf("router state = %t, active = %t; want false", got, active)
	}
}

func TestWaitForDashboardReadyRetriesUntilReady(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if err := waitForDashboardReady(server.URL, time.Second); err != nil {
		t.Fatalf("waitForDashboardReady() error = %v", err)
	}
	if got := attempts.Load(); got < 2 {
		t.Fatalf("readiness checks = %d, want at least 2", got)
	}
}

func TestWaitForDashboardReadyTimesOutIfUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "starting", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	err := waitForDashboardReady(server.URL, 100*time.Millisecond)
	if err == nil {
		t.Fatal("waitForDashboardReady() unexpectedly succeeded")
	}
	if want := "dashboard at " + server.URL + " did not become ready"; !strings.Contains(err.Error(), want) {
		t.Fatalf("waitForDashboardReady() error = %q, want it to contain %q", err, want)
	}
}

func TestRequestExistingServiceShutdown(t *testing.T) {
	var called atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/shutdown" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Splixo-Request") != "1" {
			http.Error(w, "missing header", http.StatusForbidden)
			return
		}
		called.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if err := requestExistingServiceShutdown(server.URL, server.Client()); err != nil {
		t.Fatalf("requestExistingServiceShutdown() error = %v", err)
	}
	if !called.Load() {
		t.Fatal("expected /api/shutdown to be called")
	}
}
