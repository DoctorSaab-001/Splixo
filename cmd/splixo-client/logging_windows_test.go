//go:build windows

package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureFileLoggingWritesUnderLocalAppData(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)
	previousWriter := log.Writer()

	if err := configureFileLogging(); err != nil {
		t.Fatal(err)
	}
	logFile, ok := log.Writer().(*os.File)
	if !ok {
		t.Fatal("configured log writer is not a file")
	}
	t.Cleanup(func() {
		_ = logFile.Close()
		log.SetOutput(previousWriter)
	})

	const marker = "Splixo file log test"
	log.Print(marker)
	content, err := os.ReadFile(filepath.Join(localAppData, "Splixo", "logs", "Splixo.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), marker) {
		t.Fatalf("log file does not contain test message: %q", content)
	}
}
