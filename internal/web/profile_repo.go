package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

const defaultUpstreamTimeout = 10 * time.Second

type sessionSecretContextKey struct{}

func withSessionSecret(ctx context.Context, secret string) context.Context {
	return context.WithValue(ctx, sessionSecretContextKey{}, secret)
}

func sessionSecretFromContext(ctx context.Context) string {
	v, _ := ctx.Value(sessionSecretContextKey{}).(string)
	return v
}

// newProfileAuthProxy builds a reverse proxy specifically for stravin-auth profile/org routes.
// It strips all browser-supplied identity headers and forwards only BFF-verified session credentials
// and tenant/actor headers so stravin-auth enforces self-only and org RBAC accurately.
func (h *Handler) newProfileAuthProxy(target *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, "/api")
			if pr.In.URL.RawPath != "" {
				pr.Out.URL.RawPath = strings.TrimPrefix(pr.In.URL.RawPath, "/api")
			} else {
				pr.Out.URL.RawPath = ""
			}
			sanitizeProxyHeaders(pr.Out.Header)

			if sess, ok := SessionFromContext(pr.In.Context()); ok {
				pr.Out.Header.Set(tenant.HeaderName, sess.TenantID)
				pr.Out.Header.Set(ActorHeaderName, sess.UserID)
				pr.Out.Header.Set(PrincipalHeaderName, sess.UserID)
				if sess.Role != "" {
					pr.Out.Header.Set(RoleHeaderName, sess.Role)
				}
				if secret := sessionSecretFromContext(pr.In.Context()); secret != "" {
					pr.Out.Header.Set("Authorization", "Bearer "+secret)
				}
			} else if tid, err := tenant.FromContext(pr.In.Context()); err == nil {
				pr.Out.Header.Set(tenant.HeaderName, tid)
			}

			otel.GetTextMapPropagator().Inject(pr.In.Context(), propagation.HeaderCarrier(pr.Out.Header))
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
				return
			}
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		},
	}
}

// resolveOptionalCaller returns (session, sessionSecret, tenantID, err).
// If no session cookie is present, returns (nil, "", tenantID, nil) for anonymous public access.
// If a session cookie IS present but invalid/expired, returns ErrUnauthenticated.
func (h *Handler) resolveOptionalCaller(r *http.Request) (*VerifiedSession, string, string, error) {
	c, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return nil, "", h.resolveLoginTenant(r), nil
	}
	sess, authErr := h.authenticateRequest(r)
	if authErr != nil {
		return nil, "", "", ErrUnauthenticated
	}
	return sess, strings.TrimSpace(c.Value), sess.TenantID, nil
}

func (h *Handler) handleOptionalAuthProfileProxy(w http.ResponseWriter, r *http.Request) {
	if h.profileAuthProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, secret, tid, err := h.resolveOptionalCaller(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	ctx := tenant.WithTenant(r.Context(), tid)
	if sess != nil {
		ctx = WithSession(ctx, sess)
		ctx = withSessionSecret(ctx, secret)
	}
	h.profileAuthProxy.ServeHTTP(w, r.WithContext(ctx))
}

func (h *Handler) handleRequiredAuthProfileProxy(w http.ResponseWriter, r *http.Request) {
	if h.profileAuthProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	c, _ := r.Cookie(SessionCookieName)
	secret := ""
	if c != nil {
		secret = strings.TrimSpace(c.Value)
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)
	ctx := WithSession(tenant.WithTenant(r.Context(), sess.TenantID), sess)
	ctx = withSessionSecret(ctx, secret)
	h.profileAuthProxy.ServeHTTP(w, r.WithContext(ctx))
}

func (h *Handler) handleListOwnerRepos(ownerType, pathParam string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.reviewUpstream == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		owner := strings.TrimSpace(r.PathValue(pathParam))
		validOwner := isSafePathSegment(owner)
		if ownerType == "org" {
			validOwner = isSafeOrgPath(owner)
		}
		if !validOwner {
			writeJSONError(w, http.StatusBadRequest, "invalid owner identifier")
			return
		}

		sess, _, tid, err := h.resolveOptionalCaller(r)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
			return
		}

		var upPath string
		rawQuery := r.URL.RawQuery
		includeSubOrgs := false
		if ownerType == "user" {
			upPath = "/v1/users/" + url.PathEscape(owner) + "/repos"
		} else {
			upPath = "/v1/orgs/" + url.PathEscape(owner) + "/repos"
			q := r.URL.Query()
			includeSubOrgs = strings.EqualFold(strings.TrimSpace(q.Get("recursive")), "true") ||
				strings.EqualFold(strings.TrimSpace(q.Get("include_suborgs")), "true")
			if includeSubOrgs {
				q.Set("include_suborgs", "true")
				rawQuery = q.Encode()
			}
		}

		body, status, _, err := h.callReviewUpstream(r.Context(), tid, sess, upPath, rawQuery)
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
			Repositories []*review.Repository `json:"repositories"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}

		visible := make([]*review.Repository, 0, len(payload.Repositories))
		seen := make(map[string]struct{}, len(payload.Repositories))
		for _, repo := range payload.Repositories {
			if repo == nil {
				continue
			}
			if includeSubOrgs && !ownerInOrgSubtree(repo.OwnerSlug, owner) {
				continue
			}
			dedupKey := strings.ToLower(strings.TrimSpace(repo.ID))
			if dedupKey == "" {
				dedupKey = strings.ToLower(repoFullName(repo))
			}
			if dedupKey != "" {
				if _, dup := seen[dedupKey]; dup {
					continue
				}
				seen[dedupKey] = struct{}{}
			}
			if h.canReadRepository(r.Context(), tid, sess, repo) {
				visible = append(visible, repo)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"repositories": visible})
	}
}

func (h *Handler) handleRepoOverview(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	q := url.Values{}
	if ref := strings.TrimSpace(r.URL.Query().Get("ref")); ref != "" {
		if _, err := review.ValidateRefName(ref); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		q.Set("ref", ref)
	}
	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/overview"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, q.Encode())
}

func (h *Handler) handleRepoRefs(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/refs"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, r.URL.RawQuery)
}

func (h *Handler) handleRepoResolveRef(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	rawPath := r.URL.Query().Get("path")
	cleanTail, err := review.ValidateRefPathTail(rawPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := url.Values{}
	q.Set("path", cleanTail)
	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/resolve-ref"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, q.Encode())
}

func (h *Handler) handleRepoTree(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	pathRef := strings.TrimSpace(r.PathValue("ref"))
	pathRest := r.PathValue("path")
	q := url.Values{}
	// Unencoded slash-branch path routes (e.g. /tree/feat/login/docs) have a single-segment pathRef
	// and non-empty pathRest; delegate longest-prefix resolution to stravin-review.
	if pathRef != "" && !strings.Contains(pathRef, "/") && pathRest != "" {
		cleanTail, err := review.ValidateRefPathTail(pathRef + "/" + pathRest)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		q.Set("ref_path", cleanTail)
	} else {
		ref := pathRef
		if ref == "" {
			ref = strings.TrimSpace(r.URL.Query().Get("ref"))
		}
		if _, err := review.ValidateRefName(ref); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		repoPath := pathRest
		if repoPath == "" {
			repoPath = r.URL.Query().Get("path")
		}
		cleanPath, err := review.ValidateRepoPath(repoPath)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if ref != "" {
			q.Set("ref", ref)
		}
		if cleanPath != "" {
			q.Set("path", cleanPath)
		}
	}
	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/tree"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, q.Encode())
}

func (h *Handler) handleRepoArchive(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if _, err := review.ValidateRefName(ref); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cleanPath, err := review.ValidateRepoPath(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	if cleanPath != "" {
		q.Set("path", cleanPath)
	}

	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/archive"
	body, status, upHeaders, err := h.callReviewUpstream(r.Context(), tid, sess, upPath, q.Encode())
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

	fallbackName := repo
	if cleanPath != "" {
		if idx := strings.LastIndexByte(cleanPath, '/'); idx >= 0 {
			fallbackName = cleanPath[idx+1:]
		} else {
			fallbackName = cleanPath
		}
	}
	fallbackName = strings.ReplaceAll(fallbackName, `"`, "") + ".zip"

	w.Header().Set("Content-Security-Policy", SandboxBlobCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Type", "application/zip")
	if disp := upHeaders.Get("Content-Disposition"); disp != "" && strings.HasPrefix(strings.ToLower(disp), "attachment") {
		w.Header().Set("Content-Disposition", disp)
	} else {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fallbackName))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body) //nolint:gosec // sandboxed zip archive attachment with CSP default-src 'none'; sandbox + nosniff
}

func (h *Handler) handleRepoBlob(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	pathRef := strings.TrimSpace(r.PathValue("ref"))
	pathRest := r.PathValue("path")
	q := url.Values{}
	var filenameSource string
	if pathRef != "" && !strings.Contains(pathRef, "/") && pathRest != "" {
		cleanTail, err := review.ValidateRefPathTail(pathRef + "/" + pathRest)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid blob path")
			return
		}
		q.Set("ref_path", cleanTail)
		filenameSource = cleanTail
	} else {
		ref := pathRef
		if ref == "" {
			ref = strings.TrimSpace(r.URL.Query().Get("ref"))
		}
		if _, err := review.ValidateRefName(ref); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		repoPath := pathRest
		if repoPath == "" {
			repoPath = r.URL.Query().Get("path")
		}
		cleanPath, err := review.ValidateRepoPath(repoPath)
		if err != nil || cleanPath == "" {
			writeJSONError(w, http.StatusBadRequest, "invalid blob path")
			return
		}
		if ref != "" {
			q.Set("ref", ref)
		}
		q.Set("path", cleanPath)
		filenameSource = cleanPath
	}

	rawMode := strings.EqualFold(r.URL.Query().Get("raw"), "true") || strings.EqualFold(r.URL.Query().Get("download"), "true")
	if rawMode {
		q.Set("raw", "true")
	}

	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/blob"
	body, status, upHeaders, err := h.callReviewUpstream(r.Context(), tid, sess, upPath, q.Encode())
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

	if rawMode {
		// Enforce ADR-0004 sandboxed attachment delivery for raw & SVG downloads.
		filename := filenameSource
		if idx := strings.LastIndexByte(filename, '/'); idx >= 0 {
			filename = filename[idx+1:]
		}
		filename = strings.ReplaceAll(filename, `"`, "")
		w.Header().Set("Content-Security-Policy", SandboxBlobCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Type", "application/octet-stream")
		if disp := upHeaders.Get("Content-Disposition"); disp != "" && strings.HasPrefix(strings.ToLower(disp), "attachment") {
			w.Header().Set("Content-Disposition", disp)
		} else {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body) //nolint:gosec // sandboxed raw blob attachment with CSP default-src 'none'; sandbox + nosniff
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body) //nolint:gosec // upstream JSON metadata response with nosniff
}

func (h *Handler) handleRepoBlame(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	pathRef := strings.TrimSpace(r.PathValue("ref"))
	pathRest := r.PathValue("path")
	q := url.Values{}
	if pathRef != "" && !strings.Contains(pathRef, "/") && pathRest != "" {
		cleanTail, err := review.ValidateRefPathTail(pathRef + "/" + pathRest)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid blame path")
			return
		}
		q.Set("ref_path", cleanTail)
	} else {
		ref := pathRef
		if ref == "" {
			ref = strings.TrimSpace(r.URL.Query().Get("ref"))
		}
		if _, err := review.ValidateRefName(ref); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		repoPath := pathRest
		if repoPath == "" {
			repoPath = r.URL.Query().Get("path")
		}
		cleanPath, err := review.ValidateRepoPath(repoPath)
		if err != nil || cleanPath == "" {
			writeJSONError(w, http.StatusBadRequest, "invalid blame path")
			return
		}
		if ref != "" {
			q.Set("ref", ref)
		}
		q.Set("path", cleanPath)
	}

	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/blame"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, q.Encode())
}

func (h *Handler) handleRepoReadme(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	ref := strings.TrimSpace(r.PathValue("ref"))
	if ref == "" {
		ref = strings.TrimSpace(r.URL.Query().Get("ref"))
	}
	if _, err := review.ValidateRefName(ref); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/readme"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, q.Encode())
}

func (h *Handler) handleRepoCommits(w http.ResponseWriter, r *http.Request) {
	org, repo, tid, sess, ok := h.authorizeRepoAccess(w, r)
	if !ok {
		return
	}
	ref := strings.TrimSpace(r.PathValue("ref"))
	if ref == "" {
		ref = strings.TrimSpace(r.URL.Query().Get("ref"))
	}
	if _, err := review.ValidateRefName(ref); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cleanPath, err := review.ValidateRepoPath(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	if cleanPath != "" {
		q.Set("path", cleanPath)
	}
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		n, parseErr := strconv.ParseUint(rawLimit, 10, 32)
		if parseErr != nil || n == 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		q.Set("limit", strconv.FormatUint(n, 10))
	}
	upPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/commits"
	h.forwardReviewJSON(w, r.Context(), tid, sess, upPath, q.Encode())
}

// authorizeRepoAccess validates path segments, resolves optional caller session, fetches
// repository catalog metadata, and enforces strict private-repo RBAC (returning 404 to
// unauthorized callers so private repo existence never leaks).
func (h *Handler) authorizeRepoAccess(w http.ResponseWriter, r *http.Request) (org, repo, tid string, sess *VerifiedSession, ok bool) {
	if h.reviewUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return "", "", "", nil, false
	}
	org = strings.TrimSpace(r.PathValue("org"))
	repo = strings.TrimSpace(r.PathValue("repo"))
	if !isSafeOrgPath(org) || !isSafePathSegment(repo) {
		writeJSONError(w, http.StatusBadRequest, "invalid repository identifier")
		return "", "", "", nil, false
	}

	var err error
	sess, _, tid, err = h.resolveOptionalCaller(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return "", "", "", nil, false
	}

	metaPath := "/v1/catalog/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo)
	body, status, _, err := h.callReviewUpstream(r.Context(), tid, sess, metaPath, "")
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return "", "", "", nil, false
	}
	if status == http.StatusNotFound {
		writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
		return "", "", "", nil, false
	}
	if status != http.StatusOK {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return "", "", "", nil, false
	}

	var repoMeta review.Repository
	if err := json.Unmarshal(body, &repoMeta); err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return "", "", "", nil, false
	}

	if !h.canReadRepository(r.Context(), tid, sess, &repoMeta) {
		// Return 404 so unauthorized callers cannot enumerate private repositories.
		writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
		return "", "", "", nil, false
	}
	return org, repo, tid, sess, true
}

func (h *Handler) canReadRepository(ctx context.Context, tenantID string, sess *VerifiedSession, repo *review.Repository) bool {
	if repo == nil {
		return false
	}
	if repo.Visibility == review.RepoVisibilityPublic {
		return true
	}
	if sess == nil || h.authClient == nil {
		return false
	}
	repoKey := repo.FullName
	if repoKey == "" {
		repoKey = repo.OwnerSlug + "/" + repo.Name
	}
	allowed, err := h.authClient.CheckPermission(ctx, tenantID, sess.UserID, repoKey, auth.RoleRead)
	if err != nil {
		return false
	}
	return allowed
}

func (h *Handler) forwardReviewJSON(w http.ResponseWriter, ctx context.Context, tenantID string, sess *VerifiedSession, upPath, rawQuery string) {
	body, status, _, err := h.callReviewUpstream(ctx, tenantID, sess, upPath, rawQuery)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body) //nolint:gosec // upstream JSON response forwarded with nosniff
}

func (h *Handler) callReviewUpstream(ctx context.Context, tenantID string, sess *VerifiedSession, upPath, rawQuery string) ([]byte, int, http.Header, error) {
	target := *h.reviewUpstream
	setUpstreamPath(&target, upPath)
	target.RawQuery = rawQuery

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) //nolint:gosec // URL built from operator-configured reviewUpstream
	if err != nil {
		return nil, 0, nil, err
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

	resp, err := h.upstreamClient.Do(req) //nolint:gosec // URL built from operator-configured reviewUpstream
	if err != nil {
		return nil, 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	maxRead := int64(h.cfg.MaxBlobBytes)
	if maxRead <= 0 {
		maxRead = int64(DefaultMaxBlobBytes)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRead))
	if err != nil {
		return nil, 0, nil, err
	}
	return body, resp.StatusCode, resp.Header.Clone(), nil
}
