package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestPreferencesHandlerPersistsRememberedDuplicateAction(t *testing.T) {
	server := &UIServer{configStore: NewConfigStore(filepath.Join(t.TempDir(), "user_config.json"))}

	get := httptest.NewRequest(http.MethodGet, "/api/preferences", nil)
	getResponse := httptest.NewRecorder()
	server.handlePreferences(getResponse, get)
	if getResponse.Code != http.StatusOK {
		t.Fatalf("initial preferences status = %d, want %d: %s", getResponse.Code, http.StatusOK, getResponse.Body.String())
	}
	var initial struct {
		RememberedDuplicateAction string `json:"rememberedDuplicateAction"`
	}
	if err := json.Unmarshal(getResponse.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial preferences: %v", err)
	}
	if initial.RememberedDuplicateAction != "" {
		t.Fatalf("initial remembered action = %q, want empty", initial.RememberedDuplicateAction)
	}

	post := httptest.NewRequest(http.MethodPost, "/api/preferences", duplicateTestBody(t, map[string]any{
		"rememberedDuplicateAction": "download_anyway",
	}))
	postResponse := httptest.NewRecorder()
	server.handlePreferences(postResponse, post)
	if postResponse.Code != http.StatusOK {
		t.Fatalf("save preferences status = %d, want %d: %s", postResponse.Code, http.StatusOK, postResponse.Body.String())
	}
	if got := server.configStore.RememberedDuplicateAction(); got != "download_anyway" {
		t.Fatalf("persisted remembered action = %q, want download_anyway", got)
	}

	updated := httptest.NewRequest(http.MethodGet, "/api/preferences", nil)
	updatedResponse := httptest.NewRecorder()
	server.handlePreferences(updatedResponse, updated)
	var saved struct {
		RememberedDuplicateAction string `json:"rememberedDuplicateAction"`
	}
	if err := json.Unmarshal(updatedResponse.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved preferences: %v", err)
	}
	if saved.RememberedDuplicateAction != "download_anyway" {
		t.Fatalf("saved remembered action = %q, want download_anyway", saved.RememberedDuplicateAction)
	}

	invalid := httptest.NewRequest(http.MethodPost, "/api/preferences", duplicateTestBody(t, map[string]any{
		"rememberedDuplicateAction": "Sometimes",
	}))
	invalidResponse := httptest.NewRecorder()
	server.handlePreferences(invalidResponse, invalid)
	if invalidResponse.Code != http.StatusBadRequest {
		t.Fatalf("invalid action status = %d, want %d: %s", invalidResponse.Code, http.StatusBadRequest, invalidResponse.Body.String())
	}
	if got := server.configStore.RememberedDuplicateAction(); got != "download_anyway" {
		t.Fatalf("invalid action changed remembered choice to %q", got)
	}

	clear := httptest.NewRequest(http.MethodPost, "/api/preferences", duplicateTestBody(t, map[string]any{
		"rememberedDuplicateAction": "",
	}))
	clearResponse := httptest.NewRecorder()
	server.handlePreferences(clearResponse, clear)
	if clearResponse.Code != http.StatusOK {
		t.Fatalf("clear preferences status = %d, want %d: %s", clearResponse.Code, http.StatusOK, clearResponse.Body.String())
	}
	if got := server.configStore.RememberedDuplicateAction(); got != "" {
		t.Fatalf("cleared remembered action = %q, want empty", got)
	}
}
