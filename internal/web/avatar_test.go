package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/pkg/tenant"
)

func makeWebTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 100, G: 197, B: 185, A: 200})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestWebBFFAvatarProxyHeadersCachingCSRFAndUpload(t *testing.T) {
	authSvc, err := auth.NewService(auth.ServiceConfig{})
	require.NoError(t, err)
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authSrv.Close()

	ctx := tenant.WithTenant(context.Background(), "t-web")
	alice, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	require.NoError(t, err)
	aliceLogin, err := authSvc.LoginWithPassword(ctx, "alice", "correct-horse-battery-staple", 0)
	require.NoError(t, err)

	rootOrg, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "hello",
		DisplayName: "Hello",
	})
	require.NoError(t, err)
	_, err = authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "world",
		ParentID:    rootOrg.ID,
		DisplayName: "World",
	})
	require.NoError(t, err)

	h, err := NewHandler(Config{
		AuthUpstreamURL: authSrv.URL,
		DefaultTenantID: "t-web",
		AllowedOrigins:  []string{"http://localhost:3000"},
		HTTPClient:      authSrv.Client(),
	})
	require.NoError(t, err)

	// 1. Public anonymous GET /api/v1/avatars/users/alice -> SVG + sandbox CSP + nosniff + ETag.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/avatars/users/alice", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, auth.AvatarSVGContentType, rec.Header().Get("Content-Type"))
	require.Equal(t, SandboxBlobCSP, rec.Header().Get("Content-Security-Policy"))
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	require.Equal(t, auth.AvatarGeneratedCacheControl, rec.Header().Get("Cache-Control"))
	etag := rec.Header().Get("ETag")
	require.NotEmpty(t, etag)

	// Conditional If-None-Match -> 304 Not Modified.
	req304 := httptest.NewRequest(http.MethodGet, "/api/v1/avatars/users/alice", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	require.Equal(t, http.StatusNotModified, rec304.Code)
	require.Empty(t, rec304.Body.Bytes())
	require.Equal(t, SandboxBlobCSP, rec304.Header().Get("Content-Security-Policy"))

	// 2. Public anonymous GET /api/v1/avatars/orgs/hello%2Fworld -> nested org SVG.
	orgReq := httptest.NewRequest(http.MethodGet, "/api/v1/avatars/orgs/"+url.PathEscape("hello/world"), nil)
	orgRec := httptest.NewRecorder()
	h.ServeHTTP(orgRec, orgReq)
	require.Equal(t, http.StatusOK, orgRec.Code)
	require.Equal(t, auth.AvatarSVGContentType, orgRec.Header().Get("Content-Type"))
	require.Equal(t, SandboxBlobCSP, orgRec.Header().Get("Content-Security-Policy"))

	// 3. PUT without CSRF rejected with 403.
	pngBytes := makeWebTestPNG(t)
	noCSRF := httptest.NewRequest(http.MethodPut, "/api/v1/users/alice/avatar", bytes.NewReader(pngBytes))
	noCSRF.AddCookie(&http.Cookie{Name: SessionCookieName, Value: aliceLogin.SessionSecret})
	noCSRF.AddCookie(&http.Cookie{Name: TenantCookieName, Value: "t-web"})
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRF)
	require.Equal(t, http.StatusForbidden, noCSRFRec.Code)

	// 4. PUT with CSRF + session uploads PNG cleanly and updates /api/v1/me avatar_url.
	csrf := "test-csrf-token-123"
	upReq := httptest.NewRequest(http.MethodPut, "/api/v1/users/alice/avatar", bytes.NewReader(pngBytes))
	upReq.Header.Set("Origin", "http://localhost:3000")
	upReq.Header.Set(CSRFHeaderName, csrf)
	upReq.Header.Set("Content-Type", "image/png")
	upReq.AddCookie(&http.Cookie{Name: CSRFCookieName, Value: csrf})
	upReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: aliceLogin.SessionSecret})
	upReq.AddCookie(&http.Cookie{Name: TenantCookieName, Value: "t-web"})
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	require.Equal(t, http.StatusOK, upRec.Code)

	var view auth.UserProfileView
	require.NoError(t, json.Unmarshal(upRec.Body.Bytes(), &view))
	require.True(t, strings.HasPrefix(view.AvatarURL, "/api/v1/avatars/users/alice?v="))

	// GET /api/v1/me returns updated custom avatar_url.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: aliceLogin.SessionSecret})
	meReq.AddCookie(&http.Cookie{Name: TenantCookieName, Value: "t-web"})
	meRec := httptest.NewRecorder()
	h.ServeHTTP(meRec, meReq)
	require.Equal(t, http.StatusOK, meRec.Code)
	var mePayload map[string]any
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &mePayload))
	require.Equal(t, view.AvatarURL, mePayload["avatar_url"])

	// DELETE /api/v1/users/alice/avatar with CSRF restores generated SVG.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/users/alice/avatar", nil)
	delReq.Header.Set("Origin", "http://localhost:3000")
	delReq.Header.Set(CSRFHeaderName, csrf)
	delReq.AddCookie(&http.Cookie{Name: CSRFCookieName, Value: csrf})
	delReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: aliceLogin.SessionSecret})
	delReq.AddCookie(&http.Cookie{Name: TenantCookieName, Value: "t-web"})
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code)

	afterDelReq := httptest.NewRequest(http.MethodGet, "/api/v1/avatars/users/alice", nil)
	afterDelRec := httptest.NewRecorder()
	h.ServeHTTP(afterDelRec, afterDelReq)
	require.Equal(t, http.StatusOK, afterDelRec.Code)
	require.Equal(t, auth.AvatarSVGContentType, afterDelRec.Header().Get("Content-Type"))
}
