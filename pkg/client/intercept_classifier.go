package client

import (
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// InterceptSettings controls which responses the local intercepting proxy hands
// to Splixo instead of letting Brave turn them into browser downloads.
type InterceptSettings struct {
	BypassDomains      []string
	ExcludedExtensions []string
	RangeMedia         bool
	InterceptPDF       bool
}

// InterceptDecision is the result of classifying an upstream HTTP response.
type InterceptDecision struct {
	Intercept     bool
	Reason        string
	Filename      string
	Extension     string
	ContentLength int64
	AcceptRanges  bool
}

// defaultInterceptBypassDomains seeds the bypass list with common banking and
// authentication hosts. Users can edit this list in Settings; the extension
// syncs it with its excluded sites.
func defaultInterceptBypassDomains() []string {
	return []string{
		"accounts.google.com",
		"accounts.youtube.com",
		"login.live.com",
		"login.microsoftonline.com",
		"login.yahoo.com",
		"signin.brave.com",
		"accounts.brave.com",
		"auth0.com",
		"okta.com",
		"onelogin.com",
		"duosecurity.com",
		"pingidentity.com",
		"login.gov",
		"id.me",
		"paypal.com",
		"stripe.com",
		"wise.com",
		"revolut.com",
		"venmo.com",
		"zellepay.com",
		"chase.com",
		"bankofamerica.com",
		"wellsfargo.com",
		"citibank.com",
		"usbank.com",
		"capitalone.com",
		"americanexpress.com",
		"discover.com",
		"schwab.com",
		"fidelity.com",
		"vanguard.com",
		"etrade.com",
		"robinhood.com",
		"coinbase.com",
		"binance.com",
		"kraken.com",
		"hsbc.com",
		"barclays.co.uk",
		"hdfcbank.com",
		"icicibank.com",
		"sbi.co.in",
		"axisbank.com",
		"kotak.com",
		"postfinance.ch",
		// AI / API / auth hosts: their JSON, GraphQL, and streaming responses
		// must never be captured as downloads. Listed here by default and also
		// enforced in classifyInterceptResponse as a hard guard.
		"gemini.google.com",
		"bard.google.com",
		"aistudio.google.com",
		"generativelanguage.googleapis.com",
		"openai.com",
		"api.openai.com",
		"chatgpt.com",
		"claude.ai",
		"api.anthropic.com",
		"perplexity.ai",
		"huggingface.co",
		"api.cohere.ai",
		"replicate.com",
		"poe.com",
	}
}

// protectedInterceptDomains are hosts whose API/JSON/GraphQL responses are never
// captured as downloads, independent of any user-edited bypass list. This is a
// hard guard so a stale/custom bypass list cannot reintroduce the f.txt hijack.
var protectedInterceptDomains = []string{
	"gemini.google.com",
	"bard.google.com",
	"aistudio.google.com",
	"generativelanguage.googleapis.com",
	"openai.com",
	"api.openai.com",
	"chatgpt.com",
	"claude.ai",
	"api.anthropic.com",
	"perplexity.ai",
	"huggingface.co",
	"api.cohere.ai",
	"replicate.com",
	"poe.com",
}

// hostIsProtectedAPI reports whether a host is a protected AI/API/auth endpoint.
func hostIsProtectedAPI(rawHost string) bool {
	host := stripHostPort(rawHost)
	for _, domain := range protectedInterceptDomains {
		if hostMatchesDomain(host, domain) {
			return true
		}
	}
	return false
}

// defaultInterceptExcludedExtensions skips adaptive-streaming pieces that
// browsers fetch as media chunks rather than user-requested downloads.
func defaultInterceptExcludedExtensions() []string {
	return []string{"m3u8", "mpd", "m4s", "ts"}
}

// normalizeDomainList lowercases, strips schemes/paths/wildcards, and dedupes
// host entries while preserving the caller's order.
func normalizeDomainList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		for _, piece := range splitListWords(raw) {
			host := normalizeDomainEntry(piece)
			if host == "" {
				continue
			}
			if _, exists := seen[host]; exists {
				continue
			}
			seen[host] = struct{}{}
			out = append(out, host)
			if len(out) >= 512 {
				return out
			}
		}
	}
	return out
}

func splitListWords(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
}

func normalizeDomainEntry(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return ""
	}
	if strings.Contains(host, "://") {
		parsed, err := url.Parse(host)
		if err != nil {
			return ""
		}
		host = parsed.Hostname()
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	if slash := strings.IndexAny(host, "/?#"); slash >= 0 {
		host = host[:slash]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	host = strings.TrimPrefix(host, "*.")
	host = strings.TrimPrefix(host, ".")
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return ""
	}
	// CIDR entries are allowed in the bypass list (e.g. 10.0.0.0/8).
	if strings.Contains(host, "/") {
		if _, err := netip.ParsePrefix(host); err != nil {
			return ""
		}
		return host
	}
	// IPv6 literals contain colons; accept them after bracket stripping.
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.String()
	}
	for _, r := range host {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' || r == '_' {
			continue
		}
		return ""
	}
	return host
}

func stripHostPort(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return strings.TrimSuffix(host, ".")
}

func hostMatchesDomain(host, domain string) bool {
	host = stripHostPort(host)
	domain = strings.ToLower(strings.TrimSpace(domain))
	domain = strings.TrimPrefix(domain, "*.")
	domain = strings.TrimPrefix(domain, ".")
	domain = strings.TrimSuffix(domain, ".")
	if host == "" || domain == "" {
		return false
	}
	if strings.Contains(domain, "/") {
		prefix, err := netip.ParsePrefix(domain)
		if err != nil {
			return false
		}
		addr, err := netip.ParseAddr(host)
		return err == nil && prefix.Contains(addr)
	}
	if host == domain {
		return true
	}
	if strings.HasSuffix(host, "."+domain) {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if parsedDomain, err := netip.ParseAddr(domain); err == nil {
			return addr == parsedDomain
		}
	}
	return false
}

// isLocalOrLANHost reports hosts the proxy must never MITM or classify.
func isLocalOrLANHost(rawHost string) bool {
	host := stripHostPort(rawHost)
	if host == "" || host == "localhost" || host == "localhost.localdomain" {
		return true
	}
	if host == "local" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".lan") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".home.arpa") {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
			return true
		}
		// Carrier-grade NAT (RFC 6598) is commonly used by Tailscale and VPNs.
		if cgnat := netip.MustParsePrefix("100.64.0.0/10"); addr.Is4() && cgnat.Contains(addr) {
			return true
		}
		return false
	}
	// Single-label hostnames are intranet names, not public FQDNs.
	if !strings.Contains(host, ".") {
		return true
	}
	return false
}

// isBypassedHost reports whether a host must be tunneled without interception.
func isBypassedHost(rawHost string, bypassDomains []string) bool {
	host := stripHostPort(rawHost)
	if isLocalOrLANHost(host) {
		return true
	}
	for _, domain := range bypassDomains {
		if hostMatchesDomain(host, domain) {
			return true
		}
	}
	return false
}

func contentTypeBase(header http.Header) string {
	raw := strings.TrimSpace(header.Get("Content-Type"))
	if raw == "" {
		return ""
	}
	base, _, err := mime.ParseMediaType(raw)
	if err != nil {
		if index := strings.Index(raw, ";"); index >= 0 {
			raw = raw[:index]
		}
		base = raw
	}
	return strings.ToLower(strings.TrimSpace(base))
}

func decodeRFC5987(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"`)
	// charset'language'percent-encoded-value
	parts := strings.SplitN(value, "'", 3)
	if len(parts) == 3 {
		value = parts[2]
	}
	if decoded, err := url.PathUnescape(value); err == nil {
		return decoded
	}
	return value
}

func parseContentDisposition(header string) (disposition, filename string) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", ""
	}
	parts := strings.Split(header, ";")
	disposition = strings.ToLower(strings.TrimSpace(parts[0]))
	var extended string
	for _, part := range parts[1:] {
		part = strings.TrimSpace(part)
		eq := strings.Index(part, "=")
		if eq <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(part[:eq]))
		value := strings.TrimSpace(part[eq+1:])
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = strings.ReplaceAll(value[1:len(value)-1], `\"`, `"`)
		}
		switch key {
		case "filename*":
			extended = decodeRFC5987(value)
		case "filename":
			filename = value
		}
	}
	if strings.TrimSpace(extended) != "" {
		filename = extended
	}
	filename = strings.ReplaceAll(filename, "\\", "/")
	filename = path.Base(filename)
	filename = strings.TrimSpace(filename)
	if filename == "." || filename == "/" {
		filename = ""
	}
	return disposition, filename
}

func cleanInterceptFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	return sanitizeDownloadFilename(name)
}

func isMediaContentType(base string) bool {
	return strings.HasPrefix(base, "video/") || strings.HasPrefix(base, "audio/")
}

func isMediaExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case "mp4", "m4v", "mkv", "mov", "avi", "webm", "m3u8", "mpd", "m4s", "ts",
		"mp3", "m4a", "aac", "flac", "wav", "ogg", "oga", "opus", "ogv":
		return true
	}
	return false
}

func isWebAssetContentType(base string) bool {
	if base == "" {
		return false
	}
	if strings.HasPrefix(base, "image/") || strings.HasPrefix(base, "font/") {
		return true
	}
	switch base {
	case "text/html", "application/xhtml+xml", "text/css", "text/javascript",
		"application/javascript", "application/x-javascript", "application/ecmascript",
		"text/ecmascript", "application/json", "application/manifest+json",
		"application/xml", "text/xml", "text/cache-manifest", "application/wasm",
		"text/plain", "text/event-stream":
		return true
	}
	return strings.HasSuffix(base, "+json") || strings.HasSuffix(base, "+xml")
}

var downloadableBinaryMIMEs = map[string]struct{}{
	"application/octet-stream":                          {},
	"application/zip":                                   {},
	"application/x-zip":                                 {},
	"application/x-zip-compressed":                      {},
	"application/x-rar":                                 {},
	"application/x-rar-compressed":                      {},
	"application/vnd.rar":                               {},
	"application/x-7z-compressed":                       {},
	"application/x-7z":                                  {},
	"application/gzip":                                  {},
	"application/x-gzip":                                {},
	"application/x-bzip2":                               {},
	"application/x-xz":                                  {},
	"application/x-zstd":                                {},
	"application/x-tar":                                 {},
	"application/x-compressed":                          {},
	"application/x-archive":                             {},
	"application/x-iso9660-image":                       {},
	"application/x-msdownload":                          {},
	"application/x-msdos-program":                       {},
	"application/vnd.microsoft.portable-executable":     {},
	"application/x-msi":                                 {},
	"application/x-ms-installer":                        {},
	"application/vnd.ms-cab-compressed":                 {},
	"application/x-apple-diskimage":                     {},
	"application/vnd.android.package-archive":           {},
	"application/x-debian-package":                      {},
	"application/vnd.debian.binary-package":             {},
	"application/x-rpm":                                 {},
	"application/java-archive":                          {},
	"application/x-executable":                          {},
	"application/x-sh":                                  {},
	"application/vnd.docker.image.rootfs.diff.tar.gzip": {},
}

func extensionOfFilenameOrURL(name string, target *url.URL) string {
	candidates := make([]string, 0, 2)
	if strings.TrimSpace(name) != "" {
		candidates = append(candidates, name)
	}
	if target != nil && target.Path != "" {
		candidates = append(candidates, target.Path)
	}
	for _, candidate := range candidates {
		base := path.Base(strings.ReplaceAll(candidate, "\\", "/"))
		if base == "" || base == "." || base == "/" {
			continue
		}
		ext := strings.TrimPrefix(path.Ext(base), ".")
		if ext != "" && ext != base {
			return strings.ToLower(ext)
		}
	}
	return ""
}

func hasExcludedExtension(ext string, excluded []string) bool {
	if ext == "" {
		return false
	}
	for _, item := range excluded {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(item), "."), ext) {
			return true
		}
	}
	return false
}

func filenameFromURLPath(target *url.URL) string {
	if target == nil || target.Path == "" {
		return ""
	}
	base := path.Base(target.Path)
	if base == "" || base == "." || base == "/" {
		return ""
	}
	if decoded, err := url.PathUnescape(base); err == nil {
		base = decoded
	}
	return cleanInterceptFilename(base)
}

// classifyInterceptResponse decides whether an upstream response should be
// swallowed with HTTP 204 and handed to Splixo instead of Brave.
func classifyInterceptResponse(method string, reqHeader, respHeader http.Header, target *url.URL, statusCode int, settings InterceptSettings) InterceptDecision {
	if target == nil {
		return InterceptDecision{Reason: "missing-url"}
	}
	if !strings.EqualFold(method, http.MethodGet) {
		return InterceptDecision{Reason: "non-get"}
	}
	if statusCode == http.StatusNoContent || statusCode == http.StatusResetContent {
		return InterceptDecision{Reason: "no-content"}
	}
	if statusCode != http.StatusOK {
		return InterceptDecision{Reason: "non-200"}
	}
	if hostIsProtectedAPI(target.Hostname()) {
		return InterceptDecision{Reason: "protected-api-host"}
	}
	if isBypassedHost(target.Hostname(), settings.BypassDomains) {
		return InterceptDecision{Reason: "bypass-host"}
	}
	if strings.TrimSpace(reqHeader.Get("Upgrade")) != "" ||
		strings.EqualFold(strings.TrimSpace(respHeader.Get("Upgrade")), "websocket") {
		return InterceptDecision{Reason: "websocket"}
	}
	contentType := contentTypeBase(respHeader)
	if contentType == "text/event-stream" {
		return InterceptDecision{Reason: "sse"}
	}
	disposition, dispFilename := parseContentDisposition(respHeader.Get("Content-Disposition"))
	isAttachment := disposition == "attachment"

	filename := cleanInterceptFilename(dispFilename)
	if filename == "" {
		filename = filenameFromURLPath(target)
	}
	extension := extensionOfFilenameOrURL(filename, target)

	decision := InterceptDecision{
		Filename:  filename,
		Extension: extension,
	}
	if length := strings.TrimSpace(respHeader.Get("Content-Length")); length != "" {
		if parsed, err := strconv.ParseInt(length, 10, 64); err == nil && parsed >= 0 {
			decision.ContentLength = parsed
		}
	}
	decision.AcceptRanges = strings.Contains(strings.ToLower(respHeader.Get("Accept-Ranges")), "bytes")

	if hasExcludedExtension(extension, settings.ExcludedExtensions) {
		decision.Reason = "excluded-extension"
		return decision
	}
	hasRange := strings.TrimSpace(reqHeader.Get("Range")) != ""
	media := isMediaContentType(contentType) || isMediaExtension(extension)
	if !isAttachment && media && !settings.RangeMedia {
		if hasRange {
			decision.Reason = "range-media"
		} else {
			decision.Reason = "inline-media"
		}
		return decision
	}
	if !isAttachment && isWebAssetContentType(contentType) {
		decision.Reason = "page-asset"
		return decision
	}
	// API/JSON/GraphQL/NdJSON/SSE payloads are never downloads, even when a
	// server mislabels them as attachments. This blocks the 204/empty/JSON
	// hijack that used to produce bogus f.txt captures from Gemini/GraphQL.
	switch contentType {
	case "application/json", "application/ld+json", "application/merge-patch+json",
		"application/graphql", "application/x-graphql", "application/x-ndjson",
		"text/json", "text/event-stream":
		decision.Reason = "api-json"
		return decision
	}
	if strings.EqualFold(strings.TrimSpace(respHeader.Get("Content-Length")), "0") {
		decision.Reason = "empty-body"
		return decision
	}

	switch {
	case isAttachment:
		decision.Intercept = true
		decision.Reason = "attachment"
	case contentType == "application/pdf":
		if settings.InterceptPDF {
			decision.Intercept = true
			decision.Reason = "pdf-mime"
		} else {
			decision.Reason = "pdf-not-attachment"
		}
	case contentType != "":
		if _, ok := downloadableBinaryMIMEs[contentType]; ok {
			decision.Intercept = true
			decision.Reason = "binary-mime"
		} else {
			decision.Reason = "non-download-mime"
		}
	default:
		decision.Reason = "no-download-signal"
	}
	if decision.Intercept && decision.Filename == "" {
		// Never synthesize a capture without a real name (e.g. f.txt) from an
		// ambiguous response.
		decision.Intercept = false
		decision.Reason = "no-filename"
	}
	return decision
}
