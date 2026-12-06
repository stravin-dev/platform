package review

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultCodeownersCacheTTL is the finite 24-hour TTL for immutable match cache entries (ADR-0007 §2.1).
	DefaultCodeownersCacheTTL = 24 * time.Hour

	// DefaultCodeownersCacheMaxEntries bounds memory usage via LFU eviction.
	DefaultCodeownersCacheMaxEntries = 4096
)

// CodeownersMatchCacheKey is the content-addressed, strictly tenant-isolated cache key
// specified by ADR-0007 §2.1: (tenant_id, repo_id, codeowners_blob_oid, base_oid, head_oid).
// All three Git OIDs are content-addressed so entries never go stale; they are simply unused
// once CODEOWNERS or the PR commits change.
type CodeownersMatchCacheKey struct {
	TenantID          string
	RepoID            string
	CodeownersBlobOID string
	BaseOID           string
	HeadOID           string
}

func (k CodeownersMatchCacheKey) normalized() (CodeownersMatchCacheKey, bool) {
	out := CodeownersMatchCacheKey{
		TenantID:          strings.TrimSpace(k.TenantID),
		RepoID:            strings.TrimSpace(k.RepoID),
		CodeownersBlobOID: strings.TrimSpace(k.CodeownersBlobOID),
		BaseOID:           strings.TrimSpace(k.BaseOID),
		HeadOID:           strings.TrimSpace(k.HeadOID),
	}
	// TenantID, RepoID, BaseOID, and HeadOID are mandatory; CodeownersBlobOID may be "none"
	// when the target branch has no CODEOWNERS file.
	if out.TenantID == "" || out.RepoID == "" || out.BaseOID == "" || out.HeadOID == "" {
		return CodeownersMatchCacheKey{}, false
	}
	if out.CodeownersBlobOID == "" {
		out.CodeownersBlobOID = "none"
	}
	return out, true
}

type codeownersCacheEntry struct {
	value      *CodeownersMatchResult
	sizeBytes  int
	hits       uint64
	lastAccess time.Time
	expiresAt  time.Time
}

// CodeownersMatchCacheOption customizes a CodeownersMatchCache.
type CodeownersMatchCacheOption func(*CodeownersMatchCache)

// WithCodeownersCacheTTL sets the entry TTL (defaults to 24h).
func WithCodeownersCacheTTL(ttl time.Duration) CodeownersMatchCacheOption {
	return func(c *CodeownersMatchCache) {
		if ttl > 0 {
			c.ttl = ttl
		}
	}
}

// WithCodeownersCacheMaxEntries sets the LFU capacity (defaults to 4096).
func WithCodeownersCacheMaxEntries(maxEntries int) CodeownersMatchCacheOption {
	return func(c *CodeownersMatchCache) {
		if maxEntries > 0 {
			c.maxEntries = maxEntries
		}
	}
}

// WithCodeownersCacheClock overrides the clock for deterministic TTL testing.
func WithCodeownersCacheClock(now func() time.Time) CodeownersMatchCacheOption {
	return func(c *CodeownersMatchCache) {
		if now != nil {
			c.now = now
		}
	}
}

// CodeownersMatchCache is an in-memory, thread-safe, tenant-isolated immutable cache
// with finite TTL (24h) and LFU eviction (LRU tie-break), keeping every entry < 10 KB.
type CodeownersMatchCache struct {
	mu         sync.Mutex
	entries    map[CodeownersMatchCacheKey]*codeownersCacheEntry
	ttl        time.Duration
	maxEntries int
	maxBytes   int
	now        func() time.Time
}

// NewCodeownersMatchCache creates a CodeownersMatchCache with ADR-0007 §2.1 defaults.
func NewCodeownersMatchCache(opts ...CodeownersMatchCacheOption) *CodeownersMatchCache {
	c := &CodeownersMatchCache{
		entries:    make(map[CodeownersMatchCacheKey]*codeownersCacheEntry),
		ttl:        DefaultCodeownersCacheTTL,
		maxEntries: DefaultCodeownersCacheMaxEntries,
		maxBytes:   MaxCodeownersCacheEntryBytes,
		now:        func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Get returns a defensive copy of the cached CodeownersMatchResult if present and unexpired.
func (c *CodeownersMatchCache) Get(key CodeownersMatchCacheKey) (*CodeownersMatchResult, bool) {
	if c == nil {
		return nil, false
	}
	normKey, ok := key.normalized()
	if !ok {
		return nil, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, exists := c.entries[normKey]
	if !exists {
		return nil, false
	}
	now := c.now()
	if now.After(entry.expiresAt) {
		delete(c.entries, normKey)
		return nil, false
	}
	entry.hits++
	entry.lastAccess = now
	return entry.value.Clone(), true
}

// Set stores an immutable copy of result under key, enforcing the < 10 KB size bound,
// finite TTL, and LFU eviction when at capacity. Returns the stored entry size in bytes.
func (c *CodeownersMatchCache) Set(key CodeownersMatchCacheKey, result *CodeownersMatchResult) (int, bool) {
	if c == nil || result == nil {
		return 0, false
	}
	normKey, ok := key.normalized()
	if !ok {
		return 0, false
	}

	stored := result.Clone()
	enforceCacheEntrySizeBound(stored, c.maxBytes)
	encoded, err := json.Marshal(stored)
	if err != nil || len(encoded) >= c.maxBytes {
		// Never cache oversized entries (>= 10 KB).
		return 0, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if existing, exists := c.entries[normKey]; exists {
		existing.value = stored
		existing.sizeBytes = len(encoded)
		existing.hits++
		existing.lastAccess = now
		existing.expiresAt = now.Add(c.ttl)
		return existing.sizeBytes, true
	}

	if len(c.entries) >= c.maxEntries {
		c.evictLocked(now)
	}

	c.entries[normKey] = &codeownersCacheEntry{
		value:      stored,
		sizeBytes:  len(encoded),
		hits:       1,
		lastAccess: now,
		expiresAt:  now.Add(c.ttl),
	}
	return len(encoded), true
}

// Len returns the current number of entries in the cache.
func (c *CodeownersMatchCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *CodeownersMatchCache) evictLocked(now time.Time) {
	// First purge any expired entries.
	for k, e := range c.entries {
		if now.After(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < c.maxEntries {
		return
	}

	// LFU eviction with oldest lastAccess as tie-breaker.
	var victimKey CodeownersMatchCacheKey
	var victim *codeownersCacheEntry
	for k, e := range c.entries {
		if victim == nil || e.hits < victim.hits || (e.hits == victim.hits && e.lastAccess.Before(victim.lastAccess)) {
			victimKey = k
			victim = e
		}
	}
	if victim != nil {
		delete(c.entries, victimKey)
	}
}
