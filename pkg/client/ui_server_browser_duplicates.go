package client

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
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
