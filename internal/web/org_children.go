package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
)

// handleListOrgChildren proxies GET /api/v1/orgs/{org}/children to stravin-auth
// (supporting ?recursive=true / ?include_descendants=true) and enriches each
// returned sub-organization with RBAC-filtered repo_count and last_commit_at
// metadata from stravin-review.
func (h *Handler) handleListOrgChildren(w http.ResponseWriter, r *http.Request) {
	if h.authUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	org := strings.TrimSpace(r.PathValue("org"))
	if !isSafeOrgPath(org) {
		writeJSONError(w, http.StatusBadRequest, "invalid organization identifier")
		return
	}

	sess, secret, tid, err := h.resolveOptionalCaller(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}

	ctx := r.Context()
	upPath := "/v1/orgs/" + url.PathEscape(org) + "/children"
	body, status, err := h.callAuthUpstream(ctx, tid, sess, secret, upPath, r.URL.RawQuery)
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

	var payload struct {
		Organizations []auth.OrganizationView `json:"organizations"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	orgs := payload.Organizations
	if orgs == nil {
		orgs = []auth.OrganizationView{}
	}

	if len(orgs) > 0 && h.reviewUpstream != nil {
		h.enrichOrgChildrenWithRepoStats(ctx, tid, sess, org, orgs)
	}

	writeJSON(w, http.StatusOK, map[string]any{"organizations": orgs})
}

func (h *Handler) enrichOrgChildrenWithRepoStats(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	parentOrg string,
	orgs []auth.OrganizationView,
) {
	upPath := "/v1/orgs/" + url.PathEscape(parentOrg) + "/repos"
	body, status, _, err := h.callReviewUpstream(ctx, tenantID, sess, upPath, "include_suborgs=true")
	if err != nil || status != http.StatusOK {
		return
	}

	var repoPayload struct {
		Repositories []*review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(body, &repoPayload); err != nil {
		return
	}

	repoCounts := make(map[string]int, len(orgs))
	latestCommit := make(map[string]time.Time, len(orgs))
	for _, repo := range repoPayload.Repositories {
		if repo == nil || !ownerInOrgSubtree(repo.OwnerSlug, parentOrg) {
			continue
		}
		if !h.canReadRepository(ctx, tenantID, sess, repo) {
			continue
		}
		ownerKey := strings.ToLower(strings.Trim(strings.TrimSpace(repo.OwnerSlug), "/"))
		if ownerKey == "" {
			continue
		}
		repoCounts[ownerKey]++
		if !repo.UpdatedAt.IsZero() && repo.UpdatedAt.After(latestCommit[ownerKey]) {
			latestCommit[ownerKey] = repo.UpdatedAt
		}
	}

	for i := range orgs {
		orgPath := strings.TrimSpace(orgs[i].FullPath)
		if orgPath == "" {
			orgPath = strings.TrimSpace(orgs[i].Slug)
		}
		key := strings.ToLower(strings.Trim(orgPath, "/"))
		orgs[i].RepoCount = repoCounts[key]
		if ts, ok := latestCommit[key]; ok && !ts.IsZero() {
			tsCopy := ts
			orgs[i].LastCommitAt = &tsCopy
		}
	}
}
