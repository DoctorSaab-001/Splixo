package client

import (
	"net/http"
	"net/url"
	"testing"
)

func classifyForTest(t *testing.T, rawURL, contentType, contentDisposition, contentLength string, status int) InterceptDecision {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	headers := make(http.Header)
	if contentType != "" {
		headers.Set("Content-Type", contentType)
	}
	if contentDisposition != "" {
		headers.Set("Content-Disposition", contentDisposition)
	}
	if contentLength != "" {
		headers.Set("Content-Length", contentLength)
	}
	return classifyInterceptResponse(http.MethodGet, make(http.Header), headers, target, status, InterceptSettings{
		BypassDomains:      defaultInterceptBypassDomains(),
		ExcludedExtensions: defaultInterceptExcludedExtensions(),
	})
}

func TestClassifyInterceptResponseHardensGeminiAndAPIPayloads(t *testing.T) {
	tests := []struct {
		name          string
		rawURL        string
		contentType   string
		disposition   string
		length        string
		status        int
		wantIntercept bool
		wantReason    string
	}{
		{
			name:          "gemini graphql json with attachment is not hijacked",
			rawURL:        "https://gemini.google.com/_/BardChatUi/graphql",
			contentType:   "application/json",
			disposition:   `attachment; filename="response.json"`,
			status:        http.StatusOK,
			wantIntercept: false,
			wantReason:    "protected-api-host",
		},
		{
			name:          "gemini json plain is not hijacked",
			rawURL:        "https://gemini.google.com/app",
			contentType:   "application/json; charset=utf-8",
			status:        http.StatusOK,
			wantIntercept: false,
			wantReason:    "protected-api-host",
		},
		{
			name:          "openai api json is not hijacked",
			rawURL:        "https://api.openai.com/v1/chat/completions",
			contentType:   "application/json",
			status:        http.StatusOK,
			wantIntercept: false,
			wantReason:    "protected-api-host",
		},
		{
			name:          "non-protected json attachment is not hijacked",
			rawURL:        "https://example.com/api/graphql",
			contentType:   "application/json",
			disposition:   `attachment; filename="data.json"`,
			status:        http.StatusOK,
			wantIntercept: false,
			wantReason:    "api-json",
		},
		{
			name:          "204 no content is not hijacked",
			rawURL:        "https://example.com/file.zip",
			contentType:   "application/octet-stream",
			disposition:   `attachment; filename="file.zip"`,
			status:        http.StatusNoContent,
			wantIntercept: false,
			wantReason:    "no-content",
		},
		{
			name:          "zero-length body is not hijacked",
			rawURL:        "https://example.com/file.zip",
			contentType:   "application/octet-stream",
			disposition:   `attachment; filename="file.zip"`,
			length:        "0",
			status:        http.StatusOK,
			wantIntercept: false,
			wantReason:    "empty-body",
		},
		{
			name:          "legitimate binary download still intercepts",
			rawURL:        "https://example.com/files/archive.zip",
			contentType:   "application/zip",
			disposition:   `attachment; filename="archive.zip"`,
			status:        http.StatusOK,
			wantIntercept: true,
			wantReason:    "attachment",
		},
		{
			name:          "legitimate octet-stream download still intercepts",
			rawURL:        "https://example.com/files/thing.bin",
			contentType:   "application/octet-stream",
			status:        http.StatusOK,
			wantIntercept: true,
			wantReason:    "binary-mime",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyForTest(t, tc.rawURL, tc.contentType, tc.disposition, tc.length, tc.status)
			if got.Intercept != tc.wantIntercept {
				t.Fatalf("intercept = %v, want %v (reason=%q filename=%q)", got.Intercept, tc.wantIntercept, got.Reason, got.Filename)
			}
			if tc.wantReason != "" && got.Reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q", got.Reason, tc.wantReason)
			}
		})
	}
}

func TestDefaultBypassIncludesGeminiAndProtectedMatcher(t *testing.T) {
	for _, domain := range defaultInterceptBypassDomains() {
		if domain == "gemini.google.com" {
			return
		}
	}
	t.Fatalf("gemini.google.com missing from default bypass domains: %v", defaultInterceptBypassDomains())
	if !hostIsProtectedAPI("gemini.google.com") {
		t.Fatal("hostIsProtectedAPI(gemini.google.com) = false")
	}
	if !hostIsProtectedAPI("api.openai.com") {
		t.Fatal("hostIsProtectedAPI(api.openai.com) = false")
	}
	if hostIsProtectedAPI("example.com") {
		t.Fatal("hostIsProtectedAPI(example.com) = true, want false")
	}
}
