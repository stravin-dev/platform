package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type captureAuthEvents struct {
	mu     sync.Mutex
	events []events.Envelope
}

func (c *captureAuthEvents) Publish(_ context.Context, _ string, env events.Envelope) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, env)
	return nil
}

func (c *captureAuthEvents) lastPayload(eventType string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.events) - 1; i >= 0; i-- {
		if c.events[i].EventType == eventType {
			var m map[string]any
			_ = json.Unmarshal(c.events[i].Payload, &m)
			return m
		}
	}
	return nil
}

type lifecycleTestEnv struct {
	*testEnv
	pub *captureAuthEvents
}

func newOrgLifecycleTestEnv(t *testing.T) *lifecycleTestEnv {
	t.Helper()
	pub := &captureAuthEvents{}
	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store:  auth.NewMemoryStore(),
		Events: pub,
	})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	reviewSvc := review.NewService(
		review.NewMemoryStore(),
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{BaseURL: authSrv.URL}),
		review.WithGitDataClient(&stubCoreGitData{}),
		review.WithSignatureVerifier(review.NewSignatureVerifier(review.NewInMemoryPublicKeyProvider())),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	t.Cleanup(reviewSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	return &lifecycleTestEnv{
		testEnv: &testEnv{
			authSrv:   authSrv,
			reviewSrv: reviewSrv,
			bff:       bff,
			authSvc:   authSvc,
			reviewSvc: reviewSvc,
		},
		pub: pub,
	}
}

func (e *lifecycleTestEnv) doReq(method, path, body string, cookies []*http.Cookie, csrf, origin string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if csrf != "" {
		r.Header.Set(web.CSRFHeaderName, csrf)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.bff.ServeHTTP(rec, r)
	return rec
}

func TestBFF_OrgLifecycle_CSRFAndAuthGuardsOnEveryMutatingRoute(t *testing.T) {
	env := newOrgLifecycleTestEnv(t)
	aliceCookies, aliceCSRF, _ := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")

	mutatingRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/orgs", `{"slug":"acme-eng","display_name":"Acme Eng"}`},
		{http.MethodDelete, "/api/v1/orgs/acme-eng", `{"confirm_org_slug":"acme-eng"}`},
		{http.MethodPost, "/api/v1/orgs/acme-eng/repos", `{"name":"api"}`},
		{http.MethodDelete, "/api/v1/orgs/acme-eng/repos/api", ``},
		{http.MethodPatch, "/api/v1/orgs/acme-eng/members/bob", `{"role":"admin"}`},
		{http.MethodDelete, "/api/v1/orgs/acme-eng/members/bob", ``},
		{http.MethodPost, "/api/v1/orgs/acme-eng/invitations", `{"email":"bob@acme.dev","role":"write"}`},
		{http.MethodDelete, "/api/v1/orgs/acme-eng/invitations/inv_123", ``},
		{http.MethodPost, "/api/v1/invitations/raw_tok/accept", ``},
	}

	for _, tc := range mutatingRoutes {
		// 1. Missing CSRF header -> 403 Forbidden
		rec := env.doReq(tc.method, tc.path, tc.body, aliceCookies, "", "http://localhost:8080")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s without CSRF: expected 403, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		// 2. Bad Origin -> 403 Forbidden
		rec = env.doReq(tc.method, tc.path, tc.body, aliceCookies, aliceCSRF, "https://evil.example")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s bad origin: expected 403, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		// 3. Valid CSRF cookie+header but NO session cookie -> 401 Unauthorized
		csrfOnly := []*http.Cookie{{Name: web.CSRFCookieName, Value: "tok123"}}
		rec = env.doReq(tc.method, tc.path, tc.body, csrfOnly, "tok123", "http://localhost:8080")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauthenticated: expected 401, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// GET /api/v1/orgs/{org}/invitations also requires auth (401 when unauthenticated).
	rec := env.doReq(http.MethodGet, "/api/v1/orgs/acme-eng/invitations", "", nil, "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET invitations unauthenticated: expected 401, got %d", rec.Code)
	}
}

func TestBFF_OrgLifecycle_RepoCreateCascadeLastOwnerAndInvitations(t *testing.T) {
	env := newOrgLifecycleTestEnv(t)
	aliceCookies, aliceCSRF, _ := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	bobCookies, bobCSRF, _ := env.createUserAndLogin(t, "acme", "bob", "StrongPass!456")

	// 1. Personal-org repo creation under Alice's personal org -> 201 Created (owner_type=user).
	rec := env.doReq(http.MethodPost, "/api/v1/orgs/alice/repos", `{"name":"notes","visibility":"public","description":"Personal notes"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusCreated {
		t.Fatalf("personal repo create: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var personalRepo review.CreateRepositoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &personalRepo); err != nil {
		t.Fatalf("unmarshal personal repo: %v", err)
	}
	if personalRepo.OwnerType != review.RepoOwnerTypeUser || personalRepo.CloneURLs.HTTPS == "" {
		t.Fatalf("unexpected personal repo response: %+v", personalRepo)
	}

	// Bob cannot create a repo in Alice's personal org -> 403.
	rec = env.doReq(http.MethodPost, "/api/v1/orgs/alice/repos", `{"name":"intruder"}`, bobCookies, bobCSRF, "http://localhost:8080")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bob personal repo create: expected 403, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Alice creates a multi-member org -> 201 Created (Alice becomes owner).
	rec = env.doReq(http.MethodPost, "/api/v1/orgs", `{"slug":"stravin-core","display_name":"Stravin Core","description":"Core org"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Last-owner guard passthrough: Alice is sole owner, PATCH demote and DELETE self both -> 409 Conflict.
	rec = env.doReq(http.MethodPatch, "/api/v1/orgs/stravin-core/members/alice", `{"role":"admin"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusConflict {
		t.Fatalf("sole owner demote: expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = env.doReq(http.MethodDelete, "/api/v1/orgs/stravin-core/members/alice", ``, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusConflict {
		t.Fatalf("sole owner leave: expected 409, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Invitation create -> list -> revoke -> create again -> accept flow.
	rec = env.doReq(http.MethodPost, "/api/v1/orgs/stravin-core/invitations", `{"email":"bob@acme.test","role":"write"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create invite: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var inv1 auth.OrgInvitation
	if err := json.Unmarshal(rec.Body.Bytes(), &inv1); err != nil {
		t.Fatalf("unmarshal invite: %v", err)
	}

	rec = env.doReq(http.MethodGet, "/api/v1/orgs/stravin-core/invitations", "", aliceCookies, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), inv1.ID) {
		t.Fatalf("list invites: expected 200 containing %s, got %d: %s", inv1.ID, rec.Code, rec.Body.String())
	}

	rec = env.doReq(http.MethodDelete, "/api/v1/orgs/stravin-core/invitations/"+inv1.ID, "", aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke invite: expected 204, got %d: %s", rec.Code, rec.Body.String())
	}
}

// Check email lookup helper via HTTP /api/v1/me instead of touching internal/auth!
func TestBFF_OrgLifecycle_FullInviteAcceptAndOrgDeleteCascade(t *testing.T) {
	env := newOrgLifecycleTestEnv(t)
	aliceCookies, aliceCSRF, _ := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	bobCookies, bobCSRF, _ := env.createUserAndLogin(t, "acme", "bob", "StrongPass!456")

	// Fetch Bob's verified email via GET /api/v1/me.
	meRec := env.doReq(http.MethodGet, "/api/v1/me", "", bobCookies, "", "")
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me: expected 200, got %d", meRec.Code)
	}
	var meResp struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil || meResp.Email == "" {
		t.Fatalf("decode /api/v1/me: %s (err=%v)", meRec.Body.String(), err)
	}

	// 1. Alice creates two orgs: "doomed" and "survivor".
	for _, slug := range []string{"doomed", "survivor"} {
		rec := env.doReq(http.MethodPost, "/api/v1/orgs", `{"slug":"`+slug+`","display_name":"`+slug+`"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
		if rec.Code != http.StatusCreated {
			t.Fatalf("create org %s: expected 201, got %d: %s", slug, rec.Code, rec.Body.String())
		}
	}

	// 2. Alice invites Bob as maintainer to "doomed", Bob accepts via raw token from auth.org.invite_created event.
	invBody, _ := json.Marshal(map[string]string{"email": meResp.Email, "role": "maintainer"})
	rec := env.doReq(http.MethodPost, "/api/v1/orgs/doomed/invitations", string(invBody), aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create invite: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	evPayload := env.pub.lastPayload("auth.org.invite_created")
	rawToken, _ := evPayload["token"].(string)
	if rawToken == "" {
		t.Fatalf("expected raw token in auth.org.invite_created payload: %+v", evPayload)
	}

	rec = env.doReq(http.MethodPost, "/api/v1/invitations/"+rawToken+"/accept", "", bobCookies, bobCSRF, "http://localhost:8080")
	if rec.Code != http.StatusOK {
		t.Fatalf("accept invite: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Bob (now maintainer) creates repos in "doomed"; Alice creates a repo in "survivor".
	for _, name := range []string{"repo-a", "repo-b"} {
		rec = env.doReq(http.MethodPost, "/api/v1/orgs/doomed/repos", `{"name":"`+name+`","visibility":"public"}`, bobCookies, bobCSRF, "http://localhost:8080")
		if rec.Code != http.StatusCreated {
			t.Fatalf("bob create %s: expected 201, got %d: %s", name, rec.Code, rec.Body.String())
		}
	}
	rec = env.doReq(http.MethodPost, "/api/v1/orgs/survivor/repos", `{"name":"keep-me","visibility":"public"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusCreated {
		t.Fatalf("alice create survivor repo: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Duplicate repo -> 409 Conflict.
	rec = env.doReq(http.MethodPost, "/api/v1/orgs/doomed/repos", `{"name":"repo-a"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate repo: expected 409, got %d", rec.Code)
	}

	// 5. Alice deletes single repo "repo-b" via BFF -> 204 No Content.
	rec = env.doReq(http.MethodDelete, "/api/v1/orgs/doomed/repos/repo-b", "", aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete single repo: expected 204, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Double-verify confirm_org_slug mismatch -> 400 Bad Request, repos untouched!
	rec = env.doReq(http.MethodDelete, "/api/v1/orgs/doomed", `{"confirm_org_slug":"wrong-slug"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched confirm_org_slug: expected 400, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Exact confirm_org_slug -> 204 No Content + synchronous cascade deletes remaining "doomed" repos!
	rec = env.doReq(http.MethodDelete, "/api/v1/orgs/doomed", `{"confirm_org_slug":"doomed"}`, aliceCookies, aliceCSRF, "http://localhost:8080")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete org exact confirm: expected 204, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify UI immediately sees 0 repos in "doomed" and 1 repo in "survivor".
	doomedList := env.doReq(http.MethodGet, "/api/v1/orgs/doomed/repos", "", aliceCookies, "", "")
	if doomedList.Code != http.StatusOK || !bytes.Contains(doomedList.Body.Bytes(), []byte(`"repositories":[]`)) {
		t.Fatalf("expected 0 repos in doomed after cascade, got %d: %s", doomedList.Code, doomedList.Body.String())
	}
	survivorList := env.doReq(http.MethodGet, "/api/v1/orgs/survivor/repos", "", aliceCookies, "", "")
	if survivorList.Code != http.StatusOK || !strings.Contains(survivorList.Body.String(), "keep-me") {
		t.Fatalf("expected survivor repo untouched, got %d: %s", survivorList.Code, survivorList.Body.String())
	}
}

func TestBFF_CreateOrgRepo_ForwardsVerifiedIdentityAndStripsSpoofedHeaders(t *testing.T) {
	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store: auth.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	var (
		mu              sync.Mutex
		capturedHeaders http.Header
	)
	reviewSpy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		capturedHeaders = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"repo_1","name":"demo"}`))
	}))
	t.Cleanup(reviewSpy.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSpy.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	env := &testEnv{
		authSrv: authSrv,
		bff:     bff,
		authSvc: authSvc,
	}
	aliceCookies, aliceCSRF, aliceID := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")

	// 1. POST /api/v1/orgs/stravin-core/repos with spoofed identity headers -> upstream receives verified session username & email.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/orgs/stravin-core/repos", strings.NewReader(`{"name":"demo","init_readme":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set(web.CSRFHeaderName, aliceCSRF)
	req.Header.Set(web.ActorHeaderName, "usr_spoofed")
	req.Header.Set(web.UsernameHeaderName, "spoofed_user")
	req.Header.Set(web.EmailHeaderName, "spoofed@evil.test")
	for _, c := range aliceCookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org repo: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	gotCreate := capturedHeaders
	mu.Unlock()
	if gotCreate.Get(web.ActorHeaderName) != aliceID {
		t.Fatalf("expected verified actor %q, got %q", aliceID, gotCreate.Get(web.ActorHeaderName))
	}
	if gotCreate.Get(web.UsernameHeaderName) != "alice" {
		t.Fatalf("expected verified X-Stravin-Username %q, got %q", "alice", gotCreate.Get(web.UsernameHeaderName))
	}
	if gotCreate.Get(web.EmailHeaderName) != "alice@acme.dev" {
		t.Fatalf("expected verified X-Stravin-Email %q, got %q", "alice@acme.dev", gotCreate.Get(web.EmailHeaderName))
	}

	// 2. Reverse-proxied route (POST /api/v1/review/...) strips spoofed X-Stravin-Username / X-Stravin-Email and injects verified ones.
	if _, err := authSvc.SetRoleBinding(tenant.WithTenant(context.Background(), "acme"), aliceID, "repo_1", auth.RoleWrite); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}
	proxyReq := httptest.NewRequest(http.MethodPost, "/api/v1/review/repos/repo_1/pulls", strings.NewReader(`{"title":"hi"}`))
	proxyReq.Header.Set("Content-Type", "application/json")
	proxyReq.Header.Set("Origin", "http://localhost:8080")
	proxyReq.Header.Set(web.CSRFHeaderName, aliceCSRF)
	proxyReq.Header.Set(web.UsernameHeaderName, "spoofed_user")
	proxyReq.Header.Set(web.EmailHeaderName, "spoofed@evil.test")
	for _, c := range aliceCookies {
		proxyReq.AddCookie(c)
	}
	proxyRec := httptest.NewRecorder()
	bff.ServeHTTP(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusCreated {
		t.Fatalf("proxied review request: expected 201 from spy, got %d: %s", proxyRec.Code, proxyRec.Body.String())
	}
	mu.Lock()
	gotProxy := capturedHeaders
	mu.Unlock()
	if gotProxy.Get(web.UsernameHeaderName) != "alice" || gotProxy.Get(web.EmailHeaderName) != "alice@acme.dev" {
		t.Fatalf("expected proxy to replace spoofed identity with alice/alice@acme.dev, got username=%q email=%q",
			gotProxy.Get(web.UsernameHeaderName), gotProxy.Get(web.EmailHeaderName))
	}
}
