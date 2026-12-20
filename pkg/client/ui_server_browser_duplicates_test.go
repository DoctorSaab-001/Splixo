package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func duplicateTestBody(t *testing.T, value any) *strings.Reader {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReader(string(encoded))
}

func TestDirectDownloadAPIRejectsSameNormalizedURLOrFilename(t *testing.T) {
	directory := t.TempDir()
	manager := &DownloadManager{
		outputDir: directory,
		tasks: map[string]*downloadTask{
			"existing": {
				id: "existing", name: "archive-renamed.zip",
				target: "https://EXAMPLE.com/archive.zip?token=one#old",
				final:  filepath.Join(directory, "archive-renamed.zip"), size: 100,
				state: "completed", addedAt: time.Now(),
			},
		},
	}
	server := &UIServer{downloads: manager}

	request := httptest.NewRequest(http.MethodPost, "/api/downloads", duplicateTestBody(t, map[string]any{
		"url": "https://example.com/archive.zip?token=one#new", "outputDirectory": directory,
	}))
	response := httptest.NewRecorder()
	server.handleDownloads(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("same URL/destination status = %d, want %d: %s", response.Code, http.StatusConflict, response.Body.String())
	}
	var result struct {
		Duplicates []DownloadSnapshot `json:"duplicates"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode duplicate response: %v", err)
	}
	if len(result.Duplicates) != 1 || result.Duplicates[0].ID != "existing" {
		t.Fatalf("duplicate response = %+v, want the completed existing transfer", result.Duplicates)
	}

	allowed := httptest.NewRequest(http.MethodPost, "/api/downloads", duplicateTestBody(t, map[string]any{
		"url": "https://example.com/archive.zip?token=one", "outputDirectory": directory, "allowDuplicate": true,
	}))
	allowedResponse := httptest.NewRecorder()
	server.handleDownloads(allowedResponse, allowed)
	if allowedResponse.Code == http.StatusConflict {
		t.Fatalf("explicit re-add was swallowed by duplicate detection: %s", allowedResponse.Body.String())
	}

	differentURL := httptest.NewRequest(http.MethodPost, "/api/downloads", duplicateTestBody(t, map[string]any{
		"url": "https://mirror.example/archive.zip", "filename": "archive-renamed.zip",
		"size": 100, "outputDirectory": directory,
	}))
	differentURLResponse := httptest.NewRecorder()
	server.handleDownloads(differentURLResponse, differentURL)
	if differentURLResponse.Code != http.StatusConflict {
		t.Fatalf("different URL with the same filename status = %d, want %d: %s", differentURLResponse.Code, http.StatusConflict, differentURLResponse.Body.String())
	}

	differentDestination := httptest.NewRequest(http.MethodPost, "/api/downloads", duplicateTestBody(t, map[string]any{
		"url": "https://example.com/archive.zip?token=one", "outputDirectory": filepath.Join(directory, "other"),
	}))
	differentDestinationResponse := httptest.NewRecorder()
	server.handleDownloads(differentDestinationResponse, differentDestination)
	if differentDestinationResponse.Code != http.StatusConflict {
		t.Fatalf("same URL in a different folder status = %d, want %d: %s", differentDestinationResponse.Code, http.StatusConflict, differentDestinationResponse.Body.String())
	}
}

func TestDirectDownloadAPIReportsCrossProtocolTorrentCandidate(t *testing.T) {
	directory := t.TempDir()
	downloads := &DownloadManager{outputDir: directory, tasks: make(map[string]*downloadTask)}
	torrents := &TorrentManager{outputDir: directory, tasks: map[string]*torrentTask{
		"torrent": {
			id: "torrent", name: "ubuntu.iso", source: "magnet:?xt=urn:btih:1111111111111111111111111111111111111111",
			outputDir: directory, state: "paused", infoHashes: torrentInfoHashesFromSource("magnet:?xt=urn:btih:1111111111111111111111111111111111111111"),
		},
	}}
	connectTransferManagers(downloads, torrents)
	server := &UIServer{downloads: downloads, torrents: torrents}
	request := httptest.NewRequest(http.MethodPost, "/api/downloads", duplicateTestBody(t, map[string]any{
		"url": "https://mirror.example/ubuntu.iso", "filename": "ubuntu.iso", "outputDirectory": directory,
	}))
	response := httptest.NewRecorder()
	server.handleDownloads(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("cross-protocol direct API status = %d, want %d: %s", response.Code, http.StatusConflict, response.Body.String())
	}
	var result struct {
		Duplicates []DownloadSnapshot `json:"duplicates"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode cross-protocol duplicate response: %v", err)
	}
	if len(result.Duplicates) != 1 || result.Duplicates[0].Kind != "torrent" ||
		result.Duplicates[0].MatchReason != transferMatchFilename || result.Duplicates[0].ID != "torrent" {
		t.Fatalf("cross-protocol duplicate response = %+v, want torrent candidate", result.Duplicates)
	}
}

func TestBrowserDuplicateHandoffReusesCompletedTransfer(t *testing.T) {
	directory := t.TempDir()
	const extensionID = "abcdefghijklmnopabcdefghijklmnop"
	manager := &DownloadManager{tasks: map[string]*downloadTask{
		"completed": {
			id: "completed", name: "archive.zip", target: "https://example.com/archive.zip",
			final: filepath.Join(directory, "archive.zip"), size: 100, state: "completed", addedAt: time.Now(),
		},
	}}
	server := &UIServer{
		downloads:   manager,
		configStore: &ConfigStore{config: UserConfig{DownloadDirectory: directory}},
	}
	extensionRegistered := func(id string) bool { return id == extensionID }

	createRequest := httptest.NewRequest(http.MethodPost, "/api/downloads", duplicateTestBody(t, map[string]any{
		"url": "https://mirror.example/archive.zip", "filename": "archive.zip",
		"size": 100, "outputDirectory": directory,
	}))
	createRequest.Header.Set("Origin", "chrome-extension://"+extensionID)
	createResponse := httptest.NewRecorder()
	withLocalRequestGuardExtensionCheck(http.HandlerFunc(server.handleDownloads), extensionRegistered).
		ServeHTTP(createResponse, createRequest)
	if createResponse.Code != http.StatusConflict {
		t.Fatalf("browser create conflict status = %d, want %d", createResponse.Code, http.StatusConflict)
	}
	if got := createResponse.Header().Get("Access-Control-Allow-Origin"); got != "chrome-extension://"+extensionID {
		t.Fatalf("browser create CORS origin = %q", got)
	}

	post := httptest.NewRequest(http.MethodPost, "/api/browser-downloads/pending", duplicateTestBody(t, map[string]any{
		"url":              "https://mirror.example/archive.zip",
		"filename":         "archive.zip",
		"size":             100,
		"interfaceIndices": []int{1},
	}))
	post.Header.Set("Origin", "chrome-extension://"+extensionID)
	accepted := httptest.NewRecorder()
	withLocalRequestGuardExtensionCheck(http.HandlerFunc(server.handleBrowserDuplicateHandoff), extensionRegistered).
		ServeHTTP(accepted, post)
	if accepted.Code != http.StatusOK {
		t.Fatalf("handoff resolution status = %d, want %d: %s", accepted.Code, http.StatusOK, accepted.Body.String())
	}
	var notice browserDuplicateNotice
	if err := json.Unmarshal(accepted.Body.Bytes(), &notice); err != nil {
		t.Fatalf("decode duplicate resolution: %v", err)
	}
	if notice.ID != "completed" || notice.Action != "already_completed" || notice.State != "completed" {
		t.Fatalf("duplicate resolution = %+v; want already-completed notice", notice)
	}

	get := httptest.NewRequest(http.MethodGet, "/api/browser-downloads/pending", nil)
	response := httptest.NewRecorder()
	server.handleBrowserDuplicateHandoff(response, get)
	var queued *browserDuplicateNotice
	if err := json.Unmarshal(response.Body.Bytes(), &queued); err != nil {
		t.Fatalf("decode queued notification: %v", err)
	}
	if queued == nil || queued.ID != "completed" || queued.Action != "already_completed" {
		t.Fatalf("queued notification = %+v; want completed duplicate notice", queued)
	}
}

func TestBrowserDuplicateHandoffLeavesAmbiguousFilenameMatchRunning(t *testing.T) {
	manager := &DownloadManager{tasks: map[string]*downloadTask{
		"first": {
			id: "first", name: "archive.zip", target: "https://one.example/archive.zip",
			size: 100, state: "completed", addedAt: time.Now(),
		},
		"second": {
			id: "second", name: "archive.zip", target: "https://two.example/archive.zip",
			size: 100, state: "completed", addedAt: time.Now().Add(time.Second),
		},
	}}
	server := &UIServer{downloads: manager}
	post := httptest.NewRequest(http.MethodPost, "/api/browser-downloads/pending", duplicateTestBody(t, map[string]any{
		"url":              "https://mirror.example/archive.zip",
		"filename":         "archive.zip",
		"size":             100,
		"interfaceIndices": []int{1},
	}))
	response := httptest.NewRecorder()
	server.handleBrowserDuplicateHandoff(response, post)
	if response.Code != http.StatusNotFound {
		t.Fatalf("ambiguous filename match status = %d, want %d: %s", response.Code, http.StatusNotFound, response.Body.String())
	}
}

func TestBrowserDuplicateHandoffReusesActiveMagnetTorrent(t *testing.T) {
	const source = "magnet:?xt=urn:btih:1111111111111111111111111111111111111111"
	downloads := &DownloadManager{tasks: make(map[string]*downloadTask)}
	torrents := &TorrentManager{tasks: map[string]*torrentTask{
		"existing": {
			id: "existing", name: "bundle", source: source,
			state: "downloading", infoHashes: torrentInfoHashesFromSource(source),
		},
	}}
	connectTransferManagers(downloads, torrents)
	server := &UIServer{downloads: downloads}

	post := httptest.NewRequest(http.MethodPost, "/api/browser-downloads/pending", strings.NewReader(
		`{"url":"`+source+`","filename":"bundle","size":0,"interfaceIndices":[1]}`,
	))
	accepted := httptest.NewRecorder()
	server.handleBrowserDuplicateHandoff(accepted, post)
	if accepted.Code != http.StatusOK {
		t.Fatalf("magnet handoff status = %d, want %d: %s", accepted.Code, http.StatusOK, accepted.Body.String())
	}
	var notice browserDuplicateNotice
	if err := json.Unmarshal(accepted.Body.Bytes(), &notice); err != nil {
		t.Fatalf("decode torrent duplicate response: %v", err)
	}
	if notice.Kind != "torrent" || notice.ID != "existing" || notice.Action != "already_active" {
		t.Fatalf("torrent duplicate notice = %+v, want the active existing torrent", notice)
	}
}

func TestDirectTorrentAPIRejectsSameSourceAndDestination(t *testing.T) {
	directory := t.TempDir()
	manager := &TorrentManager{
		outputDir: directory,
		tasks: map[string]*torrentTask{
			"existing": {
				id: "existing", name: "bundle", source: "MAGNET:?tr=udp%3A%2F%2Ftracker.example&xt=urn%3Abtih%3Aabc",
				outputDir: directory, state: "completed", addedAt: time.Now(),
			},
		},
	}
	server := &UIServer{torrents: manager}
	request := httptest.NewRequest(http.MethodPost, "/api/torrents", strings.NewReader(
		`{"source":"magnet:?xt=urn%3Abtih%3Aabc&tr=udp%3A%2F%2Ftracker.example"}`,
	))
	response := httptest.NewRecorder()
	server.handleTorrents(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("same torrent source/destination status = %d, want %d: %s", response.Code, http.StatusConflict, response.Body.String())
	}
}

func TestChangedURLRefreshDoesNotTreatTheTaskAsItsOwnDuplicate(t *testing.T) {
	directory := t.TempDir()
	manager := &DownloadManager{tasks: map[string]*downloadTask{
		"existing": {
			id: "existing", name: "archive.zip", target: "https://example.com/expired",
			final: filepath.Join(directory, "archive.zip"), size: 100, state: "paused",
		},
	}}
	server := &UIServer{downloads: manager}
	request := httptest.NewRequest(http.MethodPost, "/api/downloads/refresh", duplicateTestBody(t, map[string]any{
		"id": "existing", "url": "https://example.com/refreshed",
	}))
	response := httptest.NewRecorder()
	server.handleRefreshDownloadAddress(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("refresh status = %d, want the missing-network response", response.Code)
	}
	if strings.Contains(response.Body.String(), "URL or filename") ||
		!strings.Contains(response.Body.String(), "select at least one active network") {
		t.Fatalf("changed URL was swallowed as a duplicate instead of reaching refresh validation: %s", response.Body.String())
	}
}

func newDuplicatePromptTestServer(t *testing.T) *UIServer {
	t.Helper()
	directory := t.TempDir()
	manager := &DownloadManager{
		outputDir: directory,
		tasks: map[string]*downloadTask{
			"existing": {
				id: "existing", name: "archive.zip", target: "https://example.com/archive.zip",
				final: filepath.Join(directory, "archive.zip"), size: 100,
				state: "completed", addedAt: time.Now(),
			},
		},
	}
	return &UIServer{downloads: manager}
}

func createDuplicatePromptForTest(t *testing.T, server *UIServer) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/browser-downloads/prompt", duplicateTestBody(t, map[string]any{
		"url":              "https://example.com/archive.zip",
		"filename":         "archive.zip",
		"size":             100,
		"interfaceIndices": []int{1},
	}))
	response := httptest.NewRecorder()
	server.handleBrowserDuplicatePrompt(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create prompt status = %d, want %d: %s", response.Code, http.StatusAccepted, response.Body.String())
	}
	var created struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created prompt: %v", err)
	}
	if created.ID == "" || created.Status != "pending" {
		t.Fatalf("created prompt = %+v, want a pending prompt with an ID", created)
	}
	return created.ID
}

func TestBrowserDuplicatePromptClaimAndResolve(t *testing.T) {
	server := newDuplicatePromptTestServer(t)
	id := createDuplicatePromptForTest(t, server)

	claimRequest := httptest.NewRequest(http.MethodGet, "/api/browser-downloads/prompt?claim=1", nil)
	claimResponse := httptest.NewRecorder()
	server.handleBrowserDuplicatePrompt(claimResponse, claimRequest)
	var claimed browserDuplicatePrompt
	if err := json.Unmarshal(claimResponse.Body.Bytes(), &claimed); err != nil {
		t.Fatalf("decode claimed prompt: %v", err)
	}
	if claimed.ID != id || claimed.Status != "claimed" {
		t.Fatalf("claimed prompt = %+v, want %s claimed", claimed, id)
	}
	if len(claimed.Matches) != 1 || claimed.Matches[0].ID != "existing" {
		t.Fatalf("claimed prompt duplicates = %+v, want the existing transfer", claimed.Matches)
	}

	resolveRequest := httptest.NewRequest(http.MethodPost, "/api/browser-downloads/prompt", duplicateTestBody(t, map[string]any{
		"id": id, "action": "resume", "matchId": "existing",
	}))
	resolveResponse := httptest.NewRecorder()
	server.handleBrowserDuplicatePrompt(resolveResponse, resolveRequest)
	if resolveResponse.Code != http.StatusOK {
		t.Fatalf("resolve prompt status = %d, want %d: %s", resolveResponse.Code, http.StatusOK, resolveResponse.Body.String())
	}
	var resolved struct {
		Status     string `json:"status"`
		Action     string `json:"action"`
		TransferID string `json:"transferId"`
	}
	if err := json.Unmarshal(resolveResponse.Body.Bytes(), &resolved); err != nil {
		t.Fatalf("decode resolved prompt: %v", err)
	}
	if resolved.Status != "resolved" || resolved.Action != "open" || resolved.TransferID != "existing" {
		t.Fatalf("resolved prompt = %+v, want the completed transfer to open", resolved)
	}

	pollRequest := httptest.NewRequest(http.MethodGet, "/api/browser-downloads/prompt?id="+id, nil)
	pollResponse := httptest.NewRecorder()
	server.handleBrowserDuplicatePrompt(pollResponse, pollRequest)
	var polled browserDuplicatePrompt
	if err := json.Unmarshal(pollResponse.Body.Bytes(), &polled); err != nil {
		t.Fatalf("decode polled prompt: %v", err)
	}
	if polled.Status != "resolved" || polled.ResolvedID != "existing" {
		t.Fatalf("polled prompt = %+v, want resolved with transfer ID", polled)
	}
}

func TestBrowserDuplicatePromptExpiresWithoutNativeUI(t *testing.T) {
	server := newDuplicatePromptTestServer(t)
	id := createDuplicatePromptForTest(t, server)

	server.expireBrowserDuplicatePrompts()

	request := httptest.NewRequest(http.MethodGet, "/api/browser-downloads/prompt?id="+id, nil)
	response := httptest.NewRecorder()
	server.handleBrowserDuplicatePrompt(response, request)
	var prompt browserDuplicatePrompt
	if err := json.Unmarshal(response.Body.Bytes(), &prompt); err != nil {
		t.Fatalf("decode expired prompt: %v", err)
	}
	if prompt.Status != "expired" {
		t.Fatalf("prompt status = %q, want expired", prompt.Status)
	}
}
