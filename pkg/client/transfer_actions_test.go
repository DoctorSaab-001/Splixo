package client

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestDownloadManagerMovePreservesPartialResumeData(t *testing.T) {
	root := t.TempDir()
	manager := NewDownloadManager(root)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})

	id := "0123456789abcdef"
	name := "movie.bin"
	oldPath := filepath.Join(root, name)
	partPath := oldPath + "." + id + ".part"
	if err := os.WriteFile(partPath, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	task := &downloadTask{
		id:         id,
		name:       name,
		state:      "paused",
		size:       7,
		partPath:   partPath,
		final:      oldPath,
		target:     "https://example.test/movie.bin",
		resumePath: filepath.Join(manager.resumeDir, id+".json"),
		chunkSize:  7,
		completed:  []bool{true},
	}
	if err := task.persistResumeState(); err != nil {
		t.Fatal(err)
	}
	manager.tasks[id] = task
	manager.reserved[oldPath] = struct{}{}

	destination := filepath.Join(root, "moved")
	snapshot, err := manager.Move(id, destination)
	if err != nil {
		t.Fatalf("move paused download: %v", err)
	}
	expectedPath := filepath.Join(destination, name)
	if snapshot.Location != expectedPath {
		t.Fatalf("location = %q, want %q", snapshot.Location, expectedPath)
	}
	if _, err := os.Stat(expectedPath + "." + id + ".part"); err != nil {
		t.Fatalf("moved partial file is missing: %v", err)
	}
	var record downloadResumeRecord
	if err := readResumeState(task.resumePath, &record); err != nil {
		t.Fatalf("read moved resume record: %v", err)
	}
	if record.TargetPath != expectedPath {
		t.Fatalf("saved target path = %q, want %q", record.TargetPath, expectedPath)
	}

	restarted := NewDownloadManager(root)
	t.Cleanup(func() {
		if err := restarted.Close(); err != nil {
			t.Errorf("close restarted download manager: %v", err)
		}
	})
	restored, ok := restarted.tasks[id]
	if !ok {
		t.Fatal("moved paused download was not restored")
	}
	if got := restored.snapshot().Location; got != expectedPath {
		t.Fatalf("restored location = %q, want %q", got, expectedPath)
	}
}

func TestDownloadManagerMoveNumbersExistingDestination(t *testing.T) {
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	destination := filepath.Join(root, "destination")
	for _, directory := range []string{sourceDir, destination} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		filepath.Join(sourceDir, "SFX 1.8.34.7z"):      "moving file",
		filepath.Join(destination, "SFX 1.8.34.7z"):    "existing file",
		filepath.Join(destination, "SFX 1.8.34(2).7z"): "older numbered file",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manager := NewDownloadManager(root)
	t.Cleanup(func() { _ = manager.Close() })
	id := "number-move-test"
	source := filepath.Join(sourceDir, "SFX 1.8.34.7z")
	task := &downloadTask{id: id, name: filepath.Base(source), state: "completed", final: source}
	manager.tasks[id] = task
	manager.reserved[source] = struct{}{}

	snapshot, err := manager.MoveWithConflictPolicy(id, destination, "number")
	if err != nil {
		t.Fatalf("move with numbered conflict policy: %v", err)
	}
	want := filepath.Join(destination, "SFX 1.8.34(3).7z")
	if snapshot.Name != filepath.Base(want) || snapshot.Location != want {
		t.Fatalf("numbered destination = %q (%q), want %q", snapshot.Name, snapshot.Location, want)
	}
	for path, wantContent := range map[string]string{
		filepath.Join(destination, "SFX 1.8.34.7z"):    "existing file",
		filepath.Join(destination, "SFX 1.8.34(2).7z"): "older numbered file",
		want: "moving file",
	} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != wantContent {
			t.Errorf("file %q = %q, %v; want %q", path, got, err, wantContent)
		}
	}
}

func TestDownloadManagerMoveReplacesExistingDestination(t *testing.T) {
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	destination := filepath.Join(root, "destination")
	for _, directory := range []string{sourceDir, destination} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(sourceDir, "archive.7z")
	target := filepath.Join(destination, "archive.7z")
	if err := os.WriteFile(source, []byte("new contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old contents"), 0600); err != nil {
		t.Fatal(err)
	}
	manager := NewDownloadManager(root)
	t.Cleanup(func() { _ = manager.Close() })
	id := "replace-move-test"
	manager.tasks[id] = &downloadTask{id: id, name: filepath.Base(source), state: "completed", final: source}
	manager.reserved[source] = struct{}{}

	snapshot, err := manager.MoveWithConflictPolicy(id, destination, "replace")
	if err != nil {
		t.Fatalf("move with replace conflict policy: %v", err)
	}
	if snapshot.Location != target {
		t.Fatalf("replacement location = %q, want %q", snapshot.Location, target)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "new contents" {
		t.Fatalf("replacement contents = %q, %v; want new contents", got, err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source file still exists after move: %v", err)
	}
}

func TestDownloadManagerPartialMoveReplacementPreservesDestinationUntilComplete(t *testing.T) {
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	destination := filepath.Join(root, "destination")
	for _, directory := range []string{sourceDir, destination} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	name := "archive.7z"
	oldID := "1111111111111111"
	newID := "2222222222222222"
	target := filepath.Join(destination, name)
	oldPart := filepath.Join(sourceDir, name+"."+newID+".part")
	if err := os.WriteFile(target, []byte("old complete contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPart, []byte("partial new contents"), 0600); err != nil {
		t.Fatal(err)
	}
	manager := NewDownloadManager(root)
	t.Cleanup(func() { _ = manager.Close() })
	oldTask := &downloadTask{id: oldID, name: name, state: "completed", final: target}
	newTask := &downloadTask{
		id:         newID,
		name:       name,
		state:      "paused",
		size:       int64(len("partial new contents")),
		partPath:   oldPart,
		final:      filepath.Join(sourceDir, name),
		target:     "https://example.test/archive.7z",
		resumePath: filepath.Join(manager.resumeDir, newID+".json"),
		chunkSize:  int64(len("partial new contents")),
		completed:  []bool{false},
	}
	manager.tasks[oldID] = oldTask
	manager.tasks[newID] = newTask
	manager.reserved[target] = struct{}{}
	manager.reserved[newTask.final] = struct{}{}

	snapshot, err := manager.MoveWithConflictPolicy(newID, destination, "replace")
	if err != nil {
		t.Fatalf("move partial download with replacement policy: %v", err)
	}
	if snapshot.Location != target {
		t.Fatalf("displayed replacement location = %q, want %q", snapshot.Location, target)
	}
	oldContents, err := os.ReadFile(target)
	if err != nil || string(oldContents) != "old complete contents" {
		t.Fatalf("destination changed before replacement completed: %q, %v", oldContents, err)
	}
	if _, err := os.Stat(newTask.partPath); err != nil {
		t.Fatalf("moved partial download is missing: %v", err)
	}
	if err := os.WriteFile(newTask.final, []byte("new complete contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := manager.finalizeReplacement(newTask); err != nil {
		t.Fatalf("finalize moved replacement: %v", err)
	}
	newContents, err := os.ReadFile(target)
	if err != nil || string(newContents) != "new complete contents" {
		t.Fatalf("completed replacement contents = %q, %v", newContents, err)
	}
	if _, exists := manager.tasks[oldID]; exists {
		t.Fatal("replaced completed transfer remains in the manager")
	}
}

func TestDownloadManagerDiscardOptionallyDeletesCompletedFile(t *testing.T) {
	for _, deleteFiles := range []bool{false, true} {
		t.Run(map[bool]string{false: "keep completed file", true: "delete completed file"}[deleteFiles], func(t *testing.T) {
			root := t.TempDir()
			manager := NewDownloadManager(root)
			t.Cleanup(func() {
				if err := manager.Close(); err != nil {
					t.Errorf("close download manager: %v", err)
				}
			})

			id := "0123456789abcdef"
			finalPath := filepath.Join(root, "completed.bin")
			partPath := finalPath + "." + id + ".part"
			resumePath := filepath.Join(manager.resumeDir, id+".json")
			for path, content := range map[string]string{
				finalPath: "completed data",
				partPath:  "partial data",
			} {
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			task := &downloadTask{
				id:         id,
				name:       filepath.Base(finalPath),
				state:      "completed",
				final:      finalPath,
				partPath:   partPath,
				resumePath: resumePath,
			}
			manager.reserved[finalPath] = struct{}{}
			if err := writeResumeState(resumePath, map[string]string{"id": id}); err != nil {
				t.Fatal(err)
			}
			manager.tasks[id] = task

			if err := manager.Discard(id, deleteFiles); err != nil {
				t.Fatalf("discard download: %v", err)
			}
			_, err := os.Stat(finalPath)
			if deleteFiles && !os.IsNotExist(err) {
				t.Fatalf("completed file remains after delete request, stat error = %v", err)
			}
			if !deleteFiles && err != nil {
				t.Fatalf("completed file should be preserved, stat error = %v", err)
			}
			for _, path := range []string{partPath, resumePath} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("discarded file %q still exists, stat error = %v", path, err)
				}
			}
		})
	}
}

func TestDownloadManagerDiscardClosesPausedPartialFileBeforeRemoving(t *testing.T) {
	root := t.TempDir()
	manager := NewDownloadManager(root)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close download manager: %v", err)
		}
	})

	id := "0123456789abcdef"
	finalPath := filepath.Join(root, "paused.bin")
	partPath := finalPath + "." + id + ".part"
	resumePath := filepath.Join(manager.resumeDir, id+".json")
	if err := os.WriteFile(partPath, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	partFile, err := os.OpenFile(partPath, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	task := &downloadTask{
		id:         id,
		name:       filepath.Base(finalPath),
		state:      "paused",
		file:       partFile,
		partPath:   partPath,
		final:      finalPath,
		resumePath: resumePath,
	}
	if err := writeResumeState(resumePath, map[string]string{"id": id}); err != nil {
		_ = partFile.Close()
		t.Fatal(err)
	}
	manager.tasks[id] = task
	manager.reserved[finalPath] = struct{}{}

	if err := manager.Discard(id); err != nil {
		t.Fatalf("discard paused download with an open partial file: %v", err)
	}
	if _, err := partFile.Stat(); err == nil {
		t.Fatal("partial file handle remains open after discard")
	}
	for _, path := range []string{partPath, resumePath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("discarded file %q still exists, stat error = %v", path, err)
		}
	}
	if _, ok := manager.tasks[id]; ok {
		t.Fatal("discarded download remains in the manager")
	}
}

func TestTorrentManagerMovePausedDataAndPersistLocation(t *testing.T) {
	root := t.TempDir()
	manager := NewTorrentManager(root)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close torrent manager: %v", err)
		}
	})

	id := "torrent-move-test"
	name := "release"
	oldDataPath := filepath.Join(root, name)
	if err := os.MkdirAll(oldDataPath, 0755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(oldDataPath, "file.bin"), []byte("torrent data"), 0644); err != nil {
		t.Fatal(err)
	}
	task := &torrentTask{
		id:         id,
		name:       name,
		state:      "paused",
		source:     "magnet:?xt=urn:btih:0123456789012345678901234567890123456789",
		outputDir:  root,
		resumePath: filepath.Join(manager.resumeDir, id+".json"),
	}
	manager.tasks[id] = task

	destination := filepath.Join(root, "new-location")
	snapshot, err := manager.Move(id, destination)
	if err != nil {
		t.Fatalf("move paused torrent: %v", err)
	}
	expectedPath := filepath.Join(destination, name)
	if snapshot.Location != expectedPath {
		t.Fatalf("location = %q, want %q", snapshot.Location, expectedPath)
	}
	if _, err := os.Stat(filepath.Join(expectedPath, "file.bin")); err != nil {
		t.Fatalf("moved torrent data is missing: %v", err)
	}
	var record torrentResumeRecord
	if err := readResumeState(task.resumePath, &record); err != nil {
		t.Fatalf("read moved torrent resume record: %v", err)
	}
	if record.OutputDir != destination {
		t.Fatalf("saved output directory = %q, want %q", record.OutputDir, destination)
	}

	restarted := NewTorrentManager(root)
	t.Cleanup(func() {
		if err := restarted.Close(); err != nil {
			t.Errorf("close restarted torrent manager: %v", err)
		}
	})
	restored, ok := restarted.tasks[id]
	if !ok {
		t.Fatal("moved paused torrent was not restored")
	}
	if got := restored.snapshot().Location; got != expectedPath {
		t.Fatalf("restored location = %q, want %q", got, expectedPath)
	}
}

func TestTorrentDataPathRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"../outside", `..\outside`, `C:\outside`, ""} {
		if path, err := torrentDataPath(t.TempDir(), name); err == nil {
			t.Errorf("torrentDataPath(%q) = %q, want an error", name, path)
		}
	}
}

func TestDownloadReplacementKeepsOriginalUntilReplacementIsReady(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "same.bin")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	oldID := "1111111111111111"
	newID := "2222222222222222"
	oldCtx, oldCancel := context.WithCancel(context.Background())
	oldTask := &downloadTask{
		id:      oldID,
		name:    "same.bin",
		state:   "completed",
		final:   target,
		ctx:     oldCtx,
		cancel:  oldCancel,
		addedAt: time.Now(),
	}
	t.Cleanup(oldCancel)
	manager := &DownloadManager{
		tasks:     map[string]*downloadTask{oldID: oldTask},
		reserved:  map[string]struct{}{target: {}},
		outputDir: root,
	}

	staging, replaceTo, err := manager.reserveStartPath(root, "same.bin", newID, oldID)
	if err != nil {
		t.Fatal(err)
	}
	if replaceTo != target {
		t.Fatalf("replacement target = %q, want %q", replaceTo, target)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "original" {
		t.Fatalf("original file changed before replacement completed: %q, %v", got, err)
	}
	if err := os.WriteFile(staging, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	newTask := &downloadTask{id: newID, final: staging, replaceID: oldID, replaceTo: target}
	if err := manager.finalizeReplacement(newTask); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "replacement" {
		t.Fatalf("replacement contents = %q, want replacement", got)
	}
	if _, exists := manager.tasks[oldID]; exists {
		t.Fatal("replaced transfer still exists in the manager")
	}
}

func TestDownloadReplacementRestoresAfterRestart(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "same.bin")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	manager := NewDownloadManager(root)
	oldID := "1111111111111111"
	newID := "2222222222222222"
	oldTask := &downloadTask{id: oldID, name: "same.bin", state: "completed", final: target}
	manager.tasks[oldID] = oldTask
	manager.reserved[target] = struct{}{}
	staging, replaceTo, err := manager.reserveStartPath(root, "same.bin", newID, oldID)
	if err != nil {
		t.Fatal(err)
	}
	partPath := staging + "." + newID + ".part"
	part, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := part.Truncate(100); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		id:         newID,
		name:       "same.bin",
		state:      "paused",
		size:       100,
		file:       part,
		partPath:   partPath,
		final:      staging,
		replaceID:  oldID,
		replaceTo:  replaceTo,
		target:     "https://example.test/same.bin",
		resumePath: filepath.Join(manager.resumeDir, newID+".json"),
		ctx:        ctx,
		cancel:     cancel,
		chunkSize:  100,
		completed:  []bool{false},
	}
	manager.tasks[newID] = task
	if err := task.persistResumeState(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	cancel()

	restarted := NewDownloadManager(root)
	t.Cleanup(func() { _ = restarted.Close() })
	restored, ok := restarted.tasks[newID]
	if !ok {
		t.Fatal("pending replacement was not restored")
	}
	if restored.replaceTo != target || restored.final != staging {
		t.Fatalf("restored replacement paths = %q -> %q, want %q -> %q", restored.final, restored.replaceTo, staging, target)
	}
}

func TestMoveFilePathKeepsSourceWhenCopyCannotStart(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "payload.bin")
	payload := []byte("cross-volume payload must survive a failed copy")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	// destination parent is a regular file, so copy cannot create the destination.
	blockingFile := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(blockingFile, []byte("blocker"), 0600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(blockingFile, "payload.bin")
	if err := moveFilePath(source, destination); err == nil {
		t.Fatal("moveFilePath succeeded with an unwritable destination parent")
	}
	got, err := os.ReadFile(source)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("source after failed move = %q, %v; want %q", got, err, payload)
	}
}

func TestDownloadManagerCrossVolumeMoveUpdatesFinalPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cross-volume D: -> C: move is a Windows-specific check")
	}
	sourceRoot, err := os.MkdirTemp(`D:\`, "splixo-move-src-*")
	if err != nil {
		t.Skipf("D: volume unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sourceRoot) })
	destRoot, err := os.MkdirTemp(`C:\`, "splixo-move-dst-*")
	if err != nil {
		t.Skipf("C: volume unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(destRoot) })

	payload := bytes.Repeat([]byte("cross-volume payload\n"), 4096)
	id := "cross-volume-move"
	name := "volume-test.bin"
	sourcePart := filepath.Join(sourceRoot, name+"."+id+".part")
	if err := os.WriteFile(sourcePart, payload, 0600); err != nil {
		t.Fatal(err)
	}
	manager := NewDownloadManager(sourceRoot)
	t.Cleanup(func() { _ = manager.Close() })
	sourceFinal := filepath.Join(sourceRoot, name)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	task := &downloadTask{
		id:         id,
		name:       name,
		state:      "paused",
		size:       int64(len(payload)),
		partPath:   sourcePart,
		final:      sourceFinal,
		target:     "https://example.test/volume-test.bin",
		resumePath: filepath.Join(manager.resumeDir, id+".json"),
		chunkSize:  int64(len(payload)),
		completed:  []bool{false},
		ctx:        ctx,
		cancel:     cancel,
	}
	manager.tasks[id] = task
	manager.reserved[sourceFinal] = struct{}{}

	snapshot, err := manager.MoveWithConflictPolicy(id, destRoot, "number")
	if err != nil {
		t.Fatalf("cross-volume move D: -> C: failed: %v", err)
	}
	wantFinal := filepath.Join(destRoot, name)
	wantPart := wantFinal + "." + id + ".part"
	if snapshot.Location != wantFinal {
		t.Fatalf("snapshot location = %q, want %q", snapshot.Location, wantFinal)
	}
	got, err := os.ReadFile(wantPart)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("destination part content = %d bytes, %v; want %d bytes", len(got), err, len(payload))
	}
	if _, err := os.Lstat(sourcePart); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source should be removed after verified copy, stat err = %v", err)
	}
	if task.final != wantFinal || task.partPath != wantPart {
		t.Fatalf("task paths = %q / %q, want %q / %q (Open Containing Folder target)", task.final, task.partPath, wantFinal, wantPart)
	}
	if task.state != "paused" {
		t.Fatalf("task state after move = %q, want paused (no auto-resume)", task.state)
	}
}
