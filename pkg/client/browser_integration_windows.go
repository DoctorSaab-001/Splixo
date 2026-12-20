//go:build windows

package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func browserNativeMessagingSupported() bool {
	return true
}

func browserNativeHostManifestPath() (string, error) {
	configDir := os.Getenv("LOCALAPPDATA")
	if configDir == "" {
		var err error
		configDir, err = os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("locate per-user configuration directory: %w", err)
		}
	}
	return filepath.Join(configDir, "Splixo", "Native Messaging", browserNativeHostName+".json"), nil
}

func registerBrowserNativeHost(extensionID string) error {
	if !validBrowserExtensionID(extensionID) {
		return errors.New("invalid browser extension ID")
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate Splixo executable: %w", err)
	}
	hostExecutable := browserNativeHostExecutablePath(executable)
	manifest, err := buildBrowserNativeHostManifest(hostExecutable, extensionID)
	if err != nil {
		return err
	}
	manifestPath, err := browserNativeHostManifestPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0700); err != nil {
		return fmt.Errorf("create per-user Native Messaging folder: %w", err)
	}
	if err := os.WriteFile(manifestPath, manifest, 0600); err != nil {
		return fmt.Errorf("write Native Messaging manifest: %w", err)
	}
	for _, path := range browserNativeMessagingRegistryPaths {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("register Native Messaging host at HKCU\\%s: %w", path, err)
		}
		if err := key.SetStringValue("", manifestPath); err != nil {
			_ = key.Close()
			return fmt.Errorf("set Native Messaging manifest at HKCU\\%s: %w", path, err)
		}
		if err := key.Close(); err != nil {
			return fmt.Errorf("close Native Messaging registry key HKCU\\%s: %w", path, err)
		}
	}
	return nil
}

func readBrowserNativeHostRegistration() (string, bool) {
	ids, registered := readBrowserNativeHostExtensionIDs()
	if !registered {
		return "", false
	}
	for _, id := range ids {
		if !isBuiltInBrowserExtensionID(id) {
			return id, true
		}
	}
	return ids[0], true
}

func readBrowserNativeHostExtensionIDs() ([]string, bool) {
	manifestPath, err := browserNativeHostManifestPath()
	if err != nil {
		return nil, false
	}
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, false
	}
	var manifest browserNativeHostManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil || len(manifest.AllowedOrigins) < len(builtInBrowserExtensionIDs) {
		return nil, false
	}
	const originPrefix = "chrome-extension://"
	ids := make([]string, 0, len(manifest.AllowedOrigins))
	seen := make(map[string]struct{}, len(manifest.AllowedOrigins))
	for _, origin := range manifest.AllowedOrigins {
		if len(origin) != len(originPrefix)+32+1 ||
			origin[:len(originPrefix)] != originPrefix ||
			origin[len(origin)-1] != '/' {
			return nil, false
		}
		id := origin[len(originPrefix) : len(origin)-1]
		if !validBrowserExtensionID(id) {
			return nil, false
		}
		if _, exists := seen[id]; exists {
			return nil, false
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for _, id := range builtInBrowserExtensionIDs {
		if _, exists := seen[id]; !exists {
			return nil, false
		}
	}
	for _, path := range browserNativeMessagingRegistryPaths {
		key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		if err != nil {
			return nil, false
		}
		registeredPath, _, err := key.GetStringValue("")
		_ = key.Close()
		if err != nil || !strings.EqualFold(filepath.Clean(registeredPath), filepath.Clean(manifestPath)) {
			return nil, false
		}
	}
	return ids, true
}

func isBuiltInBrowserExtensionID(id string) bool {
	for _, builtInID := range builtInBrowserExtensionIDs {
		if id == builtInID {
			return true
		}
	}
	return false
}
