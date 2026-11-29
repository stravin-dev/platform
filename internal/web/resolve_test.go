package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

func TestBFFResolveBarePath(t *testing.T) {
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authSrv.Close()

	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(reviewStore)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewSrv.Close()

	ctx := tenant.WithTenant(context.Background(), "t1")
	alice, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@acme.test",
		Password: "password1234",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal alice: %v", err)
	}
	_, err = authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "bob",
		Email:    "bob@acme.test",
		Password: "password1234",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal bob: %v", err)
	}

	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme",
	}); err != nil {
		t.Fatalf("CreateOrganization acme: %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "old-corp",
		DisplayName: "Old Corp",
	}); err != nil {
		t.Fatalf("CreateOrganization old-corp: %v", err)
	}
	newCorpSlug := "new-corp"
	if _, err := authSvc.MoveOrganization(ctx, alice.ID, "old-corp", auth.MoveOrganizationRequest{
		Slug: &newCorpSlug,
	}); err != nil {
		t.Fatalf("MoveOrganization old-corp -> new-corp: %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "old-eng",
		ParentPath:  "acme",
		DisplayName: "Eng",
	}); err != nil {
		t.Fatalf("CreateOrganization acme/old-eng: %v", err)
	}
	newSlug := "eng"
	if _, err := authSvc.MoveOrganization(ctx, alice.ID, "acme/old-eng", auth.MoveOrganizationRequest{
		Slug: &newSlug,
	}); err != nil {
		t.Fatalf("MoveOrganization acme/old-eng -> acme/eng: %v", err)
	}

	// Seed repos: public root-org repo, public nested-org repo, private repo.
	if _, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "acme",
		Name:       "widgets",
		Visibility: review.RepoVisibilityPublic,
	}); err != nil {
		t.Fatalf("UpsertRepository acme/widgets: %v", err)
	}
	if _, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "acme/eng",
		Name:       "api",
		Visibility: review.RepoVisibilityPublic,
	}); err != nil {
		t.Fatalf("UpsertRepository acme/eng/api: %v", err)
	}
	if _, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "acme",
		Name:       "secret",
		Visibility: review.RepoVisibilityPrivate,
	}); err != nil {
		t.Fatalf("UpsertRepository acme/secret: %v", err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, alice.ID, "acme/secret", auth.RoleRead); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	aliceLogin, err := authSvc.LoginWithPassword(ctx, "alice", "password1234", 0)
	if err != nil {
		t.Fatalf("LoginWithPassword alice: %v", err)
	}
	bobLogin, err := authSvc.LoginWithPassword(ctx, "bob", "password1234", 0)
	if err != nil {
		t.Fatalf("LoginWithPassword bob: %v", err)
	}

	h, err := NewHandler(Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		DefaultTenantID:   "t1",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	callResolve := func(rawPath, sessionSecret string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/resolve?path="+url.QueryEscape(rawPath), nil)
		if sessionSecret != "" {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: sessionSecret})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Sub-org resolves as org (no redirect).
	rec := callResolve("acme/eng", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("acme/eng: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got ResolvePathResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Kind != "org" || got.Org != "acme/eng" || got.CanonicalPath != "acme/eng" || got.Redirect {
		t.Fatalf("unexpected sub-org resolve: %+v", got)
	}

	// 2. Redirect alias resolves as org with redirect=true and canonical_path.
	rec = callResolve("acme/old-eng", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("acme/old-eng: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got = ResolvePathResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Kind != "org" || got.Org != "acme/eng" || got.CanonicalPath != "acme/eng" || !got.Redirect {
		t.Fatalf("unexpected alias resolve: %+v", got)
	}

	// 3. Public repo under root org.
	rec = callResolve("acme/widgets", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("acme/widgets: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got = ResolvePathResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Kind != "repo" || got.Org != "acme" || got.Repo != "widgets" {
		t.Fatalf("unexpected root repo resolve: %+v", got)
	}

	// 4. Public repo under nested org.
	rec = callResolve("acme/eng/api", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("acme/eng/api: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got = ResolvePathResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Kind != "repo" || got.Org != "acme/eng" || got.Repo != "api" {
		t.Fatalf("unexpected nested repo resolve: %+v", got)
	}

	// 5a. Private repo for anonymous caller -> 404 (no existence leak).
	rec = callResolve("acme/secret", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("acme/secret anon: expected 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5b. Private repo for unauthorized authenticated caller -> 404.
	rec = callResolve("acme/secret", bobLogin.SessionSecret)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("acme/secret bob: expected 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5c. Private repo for authorized caller -> 200 repo.
	rec = callResolve("acme/secret", aliceLogin.SessionSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("acme/secret alice: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got = ResolvePathResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Kind != "repo" || got.Org != "acme" || got.Repo != "secret" {
		t.Fatalf("unexpected authorized private repo resolve: %+v", got)
	}

	// 6. Nonexistent path -> 404.
	rec = callResolve("acme/does-not-exist", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("acme/does-not-exist: expected 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. 1-segment personal org / user -> kind: "user".
	rec = callResolve("alice", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("alice: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got = ResolvePathResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode alice: %v", err)
	}
	if got.Kind != "user" || got.Username != "alice" || got.CanonicalPath != "alice" || got.Org != "" {
		t.Fatalf("unexpected 1-segment user resolve: %+v", got)
	}

	// 8. 1-segment non-personal org -> kind: "org".
	rec = callResolve("acme", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("acme: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got = ResolvePathResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode acme: %v", err)
	}
	if got.Kind != "org" || got.Org != "acme" || got.CanonicalPath != "acme" || got.Redirect || got.Username != "" {
		t.Fatalf("unexpected 1-segment org resolve: %+v", got)
	}

	// 9. 1-segment org redirect alias -> kind: "org" + redirect: true.
	rec = callResolve("old-corp", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("old-corp: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got = ResolvePathResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode old-corp: %v", err)
	}
	if got.Kind != "org" || got.Org != "new-corp" || got.CanonicalPath != "new-corp" || !got.Redirect {
		t.Fatalf("unexpected 1-segment org alias resolve: %+v", got)
	}

	// 10. 1-segment nonexistent -> 404.
	rec = callResolve("nobody-here", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nobody-here: expected 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// 11. Invalid paths -> 400 Bad Request.
	for _, bad := range []string{"", "-", "a/b/c/d/e/f", "acme/../secret", "acme/-/settings"} {
		rec = callResolve(bad, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad path %q: expected 400, got %d: %s", bad, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
	}
}
