package client

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	diagnosticURLPattern    = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>]+`)
	diagnosticSecretPattern = regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie|token|access[_-]?token|refresh[_-]?token|api[_-]?key|client[_-]?secret|password|signature|sig)\b(\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;]+)`)
)

func redactDiagnosticText(value string) string {
	value = diagnosticURLPattern.ReplaceAllStringFunc(value, redactDiagnosticURL)
	return diagnosticSecretPattern.ReplaceAllString(value, "$1$2[REDACTED]")
}

func redactDiagnosticURL(raw string) string {
	trailing := ""
	for len(raw) > 0 && strings.ContainsRune(").,;]}", rune(raw[len(raw)-1])) {
		trailing = raw[len(raw)-1:] + trailing
		raw = raw[:len(raw)-1]
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		if query := strings.IndexAny(raw, "?#"); query >= 0 {
			raw = raw[:query] + "?[REDACTED]"
		}
		return raw + trailing
	}
	if parsed.User != nil {
		parsed.User = url.User("REDACTED")
	}
	if parsed.RawQuery != "" {
		parsed.RawQuery = "[REDACTED]"
	}
	if parsed.Fragment != "" {
		parsed.Fragment = "[REDACTED]"
	}
	return parsed.String() + trailing
}
