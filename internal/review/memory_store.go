package review

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

type tenantKey struct {
	tenantID string
	id       string
}

type repoKey struct {
	tenantID string
	repoID   string
}

type sigKey struct {
	tenantID  string
	repoID    string
	commitOID string
}

type repoOwnerNameKey struct {
	tenantID  string
	ownerSlug string
	name      string
}

type orgPropKey struct {
	tenantID string
	orgID    string
	name     string
}

// MemoryStore is a thread-safe in-memory Store implementation for unit tests and local runs.
type MemoryStore struct {
	mu          sync.RWMutex
	prs         map[tenantKey]*PullRequest
	prNumbers   map[repoKey]int64
	reviews     map[tenantKey][]*Review
	comments    map[tenantKey][]*InlineComment
	signatures  map[sigKey]*CommitSignature
	repos       map[repoOwnerNameKey]*Repository
	orgPropDefs map[orgPropKey]*OrgPropertyDefinition
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		prs:         make(map[tenantKey]*PullRequest),
		prNumbers:   make(map[repoKey]int64),
		reviews:     make(map[tenantKey][]*Review),
		comments:    make(map[tenantKey][]*InlineComment),
		signatures:  make(map[sigKey]*CommitSignature),
		repos:       make(map[repoOwnerNameKey]*Repository),
		orgPropDefs: make(map[orgPropKey]*OrgPropertyDefinition),
	}
}

func clonePR(pr *PullRequest) *PullRequest {
	cp := *pr
	if pr.Reviewers != nil {
		cp.Reviewers = append([]PRReviewer(nil), pr.Reviewers...)
	}
	if pr.Assignees != nil {
		cp.Assignees = append([]PRAssignee(nil), pr.Assignees...)
	}
	if pr.Labels != nil {
		cp.Labels = append([]RepoLabel(nil), pr.Labels...)
	}
	return &cp
}

func (m *MemoryStore) countPRCommentsLocked(tenantID, prID string) int {
	k := tenantKey{tenantID: tenantID, id: prID}
	count := len(m.comments[k])
	for _, rv := range m.reviews[k] {
		if strings.TrimSpace(rv.Summary) != "" {
			count++
		}
	}
	return count
}

func (m *MemoryStore) NextPRNumber(_ context.Context, tenantID, repoID string) (int64, error) {
	if tenantID == "" || repoID == "" {
		return 0, fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := repoKey{tenantID: tenantID, repoID: repoID}
	m.prNumbers[k]++
	return m.prNumbers[k], nil
}

func (m *MemoryStore) CreatePullRequest(_ context.Context, pr *PullRequest) error {
	if pr == nil || pr.TenantID == "" || pr.ID == "" {
		return fmt.Errorf("%w: tenant_id and id are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: pr.TenantID, id: pr.ID}
	if _, exists := m.prs[k]; exists {
		return fmt.Errorf("%w: pull request %s already exists", ErrInvalidArgument, pr.ID)
	}
	m.prs[k] = clonePR(pr)
	rk := repoKey{tenantID: pr.TenantID, repoID: pr.RepoID}
	if pr.Number > m.prNumbers[rk] {
		m.prNumbers[rk] = pr.Number
	}
	return nil
}

func (m *MemoryStore) GetPullRequest(_ context.Context, tenantID, prID string) (*PullRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pr, ok := m.prs[tenantKey{tenantID: tenantID, id: prID}]
	if !ok {
		return nil, ErrNotFound
	}
	cp := clonePR(pr)
	cp.CommentCount = m.countPRCommentsLocked(pr.TenantID, pr.ID)
	return cp, nil
}

func (m *MemoryStore) GetPullRequestByNumber(_ context.Context, tenantID, repoID string, number int64) (*PullRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, pr := range m.prs {
		if pr.TenantID == tenantID && pr.RepoID == repoID && pr.Number == number {
			cp := clonePR(pr)
			cp.CommentCount = m.countPRCommentsLocked(pr.TenantID, pr.ID)
			return cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListPullRequests(_ context.Context, tenantID string, filter ListPRFilter) ([]*PullRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*PullRequest, 0)
	for _, pr := range m.prs {
		if pr.TenantID != tenantID {
			continue
		}
		if filter.RepoID != "" && pr.RepoID != filter.RepoID {
			continue
		}
		if filter.State != "" && pr.State != filter.State {
			continue
		}
		cp := clonePR(pr)
		cp.CommentCount = m.countPRCommentsLocked(pr.TenantID, pr.ID)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Number != out[j].Number {
			return out[i].Number > out[j].Number
		}
		return out[i].ID > out[j].ID
	})
	if filter.Offset > 0 {
		if filter.Offset >= len(out) {
			return []*PullRequest{}, nil
		}
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (m *MemoryStore) ListRecentPullRequests(_ context.Context, tenantID string, filter ListRecentPRsFilter) ([]*RecentPullRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}

	byID := make(map[string]*Repository)
	byFullName := make(map[string]*Repository)
	byName := make(map[string]*Repository)
	nameCounts := make(map[string]int)
	for _, r := range m.repos {
		if r.TenantID != tenantID {
			continue
		}
		if r.ID != "" {
			byID[r.ID] = r
		}
		fullName := strings.ToLower(r.OwnerSlug + "/" + r.Name)
		byFullName[fullName] = r
		lowerName := strings.ToLower(r.Name)
		nameCounts[lowerName]++
		if nameCounts[lowerName] == 1 {
			byName[lowerName] = r
		} else {
			delete(byName, lowerName)
		}
	}

	var repoIDSet map[string]struct{}
	if len(filter.RepoIDs) > 0 {
		repoIDSet = make(map[string]struct{}, len(filter.RepoIDs))
		for _, rid := range filter.RepoIDs {
			trimmed := strings.TrimSpace(rid)
			if trimmed != "" {
				repoIDSet[trimmed] = struct{}{}
				repoIDSet[strings.ToLower(trimmed)] = struct{}{}
			}
		}
	}

	out := make([]*RecentPullRequest, 0)
	for _, pr := range m.prs {
		if pr.TenantID != tenantID {
			continue
		}
		if !filter.IncludeAllStates && !pr.State.IsOpenLike() {
			continue
		}
		repo := byID[pr.RepoID]
		if repo == nil {
			repo = byFullName[strings.ToLower(pr.RepoID)]
		}
		if repo == nil {
			repo = byName[strings.ToLower(pr.RepoID)]
		}

		if filter.PublicOnly {
			if repo == nil || repo.Visibility != RepoVisibilityPublic {
				continue
			}
		}

		if repoIDSet != nil {
			matched := false
			if _, ok := repoIDSet[pr.RepoID]; ok {
				matched = true
			} else if _, ok := repoIDSet[strings.ToLower(pr.RepoID)]; ok {
				matched = true
			} else if repo != nil {
				if _, ok := repoIDSet[repo.ID]; ok {
					matched = true
				} else if _, ok := repoIDSet[strings.ToLower(repo.OwnerSlug+"/"+repo.Name)]; ok {
					matched = true
				}
			}
			if !matched {
				continue
			}
		}

		item := &RecentPullRequest{
			PullRequest: *clonePR(pr),
		}
		item.CommentCount = m.countPRCommentsLocked(pr.TenantID, pr.ID)
		if repo != nil {
			item.OwnerSlug = repo.OwnerSlug
			item.RepoName = repo.Name
			item.RepoFullName = repo.OwnerSlug + "/" + repo.Name
		} else if idx := strings.LastIndex(pr.RepoID, "/"); idx > 0 {
			item.OwnerSlug = pr.RepoID[:idx]
			item.RepoName = pr.RepoID[idx+1:]
			item.RepoFullName = pr.RepoID
		} else {
			item.RepoName = pr.RepoID
			item.RepoFullName = pr.RepoID
		}
		out = append(out, item)
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if out[i].Number != out[j].Number {
			return out[i].Number > out[j].Number
		}
		return out[i].ID > out[j].ID
	})

	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) ListOpenByRepo(_ context.Context, tenantID, repoID string) ([]*PullRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*PullRequest, 0)
	for _, pr := range m.prs {
		if pr.TenantID == tenantID && pr.RepoID == repoID && pr.State.IsOpenLike() {
			out = append(out, clonePR(pr))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Number < out[j].Number
	})
	return out, nil
}

func (m *MemoryStore) ListByStack(_ context.Context, tenantID, stackID string) ([]*PullRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*PullRequest, 0)
	for _, pr := range m.prs {
		if pr.TenantID == tenantID && pr.StackID == stackID && stackID != "" {
			out = append(out, clonePR(pr))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StackPosition != out[j].StackPosition {
			return out[i].StackPosition < out[j].StackPosition
		}
		return out[i].Number < out[j].Number
	})
	return out, nil
}

func (m *MemoryStore) GetPullRequestsByIDs(_ context.Context, tenantID string, prIDs []string) ([]*PullRequest, error) {
	if len(prIDs) == 0 {
		return []*PullRequest{}, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := make(map[string]struct{}, len(prIDs))
	out := make([]*PullRequest, 0, len(prIDs))
	for _, id := range prIDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if pr, ok := m.prs[tenantKey{tenantID: tenantID, id: id}]; ok {
			out = append(out, clonePR(pr))
		}
	}
	return out, nil
}

func (m *MemoryStore) UpdatePullRequest(_ context.Context, pr *PullRequest) error {
	if pr == nil || pr.TenantID == "" || pr.ID == "" {
		return fmt.Errorf("%w: tenant_id and id are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: pr.TenantID, id: pr.ID}
	existing, ok := m.prs[k]
	if !ok {
		return ErrNotFound
	}
	updated := clonePR(pr)
	updated.ReviewStateRev = existing.ReviewStateRev
	m.prs[k] = updated
	return nil
}

func (m *MemoryStore) IncrementReviewStateRev(_ context.Context, tenantID, prID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	pr, ok := m.prs[k]
	if !ok {
		return 0, ErrNotFound
	}
	pr.ReviewStateRev++
	return pr.ReviewStateRev, nil
}

func cloneReview(r *Review) *Review {
	cp := *r
	if r.DismissedAt != nil {
		t := *r.DismissedAt
		cp.DismissedAt = &t
	}
	return &cp
}

func (m *MemoryStore) CreateReview(_ context.Context, rev *Review) error {
	if rev == nil || rev.TenantID == "" || rev.PullRequestID == "" {
		return fmt.Errorf("%w: tenant_id and pull_request_id are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: rev.TenantID, id: rev.PullRequestID}
	if _, ok := m.prs[k]; !ok {
		return ErrNotFound
	}
	m.reviews[k] = append(m.reviews[k], cloneReview(rev))
	return nil
}

func (m *MemoryStore) GetReview(_ context.Context, tenantID, prID, reviewID string) (*Review, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	for _, r := range m.reviews[k] {
		if r.ID == reviewID {
			return cloneReview(r), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListReviews(_ context.Context, tenantID, prID string) ([]*Review, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	list := m.reviews[k]
	out := make([]*Review, len(list))
	for i, r := range list {
		out[i] = cloneReview(r)
	}
	return out, nil
}

func (m *MemoryStore) ListReviewsByPRIDs(_ context.Context, tenantID string, prIDs []string) (map[string][]*Review, error) {
	out := make(map[string][]*Review, len(prIDs))
	if len(prIDs) == 0 {
		return out, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, prID := range prIDs {
		if _, seen := out[prID]; seen {
			continue
		}
		list := m.reviews[tenantKey{tenantID: tenantID, id: prID}]
		cloned := make([]*Review, len(list))
		for i, r := range list {
			cloned[i] = cloneReview(r)
		}
		out[prID] = cloned
	}
	return out, nil
}

func (m *MemoryStore) DismissReview(_ context.Context, tenantID, prID, reviewID, dismissedBy, reason string, dismissedAt time.Time) (*Review, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	for _, r := range m.reviews[k] {
		if r.ID == reviewID {
			t := dismissedAt
			r.DismissedBy = dismissedBy
			r.DismissedAt = &t
			r.DismissalReason = reason
			return cloneReview(r), nil
		}
	}
	return nil, ErrNotFound
}

func cloneInlineComment(c *InlineComment) *InlineComment {
	cp := *c
	if c.ResolvedAt != nil {
		t := *c.ResolvedAt
		cp.ResolvedAt = &t
	}
	if c.UpdatedAt != nil {
		t := *c.UpdatedAt
		cp.UpdatedAt = &t
	}
	return &cp
}

func (m *MemoryStore) CreateInlineComment(_ context.Context, comment *InlineComment) error {
	if comment == nil || comment.TenantID == "" || comment.PullRequestID == "" {
		return fmt.Errorf("%w: tenant_id and pull_request_id are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: comment.TenantID, id: comment.PullRequestID}
	if _, ok := m.prs[k]; !ok {
		return ErrNotFound
	}
	m.comments[k] = append(m.comments[k], cloneInlineComment(comment))
	return nil
}

func (m *MemoryStore) GetInlineComment(_ context.Context, tenantID, prID, commentID string) (*InlineComment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	for _, c := range m.comments[k] {
		if c.ID == commentID {
			cp := *c
			if c.UpdatedAt != nil {
				t := *c.UpdatedAt
				cp.UpdatedAt = &t
			}
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) UpdateInlineComment(_ context.Context, comment *InlineComment) error {
	if comment == nil || comment.TenantID == "" || comment.PullRequestID == "" || comment.ID == "" {
		return fmt.Errorf("%w: tenant_id, pull_request_id, and id are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: comment.TenantID, id: comment.PullRequestID}
	list := m.comments[k]
	for i, existing := range list {
		if existing.ID == comment.ID {
			cp := *comment
			if comment.UpdatedAt != nil {
				t := *comment.UpdatedAt
				cp.UpdatedAt = &t
			}
			list[i] = &cp
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemoryStore) DeleteInlineComment(_ context.Context, tenantID, prID, commentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	list := m.comments[k]
	for i, existing := range list {
		if existing.ID == commentID {
			m.comments[k] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemoryStore) ListInlineComments(_ context.Context, tenantID, prID string) ([]*InlineComment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	list := m.comments[k]
	out := make([]*InlineComment, len(list))
	for i, c := range list {
		out[i] = cloneInlineComment(c)
	}
	return out, nil
}

func (m *MemoryStore) ListInlineCommentsByPRIDs(_ context.Context, tenantID string, prIDs []string) (map[string][]*InlineComment, error) {
	out := make(map[string][]*InlineComment, len(prIDs))
	if len(prIDs) == 0 {
		return out, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, prID := range prIDs {
		if _, seen := out[prID]; seen {
			continue
		}
		list := m.comments[tenantKey{tenantID: tenantID, id: prID}]
		cloned := make([]*InlineComment, len(list))
		for i, c := range list {
			cloned[i] = cloneInlineComment(c)
		}
		out[prID] = cloned
	}
	return out, nil
}

func (m *MemoryStore) SetThreadResolved(_ context.Context, tenantID, prID, threadID string, resolved bool, resolvedBy string, resolvedAt *time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	list := m.comments[k]
	updated := 0
	for _, c := range list {
		if c.ThreadID == threadID {
			c.Resolved = resolved
			if resolved {
				c.ResolvedBy = resolvedBy
				if resolvedAt != nil {
					t := *resolvedAt
					c.ResolvedAt = &t
				} else {
					c.ResolvedAt = nil
				}
			} else {
				c.ResolvedBy = ""
				c.ResolvedByUsername = ""
				c.ResolvedAt = nil
			}
			updated++
		}
	}
	if updated == 0 {
		return 0, ErrNotFound
	}
	return updated, nil
}

func (m *MemoryStore) MarkCommentsOutdated(_ context.Context, tenantID, prID, activeCommitOID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID: tenantID, id: prID}
	list := m.comments[k]
	updated := 0
	for _, c := range list {
		if c.FilePath != "" && c.CommitOID != "" && c.CommitOID != activeCommitOID && !c.Outdated {
			c.Outdated = true
			updated++
		}
	}
	return updated, nil
}

func (m *MemoryStore) UpsertCommitSignature(_ context.Context, sig *CommitSignature) error {
	if sig == nil || sig.TenantID == "" || sig.RepoID == "" || sig.CommitOID == "" {
		return fmt.Errorf("%w: tenant_id, repo_id, and commit_oid are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *sig
	m.signatures[sigKey{tenantID: sig.TenantID, repoID: sig.RepoID, commitOID: sig.CommitOID}] = &cp
	return nil
}

func (m *MemoryStore) GetCommitSignature(_ context.Context, tenantID, repoID, commitOID string) (*CommitSignature, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sig, ok := m.signatures[sigKey{tenantID: tenantID, repoID: repoID, commitOID: commitOID}]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *sig
	return &cp, nil
}

func (m *MemoryStore) GetCommitSignaturesByCommits(_ context.Context, tenantID string, keys []CommitSignatureKey) (map[CommitSignatureKey]*CommitSignature, error) {
	out := make(map[CommitSignatureKey]*CommitSignature, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, k := range keys {
		if sig, ok := m.signatures[sigKey{tenantID: tenantID, repoID: k.RepoID, commitOID: k.CommitOID}]; ok {
			cp := *sig
			out[k] = &cp
		}
	}
	return out, nil
}

func (m *MemoryStore) UpsertRepository(_ context.Context, repo *Repository) error {
	if repo == nil || repo.TenantID == "" || repo.ID == "" || repo.OwnerSlug == "" || repo.Name == "" {
		return fmt.Errorf("%w: tenant_id, id, owner_slug, and name are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := repoOwnerNameKey{
		tenantID:  repo.TenantID,
		ownerSlug: strings.ToLower(repo.OwnerSlug),
		name:      strings.ToLower(repo.Name),
	}
	m.repos[k] = cloneRepository(repo)
	return nil
}

func (m *MemoryStore) CreateRepository(_ context.Context, repo *Repository) error {
	if repo == nil || repo.TenantID == "" || repo.ID == "" || repo.OwnerSlug == "" || repo.Name == "" {
		return fmt.Errorf("%w: tenant_id, id, owner_slug, and name are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := repoOwnerNameKey{
		tenantID:  repo.TenantID,
		ownerSlug: strings.ToLower(repo.OwnerSlug),
		name:      strings.ToLower(repo.Name),
	}
	if _, exists := m.repos[k]; exists {
		return fmt.Errorf("%w: repository %s/%s already exists", ErrConflict, k.ownerSlug, k.name)
	}
	m.repos[k] = cloneRepository(repo)
	return nil
}

func (m *MemoryStore) UpdateRepository(_ context.Context, tenantID, oldOwnerSlug, oldName string, repo *Repository) error {
	if repo == nil || tenantID == "" || oldOwnerSlug == "" || oldName == "" || repo.OwnerSlug == "" || repo.Name == "" {
		return fmt.Errorf("%w: tenant_id, owner_slug, and name are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	oldKey := repoOwnerNameKey{
		tenantID:  tenantID,
		ownerSlug: strings.ToLower(oldOwnerSlug),
		name:      strings.ToLower(oldName),
	}
	if _, ok := m.repos[oldKey]; !ok {
		return ErrNotFound
	}
	newKey := repoOwnerNameKey{
		tenantID:  tenantID,
		ownerSlug: strings.ToLower(repo.OwnerSlug),
		name:      strings.ToLower(repo.Name),
	}
	if newKey != oldKey {
		if _, exists := m.repos[newKey]; exists {
			return fmt.Errorf("%w: repository %s/%s already exists", ErrConflict, newKey.ownerSlug, newKey.name)
		}
		delete(m.repos, oldKey)
	}
	m.repos[newKey] = cloneRepository(repo)
	return nil
}

func (m *MemoryStore) DeleteRepository(_ context.Context, tenantID, ownerSlug, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := repoOwnerNameKey{
		tenantID:  tenantID,
		ownerSlug: strings.ToLower(ownerSlug),
		name:      strings.ToLower(name),
	}
	if _, ok := m.repos[k]; !ok {
		return ErrNotFound
	}
	delete(m.repos, k)
	return nil
}

func (m *MemoryStore) DeleteRepositoriesByOrg(_ context.Context, tenantID, orgSlug string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	targetOrg := strings.ToLower(strings.TrimSpace(orgSlug))
	deleted := 0
	for k := range m.repos {
		if k.tenantID == tenantID && k.ownerSlug == targetOrg {
			delete(m.repos, k)
			deleted++
		}
	}
	return deleted, nil
}

func (m *MemoryStore) MoveRepositoriesByOrg(_ context.Context, tenantID, oldOrgPath, newOrgPath string) ([]*Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	oldPrefix := strings.ToLower(strings.Trim(strings.TrimSpace(oldOrgPath), "/"))
	newPrefix := strings.ToLower(strings.Trim(strings.TrimSpace(newOrgPath), "/"))
	if oldPrefix == "" || newPrefix == "" || oldPrefix == newPrefix {
		return nil, nil
	}
	type moveItem struct {
		oldKey repoOwnerNameKey
		repo   *Repository
	}
	var toMove []moveItem
	for k, r := range m.repos {
		if k.tenantID != tenantID {
			continue
		}
		if k.ownerSlug == oldPrefix || strings.HasPrefix(k.ownerSlug, oldPrefix+"/") {
			toMove = append(toMove, moveItem{oldKey: k, repo: r})
		}
	}
	moved := make([]*Repository, 0, len(toMove))
	for _, item := range toMove {
		delete(m.repos, item.oldKey)
		suffix := strings.TrimPrefix(item.oldKey.ownerSlug, oldPrefix)
		updatedOwner := newPrefix + suffix
		item.repo.OwnerSlug = updatedOwner
		item.repo.FullName = updatedOwner + "/" + item.repo.Name
		newKey := repoOwnerNameKey{
			tenantID:  tenantID,
			ownerSlug: updatedOwner,
			name:      item.oldKey.name,
		}
		m.repos[newKey] = item.repo
		moved = append(moved, cloneRepository(item.repo))
	}
	return moved, nil
}

func (m *MemoryStore) GetRepositoryByOwnerName(_ context.Context, tenantID, ownerSlug, name string) (*Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k := repoOwnerNameKey{
		tenantID:  tenantID,
		ownerSlug: strings.ToLower(ownerSlug),
		name:      strings.ToLower(name),
	}
	repo, ok := m.repos[k]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneRepository(repo), nil
}

func (m *MemoryStore) GetRepositoryByCoreKeys(_ context.Context, tenantID, coreTenantID, coreRepoID string) (*Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ct := strings.TrimSpace(coreTenantID)
	cr := strings.TrimSpace(coreRepoID)
	for _, r := range m.repos {
		if r.TenantID != tenantID {
			continue
		}
		if (r.CoreTenantID == ct && r.CoreRepoID == cr) ||
			(strings.EqualFold(r.OwnerSlug, ct) && strings.EqualFold(r.Name, cr)) {
			return cloneRepository(r), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) ListRepositories(_ context.Context, tenantID string, filter ListReposFilter) ([]*Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(filter.Query))
	langFilter := strings.ToLower(strings.TrimSpace(filter.Language))
	ownerSlug := strings.ToLower(strings.TrimSpace(filter.OwnerSlug))

	out := make([]*Repository, 0)
	for _, r := range m.repos {
		if r.TenantID != tenantID {
			continue
		}
		if filter.OwnerType != "" && r.OwnerType != filter.OwnerType {
			continue
		}
		if ownerSlug != "" {
			rOwner := strings.ToLower(r.OwnerSlug)
			if filter.IncludeSubOrgs {
				if rOwner != ownerSlug && !strings.HasPrefix(rOwner, ownerSlug+"/") {
					continue
				}
			} else if rOwner != ownerSlug {
				continue
			}
		}
		if filter.Visibility != "" && r.Visibility != filter.Visibility {
			continue
		}
		if q != "" && !repoMatchesQuery(r, q) {
			continue
		}
		if langFilter != "" && !repoMatchesLanguage(r, langFilter) {
			continue
		}
		out = append(out, cloneRepository(r))
	}

	sortRepositories(out, filter.Sort)

	if filter.Offset > 0 {
		if filter.Offset >= len(out) {
			return []*Repository{}, nil
		}
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (m *MemoryStore) ListRepositoriesNeedingLanguageBackfill(_ context.Context, limit int) ([]*Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*Repository, 0)
	for _, r := range m.repos {
		if len(r.Languages) == 0 {
			out = append(out, cloneRepository(r))
		}
	}
	sortRepositories(out, "updated")
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) UpdateRepositoryLanguages(_ context.Context, tenantID, repoID string, languages map[string]int64, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, r := range m.repos {
		if r.TenantID == tenantID && r.ID == repoID {
			cp := make(map[string]int64, len(languages))
			for k, v := range languages {
				if v > 0 {
					cp[k] = v
				}
			}
			r.Languages = cp
			r.UpdatedAt = updatedAt
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemoryStore) CreateOrgPropertyDefinition(_ context.Context, def *OrgPropertyDefinition) error {
	if def == nil || def.TenantID == "" || def.ID == "" || def.OrgID == "" || def.Name == "" {
		return fmt.Errorf("%w: tenant_id, id, org_id, and name are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := orgPropKey{
		tenantID: def.TenantID,
		orgID:    def.OrgID,
		name:     strings.ToLower(def.Name),
	}
	if _, exists := m.orgPropDefs[k]; exists {
		return fmt.Errorf("%w: property %q already exists on org %q", ErrConflict, k.name, k.orgID)
	}
	m.orgPropDefs[k] = cloneOrgPropertyDefinition(def)
	return nil
}

func (m *MemoryStore) GetOrgPropertyDefinition(_ context.Context, tenantID, orgID, name string) (*OrgPropertyDefinition, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k := orgPropKey{
		tenantID: tenantID,
		orgID:    orgID,
		name:     strings.ToLower(strings.TrimSpace(name)),
	}
	def, ok := m.orgPropDefs[k]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneOrgPropertyDefinition(def), nil
}

func (m *MemoryStore) ListOrgPropertyDefinitions(_ context.Context, tenantID string, orgIDs []string) ([]*OrgPropertyDefinition, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(orgIDs) == 0 {
		return []*OrgPropertyDefinition{}, nil
	}
	want := make(map[string]struct{}, len(orgIDs))
	for _, oid := range orgIDs {
		want[oid] = struct{}{}
	}
	out := make([]*OrgPropertyDefinition, 0)
	for k, def := range m.orgPropDefs {
		if k.tenantID != tenantID {
			continue
		}
		if _, ok := want[k.orgID]; !ok {
			continue
		}
		out = append(out, cloneOrgPropertyDefinition(def))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OrgID != out[j].OrgID {
			return out[i].OrgID < out[j].OrgID
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *MemoryStore) UpdateOrgPropertyDefinition(_ context.Context, def *OrgPropertyDefinition) error {
	if def == nil || def.TenantID == "" || def.OrgID == "" || def.Name == "" {
		return fmt.Errorf("%w: tenant_id, org_id, and name are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := orgPropKey{
		tenantID: def.TenantID,
		orgID:    def.OrgID,
		name:     strings.ToLower(def.Name),
	}
	if _, ok := m.orgPropDefs[k]; !ok {
		return ErrNotFound
	}
	m.orgPropDefs[k] = cloneOrgPropertyDefinition(def)
	return nil
}

func (m *MemoryStore) DeleteOrgPropertyDefinition(_ context.Context, tenantID, orgID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := orgPropKey{
		tenantID: tenantID,
		orgID:    orgID,
		name:     strings.ToLower(strings.TrimSpace(name)),
	}
	if _, ok := m.orgPropDefs[k]; !ok {
		return ErrNotFound
	}
	delete(m.orgPropDefs, k)
	return nil
}

func (m *MemoryStore) UpdateRepositoryCustomProperties(_ context.Context, tenantID, ownerSlug, name string, props map[string]string, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := repoOwnerNameKey{
		tenantID:  tenantID,
		ownerSlug: strings.ToLower(ownerSlug),
		name:      strings.ToLower(name),
	}
	r, ok := m.repos[k]
	if !ok {
		return ErrNotFound
	}
	r.CustomProperties = cloneStringMap(props)
	r.UpdatedAt = updatedAt
	return nil
}

func repoMatchesQuery(r *Repository, q string) bool {
	if strings.Contains(strings.ToLower(r.Name), q) || strings.Contains(strings.ToLower(r.Description), q) {
		return true
	}
	for _, t := range r.Topics {
		if strings.Contains(strings.ToLower(t), q) {
			return true
		}
	}
	return false
}

func repoMatchesLanguage(r *Repository, lang string) bool {
	for k, v := range r.Languages {
		if v > 0 && strings.EqualFold(k, lang) {
			return true
		}
	}
	return false
}

func sortRepositories(repos []*Repository, sortBy string) {
	sort.Slice(repos, func(i, j int) bool {
		switch sortBy {
		case "name":
			return strings.ToLower(repos[i].Name) < strings.ToLower(repos[j].Name)
		case "stars":
			if repos[i].StarCount != repos[j].StarCount {
				return repos[i].StarCount > repos[j].StarCount
			}
			return repos[i].UpdatedAt.After(repos[j].UpdatedAt)
		default: // "updated"
			if !repos[i].UpdatedAt.Equal(repos[j].UpdatedAt) {
				return repos[i].UpdatedAt.After(repos[j].UpdatedAt)
			}
			return strings.ToLower(repos[i].Name) < strings.ToLower(repos[j].Name)
		}
	})
}
