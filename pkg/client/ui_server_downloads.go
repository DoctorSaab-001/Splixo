package client

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

func (u *UIServer) handleDownloadNetworks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	networks, err := ListDownloadNetworks()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(networks)
}

func (u *UIServer) handleDownloadLocation(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"directory": u.downloadLocation()})
	case http.MethodPost:
		if u.configStore == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "download settings are unavailable")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
		var request struct {
			Directory string `json:"directory"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid download location request: "+err.Error())
			return
		}
		previous := u.downloadLocation()
		if err := u.configStore.SetDownloadDirectory(request.Directory); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		rollback := func(cause error) {
			_ = u.configStore.SetDownloadDirectory(previous)
			if u.torrents != nil {
				_ = u.torrents.SetOutputDirectory(previous)
			}
			if u.downloads != nil {
				_ = u.downloads.SetOutputDirectory(previous)
			}
			writeJSONError(w, http.StatusInternalServerError, cause.Error())
		}
		if u.torrents != nil {
			if err := u.torrents.SetOutputDirectory(request.Directory); err != nil {
				rollback(err)
				return
			}
		}
		if u.downloads != nil {
			if err := u.downloads.SetOutputDirectory(request.Directory); err != nil {
				rollback(err)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"directory": u.downloadLocation()})
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (u *UIServer) downloadLocation() string {
	if u.configStore != nil {
		if directory := strings.TrimSpace(u.configStore.Get().DownloadDirectory); directory != "" && filepath.IsAbs(directory) {
			return filepath.Clean(directory)
		}
	}
	return defaultDownloadDirectory()
}

func (u *UIServer) handleSystemTraffic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !systemTrafficCountersSupported {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(systemTrafficSnapshot{
			Supported:           false,
			NetworkBindingReady: false,
			Adapters:            []systemAdapterTrafficSample{},
			Processes:           []systemProcessTrafficSample{},
			ProcessTrafficNote:  "Per-app traffic details are available on Windows only.",
		})
		return
	}
	if u.systemTraffic == nil {
		u.systemTraffic = newSystemTrafficMeter()
	}
	snapshot, err := u.systemTraffic.read()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snapshot)
}

func (u *UIServer) handleDownloadProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.downloads == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		URL              string `json:"url"`
		InterfaceIndices []int  `json:"interfaceIndices"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid download probe: "+err.Error())
		return
	}
	probe, err := u.downloads.Probe(r.Context(), request.URL, request.InterfaceIndices)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, userFacingDownloadError(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"size":            probe.size,
		"filename":        probe.filename,
		"supportsRange":   probe.supportsRange,
		"outputDirectory": u.downloadLocation(),
	})
}

func (u *UIServer) handleDownloads(w http.ResponseWriter, r *http.Request) {
	if u.downloads == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(u.downloads.List())
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
		var request struct {
			URL              string            `json:"url"`
			InterfaceIndices []int             `json:"interfaceIndices"`
			Headers          map[string]string `json:"headers,omitempty"`
			DownloadLater    bool              `json:"downloadLater,omitempty"`
			Filename         string            `json:"filename,omitempty"`
			OutputDirectory  string            `json:"outputDirectory,omitempty"`
			ReplaceID        string            `json:"replaceId,omitempty"`
			AllowDuplicate   bool              `json:"allowDuplicate,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid download request: "+err.Error())
			return
		}
		var snapshot DownloadSnapshot
		var err error
		options := DownloadStartOptions{
			Filename:        request.Filename,
			OutputDirectory: request.OutputDirectory,
			ReplaceID:       request.ReplaceID,
			AllowDuplicate:  request.AllowDuplicate,
		}
		if strings.TrimSpace(options.OutputDirectory) == "" {
			options.OutputDirectory = u.downloadLocation()
		}
		// Share the in-flight URL guard with the local intercept proxy so the
		// extension's safety net and a proxy 204 handoff cannot add the same
		// transfer twice while the first one is still probing.
		if u.transferDedup != nil && strings.TrimSpace(request.URL) != "" {
			dedupKey := transferDedupKey(request.URL)
			if !u.transferDedup.Claim(dedupKey) {
				for attempt := 0; attempt < 20; attempt++ {
					matches := u.downloads.FindDuplicates(request.URL, request.Filename, request.ReplaceID)
					if len(matches) > 0 {
						snapshot := matches[0]
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						_ = json.NewEncoder(w).Encode(struct {
							DownloadSnapshot
							Action string `json:"action"`
						}{snapshot, "already_active"})
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
				writeJSONError(w, http.StatusConflict, "Splixo is already capturing this download")
				return
			}
			defer u.transferDedup.Release(dedupKey)
		}
		if request.DownloadLater {
			snapshot, err = u.downloads.StartPausedWithOptions(r.Context(), request.URL, request.InterfaceIndices, request.Headers, options)
		} else {
			snapshot, err = u.downloads.StartWithOptions(r.Context(), request.URL, request.InterfaceIndices, request.Headers, options)
		}
		if err != nil {
			if writeDuplicateTransferConflict(w, err) {
				return
			}
			writeJSONError(w, http.StatusBadRequest, userFacingDownloadError(err))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(snapshot)
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (u *UIServer) handleCancelDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.downloads == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		ID          string `json:"id"`
		DeleteFiles bool   `json:"deleteFiles"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid cancel request: "+err.Error())
		return
	}
	if err := u.downloads.Cancel(request.ID); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

func (u *UIServer) handleResumeDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.downloads == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		ID               string `json:"id"`
		InterfaceIndices []int  `json:"interfaceIndices"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid resume request: "+err.Error())
		return
	}
	snapshot, err := u.downloads.Resume(r.Context(), request.ID, request.InterfaceIndices)
	if err != nil {
		writeJSONError(w, http.StatusConflict, userFacingDownloadError(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snapshot)
}

func (u *UIServer) handleRefreshDownloadAddress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.downloads == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		ID               string            `json:"id"`
		URL              string            `json:"url"`
		InterfaceIndices []int             `json:"interfaceIndices"`
		Headers          map[string]string `json:"headers,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid refreshed address request: "+err.Error())
		return
	}
	var snapshot DownloadSnapshot
	var err error
	if request.Headers != nil {
		snapshot, err = u.downloads.RefreshAddressWithHeaders(r.Context(), request.ID, request.URL, request.InterfaceIndices, request.Headers)
	} else {
		snapshot, err = u.downloads.RefreshAddress(r.Context(), request.ID, request.URL, request.InterfaceIndices)
	}
	if err != nil {
		if writeDuplicateTransferConflict(w, err) {
			return
		}
		writeJSONError(w, http.StatusConflict, userFacingDownloadError(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(snapshot)
}

func (u *UIServer) handleDiscardDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.downloads == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		ID          string `json:"id"`
		DeleteFiles bool   `json:"deleteFiles"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid discard request: "+err.Error())
		return
	}
	if err := u.downloads.Discard(request.ID, request.DeleteFiles); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

func (u *UIServer) handleDownloadAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.downloads == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		ID             string `json:"id"`
		Action         string `json:"action"`
		Destination    string `json:"destination,omitempty"`
		ConflictPolicy string `json:"conflictPolicy,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid download action: "+err.Error())
		return
	}
	var result any = map[string]any{"success": true}
	var err error
	switch request.Action {
	case "open":
		err = u.downloads.Open(request.ID)
	case "open-folder":
		err = u.downloads.OpenFolder(request.ID)
	case "move":
		result, err = u.downloads.MoveWithConflictPolicy(request.ID, request.Destination, request.ConflictPolicy)
	default:
		writeJSONError(w, http.StatusBadRequest, "unsupported download action")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (u *UIServer) handleSelectTransferFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	path, err := selectTransferDirectory()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"path": path})
}
