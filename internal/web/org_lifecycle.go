package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/tenant"
)

func (h *Handler) sessionSecretFromRequest(r *http.Request) string {
	c, err := r.Cookie(SessionCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

func (h *Handler) readBoundedBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return nil, false
		}
		writeJSONError(w, http.StatusBadRequest, "failed to read request body")
		return nil, false
	}
	return body, true
}

func isSafeOrgPath(org string) bool {
	trimmed := strings.TrimSpace(org)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return false
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) > 5 {
		return false
	}
	for _, p := range parts {
		if p == "-" || !isSafePathSegment(p) {
			return false
		}
	}
	return true
}

func setUpstreamPath(target *url.URL, escapedPath string) {
	basePath := strings.TrimRight(target.Path, "/")
	joinedEscaped := basePath + escapedPath
	if unescaped, err := url.PathUnescape(joinedEscaped); err == nil {
		target.Path = unescaped
		if unescaped != joinedEscaped {
			target.RawPath = joinedEscaped
		} else {
			target.RawPath = ""
		}
		return
	}
	target.Path = joinedEscaped
	target.RawPath = ""
}

func (h *Handler) callAuthenticatedUpstream(
	ctx context.Context,
	base *url.URL,
	method, upPath string,
	sess *VerifiedSession,
	sessionSecret string,
	reqBody []byte,
) ([]byte, int, error) {
	target := *base
	setUpstreamPath(&target, upPath)
	target.RawQuery = ""

	var bodyReader io.Reader
	if len(reqBody) > 0 {
		bodyReader = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bodyReader) //nolint:gosec // G704: URL built from operator-configured upstream baseURL with PathEscape
	if err != nil {
		return nil, 0, err
	}
	if len(reqBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(tenant.HeaderName, sess.TenantID)
	req.Header.Set(ActorHeaderName, sess.UserID)
	req.Header.Set(PrincipalHeaderName, sess.UserID)
	if sess.Role != "" {
		req.Header.Set(RoleHeaderName, sess.Role)
	}
	if sess.Username != "" {
		req.Header.Set(UsernameHeaderName, sess.Username)
	}
	if sess.Email != "" {
		req.Header.Set(EmailHeaderName, sess.Email)
	}
	if sessionSecret != "" {
		req.Header.Set("Authorization", "Bearer "+sessionSecret)
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := h.upstreamClient.Do(req) //nolint:gosec // operator-configured upstream baseURL
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamJSONBytes))
	if err != nil {
		return nil, 0, err
	}
	return respBody, resp.StatusCode, nil
}

func writeUpstreamResponse(w http.ResponseWriter, status int, body []byte) {
	if status == http.StatusNoContent || len(body) == 0 {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body) //nolint:gosec // upstream JSON response forwarded with nosniff
}

// handleDeleteOrg forwards DELETE /api/v1/orgs/{org} (with typed confirm_org_slug) to stravin-auth
// and, on success, synchronously triggers stravin-review org repository cascade cleanup so the UI
// immediately reflects zero remaining repositories.
func (h *Handler) handleDeleteOrg(w http.ResponseWriter, r *http.Request) {
	if h.authUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	org := strings.TrimSpace(r.PathValue("org"))
	if !isSafeOrgPath(org) {
		writeJSONError(w, http.StatusBadRequest, "invalid organization identifier")
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	reqBody, ok := h.readBoundedBody(w, r)
	if !ok {
		return
	}
	secret := h.sessionSecretFromRequest(r)

	upPath := "/v1/orgs/" + url.PathEscape(org)
	respBody, status, err := h.callAuthenticatedUpstream(r.Context(), h.authUpstream, http.MethodDelete, upPath, sess, secret, reqBody)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	if status >= http.StatusOK && status < http.StatusMultipleChoices && h.reviewUpstream != nil {
		// Best-effort synchronous cascade so UI immediately sees 0 repos; async auth.org.deleted consumer guarantees convergence.
		cascadePath := "/v1/orgs/" + url.PathEscape(org) + "/repos"
		_, _, _ = h.callAuthenticatedUpstream(r.Context(), h.reviewUpstream, http.MethodDelete, cascadePath, sess, secret, nil)
	}
	writeUpstreamResponse(w, status, respBody)
}

// handleCreateOrgRepo proxies POST /api/v1/orgs/{org}/repos to stravin-review with verified
// session credentials so stravin-review enforces personal/multi-member org RBAC against stravin-auth.
func (h *Handler) handleCreateOrgRepo(w http.ResponseWriter, r *http.Request) {
	if h.reviewUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	org := strings.TrimSpace(r.PathValue("org"))
	if !isSafeOrgPath(org) {
		writeJSONError(w, http.StatusBadRequest, "invalid organization identifier")
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	reqBody, ok := h.readBoundedBody(w, r)
	if !ok {
		return
	}
	secret := h.sessionSecretFromRequest(r)

	upPath := "/v1/orgs/" + url.PathEscape(org) + "/repos"
	respBody, status, err := h.callAuthenticatedUpstream(r.Context(), h.reviewUpstream, http.MethodPost, upPath, sess, secret, reqBody)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	writeUpstreamResponse(w, status, respBody)
}

// handleUpdateOrgRepo proxies PATCH /api/v1/orgs/{org}/repos/{repo} to stravin-review.
func (h *Handler) handleUpdateOrgRepo(w http.ResponseWriter, r *http.Request) {
	if h.reviewUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	org := strings.TrimSpace(r.PathValue("org"))
	repo := strings.TrimSpace(r.PathValue("repo"))
	if !isSafeOrgPath(org) || !isSafePathSegment(repo) {
		writeJSONError(w, http.StatusBadRequest, "invalid repository identifier")
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	reqBody, ok := h.readBoundedBody(w, r)
	if !ok {
		return
	}
	secret := h.sessionSecretFromRequest(r)

	upPath := "/v1/orgs/" + url.PathEscape(org) + "/repos/" + url.PathEscape(repo)
	respBody, status, err := h.callAuthenticatedUpstream(r.Context(), h.reviewUpstream, http.MethodPatch, upPath, sess, secret, reqBody)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	writeUpstreamResponse(w, status, respBody)
}

// handleDeleteOrgRepo proxies DELETE /api/v1/orgs/{org}/repos/{repo} to stravin-review.
func (h *Handler) handleDeleteOrgRepo(w http.ResponseWriter, r *http.Request) {
	if h.reviewUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	org := strings.TrimSpace(r.PathValue("org"))
	repo := strings.TrimSpace(r.PathValue("repo"))
	if !isSafeOrgPath(org) || !isSafePathSegment(repo) {
		writeJSONError(w, http.StatusBadRequest, "invalid repository identifier")
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	secret := h.sessionSecretFromRequest(r)

	upPath := "/v1/orgs/" + url.PathEscape(org) + "/repos/" + url.PathEscape(repo)
	respBody, status, err := h.callAuthenticatedUpstream(r.Context(), h.reviewUpstream, http.MethodDelete, upPath, sess, secret, nil)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	writeUpstreamResponse(w, status, respBody)
}
