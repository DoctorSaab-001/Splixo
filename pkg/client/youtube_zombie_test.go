package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestYouTubeProgressCombinesMergedStreams(t *testing.T) {
	job := &YouTubeJob{}
	applyYouTubeProgress(job, 100<<20, 2004576128, 0, "00:30")
	if job.Size != 2004576128 {
		t.Fatalf("video size = %d, want %d", job.Size, 2004576128)
	}
	applyYouTubeProgress(job, 50<<20, 679073199, 0, "00:12")
	wantSize := int64(2004576128 + 679073199)
	if job.Size != wantSize {
		t.Fatalf("merged size = %d, want %d", job.Size, wantSize)
	}
	if job.Downloaded != (100<<20)+(50<<20) {
		t.Fatalf("downloaded = %d, want %d", job.Downloaded, (100<<20)+(50<<20))
	}
	if job.ETA != "00:12" {
		t.Fatalf("eta = %q, want 00:12", job.ETA)
	}
}

func TestLoadHistoryReconcilesZombieDownloading(t *testing.T) {
	manager := NewYouTubeManager(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(manager.historyFilePath()), 0o755); err != nil {
		t.Fatalf("create history dir: %v", err)
	}
	payload := `[{"id":"ytABC","url":"https://www.youtube.com/watch?v=abcdefghijk","state":"downloading","bytesDownloaded":12345,"size":67890,"createdAt":"2027-01-02T00:00:00Z","updatedAt":"2027-01-02T00:00:00Z"}]`
	if err := os.WriteFile(manager.historyFilePath(), []byte(payload), 0o644); err != nil {
		t.Fatalf("write history: %v", err)
	}
	manager.loadHistory()
	entries := manager.History()
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	entry := entries[0]
	if entry.State != "failed" {
		t.Errorf("state = %q, want failed", entry.State)
	}
	if entry.ErrorReason != "backend-restarted" {
		t.Errorf("errorReason = %q, want backend-restarted", entry.ErrorReason)
	}
	if entry.BytesDownloaded != 12345 {
		t.Errorf("bytesDownloaded = %d, want 12345", entry.BytesDownloaded)
	}
}
