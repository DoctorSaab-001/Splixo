package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleNetworkBindingStatus(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/network-binding-status", nil)
	response := httptest.NewRecorder()
	(&UIServer{}).handleNetworkBindingStatus(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	var got networkBindingStatus
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.CloudflareWARPDetected != (got.CloudflareWARPServicePresent || got.CloudflareWARPAdapterPresent) {
		t.Fatalf("detected = %t; service=%t adapter=%t", got.CloudflareWARPDetected, got.CloudflareWARPServicePresent, got.CloudflareWARPAdapterPresent)
	}
	if got.CloudflareWARPConnected && (!got.CloudflareWARPAdapterPresent || !got.CloudflareWARPStateKnown) {
		t.Fatal("reported connected WARP without an active adapter and known state")
	}
}

func TestHandleNetworkBindingStatusRejectsWrites(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/api/network-binding-status", nil)
	response := httptest.NewRecorder()
	(&UIServer{}).handleNetworkBindingStatus(response, request)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
}
