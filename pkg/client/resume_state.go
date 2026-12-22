package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func resumeStateDirectory(outputDir string) string {
	stateDir, err := ensureSplixoStateDir()
	if err != nil {
		// Fallback to old behavior.
		if filepath.Clean(outputDir) != filepath.Clean(defaultDownloadDirectory()) {
			return filepath.Join(outputDir, ".splixo-resume")
		}
		configDir, cfgErr := os.UserConfigDir()
		if cfgErr != nil {
			return filepath.Join(outputDir, ".splixo-resume")
		}
		stateDir = filepath.Join(configDir, "Splixo")
	}
	// In test mode, namespace by outputDir to keep tests isolated while still
	// exercising the fixed-dir code path shape. Production uses one fixed dir.
	if filesystemPathGuard != nil {
		// Keep a stable per-outputDir location under the isolated test state dir.
		clean := filepath.Clean(outputDir)
		h := fmt.Sprintf("%x", sha1Sum(clean))
		stateDir = filepath.Join(stateDir, "test-output", h)
	}
	_ = os.MkdirAll(stateDir, 0700)
	migrateLegacyResumeState(stateDir)
	return filepath.Join(stateDir, "resume")
}

func sha1Sum(s string) []byte {
	// small local helper to avoid extra imports in this file; use crypto/sha1 via simple sum.
	// Implemented inline to keep deps minimal.
	// FNV-1a 64bit is enough for test namespacing.
	var h uint64 = 1469598103934665603
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(h)
		h >>= 8
	}
	return b
}

func migrateLegacyResumeState(stateDir string) {
	targetRoot := filepath.Join(stateDir, "resume")
	// Only migrate when target has no resume data yet.
	if hasResumeData(targetRoot) {
		return
	}
	for _, candidate := range legacyResumeCandidates() {
		if !hasResumeData(candidate) {
			continue
		}
		if err := copyResumeTree(candidate, targetRoot); err != nil {
			log.Printf("[Resume] Could not migrate legacy resume state %q: %v", candidate, err)
			continue
		}
		log.Printf("[Resume] Migrated legacy resume state from %q to %q", candidate, targetRoot)
		return
	}
}

func hasResumeData(root string) bool {
	for _, sub := range []string{"downloads", "torrents"} {
		entries, err := os.ReadDir(filepath.Join(root, sub))
		if err == nil && len(entries) > 0 {
			return true
		}
	}
	// also accept flat json files in root
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() {
			return true
		}
	}
	return false
}

func legacyResumeCandidates() []string {
	seen := map[string]struct{}{}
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
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		add(filepath.Join(appData, "Splixo", "resume"))
		add(filepath.Join(appData, "Ethify", "resume"))
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		add(filepath.Join(local, "Splixo", "resume"))
		add(filepath.Join(local, "Ethify", "resume"))
	}
	add(filepath.Join("D:", string(os.PathSeparator), "Splixo", ".splixo-resume"))
	add(filepath.Join("D:", string(os.PathSeparator), "Splixo", "bin", ".splixo-resume"))
	// Legacy: per-download-dir resume folders.
	add(filepath.Join(defaultDownloadDirectory(), ".splixo-resume"))
	return out
}

func copyResumeTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return atomicWriteFile(target, data, 0600)
	})
}

func writeResumeState(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode resume data: %w", err)
	}
	return writeResumeBytes(path, data)
}

func writeResumeBytes(path string, data []byte) error {
	return atomicWriteFile(path, data, 0600)
}

func readResumeState(path string, value any) error {
	guardFilesystemPath(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read resume data: %w", err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("decode resume data: %w", err)
	}
	return nil
}

func removeResumeFile(path string) error {
	guardFilesystemPath(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove resume data: %w", err)
	}
	return nil
}

// legacy no-op reference
var _ = strings.TrimSpace
