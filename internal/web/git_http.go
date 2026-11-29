package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/telemetry"
)

const (
	gitServiceUploadPack  = "git-upload-pack"
	gitServiceReceivePack = "git-receive-pack"
	gitBasicChallenge     = `Basic realm="Stravin"`
	maxGitOrgDepth        = 4
	ephemeralPasswordTTL  = 60
)

type gitSmartHTTPEndpoint int

const (
	gitEndpointInfoRefs gitSmartHTTPEndpoint = iota + 1
	gitEndpointUploadPack
	gitEndpointReceivePack
)

type gitSmartHTTPRoute struct {
	endpoint      gitSmartHTTPEndpoint
	orgPath       string
	repoSlug      string
	service       string
	requiredRole  auth.Role
	requiredScope string
	isWrite       bool
}

type gitCaller struct {
	session      *VerifiedSession
	bearerSecret string
	ephemeral    bool
}

type gitEdgeProxyCtxKey struct{}

type gitEdgeProxyTarget struct {
	path       string
	rawQuery   string
	authHeader string
}

func requestRawPath(r *http.Request) string {
	if r.URL.RawPath != "" {
		return r.URL.RawPath
	}
	return r.URL.Path
}

// isGitSmartHTTPPath reports whether rawPath targets a Git Smart HTTP endpoint
// (*.git/info/refs, *.git/git-upload-pack, or *.git/git-receive-pack) outside /api/.
func isGitSmartHTTPPath(rawPath string) bool {
	if rawPath == "" || strings.HasPrefix(rawPath, "/api/") || rawPath == "/api" {
		return false
	}
	return strings.HasSuffix(rawPath, ".git/info/refs") ||
		strings.HasSuffix(rawPath, ".git/"+gitServiceUploadPack) ||
		strings.HasSuffix(rawPath, ".git/"+gitServiceReceivePack)
}

// isGitSmartHTTPPostPath reports whether a request is a Git Smart HTTP stateless-RPC POST.
// Safe to exempt from browser CSRF checks because Git Smart HTTP never reads session cookies.
func isGitSmartHTTPPostPath(method, rawPath string) bool {
	if method != http.MethodPost {
		return false
	}
	if rawPath == "" || strings.HasPrefix(rawPath, "/api/") || rawPath == "/api" {
		return false
	}
	return strings.HasSuffix(rawPath, ".git/"+gitServiceUploadPack) ||
		strings.HasSuffix(rawPath, ".git/"+gitServiceReceivePack)
}

func hasUnsafeGitRawPath(rawPath string) bool {
	lower := strings.ToLower(rawPath)
	if strings.ContainsAny(rawPath, "\\\x00") ||
		strings.Contains(rawPath, "//") ||
		strings.Contains(lower, "%2e") ||
		strings.Contains(lower, "%2f") ||
		strings.Contains(lower, "%5c") {
		return true
	}
	for _, seg := range strings.Split(strings.TrimPrefix(rawPath, "/"), "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func parseGitSmartHTTPRequest(r *http.Request) (gitSmartHTTPRoute, int, string) {
	rawPath := requestRawPath(r)
	if hasUnsafeGitRawPath(rawPath) || hasUnsafeGitRawPath(r.URL.Path) {
		return gitSmartHTTPRoute{}, http.StatusBadRequest, "invalid repository path"
	}

	trimmed := strings.TrimPrefix(rawPath, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) < 3 {
		return gitSmartHTTPRoute{}, http.StatusBadRequest, "incomplete repository path"
	}

	var (
		route     gitSmartHTTPRoute
		repoParts []string
	)

	switch {
	case len(parts) >= 4 && parts[len(parts)-2] == "info" && parts[len(parts)-1] == "refs":
		if r.Method != http.MethodGet {
			return gitSmartHTTPRoute{}, http.StatusMethodNotAllowed, "method not allowed"
		}
		service := strings.TrimSpace(r.URL.Query().Get("service"))
		switch service {
		case "":
			return gitSmartHTTPRoute{}, http.StatusForbidden, "dumb HTTP git protocol is not supported"
		case gitServiceUploadPack:
			route.service = service
			route.requiredRole = auth.RoleRead
			route.requiredScope = auth.ScopeGitRead
		case gitServiceReceivePack:
			route.service = service
			route.requiredRole = auth.RoleWrite
			route.requiredScope = auth.ScopeGitWrite
			route.isWrite = true
		default:
			return gitSmartHTTPRoute{}, http.StatusBadRequest, "unsupported git service"
		}
		route.endpoint = gitEndpointInfoRefs
		repoParts = parts[:len(parts)-2]

	case parts[len(parts)-1] == gitServiceUploadPack:
		if r.Method != http.MethodPost {
			return gitSmartHTTPRoute{}, http.StatusMethodNotAllowed, "method not allowed"
		}
		route.endpoint = gitEndpointUploadPack
		route.service = gitServiceUploadPack
		route.requiredRole = auth.RoleRead
		route.requiredScope = auth.ScopeGitRead
		repoParts = parts[:len(parts)-1]

	case parts[len(parts)-1] == gitServiceReceivePack:
		if r.Method != http.MethodPost {
			return gitSmartHTTPRoute{}, http.StatusMethodNotAllowed, "method not allowed"
		}
		route.endpoint = gitEndpointReceivePack
		route.service = gitServiceReceivePack
		route.requiredRole = auth.RoleWrite
		route.requiredScope = auth.ScopeGitWrite
		route.isWrite = true
		repoParts = parts[:len(parts)-1]

	default:
		return gitSmartHTTPRoute{}, http.StatusNotFound, "not found"
	}

	if len(repoParts) < 2 || len(repoParts) > maxGitOrgDepth+1 {
		return gitSmartHTTPRoute{}, http.StatusBadRequest, "invalid repository path depth"
	}

	last := repoParts[len(repoParts)-1]
	if !strings.HasSuffix(last, ".git") {
		return gitSmartHTTPRoute{}, http.StatusBadRequest, "missing .git suffix"
	}
	repoSlug := strings.TrimSuffix(last, ".git")
	if !isSafePathSegment(repoSlug) {
		return gitSmartHTTPRoute{}, http.StatusBadRequest, "invalid repository name"
	}

	orgParts := repoParts[:len(repoParts)-1]
	for _, seg := range orgParts {
		if seg == "-" || !isSafePathSegment(seg) {
			return gitSmartHTTPRoute{}, http.StatusBadRequest, "invalid organization path"
		}
	}

	route.orgPath = strings.Join(orgParts, "/")
	route.repoSlug = repoSlug
	return route, 0, ""
}

func (h *Handler) handleGitSmartHTTP(w http.ResponseWriter, r *http.Request) {
	route, errStatus, errMsg := parseGitSmartHTTPRequest(r)
	if errStatus != 0 {
		http.Error(w, errMsg, errStatus)
		return
	}

	if h.coreEdgeProxy == nil || h.reviewUpstream == nil {
		http.Error(w, ErrUpstreamUnavailable.Error(), http.StatusBadGateway)
		return
	}

	tenantID := h.cfg.DefaultTenantID
	if tenantID == "" {
		tenantID = DefaultTenantID
	}

	caller, authStatus := h.authenticateGitCaller(r, tenantID, route.requiredScope)
	if authStatus != 0 {
		writeGitAuthError(w, authStatus)
		return
	}
	if caller != nil && caller.ephemeral && caller.bearerSecret != "" && h.authClient != nil {
		defer func() {
			_ = h.authClient.RevokeSession(context.Background(), caller.session.TenantID, caller.bearerSecret)
		}()
	}

	// All git-receive-pack (push) operations require authentication regardless of repo visibility.
	if route.isWrite && caller == nil {
		writeGitAuthError(w, http.StatusUnauthorized)
		return
	}

	var callerSess *VerifiedSession
	if caller != nil {
		callerSess = caller.session
		if callerSess.TenantID != "" {
			tenantID = callerSess.TenantID
		}
	}

	repoMeta, status := h.lookupGitRepository(r.Context(), tenantID, callerSess, route.orgPath, route.repoSlug)
	if status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}

	if authzStatus := h.authorizeGitAccess(r.Context(), tenantID, caller, route, repoMeta); authzStatus != 0 {
		if authzStatus == http.StatusUnauthorized {
			writeGitAuthError(w, http.StatusUnauthorized)
			return
		}
		http.Error(w, http.StatusText(authzStatus), authzStatus)
		return
	}

	coreTenant, coreRepo := repoMeta.CoreKeys()
	if !isSafePathSegment(coreTenant) || !isSafePathSegment(coreRepo) {
		http.Error(w, "invalid repository storage keys", http.StatusBadGateway)
		return
	}

	edgeAuthHeader, err := h.resolveEdgeAuthHeader(r.Context(), tenantID, caller, coreRepo, route.requiredScope)
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
			return
		}
		if errors.Is(err, ErrUnauthenticated) {
			writeGitAuthError(w, http.StatusUnauthorized)
			return
		}
		http.Error(w, ErrUpstreamUnavailable.Error(), http.StatusBadGateway)
		return
	}

	target := gitEdgeProxyTarget{
		path:       buildCoreEdgeGitPath(coreTenant, coreRepo, route),
		rawQuery:   buildCoreEdgeGitQuery(route),
		authHeader: edgeAuthHeader,
	}
	ctx := context.WithValue(r.Context(), gitEdgeProxyCtxKey{}, target)
	h.coreEdgeProxy.ServeHTTP(w, r.WithContext(ctx))
}

func (h *Handler) authenticateGitCaller(r *http.Request, tenantID, requiredScope string) (*gitCaller, int) {
	rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
	if rawAuth == "" {
		return nil, 0
	}
	if h.authClient == nil {
		return nil, http.StatusBadGateway
	}

	parts := strings.SplitN(rawAuth, " ", 2)
	if len(parts) != 2 {
		return nil, http.StatusUnauthorized
	}
	scheme := strings.ToLower(strings.TrimSpace(parts[0]))
	cred := strings.TrimSpace(parts[1])
	if cred == "" {
		return nil, http.StatusUnauthorized
	}

	switch scheme {
	case "bearer":
		return h.authenticateGitBearer(r.Context(), tenantID, cred, requiredScope)
	case "basic":
		return h.authenticateGitBasic(r.Context(), tenantID, cred, requiredScope)
	default:
		return nil, http.StatusUnauthorized
	}
}

func (h *Handler) authenticateGitBearer(ctx context.Context, tenantID, token, requiredScope string) (*gitCaller, int) {
	if strings.HasPrefix(token, auth.PATPrefix) {
		sess, err := h.authClient.VerifyPAT(ctx, tenantID, token, requiredScope)
		if err != nil {
			return nil, mapGitAuthErr(err)
		}
		return &gitCaller{session: sess, bearerSecret: token}, 0
	}
	sess, err := h.authClient.VerifySession(ctx, tenantID, token)
	if err != nil {
		return nil, mapGitAuthErr(err)
	}
	return &gitCaller{session: sess, bearerSecret: token}, 0
}

func (h *Handler) authenticateGitBasic(ctx context.Context, tenantID, encoded, requiredScope string) (*gitCaller, int) {
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, http.StatusUnauthorized
	}
	user, pass, found := strings.Cut(string(decoded), ":")
	if !found {
		return nil, http.StatusUnauthorized
	}
	user = strings.TrimSpace(user)

	if strings.HasPrefix(pass, auth.PATPrefix) {
		sess, verifyErr := h.authClient.VerifyPAT(ctx, tenantID, pass, requiredScope)
		if verifyErr != nil {
			return nil, mapGitAuthErr(verifyErr)
		}
		return &gitCaller{session: sess, bearerSecret: pass}, 0
	}
	if user == "" && strings.HasPrefix(pass, "strv_ses_") {
		sess, verifyErr := h.authClient.VerifySession(ctx, tenantID, pass)
		if verifyErr != nil {
			return nil, mapGitAuthErr(verifyErr)
		}
		return &gitCaller{session: sess, bearerSecret: pass}, 0
	}
	if user == "" || pass == "" {
		return nil, http.StatusUnauthorized
	}

	payload, marshalErr := json.Marshal(map[string]any{
		"username":    user,
		"password":    pass,
		"ttl_seconds": ephemeralPasswordTTL,
	})
	if marshalErr != nil {
		return nil, http.StatusInternalServerError
	}
	login, status, _, loginErr := h.authClient.LoginWithPassword(ctx, tenantID, payload)
	if loginErr != nil {
		return nil, http.StatusBadGateway
	}
	if status != http.StatusOK || login == nil || login.Principal.ID == "" {
		return nil, http.StatusUnauthorized
	}
	tid := strings.TrimSpace(login.Session.TenantID)
	if tid == "" {
		tid = tenantID
	}
	return &gitCaller{
		session: &VerifiedSession{
			SessionID: login.Session.ID,
			TenantID:  tid,
			UserID:    login.Principal.ID,
			Username:  login.Principal.Username,
			Email:     login.Principal.Email,
			ExpiresAt: login.Session.ExpiresAt,
		},
		bearerSecret: login.SessionSecret,
		ephemeral:    true,
	}, 0
}

func (h *Handler) lookupGitRepository(ctx context.Context, tenantID string, sess *VerifiedSession, orgPath, repoSlug string) (*review.Repository, int) {
	metaPath := "/v1/catalog/repos/" + url.PathEscape(orgPath) + "/" + url.PathEscape(repoSlug)
	body, status, _, err := h.callReviewUpstream(ctx, tenantID, sess, metaPath, "")
	if err != nil {
		return nil, http.StatusBadGateway
	}
	if status == http.StatusNotFound {
		return nil, http.StatusNotFound
	}
	if status != http.StatusOK {
		return nil, http.StatusBadGateway
	}
	var repoMeta review.Repository
	if err := json.Unmarshal(body, &repoMeta); err != nil {
		return nil, http.StatusBadGateway
	}
	return &repoMeta, http.StatusOK
}

func (h *Handler) authorizeGitAccess(ctx context.Context, tenantID string, caller *gitCaller, route gitSmartHTTPRoute, repoMeta *review.Repository) int {
	if !route.isWrite && repoMeta.Visibility == review.RepoVisibilityPublic {
		return 0
	}
	if caller == nil || caller.session == nil {
		return http.StatusUnauthorized
	}
	if h.authClient == nil {
		return http.StatusBadGateway
	}
	repoKey := strings.TrimSpace(repoMeta.FullName)
	if repoKey == "" {
		repoKey = route.orgPath + "/" + route.repoSlug
	}
	allowed, err := h.authClient.CheckPermission(ctx, tenantID, caller.session.UserID, repoKey, route.requiredRole)
	if err != nil || !allowed {
		// Return 404 uniformly so unauthorized callers cannot enumerate private repositories.
		return http.StatusNotFound
	}
	return 0
}

func (h *Handler) resolveEdgeAuthHeader(ctx context.Context, tenantID string, caller *gitCaller, coreRepoID, requiredScope string) (string, error) {
	if tok := strings.TrimSpace(h.cfg.CoreEdgeToken); tok != "" {
		return "Bearer " + tok, nil
	}
	if caller != nil && caller.session != nil && caller.bearerSecret != "" && h.authClient != nil {
		jwt, err := h.authClient.ExchangeCoreToken(ctx, tenantID, caller.bearerSecret, caller.session.UserID, coreRepoID, []string{requiredScope})
		if err != nil {
			return "", err
		}
		return "Bearer " + jwt, nil
	}
	return "", nil
}

func buildCoreEdgeGitPath(coreTenant, coreRepo string, route gitSmartHTTPRoute) string {
	base := "/" + url.PathEscape(coreTenant) + "/" + url.PathEscape(coreRepo) + ".git"
	switch route.endpoint {
	case gitEndpointInfoRefs:
		return base + "/info/refs"
	case gitEndpointUploadPack:
		return base + "/" + gitServiceUploadPack
	case gitEndpointReceivePack:
		return base + "/" + gitServiceReceivePack
	default:
		return base
	}
}

func buildCoreEdgeGitQuery(route gitSmartHTTPRoute) string {
	if route.endpoint == gitEndpointInfoRefs {
		q := url.Values{}
		q.Set("service", route.service)
		return q.Encode()
	}
	return ""
}

func (h *Handler) newCoreEdgeProxy(target *url.URL, baseTransport http.RoundTripper) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport:     telemetry.NewTracingTransport(baseTransport),
		FlushInterval: -1, // Stream Git pkt-line and packfile chunks immediately without buffering.
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host

			if tgt, ok := pr.In.Context().Value(gitEdgeProxyCtxKey{}).(gitEdgeProxyTarget); ok {
				pr.Out.URL.Path = tgt.path
				pr.Out.URL.RawPath = ""
				pr.Out.URL.RawQuery = tgt.rawQuery
				stripGitProxyHeaders(pr.Out.Header)
				if tgt.authHeader != "" {
					pr.Out.Header.Set("Authorization", tgt.authHeader)
				}
			} else {
				stripGitProxyHeaders(pr.Out.Header)
			}

			otel.GetTextMapPropagator().Inject(pr.In.Context(), propagation.HeaderCarrier(pr.Out.Header))
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, ErrUpstreamUnavailable.Error(), http.StatusBadGateway)
		},
	}
}

func stripGitProxyHeaders(hdr http.Header) {
	sanitizeProxyHeaders(hdr)
	for k := range hdr {
		if strings.HasPrefix(strings.ToLower(k), "x-stravin-") {
			hdr.Del(k)
		}
	}
}

func writeGitAuthError(w http.ResponseWriter, status int) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", gitBasicChallenge)
	}
	http.Error(w, http.StatusText(status), status)
}

func mapGitAuthErr(err error) int {
	switch {
	case errors.Is(err, ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, ErrUnauthenticated):
		return http.StatusUnauthorized
	default:
		return http.StatusBadGateway
	}
}
