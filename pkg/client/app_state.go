package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func splixoStateDir() string {
	if configDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(configDir) != "" {
		return filepath.Join(configDir, "Splixo")
	}
	home, err := os.UserHomeDir()
	if err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".splixo")
	}
	return filepath.Join(os.TempDir(), "Splixo")
}

func ensureSplixoStateDir() (string, error) {
	dir := splixoStateDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("create Splixo state directory: %w", err)
	}
	return dir, nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	guardFilesystemPath(path)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}
	file, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tempPath := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tempPath)
		}
	}()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace %q: %w", path, err)
	}
	cleanup = false
	// Best-effort directory sync for durability on crash/power loss.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	_ = os.Chmod(path, perm)
	return nil
}
