package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/index"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/tenant"
)

const (
	defaultUnifiedSearchLimit = 30
	maxUnifiedSearchLimit     = 100
	maxActionsFanoutRepos     = 15
	maxCommitsFanoutRepos     = 5
)

// ParsedSearchQualifiers holds structured qualifiers extracted from a unified search query.
type ParsedSearchQualifiers struct {
	Text   string   `json:"text"`
	Terms  []string `json:"-"`
	Repo   string   `json:"repo,omitempty"`
	Org    string   `json:"org,omitempty"`
	Lang   string   `json:"lang,omitempty"`
	Path   string   `json:"path,omitempty"`
	Branch string   `json:"branch,omitempty"`
	State  string   `json:"state,omitempty"`
	Status string   `json:"status,omitempty"`
	Type   string   `json:"type,omitempty"`
}

// UnifiedSearchCounts reports the matched item count for each entity category.
type UnifiedSearchCounts struct {
	Code          int `json:"code"`
	PullRequests  int `json:"pull_requests"`
	Actions       int `json:"actions"`
	Repositories  int `json:"repositories"`
	Commits       int `json:"commits"`
	Organizations int `json:"organizations"`
	Users         int `json:"users"`
}

// SearchCommit represents a matched commit annotated with repository coordinates.
type SearchCommit struct {
	RepoFullName string `json:"repo_full_name"`
	OwnerSlug    string `json:"owner_slug"`
	RepoName     string `json:"repo_name"`
	OID          string `json:"oid"`
	ShortOID     string `json:"short_oid"`
	Subject      string `json:"subject"`
	AuthorName   string `json:"author_name"`
	AuthorEmail  string `json:"author_email,omitempty"`
	AuthorTime   string `json:"author_time"`
}

// SearchOrganization represents a matched organization in unified search results.
type SearchOrganization struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	FullPath    string `json:"full_path"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

// UnifiedSearchResponse is returned by GET /api/v1/search.
type UnifiedSearchResponse struct {
	Query         string                      `json:"query"`
	Parsed        ParsedSearchQualifiers      `json:"parsed"`
	TookMs        int64                       `json:"took_ms"`
	Counts        UnifiedSearchCounts         `json:"counts"`
	Code          []index.CodeSearchHit       `json:"code"`
	PullRequests  []*review.RecentPullRequest `json:"pull_requests"`
	Actions       []*run.WorkflowRun          `json:"actions"`
	Repositories  []*review.Repository        `json:"repositories"`
	Commits       []SearchCommit              `json:"commits"`
	Organizations []SearchOrganization        `json:"organizations"`
	Users         []auth.PublicUserSummary    `json:"users"`
}

// ParseSearchQuery extracts inline qualifiers (repo:, org:, lang:, path:, branch:, state:, status:, type:)
// and returns the remaining free-text terms.
func ParseSearchQuery(raw string, explicitType string) ParsedSearchQualifiers {
	tokens := tokenizeSearchQuery(raw)
	var parsed ParsedSearchQualifiers
	terms := make([]string, 0, len(tokens))

	for _, tok := range tokens {
		key, val, ok := splitQualifier(tok)
		if !ok {
			if tok != "" {
				terms = append(terms, tok)
			}
			continue
		}
		switch key {
		case "repo":
			parsed.Repo = strings.Trim(val, "/")
		case "org", "owner":
			parsed.Org = strings.Trim(val, "/")
		case "lang", "language":
			parsed.Lang = strings.ToLower(val)
		case "path":
			parsed.Path = val
		case "branch", "ref":
			parsed.Branch = strings.TrimPrefix(val, "refs/heads/")
		case "state":
			parsed.State = strings.ToLower(val)
		case "status":
			parsed.Status = normalizeActionStatusQualifier(val)
		case "type", "is":
			if t := normalizeSearchCategory(val); t != "" {
				parsed.Type = t
			} else if key == "is" {
				lower := strings.ToLower(val)
				if lower == "open" || lower == "closed" || lower == "merged" || lower == "draft" {
					parsed.State = lower
				} else {
					terms = append(terms, tok)
				}
			} else {
				terms = append(terms, tok)
			}
		default:
			terms = append(terms, tok)
		}
	}

	if parsed.Type == "" {
		if t := normalizeSearchCategory(explicitType); t != "" {
			parsed.Type = t
		}
	}
	parsed.Terms = terms
	parsed.Text = strings.Join(terms, " ")
	return parsed
}

func tokenizeSearchQuery(raw string) []string {
	var tokens []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') {
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func splitQualifier(tok string) (key, val string, ok bool) {
	idx := strings.IndexByte(tok, ':')
	if idx <= 0 || idx >= len(tok)-1 {
		return "", "", false
	}
	key = strings.ToLower(strings.TrimSpace(tok[:idx]))
	val = strings.TrimSpace(tok[idx+1:])
	if val == "" {
		return "", "", false
	}
	return key, val, true
}

func normalizeSearchCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "code":
		return "code"
	case "prs", "pr", "pull_requests", "pull-requests", "pulls":
		return "prs"
	case "actions", "runs", "workflows":
		return "actions"
	case "repos", "repo", "repositories":
		return "repos"
	case "commits", "commit":
		return "commits"
	case "orgs", "org", "organizations":
		return "orgs"
	case "users", "user":
		return "users"
	default:
		return ""
	}
}

func normalizeActionStatusQualifier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "passed", "success", "succeeded":
		return "passed"
	case "failed", "failure", "error":
		return "failed"
	case "running", "in_progress", "in-progress":
		return "running"
	case "queued", "pending":
		return "queued"
	case "cancelled", "canceled":
		return "cancelled"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func (h *Handler) handleUnifiedSearch(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rawQ := strings.TrimSpace(r.URL.Query().Get("q"))
	explicitType := strings.TrimSpace(r.URL.Query().Get("type"))
	parsed := ParseSearchQuery(rawQ, explicitType)

	limit := defaultUnifiedSearchLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
			if n > maxUnifiedSearchLimit {
				n = maxUnifiedSearchLimit
			}
			limit = n
		}
	}

	resp := UnifiedSearchResponse{
		Query:         rawQ,
		Parsed:        parsed,
		Code:          []index.CodeSearchHit{},
		PullRequests:  []*review.RecentPullRequest{},
		Actions:       []*run.WorkflowRun{},
		Repositories:  []*review.Repository{},
		Commits:       []SearchCommit{},
		Organizations: []SearchOrganization{},
		Users:         []auth.PublicUserSummary{},
	}

	if rawQ == "" {
		resp.TookMs = time.Since(started).Milliseconds()
		writeJSON(w, http.StatusOK, resp)
		return
	}

	sess, sessionSecret, tid, err := h.resolveOptionalCaller(r)
	if err != nil {
		// Fail-closed: treat invalid/expired cookies as anonymous (strictly public-only).
		sess = nil
		sessionSecret = ""
		tid = h.resolveLoginTenant(r)
	}

	ctx := r.Context()
	pubDir := h.fetchPublicDirectory(ctx, tid, 100)
	accessibleRepos, allOrgs := h.collectSearchScope(ctx, tid, sess, sessionSecret, pubDir, parsed.Repo)
	scopedRepos := filterReposByScope(accessibleRepos, parsed.Repo, parsed.Org)

	allowedRepoSet := buildRepoLookupSet(scopedRepos)
	allAccessibleSet := buildRepoLookupSet(accessibleRepos)

	// 1. Repositories
	resp.Repositories = filterMatchingRepositories(scopedRepos, parsed, limit)

	// 2. Code (stravin-index, RBAC-filtered)
	resp.Code = h.searchCodeHits(ctx, tid, sess, parsed, scopedRepos, allowedRepoSet, allAccessibleSet, limit)

	// 3. Pull Requests (stravin-review catalog, RBAC-filtered)
	resp.PullRequests = h.searchPullRequests(ctx, tid, sess, parsed, scopedRepos, allowedRepoSet, limit)

	// 4. Actions workflow runs (stravin-run, RBAC-filtered)
	resp.Actions = h.searchWorkflowRuns(ctx, tid, sess, parsed, scopedRepos, allowedRepoSet, limit)

	// 5. Commits (stravin-review, RBAC-filtered)
	resp.Commits = h.searchCommits(ctx, tid, sess, parsed, scopedRepos, limit)

	// 6. Organizations & Users (omitted when scoped to a specific repo)
	if parsed.Repo == "" {
		resp.Organizations = filterMatchingOrganizations(allOrgs, parsed, limit)
		if parsed.Org == "" {
			resp.Users = filterMatchingUsers(pubDir.Users, parsed, limit)
		}
	}

	resp.Counts = UnifiedSearchCounts{
		Code:          len(resp.Code),
		PullRequests:  len(resp.PullRequests),
		Actions:       len(resp.Actions),
		Repositories:  len(resp.Repositories),
		Commits:       len(resp.Commits),
		Organizations: len(resp.Organizations),
		Users:         len(resp.Users),
	}
	resp.TookMs = time.Since(started).Milliseconds()
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) collectSearchScope(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	sessionSecret string,
	pubDir auth.PublicDirectoryResponse,
	requestedRepo string,
) ([]*review.Repository, []SearchOrganization) {
	seenRepos := make(map[string]struct{})
	repos := make([]*review.Repository, 0)
	appendRepo := func(repo *review.Repository) {
		if repo == nil {
			return
		}
		if !h.canReadRepository(ctx, tenantID, sess, repo) {
			return
		}
		key := repo.ID
		if key == "" {
			key = strings.ToLower(repoFullName(repo))
		}
		if _, dup := seenRepos[key]; dup {
			return
		}
		seenRepos[key] = struct{}{}
		repos = append(repos, repo)
	}

	seenOrgs := make(map[string]struct{})
	orgs := make([]SearchOrganization, 0, len(pubDir.Organizations))
	appendOrg := func(org SearchOrganization) {
		key := strings.ToLower(strings.TrimSpace(org.FullPath))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(org.Slug))
		}
		if key == "" {
			return
		}
		if _, dup := seenOrgs[key]; dup {
			return
		}
		seenOrgs[key] = struct{}{}
		orgs = append(orgs, org)
	}

	if sess != nil {
		callerOrgs := h.fetchCallerOrganizations(ctx, tenantID, sess, sessionSecret)
		for _, org := range callerOrgs {
			fp := strings.TrimSpace(org.FullPath)
			if fp == "" {
				fp = strings.TrimSpace(org.Slug)
			}
			appendOrg(SearchOrganization{
				ID:          org.OrgID,
				Slug:        org.Slug,
				FullPath:    fp,
				DisplayName: org.DisplayName,
				AvatarURL:   org.AvatarURL,
			})
		}
		for _, repo := range h.collectAccessibleRepositories(ctx, tenantID, sess, callerOrgs) {
			appendRepo(repo)
		}
	}

	for _, org := range pubDir.Organizations {
		fp := strings.TrimSpace(org.FullPath)
		if fp == "" {
			fp = strings.TrimSpace(org.Slug)
		}
		appendOrg(SearchOrganization{
			ID:          org.ID,
			Slug:        org.Slug,
			FullPath:    fp,
			DisplayName: org.DisplayName,
			Description: org.Description,
			AvatarURL:   org.AvatarURL,
		})
	}

	for _, repo := range h.fetchPublicRepositories(ctx, tenantID, 200) {
		appendRepo(repo)
	}

	// If caller explicitly scoped to repo:<owner>/<name>, fetch it directly and enforce canReadRepository.
	if requestedRepo != "" && strings.Contains(requestedRepo, "/") {
		if repo := h.fetchCatalogRepoIfReadable(ctx, tenantID, sess, requestedRepo); repo != nil {
			appendRepo(repo)
		}
	}

	return repos, orgs
}

func (h *Handler) fetchCatalogRepoIfReadable(ctx context.Context, tenantID string, sess *VerifiedSession, fullName string) *review.Repository {
	if h.reviewUpstream == nil {
		return nil
	}
	idx := strings.LastIndex(fullName, "/")
	if idx <= 0 || idx >= len(fullName)-1 {
		return nil
	}
	owner := fullName[:idx]
	name := fullName[idx+1:]
	if !isSafeOrgPath(owner) || !isSafePathSegment(name) {
		return nil
	}
	metaPath := "/v1/catalog/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
	body, status, _, err := h.callReviewUpstream(ctx, tenantID, sess, metaPath, "")
	if err != nil || status != http.StatusOK {
		return nil
	}
	var repo review.Repository
	if err := json.Unmarshal(body, &repo); err != nil {
		return nil
	}
	if !h.canReadRepository(ctx, tenantID, sess, &repo) {
		return nil
	}
	return &repo
}

func repoFullName(repo *review.Repository) string {
	if repo == nil {
		return ""
	}
	if strings.TrimSpace(repo.FullName) != "" {
		return strings.TrimSpace(repo.FullName)
	}
	if repo.OwnerSlug != "" && repo.Name != "" {
		return repo.OwnerSlug + "/" + repo.Name
	}
	return repo.Name
}

func filterReposByScope(repos []*review.Repository, scopeRepo, scopeOrg string) []*review.Repository {
	if scopeRepo == "" && scopeOrg == "" {
		return repos
	}
	out := make([]*review.Repository, 0, len(repos))
	for _, repo := range repos {
		if repo == nil {
			continue
		}
		if !matchesRepoAndOrgScope(repoFullName(repo), repo.OwnerSlug, repo.Name, scopeRepo, scopeOrg) {
			continue
		}
		out = append(out, repo)
	}
	return out
}

func matchesRepoAndOrgScope(fullName, ownerSlug, repoName, scopeRepo, scopeOrg string) bool {
	if scopeRepo != "" {
		if strings.Contains(scopeRepo, "/") {
			if !strings.EqualFold(fullName, scopeRepo) {
				return false
			}
		} else if !strings.EqualFold(repoName, scopeRepo) && !strings.EqualFold(fullName, scopeRepo) {
			return false
		}
	}
	if scopeOrg != "" {
		owner := ownerSlug
		if owner == "" && strings.Contains(fullName, "/") {
			owner = fullName[:strings.LastIndex(fullName, "/")]
		}
		lowerOwner := strings.ToLower(owner)
		lowerScope := strings.ToLower(scopeOrg)
		if lowerOwner != lowerScope && !strings.HasPrefix(lowerOwner, lowerScope+"/") {
			return false
		}
	}
	return true
}

func buildRepoLookupSet(repos []*review.Repository) map[string]struct{} {
	set := make(map[string]struct{}, len(repos)*3)
	for _, repo := range repos {
		if repo == nil {
			continue
		}
		if repo.ID != "" {
			set[strings.ToLower(repo.ID)] = struct{}{}
		}
		if fn := repoFullName(repo); fn != "" {
			set[strings.ToLower(fn)] = struct{}{}
		}
	}
	return set
}

func collectRepoIdentifiers(repos []*review.Repository) []string {
	seen := make(map[string]struct{}, len(repos)*2)
	ids := make([]string, 0, len(repos)*2)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
		ids = append(ids, v)
	}
	for _, repo := range repos {
		if repo == nil {
			continue
		}
		add(repo.ID)
		add(repoFullName(repo))
	}
	return ids
}

func filterMatchingRepositories(repos []*review.Repository, parsed ParsedSearchQualifiers, limit int) []*review.Repository {
	out := make([]*review.Repository, 0)
	for _, repo := range repos {
		if repo == nil {
			continue
		}
		if parsed.Lang != "" && !repoHasLanguage(repo, parsed.Lang) {
			continue
		}
		if len(parsed.Terms) > 0 {
			haystack := buildSearchHaystack(
				repo.Name,
				repoFullName(repo),
				repo.OwnerSlug,
				repo.Description,
				strings.Join(repo.Topics, " "),
				repoLanguageNames(repo),
			)
			if !matchesAllTerms(haystack, parsed.Terms) {
				continue
			}
		}
		out = append(out, repo)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func repoHasLanguage(repo *review.Repository, lang string) bool {
	if repo == nil {
		return false
	}
	for k := range repo.Languages {
		if strings.EqualFold(k, lang) {
			return true
		}
	}
	return false
}

func repoLanguageNames(repo *review.Repository) string {
	if repo == nil || len(repo.Languages) == 0 {
		return ""
	}
	names := make([]string, 0, len(repo.Languages))
	for k := range repo.Languages {
		names = append(names, k)
	}
	return strings.Join(names, " ")
}

func (h *Handler) searchCodeHits(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	parsed ParsedSearchQualifiers,
	scopedRepos []*review.Repository,
	allowedRepoSet map[string]struct{},
	allAccessibleSet map[string]struct{},
	limit int,
) []index.CodeSearchHit {
	if h.indexUpstream == nil || strings.TrimSpace(parsed.Text) == "" {
		return []index.CodeSearchHit{}
	}
	if parsed.Repo != "" {
		if len(scopedRepos) == 0 && !h.canAccessCodeRepo(ctx, tenantID, sess, parsed.Repo, allAccessibleSet) {
			return []index.CodeSearchHit{}
		}
	}

	q := url.Values{}
	q.Set("q", parsed.Text)
	if parsed.Repo != "" {
		q.Set("repo_id", parsed.Repo)
	}
	if parsed.Lang != "" {
		q.Set("language", parsed.Lang)
	}
	if parsed.Path != "" {
		if strings.ContainsAny(parsed.Path, "*?[") {
			q.Set("path_glob", parsed.Path)
		}
	}
	if parsed.Branch != "" {
		q.Set("ref", parsed.Branch)
	}
	q.Set("limit", strconv.Itoa(limit))

	body, status, err := h.fetchSearchUpstreamJSON(ctx, h.indexUpstream, "/v1/index/search", q.Encode(), tenantID, sess)
	if err != nil || status != http.StatusOK {
		return []index.CodeSearchHit{}
	}

	var payload index.SearchResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return []index.CodeSearchHit{}
	}

	accessCache := make(map[string]bool)
	out := make([]index.CodeSearchHit, 0, len(payload.Hits))
	for _, hit := range payload.Hits {
		repoID := strings.TrimSpace(hit.RepoID)
		if repoID == "" {
			continue
		}
		if !matchesRepoAndOrgScope(repoID, "", repoNamePart(repoID), parsed.Repo, parsed.Org) {
			continue
		}
		if parsed.Path != "" && !strings.ContainsAny(parsed.Path, "*?[") {
			if !strings.Contains(strings.ToLower(hit.Path), strings.ToLower(parsed.Path)) {
				continue
			}
		}
		if parsed.Lang != "" && !strings.EqualFold(hit.Language, parsed.Lang) {
			continue
		}
		if parsed.Branch != "" {
			branch := strings.TrimPrefix(hit.RefName, "refs/heads/")
			if !strings.EqualFold(branch, parsed.Branch) && !strings.EqualFold(hit.RefName, parsed.Branch) {
				continue
			}
		}

		allowed, cached := accessCache[repoID]
		if !cached {
			if _, inScoped := allowedRepoSet[strings.ToLower(repoID)]; inScoped {
				allowed = true
			} else {
				allowed = h.canAccessCodeRepo(ctx, tenantID, sess, repoID, allAccessibleSet)
			}
			accessCache[repoID] = allowed
		}
		if !allowed {
			continue
		}
		out = append(out, hit)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (h *Handler) canAccessCodeRepo(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	repoID string,
	allAccessibleSet map[string]struct{},
) bool {
	if _, ok := allAccessibleSet[strings.ToLower(repoID)]; ok {
		return true
	}
	if sess == nil {
		return h.isPublicRepoIdentifier(ctx, tenantID, repoID)
	}
	return h.canAccessRepo(ctx, tenantID, sess, repoID, auth.RoleRead)
}

func repoNamePart(fullName string) string {
	if idx := strings.LastIndex(fullName, "/"); idx >= 0 && idx < len(fullName)-1 {
		return fullName[idx+1:]
	}
	return fullName
}

func (h *Handler) searchPullRequests(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	parsed ParsedSearchQualifiers,
	scopedRepos []*review.Repository,
	allowedRepoSet map[string]struct{},
	limit int,
) []*review.RecentPullRequest {
	if h.reviewUpstream == nil || len(scopedRepos) == 0 {
		return []*review.RecentPullRequest{}
	}

	repoIDs := collectRepoIdentifiers(scopedRepos)
	prs := h.fetchRecentPullRequests(ctx, tenantID, sess, repoIDs, sess == nil, 100)

	out := make([]*review.RecentPullRequest, 0)
	for _, pr := range prs {
		if pr == nil {
			continue
		}
		prRepoFull := strings.TrimSpace(pr.RepoFullName)
		if prRepoFull == "" && pr.OwnerSlug != "" && pr.RepoName != "" {
			prRepoFull = pr.OwnerSlug + "/" + pr.RepoName
		}
		_, okFull := allowedRepoSet[strings.ToLower(prRepoFull)]
		_, okID := allowedRepoSet[strings.ToLower(pr.RepoID)]
		if !okFull && !okID {
			continue
		}
		if !matchesRepoAndOrgScope(prRepoFull, pr.OwnerSlug, pr.RepoName, parsed.Repo, parsed.Org) {
			continue
		}
		if parsed.State != "" && !strings.EqualFold(string(pr.State), parsed.State) {
			continue
		}
		if parsed.Branch != "" {
			if !strings.EqualFold(pr.SourceBranch, parsed.Branch) && !strings.EqualFold(pr.TargetBranch, parsed.Branch) {
				continue
			}
		}
		if len(parsed.Terms) > 0 {
			numStr := strconv.FormatInt(pr.Number, 10)
			haystack := buildSearchHaystack(
				pr.Title,
				pr.Description,
				pr.SourceBranch,
				pr.TargetBranch,
				prRepoFull,
				pr.AuthorUsername,
				"#"+numStr,
				numStr,
			)
			if !matchesAllTerms(haystack, parsed.Terms) {
				continue
			}
		}
		out = append(out, pr)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (h *Handler) searchWorkflowRuns(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	parsed ParsedSearchQualifiers,
	scopedRepos []*review.Repository,
	allowedRepoSet map[string]struct{},
	limit int,
) []*run.WorkflowRun {
	if h.runUpstream == nil || len(scopedRepos) == 0 {
		return []*run.WorkflowRun{}
	}

	reposToQuery := scopedRepos
	if len(reposToQuery) > maxActionsFanoutRepos {
		reposToQuery = reposToQuery[:maxActionsFanoutRepos]
	}

	seen := make(map[string]struct{})
	matched := make([]*run.WorkflowRun, 0)

	for _, repo := range reposToQuery {
		if repo == nil {
			continue
		}
		fn := repoFullName(repo)
		if fn == "" {
			continue
		}
		q := url.Values{}
		q.Set("repo_id", fn)
		q.Set("limit", "50")

		body, status, err := h.fetchSearchUpstreamJSON(ctx, h.runUpstream, "/v1/runs", q.Encode(), tenantID, sess)
		if err != nil || status != http.StatusOK {
			continue
		}
		var payload struct {
			Runs []*run.WorkflowRun `json:"runs"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			continue
		}
		for _, wfRun := range payload.Runs {
			if wfRun == nil {
				continue
			}
			if _, dup := seen[wfRun.ID]; dup {
				continue
			}
			if _, ok := allowedRepoSet[strings.ToLower(wfRun.RepoID)]; !ok {
				continue
			}
			if !matchesActionStatus(wfRun, parsed.Status) {
				continue
			}
			if parsed.Branch != "" {
				branch := strings.TrimPrefix(wfRun.RefName, "refs/heads/")
				if !strings.EqualFold(branch, parsed.Branch) && !strings.EqualFold(wfRun.RefName, parsed.Branch) {
					continue
				}
			}
			if len(parsed.Terms) > 0 {
				runNum := ""
				if wfRun.RunNumber > 0 {
					runNum = "#" + strconv.Itoa(wfRun.RunNumber)
				}
				haystack := buildSearchHaystack(
					wfRun.WorkflowName,
					wfRun.WorkflowPath,
					wfRun.CommitTitle,
					wfRun.RefName,
					wfRun.ActorName,
					wfRun.ActorID,
					wfRun.CommitOID,
					wfRun.RepoID,
					runNum,
				)
				if !matchesAllTerms(haystack, parsed.Terms) {
					continue
				}
			}
			seen[wfRun.ID] = struct{}{}
			matched = append(matched, wfRun)
		}
	}

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].CreatedAt.After(matched[j].CreatedAt)
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return matched
}

func matchesActionStatus(wfRun *run.WorkflowRun, statusFilter string) bool {
	if statusFilter == "" {
		return true
	}
	switch statusFilter {
	case "passed":
		return wfRun.Status == run.RunStatusCompleted && wfRun.Conclusion == run.ConclusionSuccess
	case "failed":
		return wfRun.Status == run.RunStatusCompleted &&
			wfRun.Conclusion != run.ConclusionSuccess &&
			wfRun.Conclusion != run.ConclusionCancelled &&
			wfRun.Conclusion != run.ConclusionSkipped
	case "running":
		return wfRun.Status == run.RunStatusInProgress
	case "queued":
		return wfRun.Status == run.RunStatusQueued
	case "cancelled":
		return wfRun.Status == run.RunStatusCancelled || wfRun.Conclusion == run.ConclusionCancelled
	default:
		return strings.EqualFold(string(wfRun.Status), statusFilter) || strings.EqualFold(string(wfRun.Conclusion), statusFilter)
	}
}

func (h *Handler) searchCommits(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	parsed ParsedSearchQualifiers,
	scopedRepos []*review.Repository,
	limit int,
) []SearchCommit {
	if h.reviewUpstream == nil || len(scopedRepos) == 0 {
		return []SearchCommit{}
	}

	reposToQuery := scopedRepos
	if len(reposToQuery) > maxCommitsFanoutRepos {
		reposToQuery = reposToQuery[:maxCommitsFanoutRepos]
	}

	out := make([]SearchCommit, 0)
	for _, repo := range reposToQuery {
		if repo == nil || repo.OwnerSlug == "" || repo.Name == "" {
			continue
		}
		q := url.Values{}
		q.Set("limit", "30")
		if parsed.Branch != "" {
			if _, err := review.ValidateRefName(parsed.Branch); err == nil {
				q.Set("ref", parsed.Branch)
			}
		}
		if parsed.Path != "" {
			if cleanPath, err := review.ValidateRepoPath(parsed.Path); err == nil && cleanPath != "" {
				q.Set("path", cleanPath)
			}
		}
		upPath := "/v1/catalog/repos/" + url.PathEscape(repo.OwnerSlug) + "/" + url.PathEscape(repo.Name) + "/commits"
		body, status, _, err := h.callReviewUpstream(ctx, tenantID, sess, upPath, q.Encode())
		if err != nil || status != http.StatusOK {
			continue
		}
		var payload struct {
			Commits []review.CommitEntry `json:"commits"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			continue
		}
		fn := repoFullName(repo)
		for _, c := range payload.Commits {
			if len(parsed.Terms) > 0 {
				haystack := buildSearchHaystack(
					c.Subject,
					c.AuthorName,
					c.AuthorEmail,
					c.OID,
					c.ShortOID,
					fn,
				)
				if !matchesAllTerms(haystack, parsed.Terms) {
					continue
				}
			}
			shortOID := c.ShortOID
			if shortOID == "" && len(c.OID) >= 7 {
				shortOID = c.OID[:7]
			}
			out = append(out, SearchCommit{
				RepoFullName: fn,
				OwnerSlug:    repo.OwnerSlug,
				RepoName:     repo.Name,
				OID:          c.OID,
				ShortOID:     shortOID,
				Subject:      c.Subject,
				AuthorName:   c.AuthorName,
				AuthorEmail:  c.AuthorEmail,
				AuthorTime:   c.AuthorTime,
			})
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func filterMatchingOrganizations(orgs []SearchOrganization, parsed ParsedSearchQualifiers, limit int) []SearchOrganization {
	out := make([]SearchOrganization, 0)
	for _, org := range orgs {
		if parsed.Org != "" {
			lowerPath := strings.ToLower(org.FullPath)
			lowerScope := strings.ToLower(parsed.Org)
			if lowerPath != lowerScope && !strings.HasPrefix(lowerPath, lowerScope+"/") && !strings.EqualFold(org.Slug, parsed.Org) {
				continue
			}
		}
		if len(parsed.Terms) > 0 {
			haystack := buildSearchHaystack(org.Slug, org.FullPath, org.DisplayName, org.Description)
			if !matchesAllTerms(haystack, parsed.Terms) {
				continue
			}
		}
		out = append(out, org)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func filterMatchingUsers(users []auth.PublicUserSummary, parsed ParsedSearchQualifiers, limit int) []auth.PublicUserSummary {
	out := make([]auth.PublicUserSummary, 0)
	for _, u := range users {
		if len(parsed.Terms) > 0 {
			haystack := buildSearchHaystack(u.Username, u.DisplayName, u.Bio)
			if !matchesAllTerms(haystack, parsed.Terms) {
				continue
			}
		}
		out = append(out, u)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func buildSearchHaystack(parts ...string) string {
	return strings.ToLower(strings.Join(parts, " "))
}

func matchesAllTerms(haystack string, terms []string) bool {
	for _, term := range terms {
		if term == "" {
			continue
		}
		if !strings.Contains(haystack, strings.ToLower(term)) {
			return false
		}
	}
	return true
}

func (h *Handler) fetchSearchUpstreamJSON(
	ctx context.Context,
	upstream *url.URL,
	upPath, rawQuery, tenantID string,
	sess *VerifiedSession,
) ([]byte, int, error) {
	target := *upstream
	target.Path = strings.TrimRight(upstream.Path, "/") + upPath
	target.RawQuery = rawQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) //nolint:gosec // operator-configured upstream URL
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	if sess != nil {
		req.Header.Set(ActorHeaderName, sess.UserID)
		req.Header.Set(PrincipalHeaderName, sess.UserID)
		if sess.Role != "" {
			req.Header.Set(RoleHeaderName, sess.Role)
		}
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := h.upstreamClient.Do(req) //nolint:gosec // operator-configured upstream URL
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}
