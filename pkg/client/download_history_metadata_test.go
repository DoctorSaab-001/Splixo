package client

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRestoredHistoryWithoutPartialFileKeepsBytesDownloadedAndErrorReason(t *testing.T) {
	outDir := t.TempDir()
	mgr := NewDownloadManager(outDir)

	id := "cafebabecafebabe"
	finalPath := filepath.Join(outDir, "gone.bin")
	partPath := finalPath + "." + id + ".part"
	// Ensure the partial file is missing so restore takes the history-only path.
	if _, err := os.Stat(partPath); err == nil {
		t.Fatalf("fixture partial file unexpectedly exists: %s", partPath)
	}

	const wantReason = "adapter exhausted: representation changed and new size unknown"
	taskCtx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		id:          id,
		name:        "gone.bin",
		addedAt:     time.Now().Add(-2 * time.Minute),
		state:       "failed",
		size:        10000,
		err:         "Could not complete the download.",
		errorReason: wantReason,
		partPath:    partPath,
		final:       finalPath,
		target:      "https://example.com/gone.bin",
		resumePath:  filepath.Join(mgr.resumeDir, id+".json"),
		ctx:         taskCtx,
		cancel:      cancel,
		chunkSize:   4096,
		completed:   []bool{false, false, false},
		lastSample:  time.Now(),
	}
	task.downloaded.Store(5000)

	if err := task.persistResumeState(); err != nil {
		t.Fatalf("persist failed state: %v", err)
	}
	if data, readErr := os.ReadFile(task.resumePath); readErr == nil {
		t.Logf("RESUME JSON: %s", data)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("close manager: %v", err)
	}

	mgr2 := NewDownloadManager(outDir)
	defer func() { _ = mgr2.Close() }()

	snaps := mgr2.List()
	var found *DownloadSnapshot
	for i := range snaps {
		if snaps[i].ID == id {
			found = &snaps[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("restored history entry %q not found", id)
	}
	if _, statErr := os.Stat(partPath); statErr == nil {
		t.Logf("DEBUG: .part EXISTS at restore time")
	} else {
		t.Logf("DEBUG: .part missing: %v", statErr)
	}
	t.Logf("DEBUG restored: state=%s downloaded=%d bytesDownloaded=%d error=%q errorReason=%q", found.State, found.Downloaded, found.BytesDownloaded, found.Error, found.ErrorReason)
	if found.State != "failed" {
		t.Fatalf("state=%q want failed", found.State)
	}
	if found.BytesDownloaded != 5000 {
		t.Fatalf("bytesDownloaded=%d want 5000", found.BytesDownloaded)
	}
	if found.Downloaded != 5000 {
		t.Fatalf("downloaded=%d want 5000 (bytesDownloaded must be restored when .part is missing)", found.Downloaded)
	}
	if found.ErrorReason != wantReason {
		t.Fatalf("errorReason=%q want %q", found.ErrorReason, wantReason)
	}
	if found.Error != "Could not complete the download." {
		t.Fatalf("error=%q", found.Error)
	}
}
