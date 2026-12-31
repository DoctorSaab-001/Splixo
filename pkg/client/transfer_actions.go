package client

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func (m *DownloadManager) Move(id, destination string) (DownloadSnapshot, error) {
	return m.MoveWithConflictPolicy(id, destination, "")
}

func (m *DownloadManager) MoveWithConflictPolicy(id, destination, conflictPolicy string) (DownloadSnapshot, error) {
	if conflictPolicy != "" && conflictPolicy != "number" && conflictPolicy != "replace" {
		return DownloadSnapshot{}, errors.New("unsupported destination conflict policy")
	}
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return DownloadSnapshot{}, errors.New("choose a destination folder")
	}
	destination, err := filepath.Abs(destination)
	if err != nil {
		return DownloadSnapshot{}, fmt.Errorf("resolve destination folder: %w", err)
	}
	if err := os.MkdirAll(destination, 0755); err != nil {
		return DownloadSnapshot{}, fmt.Errorf("create destination folder: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	task := m.tasks[id]
	if task == nil {
		return DownloadSnapshot{}, errors.New("download not found")
	}
	task.mu.Lock()
	previousState := task.state
	if previousState != "paused" && previousState != "failed" && previousState != "completed" {
		task.mu.Unlock()
		return DownloadSnapshot{}, fmt.Errorf("download is %s; pause it before moving", previousState)
	}
	oldFinal, oldPart := task.final, task.partPath
	oldName, oldReplaceTo, oldReplaceID := task.name, task.replaceTo, task.replaceID
	task.mu.Unlock()

	newName := oldName
	newFinal := filepath.Join(destination, newName)
	newPart := newFinal + "." + task.id + ".part"
	source, target := oldPart, newPart
	if previousState == "completed" {
		source, target = oldFinal, newFinal
	}
	if filepath.Clean(target) == filepath.Clean(source) {
		return task.snapshot(), nil
	}

	targetExists, err := transferPathExists(newFinal)
	if err != nil {
		return DownloadSnapshot{}, fmt.Errorf("inspect destination file: %w", err)
	}
	targetOwnerID, targetReserved := m.downloadPathOwnerLocked(newFinal, id)
	partExists, err := transferPathExists(newPart)
	if err != nil {
		return DownloadSnapshot{}, fmt.Errorf("inspect destination partial file: %w", err)
	}

	switch {
	case conflictPolicy == "number" && (targetExists || targetReserved || partExists):
		for suffix := 2; ; suffix++ {
			newName = numberedTransferName(oldName, suffix)
			newFinal = filepath.Join(destination, newName)
			newPart = newFinal + "." + task.id + ".part"
			targetExists, err = transferPathExists(newFinal)
			if err != nil {
				return DownloadSnapshot{}, fmt.Errorf("inspect numbered destination file: %w", err)
			}
			targetOwnerID, targetReserved = m.downloadPathOwnerLocked(newFinal, id)
			partExists, err = transferPathExists(newPart)
			if err != nil {
				return DownloadSnapshot{}, fmt.Errorf("inspect numbered partial file: %w", err)
			}
			if !targetExists && !targetReserved && !partExists {
				break
			}
		}
	case conflictPolicy == "replace" && targetReserved:
		targetOwner := m.tasks[targetOwnerID]
		if targetOwner == nil {
			return DownloadSnapshot{}, errors.New("another download already uses that destination")
		}
		targetOwner.mu.Lock()
		canReplace := targetOwner.state == "completed" &&
			filepath.Clean(targetOwner.final) == filepath.Clean(newFinal)
		targetOwner.mu.Unlock()
		if !canReplace {
			return DownloadSnapshot{}, errors.New("destination is being used by another transfer")
		}
	case targetExists || targetReserved || partExists:
		if conflictPolicy == "replace" && targetExists && !targetReserved {
			info, statErr := os.Lstat(newFinal)
			if statErr != nil {
				return DownloadSnapshot{}, fmt.Errorf("inspect destination file: %w", statErr)
			}
			if !info.Mode().IsRegular() {
				return DownloadSnapshot{}, errors.New("destination is not a regular file")
			}
			if partExists {
				return DownloadSnapshot{}, errors.New("destination partial file already exists")
			}
			break
		}
		return DownloadSnapshot{}, errors.New("destination file already exists")
	}

	moveFinal := newFinal
	replaceTo, replaceID := "", ""
	if conflictPolicy == "replace" && targetExists && previousState != "completed" {
		moveFinal = filepath.Join(destination, ".splixo-"+task.id+".replacement")
		stagingExists, statErr := transferPathExists(moveFinal)
		if statErr != nil {
			return DownloadSnapshot{}, fmt.Errorf("inspect replacement staging file: %w", statErr)
		}
		if stagingExists || m.pathReservedByOtherLocked(moveFinal, id) {
			return DownloadSnapshot{}, errors.New("replacement staging path is already in use")
		}
		newPart = moveFinal + "." + task.id + ".part"
		if partExists, statErr = transferPathExists(newPart); statErr != nil {
			return DownloadSnapshot{}, fmt.Errorf("inspect replacement partial file: %w", statErr)
		} else if partExists {
			return DownloadSnapshot{}, errors.New("replacement partial file already exists")
		}
		replaceTo = newFinal
		replaceID = targetOwnerID
	}
	movePath := moveFinal
	if previousState != "completed" {
		movePath = newPart
	}

	task.mu.Lock()
	task.state = "moving"
	task.mu.Unlock()

	if previousState == "completed" && conflictPolicy == "replace" && targetExists {
		err = replaceMovedFile(source, moveFinal, task.id)
	} else {
		err = moveFilePath(source, movePath)
	}
	if err != nil {
		task.mu.Lock()
		task.state = previousState
		task.err = err.Error()
		task.mu.Unlock()
		return DownloadSnapshot{}, fmt.Errorf("move download: %w", err)
	}

	task.mu.Lock()
	task.final = moveFinal
	task.partPath = newPart
	task.name = newName
	task.replaceTo = replaceTo
	task.replaceID = replaceID
	task.state = previousState
	task.err = ""
	task.mu.Unlock()
	delete(m.reserved, oldFinal)
	m.reserved[moveFinal] = struct{}{}
	if replaceTo != "" && replaceID == "" {
		m.reserved[replaceTo] = struct{}{}
	}
	var replacedTask *downloadTask
	if previousState == "completed" && conflictPolicy == "replace" && targetOwnerID != "" {
		replacedTask = m.tasks[targetOwnerID]
		delete(m.tasks, targetOwnerID)
		delete(m.reserved, newFinal)
	}
	if previousState == "completed" {
		delete(m.reserved, newFinal)
		m.reserved[newFinal] = struct{}{}
		if replacedTask != nil {
			if removeErr := replacedTask.removeResumeState(); removeErr != nil {
				log.Printf("[Downloads] Replaced destination file, but could not remove its checkpoint: %v", removeErr)
			}
		}
	}
	if previousState != "completed" {
		if err := task.persistResumeState(); err != nil {
			rollbackErr := moveFilePath(movePath, source)
			task.mu.Lock()
			task.state = previousState
			if rollbackErr == nil {
				task.final = oldFinal
				task.partPath = oldPart
				task.name = oldName
				task.replaceTo = oldReplaceTo
				task.replaceID = oldReplaceID
				task.err = err.Error()
			} else {
				task.final = moveFinal
				task.partPath = newPart
				task.name = newName
				task.replaceTo = replaceTo
				task.replaceID = replaceID
				task.err = errors.Join(err, rollbackErr).Error()
			}
			task.mu.Unlock()
			if rollbackErr == nil {
				delete(m.reserved, moveFinal)
				if replaceTo != "" && replaceID == "" {
					delete(m.reserved, replaceTo)
				}
				m.reserved[oldFinal] = struct{}{}
			} else {
				m.reserved[moveFinal] = struct{}{}
			}
			return DownloadSnapshot{}, errors.Join(fmt.Errorf("save moved download location: %w", err), rollbackErr)
		}
	}
	return task.snapshot(), nil
}

func (m *DownloadManager) downloadPathOwnerLocked(path, excludeID string) (string, bool) {
	cleanPath := filepath.Clean(path)
	for id, candidate := range m.tasks {
		if id == excludeID {
			continue
		}
		candidate.mu.Lock()
		ownsPath := filepath.Clean(candidate.final) == cleanPath
		reservesReplacement := candidate.replaceTo != "" && filepath.Clean(candidate.replaceTo) == cleanPath
		candidate.mu.Unlock()
		if ownsPath || reservesReplacement {
			return id, true
		}
	}
	_, reserved := m.reserved[path]
	return "", reserved
}

func (m *DownloadManager) pathReservedByOtherLocked(path, excludeID string) bool {
	_, reserved := m.downloadPathOwnerLocked(path, excludeID)
	return reserved
}

func transferPathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func numberedTransferName(filename string, suffix int) string {
	extension := filepath.Ext(filename)
	if extension == filename {
		extension = ""
	}
	base := strings.TrimSuffix(filename, extension)
	return fmt.Sprintf("%s(%d)%s", base, suffix, extension)
}

func replaceMovedFile(source, destination, id string) error {
	info, err := os.Lstat(destination)
	if errors.Is(err, os.ErrNotExist) {
		return moveFilePath(source, destination)
	}
	if err != nil {
		return fmt.Errorf("inspect existing destination file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("destination is not a regular file")
	}
	backup := destination + ".splixo-" + id + ".move-backup"
	if exists, err := transferPathExists(backup); err != nil {
		return fmt.Errorf("inspect destination backup path: %w", err)
	} else if exists {
		return errors.New("destination backup path already exists")
	}
	if err := os.Rename(destination, backup); err != nil {
		return fmt.Errorf("preserve existing destination file: %w", err)
	}
	if err := moveFilePath(source, destination); err != nil {
		if restoreErr := os.Rename(backup, destination); restoreErr != nil {
			return errors.Join(fmt.Errorf("install moved file: %w", err), fmt.Errorf("restore existing destination file: %w", restoreErr))
		}
		return fmt.Errorf("install moved file: %w", err)
	}
	if err := os.Remove(backup); err != nil {
		log.Printf("[Downloads] Replaced destination file, but could not remove backup %q: %v", backup, err)
	}
	return nil
}

func (m *DownloadManager) Open(id string) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("download not found")
	}
	task.mu.Lock()
	if task.state != "completed" {
		state := task.state
		task.mu.Unlock()
		return fmt.Errorf("download is %s and is not ready to open", state)
	}
	path := task.final
	task.mu.Unlock()
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("inspect downloaded file: %w", err)
	}
	return openTransferPath(path, false)
}

func (m *DownloadManager) OpenFolder(id string) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("download not found")
	}
	final := task.final
	task.mu.Unlock()
	if _, err := os.Stat(final); err == nil {
		return openTransferPath(final, true)
	}
	folder := filepath.Dir(final)
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		if err != nil {
			return fmt.Errorf("inspect download folder: %w", err)
		}
		return errors.New("download folder does not exist")
	}
	return openTransferPath(folder, false)
}

func (m *TorrentManager) Move(id, destination string) (TorrentSnapshot, error) {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return TorrentSnapshot{}, errors.New("choose a destination folder")
	}
	destination, err := filepath.Abs(destination)
	if err != nil {
		return TorrentSnapshot{}, fmt.Errorf("resolve destination folder: %w", err)
	}
	if err := os.MkdirAll(destination, 0755); err != nil {
		return TorrentSnapshot{}, fmt.Errorf("create destination folder: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	task := m.tasks[id]
	if task == nil {
		return TorrentSnapshot{}, errors.New("torrent not found")
	}
	task.mu.Lock()
	previousState := task.state
	if previousState != "paused" && previousState != "failed" && previousState != "completed" && previousState != "cancelled" {
		task.mu.Unlock()
		return TorrentSnapshot{}, fmt.Errorf("torrent is %s; pause it before moving", previousState)
	}
	oldDir := task.outputDir
	oldDataPath, err := torrentDataPath(oldDir, task.name)
	if err != nil {
		task.mu.Unlock()
		return TorrentSnapshot{}, err
	}
	newDataPath, err := torrentDataPath(destination, task.name)
	if err != nil {
		task.mu.Unlock()
		return TorrentSnapshot{}, err
	}
	if filepath.Clean(oldDataPath) == filepath.Clean(newDataPath) {
		task.mu.Unlock()
		return task.snapshot(), nil
	}
	task.state = "moving"
	task.mu.Unlock()

	var moveErr error
	if info, statErr := os.Lstat(oldDataPath); statErr == nil {
		if info.IsDir() {
			moveErr = moveDirectoryPath(oldDataPath, newDataPath)
		} else if info.Mode().IsRegular() {
			moveErr = moveFilePath(oldDataPath, newDataPath)
		} else {
			moveErr = errors.New("torrent data path is not a regular file or folder")
		}
	} else if errors.Is(statErr, os.ErrNotExist) {
		if _, targetErr := os.Lstat(newDataPath); targetErr == nil {
			moveErr = errors.New("destination already contains a torrent with this name")
		} else if !errors.Is(targetErr, os.ErrNotExist) {
			moveErr = fmt.Errorf("inspect destination torrent folder: %w", targetErr)
		}
	} else {
		moveErr = fmt.Errorf("inspect torrent data folder: %w", statErr)
	}
	if moveErr != nil {
		task.mu.Lock()
		task.state = previousState
		task.err = moveErr.Error()
		task.mu.Unlock()
		return TorrentSnapshot{}, fmt.Errorf("move torrent data: %w", moveErr)
	}

	task.mu.Lock()
	task.outputDir = destination
	task.state = previousState
	task.err = ""
	task.mu.Unlock()
	if previousState != "completed" && previousState != "cancelled" {
		if err := task.persistRecord(); err != nil {
			var rollbackErr error
			if info, statErr := os.Lstat(newDataPath); statErr == nil {
				if info.IsDir() {
					rollbackErr = moveDirectoryPath(newDataPath, oldDataPath)
				} else if info.Mode().IsRegular() {
					rollbackErr = moveFilePath(newDataPath, oldDataPath)
				}
			}
			task.mu.Lock()
			task.state = previousState
			if rollbackErr == nil {
				task.outputDir = oldDir
				task.err = err.Error()
			} else {
				task.outputDir = destination
				task.err = errors.Join(err, rollbackErr).Error()
			}
			task.mu.Unlock()
			return TorrentSnapshot{}, errors.Join(fmt.Errorf("save moved torrent location: %w", err), rollbackErr)
		}
	}
	return task.snapshot(), nil
}

func (m *TorrentManager) Open(id string) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("torrent not found")
	}
	task.mu.Lock()
	path, pathErr := torrentDataPath(task.outputDir, task.name)
	task.mu.Unlock()
	if pathErr != nil {
		return pathErr
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect torrent data: %w", err)
	}
	if !info.IsDir() {
		return openTransferPath(path, false)
	}
	var firstFile string
	err = filepath.WalkDir(path, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		fileInfo, err := entry.Info()
		if err != nil {
			return err
		}
		if fileInfo.Mode().IsRegular() {
			firstFile = current
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("find a downloaded torrent file: %w", err)
	}
	if firstFile == "" {
		return errors.New("torrent has no downloaded files to open")
	}
	return openTransferPath(firstFile, false)
}

func (m *TorrentManager) OpenFolder(id string) error {
	m.mu.RLock()
	task := m.tasks[id]
	m.mu.RUnlock()
	if task == nil {
		return errors.New("torrent not found")
	}
	task.mu.Lock()
	path, pathErr := torrentDataPath(task.outputDir, task.name)
	task.mu.Unlock()
	if pathErr != nil {
		return pathErr
	}
	if _, err := os.Stat(path); err == nil {
		return openTransferPath(path, true)
	}
	parent := filepath.Dir(path)
	if info, err := os.Stat(parent); err != nil || !info.IsDir() {
		if err != nil {
			return fmt.Errorf("inspect torrent data folder: %w", err)
		}
		return errors.New("torrent data folder does not exist")
	}
	return openTransferPath(parent, false)
}

func selectTransferDirectory() (string, error) {
	return chooseTransferDirectory()
}

func torrentDataPath(outputDir, name string) (string, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name ||
		sanitizeDownloadFilename(name) != name {
		return "", errors.New("torrent name is not a safe file or folder name")
	}
	return filepath.Join(outputDir, name), nil
}
