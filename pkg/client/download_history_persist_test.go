package client

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCompletedDownloadHistoryPersistsAcrossWorkingDirectoryAndMissingFile(t *testing.T) {
	wd1 := t.TempDir()
	wd2 := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if err := os.Chdir(wd1); err != nil {
		t.Fatalf("chdir wd1: %v", err)
	}

	outDir := filepath.Join(t.TempDir(), "downloads")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatalf("mkdir outDir: %v", err)
	}

	mgr := NewDownloadManager(outDir)
	id := "deadbeefdeadbeef"
	finalPath := filepath.Join(outDir, "finished.bin")
	// The downloaded file may be missing after restart; history must still load.
	// (Do not create finalPath.)

	taskCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &downloadTask{
		id:         id,
		name:       "finished.bin",
		addedAt:    time.Now().Add(-time.Minute),
		state:      "completed",
		size:       12345,
		err:        "",
		partPath:   finalPath + "." + id + ".part",
		final:      finalPath,
		target:     "https://example.com/finished.bin",
		resumePath: filepath.Join(mgr.resumeDir, id+".json"),
		ctx:        taskCtx,
		cancel:     cancel,
		chunkSize:  1024,
		completed:  []bool{true},
		lastSample: time.Now(),
	}
	task.downloaded.Store(12345)

	mgr.mu.Lock()
	mgr.tasks[id] = task
	mgr.reserved[finalPath] = struct{}{}
	mgr.mu.Unlock()

	if err := task.persistResumeState(); err != nil {
		t.Fatalf("persist completed state: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("close manager: %v", err)
	}

	// Recreate manager from a different working directory.
	if err := os.Chdir(wd2); err != nil {
		t.Fatalf("chdir wd2: %v", err)
	}

	mgr2 := NewDownloadManager(outDir)
	defer func() { _ = mgr2.Close() }()

	snaps := mgr2.List()
	found := false
	for _, s := range snaps {
		if s.ID == id {
			found = true
			if s.State != "completed" {
				t.Fatalf("restored state=%q want completed (err=%q)", s.State, s.Error)
			}
			if s.Name != "finished.bin" {
				t.Fatalf("restored name=%q want finished.bin", s.Name)
			}
			if s.Location != finalPath {
				t.Fatalf("restored location=%q want %q", s.Location, finalPath)
			}
			// File intentionally does not exist.
			if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
				t.Fatalf("expected final file to be missing, stat err=%v", statErr)
			}
			break
		}
	}
	if !found {
		t.Fatalf("completed download history entry not found after restart from different cwd; snaps=%+v", snaps)
	}
}
