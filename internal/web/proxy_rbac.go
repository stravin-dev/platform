package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

func (h *Handler) handleBlockedProxyRoute(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
}

func (h *Handler) handleNotFoundProxyRoute(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusNotFound, "not found")
}

// canAccessRepo checks whether sess holds at least minRole on repoID.
// For RoleRead, public repositories in stravin-review's catalog are also readable.
func (h *Handler) canAccessRepo(ctx context.Context, tenantID string, sess *VerifiedSession, repoID string, minRole auth.Role) bool {
	repoID = strings.TrimSpace(repoID)
	if repoID == "" || sess == nil || h.authClient == nil {
		return false
	}
	allowed, err := h.authClient.CheckPermission(ctx, tenantID, sess.UserID, repoID, minRole)
	if err == nil && allowed {
		return true
	}
	if minRole == auth.RoleRead && h.reviewUpstream != nil && strings.Contains(repoID, "/") {
		if idx := strings.LastIndex(repoID, "/"); idx > 0 && idx < len(repoID)-1 {
			org := repoID[:idx]
			repo := repoID[idx+1:]
			metaPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo)
			body, status, _, fetchErr := h.callReviewUpstream(ctx, tenantID, sess, metaPath, "")
			if fetchErr == nil && status == http.StatusOK {
				var repoMeta review.Repository
				if json.Unmarshal(body, &repoMeta) == nil && repoMeta.Visibility == review.RepoVisibilityPublic {
					return true
				}
			}
		}
	}
	return false
}

func (h *Handler) isTenantAdmin(ctx context.Context, sess *VerifiedSession) bool {
	if sess == nil || h.authClient == nil {
		return false
	}
	allowed, err := h.authClient.CheckPermission(ctx, sess.TenantID, sess.UserID, auth.OrgWildcardRepo, auth.RoleAdmin)
	return err == nil && allowed
}

func (h *Handler) authenticateRequestWithSecret(r *http.Request) (*VerifiedSession, string, error) {
	c, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return nil, "", ErrUnauthenticated
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		return nil, "", err
	}
	return sess, strings.TrimSpace(c.Value), nil
}

func (h *Handler) handlePublicAuthProxy(w http.ResponseWriter, r *http.Request) {
	if h.authProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	tid := h.resolveLoginTenant(r)
	h.authProxy.ServeHTTP(w, r.WithContext(tenant.WithTenant(r.Context(), tid)))
}

func (h *Handler) handleAuthenticatedAuthProxy(w http.ResponseWriter, r *http.Request) {
	if h.authProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, secret, err := h.authenticateRequestWithSecret(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	ctx := withSessionSecret(WithSession(r.Context(), sess), secret)
	h.authProxy.ServeHTTP(w, r.WithContext(ctx))
}

func (h *Handler) handleAdminAuthProxy(w http.ResponseWriter, r *http.Request) {
	if h.authProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, secret, err := h.authenticateRequestWithSecret(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	if !h.isTenantAdmin(r.Context(), sess) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	ctx := withSessionSecret(WithSession(r.Context(), sess), secret)
	h.authProxy.ServeHTTP(w, r.WithContext(ctx))
}

func (h *Handler) handleRepoAdminAuthProxy(w http.ResponseWriter, r *http.Request) {
	if h.authProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, secret, err := h.authenticateRequestWithSecret(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleAdmin) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	ctx := withSessionSecret(WithSession(r.Context(), sess), secret)
	h.authProxy.ServeHTTP(w, r.WithContext(ctx))
}

// --- stravin-review explicit allowlisted repo-RBAC proxy ---

func (h *Handler) handleReviewRepoProxy(minRole auth.Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.reviewProxy == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		sess, err := h.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}
		repoID := strings.TrimSpace(r.PathValue("repo_id"))
		if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, minRole) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
		h.reviewProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
	}
}

func (h *Handler) handleReviewPRAuthorOrWriteProxy(w http.ResponseWriter, r *http.Request) {
	if h.reviewProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleWrite) {
		prID := strings.TrimSpace(r.PathValue("pr_id"))
		if !isSafePathSegment(prID) || h.reviewUpstream == nil {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		prPath := "/v1/repos/" + url.PathEscape(repoID) + "/pulls/" + url.PathEscape(prID)
		body, status, _, fetchErr := h.callReviewUpstream(r.Context(), sess.TenantID, sess, prPath, "")
		if fetchErr != nil || status != http.StatusOK {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		var detail struct {
			PullRequest struct {
				AuthorID string `json:"author_id"`
			} `json:"pull_request"`
		}
		if json.Unmarshal(body, &detail) != nil || strings.TrimSpace(detail.PullRequest.AuthorID) != sess.UserID {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	h.reviewProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

// --- stravin-run explicit allowlisted repo-RBAC proxies ---

func (h *Handler) handleRunListProxy(w http.ResponseWriter, r *http.Request) {
	if h.runProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	if repoID != "" {
		if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleRead) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
	} else if !h.isTenantAdmin(r.Context(), sess) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	h.runProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleRunCreateProxy(w http.ResponseWriter, r *http.Request) {
	h.serveBodyRepoProxy(w, r, h.runProxy, auth.RoleWrite, false)
}

func (h *Handler) handleRunByIDProxy(minRole auth.Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.runProxy == nil || h.runUpstream == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		sess, err := h.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}
		runID := strings.TrimSpace(r.PathValue("run_id"))
		if !isSafePathSegment(runID) {
			writeJSONError(w, http.StatusBadRequest, "invalid run_id")
			return
		}
		body, status, err := h.fetchUpstreamJSON(r.Context(), h.runUpstream, "/v1/runs/"+url.PathEscape(runID), "", sess)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		if status == http.StatusNotFound {
			writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
			return
		}
		if status != http.StatusOK {
			writeJSONError(w, status, ErrForbidden.Error())
			return
		}
		var envelope struct {
			Run struct {
				RepoID string `json:"repo_id"`
			} `json:"run"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || strings.TrimSpace(envelope.Run.RepoID) == "" {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		if !h.canAccessRepo(r.Context(), sess.TenantID, sess, envelope.Run.RepoID, minRole) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
		h.runProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
	}
}

func (h *Handler) handleRunOrgProxy(minRole auth.Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.runProxy == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		sess, err := h.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}
		orgID := strings.TrimSpace(r.PathValue("org_id"))
		if orgID == "" || h.authClient == nil {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		allowed, checkErr := h.authClient.CheckPermission(r.Context(), sess.TenantID, sess.UserID, orgID, minRole)
		if checkErr != nil || !allowed {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
		h.runProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
	}
}

func (h *Handler) handleRunRepoProxy(minRole auth.Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.runProxy == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		sess, err := h.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}
		repoID := strings.TrimSpace(r.PathValue("repo_id"))
		if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, minRole) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
		h.runProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
	}
}

// --- stravin-gate explicit allowlisted repo-RBAC proxies ---

func (h *Handler) handleGateRepoProxy(minRole auth.Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.gateProxy == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		sess, err := h.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}
		repoID := strings.TrimSpace(r.PathValue("repo_id"))
		if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, minRole) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
		h.gateProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
	}
}

// handleMigrateLegacyRulesets enforces repo admin+ RBAC, enriches the migration request with any
// legacy settings.tag_rules stored in stravin-review, forwards to stravin-gate's idempotent
// POST /v1/repos/{repo_id}/rulesets/migrate-legacy endpoint, and clears settings.tag_rules on success.
func (h *Handler) handleMigrateLegacyRulesets(w http.ResponseWriter, r *http.Request) {
	if h.gateUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleAdmin) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	reqBody, ok := h.readBoundedBody(w, r)
	if !ok {
		return
	}
	secret := h.sessionSecretFromRequest(r)

	var bodyPayload struct {
		TagRules []json.RawMessage `json:"tag_rules,omitempty"`
	}
	if len(strings.TrimSpace(string(reqBody))) > 0 {
		if err := json.Unmarshal(reqBody, &bodyPayload); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
			return
		}
	}

	orgSlug, repoName, hasOrgRepo := splitRepoOrgAndName(repoID)
	var reviewTagRules []json.RawMessage
	if h.reviewUpstream != nil && hasOrgRepo {
		reviewTagRules = h.fetchLegacyReviewTagRules(r.Context(), sess, secret, orgSlug, repoName)
	}

	forwardBody := reqBody
	if len(reviewTagRules) > 0 {
		combined := append(append([]json.RawMessage(nil), reviewTagRules...), bodyPayload.TagRules...)
		if encoded, err := json.Marshal(map[string]any{"tag_rules": combined}); err == nil {
			forwardBody = encoded
		}
	}

	upPath := "/v1/repos/" + url.PathEscape(repoID) + "/rulesets/migrate-legacy"
	respBody, status, err := h.callAuthenticatedUpstream(r.Context(), h.gateUpstream, http.MethodPost, upPath, sess, secret, forwardBody)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}

	if status >= 200 && status < 300 && len(reviewTagRules) > 0 && h.reviewUpstream != nil && hasOrgRepo {
		if h.clearLegacyReviewTagRules(r.Context(), sess, secret, orgSlug, repoName) {
			respBody = patchClearedTagRulesCount(respBody, len(reviewTagRules))
		}
	}

	writeUpstreamResponse(w, status, respBody)
}

func splitRepoOrgAndName(repoID string) (orgSlug, repoName string, ok bool) {
	trimmed := strings.Trim(strings.TrimSpace(repoID), "/")
	idx := strings.LastIndex(trimmed, "/")
	if idx <= 0 || idx >= len(trimmed)-1 {
		return "", "", false
	}
	orgSlug = trimmed[:idx]
	repoName = trimmed[idx+1:]
	if !isSafeOrgPath(orgSlug) || !isSafePathSegment(repoName) {
		return "", "", false
	}
	return orgSlug, repoName, true
}

func (h *Handler) fetchLegacyReviewTagRules(
	ctx context.Context,
	sess *VerifiedSession,
	secret, orgSlug, repoName string,
) []json.RawMessage {
	upPath := "/v1/orgs/" + url.PathEscape(orgSlug) + "/repos"
	body, status, err := h.callAuthenticatedUpstream(ctx, h.reviewUpstream, http.MethodGet, upPath, sess, secret, nil)
	if err != nil || status != http.StatusOK {
		return nil
	}
	type reviewRepoItem struct {
		Name     string                     `json:"name"`
		Settings map[string]json.RawMessage `json:"settings"`
	}
	var listResp struct {
		Repositories []reviewRepoItem `json:"repositories"`
		Repos        []reviewRepoItem `json:"repos"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		return nil
	}
	repos := listResp.Repositories
	if len(repos) == 0 {
		repos = listResp.Repos
	}
	for _, repo := range repos {
		if !strings.EqualFold(strings.TrimSpace(repo.Name), repoName) {
			continue
		}
		raw, exists := repo.Settings["tag_rules"]
		if !exists || len(raw) == 0 {
			return nil
		}
		var rules []json.RawMessage
		if err := json.Unmarshal(raw, &rules); err != nil {
			return nil
		}
		return rules
	}
	return nil
}

func (h *Handler) clearLegacyReviewTagRules(
	ctx context.Context,
	sess *VerifiedSession,
	secret, orgSlug, repoName string,
) bool {
	patchBody := []byte(`{"settings":{"tag_rules":[]}}`)
	upPath := "/v1/orgs/" + url.PathEscape(orgSlug) + "/repos/" + url.PathEscape(repoName)
	_, status, err := h.callAuthenticatedUpstream(ctx, h.reviewUpstream, http.MethodPatch, upPath, sess, secret, patchBody)
	return err == nil && status >= 200 && status < 300
}

func patchClearedTagRulesCount(respBody []byte, cleared int) []byte {
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return respBody
	}
	if existing, ok := payload["cleared_tag_rules"].(float64); ok && existing > 0 {
		return respBody
	}
	payload["cleared_tag_rules"] = cleared
	updated, err := json.Marshal(payload)
	if err != nil {
		return respBody
	}
	return updated
}

func (h *Handler) handleGateOrgProxy(minRole auth.Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.gateProxy == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		sess, err := h.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}
		orgID := strings.TrimSpace(r.PathValue("org_id"))
		if orgID == "" || h.authClient == nil {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		allowed, checkErr := h.authClient.CheckPermission(r.Context(), sess.TenantID, sess.UserID, orgID, minRole)
		if checkErr != nil || !allowed {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
		h.gateProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
	}
}

func (h *Handler) handleGateEvaluateProxy(w http.ResponseWriter, r *http.Request) {
	h.serveBodyRepoProxy(w, r, h.gateProxy, auth.RoleRead, false)
}

func (h *Handler) handleGateMergeProxy(w http.ResponseWriter, r *http.Request) {
	h.serveBodyRepoProxy(w, r, h.gateProxy, auth.RoleMaintainer, false)
}

func (h *Handler) canViewAudit(ctx context.Context, tenantID string, sess *VerifiedSession, scopeType, scopeID string) bool {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" || sess == nil || h.authClient == nil {
		return false
	}
	if checker, ok := h.authClient.(AuditViewChecker); ok {
		allowed, err := checker.CheckAuditView(ctx, tenantID, sess.UserID, scopeType, scopeID)
		if err == nil {
			return allowed
		}
		return false
	}
	allowed, err := h.authClient.CheckPermission(ctx, tenantID, sess.UserID, scopeID, auth.RoleAdmin)
	return err == nil && allowed
}

func (h *Handler) handleGateRuleInsightsProxy(scopeType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.gateProxy == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		sess, err := h.authenticateRequest(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}
		var scopeID string
		if scopeType == "org" {
			scopeID = strings.TrimSpace(r.PathValue("org_id"))
		} else {
			scopeID = strings.TrimSpace(r.PathValue("repo_id"))
		}
		if scopeID == "" || !h.canViewAudit(r.Context(), sess.TenantID, sess, scopeType, scopeID) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		h.gateProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
	}
}

func (h *Handler) handleGateEnqueueProxy(w http.ResponseWriter, r *http.Request) {
	if h.gateProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var peek struct {
		RepoID   string `json:"repo_id"`
		Priority string `json:"priority"`
	}
	if err := json.Unmarshal(rawBody, &peek); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	target := strings.TrimSpace(peek.RepoID)
	if target == "" {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	minRole := auth.RoleMaintainer
	if strings.EqualFold(strings.TrimSpace(peek.Priority), "emergency") {
		minRole = auth.RoleAdmin
	}
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, target, minRole) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(rawBody))
	r.ContentLength = int64(len(rawBody))
	h.gateProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleGateEvictProxy(w http.ResponseWriter, r *http.Request) {
	if h.gateProxy == nil || h.gateUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	entryID := strings.TrimSpace(r.PathValue("queue_entry_id"))
	if !isSafePathSegment(entryID) {
		writeJSONError(w, http.StatusBadRequest, "invalid queue_entry_id")
		return
	}
	body, status, err := h.fetchUpstreamJSON(r.Context(), h.gateUpstream, "/v1/queues/entries/"+url.PathEscape(entryID), "", sess)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	if status == http.StatusNotFound {
		writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	if status != http.StatusOK {
		writeJSONError(w, status, ErrForbidden.Error())
		return
	}
	var entry struct {
		RepoID string `json:"repo_id"`
	}
	if err := json.Unmarshal(body, &entry); err != nil || strings.TrimSpace(entry.RepoID) == "" {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, entry.RepoID, auth.RoleWrite) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	h.gateProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

// --- stravin-webhooks explicit allowlisted repo-admin proxies ---

func (h *Handler) handleWebhooksListProxy(w http.ResponseWriter, r *http.Request) {
	if h.webhooksProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	target := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	if target == "" {
		target = auth.OrgWildcardRepo
	}
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, target, auth.RoleAdmin) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	h.webhooksProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleWebhooksCreateProxy(w http.ResponseWriter, r *http.Request) {
	h.serveBodyRepoProxy(w, r, h.webhooksProxy, auth.RoleAdmin, true)
}

func (h *Handler) resolveWebhookUpstreamRepo(w http.ResponseWriter, r *http.Request, sess *VerifiedSession, upstreamPath string) (string, bool) {
	body, status, err := h.fetchUpstreamJSON(r.Context(), h.webhooksUpstream, upstreamPath, "", sess)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return "", false
	}
	if status == http.StatusNotFound {
		writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
		return "", false
	}
	if status != http.StatusOK {
		writeJSONError(w, status, ErrForbidden.Error())
		return "", false
	}
	var owned struct {
		RepoID string `json:"repo_id"`
	}
	if err := json.Unmarshal(body, &owned); err != nil {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return "", false
	}
	target := strings.TrimSpace(owned.RepoID)
	if target == "" {
		target = auth.OrgWildcardRepo
	}
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, target, auth.RoleAdmin) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return "", false
	}
	return target, true
}

func (h *Handler) handleWebhooksEndpointByIDProxy(w http.ResponseWriter, r *http.Request) {
	if h.webhooksProxy == nil || h.webhooksUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	epID := strings.TrimSpace(r.PathValue("id"))
	if !isSafePathSegment(epID) {
		writeJSONError(w, http.StatusBadRequest, "invalid endpoint id")
		return
	}
	if _, ok := h.resolveWebhookUpstreamRepo(w, r, sess, "/v1/webhooks/endpoints/"+url.PathEscape(epID)); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	h.webhooksProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleWebhooksDLQProxy(w http.ResponseWriter, r *http.Request) {
	if h.webhooksProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	if epID := strings.TrimSpace(r.URL.Query().Get("endpoint_id")); epID != "" {
		if h.webhooksUpstream == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		if !isSafePathSegment(epID) {
			writeJSONError(w, http.StatusBadRequest, "invalid endpoint id")
			return
		}
		epRepo, ok := h.resolveWebhookUpstreamRepo(w, r, sess, "/v1/webhooks/endpoints/"+url.PathEscape(epID))
		if !ok {
			return
		}
		if reqRepo := strings.TrimSpace(r.URL.Query().Get("repo_id")); reqRepo != "" && reqRepo != auth.OrgWildcardRepo && epRepo != reqRepo {
			writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
			return
		}
	} else {
		target := strings.TrimSpace(r.URL.Query().Get("repo_id"))
		if target == "" {
			target = auth.OrgWildcardRepo
		}
		if !h.canAccessRepo(r.Context(), sess.TenantID, sess, target, auth.RoleAdmin) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	h.webhooksProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleWebhooksDLQReplayProxy(w http.ResponseWriter, r *http.Request) {
	if h.webhooksProxy == nil || h.webhooksUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	dlqID := strings.TrimSpace(r.PathValue("id"))
	if !isSafePathSegment(dlqID) {
		writeJSONError(w, http.StatusBadRequest, "invalid dlq id")
		return
	}
	ownedRepo, ok := h.resolveWebhookUpstreamRepo(w, r, sess, "/v1/webhooks/dlq/"+url.PathEscape(dlqID))
	if !ok {
		return
	}
	if reqRepo := strings.TrimSpace(r.URL.Query().Get("repo_id")); reqRepo != "" && reqRepo != auth.OrgWildcardRepo && ownedRepo != reqRepo {
		writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	h.webhooksProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

// --- stravin-index explicit allowlisted repo-RBAC & search-scoping proxies ---

func (h *Handler) handleIndexSearchProxy(w http.ResponseWriter, r *http.Request) {
	if h.indexUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}

	// If explicit repo_id filter(s) were supplied, verify caller can read EVERY requested repo.
	var requestedRepos []string
	for _, raw := range r.URL.Query()["repo_id"] {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				requestedRepos = append(requestedRepos, trimmed)
			}
		}
	}
	for _, repoID := range requestedRepos {
		if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleRead) {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
	}

	body, status, err := h.fetchUpstreamJSON(r.Context(), h.indexUpstream, "/v1/index/search", r.URL.RawQuery, sess)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(body) //nolint:gosec // upstream error JSON forwarded with nosniff
		return
	}

	// Always filter returned hits against repo read RBAC so tenant-wide searches never leak private repos.
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	if rawHits, ok := payload["hits"].([]any); ok {
		allowedCache := make(map[string]bool)
		filtered := make([]any, 0, len(rawHits))
		for _, item := range rawHits {
			hitMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			repoID, _ := hitMap["repo_id"].(string)
			repoID = strings.TrimSpace(repoID)
			if repoID == "" {
				continue
			}
			allowed, cached := allowedCache[repoID]
			if !cached {
				allowed = h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleRead)
				allowedCache[repoID] = allowed
			}
			if allowed {
				filtered = append(filtered, item)
			}
		}
		payload["hits"] = filtered
		if _, hasTotal := payload["total_match_count"]; hasTotal {
			payload["total_match_count"] = len(filtered)
		}
		if _, hasTotal := payload["total_hits"]; hasTotal {
			payload["total_hits"] = len(filtered)
		}
		if _, hasTotal := payload["total"]; hasTotal {
			payload["total"] = len(filtered)
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

func (h *Handler) handleIndexSymbolProxy(w http.ResponseWriter, r *http.Request) {
	if h.indexProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleRead) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	h.indexProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleIndexStatusProxy(w http.ResponseWriter, r *http.Request) {
	if h.indexProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	repoID := strings.TrimSpace(r.PathValue("repo"))
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleRead) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	h.indexProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

// --- Shared helpers ---

func (h *Handler) serveBodyRepoProxy(w http.ResponseWriter, r *http.Request, proxy *httputil.ReverseProxy, minRole auth.Role, allowWildcardOnEmpty bool) {
	if proxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var peek struct {
		RepoID string `json:"repo_id"`
	}
	if err := json.Unmarshal(rawBody, &peek); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	target := strings.TrimSpace(peek.RepoID)
	if target == "" {
		if allowWildcardOnEmpty {
			target = auth.OrgWildcardRepo
		} else {
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
			return
		}
	}
	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, target, minRole) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(rawBody))
	r.ContentLength = int64(len(rawBody))
	proxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) fetchUpstreamJSON(ctx context.Context, upstream *url.URL, path, rawQuery string, sess *VerifiedSession) ([]byte, int, error) {
	target := *upstream
	target.Path = strings.TrimRight(upstream.Path, "/") + path
	target.RawQuery = rawQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) //nolint:gosec // G704: operator-configured upstream URL
	if err != nil {
		return nil, 0, err
	}
	if sess != nil {
		req.Header.Set(tenant.HeaderName, sess.TenantID)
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
