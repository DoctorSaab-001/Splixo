package client

import (
	"net/url"
	"strings"
	"sync"
	"time"
)

const defaultTransferDedupTTL = 15 * time.Second

// transferDedupGuard is a short URL/time window shared by the local intercept
// proxy and the extension's browser-download safety net. Whichever path sees a
// URL first claims it, so a nearly simultaneous handoff cannot create two
// Splixo transfers for the same download.
type transferDedupGuard struct {
	mu      sync.Mutex
	ttl     time.Duration
	entries map[string]time.Time
	now     func() time.Time
}

func newTransferDedupGuard(ttl time.Duration) *transferDedupGuard {
	if ttl <= 0 {
		ttl = defaultTransferDedupTTL
	}
	return &transferDedupGuard{
		ttl:     ttl,
		entries: make(map[string]time.Time),
		now:     time.Now,
	}
}

func (g *transferDedupGuard) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *transferDedupGuard) pruneLocked(now time.Time) {
	for key, seen := range g.entries {
		if now.Sub(seen) >= g.ttl {
			delete(g.entries, key)
		}
	}
}

// Claim reserves key for the dedup window. It returns false when the key was
// already claimed and has not expired.
func (g *transferDedupGuard) Claim(key string) bool {
	if g == nil {
		return true
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return true
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pruneLocked(now)
	if _, exists := g.entries[key]; exists {
		return false
	}
	g.entries[key] = now
	return true
}

// Release frees a claim after a failed handoff so a later retry can proceed.
func (g *transferDedupGuard) Release(key string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	delete(g.entries, strings.TrimSpace(key))
	g.mu.Unlock()
}

// IsClaimed reports whether key is currently inside the dedup window.
func (g *transferDedupGuard) IsClaimed(key string) bool {
	if g == nil {
		return false
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pruneLocked(now)
	_, exists := g.entries[strings.TrimSpace(key)]
	return exists
}

// transferDedupKey normalizes a download URL so trivial differences (fragment,
// host casing) map to the same transfer.
func transferDedupKey(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return strings.TrimSpace(rawURL)
	}
	parsed.Fragment = ""
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	if parsed.Path == "" {
		parsed.Path = "/"
	}
	return parsed.String()
}
