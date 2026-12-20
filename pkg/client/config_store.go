package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aa13244296-ux/splixo/pkg/profiles"
)

// UserConfig represents the persistent settings and custom entries of the gamer.
type UserConfig struct {
	Nickname                  string                        `json:"nickname"`
	LastSelectedGame          string                        `json:"lastSelectedGame"`
	CustomGames               []profiles.GameDefinition     `json:"customGames"`
	Tweaks                    map[string]bool               `json:"tweaks"`
	GameServers               map[string][]GameServerRecord `json:"gameServers,omitempty"`
	AdapterRateCaps           map[int]uint64                `json:"adapterRateCaps,omitempty"`
	DownloadDirectory         string                        `json:"downloadDirectory,omitempty"`
	RememberedDuplicateAction string                        `json:"rememberedDuplicateAction,omitempty"`
}

// GameServerRecord remembers one measured game-server endpoint (GearUP keeps a
// per-game server history so a returning player sees the endpoints their
// sessions actually used, with the last measured RTT next to them).
type GameServerRecord struct {
	Host     string    `json:"host"`
	Port     int       `json:"port"`
	AvgMs    float64   `json:"avgMs"`
	LossPct  float64   `json:"lossPct"`
	Samples  int       `json:"samples"`
	LastSeen time.Time `json:"lastSeen"`
}

// gameServerHistoryCap bounds the retained endpoints per game.
const gameServerHistoryCap = 8

// ConfigStore manages reading and writing UserConfig to disk atomically.
type ConfigStore struct {
	mu       sync.RWMutex
	filePath string
	config   UserConfig
}

// NewConfigStore creates a new config store. It automatically resolves the AppData directory.
func NewConfigStore(customPath string) *ConfigStore {
	path := customPath
	if path == "" {
		appData := os.Getenv("APPDATA")
		if appData == "" {
			home, _ := os.UserHomeDir()
			appData = filepath.Join(home, ".config")
		}
		guardFilesystemPath(appData)
		path = resolveConfigPath(appData)
	} else {
		guardFilesystemPath(path)
	}

	cs := &ConfigStore{
		filePath: path,
		config: UserConfig{
			Nickname:        "Gamer",
			CustomGames:     make([]profiles.GameDefinition, 0),
			AdapterRateCaps: make(map[int]uint64),
			Tweaks: map[string]bool{
				"tcpNoDelay":    true,
				"disableNagle":  true,
				"mmcssPriority": true,
				"mtuClamping":   true,
				"smartL4Filter": true,
			},
		},
	}
	cs.load()
	return cs
}

func resolveConfigPath(appData string) string {
	dir := filepath.Join(appData, "Splixo")
	path := filepath.Join(dir, "user_config.json")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return filepath.Join(appData, "user_config.json")
	}
	return path
}

func (cs *ConfigStore) load() {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	data, err := os.ReadFile(cs.filePath)
	if err != nil {
		return
	}
	_ = json.Unmarshal(data, &cs.config)
}

// Save writes current config to disk.
func (cs *ConfigStore) Save() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	data, err := json.MarshalIndent(cs.config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cs.filePath, data, 0644)
}

// Get returns a copy of current UserConfig.
func (cs *ConfigStore) Get() UserConfig {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	config := cs.config
	config.AdapterRateCaps = make(map[int]uint64, len(cs.config.AdapterRateCaps))
	for index, limit := range cs.config.AdapterRateCaps {
		config.AdapterRateCaps[index] = limit
	}
	return config
}

// SetAdapterRateCap persists a per-interface byte rate. A zero limit removes
// the cap, and interface indices must be positive.
func (cs *ConfigStore) SetAdapterRateCap(interfaceIndex int, bytesPerSecond uint64) error {
	if interfaceIndex <= 0 {
		return fmt.Errorf("invalid network interface index %d", interfaceIndex)
	}
	cs.mu.Lock()
	if cs.config.AdapterRateCaps == nil {
		cs.config.AdapterRateCaps = make(map[int]uint64)
	}
	if bytesPerSecond == 0 {
		delete(cs.config.AdapterRateCaps, interfaceIndex)
	} else {
		cs.config.AdapterRateCaps[interfaceIndex] = bytesPerSecond
	}
	cs.mu.Unlock()
	return cs.Save()
}

func (cs *ConfigStore) SetDownloadDirectory(directory string) error {
	directory = strings.TrimSpace(directory)
	if directory == "" || !filepath.IsAbs(directory) {
		return fmt.Errorf("download location must be an absolute folder path")
	}
	directory = filepath.Clean(directory)
	if err := os.MkdirAll(directory, 0755); err != nil {
		return fmt.Errorf("create download location: %w", err)
	}

	cs.mu.Lock()
	previous := cs.config.DownloadDirectory
	cs.config.DownloadDirectory = directory
	cs.mu.Unlock()
	if err := cs.Save(); err != nil {
		cs.mu.Lock()
		cs.config.DownloadDirectory = previous
		cs.mu.Unlock()
		return fmt.Errorf("save download location: %w", err)
	}
	return nil
}

// SetNickname updates the gamer nickname and persists to disk.
func (cs *ConfigStore) SetNickname(nick string) {
	cs.mu.Lock()
	cs.config.Nickname = nick
	cs.mu.Unlock()
	_ = cs.Save()
}

// AddCustomGame adds a custom game and persists to disk.
func (cs *ConfigStore) AddCustomGame(game profiles.GameDefinition) {
	cs.mu.Lock()
	// Replace if exists
	found := false
	for i, g := range cs.config.CustomGames {
		if g.ID == game.ID {
			cs.config.CustomGames[i] = game
			found = true
			break
		}
	}
	if !found {
		cs.config.CustomGames = append(cs.config.CustomGames, game)
	}
	cs.mu.Unlock()
	_ = cs.Save()
}

// SetSelections persists the last selected game id.
func (cs *ConfigStore) SetSelections(gameID string) {
	cs.mu.Lock()
	if gameID != "" {
		cs.config.LastSelectedGame = gameID
	}
	cs.mu.Unlock()
	_ = cs.Save()
}

// SetTweaks updates system tweak flags and persists to disk.
func (cs *ConfigStore) SetTweaks(tweaks map[string]bool) {
	cs.mu.Lock()
	if cs.config.Tweaks == nil {
		cs.config.Tweaks = make(map[string]bool)
	}
	for k, v := range tweaks {
		cs.config.Tweaks[k] = v
	}
	cs.mu.Unlock()
	_ = cs.Save()
}

// RememberedDuplicateAction returns the persisted browser/manual duplicate choice.
func (cs *ConfigStore) RememberedDuplicateAction() string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return strings.TrimSpace(cs.config.RememberedDuplicateAction)
}

// SetRememberedDuplicateAction persists the duplicate choice ("" clears it).
func (cs *ConfigStore) SetRememberedDuplicateAction(action string) error {
	action = strings.TrimSpace(action)
	switch action {
	case "", "AddCopy", "Overwrite", "ResumeOrShowComplete":
	default:
		return fmt.Errorf("invalid duplicate action %q", action)
	}
	cs.mu.Lock()
	cs.config.RememberedDuplicateAction = action
	cs.mu.Unlock()
	return cs.Save()
}

// RecordGameServer stores one measured game-server endpoint for a game, most
// recent first, capped per game. Only real measurements belong here: callers
// must pass a positive AvgMs, so a failed probe can never fabricate history.
func (cs *ConfigStore) RecordGameServer(gameID string, rec GameServerRecord) {
	gameID = strings.TrimSpace(gameID)
	rec.Host = strings.TrimSpace(rec.Host)
	if gameID == "" || rec.Host == "" || rec.AvgMs <= 0 {
		return
	}

	cs.mu.Lock()
	if cs.config.GameServers == nil {
		cs.config.GameServers = make(map[string][]GameServerRecord)
	}
	if rec.LastSeen.IsZero() {
		rec.LastSeen = time.Now().UTC()
	}
	if rec.Port <= 0 || rec.Port > 65535 {
		rec.Port = 443
	}
	if rec.Samples <= 0 {
		rec.Samples = 1
	}
	list := make([]GameServerRecord, 0, gameServerHistoryCap)
	list = append(list, rec)
	for _, existing := range cs.config.GameServers[gameID] {
		if strings.EqualFold(existing.Host, rec.Host) && existing.Port == rec.Port {
			continue
		}
		if len(list) >= gameServerHistoryCap {
			break
		}
		list = append(list, existing)
	}
	cs.config.GameServers[gameID] = list
	cs.mu.Unlock()
	_ = cs.Save()
}

// GameServersFor returns a copy of the persisted game-server history for a game.
func (cs *ConfigStore) GameServersFor(gameID string) []GameServerRecord {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	list := cs.config.GameServers[gameID]
	if len(list) == 0 {
		return nil
	}
	out := make([]GameServerRecord, len(list))
	copy(out, list)
	return out
}
