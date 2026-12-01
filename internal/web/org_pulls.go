package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"stravin.dev/platform/internal/review"
)

const defaultOrgPullsLimit = 500

// OrgPullRequestsResponse is returned by GET /api/v1/orgs/{org}/pulls.
type OrgPullRequestsResponse struct {
	PullRequests  []*review.RecentPullRequest `json:"pull_requests"`
	Organizations []string                    `json:"organizations"`
	Repositories  []string                    `json:"repositories"`
}

func ownerInOrgSubtree(ownerSlug, orgPath string) bool {
	owner := strings.ToLower(strings.Trim(strings.TrimSpace(ownerSlug), "/"))
	org := strings.ToLower(strings.Trim(strings.TrimSpace(orgPath), "/"))
	if owner == "" || org == "" {
		return false
	}
	return owner == org || strings.HasPrefix(owner, org+"/")
}

// handleListOrgPulls aggregates pull requests of all states across an organization
// and all recursive descendant sub-organizations with strict fail-closed RBAC filtering.
func (h *Handler) handleListOrgPulls(w http.ResponseWriter, r *http.Request) {
	if h.reviewUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	org := strings.TrimSpace(r.PathValue("org"))
	if !isSafeOrgPath(org) {
		writeJSONError(w, http.StatusBadRequest, "invalid organization identifier")
		return
	}

	sess, _, tid, err := h.resolveOptionalCaller(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}

	ctx := r.Context()
	upPath := "/v1/orgs/" + url.PathEscape(org) + "/repos"
	body, status, _, err := h.callReviewUpstream(ctx, tid, sess, upPath, "include_suborgs=true")
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(body) //nolint:gosec // upstream JSON error forwarded with nosniff
		return
	}

	var repoPayload struct {
		Repositories []*review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(body, &repoPayload); err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}

	accessibleRepos := make([]*review.Repository, 0, len(repoPayload.Repositories))
	allowedByKey := make(map[string]*review.Repository, len(repoPayload.Repositories)*2)
	orgSet := make(map[string]struct{})
	repoSet := make(map[string]struct{})

	for _, repo := range repoPayload.Repositories {
		if repo == nil || !ownerInOrgSubtree(repo.OwnerSlug, org) {
			continue
		}
		if !h.canReadRepository(ctx, tid, sess, repo) {
			continue
		}
		accessibleRepos = append(accessibleRepos, repo)
		fullName := repoFullName(repo)
		if repo.ID != "" {
			allowedByKey[strings.ToLower(repo.ID)] = repo
		}
		if fullName != "" {
			allowedByKey[strings.ToLower(fullName)] = repo
			repoSet[fullName] = struct{}{}
		}
		if owner := strings.TrimSpace(repo.OwnerSlug); owner != "" {
			orgSet[owner] = struct{}{}
		}
	}

	organizations := sortedKeys(orgSet)
	repositories := sortedKeys(repoSet)

	if len(accessibleRepos) == 0 {
		writeJSON(w, http.StatusOK, OrgPullRequestsResponse{
			PullRequests:  []*review.RecentPullRequest{},
			Organizations: organizations,
			Repositories:  repositories,
		})
		return
	}

	repoIDs := collectOrgPullRepoIDs(accessibleRepos)
	prs := h.fetchOrgPullRequests(ctx, tid, sess, repoIDs, sess == nil, defaultOrgPullsLimit)

	visiblePRs := make([]*review.RecentPullRequest, 0, len(prs))
	for _, pr := range prs {
		if pr == nil {
			continue
		}
		matched := matchAccessibleRepo(pr, allowedByKey)
		if matched == nil {
			continue
		}
		if pr.OwnerSlug == "" {
			pr.OwnerSlug = matched.OwnerSlug
		}
		if pr.RepoName == "" {
			pr.RepoName = matched.Name
		}
		if pr.RepoFullName == "" {
			pr.RepoFullName = repoFullName(matched)
		}
		if !ownerInOrgSubtree(pr.OwnerSlug, org) {
			continue
		}
		visiblePRs = append(visiblePRs, pr)
	}

	writeJSON(w, http.StatusOK, OrgPullRequestsResponse{
		PullRequests:  visiblePRs,
		Organizations: organizations,
		Repositories:  repositories,
	})
}

func (h *Handler) fetchOrgPullRequests(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	repoIDs []string,
	publicOnly bool,
	limit int,
) []*review.RecentPullRequest {
	if h.reviewUpstream == nil || len(repoIDs) == 0 {
		return []*review.RecentPullRequest{}
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", itoa(limit))
	}
	q.Set("include_all_states", "true")
	if publicOnly || sess == nil {
		q.Set("public_only", "true")
	}
	q.Set("repo_ids", strings.Join(repoIDs, ","))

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

func collectOrgPullRepoIDs(repos []*review.Repository) []string {
	seen := make(map[string]struct{}, len(repos)*2)
	ids := make([]string, 0, len(repos)*2)
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return
		}
		if _, dup := seen[trimmed]; dup {
			return
		}
		seen[trimmed] = struct{}{}
		ids = append(ids, trimmed)
	}
	for _, repo := range repos {
		if repo == nil {
			continue
		}
		add(repo.ID)
		fullName := repoFullName(repo)
		add(fullName)
		add(strings.ToLower(fullName))
	}
	return ids
}

func matchAccessibleRepo(pr *review.RecentPullRequest, allowedByKey map[string]*review.Repository) *review.Repository {
	if pr.RepoID != "" {
		if repo, ok := allowedByKey[strings.ToLower(strings.TrimSpace(pr.RepoID))]; ok {
			return repo
		}
	}
	full := strings.TrimSpace(pr.RepoFullName)
	if full == "" && pr.OwnerSlug != "" && pr.RepoName != "" {
		full = pr.OwnerSlug + "/" + pr.RepoName
	}
	if full != "" {
		if repo, ok := allowedByKey[strings.ToLower(full)]; ok {
			return repo
		}
	}
	return nil
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
