package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/tenant"
)

// hopByHopHeaders lists RFC 7230 Section 6.1 hop-by-hop headers stripped before proxying.
var hopByHopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailers",
	"Transfer-Encoding",
	"Upgrade",
}

// internalIdentityHeaders lists headers stripped from browser requests to prevent spoofing.
var internalIdentityHeaders = []string{
	"Cookie",
	"Authorization",
	tenant.HeaderName,
	ActorHeaderName,
	RoleHeaderName,
	PrincipalHeaderName,
	UsernameHeaderName,
	EmailHeaderName,
	"X-Forwarded-User",
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	csrfToken := ensureCSRFCookie(w, r, h.cfg.SecureCookies)

	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"authenticated": false,
			"csrf_token":    csrfToken,
		})
		return
	}

	avatarURL := sess.AvatarURL
	if avatarURL == "" && sess.Username != "" {
		avatarURL = "/api/v1/avatars/users/" + url.PathEscape(sess.Username)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"session_id":    sess.SessionID,
		"tenant_id":     sess.TenantID,
		"user_id":       sess.UserID,
		"username":      sess.Username,
		"email":         sess.Email,
		"avatar_url":    avatarURL,
		"role":          sess.Role,
		"expires_at":    sess.ExpiresAt,
		"csrf_token":    csrfToken,
	})
}

func (h *Handler) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	h.handleLoginFlow(w, r, h.authClient.LoginWithPassword)
}

func (h *Handler) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	h.handleLoginFlow(w, r, h.authClient.FinishPasskeyLogin)
}

type loginInvoker func(ctx context.Context, tenantID string, rawBody []byte) (*LoginResponse, int, []byte, error)

func (h *Handler) handleLoginFlow(w http.ResponseWriter, r *http.Request, invoke loginInvoker) {
	if h.authClient == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	tenantID := h.resolveLoginTenant(r)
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

	login, status, upstreamBody, err := invoke(r.Context(), tenantID, rawBody)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	if status != http.StatusOK || login == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(upstreamBody) //nolint:gosec // upstream JSON error body forwarded with application/json + nosniff
		return
	}

	h.setSessionCookies(w, login.SessionSecret, login.Session.TenantID, login.Session.ExpiresAt)
	csrfToken, err := generateCSRFToken()
	if err == nil {
		setCSRFCookie(w, csrfToken, h.cfg.SecureCookies)
	}

	// Never leak session_secret or any raw bearer/JWT secret to browser JavaScript.
	writeJSON(w, http.StatusOK, map[string]any{
		"principal":  login.Principal,
		"session":    login.Session,
		"csrf_token": csrfToken,
	})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	tenantID := h.resolveSessionTenant(r)
	if c, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" && h.authClient != nil {
		_ = h.authClient.RevokeSession(r.Context(), tenantID, c.Value)
	}
	h.clearSessionCookies(w)
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (h *Handler) newUpstreamProxy(target *url.URL, pathRewriter func(string) string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			if pathRewriter != nil {
				pr.Out.URL.Path = pathRewriter(pr.In.URL.Path)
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
				if sess.Username != "" {
					pr.Out.Header.Set(UsernameHeaderName, sess.Username)
				}
				if sess.Email != "" {
					pr.Out.Header.Set(EmailHeaderName, sess.Email)
				}
			} else if tid, err := tenant.FromContext(pr.In.Context()); err == nil {
				pr.Out.Header.Set(tenant.HeaderName, tid)
			}

			otel.GetTextMapPropagator().Inject(pr.In.Context(), propagation.HeaderCarrier(pr.Out.Header))
		},
		ModifyResponse: func(resp *http.Response) error {
			// Prevent upstream services from setting cookies directly on the browser origin.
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

func (h *Handler) handleAuthProxy(w http.ResponseWriter, r *http.Request) {
	if h.authProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxProxyBodyBytes)

	if isPublicAuthProxyRoute(r.Method, r.URL.Path) {
		tid := h.resolveLoginTenant(r)
		h.authProxy.ServeHTTP(w, r.WithContext(tenant.WithTenant(r.Context(), tid)))
		return
	}

	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	h.authProxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleReviewProxy(w http.ResponseWriter, r *http.Request) {
	h.serveAuthenticatedProxy(w, r, h.reviewProxy)
}

func (h *Handler) handleRunProxy(w http.ResponseWriter, r *http.Request) {
	// Never proxy stravin-run's internal loopback blob transfer plane through stravin-web.
	if r.URL.Path == "/api/v1/run/blobs" || strings.HasPrefix(r.URL.Path, "/api/v1/run/blobs/") {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}
	h.serveAuthenticatedProxy(w, r, h.runProxy)
}

func (h *Handler) handleGateProxy(w http.ResponseWriter, r *http.Request) {
	h.serveAuthenticatedProxy(w, r, h.gateProxy)
}

func (h *Handler) handleWebhooksProxy(w http.ResponseWriter, r *http.Request) {
	h.serveAuthenticatedProxy(w, r, h.webhooksProxy)
}

func (h *Handler) handleNotifyProxy(w http.ResponseWriter, r *http.Request) {
	h.serveAuthenticatedProxy(w, r, h.notifyProxy)
}

func (h *Handler) handleIndexProxy(w http.ResponseWriter, r *http.Request) {
	h.serveAuthenticatedProxy(w, r, h.indexProxy)
}

func (h *Handler) serveAuthenticatedProxy(w http.ResponseWriter, r *http.Request, proxy *httputil.ReverseProxy) {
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
	proxy.ServeHTTP(w, r.WithContext(WithSession(r.Context(), sess)))
}

func (h *Handler) handleRunLogStream(w http.ResponseWriter, r *http.Request) {
	if h.runUpstream == nil || h.sseClient == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}

	jobID := strings.TrimSpace(r.PathValue("job_id"))
	if jobID == "" || strings.Contains(jobID, "/") || strings.Contains(jobID, "..") {
		writeJSONError(w, http.StatusBadRequest, "invalid job_id")
		return
	}

	target := *h.runUpstream
	target.Path = strings.TrimRight(target.Path, "/") + "/v1/run/jobs/" + url.PathEscape(jobID) + "/logs/stream"
	target.RawQuery = r.URL.RawQuery
	h.proxySSEStream(w, r, target.String(), sess)
}

func (h *Handler) handleNotifyStream(w http.ResponseWriter, r *http.Request) {
	if h.notifyUpstream == nil || h.sseClient == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}

	target := *h.notifyUpstream
	target.Path = strings.TrimRight(target.Path, "/") + "/v1/notify/stream"
	target.RawQuery = r.URL.RawQuery
	h.proxySSEStream(w, r, target.String(), sess)
}

func (h *Handler) proxySSEStream(w http.ResponseWriter, r *http.Request, targetURL string, sess *VerifiedSession) {
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	upReq.Header.Set("Accept", "text/event-stream")
	upReq.Header.Set(tenant.HeaderName, sess.TenantID)
	upReq.Header.Set(ActorHeaderName, sess.UserID)
	upReq.Header.Set(PrincipalHeaderName, sess.UserID)
	if sess.Role != "" {
		upReq.Header.Set(RoleHeaderName, sess.Role)
	}
	if lastEventID := strings.TrimSpace(r.Header.Get("Last-Event-ID")); lastEventID != "" {
		upReq.Header.Set("Last-Event-ID", lastEventID)
	}
	otel.GetTextMapPropagator().Inject(r.Context(), propagation.HeaderCarrier(upReq.Header))

	resp, err := h.sseClient.Do(upReq) //nolint:gosec // target URL is validated server-side from configured upstream URL
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body) //nolint:gosec // upstream error body forwarded with nosniff
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	buf := make([]byte, 4096)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}

func rewritePrefixedV1Path(inPath, prefix string) string {
	trimmed := strings.TrimPrefix(inPath, prefix)
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	return "/v1" + trimmed
}

func isPublicAuthProxyRoute(method, path string) bool {
	if method == http.MethodGet && path == "/api/v1/auth/sso/providers" {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	if path == "/api/v1/auth/passkeys/login/begin" || path == "/api/v1/auth/principals" {
		return true
	}
	return strings.HasPrefix(path, "/api/v1/auth/sso/") && strings.HasSuffix(path, "/begin")
}

func sanitizeProxyHeaders(h http.Header) {
	if conn := h.Get("Connection"); conn != "" {
		for _, field := range strings.Split(conn, ",") {
			if name := strings.TrimSpace(field); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopByHopHeaders {
		h.Del(name)
	}
	for _, name := range internalIdentityHeaders {
		h.Del(name)
	}
}

func (h *Handler) authenticateRequest(r *http.Request) (*VerifiedSession, error) {
	if h.authClient == nil {
		return nil, ErrUnauthenticated
	}
	c, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return nil, ErrUnauthenticated
	}
	tenantID := h.resolveSessionTenant(r)
	return h.authClient.VerifySession(r.Context(), tenantID, c.Value)
}

func (h *Handler) resolveSessionTenant(r *http.Request) string {
	if c, err := r.Cookie(TenantCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	if hdr := strings.TrimSpace(r.Header.Get(tenant.HeaderName)); hdr != "" {
		return hdr
	}
	return h.cfg.DefaultTenantID
}

func (h *Handler) resolveLoginTenant(r *http.Request) string {
	if hdr := strings.TrimSpace(r.Header.Get(tenant.HeaderName)); hdr != "" {
		return hdr
	}
	if c, err := r.Cookie(TenantCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return h.cfg.DefaultTenantID
}

func (h *Handler) setSessionCookies(w http.ResponseWriter, secret, tenantID string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{ //#nosec G124 -- Secure flag is explicitly configured per deployment (true in prod, configurable for local HTTP dev)
		Name:     SessionCookieName,
		Value:    secret,
		Path:     "/",
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   h.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	if strings.TrimSpace(tenantID) != "" {
		http.SetCookie(w, &http.Cookie{ //#nosec G124 -- Secure flag is explicitly configured per deployment (true in prod, configurable for local HTTP dev)
			Name:     TenantCookieName,
			Value:    strings.TrimSpace(tenantID),
			Path:     "/",
			Expires:  expiresAt,
			HttpOnly: true,
			Secure:   h.cfg.SecureCookies,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func (h *Handler) clearSessionCookies(w http.ResponseWriter) {
	for _, name := range []string{SessionCookieName, TenantCookieName} {
		http.SetCookie(w, &http.Cookie{ //#nosec G124 -- Secure flag is explicitly configured per deployment (true in prod, configurable for local HTTP dev)
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   h.cfg.SecureCookies,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
