package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

func parseBypassDomains(raw json.RawMessage) (*[]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, fmt.Errorf("invalid bypass domains: %w", err)
		}
		values := splitListWords(text)
		if values == nil {
			values = []string{}
		}
		return &values, nil
	}
	if trimmed[0] == '[' {
		var values []string
		if err := json.Unmarshal(trimmed, &values); err != nil {
			return nil, fmt.Errorf("invalid bypass domains: %w", err)
		}
		if values == nil {
			values = []string{}
		}
		return &values, nil
	}
	return nil, fmt.Errorf("bypass domains must be a list or comma-separated string")
}

func (u *UIServer) handleInterceptStatus(w http.ResponseWriter, r *http.Request) {
	if u.intercept == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "browser interception is unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(u.intercept.Status())
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
		var request struct {
			Enabled       *bool           `json:"enabled"`
			BypassDomains json.RawMessage `json:"bypassDomains"`
			RangeMedia    *bool           `json:"rangeMedia"`
			InterceptPDF  *bool           `json:"interceptPdf"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid intercept settings: "+err.Error())
			return
		}
		bypass, err := parseBypassDomains(request.BypassDomains)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if bypass != nil || request.RangeMedia != nil || request.InterceptPDF != nil {
			if _, err := u.intercept.UpdateSettings(bypass, request.RangeMedia, request.InterceptPDF); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if request.Enabled != nil {
			var status InterceptStatus
			if *request.Enabled {
				status, err = u.intercept.Enable()
			} else {
				status, err = u.intercept.Disable()
			}
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(u.intercept.Status())
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (u *UIServer) handleInterceptBypass(w http.ResponseWriter, r *http.Request) {
	if u.intercept == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "browser interception is unavailable")
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
	var request struct {
		BypassDomains json.RawMessage `json:"bypassDomains"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid bypass domains request: "+err.Error())
		return
	}
	bypass, err := parseBypassDomains(request.BypassDomains)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if bypass == nil {
		writeJSONError(w, http.StatusBadRequest, "bypassDomains is required")
		return
	}
	status, err := u.intercept.SetBypassDomains(*bypass)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func (u *UIServer) handleInterceptPAC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	script := "function FindProxyForURL(url, host) { return \"DIRECT\"; }\n"
	if u.intercept != nil {
		script = u.intercept.PACScript()
	}
	w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(script))
}

func (u *UIServer) handleInterceptInstallCA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.intercept == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "browser interception is unavailable")
		return
	}
	status, err := u.intercept.InstallCAAndEnable()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, strings.TrimSpace(err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func (u *UIServer) handleInterceptUninstallCA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.intercept == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "browser interception is unavailable")
		return
	}
	status, err := u.intercept.UninstallCA()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, strings.TrimSpace(err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}
