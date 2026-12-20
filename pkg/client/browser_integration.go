package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const browserNativeHostName = "com.splixo.native_host"
const browserNativeHostExecutableName = "SplixoNativeHost.exe"
const braveExtensionID = "pafggbgldfgopipjlhmcfjohmdbkflpg"
const alternateBraveExtensionID = "palggbgldfgopipjlhmcfjohmdbklipg"

var builtInBrowserExtensionIDs = []string{braveExtensionID, alternateBraveExtensionID}

var browserNativeMessagingRegistryPaths = []string{
	`Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\` + browserNativeHostName,
	`Software\BraveSoftware\Brave-Browser-Nightly\NativeMessagingHosts\` + browserNativeHostName,
	`Software\Google\Chrome\NativeMessagingHosts\` + browserNativeHostName,
	`Software\Microsoft\Edge\NativeMessagingHosts\` + browserNativeHostName,
}

type browserNativeHostManifest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Path           string   `json:"path"`
	Type           string   `json:"type"`
	AllowedOrigins []string `json:"allowed_origins"`
}

type browserIntegrationStatus struct {
	Supported     bool     `json:"supported"`
	Registered    bool     `json:"registered"`
	Connected     bool     `json:"connected"`
	ExtensionID   string   `json:"extensionId"`
	ExtensionIDs  []string `json:"extensionIds"`
	ExtensionPath string   `json:"extensionPath"`
	Error         string   `json:"error,omitempty"`
}

func validBrowserExtensionID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, char := range id {
		if char < 'a' || char > 'p' {
			return false
		}
	}
	return true
}

func browserExtensionDirectory() string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(executable), "browser-extension")
}

func browserNativeHostExecutablePath(executable string) string {
	hostExecutable := filepath.Join(filepath.Dir(executable), browserNativeHostExecutableName)
	info, err := os.Stat(hostExecutable)
	if err == nil && !info.IsDir() {
		return hostExecutable
	}
	return executable
}

func browserNativeHostExtensionIDs(customID string) []string {
	ids := make([]string, 0, len(builtInBrowserExtensionIDs)+1)
	seen := make(map[string]struct{}, cap(ids))
	for _, id := range append(append([]string(nil), builtInBrowserExtensionIDs...), customID) {
		if !validBrowserExtensionID(id) {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func browserNativeHostExtensionRegistered(extensionID string) bool {
	if !validBrowserExtensionID(extensionID) {
		return false
	}
	ids, registered := readBrowserNativeHostExtensionIDs()
	if !registered {
		return false
	}
	for _, id := range ids {
		if id == extensionID {
			return true
		}
	}
	return false
}

func buildBrowserNativeHostManifest(executable, extensionID string) ([]byte, error) {
	if !validBrowserExtensionID(extensionID) {
		return nil, errors.New("enter the 32-character extension ID shown on Brave's extensions page")
	}
	absoluteExecutable, err := filepath.Abs(executable)
	if err != nil {
		return nil, fmt.Errorf("resolve Splixo executable path: %w", err)
	}
	manifest := browserNativeHostManifest{
		Name:        browserNativeHostName,
		Description: "Starts the local Splixo download service for its browser extension",
		Path:        absoluteExecutable,
		Type:        "stdio",
	}
	for _, id := range browserNativeHostExtensionIDs(extensionID) {
		manifest.AllowedOrigins = append(manifest.AllowedOrigins, "chrome-extension://"+id+"/")
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode Native Messaging manifest: %w", err)
	}
	return append(encoded, '\n'), nil
}

func (u *UIServer) browserIntegrationSnapshot() browserIntegrationStatus {
	extensionID, registered := readBrowserNativeHostRegistration()
	extensionIDs, _ := readBrowserNativeHostExtensionIDs()
	u.browserIntegrationMu.Lock()
	connected := registered && extensionID != "" &&
		time.Since(u.browserIntegrationLastSeen) < 75*time.Second
	u.browserIntegrationMu.Unlock()
	return browserIntegrationStatus{
		Supported:     browserNativeMessagingSupported(),
		Registered:    registered,
		Connected:     connected,
		ExtensionID:   extensionID,
		ExtensionIDs:  extensionIDs,
		ExtensionPath: browserExtensionDirectory(),
	}
}

func (u *UIServer) handleBrowserIntegration(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(u.browserIntegrationSnapshot())
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		var request struct {
			ExtensionID string `json:"extensionId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid browser integration request: "+err.Error())
			return
		}
		request.ExtensionID = strings.TrimSpace(strings.ToLower(request.ExtensionID))
		if !validBrowserExtensionID(request.ExtensionID) {
			writeJSONError(w, http.StatusBadRequest, "enter the 32-character extension ID shown on Brave's extensions page")
			return
		}
		if !browserNativeMessagingSupported() {
			writeJSONError(w, http.StatusNotImplemented, "Native Messaging registration is available on Windows only")
			return
		}
		if err := registerBrowserNativeHost(request.ExtensionID); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		u.browserIntegrationMu.Lock()
		u.browserIntegrationLastSeen = time.Time{}
		u.browserIntegrationMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(u.browserIntegrationSnapshot())
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (u *UIServer) handleBrowserIntegrationHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || !isBrowserExtensionOrigin(origin) {
		writeJSONError(w, http.StatusForbidden, "browser extension origin is invalid")
		return
	}
	if !browserNativeHostExtensionRegistered(origin.Host) {
		writeJSONError(w, http.StatusForbidden, "this extension ID is not registered with Splixo")
		return
	}
	u.browserIntegrationMu.Lock()
	u.browserIntegrationLastSeen = time.Now()
	u.browserIntegrationMu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
