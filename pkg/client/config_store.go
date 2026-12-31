package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DoctorSaab-001/splixo/pkg/profiles"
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
	InterceptEnabled          bool                          `json:"interceptEnabled,omitempty"`
	InterceptBypassDomains    []string                      `json:"interceptBypassDomains"`
	InterceptRangeMedia       bool                          `json:"interceptRangeMedia,omitempty"`
	InterceptPDF              bool                          `json:"interceptPdf,omitempty"`
}

// InterceptConfig is the persisted Zero-Trace Browser Intercept preference.
type InterceptConfig struct {
	Enabled       bool
	BypassDomains []string
	RangeMedia    bool
	InterceptPDF  bool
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

const (
	browserDuplicateActionDownloadAnyway = "download_anyway"
	browserDuplicateActionCancel         = "cancel"
)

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
		stateDir, err := ensureSplixoStateDir()
		if err != nil {
			// Fallback to legacy resolution.
			appData := os.Getenv("APPDATA")
			if appData == "" {
				home, _ := os.UserHomeDir()
				appData = filepath.Join(home, ".config")
			}
			stateDir = filepath.Join(appData, "Splixo")
		}
		path = resolveConfigPath(stateDir)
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

func resolveConfigPath(stateDir string) string {
	path := filepath.Join(stateDir, "user_config.json")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return filepath.Join(os.TempDir(), "splixo_user_config.json")
	}
	migrateLegacyConfig(path)
	return path
}

func migrateLegacyConfig(targetPath string) {
	if _, err := os.Stat(targetPath); err == nil {
		return
	}
	for _, candidate := range legacyConfigCandidates(targetPath) {
		data, err := os.ReadFile(candidate)
		if err != nil || len(data) == 0 {
			continue
		}
		// Validate JSON before migrating.
		var cfg UserConfig
		if json.Unmarshal(data, &cfg) != nil {
			continue
		}
		if err := atomicWriteFile(targetPath, data, 0600); err != nil {
			log.Printf("[Config] Could not migrate legacy config %q: %v", candidate, err)
			continue
		}
		log.Printf("[Config] Migrated legacy config from %q to %q", candidate, targetPath)
		return
	}
}

func legacyConfigCandidates(targetPath string) []string {
	seen := map[string]struct{}{filepath.Clean(targetPath): {}}
	var out []string
	add := func(path string) {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "" {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}

	// Old APPDATA/Ethify location.
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		add(filepath.Join(appData, "Ethify", "user_config.json"))
		add(filepath.Join(appData, "Splixo", "user_config.json"))
	}
	// Old working-dir locations (repo/dev runs).
	add(filepath.Join("D:", string(os.PathSeparator), "Splixo", "user_config.json"))
	add(filepath.Join("D:", string(os.PathSeparator), "Splixo", "bin", "user_config.json"))
	// LocalAppData variants.
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		add(filepath.Join(local, "Splixo", "user_config.json"))
		add(filepath.Join(local, "Ethify", "user_config.json"))
	}
	// Legacy fallback next to APPDATA root.
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		add(filepath.Join(appData, "user_config.json"))
	}
	return out
}

func (cs *ConfigStore) load() {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	data, err := os.ReadFile(cs.filePath)
	if err != nil {
		return
	}
	_ = json.Unmarshal(data, &cs.config)
	if cs.config.AdapterRateCaps == nil {
		cs.config.AdapterRateCaps = make(map[int]uint64)
	}
	if cs.config.CustomGames == nil {
		cs.config.CustomGames = make([]profiles.GameDefinition, 0)
	}
	if cs.config.Tweaks == nil {
		cs.config.Tweaks = map[string]bool{}
	}
}

// Save writes current config to disk.
func (cs *ConfigStore) Save() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.saveLocked()
}

func (cs *ConfigStore) saveLocked() error {
	data, err := json.MarshalIndent(cs.config, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(cs.filePath, data, 0600)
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
	if config.CustomGames != nil {
		config.CustomGames = append([]profiles.GameDefinition(nil), config.CustomGames...)
	}
	if config.Tweaks != nil {
		tweaks := make(map[string]bool, len(config.Tweaks))
		for k, v := range config.Tweaks {
			tweaks[k] = v
		}
		config.Tweaks = tweaks
	}
	if cs.config.InterceptBypassDomains != nil {
		config.InterceptBypassDomains = append([]string(nil), cs.config.InterceptBypassDomains...)
	}
	return config
}

// InterceptConfig returns the persisted Zero-Trace Browser Intercept settings,
// seeding the bypass list with common banking and authentication hosts when the
// user has not customized it yet.
func (cs *ConfigStore) InterceptConfig() InterceptConfig {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	bypass := cs.config.InterceptBypassDomains
	if bypass == nil {
		bypass = defaultInterceptBypassDomains()
	}
	return InterceptConfig{
		Enabled:       cs.config.InterceptEnabled,
		BypassDomains: append([]string(nil), bypass...),
		RangeMedia:    cs.config.InterceptRangeMedia,
		InterceptPDF:  cs.config.InterceptPDF,
	}
}

// SetInterceptConfig persists the Zero-Trace Browser Intercept settings.
func (cs *ConfigStore) SetInterceptConfig(config InterceptConfig) error {
	var normalized []string
	if config.BypassDomains == nil {
		normalized = defaultInterceptBypassDomains()
	} else {
		normalized = normalizeDomainList(config.BypassDomains)
		if len(normalized) == 0 {
			// An empty bypass list resets to the default banking/auth bypass
			// domains rather than wiping them out.
			normalized = defaultInterceptBypassDomains()
		}
	}
	cs.mu.Lock()
	previous := cs.config
	cs.config.InterceptEnabled = config.Enabled
	cs.config.InterceptBypassDomains = normalized
	cs.config.InterceptRangeMedia = config.RangeMedia
	cs.config.InterceptPDF = config.InterceptPDF
	err := cs.saveLocked()
	if err != nil {
		cs.config = previous
	}
	cs.mu.Unlock()
	if err != nil {
		return fmt.Errorf("save intercept settings: %w", err)
	}
	return nil
}

// SetInterceptEnabled persists only the enabled flag while keeping the bypass
// list and other intercept settings intact.
func (cs *ConfigStore) SetInterceptEnabled(enabled bool) error {
	current := cs.InterceptConfig()
	current.Enabled = enabled
	return cs.SetInterceptConfig(current)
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
	if err := cs.saveLocked(); err != nil {
		cs.config.DownloadDirectory = previous
		cs.mu.Unlock()
		return fmt.Errorf("save download location: %w", err)
	}
	cs.mu.Unlock()
	return nil
}

// SetNickname updates the gamer nickname and persists to disk.
func (cs *ConfigStore) SetNickname(nick string) {
	cs.mu.Lock()
	cs.config.Nickname = nick
	_ = cs.saveLocked()
	cs.mu.Unlock()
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
	_ = cs.saveLocked()
	cs.mu.Unlock()
}

// SetSelections persists the last selected game id.
func (cs *ConfigStore) SetSelections(gameID string) {
	cs.mu.Lock()
	if gameID != "" {
		cs.config.LastSelectedGame = gameID
	}
	_ = cs.saveLocked()
	cs.mu.Unlock()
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
	_ = cs.saveLocked()
	cs.mu.Unlock()
}

// RememberedDuplicateAction returns the persisted browser/manual duplicate choice.
func (cs *ConfigStore) RememberedDuplicateAction() string {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	switch cs.config.RememberedDuplicateAction {
	case browserDuplicateActionDownloadAnyway, browserDuplicateActionCancel:
		return cs.config.RememberedDuplicateAction
	default:
		return ""
	}
}

// SetRememberedDuplicateAction persists or clears the browser/manual duplicate choice.
func (cs *ConfigStore) SetRememberedDuplicateAction(action string) error {
	action = strings.TrimSpace(action)
	switch action {
	case "", browserDuplicateActionDownloadAnyway, browserDuplicateActionCancel:
	default:
		return fmt.Errorf("invalid duplicate action %q", action)
	}
	cs.mu.Lock()
	cs.config.RememberedDuplicateAction = action
	err := cs.saveLocked()
	cs.mu.Unlock()
	if err != nil {
		return fmt.Errorf("save duplicate action preference: %w", err)
	}
	return nil
}

var _ = errors.New // keep errors import if future edits need it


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
	_ = cs.saveLocked()
	cs.mu.Unlock()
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
