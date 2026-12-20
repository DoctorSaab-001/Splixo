package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidBrowserExtensionID(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{id: "abcdefghijklmnopabcdefghijklmnop", want: true},
		{id: "ABCDEFGHIJKLMNOPABCDEFGHIJKLMNOP"},
		{id: "abcdefghijklmnopabcdefghijklmnop0"},
		{id: "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"},
		{id: "abcdefghijklmnopabcdefghijklmnop/"},
	}
	for _, tt := range tests {
		if got := validBrowserExtensionID(tt.id); got != tt.want {
			t.Errorf("validBrowserExtensionID(%q) = %t, want %t", tt.id, got, tt.want)
		}
	}
}

func TestBuildBrowserNativeHostManifest(t *testing.T) {
	id := "abcdefghijklmnopabcdefghijklmnop"
	executable := filepath.Join(t.TempDir(), "Splixo.exe")
	manifestBytes, err := buildBrowserNativeHostManifest(executable, id)
	if err != nil {
		t.Fatal(err)
	}
	var manifest browserNativeHostManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != browserNativeHostName || manifest.Type != "stdio" {
		t.Fatalf("manifest identity = %q/%q", manifest.Name, manifest.Type)
	}
	if manifest.Path != executable {
		t.Fatalf("manifest executable = %q, want %q", manifest.Path, executable)
	}
	wantOrigins := []string{
		"chrome-extension://" + braveExtensionID + "/",
		"chrome-extension://" + alternateBraveExtensionID + "/",
		"chrome-extension://" + id + "/",
	}
	if len(manifest.AllowedOrigins) != len(wantOrigins) {
		t.Fatalf("manifest origins = %v, want %v", manifest.AllowedOrigins, wantOrigins)
	}
	for index, want := range wantOrigins {
		if manifest.AllowedOrigins[index] != want {
			t.Fatalf("manifest origin %d = %q, want %q", index, manifest.AllowedOrigins[index], want)
		}
	}
	if got := browserNativeHostExtensionIDs(id); len(got) != 3 {
		t.Fatalf("registered extension IDs = %v, want two built-ins and custom ID", got)
	}
	if got := browserNativeHostExtensionIDs(braveExtensionID); len(got) != 2 {
		t.Fatalf("registered extension IDs with built-in as custom = %v, want no duplicate", got)
	}
	if manifest.AllowedOrigins[2] != "chrome-extension://"+id+"/" {
		t.Fatalf("manifest origins = %v", manifest.AllowedOrigins)
	}
}

func TestBuildBrowserNativeHostManifestRejectsInvalidExtensionID(t *testing.T) {
	if _, err := buildBrowserNativeHostManifest("Splixo.exe", "invalid"); err == nil {
		t.Fatal("invalid extension ID was accepted")
	}
}

func TestBrowserNativeHostExecutablePathUsesPackagedConsoleHost(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "Splixo.exe")
	host := filepath.Join(dir, browserNativeHostExecutableName)
	if got := browserNativeHostExecutablePath(app); got != app {
		t.Fatalf("host executable without helper = %q, want fallback %q", got, app)
	}
	if err := os.WriteFile(host, []byte("native host"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := browserNativeHostExecutablePath(app); got != host {
		t.Fatalf("host executable = %q, want packaged helper %q", got, host)
	}
}

func TestBrowserNativeMessagingRegistryCoversChromiumBrowsers(t *testing.T) {
	for _, browser := range []string{
		`Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\`,
		`Software\BraveSoftware\Brave-Browser-Nightly\NativeMessagingHosts\`,
		`Software\Google\Chrome\NativeMessagingHosts\`,
		`Software\Microsoft\Edge\NativeMessagingHosts\`,
	} {
		found := false
		for _, path := range browserNativeMessagingRegistryPaths {
			if strings.HasPrefix(path, browser) && strings.HasSuffix(path, browserNativeHostName) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Native Messaging registry does not include %q", browser)
		}
	}
}
