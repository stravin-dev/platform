package review

import (
	"context"
	"strings"
	"sync"
	"time"
)

const (
	principalIDPrefix       = "usr_"
	usernameCacheTTL        = 60 * time.Second
	usernameCacheMaxEntries = 1024
)

type cachedUsername struct {
	username  string
	expiresAt time.Time
}

type usernameCache struct {
	mu      sync.RWMutex
	entries map[string]cachedUsername
}

func newUsernameCache() *usernameCache {
	return &usernameCache{
		entries: make(map[string]cachedUsername),
	}
}

func (c *usernameCache) get(key string, now time.Time) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		return "", false
	}
	return entry.username, true
}

func (c *usernameCache) set(key, username string, now time.Time) {
	if c == nil || username == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= usernameCacheMaxEntries {
		// Evict expired entries first; if still at capacity, reset map.
		// shortcut: map reset on max-size eviction, upgrade to LRU if >1024 hot authors per minute.
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= usernameCacheMaxEntries {
			c.entries = make(map[string]cachedUsername)
		}
	}
	c.entries[key] = cachedUsername{
		username:  username,
		expiresAt: now.Add(usernameCacheTTL),
	}
}

// WithPrincipalResolver attaches a PrincipalResolver used to resolve usr_<uuid> IDs to public usernames.
func WithPrincipalResolver(r PrincipalResolver) ServiceOption {
	return func(s *Service) { s.principalResolver = r }
}

func (s *Service) effectivePrincipalResolver() PrincipalResolver {
	if s.principalResolver != nil {
		return s.principalResolver
	}
	if r, ok := s.orgAuthorizer.(PrincipalResolver); ok {
		return r
	}
	return nil
}

func isPrincipalID(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), principalIDPrefix)
}

// resolveUsernames resolves unique usr_<uuid> principal IDs to public usernames via stravin-auth.
// Only Username is extracted; email and private principal fields are never returned.
// Fails open on lookup errors so responses remain available if stravin-auth is unreachable.
func (s *Service) resolveUsernames(ctx context.Context, tenantID string, rawIDs []string) map[string]string {
	resolver := s.effectivePrincipalResolver()
	if resolver == nil || len(rawIDs) == 0 {
		return nil
	}

	resolved := make(map[string]string)
	seen := make(map[string]struct{}, len(rawIDs))
	now := s.now()

	for _, raw := range rawIDs {
		pid := strings.TrimSpace(raw)
		if !isPrincipalID(pid) {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}

		cacheKey := tenantID + "\x00" + pid
		if username, ok := s.usernameCache.get(cacheKey, now); ok {
			resolved[pid] = username
			continue
		}

		ident, err := resolver.ResolvePrincipal(ctx, tenantID, pid, "")
		if err != nil {
			continue
		}
		if username := strings.TrimSpace(ident.Username); username != "" {
			s.usernameCache.set(cacheKey, username, now)
			resolved[pid] = username
		}
	}
	return resolved
}

func (s *Service) enrichPullRequest(ctx context.Context, tenantID string, pr *PullRequest) {
	if pr == nil {
		return
	}
	s.enrichPullRequests(ctx, tenantID, []*PullRequest{pr})
}

func (s *Service) enrichPullRequests(ctx context.Context, tenantID string, prs []*PullRequest) {
	if len(prs) == 0 {
		return
	}
	ids := make([]string, 0, len(prs))
	for _, pr := range prs {
		if pr != nil && pr.AuthorUsername == "" && isPrincipalID(pr.AuthorID) {
			ids = append(ids, pr.AuthorID)
		}
	}
	if len(ids) == 0 {
		return
	}
	resolved := s.resolveUsernames(ctx, tenantID, ids)
	for _, pr := range prs {
		if pr != nil && pr.AuthorUsername == "" {
			if username := resolved[strings.TrimSpace(pr.AuthorID)]; username != "" {
				pr.AuthorUsername = username
			}
		}
	}
}

func (s *Service) enrichRecentPullRequests(ctx context.Context, tenantID string, prs []*RecentPullRequest) {
	if len(prs) == 0 {
		return
	}
	ids := make([]string, 0, len(prs))
	for _, pr := range prs {
		if pr != nil && pr.AuthorUsername == "" && isPrincipalID(pr.AuthorID) {
			ids = append(ids, pr.AuthorID)
		}
	}
	if len(ids) == 0 {
		return
	}
	resolved := s.resolveUsernames(ctx, tenantID, ids)
	for _, pr := range prs {
		if pr != nil && pr.AuthorUsername == "" {
			if username := resolved[strings.TrimSpace(pr.AuthorID)]; username != "" {
				pr.AuthorUsername = username
			}
		}
	}
}

func (s *Service) enrichReview(ctx context.Context, tenantID string, rev *Review) {
	if rev == nil {
		return
	}
	s.enrichReviews(ctx, tenantID, []*Review{rev})
}

func (s *Service) enrichReviews(ctx context.Context, tenantID string, reviews []*Review) {
	if len(reviews) == 0 {
		return
	}
	ids := make([]string, 0, len(reviews))
	for _, rev := range reviews {
		if rev != nil && rev.ReviewerUsername == "" && isPrincipalID(rev.ReviewerID) {
			ids = append(ids, rev.ReviewerID)
		}
	}
	if len(ids) == 0 {
		return
	}
	resolved := s.resolveUsernames(ctx, tenantID, ids)
	for _, rev := range reviews {
		if rev != nil && rev.ReviewerUsername == "" {
			if username := resolved[strings.TrimSpace(rev.ReviewerID)]; username != "" {
				rev.ReviewerUsername = username
			}
		}
	}
}

func (s *Service) enrichInlineComment(ctx context.Context, tenantID string, comment *InlineComment) {
	if comment == nil {
		return
	}
	s.enrichInlineComments(ctx, tenantID, []*InlineComment{comment})
}

func (s *Service) enrichInlineComments(ctx context.Context, tenantID string, comments []*InlineComment) {
	if len(comments) == 0 {
		return
	}
	ids := make([]string, 0, len(comments))
	for _, c := range comments {
		if c == nil {
			continue
		}
		if c.AuthorUsername == "" && isPrincipalID(c.AuthorID) {
			ids = append(ids, c.AuthorID)
		}
		if c.ResolvedByUsername == "" && isPrincipalID(c.ResolvedBy) {
			ids = append(ids, c.ResolvedBy)
		}
	}
	if len(ids) == 0 {
		return
	}
	resolved := s.resolveUsernames(ctx, tenantID, ids)
	for _, c := range comments {
		if c == nil {
			continue
		}
		if c.AuthorUsername == "" {
			if username := resolved[strings.TrimSpace(c.AuthorID)]; username != "" {
				c.AuthorUsername = username
			}
		}
		if c.ResolvedByUsername == "" {
			if username := resolved[strings.TrimSpace(c.ResolvedBy)]; username != "" {
				c.ResolvedByUsername = username
			}
		}
	}
}
