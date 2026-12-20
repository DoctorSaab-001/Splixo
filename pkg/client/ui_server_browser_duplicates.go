package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type browserDuplicateHandoff struct {
	Kind             string            `json:"kind,omitempty"`
	URL              string            `json:"url"`
	Filename         string            `json:"filename"`
	Size             int64             `json:"size"`
	Headers          map[string]string `json:"headers,omitempty"`
	InterfaceIndices []int             `json:"interfaceIndices"`
}

type browserDuplicateNotice struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Action string `json:"action"`
}

type browserDuplicatePromptRequest struct {
	URL              string            `json:"url"`
	Filename         string            `json:"filename"`
	Size             int64             `json:"size"`
	Headers          map[string]string `json:"headers,omitempty"`
	InterfaceIndices []int             `json:"interfaceIndices"`
}

type browserDuplicatePrompt struct {
	ID               string             `json:"id"`
	URL              string             `json:"url"`
	Filename         string             `json:"filename"`
	Size             int64              `json:"size"`
	Headers          map[string]string  `json:"headers,omitempty"`
	InterfaceIndices []int              `json:"interfaceIndices"`
	Matches          []DownloadSnapshot `json:"duplicates"`
	CreatedAt        time.Time          `json:"createdAt"`
	ExpiresAt        time.Time          `json:"expiresAt"`
	ClaimedAt        time.Time          `json:"claimedAt,omitempty"`
	Status           string             `json:"status"` // pending, claimed, resolved, cancelled, expired
	Action           string             `json:"action,omitempty"`
	ResolvedID       string             `json:"resolvedId,omitempty"`
	Error            string             `json:"error,omitempty"`
}

type browserDuplicatePromptResolution struct {
	ID      string `json:"id"`
	Action  string `json:"action"` // add, overwrite, resume, cancel
	MatchID string `json:"matchId,omitempty"`
}

const (
	browserDuplicatePromptTTL       = 3 * time.Minute
	browserDuplicatePromptClaimWait = 5 * time.Second
)

func (u *UIServer) handleBrowserDuplicateHandoff(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		u.browserDuplicateMu.Lock()
		var next *browserDuplicateNotice
		if len(u.browserDuplicateNotices) > 0 {
			notice := u.browserDuplicateNotices[0]
			next = &notice
			u.browserDuplicateNotices = u.browserDuplicateNotices[1:]
		}
		u.browserDuplicateMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(next)
	case http.MethodPost:
		if u.downloads == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
		var handoff browserDuplicateHandoff
		if err := json.NewDecoder(r.Body).Decode(&handoff); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid browser duplicate request: "+err.Error())
			return
		}
		target, err := url.ParseRequestURI(strings.TrimSpace(handoff.URL))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "browser duplicate URL is invalid")
			return
		}
		target.Scheme = strings.ToLower(target.Scheme)
		if handoff.Kind == "" {
			if target.Scheme == "magnet" ||
				strings.HasSuffix(strings.ToLower(target.Path), ".torrent") ||
				strings.HasSuffix(strings.ToLower(handoff.Filename), ".torrent") {
				handoff.Kind = "torrent"
			} else {
				handoff.Kind = "download"
			}
		}
		validHTTP := (target.Scheme == "http" || target.Scheme == "https") && target.Host != "" && target.User == nil
		validMagnet := target.Scheme == "magnet" && target.Host == "" && target.RawQuery != "" && target.User == nil
		if (handoff.Kind == "download" && !validHTTP) ||
			(handoff.Kind == "torrent" && !validHTTP && !validMagnet) ||
			(handoff.Kind != "download" && handoff.Kind != "torrent") {
			writeJSONError(w, http.StatusBadRequest, "browser duplicate must be a valid HTTP(S) download or torrent source")
			return
		}
		if handoff.Size < 0 {
			writeJSONError(w, http.StatusBadRequest, "browser duplicate size cannot be negative")
			return
		}
		handoff.URL = target.String()
		handoff.Filename = sanitizeDownloadFilename(handoff.Filename)
		if handoff.Filename == "" {
			handoff.Filename = sanitizeDownloadFilename(filepath.Base(target.Path))
		}
		if handoff.Filename == "" {
			handoff.Filename = "download"
		}

		matches := u.downloads.FindDuplicates(handoff.URL, handoff.Filename, "")
		match, ok := selectBrowserDuplicate(matches, handoff.Size)
		if !ok {
			writeJSONError(w, http.StatusNotFound, "no matching transfer is available")
			return
		}
		notice, err := u.resolveBrowserDuplicate(r, handoff, match)
		if err != nil {
			writeJSONError(w, http.StatusConflict, err.Error())
			return
		}
		u.enqueueBrowserDuplicateNotice(notice)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(notice)
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (u *UIServer) handleBrowserDuplicatePrompt(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		u.cleanupBrowserDuplicatePrompts(time.Now())
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id != "" {
			u.browserDuplicatePromptMu.Lock()
			prompt, ok := u.browserDuplicatePromptByIDLocked(id)
			u.browserDuplicatePromptMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(prompt)
			return
		}
		// UI poll/claim: return next pending prompt and mark claimed.
		claim := r.URL.Query().Get("claim") == "1"
		u.browserDuplicatePromptMu.Lock()
		var next *browserDuplicatePrompt
		now := time.Now()
		for i := range u.browserDuplicatePrompts {
			p := &u.browserDuplicatePrompts[i]
			if p.Status != "pending" || now.After(p.ExpiresAt) {
				continue
			}
			// Don't hand the same prompt to multiple UI pollers at once.
			if claim {
				p.Status = "claimed"
				p.ClaimedAt = now
			}
			copyPrompt := *p
			next = &copyPrompt
			break
		}
		u.browserDuplicatePromptMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(next)

	case http.MethodPost:
		if u.downloads == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "download manager is unavailable")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
		raw, err := ioReadAllLimit(r)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid browser duplicate prompt: "+err.Error())
			return
		}
		// Resolution request has id+action.
		var probe struct {
			ID     string `json:"id"`
			Action string `json:"action"`
		}
		_ = json.Unmarshal(raw, &probe)
		if strings.TrimSpace(probe.ID) != "" && strings.TrimSpace(probe.Action) != "" {
			var resolution browserDuplicatePromptResolution
			if err := json.Unmarshal(raw, &resolution); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid browser duplicate resolution: "+err.Error())
				return
			}
			u.handleResolveBrowserDuplicatePrompt(w, r, resolution)
			return
		}

		var req browserDuplicatePromptRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid browser duplicate prompt: "+err.Error())
			return
		}
		prompt, err := u.createBrowserDuplicatePrompt(req)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		// If no native UI claims it shortly, fail open for the browser.
		u.maybeAutoResolveBrowserDuplicatePrompt(r.Context(), prompt.ID)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": prompt.ID, "status": prompt.Status})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func ioReadAllLimit(r *http.Request) ([]byte, error) { return io.ReadAll(r.Body) }

func (u *UIServer) createBrowserDuplicatePrompt(req browserDuplicatePromptRequest) (browserDuplicatePrompt, error) {
	target, err := url.ParseRequestURI(strings.TrimSpace(req.URL))
	if err != nil {
		return browserDuplicatePrompt{}, errors.New("browser duplicate URL is invalid")
	}
	target.Scheme = strings.ToLower(target.Scheme)
	if (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.User != nil {
		return browserDuplicatePrompt{}, errors.New("browser duplicate prompt requires an HTTP(S) URL")
	}
	filename := sanitizeDownloadFilename(req.Filename)
	if filename == "" {
		filename = sanitizeDownloadFilename(filepath.Base(target.Path))
	}
	if filename == "" {
		filename = "download"
	}
	matches := u.downloads.FindDuplicates(target.String(), filename, "")
	if len(matches) == 0 {
		return browserDuplicatePrompt{}, errors.New("no matching transfer is available")
	}
	now := time.Now()
	prompt := browserDuplicatePrompt{
		ID:               randomBrowserPromptID(),
		URL:              target.String(),
		Filename:         filename,
		Size:             req.Size,
		Headers:          req.Headers,
		InterfaceIndices: append([]int(nil), req.InterfaceIndices...),
		Matches:          matches,
		CreatedAt:        now,
		ExpiresAt:        now.Add(browserDuplicatePromptTTL),
		Status:           "pending",
	}

	u.browserDuplicatePromptMu.Lock()
	u.cleanupBrowserDuplicatePromptsLocked(now)
	u.browserDuplicatePrompts = append(u.browserDuplicatePrompts, prompt)
	u.browserDuplicatePromptMu.Unlock()

	// Nudge the desktop UI if present; if not running in service/headless mode this is a no-op.
	if u.openDesktopWindow != nil {
		go u.openDesktopWindow()
	}
	return prompt, nil
}

func randomBrowserPromptID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "dup-" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return "dup-" + hex.EncodeToString(b[:])
}

func (u *UIServer) browserDuplicatePromptByIDLocked(id string) (*browserDuplicatePrompt, bool) {
	for i := range u.browserDuplicatePrompts {
		if u.browserDuplicatePrompts[i].ID == id {
			return &u.browserDuplicatePrompts[i], true
		}
	}
	return nil, false
}

func (u *UIServer) cleanupBrowserDuplicatePrompts(now time.Time) {
	u.browserDuplicatePromptMu.Lock()
	u.cleanupBrowserDuplicatePromptsLocked(now)
	u.browserDuplicatePromptMu.Unlock()
}

func (u *UIServer) cleanupBrowserDuplicatePromptsLocked(now time.Time) {
	kept := u.browserDuplicatePrompts[:0]
	for i := range u.browserDuplicatePrompts {
		p := u.browserDuplicatePrompts[i]
		if (p.Status == "pending" || p.Status == "claimed") && now.After(p.ExpiresAt) {
			p.Status = "expired"
			p.Error = "Duplicate prompt expired before it was handled."
		}
		// Keep resolved/expired briefly so extension polling can observe terminal state.
		if (p.Status == "resolved" || p.Status == "cancelled" || p.Status == "expired") && now.Sub(p.ExpiresAt) > 2*time.Minute {
			continue
		}
		kept = append(kept, p)
	}
	u.browserDuplicatePrompts = kept
}

func (u *UIServer) maybeAutoResolveBrowserDuplicatePrompt(_ context.Context, id string) {
	// Give the native Windows UI a moment to claim and show the dialog.
	// If no UI claims it (headless/service mode), expire so the extension can fall back to the browser.
	go func() {
		time.Sleep(browserDuplicatePromptClaimWait)
		u.browserDuplicatePromptMu.Lock()
		defer u.browserDuplicatePromptMu.Unlock()
		p, ok := u.browserDuplicatePromptByIDLocked(id)
		if !ok || p.Status != "pending" || time.Now().After(p.ExpiresAt) {
			return
		}
		p.Status = "expired"
		p.Error = "No Splixo window was available to show the duplicate prompt."
	}()
}

func (u *UIServer) handleResolveBrowserDuplicatePrompt(w http.ResponseWriter, r *http.Request, resolution browserDuplicatePromptResolution) {
	result, err := u.resolveBrowserDuplicatePrompt(r.Context(), resolution)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (u *UIServer) resolveBrowserDuplicatePrompt(ctx context.Context, resolution browserDuplicatePromptResolution) (map[string]any, error) {
	u.browserDuplicatePromptMu.Lock()
	p, ok := u.browserDuplicatePromptByIDLocked(strings.TrimSpace(resolution.ID))
	if !ok {
		u.browserDuplicatePromptMu.Unlock()
		return nil, errors.New("duplicate prompt not found or expired")
	}
	if p.Status == "resolved" || p.Status == "cancelled" || p.Status == "expired" {
		result := map[string]any{"id": p.ID, "status": p.Status, "action": p.Action, "transferId": p.ResolvedID, "error": p.Error}
		u.browserDuplicatePromptMu.Unlock()
		return result, nil
	}
	// snapshot needed fields
	promptCopy := *p
	u.browserDuplicatePromptMu.Unlock()

	action := strings.TrimSpace(strings.ToLower(resolution.Action))
	if action == "cancel" || action == "dismiss" {
		u.browserDuplicatePromptMu.Lock()
		if cur, ok := u.browserDuplicatePromptByIDLocked(promptCopy.ID); ok {
			cur.Status = "cancelled"
			cur.Action = "cancel"
		}
		u.browserDuplicatePromptMu.Unlock()
		return map[string]any{"id": promptCopy.ID, "status": "cancelled", "action": "cancel"}, nil
	}

	var match *DownloadSnapshot
	for i := range promptCopy.Matches {
		if promptCopy.Matches[i].ID == resolution.MatchID {
			m := promptCopy.Matches[i]
			match = &m
			break
		}
	}
	if match == nil && len(promptCopy.Matches) > 0 {
		m := promptCopy.Matches[0]
		match = &m
	}

	result := map[string]any{"id": promptCopy.ID, "status": "resolved", "action": action}
	var resolveErr error
	var resolvedID string

	switch action {
	case "add":
		if u.downloads == nil {
			resolveErr = errors.New("download manager is unavailable")
			break
		}
		outputDir := ""
		if match != nil {
			outputDir = filepath.Dir(match.Location)
		}
		snap, err := u.downloads.StartWithOptions(ctx, promptCopy.URL, promptCopy.InterfaceIndices, promptCopy.Headers, DownloadStartOptions{
			Filename: promptCopy.Filename, OutputDirectory: outputDir, AllowDuplicate: true,
		})
		if err != nil {
			resolveErr = err
		} else {
			resolvedID = snap.ID
			result["name"] = snap.Name
		}
	case "overwrite":
		if u.downloads == nil || match == nil {
			resolveErr = errors.New("no matching download to overwrite")
			break
		}
		outputDir := filepath.Dir(match.Location)
		snap, err := u.downloads.StartWithOptions(ctx, promptCopy.URL, promptCopy.InterfaceIndices, promptCopy.Headers, DownloadStartOptions{
			Filename: match.Name, OutputDirectory: outputDir, ReplaceID: match.ID,
		})
		if err != nil {
			resolveErr = err
		} else {
			resolvedID = snap.ID
			result["name"] = snap.Name
		}
	case "resume":
		if match == nil {
			resolveErr = errors.New("no matching transfer selected")
			break
		}
		if match.State == "completed" {
			result["action"] = "open"
			result["transferId"] = match.ID
			result["name"] = match.Name
			result["location"] = match.Location
			resolvedID = match.ID
			break
		}
		if match.Kind == "torrent" {
			if u.torrents == nil {
				resolveErr = errors.New("torrent manager is unavailable")
				break
			}
			snap, err := u.torrents.Resume(ctx, match.ID, promptCopy.InterfaceIndices)
			if err != nil {
				resolveErr = err
			} else {
				resolvedID = snap.ID
				result["name"] = snap.Name
			}
			break
		}
		var snap DownloadSnapshot
		var err error
		if normalizedTransferSource(match.Source) != normalizedTransferSource(promptCopy.URL) {
			snap, err = u.downloads.RefreshAddressWithHeaders(ctx, match.ID, promptCopy.URL, promptCopy.InterfaceIndices, promptCopy.Headers)
		} else {
			snap, err = u.downloads.Resume(ctx, match.ID, promptCopy.InterfaceIndices)
		}
		if err != nil {
			resolveErr = err
		} else {
			resolvedID = snap.ID
			result["name"] = snap.Name
		}
	default:
		resolveErr = errors.New("unknown duplicate action")
	}

	u.browserDuplicatePromptMu.Lock()
	if cur, ok := u.browserDuplicatePromptByIDLocked(promptCopy.ID); ok {
		if resolveErr != nil {
			cur.Status = "pending" // allow retry / UI can show error; keep prompt alive
			cur.Error = resolveErr.Error()
		} else {
			cur.Status = "resolved"
			cur.Action = action
			cur.ResolvedID = resolvedID
			cur.Error = ""
		}
	}
	u.browserDuplicatePromptMu.Unlock()
	if resolveErr != nil {
		return nil, resolveErr
	}
	result["transferId"] = resolvedID
	return result, nil
}

func (u *UIServer) expireBrowserDuplicatePrompts() {
	u.browserDuplicatePromptMu.Lock()
	defer u.browserDuplicatePromptMu.Unlock()
	now := time.Now()
	for i := range u.browserDuplicatePrompts {
		p := &u.browserDuplicatePrompts[i]
		if p.Status == "pending" || p.Status == "claimed" {
			p.Status = "expired"
			p.Error = "Splixo is shutting down."
			p.ExpiresAt = now
		}
	}
}

func selectBrowserDuplicate(matches []DownloadSnapshot, incomingSize int64) (DownloadSnapshot, bool) {
	candidates := make([]DownloadSnapshot, 0, len(matches))
	for _, match := range matches {
		if match.MatchReason == transferMatchFilename && incomingSize > 0 && match.Size > 0 && incomingSize != match.Size {
			continue
		}
		candidates = append(candidates, match)
	}
	if len(candidates) == 0 {
		return DownloadSnapshot{}, false
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if browserDuplicateMatchRank(left.MatchReason) != browserDuplicateMatchRank(right.MatchReason) {
			return browserDuplicateMatchRank(left.MatchReason) < browserDuplicateMatchRank(right.MatchReason)
		}
		if browserDuplicateStateRank(left.State) != browserDuplicateStateRank(right.State) {
			return browserDuplicateStateRank(left.State) < browserDuplicateStateRank(right.State)
		}
		return left.AddedAt.After(right.AddedAt)
	})
	if browserDuplicateMatchRank(candidates[0].MatchReason) == 2 {
		for _, candidate := range candidates[1:] {
			if browserDuplicateMatchRank(candidate.MatchReason) == 2 {
				return DownloadSnapshot{}, false
			}
		}
	}
	return candidates[0], true
}

func browserDuplicateMatchRank(reason transferMatchReason) int {
	switch reason {
	case transferMatchExactURL, transferMatchTorrentHash:
		return 0
	case transferMatchSignedURL:
		return 1
	default:
		return 2
	}
}

func browserDuplicateStateRank(state string) int {
	switch state {
	case "downloading", "metadata", "resuming", "verifying", "cancelling":
		return 0
	case "paused", "failed":
		return 1
	case "completed":
		return 2
	default:
		return 3
	}
}

func (u *UIServer) resolveBrowserDuplicate(r *http.Request, handoff browserDuplicateHandoff, match DownloadSnapshot) (browserDuplicateNotice, error) {
	notice := browserDuplicateNotice{
		ID:    match.ID,
		Name:  match.Name,
		Kind:  match.Kind,
		State: match.State,
	}
	if notice.Name == "" {
		notice.Name = handoff.Filename
	}
	switch match.State {
	case "paused", "failed":
		if !match.CanResume {
			return browserDuplicateNotice{}, errors.New("the matching transfer cannot be resumed; the browser download was left running")
		}
		switch match.Kind {
		case "download":
			var resumed DownloadSnapshot
			var err error
			if normalizedTransferSource(match.Source) != normalizedTransferSource(handoff.URL) {
				resumed, err = u.downloads.RefreshAddressWithHeaders(
					r.Context(), match.ID, handoff.URL, handoff.InterfaceIndices, handoff.Headers,
				)
			} else {
				resumed, err = u.downloads.Resume(r.Context(), match.ID, handoff.InterfaceIndices)
			}
			if err != nil {
				if current, active := u.currentDownload(match.ID); active && browserDuplicateStateRank(current.State) == 0 {
					notice.State = current.State
					notice.Action = "already_active"
					return notice, nil
				}
				return browserDuplicateNotice{}, err
			}
			notice.State = resumed.State
			notice.Action = "resumed"
		case "torrent":
			if u.torrents == nil {
				return browserDuplicateNotice{}, errors.New("torrent manager is unavailable; the browser download was left running")
			}
			resumed, err := u.torrents.Resume(r.Context(), match.ID, handoff.InterfaceIndices)
			if err != nil {
				if current, active := u.currentTorrent(match.ID); active && browserDuplicateStateRank(current.State) == 0 {
					notice.State = current.State
					notice.Action = "already_active"
					return notice, nil
				}
				return browserDuplicateNotice{}, err
			}
			notice.State = resumed.State
			notice.Action = "resumed"
		default:
			return browserDuplicateNotice{}, errors.New("the matching transfer type is unsupported")
		}
	case "completed":
		notice.Action = "already_completed"
	case "downloading", "metadata", "resuming", "verifying", "cancelling":
		notice.Action = "already_active"
	default:
		return browserDuplicateNotice{}, errors.New("the matching transfer is not resumable; the browser download was left running")
	}
	return notice, nil
}

func (u *UIServer) currentDownload(id string) (DownloadSnapshot, bool) {
	for _, snapshot := range u.downloads.List() {
		if snapshot.ID == id {
			return snapshot, true
		}
	}
	return DownloadSnapshot{}, false
}

func (u *UIServer) currentTorrent(id string) (TorrentSnapshot, bool) {
	if u.torrents == nil {
		return TorrentSnapshot{}, false
	}
	for _, snapshot := range u.torrents.List() {
		if snapshot.ID == id {
			return snapshot, true
		}
	}
	return TorrentSnapshot{}, false
}

func (u *UIServer) enqueueBrowserDuplicateNotice(notice browserDuplicateNotice) {
	u.browserDuplicateMu.Lock()
	defer u.browserDuplicateMu.Unlock()
	if len(u.browserDuplicateNotices) >= 32 {
		copy(u.browserDuplicateNotices, u.browserDuplicateNotices[1:])
		u.browserDuplicateNotices = u.browserDuplicateNotices[:len(u.browserDuplicateNotices)-1]
	}
	u.browserDuplicateNotices = append(u.browserDuplicateNotices, notice)
}
