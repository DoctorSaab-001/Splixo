package client

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mitmproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func TestClassifyInterceptResponse(t *testing.T) {
	baseSettings := InterceptSettings{
		BypassDomains:      defaultInterceptBypassDomains(),
		ExcludedExtensions: defaultInterceptExcludedExtensions(),
	}
	cases := []struct {
		name         string
		method       string
		target       string
		reqHeaders   map[string]string
		respHeaders  map[string]string
		status       int
		settings     InterceptSettings
		want         bool
		wantReason   string
		wantFilename string
		wantExt      string
	}{
		{
			name:        "attachment zip",
			method:      http.MethodGet,
			target:      "https://cdn.example.com/file?id=7",
			respHeaders: map[string]string{"Content-Disposition": `attachment; filename="report.zip"`, "Content-Type": "application/zip", "Content-Length": "4096", "Accept-Ranges": "bytes"},
			status:      http.StatusOK,
			want:        true, wantReason: "attachment", wantFilename: "report.zip", wantExt: "zip",
		},
		{
			name:        "rfc5987 filename",
			method:      http.MethodGet,
			target:      "https://cdn.example.com/get",
			respHeaders: map[string]string{"Content-Disposition": `attachment; filename*=UTF-8''My%20File%20%281%29.7z`},
			status:      http.StatusOK,
			want:        true, wantReason: "attachment", wantFilename: "My File (1).7z", wantExt: "7z",
		},
		{
			name:        "binary octet stream fallback name from url",
			method:      http.MethodGet,
			target:      "https://downloads.example.com/releases/app-setup.exe?token=abc",
			respHeaders: map[string]string{"Content-Type": "application/octet-stream"},
			status:      http.StatusOK,
			want:        true, wantReason: "binary-mime", wantFilename: "app-setup.exe", wantExt: "exe",
		},
		{
			name:        "inline pdf skipped by default",
			method:      http.MethodGet,
			target:      "https://docs.example.com/manual.pdf",
			respHeaders: map[string]string{"Content-Type": "application/pdf"},
			status:      http.StatusOK,
			want:        false, wantReason: "pdf-not-attachment", wantFilename: "manual.pdf", wantExt: "pdf",
		},
		{
			name:        "inline pdf intercepted when opted in",
			method:      http.MethodGet,
			target:      "https://docs.example.com/manual.pdf",
			respHeaders: map[string]string{"Content-Type": "application/pdf"},
			status:      http.StatusOK,
			settings:    InterceptSettings{BypassDomains: baseSettings.BypassDomains, ExcludedExtensions: defaultInterceptExcludedExtensions(), InterceptPDF: true},
			want:        true, wantReason: "pdf-mime", wantFilename: "manual.pdf", wantExt: "pdf",
		},
		{
			name:        "html page skipped",
			method:      http.MethodGet,
			target:      "https://example.com/index.html",
			respHeaders: map[string]string{"Content-Type": "text/html; charset=utf-8"},
			status:      http.StatusOK,
			want:        false, wantReason: "page-asset", wantFilename: "index.html", wantExt: "html",
		},
		{
			name:        "json api skipped",
			method:      http.MethodGet,
			target:      "https://api.example.com/data",
			respHeaders: map[string]string{"Content-Type": "application/json"},
			status:      http.StatusOK,
			want:        false, wantReason: "page-asset",
		},
		{
			name:        "event stream skipped",
			method:      http.MethodGet,
			target:      "https://api.example.com/events",
			respHeaders: map[string]string{"Content-Type": "text/event-stream"},
			status:      http.StatusOK,
			want:        false, wantReason: "sse",
		},
		{
			name:        "range media skipped",
			method:      http.MethodGet,
			target:      "https://video.example.com/movie.mp4",
			reqHeaders:  map[string]string{"Range": "bytes=0-65535"},
			respHeaders: map[string]string{"Content-Type": "video/mp4"},
			status:      http.StatusOK,
			want:        false, wantReason: "range-media", wantFilename: "movie.mp4", wantExt: "mp4",
		},
		{
			name:        "inline video without range skipped",
			method:      http.MethodGet,
			target:      "https://video.example.com/clip.webm",
			respHeaders: map[string]string{"Content-Type": "video/webm"},
			status:      http.StatusOK,
			want:        false, wantReason: "inline-media",
		},
		{
			name:        "attachment video is captured",
			method:      http.MethodGet,
			target:      "https://video.example.com/clip.webm",
			respHeaders: map[string]string{"Content-Type": "video/webm", "Content-Disposition": `attachment; filename="clip.webm"`},
			status:      http.StatusOK,
			want:        true, wantReason: "attachment", wantFilename: "clip.webm", wantExt: "webm",
		},
		{
			name:        "hls chunk excluded",
			method:      http.MethodGet,
			target:      "https://stream.example.com/seg-1.m4s",
			respHeaders: map[string]string{"Content-Type": "application/octet-stream"},
			status:      http.StatusOK,
			want:        false, wantReason: "excluded-extension", wantFilename: "seg-1.m4s", wantExt: "m4s",
		},
		{
			name:        "bank bypass host",
			method:      http.MethodGet,
			target:      "https://login.chase.com/export.zip",
			respHeaders: map[string]string{"Content-Disposition": `attachment; filename="statement.zip"`},
			status:      http.StatusOK,
			want:        false, wantReason: "bypass-host",
		},
		{
			name:        "localhost always bypassed",
			method:      http.MethodGet,
			target:      "http://127.0.0.1:9000/file.zip",
			respHeaders: map[string]string{"Content-Disposition": `attachment; filename="file.zip"`},
			status:      http.StatusOK,
			want:        false, wantReason: "bypass-host",
		},
		{
			name:        "private lan bypassed",
			method:      http.MethodGet,
			target:      "http://192.168.1.20/file.bin",
			respHeaders: map[string]string{"Content-Type": "application/octet-stream"},
			status:      http.StatusOK,
			want:        false, wantReason: "bypass-host",
		},
		{
			name:        "partial content skipped",
			method:      http.MethodGet,
			target:      "https://cdn.example.com/file.zip",
			respHeaders: map[string]string{"Content-Disposition": `attachment; filename="file.zip"`},
			status:      http.StatusPartialContent,
			want:        false, wantReason: "non-200",
		},
		{
			name:        "redirect skipped",
			method:      http.MethodGet,
			target:      "https://cdn.example.com/file.zip",
			respHeaders: map[string]string{"Location": "https://cdn2.example.com/file.zip"},
			status:      http.StatusFound,
			want:        false, wantReason: "non-200",
		},
		{
			name:        "post skipped",
			method:      http.MethodPost,
			target:      "https://cdn.example.com/file.zip",
			respHeaders: map[string]string{"Content-Disposition": `attachment; filename="file.zip"`},
			status:      http.StatusOK,
			want:        false, wantReason: "non-get",
		},
		{
			name:        "websocket upgrade skipped",
			method:      http.MethodGet,
			target:      "https://chat.example.com/socket",
			reqHeaders:  map[string]string{"Upgrade": "websocket"},
			respHeaders: map[string]string{"Upgrade": "websocket", "Content-Type": "application/octet-stream"},
			status:      http.StatusOK,
			want:        false, wantReason: "websocket",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, err := url.Parse(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			reqHeader := http.Header{}
			for k, v := range tc.reqHeaders {
				reqHeader.Set(k, v)
			}
			respHeader := http.Header{}
			for k, v := range tc.respHeaders {
				respHeader.Set(k, v)
			}
			settings := tc.settings
			if !settings.InterceptPDF && settings.BypassDomains == nil && settings.ExcludedExtensions == nil {
				settings = baseSettings
			}
			decision := classifyInterceptResponse(tc.method, reqHeader, respHeader, target, tc.status, settings)
			if decision.Intercept != tc.want {
				t.Fatalf("Intercept = %v, want %v (reason %q)", decision.Intercept, tc.want, decision.Reason)
			}
			if tc.wantReason != "" && decision.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", decision.Reason, tc.wantReason)
			}
			if tc.wantFilename != "" && decision.Filename != tc.wantFilename {
				t.Fatalf("Filename = %q, want %q", decision.Filename, tc.wantFilename)
			}
			if tc.wantExt != "" && decision.Extension != tc.wantExt {
				t.Fatalf("Extension = %q, want %q", decision.Extension, tc.wantExt)
			}
		})
	}
}

func TestBypassHostMatcher(t *testing.T) {
	bypass := []string{"chase.com", "*.bank.example", "10.0.0.0/8"}
	cases := []struct {
		host string
		want bool
	}{
		{"chase.com", true},
		{"secure.chase.com", true},
		{"notchase.com", false},
		{"login.bank.example", true},
		{"bank.example", true},
		{"10.4.5.6", true},
		{"11.4.5.6", false},
		{"localhost", true},
		{"localhost:8080", true},
		{"printer.local", true},
		{"router.lan", true},
		{"100.64.1.2", true},
		{"[::1]", true},
		{"fd00::12", true},
		{"downloads.example.com", false},
		{"8.8.8.8", false},
	}
	for _, tc := range cases {
		if got := isBypassedHost(tc.host, bypass); got != tc.want {
			t.Errorf("isBypassedHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
	normalized := normalizeDomainList([]string{" HTTPS://Chase.com/path ", ".chase.com", "*.example.org", "bad!host"})
	if strings.Join(normalized, ",") != "chase.com,example.org" {
		t.Fatalf("normalizeDomainList = %v", normalized)
	}
}

func TestTransferDedupGuardWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	guard := newTransferDedupGuard(15 * time.Second)
	guard.now = func() time.Time { return now }
	key := transferDedupKey("HTTPS://Example.COM/download.zip#frag")
	if key != "https://example.com/download.zip" {
		t.Fatalf("dedup key = %q", key)
	}
	if !guard.Claim(key) {
		t.Fatal("first claim should succeed")
	}
	if guard.Claim(key) {
		t.Fatal("second claim inside window should be rejected")
	}
	if !guard.IsClaimed(key) {
		t.Fatal("key should be claimed")
	}
	guard.Release(key)
	if guard.IsClaimed(key) {
		t.Fatal("released key should not be claimed")
	}
	if !guard.Claim(key) {
		t.Fatal("claim after release should succeed")
	}
	now = now.Add(16 * time.Second)
	if !guard.Claim(key) {
		t.Fatal("claim after expiry should succeed")
	}
}

func TestProbe400RangeRejectionFallsBackToSingleStream(t *testing.T) {
	const payload = "0123456789abcdef"
	var mu sync.Mutex
	var seenRanges []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenRanges = append(seenRanges, r.Header.Get("Range"))
		mu.Unlock()
		if r.Header.Get("Range") != "" {
			http.Error(w, "range rejected", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="multipart.zip"`)
		w.Header().Set("ETag", `"etag-123"`)
		w.Header().Set("Last-Modified", "Wed, 21 Oct 2015 07:28:00 GMT")
		w.Header().Set("Content-Length", "16")
		_, _ = io.WriteString(w, payload)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/download")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := probeRangedURLWithClient(context.Background(), target, server.Client(), nil)
	if !errors.Is(err, errDownloadRangeUnsupported) {
		t.Fatalf("probe error = %v, want errDownloadRangeUnsupported", err)
	}
	if probe.filename != "multipart.zip" {
		t.Fatalf("probe filename = %q", probe.filename)
	}
	if probe.size != 16 {
		t.Fatalf("probe size = %d, want 16", probe.size)
	}
	if probe.etag != `"etag-123"` || probe.lastModified == "" {
		t.Fatalf("probe metadata = %+v", probe)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenRanges) != 2 || seenRanges[0] != "bytes=0-0" || seenRanges[1] != "" {
		t.Fatalf("range probes = %#v, want initial range then no-range retry", seenRanges)
	}
}

func TestInterceptResponseHeadersHijacksWith204(t *testing.T) {
	caDir := t.TempDir()
	manager := NewInterceptManager(nil, nil, newTransferDedupGuard(time.Minute))
	manager.caDir = caDir
	manager.trustCheck = func(*x509.Certificate) bool { return true }
	manager.trustInstall = func(string) error { return nil }
	manager.trustUninstall = func(*x509.Certificate) error { return nil }
	manager.enabled = true

	var captured interceptCapture
	var capturedMu sync.Mutex
	var capturedCount int
	done := make(chan struct{}, 1)
	manager.captureSink = func(capture interceptCapture) {
		capturedMu.Lock()
		captured = capture
		capturedCount++
		capturedMu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	}

	target, err := url.Parse("https://cdn.example.com/files/setup.exe?token=secret")
	if err != nil {
		t.Fatal(err)
	}
	flow := &mitmproxy.Flow{
		Request: &mitmproxy.Request{
			Method: http.MethodGet,
			URL:    target,
			Header: http.Header{
				"Cookie":        []string{"session=abc"},
				"Referer":       []string{"https://example.com/page"},
				"User-Agent":    []string{"Brave Test"},
				"Authorization": []string{"Bearer token"},
				"Range":         []string{""},
			},
		},
		Response: &mitmproxy.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":        []string{"application/octet-stream"},
				"Content-Disposition": []string{`attachment; filename="setup.exe"`},
				"Content-Length":      []string{"123456789"},
				"Accept-Ranges":       []string{"bytes"},
			},
			Body: []byte("should not reach the browser"),
		},
	}
	addon := &interceptAddon{manager: manager}
	addon.Responseheaders(flow)

	if flow.Response.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", flow.Response.StatusCode)
	}
	if got := flow.Response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if len(flow.Response.Header) != 1 {
		t.Fatalf("hijacked headers = %v, want only Cache-Control", flow.Response.Header)
	}
	if flow.Response.Body == nil || len(flow.Response.Body) != 0 {
		t.Fatalf("hijacked body = %#v, want empty non-nil sentinel", flow.Response.Body)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("capture was not forwarded")
	}
	capturedMu.Lock()
	defer capturedMu.Unlock()
	if capturedCount != 1 {
		t.Fatalf("capture count = %d, want 1", capturedCount)
	}
	if captured.URL != target.String() || captured.Filename != "setup.exe" {
		t.Fatalf("capture = %+v", captured)
	}
	if captured.Headers["cookie"] != "session=abc" || captured.Headers["referer"] != "https://example.com/page" ||
		captured.Headers["user-agent"] != "Brave Test" || captured.Headers["authorization"] != "Bearer token" {
		t.Fatalf("capture headers = %+v", captured.Headers)
	}
	if captured.ContentLength != 123456789 || !captured.AcceptRanges || captured.Reason != "attachment" {
		t.Fatalf("capture metadata = %+v", captured)
	}

	// A second identical response inside the dedup window is passed through untouched.
	flow2 := &mitmproxy.Flow{
		Request: &mitmproxy.Request{
			Method: http.MethodGet,
			URL:    target,
			Header: http.Header{},
		},
		Response: &mitmproxy.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":        []string{"application/octet-stream"},
				"Content-Disposition": []string{`attachment; filename="setup.exe"`},
			},
		},
	}
	addon.Responseheaders(flow2)
	if flow2.Response.StatusCode != http.StatusOK {
		t.Fatalf("duplicate response status = %d, want passthrough 200", flow2.Response.StatusCode)
	}
	if flow2.Response.Body != nil {
		t.Fatalf("duplicate response body changed: %#v", flow2.Response.Body)
	}
}

func TestInterceptResponseHeadersSkipsWaterfallCases(t *testing.T) {
	manager := NewInterceptManager(nil, nil, newTransferDedupGuard(time.Minute))
	manager.enabled = true
	var captured int
	manager.captureSink = func(interceptCapture) { captured++ }
	addon := &interceptAddon{manager: manager}

	cases := []struct {
		name   string
		method string
		url    string
		status int
		resp   http.Header
	}{
		{"attachment on page asset with no download signal", http.MethodGet, "https://example.com/index.html", http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}},
		{"range media", http.MethodGet, "https://cdn.example.com/movie.mp4", http.StatusOK, http.Header{"Content-Type": []string{"video/mp4"}}},
		{"partial", http.MethodGet, "https://cdn.example.com/a.zip", http.StatusPartialContent, http.Header{"Content-Disposition": []string{"attachment; filename=a.zip"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, _ := url.Parse(tc.url)
			flow := &mitmproxy.Flow{
				Request:  &mitmproxy.Request{Method: tc.method, URL: target, Header: http.Header{}},
				Response: &mitmproxy.Response{StatusCode: tc.status, Header: tc.resp},
			}
			addon.Responseheaders(flow)
			if flow.Response.StatusCode != tc.status || flow.Response.Body != nil {
				t.Fatalf("flow was modified: status=%d body=%#v", flow.Response.StatusCode, flow.Response.Body)
			}
		})
	}
	if captured != 0 {
		t.Fatalf("captured = %d, want 0", captured)
	}
}

func TestPACScriptRoutesAndBypasses(t *testing.T) {
	manager := &InterceptManager{
		enabled: true,
		running: true,
		port:    45678,
		settings: InterceptSettings{
			BypassDomains:      []string{"chase.com", "bank.example"},
			ExcludedExtensions: defaultInterceptExcludedExtensions(),
		},
	}
	script := manager.PACScript()
	for _, want := range []string{
		"PROXY 127.0.0.1:45678; DIRECT",
		`"chase.com"`,
		"isPlainHostName(host)",
		"isPrivateIPv4(host)",
		`dnsDomainIs(host, ".lan")`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("PAC script missing %q", want)
		}
	}
	if !strings.Contains(script, "function FindProxyForURL(url, host)") {
		t.Fatal("PAC script missing entry point")
	}

	disabled := &InterceptManager{}
	if got := disabled.PACScript(); !strings.Contains(got, `"DIRECT"`) || strings.Contains(got, "PROXY") {
		t.Fatalf("disabled PAC = %q", got)
	}
}

func TestInterceptStatusEndpointReportsTrustAndPort(t *testing.T) {
	manager := &InterceptManager{
		caDir:      t.TempDir(),
		trustCheck: func(*x509.Certificate) bool { return true },
		settings: InterceptSettings{
			BypassDomains:      []string{"chase.com"},
			ExcludedExtensions: []string{"m4s"},
		},
		enabled: true,
		running: true,
		port:    31234,
	}
	manager.mu.Lock()
	ca, err := loadOrCreateInterceptCA(manager.caDir)
	if err != nil {
		t.Fatal(err)
	}
	manager.ca = ca
	manager.mu.Unlock()

	status := manager.Status()
	if !status.Enabled || !status.Running || status.Port != 31234 ||
		status.ProxyAddress != "127.0.0.1:31234" || !status.CAInstalled || !status.CATrusted ||
		status.PACPath != "/api/intercept/pac" {
		raw, _ := json.Marshal(status)
		t.Fatalf("status = %s", raw)
	}
	if _, err := os.Stat(filepath.Join(manager.caDir, interceptCACertFileName)); err != nil {
		t.Fatalf("CA cert missing: %v", err)
	}
}
