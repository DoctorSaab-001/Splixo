package client

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DoctorSaab-001/splixo/pkg/profiles"
)

var isolatedTestRoot string
var realUserDataRoots []string

func TestMain(m *testing.M) {
	realUserDataRoots = currentUserDataRoots()
	root, err := os.MkdirTemp("", "splixo-client-tests-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create isolated test root: %v\n", err)
		os.Exit(1)
	}
	isolatedTestRoot = root
	for name, directory := range map[string]string{
		"APPDATA":         filepath.Join(root, "AppData", "Roaming"),
		"LOCALAPPDATA":    filepath.Join(root, "AppData", "Local"),
		"USERPROFILE":     filepath.Join(root, "Home"),
		"HOME":            filepath.Join(root, "Home"),
		"XDG_CONFIG_HOME": filepath.Join(root, "XDGConfig"),
		"XDG_CACHE_HOME":  filepath.Join(root, "XDGCache"),
		"TEMP":            filepath.Join(root, "Temp"),
		"TMP":             filepath.Join(root, "Temp"),
		"TMPDIR":          filepath.Join(root, "Temp"),
	} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			fmt.Fprintf(os.Stderr, "create isolated %s directory: %v\n", name, err)
			_ = os.RemoveAll(root)
			os.Exit(1)
		}
		if err := os.Setenv(name, directory); err != nil {
			fmt.Fprintf(os.Stderr, "set isolated %s: %v\n", name, err)
			_ = os.RemoveAll(root)
			os.Exit(1)
		}
	}
	filesystemPathGuard = guardTestFilesystemPath
	code := m.Run()
	if err := os.RemoveAll(root); err != nil {
		fmt.Fprintf(os.Stderr, "remove isolated test root %q: %v\n", root, err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func currentUserDataRoots() []string {
	candidates := []string{
		os.Getenv("APPDATA"),
		os.Getenv("LOCALAPPDATA"),
		os.Getenv("USERPROFILE"),
		os.Getenv("HOME"),
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home, filepath.Join(home, "Downloads"))
	}
	if directory, err := os.UserConfigDir(); err == nil {
		candidates = append(candidates, directory)
	}
	if directory, err := os.UserCacheDir(); err == nil {
		candidates = append(candidates, directory)
	}
	return uniqueAbsolutePaths(candidates)
}

func uniqueAbsolutePaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		key := filepath.Clean(absolute)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, absolute)
	}
	return result
}

func guardTestFilesystemPath(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		panic(fmt.Sprintf("test filesystem path %q cannot be resolved: %v", path, err))
	}
	if pathWithin(absolute, isolatedTestRoot) {
		return
	}
	for _, root := range realUserDataRoots {
		if pathWithin(absolute, root) {
			panic(fmt.Sprintf("test attempted to access real user data path %q (root %q)", absolute, root))
		}
	}
}

func pathWithin(path, root string) bool {
	if root == "" {
		return false
	}
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		relative = strings.ToLower(relative)
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative))
}

func TestTestEnvironmentUsesIsolatedUserDirectories(t *testing.T) {
	for _, name := range []string{"APPDATA", "LOCALAPPDATA", "USERPROFILE", "HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		path := os.Getenv(name)
		if !pathWithin(path, isolatedTestRoot) {
			t.Errorf("%s = %q, want a path under isolated test root %q", name, path, isolatedTestRoot)
		}
	}
	store := NewConfigStore("")
	if !pathWithin(store.filePath, isolatedTestRoot) {
		t.Errorf("default config path %q is outside isolated test root %q", store.filePath, isolatedTestRoot)
	}
	if !pathWithin(defaultDownloadDirectory(), isolatedTestRoot) {
		t.Errorf("default download directory %q is outside isolated test root %q", defaultDownloadDirectory(), isolatedTestRoot)
	}
	if !pathWithin(resumeStateDirectory(defaultDownloadDirectory()), isolatedTestRoot) {
		t.Errorf("resume directory %q is outside isolated test root %q", resumeStateDirectory(defaultDownloadDirectory()), isolatedTestRoot)
	}
	if len(realUserDataRoots) > 0 {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("filesystem path guard allowed real user-data root %q", realUserDataRoots[0])
				}
			}()
			guardTestFilesystemPath(realUserDataRoots[0])
		}()
	}
}

func newTestUIServer(t *testing.T, pm *profiles.Manager, webDir string) *UIServer {
	t.Helper()
	server := NewUIServer(pm, webDir)
	t.Cleanup(func() {
		if server.localRouter != nil && server.localRouter.Status().Active {
			if err := server.localRouter.Close(); err != nil {
				t.Errorf("close test local router: %v", err)
			}
		}
		server.localRouter = nil
		server.systemProxy = nil
		server.shutdownResources()
	})
	return server
}
