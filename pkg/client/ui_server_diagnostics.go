package client

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/DoctorSaab-001/splixo/pkg/profiles"
)

// diagnosticsSnapshotVersion is the only snapshot schema this build reads.
const diagnosticsSnapshotVersion = 1

const diagnosticsMaxBodyBytes = 1 << 20 // 1 MiB

// diagnosticsKnownTweaks limits imported tweak keys to flags this client knows.
var diagnosticsKnownTweaks = map[string]bool{
	"tcpNoDelay":    true,
	"disableNagle":  true,
	"mmcssPriority": true,
	"mtuClamping":   true,
	"smartL4Filter": true,
}

type diagnosticsSystem struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname,omitempty"`
	Elevated bool   `json:"elevated"`
}

type diagnosticsConfig struct {
	Nickname         string                        `json:"nickname"`
	LastSelectedGame string                        `json:"lastSelectedGame,omitempty"`
	CustomGames      []profiles.GameDefinition     `json:"customGames"`
	Tweaks           map[string]bool               `json:"tweaks"`
	GameServers      map[string][]GameServerRecord `json:"gameServers,omitempty"`
}

type diagnosticsSnapshot struct {
	SnapshotVersion int               `json:"snapshotVersion"`
	App             string            `json:"app"`
	GeneratedAt     time.Time         `json:"generatedAt"`
	System          diagnosticsSystem `json:"system"`
	Config          diagnosticsConfig `json:"config"`
}

// handleDiagnosticsExport writes a JSON snapshot of system details and settings.
func (u *UIServer) handleDiagnosticsExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	hostname, _ := os.Hostname()
	cfg := UserConfig{}
	if u.configStore != nil {
		cfg = u.configStore.Get()
	}

	snapshot := diagnosticsSnapshot{
		SnapshotVersion: diagnosticsSnapshotVersion,
		App:             "splixo-client",
		GeneratedAt:     time.Now().UTC(),
		System: diagnosticsSystem{
			OS:       runtime.GOOS,
			Arch:     runtime.GOARCH,
			Hostname: hostname,
			Elevated: isProcessElevated(),
		},
		Config: diagnosticsConfig{
			Nickname:         cfg.Nickname,
			LastSelectedGame: cfg.LastSelectedGame,
			CustomGames:      cfg.CustomGames,
			Tweaks:           cfg.Tweaks,
			GameServers:      cfg.GameServers,
		},
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=splixo-diagnostics.json")
	_ = json.NewEncoder(w).Encode(snapshot)
}

type diagnosticsImportResult struct {
	Success  bool     `json:"success"`
	Applied  []string `json:"applied"`
	Warnings []string `json:"warnings,omitempty"`
}

// handleDiagnosticsImport merges a snapshot's supported settings back in.
func (u *UIServer) handleDiagnosticsImport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if u.configStore == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "settings store is unavailable")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, diagnosticsMaxBodyBytes)
	var snap diagnosticsSnapshot
	if err := json.NewDecoder(r.Body).Decode(&snap); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid snapshot JSON: "+err.Error())
		return
	}
	if snap.SnapshotVersion != diagnosticsSnapshotVersion {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported snapshotVersion %d", snap.SnapshotVersion))
		return
	}

	result := diagnosticsImportResult{Success: true}

	if snap.Config.Nickname != "" {
		u.configStore.SetNickname(snap.Config.Nickname)
		result.Applied = append(result.Applied, "nickname")
	}

	if len(snap.Config.Tweaks) > 0 {
		known := map[string]bool{}
		for key, value := range snap.Config.Tweaks {
			if diagnosticsKnownTweaks[key] {
				known[key] = value
			} else {
				result.Warnings = append(result.Warnings, fmt.Sprintf("ignored unknown tweak %q", key))
			}
		}
		if len(known) > 0 {
			u.configStore.SetTweaks(known)
			result.Applied = append(result.Applied, fmt.Sprintf("%d tweak flag(s)", len(known)))
		}
	}

	gamesApplied := 0
	for _, game := range snap.Config.CustomGames {
		if strings.TrimSpace(game.ID) == "" || strings.TrimSpace(game.Name) == "" {
			result.Warnings = append(result.Warnings, "skipped a custom game without id or name")
			continue
		}
		hasCIDR := false
		for _, region := range game.Regions {
			if len(region.CIDRs) > 0 {
				hasCIDR = true
				break
			}
		}
		if !hasCIDR {
			result.Warnings = append(result.Warnings, fmt.Sprintf("skipped custom game %q: no region CIDRs", game.ID))
			continue
		}
		u.configStore.AddCustomGame(game)
		if u.profileMgr != nil {
			_ = u.profileMgr.AddGame(game)
		}
		gamesApplied++
	}
	if gamesApplied > 0 {
		result.Applied = append(result.Applied, fmt.Sprintf("%d custom game(s)", gamesApplied))
	}

	if snap.Config.LastSelectedGame != "" {
		u.configStore.SetSelections(snap.Config.LastSelectedGame)
		result.Applied = append(result.Applied, "last selections")
	}

	// Game-server history carries only measured endpoints (positive avgMs was
	// required when each record was written), so merging is safe.
	serversMerged := 0
	for gameID, records := range snap.Config.GameServers {
		if strings.TrimSpace(gameID) == "" {
			continue
		}
		for _, rec := range records {
			if rec.Host == "" || rec.AvgMs <= 0 {
				continue
			}
			u.configStore.RecordGameServer(gameID, rec)
			serversMerged++
		}
	}
	if serversMerged > 0 {
		result.Applied = append(result.Applied, fmt.Sprintf("%d game-server record(s)", serversMerged))
	}

	_ = json.NewEncoder(w).Encode(result)
}
