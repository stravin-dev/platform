package web_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

type stubBlobFetcher struct {
	blobs map[string][]byte
	err   error
}

func (s *stubBlobFetcher) GetBlob(_ context.Context, tenantID, repoID, blobOID string, _ uint64) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	data, ok := s.blobs[tenantID+"/"+repoID+"/"+blobOID]
	if !ok {
		return nil, web.ErrNotFound
	}
	return data, nil
}

type stubReviewMetaFetcher struct {
	meta *web.PRMetadata
	err  error
}

func (s *stubReviewMetaFetcher) GetPRMetadata(_ context.Context, _, _, _, _ string) (*web.PRMetadata, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.meta, nil
}

type testEnv struct {
	authSrv   *httptest.Server
	reviewSrv *httptest.Server
	bff       http.Handler
	authSvc   *auth.Service
	reviewSvc *review.Service
}

func newTestEnv(t *testing.T, secureCookies bool, blobs web.BlobFetcher, meta web.ReviewMetaFetcher) *testEnv {
	t.Helper()

	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store: auth.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, secureCookies))
	t.Cleanup(authSrv.Close)

	reviewSvc := review.NewService(review.NewMemoryStore())
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	t.Cleanup(reviewSrv.Close)

	staticFS := fstest.MapFS{
		"index.html": {
			Data: []byte(`<!doctype html><html><head><title>Stravin</title></head><body><div id="root"></div></body></html>`),
		},
		"assets/app.js": {
			Data: []byte(`console.log("stravin-shell");`),
		},
	}

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080", "https://app.stravin.dev"},
		SecureCookies:     secureCookies,
		DefaultTenantID:   "acme",
		MaxProxyBodyBytes: 1024,
		StaticFS:          staticFS,
		BlobFetcher:       blobs,
		ReviewMetaFetcher: meta,
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	return &testEnv{
		authSrv:   authSrv,
		reviewSrv: reviewSrv,
		bff:       bff,
		authSvc:   authSvc,
		reviewSvc: reviewSvc,
	}
}

func (e *testEnv) createUserAndLogin(t *testing.T, tenantID, username, password string) (cookies []*http.Cookie, csrfToken string, principalID string) {
	t.Helper()

	p, err := e.authSvc.CreatePrincipal(tenant.WithTenant(context.Background(), tenantID), auth.CreatePrincipalRequest{
		Username:      username,
		Email:         username + "@acme.dev",
		EmailVerified: true,
		Password:      password,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}

	// Bootstrap CSRF cookie via GET /api/v1/me
	meRec := httptest.NewRecorder()
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	e.bff.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before login, got %d", meRec.Code)
	}
	initCookies := meRec.Result().Cookies()
	var initCSRF string
	for _, c := range initCookies {
		if c.Name == web.CSRFCookieName {
			initCSRF = c.Value
		}
	}
	if initCSRF == "" {
		t.Fatalf("expected initial CSRF cookie from /api/v1/me")
	}

	// Login via BFF
	body, _ := json.Marshal(map[string]string{
		"username": username,
		"password": password,
	})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/password", bytes.NewReader(body))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "http://localhost:8080")
	loginReq.Header.Set(tenant.HeaderName, tenantID)
	loginReq.Header.Set(web.CSRFHeaderName, initCSRF)
	for _, c := range initCookies {
		loginReq.AddCookie(c)
	}

	loginRec := httptest.NewRecorder()
	e.bff.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d: %s", loginRec.Code, loginRec.Body.String())
	}

	// Verify session_secret is NEVER leaked in JSON response
	if strings.Contains(loginRec.Body.String(), "session_secret") {
		t.Fatalf("login response leaked session_secret: %s", loginRec.Body.String())
	}

	outCookies := loginRec.Result().Cookies()
	var nextCSRF string
	for _, c := range outCookies {
		if c.Name == web.CSRFCookieName {
			nextCSRF = c.Value
		}
	}
	return outCookies, nextCSRF, p.ID
}

func TestSessionCookieAuthLoginMeAndLogout(t *testing.T) {
	env := newTestEnv(t, true, nil, nil)
	cookies, csrfToken, userID := env.createUserAndLogin(t, "acme", "alice", "correct-horse-battery-staple")

	var sessCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == web.SessionCookieName {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatalf("expected %s cookie on login", web.SessionCookieName)
	}
	if !sessCookie.HttpOnly || !sessCookie.Secure || sessCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags mismatch: HttpOnly=%v Secure=%v SameSite=%v", sessCookie.HttpOnly, sessCookie.Secure, sessCookie.SameSite)
	}

	// Authenticated /api/v1/me
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	for _, c := range cookies {
		meReq.AddCookie(c)
	}
	meRec := httptest.NewRecorder()
	env.bff.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/me, got %d: %s", meRec.Code, meRec.Body.String())
	}

	var meResp map[string]any
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("unmarshal /api/v1/me: %v", err)
	}
	if meResp["tenant_id"] != "acme" || meResp["user_id"] != userID || meResp["username"] != "alice" {
		t.Fatalf("unexpected /api/v1/me payload: %#v", meResp)
	}
	if _, leaked := meResp["session_secret"]; leaked {
		t.Fatalf("/api/v1/me must not leak session_secret")
	}

	// Logout revokes session & clears cookies
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.Header.Set("Origin", "http://localhost:8080")
	logoutReq.Header.Set(web.CSRFHeaderName, csrfToken)
	for _, c := range cookies {
		logoutReq.AddCookie(c)
	}
	logoutRec := httptest.NewRecorder()
	env.bff.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d: %s", logoutRec.Code, logoutRec.Body.String())
	}

	// Reusing old session cookie must now fail with 401
	meAfterReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	for _, c := range cookies {
		meAfterReq.AddCookie(c)
	}
	meAfterRec := httptest.NewRecorder()
	env.bff.ServeHTTP(meAfterRec, meAfterReq)
	if meAfterRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout revocation, got %d", meAfterRec.Code)
	}
}

func TestSecurityHeadersAndHSTS(t *testing.T) {
	t.Run("secure mode emits HSTS and strict CSP", func(t *testing.T) {
		env := newTestEnv(t, true, nil, nil)
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

		csp := rec.Header().Get("Content-Security-Policy")
		if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") || !strings.Contains(csp, "script-src 'self';") {
			t.Fatalf("CSP must not allow unsafe-inline scripts: %q", csp)
		}
		for _, directive := range []string{"frame-ancestors 'none'", "object-src 'none'", "base-uri 'self'"} {
			if !strings.Contains(csp, directive) {
				t.Fatalf("CSP missing %q: %q", directive, csp)
			}
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("missing nosniff header")
		}
		if rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatalf("missing X-Frame-Options: DENY")
		}
		if rec.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
			t.Fatalf("missing Referrer-Policy")
		}
		if rec.Header().Get("Strict-Transport-Security") == "" {
			t.Fatalf("expected HSTS header in secure mode")
		}
	})

	t.Run("insecure local dev omits HSTS", func(t *testing.T) {
		env := newTestEnv(t, false, nil, nil)
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rec.Header().Get("Strict-Transport-Security") != "" {
			t.Fatalf("expected no HSTS header when SecureCookies=false")
		}
	})
}

func TestCSRFMiddlewarePassAndReject(t *testing.T) {
	env := newTestEnv(t, false, nil, nil)
	cookies, csrfToken, _ := env.createUserAndLogin(t, "acme", "bob", "hunter2-super-secret")

	cases := []struct {
		name     string
		method   string
		origin   string
		referer  string
		header   string
		withCkie bool
		wantCode int
	}{
		{
			name:     "missing origin and referer rejected",
			method:   http.MethodPost,
			header:   csrfToken,
			withCkie: true,
			wantCode: http.StatusForbidden,
		},
		{
			name:     "evil origin rejected",
			method:   http.MethodPost,
			origin:   "https://evil.example.com",
			header:   csrfToken,
			withCkie: true,
			wantCode: http.StatusForbidden,
		},
		{
			name:     "missing csrf header rejected",
			method:   http.MethodDelete,
			origin:   "http://localhost:8080",
			withCkie: true,
			wantCode: http.StatusForbidden,
		},
		{
			name:     "mismatched csrf token rejected",
			method:   http.MethodPatch,
			origin:   "http://localhost:8080",
			header:   "wrong-token",
			withCkie: true,
			wantCode: http.StatusForbidden,
		},
		{
			name:     "missing csrf cookie rejected",
			method:   http.MethodPut,
			origin:   "http://localhost:8080",
			header:   csrfToken,
			withCkie: false,
			wantCode: http.StatusForbidden,
		},
		{
			name:     "valid referer and matching double-submit token accepted",
			method:   http.MethodPost,
			referer:  "https://app.stravin.dev/acme/core/pulls/1",
			header:   csrfToken,
			withCkie: true,
			wantCode: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/v1/auth/logout", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.referer != "" {
				req.Header.Set("Referer", tc.referer)
			}
			if tc.header != "" {
				req.Header.Set(web.CSRFHeaderName, tc.header)
			}
			if tc.withCkie {
				for _, c := range cookies {
					req.AddCookie(c)
				}
			}
			rec := httptest.NewRecorder()
			env.bff.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("got status %d, want %d (body=%s)", rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}
}

func TestCSRFMiddlewareAcceptsOrbStackHTTPSOrigin(t *testing.T) {
	t.Parallel()

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusCreated)
	})
	h := web.CSRFMiddleware([]string{
		"http://localhost:3000",
		"https://stravin-web.platform.orb.local",
		"http://stravin-web.platform.orb.local",
	}, false)(next)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/principals", nil)
	req.Header.Set("Origin", "https://stravin-web.platform.orb.local")
	req.Header.Set(web.CSRFHeaderName, "csrf-orb-token")
	req.AddCookie(&http.Cookie{Name: web.CSRFCookieName, Value: "csrf-orb-token"})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || !called {
		t.Fatalf("got status %d (called=%v), want 201 (body=%s)", rec.Code, called, rec.Body.String())
	}
}

func TestProxyStripsSpoofedHeadersAndPropagatesIdentityAndTrace(t *testing.T) {
	var capturedHeaders http.Header
	var capturedPath string
	spyReview := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedHeaders = r.Header.Clone()
		capturedPath = r.URL.Path
		w.Header().Set("Set-Cookie", "upstream_leak=1")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(spyReview.Close)

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: spyReview.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
		MaxProxyBodyBytes: 64,
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	cookies, csrfToken, userID := env.createUserAndLogin(t, "acme", "carol", "super-secure-password")
	if _, err := authSvc.SetRoleBinding(tenant.WithTenant(context.Background(), "acme"), userID, "core", auth.RoleWrite); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/review/repos/core/pulls", strings.NewReader(`{"title":"hi"}`))
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set(web.CSRFHeaderName, csrfToken)
	req.Header.Set(tenant.HeaderName, "victim-tenant")
	req.Header.Set(web.ActorHeaderName, "usr_spoofed_admin")
	req.Header.Set(web.RoleHeaderName, "ADMIN")
	req.Header.Set("Authorization", "Bearer spoofed-jwt")
	req.Header.Set("Connection", "X-Custom-Hop")
	req.Header.Set("X-Custom-Hop", "drop-me")
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	for _, c := range cookies {
		req.AddCookie(c)
	}

	rec := httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from proxied review, got %d: %s", rec.Code, rec.Body.String())
	}

	if capturedPath != "/v1/repos/core/pulls" {
		t.Fatalf("expected rewritten path /v1/repos/core/pulls, got %q", capturedPath)
	}
	if capturedHeaders.Get(tenant.HeaderName) != "acme" {
		t.Fatalf("expected verified tenant acme, got %q", capturedHeaders.Get(tenant.HeaderName))
	}
	if capturedHeaders.Get(web.ActorHeaderName) != userID {
		t.Fatalf("expected verified actor %q, got %q", userID, capturedHeaders.Get(web.ActorHeaderName))
	}
	if capturedHeaders.Get(web.RoleHeaderName) != "" {
		t.Fatalf("spoofed role header leaked upstream: %q", capturedHeaders.Get(web.RoleHeaderName))
	}
	if capturedHeaders.Get("Authorization") != "" {
		t.Fatalf("Authorization header leaked upstream")
	}
	if capturedHeaders.Get("Cookie") != "" {
		t.Fatalf("Cookie header leaked upstream")
	}
	if capturedHeaders.Get("X-Custom-Hop") != "" {
		t.Fatalf("hop-by-hop header leaked upstream")
	}
	if !strings.HasPrefix(capturedHeaders.Get("traceparent"), "00-4bf92f3577b34da6a3ce929d0e0e4736-") {
		t.Fatalf("traceparent not propagated upstream: %q", capturedHeaders.Get("traceparent"))
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("upstream Set-Cookie should have been stripped")
	}

	// Oversized request body must be rejected with 413
	bigReq := httptest.NewRequest(http.MethodPost, "/api/v1/review/repos/core/pulls", strings.NewReader(strings.Repeat("x", 128)))
	bigReq.Header.Set("Origin", "http://localhost:8080")
	bigReq.Header.Set(web.CSRFHeaderName, csrfToken)
	for _, c := range cookies {
		bigReq.AddCookie(c)
	}
	bigRec := httptest.NewRecorder()
	bff.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", bigRec.Code)
	}
}

func TestBlobProxyTenantIsolationOIDValidationAndSVGAttachment(t *testing.T) {
	sha1OID := "0123456789abcdef0123456789abcdef01234567"
	sha256OID := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	// Minimal valid PNG header bytes so http.DetectContentType returns image/png.
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><script>alert(1)</script></svg>`)

	blobs := &stubBlobFetcher{
		blobs: map[string][]byte{
			"acme/core/" + sha1OID:   pngBytes,
			"acme/core/" + sha256OID: svgBytes,
			"other/core/" + sha1OID:  pngBytes,
		},
	}

	env := newTestEnv(t, false, blobs, nil)
	cookies, _, daveID := env.createUserAndLogin(t, "acme", "dave", "strong-passphrase-123")

	t.Run("unauthenticated rejected", func(t *testing.T) {
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/acme/core/blobs/"+sha1OID, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("cross-tenant IDOR rejected with 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/other/core/blobs/"+sha1OID, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-tenant blob access, got %d", rec.Code)
		}
	})

	t.Run("invalid OID rejected with 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/acme/core/blobs/not-a-valid-oid", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid OID, got %d", rec.Code)
		}
	})

	t.Run("safe raster PNG served inline with sandbox CSP", func(t *testing.T) {
		if _, err := env.authSvc.SetRoleBinding(tenant.WithTenant(context.Background(), "acme"), daveID, "core", auth.RoleRead); err != nil {
			t.Fatalf("SetRoleBinding: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/acme/core/blobs/"+sha1OID, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("expected image/png, got %q", rec.Header().Get("Content-Type"))
		}
		if rec.Header().Get("Content-Disposition") != "inline" {
			t.Fatalf("expected inline disposition for PNG, got %q", rec.Header().Get("Content-Disposition"))
		}
		if rec.Header().Get("Content-Security-Policy") != web.SandboxBlobCSP {
			t.Fatalf("expected sandbox CSP %q, got %q", web.SandboxBlobCSP, rec.Header().Get("Content-Security-Policy"))
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("expected nosniff header")
		}
	})

	t.Run("SVG forced to attachment and never inline", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/acme/core/blobs/"+sha256OID, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
			t.Fatalf("SVG must be forced to attachment, got %q", rec.Header().Get("Content-Disposition"))
		}
		if rec.Header().Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("expected application/octet-stream for SVG, got %q", rec.Header().Get("Content-Type"))
		}
		if rec.Header().Get("Content-Security-Policy") != web.SandboxBlobCSP {
			t.Fatalf("expected sandbox CSP, got %q", rec.Header().Get("Content-Security-Policy"))
		}
	})
}

func TestSPAServingFallbackAndEscapedOpenGraphMeta(t *testing.T) {
	meta := &stubReviewMetaFetcher{
		meta: &web.PRMetadata{
			Title:       `Fix XSS <script>alert("pwn")</script>`,
			Description: `Desc with "quotes" & <img src=x onerror=alert(1)>`,
			Number:      42,
			State:       "OPEN",
		},
	}
	env := newTestEnv(t, false, nil, meta)
	cookies, _, _ := env.createUserAndLogin(t, "acme", "erin", "another-strong-secret")

	t.Run("static asset served directly", func(t *testing.T) {
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "stravin-shell") {
			t.Fatalf("expected static asset, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown SPA route falls back to index.html", func(t *testing.T) {
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/security/keys", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="root"></div>`) {
			t.Fatalf("expected SPA index.html fallback, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("actions run deep links serve SPA shell with 200", func(t *testing.T) {
		paths := []string{
			"/acme/core/actions/runs/run_123",
			"/acme/eng/core/actions/runs/run_123",
			"/acme/eng/core/-/actions/runs/run_123",
		}
		for _, p := range paths {
			rec := httptest.NewRecorder()
			env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="root"></div>`) {
				t.Fatalf("GET %s: expected 200 SPA shell, got %d: %s", p, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("PR tab deep links serve SPA shell with 200 and OG meta when authenticated", func(t *testing.T) {
		paths := []string{
			"/acme/core/pulls/42/overview",
			"/acme/core/pulls/42/commits",
			"/acme/core/pulls/42/checks",
			"/acme/core/pulls/42/files",
			"/acme/eng/core/pulls/42/commits",
			"/acme/eng/core/pulls/42/checks",
			"/acme/eng/core/pulls/42/files",
			"/acme/eng/core/-/pulls/42/commits",
			"/acme/eng/core/-/pulls/42/checks",
			"/acme/eng/core/-/pulls/42/files",
			"/acme/core/pulls/42/commits/3489f0b1234567890abcdef1234567890abcdef1",
			"/acme/eng/core/pulls/42/commits/3489f0b1234567890abcdef1234567890abcdef1",
			"/acme/eng/core/-/pulls/42/commits/3489f0b1234567890abcdef1234567890abcdef1",
		}
		for _, p := range paths {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			env.bff.ServeHTTP(rec, req)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, `<div id="root"></div>`) {
				t.Fatalf("GET %s: expected 200 SPA shell, got %d: %s", p, rec.Code, body)
			}
			if !strings.Contains(body, `property="og:type" content="article"`) {
				t.Fatalf("GET %s: expected PR OG metadata, got %s", p, body)
			}
		}
	})

	t.Run("authenticated PR route injects strictly HTML-escaped OG meta", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/acme/core/pulls/42", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if strings.Contains(body, "<script>alert") || strings.Contains(body, "<img src=x") {
			t.Fatalf("raw unescaped HTML leaked into OG tags: %s", body)
		}
		if !strings.Contains(body, `property="og:title" content="Fix XSS &lt;script&gt;alert(&#34;pwn&#34;)&lt;/script&gt; (#42) · acme/core"`) {
			t.Fatalf("missing escaped og:title in %s", body)
		}
		if !strings.Contains(body, `property="og:type" content="article"`) {
			t.Fatalf("missing og:type=article in %s", body)
		}
	})

	t.Run("unauthenticated PR route falls back to non-leaking default meta", func(t *testing.T) {
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/acme/core/pulls/42", nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if strings.Contains(body, "Fix XSS") {
			t.Fatalf("unauthenticated request must not leak private PR title: %s", body)
		}
		if !strings.Contains(body, `property="og:title" content="Stravin"`) {
			t.Fatalf("expected default og:title, got %s", body)
		}
	})
}

func TestEndToEndReviewProxyIntegration(t *testing.T) {
	env := newTestEnv(t, false, nil, nil)
	cookies, csrfToken, frankID := env.createUserAndLogin(t, "acme", "frank", "my-password-12345")
	if _, err := env.authSvc.SetRoleBinding(tenant.WithTenant(context.Background(), "acme"), frankID, "platform", auth.RoleWrite); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	// Open a PR through stravin-web -> stravin-review
	payload := `{"title":"Wave 2 BFF","description":"Testing BFF proxy","source_branch":"feat/bff","target_branch":"main","head_commit_oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","base_commit_oid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","object_format":"sha1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/review/repos/platform/pulls", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set(web.CSRFHeaderName, csrfToken)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating PR via BFF proxy, got %d: %s", rec.Code, rec.Body.String())
	}

	var pr review.PullRequest
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil {
		t.Fatalf("unmarshal PR: %v", err)
	}
	if pr.TenantID != "acme" || pr.Title != "Wave 2 BFF" {
		t.Fatalf("unexpected PR response: %+v", pr)
	}

	// Verify HTTPReviewMetaFetcher works end-to-end against real stravin-review
	metaFetcher, err := web.NewHTTPReviewMetaFetcher(env.reviewSrv.URL, &http.Client{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("NewHTTPReviewMetaFetcher: %v", err)
	}
	meta, err := metaFetcher.GetPRMetadata(context.Background(), "acme", pr.AuthorID, "platform", pr.ID)
	if err != nil {
		t.Fatalf("GetPRMetadata: %v", err)
	}
	if meta.Title != "Wave 2 BFF" || meta.Number != pr.Number {
		t.Fatalf("unexpected PR metadata: %+v", meta)
	}
}

func TestRunAndGateProxiesAuthCSRFAndTenantPropagation(t *testing.T) {
	var runPath string
	var runHeaders http.Header
	spyRun := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runPath = r.URL.Path
		runHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"runs":[]}`)
	}))
	t.Cleanup(spyRun.Close)

	var gatePath string
	var gateHeaders http.Header
	spyGate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatePath = r.URL.Path
		gateHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"entries":[]}`)
	}))
	t.Cleanup(spyGate.Close)

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		RunUpstreamURL:    spyRun.URL,
		GateUpstreamURL:   spyGate.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
		MaxProxyBodyBytes: 1024,
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	cookies, csrfToken, userID := env.createUserAndLogin(t, "acme", "grace", "strong-passphrase-999")
	if _, err := authSvc.SetRoleBinding(tenant.WithTenant(context.Background(), "acme"), userID, "core", auth.RoleWrite); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	// Unauthenticated GET rejected with 401
	for _, path := range []string{"/api/v1/run/runs", "/api/v1/gate/repos/core/queues/main"} {
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s unauthenticated: got %d, want 401", path, rec.Code)
		}
	}

	// Missing CSRF on POST rejected with 403
	for _, path := range []string{"/api/v1/run/runs", "/api/v1/gate/queues/entries"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		req.Header.Set("Origin", "http://localhost:8080")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s missing CSRF: got %d, want 403", path, rec.Code)
		}
	}

	// Authenticated POST to /api/v1/run/runs strips spoofed headers and propagates verified identity
	runReq := httptest.NewRequest(http.MethodPost, "/api/v1/run/runs", strings.NewReader(`{"repo_id":"core"}`))
	runReq.Header.Set("Origin", "http://localhost:8080")
	runReq.Header.Set(web.CSRFHeaderName, csrfToken)
	runReq.Header.Set(tenant.HeaderName, "spoofed-tenant")
	runReq.Header.Set(web.ActorHeaderName, "spoofed-actor")
	for _, c := range cookies {
		runReq.AddCookie(c)
	}
	runRec := httptest.NewRecorder()
	bff.ServeHTTP(runRec, runReq)
	if runRec.Code != http.StatusOK {
		t.Fatalf("run proxy: got %d: %s", runRec.Code, runRec.Body.String())
	}
	if runPath != "/v1/runs" {
		t.Fatalf("run proxy path: got %q, want /v1/runs", runPath)
	}
	if runHeaders.Get(tenant.HeaderName) != "acme" || runHeaders.Get(web.ActorHeaderName) != userID {
		t.Fatalf("run proxy headers: tenant=%q actor=%q", runHeaders.Get(tenant.HeaderName), runHeaders.Get(web.ActorHeaderName))
	}

	// Authenticated GET to /api/v1/gate/repos/core/queues/main
	gateReq := httptest.NewRequest(http.MethodGet, "/api/v1/gate/repos/core/queues/main", nil)
	gateReq.Header.Set(tenant.HeaderName, "spoofed-tenant")
	gateReq.Header.Set(web.ActorHeaderName, "spoofed-actor")
	for _, c := range cookies {
		gateReq.AddCookie(c)
	}
	gateRec := httptest.NewRecorder()
	bff.ServeHTTP(gateRec, gateReq)
	if gateRec.Code != http.StatusOK {
		t.Fatalf("gate proxy: got %d: %s", gateRec.Code, gateRec.Body.String())
	}
	if gatePath != "/v1/repos/core/queues/main" {
		t.Fatalf("gate proxy path: got %q, want /v1/repos/core/queues/main", gatePath)
	}
	if gateHeaders.Get(tenant.HeaderName) != "acme" || gateHeaders.Get(web.ActorHeaderName) != userID {
		t.Fatalf("gate proxy headers: tenant=%q actor=%q", gateHeaders.Get(tenant.HeaderName), gateHeaders.Get(web.ActorHeaderName))
	}
}

func TestRunLogStreamSSEProxyFlushAndDisconnectCancel(t *testing.T) {
	upstreamCanceled := make(chan struct{}, 1)
	var gotTenant, gotActor, gotPath string

	sseUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotTenant = r.Header.Get(tenant.HeaderName)
		gotActor = r.Header.Get(web.ActorHeaderName)

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		_, _ = fmt.Fprintf(w, "id: 1\nevent: log\ndata: {\"sequence\":1,\"step_id\":\"test\",\"data\":\"hello\"}\n\n")
		if flusher != nil {
			flusher.Flush()
		}

		// Hold stream open until client cancels context
		<-r.Context().Done()
		select {
		case upstreamCanceled <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(sseUpstream.Close)

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		RunUpstreamURL:  sseUpstream.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	bffSrv := httptest.NewServer(bff)
	t.Cleanup(bffSrv.Close)

	env := &testEnv{bff: bff, authSvc: authSvc}
	cookies, _, userID := env.createUserAndLogin(t, "acme", "heidi", "strong-passphrase-777")

	// Unauthenticated SSE rejected with 401
	unauthResp, err := http.Get(bffSrv.URL + "/api/v1/run/jobs/job-123/logs/stream")
	if err != nil {
		t.Fatalf("unauth SSE get: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth SSE: got %d, want 401", unauthResp.StatusCode)
	}

	// Authenticated live SSE stream
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, bffSrv.URL+"/api/v1/run/jobs/job-123/logs/stream", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status: got %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("SSE Content-Type: got %q", ct)
	}
	if resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("SSE Cache-Control: got %q, want no-cache", resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("SSE X-Accel-Buffering: got %q, want no", resp.Header.Get("X-Accel-Buffering"))
	}

	reader := bufio.NewReader(resp.Body)
	var lines []string
	for range 3 {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("reading SSE line: %v", readErr)
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "event: log") || !strings.Contains(joined, `"hello"`) {
		t.Fatalf("unexpected SSE chunk: %s", joined)
	}
	if gotPath != "/v1/run/jobs/job-123/logs/stream" || gotTenant != "acme" || gotActor != userID {
		t.Fatalf("upstream SSE metadata mismatch: path=%q tenant=%q actor=%q", gotPath, gotTenant, gotActor)
	}

	// Disconnect client and verify upstream context cancels promptly
	cancel()
	_ = resp.Body.Close()
	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected upstream SSE context to cancel on client disconnect")
	}
}

func TestWave4WebhooksNotifyIndexProxies(t *testing.T) {
	var webhooksPath, notifyPath, indexPath string
	var webhooksHeaders, notifyHeaders, indexHeaders http.Header

	spyWebhooks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhooksPath = r.URL.Path
		webhooksHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"endpoints":[]}`)
	}))
	t.Cleanup(spyWebhooks.Close)

	spyNotify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		notifyPath = r.URL.Path
		notifyHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[],"unread_count":0}`)
	}))
	t.Cleanup(spyNotify.Close)

	spyIndex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		indexPath = r.URL.Path
		indexHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"hits":[],"total_match_count":0}`)
	}))
	t.Cleanup(spyIndex.Close)

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:     authSrv.URL,
		WebhooksUpstreamURL: spyWebhooks.URL,
		NotifyUpstreamURL:   spyNotify.URL,
		IndexUpstreamURL:    spyIndex.URL,
		AllowedOrigins:      []string{"http://localhost:8080"},
		DefaultTenantID:     "acme",
		MaxProxyBodyBytes:   128,
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	// Public SSO provider discovery works unauthenticated
	ssoRec := httptest.NewRecorder()
	bff.ServeHTTP(ssoRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/sso/providers", nil))
	if ssoRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/sso/providers unauth: got %d, want 200", ssoRec.Code)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	cookies, csrfToken, userID := env.createUserAndLogin(t, "acme", "ivan", "strong-passphrase-2026")
	if _, err := authSvc.SetRoleBinding(tenant.WithTenant(context.Background(), "acme"), userID, auth.OrgWildcardRepo, auth.RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	// Unauthenticated GET rejected with 401
	for _, path := range []string{
		"/api/v1/webhooks/endpoints",
		"/api/v1/notify/inbox",
		"/api/v1/index/search?q=foo",
	} {
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s unauth: got %d, want 401", path, rec.Code)
		}
	}

	// Missing CSRF on POST/PUT rejected with 403
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/webhooks/endpoints"},
		{http.MethodPut, "/api/v1/notify/preferences"},
		{http.MethodPost, "/api/v1/index/repos/core/reindex"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		req.Header.Set("Origin", "http://localhost:8080")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s missing CSRF: got %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Authenticated POST to webhooks strips spoofed headers and propagates verified identity
	whReq := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/endpoints", strings.NewReader(`{"url":"https://example.com/hook"}`))
	whReq.Header.Set("Origin", "http://localhost:8080")
	whReq.Header.Set(web.CSRFHeaderName, csrfToken)
	whReq.Header.Set(tenant.HeaderName, "spoofed-tenant")
	whReq.Header.Set(web.ActorHeaderName, "spoofed-actor")
	whReq.Header.Set(web.PrincipalHeaderName, "spoofed-principal")
	for _, c := range cookies {
		whReq.AddCookie(c)
	}
	whRec := httptest.NewRecorder()
	bff.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusOK {
		t.Fatalf("webhooks proxy: got %d: %s", whRec.Code, whRec.Body.String())
	}
	if webhooksPath != "/v1/webhooks/endpoints" {
		t.Fatalf("webhooks path: got %q, want /v1/webhooks/endpoints", webhooksPath)
	}
	if webhooksHeaders.Get(tenant.HeaderName) != "acme" || webhooksHeaders.Get(web.ActorHeaderName) != userID || webhooksHeaders.Get(web.PrincipalHeaderName) != userID {
		t.Fatalf("webhooks identity headers mismatch: tenant=%q actor=%q principal=%q",
			webhooksHeaders.Get(tenant.HeaderName), webhooksHeaders.Get(web.ActorHeaderName), webhooksHeaders.Get(web.PrincipalHeaderName))
	}

	// Authenticated GET to notify propagates X-Stravin-Principal-ID
	notifyReq := httptest.NewRequest(http.MethodGet, "/api/v1/notify/inbox", nil)
	notifyReq.Header.Set(web.PrincipalHeaderName, "spoofed-principal")
	for _, c := range cookies {
		notifyReq.AddCookie(c)
	}
	notifyRec := httptest.NewRecorder()
	bff.ServeHTTP(notifyRec, notifyReq)
	if notifyRec.Code != http.StatusOK {
		t.Fatalf("notify proxy: got %d: %s", notifyRec.Code, notifyRec.Body.String())
	}
	if notifyPath != "/v1/notify/inbox" {
		t.Fatalf("notify path: got %q, want /v1/notify/inbox", notifyPath)
	}
	if notifyHeaders.Get(web.PrincipalHeaderName) != userID || notifyHeaders.Get(tenant.HeaderName) != "acme" {
		t.Fatalf("notify headers mismatch: tenant=%q principal=%q", notifyHeaders.Get(tenant.HeaderName), notifyHeaders.Get(web.PrincipalHeaderName))
	}

	// Authenticated GET to index/search
	idxReq := httptest.NewRequest(http.MethodGet, "/api/v1/index/search?q=NewHandler", nil)
	for _, c := range cookies {
		idxReq.AddCookie(c)
	}
	idxRec := httptest.NewRecorder()
	bff.ServeHTTP(idxRec, idxReq)
	if idxRec.Code != http.StatusOK {
		t.Fatalf("index proxy: got %d: %s", idxRec.Code, idxRec.Body.String())
	}
	if indexPath != "/v1/index/search" {
		t.Fatalf("index path: got %q, want /v1/index/search", indexPath)
	}
	if indexHeaders.Get(tenant.HeaderName) != "acme" || indexHeaders.Get(web.ActorHeaderName) != userID {
		t.Fatalf("index headers mismatch: tenant=%q actor=%q", indexHeaders.Get(tenant.HeaderName), indexHeaders.Get(web.ActorHeaderName))
	}

	// Oversized request body rejected with 413
	bigReq := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/endpoints", strings.NewReader(strings.Repeat("a", 256)))
	bigReq.Header.Set("Origin", "http://localhost:8080")
	bigReq.Header.Set(web.CSRFHeaderName, csrfToken)
	for _, c := range cookies {
		bigReq.AddCookie(c)
	}
	bigRec := httptest.NewRecorder()
	bff.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized webhooks body: got %d, want 413", bigRec.Code)
	}
}

func TestNotifyStreamSSEProxy(t *testing.T) {
	upstreamCanceled := make(chan struct{}, 1)
	var gotTenant, gotPrincipal, gotPath string

	notifyUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotTenant = r.Header.Get(tenant.HeaderName)
		gotPrincipal = r.Header.Get(web.PrincipalHeaderName)

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		_, _ = fmt.Fprintf(w, "id: ntf-1\nevent: notification\ndata: {\"notification_id\":\"ntf-1\",\"title\":\"Review requested\"}\n\n")
		if flusher != nil {
			flusher.Flush()
		}

		<-r.Context().Done()
		select {
		case upstreamCanceled <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(notifyUpstream.Close)

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		NotifyUpstreamURL: notifyUpstream.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	bffSrv := httptest.NewServer(bff)
	t.Cleanup(bffSrv.Close)

	// Unauthenticated rejected with 401
	unauthResp, err := http.Get(bffSrv.URL + "/api/v1/notify/stream")
	if err != nil {
		t.Fatalf("unauth notify SSE get: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth notify SSE: got %d, want 401", unauthResp.StatusCode)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	cookies, _, userID := env.createUserAndLogin(t, "acme", "judy", "strong-passphrase-888")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, bffSrv.URL+"/api/v1/notify/stream", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("notify SSE request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("notify SSE status: got %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("notify SSE X-Accel-Buffering: got %q, want no", resp.Header.Get("X-Accel-Buffering"))
	}
	if resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("notify SSE Cache-Control: got %q, want no-cache", resp.Header.Get("Cache-Control"))
	}

	reader := bufio.NewReader(resp.Body)
	var lines []string
	for range 3 {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("reading notify SSE line: %v", readErr)
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "event: notification") || !strings.Contains(joined, "Review requested") {
		t.Fatalf("unexpected notify SSE chunk: %s", joined)
	}
	if gotPath != "/v1/notify/stream" || gotTenant != "acme" || gotPrincipal != userID {
		t.Fatalf("upstream notify SSE mismatch: path=%q tenant=%q principal=%q", gotPath, gotTenant, gotPrincipal)
	}

	cancel()
	_ = resp.Body.Close()
	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected upstream notify SSE context to cancel on client disconnect")
	}
}

func TestRunProxyBlocksBlobsEndpoints(t *testing.T) {
	env := newTestEnv(t, false, nil, nil)
	cookies, csrfToken, _ := env.createUserAndLogin(t, "acme", "blob-tester", "super-strong-password-1")

	for _, tc := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/api/v1/run/blobs/download?key=other-tenant/art/1.tar.zst"},
		{method: http.MethodPut, path: "/api/v1/run/blobs/upload/up-1/1"},
		{method: http.MethodGet, path: "/api/v1/run/blobs"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set(web.CSRFHeaderName, csrfToken)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s: status = %d, want 404 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestRunLogStreamEndToEndWithRealRunHandlerAndRBAC(t *testing.T) {
	jwks, err := auth.NewJWKSManager(auth.DefaultIssuer, 3, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store:    auth.NewMemoryStore(),
		WebAuthn: auth.NewWebAuthnVerifier(auth.WebAuthnConfig{RPID: "localhost", RPOrigin: "http://localhost:8080"}),
		JWKS:     jwks,
	})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	blobs, err := run.NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1")
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	runStore := run.NewMemoryStore()
	runSvc := run.NewService(runStore, run.WithBlobStorage(blobs))
	runSrv := httptest.NewServer(run.NewHandler(runSvc, run.WithRBACChecker(rbac.NewHTTPChecker(authSrv.URL, nil))))
	t.Cleanup(runSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		RunUpstreamURL:  runSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	bffSrv := httptest.NewServer(bff)
	t.Cleanup(bffSrv.Close)

	env := &testEnv{bff: bff, authSvc: authSvc}
	readerCookies, _, readerID := env.createUserAndLogin(t, "acme", "log-reader", "strong-passphrase-123")
	outsiderCookies, _, _ := env.createUserAndLogin(t, "acme", "log-outsider", "strong-passphrase-456")

	// Grant read permission on acme/core only to readerID.
	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := authSvc.SetRoleBinding(ctx, readerID, "acme/core", auth.RoleRead); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	// Create a run, claim lease, append logs, and complete the job so logs are archived.
	_, jobs, err := runSvc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       "acme/core",
		WorkflowPath: ".stravin/workflows/ci.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    "2222222222222222222222222222222222222222",
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{
				{ID: "test", Name: "test", RunsOn: []string{"ubuntu-latest"}, Steps: []workflow.StepIR{{ID: "unit", Run: "go test"}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}
	claim, err := runSvc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolDefault,
		RunnerInstanceID: "runner-e2e",
		Labels:           []string{"ubuntu-latest"},
		JobID:            jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease: %v", err)
	}
	if _, err := runSvc.AppendJobLogs(ctx, run.AppendLogsInput{
		LeaseID: claim.Lease.LeaseID,
		Tuple:   claim.Lease.Tuple(),
		Chunks: []run.LogChunk{
			{Sequence: 1, StepID: "unit", Data: "ok stravin.dev/platform/internal/run\n"},
		},
	}); err != nil {
		t.Fatalf("AppendJobLogs: %v", err)
	}
	if _, err := runSvc.ReportJobResult(ctx, run.ReportResultInput{
		LeaseID:    claim.Lease.LeaseID,
		Tuple:      claim.Lease.Tuple(),
		Conclusion: run.ConclusionSuccess,
	}); err != nil {
		t.Fatalf("ReportJobResult: %v", err)
	}

	// Unauthorized outsider receives 403 from stravin-run RBAC through BFF.
	outReq, _ := http.NewRequest(http.MethodGet, bffSrv.URL+"/api/v1/run/jobs/"+jobs[0].ID+"/logs/stream", nil)
	for _, c := range outsiderCookies {
		outReq.AddCookie(c)
	}
	outResp, err := http.DefaultClient.Do(outReq)
	if err != nil {
		t.Fatalf("outsider SSE request: %v", err)
	}
	_ = outResp.Body.Close()
	if outResp.StatusCode != http.StatusForbidden {
		t.Fatalf("outsider SSE status = %d, want 403", outResp.StatusCode)
	}

	// Authorized reader receives 200 SSE with event: log and event: eof.
	readReq, _ := http.NewRequest(http.MethodGet, bffSrv.URL+"/api/v1/run/jobs/"+jobs[0].ID+"/logs/stream", nil)
	for _, c := range readerCookies {
		readReq.AddCookie(c)
	}
	readResp, err := http.DefaultClient.Do(readReq)
	if err != nil {
		t.Fatalf("reader SSE request: %v", err)
	}
	defer func() { _ = readResp.Body.Close() }()
	if readResp.StatusCode != http.StatusOK {
		t.Fatalf("reader SSE status = %d, want 200", readResp.StatusCode)
	}
	rawBody, err := io.ReadAll(readResp.Body)
	if err != nil {
		t.Fatalf("read SSE body: %v", err)
	}
	body := string(rawBody)
	if !strings.Contains(body, "event: log") || !strings.Contains(body, "ok stravin.dev/platform/internal/run") {
		t.Fatalf("expected streamed log chunk, got:\n%s", body)
	}
	if !strings.Contains(body, "event: eof\ndata: {}\n\n") {
		t.Fatalf("expected event: eof, got:\n%s", body)
	}
}

func TestReviewPRDiffProxyForwardsCommitAndRangeQueryParams(t *testing.T) {
	var capturedPath, capturedQuery string
	reviewStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		capturedQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"base_oid":"aaa","head_oid":"bbb","files":[]}`))
	}))
	t.Cleanup(reviewStub.Close)

	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store: auth.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewStub.URL,
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{authSvc: authSvc, bff: bff}
	cookies, _, principalID := env.createUserAndLogin(t, "acme", "diffuser", "StravinPass!123")
	if _, err := authSvc.SetRoleBinding(tenant.WithTenant(context.Background(), "acme"), principalID, "acme/widgets", auth.RoleRead); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	cases := []struct {
		name      string
		query     string
		wantQuery string
	}{
		{
			name:      "single commit query",
			query:     "commit=1111111111111111111111111111111111111111",
			wantQuery: "commit=1111111111111111111111111111111111111111",
		},
		{
			name:      "range query",
			query:     "base_oid=0000000000000000000000000000000000000000&head_oid=2222222222222222222222222222222222222222",
			wantQuery: "base_oid=0000000000000000000000000000000000000000&head_oid=2222222222222222222222222222222222222222",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capturedPath, capturedQuery = "", ""
			req := httptest.NewRequest(http.MethodGet, "/api/v1/review/repos/acme%2Fwidgets/pulls/42/diff?"+tc.query, nil)
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			bff.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			if capturedPath != "/v1/repos/acme/widgets/pulls/42/diff" {
				t.Fatalf("upstream path=%q, want /v1/repos/acme/widgets/pulls/42/diff", capturedPath)
			}
			if capturedQuery != tc.wantQuery {
				t.Fatalf("upstream query=%q, want %q", capturedQuery, tc.wantQuery)
			}
		})
	}
}
