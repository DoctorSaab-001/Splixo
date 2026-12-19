package client

import (
	"strings"
	"testing"
)

func TestRedactDiagnosticTextRemovesSignedURLsAndCredentials(t *testing.T) {
	input := `Get "https://user:pass@example.test/file.zip?X-Amz-Signature=secret&token=secret": Authorization: Bearer secret; api_key=other`
	got := redactDiagnosticText(input)
	for _, secret := range []string{"pass", "X-Amz-Signature=secret", "token=secret", "Bearer secret", "api_key=other"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redacted diagnostic %q still contains %q", got, secret)
		}
	}
	for _, want := range []string{"https://REDACTED@example.test/file.zip?[REDACTED]", "[REDACTED]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("redacted diagnostic %q does not contain %q", got, want)
		}
	}
}

func TestRedactDiagnosticURLPreservesNonSensitiveURL(t *testing.T) {
	const input = "https://example.test/download.zip"
	if got := redactDiagnosticURL(input); got != input {
		t.Fatalf("redactDiagnosticURL() = %q, want %q", got, input)
	}
}
