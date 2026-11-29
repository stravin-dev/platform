package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

// DashboardResponse is returned by GET /api/v1/dashboard for both authenticated users
// and anonymous visitors (strictly public-only when unauthenticated).
type DashboardResponse struct {
	Authenticated       bool                             `json:"authenticated"`
	Repositories        []*review.Repository             `json:"repositories"`
	PullRequests        []*review.RecentPullRequest      `json:"pull_requests"`
	Organizations       []auth.UserOrgSummary            `json:"organizations"`
	PublicRepositories  []*review.Repository             `json:"public_repositories,omitempty"`
	PublicOrganizations []auth.PublicOrganizationSummary `json:"public_organizations"`
	PublicUsers         []auth.PublicUserSummary         `json:"public_users"`
}

func (h *Handler) handleDashboard(w http.ResponseWriter, r *http.Request) {
	sess, sessionSecret, tid, err := h.resolveOptionalCaller(r)
	if err != nil {
		// Fail-closed: treat invalid/expired cookies as anonymous so / renders the public visitor page
		// without ever leaking private data.
		sess = nil
		sessionSecret = ""
		tid = h.resolveLoginTenant(r)
	}

	ctx := r.Context()
	pubDir := h.fetchPublicDirectory(ctx, tid, 30)

	if sess == nil {
		pubRepos := h.fetchPublicRepositories(ctx, tid, 50)
		pubPRs := h.fetchRecentPullRequests(ctx, tid, nil, nil, true, 20)
		writeJSON(w, http.StatusOK, DashboardResponse{
			Authenticated:       false,
			Repositories:        pubRepos,
			PullRequests:        pubPRs,
			Organizations:       []auth.UserOrgSummary{},
			PublicOrganizations: pubDir.Organizations,
			PublicUsers:         pubDir.Users,
		})
		return
	}

	orgs := h.fetchCallerOrganizations(ctx, tid, sess, sessionSecret)
	accessibleRepos := h.collectAccessibleRepositories(ctx, tid, sess, orgs)

	var repoIDs []string
	if len(accessibleRepos) > 0 {
		seenIDs := make(map[string]struct{}, len(accessibleRepos)*2)
		for _, repo := range accessibleRepos {
			if repo.ID != "" {
				if _, dup := seenIDs[repo.ID]; !dup {
					seenIDs[repo.ID] = struct{}{}
					repoIDs = append(repoIDs, repo.ID)
				}
			}
			fullName := repo.FullName
			if fullName == "" && repo.OwnerSlug != "" && repo.Name != "" {
				fullName = repo.OwnerSlug + "/" + repo.Name
			}
			if fullName != "" {
				if _, dup := seenIDs[fullName]; !dup {
					seenIDs[fullName] = struct{}{}
					repoIDs = append(repoIDs, fullName)
				}
			}
		}
	}

	var prs []*review.RecentPullRequest
	if len(repoIDs) > 0 {
		prs = h.fetchRecentPullRequests(ctx, tid, sess, repoIDs, false, 20)
	} else {
		prs = []*review.RecentPullRequest{}
	}

	pubRepos := h.fetchPublicRepositories(ctx, tid, 20)

	writeJSON(w, http.StatusOK, DashboardResponse{
		Authenticated:       true,
		Repositories:        accessibleRepos,
		PullRequests:        prs,
		Organizations:       orgs,
		PublicRepositories:  pubRepos,
		PublicOrganizations: pubDir.Organizations,
		PublicUsers:         pubDir.Users,
	})
}

func (h *Handler) fetchPublicDirectory(ctx context.Context, tenantID string, limit int) auth.PublicDirectoryResponse {
	empty := auth.PublicDirectoryResponse{
		Organizations: []auth.PublicOrganizationSummary{},
		Users:         []auth.PublicUserSummary{},
	}
	if h.authUpstream == nil {
		return empty
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", itoa(limit))
	}
	body, status, err := h.callAuthUpstream(ctx, tenantID, nil, "", "/v1/auth/public/directory", q.Encode())
	if err != nil || status != http.StatusOK {
		return empty
	}
	var out auth.PublicDirectoryResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return empty
	}
	if out.Organizations == nil {
		out.Organizations = []auth.PublicOrganizationSummary{}
	}
	if out.Users == nil {
		out.Users = []auth.PublicUserSummary{}
	}
	return out
}

func (h *Handler) fetchCallerOrganizations(ctx context.Context, tenantID string, sess *VerifiedSession, sessionSecret string) []auth.UserOrgSummary {
	if h.authUpstream == nil || sess == nil || strings.TrimSpace(sess.Username) == "" {
		return []auth.UserOrgSummary{}
	}
	upPath := "/v1/users/" + url.PathEscape(sess.Username) + "/orgs"
	body, status, err := h.callAuthUpstream(ctx, tenantID, sess, sessionSecret, upPath, "")
	if err != nil || status != http.StatusOK {
		return []auth.UserOrgSummary{}
	}
	var payload struct {
		Organizations []auth.UserOrgSummary `json:"organizations"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Organizations == nil {
		return []auth.UserOrgSummary{}
	}
	return payload.Organizations
}

func (h *Handler) fetchPublicRepositories(ctx context.Context, tenantID string, limit int) []*review.Repository {
	if h.reviewUpstream == nil {
		return []*review.Repository{}
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", itoa(limit))
	}
	body, status, _, err := h.callReviewUpstream(ctx, tenantID, nil, "/v1/catalog/repos/public", q.Encode())
	if err != nil || status != http.StatusOK {
		return []*review.Repository{}
	}
	var payload struct {
		Repositories []*review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return []*review.Repository{}
	}
	// Defense in depth: strictly enforce visibility == public.
	out := make([]*review.Repository, 0, len(payload.Repositories))
	for _, repo := range payload.Repositories {
		if repo != nil && repo.Visibility == review.RepoVisibilityPublic {
			out = append(out, repo)
		}
	}
	return out
}

func (h *Handler) collectAccessibleRepositories(ctx context.Context, tenantID string, sess *VerifiedSession, orgs []auth.UserOrgSummary) []*review.Repository {
	if h.reviewUpstream == nil || sess == nil {
		return []*review.Repository{}
	}

	seen := make(map[string]struct{})
	out := make([]*review.Repository, 0)
	addRepos := func(repos []*review.Repository) {
		for _, repo := range repos {
			if repo == nil {
				continue
			}
			if !h.canReadRepository(ctx, tenantID, sess, repo) {
				continue
			}
			key := repo.ID
			if key == "" {
				key = strings.ToLower(repo.OwnerSlug + "/" + repo.Name)
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, repo)
		}
	}

	if strings.TrimSpace(sess.Username) != "" {
		upPath := "/v1/users/" + url.PathEscape(sess.Username) + "/repos"
		addRepos(h.fetchReviewRepoList(ctx, tenantID, sess, upPath))
	}

	seenOrgs := make(map[string]struct{}, len(orgs))
	for _, org := range orgs {
		orgPath := strings.TrimSpace(org.FullPath)
		if orgPath == "" {
			orgPath = strings.TrimSpace(org.Slug)
		}
		if orgPath == "" {
			continue
		}
		lowerPath := strings.ToLower(orgPath)
		if _, dup := seenOrgs[lowerPath]; dup {
			continue
		}
		seenOrgs[lowerPath] = struct{}{}
		upPath := "/v1/orgs/" + url.PathEscape(orgPath) + "/repos"
		addRepos(h.fetchReviewRepoList(ctx, tenantID, sess, upPath))
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return strings.ToLower(out[i].FullName) < strings.ToLower(out[j].FullName)
	})
	return out
}

func (h *Handler) fetchReviewRepoList(ctx context.Context, tenantID string, sess *VerifiedSession, upPath string) []*review.Repository {
	body, status, _, err := h.callReviewUpstream(ctx, tenantID, sess, upPath, "")
	if err != nil || status != http.StatusOK {
		return nil
	}
	var payload struct {
		Repositories []*review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	return payload.Repositories
}

func (h *Handler) fetchRecentPullRequests(ctx context.Context, tenantID string, sess *VerifiedSession, repoIDs []string, publicOnly bool, limit int) []*review.RecentPullRequest {
	if h.reviewUpstream == nil {
		return []*review.RecentPullRequest{}
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", itoa(limit))
	}
	if publicOnly || sess == nil {
		q.Set("public_only", "true")
	}
	if len(repoIDs) > 0 {
		q.Set("repo_ids", strings.Join(repoIDs, ","))
	}
	body, status, _, err := h.callReviewUpstream(ctx, tenantID, sess, "/v1/catalog/pulls/recent", q.Encode())
	if err != nil || status != http.StatusOK {
		return []*review.RecentPullRequest{}
	}
	var payload struct {
		PullRequests []*review.RecentPullRequest `json:"pull_requests"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.PullRequests == nil {
		return []*review.RecentPullRequest{}
	}
	return payload.PullRequests
}

// handlePublicOrAuthRepoPulls allows anonymous read access to repo pull requests
// strictly when the target repository is verified as public in stravin-review's catalog.
// Private or unknown repositories remain fail-closed (401 Unauthorized when unauthenticated).
func (h *Handler) handlePublicOrAuthRepoPulls(w http.ResponseWriter, r *http.Request) {
	if h.reviewUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, _, tid, err := h.resolveOptionalCaller(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if repoID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid repository identifier")
		return
	}
	if sess == nil && !h.isPublicRepoIdentifier(r.Context(), tid, repoID) {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	upPath := "/v1/repos/" + url.PathEscape(repoID) + "/pulls"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, r.URL.RawQuery)
}

func (h *Handler) isPublicRepoIdentifier(ctx context.Context, tenantID, repoID string) bool {
	if h.reviewUpstream == nil {
		return false
	}
	// Fast path: if repoID is "owner/name", query catalog directly.
	if idx := strings.LastIndex(repoID, "/"); idx > 0 && idx < len(repoID)-1 {
		owner := repoID[:idx]
		name := repoID[idx+1:]
		if isSafeOrgPath(owner) && isSafePathSegment(name) {
			metaPath := "/v1/catalog/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
			body, status, _, err := h.callReviewUpstream(ctx, tenantID, nil, metaPath, "")
			if err == nil && status == http.StatusOK {
				var repoMeta review.Repository
				if json.Unmarshal(body, &repoMeta) == nil {
					return repoMeta.Visibility == review.RepoVisibilityPublic
				}
			}
			return false
		}
	}

	// Fallback: match against public repositories by ID, full_name, or unique name.
	pubRepos := h.fetchPublicRepositories(ctx, tenantID, 100)
	lowerID := strings.ToLower(repoID)
	for _, repo := range pubRepos {
		if repo == nil || repo.Visibility != review.RepoVisibilityPublic {
			continue
		}
		if repo.ID == repoID || strings.EqualFold(repo.FullName, repoID) || strings.EqualFold(repo.Name, lowerID) {
			return true
		}
	}
	return false
}

func (h *Handler) callAuthUpstream(ctx context.Context, tenantID string, sess *VerifiedSession, sessionSecret, upPath, rawQuery string) ([]byte, int, error) {
	target := *h.authUpstream
	setUpstreamPath(&target, upPath)
	target.RawQuery = rawQuery

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) //nolint:gosec // URL built from operator-configured authUpstream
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
		if sessionSecret != "" {
			req.Header.Set("Authorization", "Bearer "+sessionSecret)
		}
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := h.upstreamClient.Do(req) //nolint:gosec // URL built from operator-configured authUpstream
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamJSONBytes))
	if err != nil {
		return nil, 0, err
	}
	return body, resp.StatusCode, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
