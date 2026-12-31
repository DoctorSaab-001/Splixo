package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DoctorSaab-001/splixo/pkg/profiles"
)

func TestConfigStorePersistence(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "splixo_cfg_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(tempDir); err != nil {
			t.Errorf("failed to remove temp dir: %v", err)
		}
	})

	cfgPath := filepath.Join(tempDir, "user_config.json")
	cs := NewConfigStore(cfgPath)

	// 1. Set nickname
	cs.SetNickname("CyberSniper#9999")
	if cs.Get().Nickname != "CyberSniper#9999" {
		t.Fatalf("expected nickname CyberSniper#9999, got %s", cs.Get().Nickname)
	}

	// 2. Add custom game
	customGame := profiles.GameDefinition{
		ID:           "testgame",
		Name:         "Test Shooter",
		Category:     "FPS",
		ProcessNames: []string{"testshooter.exe"},
		Regions: []profiles.GameRegion{
			{ID: "asia", Name: "Asia-Pacific", CIDRs: []string{"1.1.1.0/24"}},
		},
	}
	cs.AddCustomGame(customGame)
	if len(cs.Get().CustomGames) != 1 || cs.Get().CustomGames[0].ID != "testgame" {
		t.Fatalf("expected 1 custom game with id testgame, got %+v", cs.Get().CustomGames)
	}

	// 3. Update Tweaks
	cs.SetTweaks(map[string]bool{
		"tcpNoDelay":   false,
		"disableNagle": true,
	})
	if cs.Get().Tweaks["tcpNoDelay"] != false || cs.Get().Tweaks["disableNagle"] != true {
		t.Fatalf("tweaks were not properly updated: %+v", cs.Get().Tweaks)
	}

	// 4. Create a second instance pointing to the same path to verify reload
	cs2 := NewConfigStore(cfgPath)
	cfg2 := cs2.Get()
	if cfg2.Nickname != "CyberSniper#9999" {
		t.Fatalf("expected reloaded nickname CyberSniper#9999, got %s", cfg2.Nickname)
	}
	if len(cfg2.CustomGames) != 1 || cfg2.CustomGames[0].Name != "Test Shooter" {
		t.Fatalf("expected reloaded custom game Test Shooter, got %+v", cfg2.CustomGames)
	}
}

func TestConfigStoreUsesSplixoAppDataPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("APPDATA-based config path is Windows-specific")
	}
	appData := t.TempDir()
	t.Setenv("APPDATA", appData)

	store := NewConfigStore("")
	want := filepath.Join(appData, "Splixo", "user_config.json")
	if store.filePath != want {
		t.Fatalf("config path = %q, want %q", store.filePath, want)
	}
}

func TestConfigStorePersistsAndCopiesAdapterRateCaps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_config.json")
	store := NewConfigStore(path)
	if err := store.SetAdapterRateCap(7, 125_000); err != nil {
		t.Fatal(err)
	}

	got := store.Get()
	if got.AdapterRateCaps[7] != 125_000 {
		t.Fatalf("adapter cap = %d, want 125000", got.AdapterRateCaps[7])
	}
	got.AdapterRateCaps[7] = 1
	if store.Get().AdapterRateCaps[7] != 125_000 {
		t.Fatal("returned config must not expose the store's rate cap map")
	}
	if reloaded := NewConfigStore(path).Get().AdapterRateCaps[7]; reloaded != 125_000 {
		t.Fatalf("persisted adapter cap = %d, want 125000", reloaded)
	}
	if err := store.SetAdapterRateCap(7, 0); err != nil {
		t.Fatal(err)
	}
	if _, exists := NewConfigStore(path).Get().AdapterRateCaps[7]; exists {
		t.Fatal("zero rate must remove the persisted adapter cap")
	}
}

func TestConfigStoreLoadsLegacyRelayFieldsAndPreservesOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_config.json")
	downloadDir := filepath.Join(t.TempDir(), "downloads")
	legacy := map[string]any{
		"nickname":          "Legacy user",
		"lastSelectedGame":  "valorant",
		"lastSelectedRelay": "old-relay",
		"customGames": []profiles.GameDefinition{{
			ID:           "custom-game",
			Name:         "Custom Game",
			Category:     "FPS",
			ProcessNames: []string{"custom.exe"},
			Regions: []profiles.GameRegion{{
				ID:     "test-region",
				Name:   "Test Region",
				CIDRs:  []string{"203.0.113.0/24"},
				Source: "legacy",
			}},
		}},
		"customRelays": []map[string]string{{
			"id": "old-relay", "name": "Old relay", "endpoint": "192.0.2.10:51820",
			"location": "Test", "psk": "legacy-secret",
		}},
		"recentRelays":      []string{"192.0.2.10:51820"},
		"tweaks":            map[string]bool{"tcpNoDelay": false, "disableNagle": true},
		"gameServers":       map[string][]GameServerRecord{"valorant": {{Host: "203.0.113.8", Port: 443, AvgMs: 42, Samples: 3}}},
		"adapterRateCaps":   map[string]uint64{"7": 125000},
		"downloadDirectory": downloadDir,
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	store := NewConfigStore(path)
	got := store.Get()
	if got.Nickname != "Legacy user" || got.LastSelectedGame != "valorant" {
		t.Fatalf("legacy user/game settings not loaded: %+v", got)
	}
	if len(got.CustomGames) != 1 || got.CustomGames[0].ID != "custom-game" {
		t.Fatalf("custom game was not loaded: %+v", got.CustomGames)
	}
	if got.Tweaks["tcpNoDelay"] || !got.Tweaks["disableNagle"] {
		t.Fatalf("tweak settings were not loaded: %+v", got.Tweaks)
	}
	if len(got.GameServers["valorant"]) != 1 || got.GameServers["valorant"][0].AvgMs != 42 {
		t.Fatalf("game-server history was not loaded: %+v", got.GameServers)
	}
	if got.AdapterRateCaps[7] != 125000 || got.DownloadDirectory != downloadDir {
		t.Fatalf("adapter/download settings were not loaded: %+v", got)
	}

	store.SetNickname("Updated user")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]json.RawMessage
	if err := json.Unmarshal(saved, &persisted); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"lastSelectedRelay", "customRelays", "recentRelays"} {
		if _, exists := persisted[removed]; exists {
			t.Errorf("removed relay field %q was written back", removed)
		}
	}
	for _, preserved := range []string{"lastSelectedGame", "customGames", "tweaks", "gameServers", "adapterRateCaps", "downloadDirectory"} {
		if _, exists := persisted[preserved]; !exists {
			t.Errorf("unrelated field %q was lost on save", preserved)
		}
	}
	if !strings.Contains(string(persisted["nickname"]), "Updated user") {
		t.Errorf("nickname update was not persisted: %s", persisted["nickname"])
	}
}

func TestRecordGameServer(t *testing.T) {
	tempDir := t.TempDir()
	cs := NewConfigStore(filepath.Join(tempDir, "user_config.json"))

	// A measurement without a positive RTT is never recorded: failed probes
	// must not fabricate history.
	cs.RecordGameServer("valorant", GameServerRecord{Host: "1.2.3.4", Port: 443, AvgMs: 0})
	if got := cs.GameServersFor("valorant"); len(got) != 0 {
		t.Fatalf("avgMs<=0 must be rejected, got %v", got)
	}

	for i := 0; i < gameServerHistoryCap+2; i++ {
		cs.RecordGameServer("valorant", GameServerRecord{
			Host:    fmt.Sprintf("10.0.0.%d", i),
			Port:    443,
			AvgMs:   float64(20 + i),
			Samples: 2,
		})
	}
	got := cs.GameServersFor("valorant")
	if len(got) != gameServerHistoryCap {
		t.Fatalf("history cap = %d entries, want %d", len(got), gameServerHistoryCap)
	}
	if got[0].Host != "10.0.0.9" {
		t.Fatalf("most recent entry should be first, got %s", got[0].Host)
	}

	// Re-measuring the same host moves it to the front and refreshes the RTT.
	cs.RecordGameServer("valorant", GameServerRecord{Host: "10.0.0.2", Port: 443, AvgMs: 55, Samples: 2})
	got = cs.GameServersFor("valorant")
	if got[0].Host != "10.0.0.2" || got[0].AvgMs != 55 {
		t.Fatalf("upsert failed: %+v", got[0])
	}
	if len(got) != gameServerHistoryCap {
		t.Fatalf("upsert must not grow the list: %d entries", len(got))
	}

	// Other games are unaffected.
	if got := cs.GameServersFor("cs2"); len(got) != 0 {
		t.Fatalf("unrelated game history should be empty, got %v", got)
	}
}
