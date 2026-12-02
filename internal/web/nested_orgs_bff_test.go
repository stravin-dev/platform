package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

func TestNestedOrgsTeamOverlaysProvenanceAndResolveBFF(t *testing.T) {
	authStore := auth.NewMemoryStore()
	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store: authStore,
	})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	ctx := tenant.WithTenant(context.Background(), "default")
	alice, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal alice: %v", err)
	}
	bob, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "bob",
		Email:    "bob@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal bob: %v", err)
	}
	loginRes, err := authSvc.LoginWithPassword(ctx, "alice", "correct-horse-battery-staple", time.Hour)
	if err != nil {
		t.Fatalf("LoginWithPassword: %v", err)
	}

	authServer := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authServer.Close()

	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(
		reviewStore,
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{BaseURL: authServer.URL}),
		review.WithRouteMapPublisher(review.NewMemoryRouteMapPublisher()),
	)
	reviewServer := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewServer.Close()

	bff, err := NewHandler(Config{
		AuthUpstreamURL:   authServer.URL,
		ReviewUpstreamURL: reviewServer.URL,
		DefaultTenantID:   "default",
		AllowedOrigins:    []string{"http://localhost:8080"},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	csrfToken := "csrf_nested_orgs_test_token"
	doMutate := func(method, path string, payload any, withCSRF bool) *httptest.ResponseRecorder {
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:8080")
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: loginRes.SessionSecret})
		if withCSRF {
			req.AddCookie(&http.Cookie{Name: CSRFCookieName, Value: csrfToken})
			req.Header.Set(CSRFHeaderName, csrfToken)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}
	doGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: loginRes.SessionSecret})
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. CSRF rejection on mutation without token.
	rec := doMutate(http.MethodPost, "/api/v1/orgs", map[string]any{
		"slug": "acme", "display_name": "Acme Corp",
	}, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF failure, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Create root org "acme".
	rec = doMutate(http.MethodPost, "/api/v1/orgs", map[string]any{
		"slug": "acme", "display_name": "Acme Corp",
	}, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create root org: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var rootOrg auth.OrganizationView
	_ = json.Unmarshal(rec.Body.Bytes(), &rootOrg)

	// 3. Create sub-org "eng" under "acme".
	rec = doMutate(http.MethodPost, "/api/v1/orgs", map[string]any{
		"slug": "eng", "display_name": "Engineering", "parent_id": rootOrg.ID,
	}, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sub-org: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var engOrg auth.OrganizationView
	_ = json.Unmarshal(rec.Body.Bytes(), &engOrg)
	if engOrg.FullPath != "acme/eng" || engOrg.Depth != 1 {
		t.Fatalf("unexpected sub-org view: %+v", engOrg)
	}

	// 4. List children of "acme".
	rec = doGet("/api/v1/orgs/acme/children")
	if rec.Code != http.StatusOK {
		t.Fatalf("list children: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var childrenResp struct {
		Organizations []auth.OrganizationView `json:"organizations"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &childrenResp)
	if len(childrenResp.Organizations) != 1 || childrenResp.Organizations[0].FullPath != "acme/eng" {
		t.Fatalf("unexpected children response: %+v", childrenResp.Organizations)
	}

	// 5. Add bob to root org "acme", create team "infosec" in "acme", and bind write role to descendant sub-org "acme/eng".
	if _, err := authSvc.UpsertOrgMembership(ctx, alice.ID, "acme", "bob", auth.RoleRead, auth.MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership bob in acme: %v", err)
	}
	rec = doMutate(http.MethodPost, "/api/v1/orgs/acme/teams", map[string]any{
		"slug": "infosec", "name": "InfoSec Auditors", "description": "Scoped team overlay",
	}, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create team: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doMutate(http.MethodPut, "/api/v1/orgs/acme/teams/infosec/members/bob", nil, true)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("add team member: expected 204, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doMutate(http.MethodPost, "/api/v1/orgs/acme/teams/infosec/bindings", map[string]any{
		"target_type": "org",
		"target_id":   engOrg.ID,
		"role":        "write",
	}, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add team binding: expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var binding auth.TeamRoleBinding
	_ = json.Unmarshal(rec.Body.Bytes(), &binding)

	rec = doGet("/api/v1/orgs/acme/teams/infosec/bindings")
	if rec.Code != http.StatusOK {
		t.Fatalf("list team bindings: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Query permission provenance for bob (team overlay) on acme/eng/api.
	rec = doGet("/api/v1/rbac/provenance?principal_id=" + url.QueryEscape(bob.ID) + "&target=" + url.QueryEscape("acme/eng/api"))
	if rec.Code != http.StatusOK {
		t.Fatalf("provenance bob: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var prov auth.PermissionProvenance
	_ = json.Unmarshal(rec.Body.Bytes(), &prov)
	if prov.EffectiveRole != auth.RoleWrite || len(prov.Entries) == 0 {
		t.Fatalf("expected bob write provenance via infosec team, got %+v", prov)
	}

	// 7. Delete team binding.
	rec = doMutate(http.MethodDelete, "/api/v1/orgs/acme/teams/infosec/bindings/"+url.PathEscape(binding.ID), nil, true)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete team binding: expected 204, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. Move/rename sub-org "acme/eng" -> "acme/platform" and verify redirect alias via /api/v1/orgs/resolve.
	rec = doMutate(http.MethodPatch, "/api/v1/orgs/"+url.PathEscape("acme/eng")+"/move", map[string]any{
		"slug": "platform",
	}, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("move sub-org: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doGet("/api/v1/orgs/resolve?path=" + url.QueryEscape("acme/eng"))
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve old path: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resolved auth.OrgResolveResult
	_ = json.Unmarshal(rec.Body.Bytes(), &resolved)
	if !resolved.Redirect || resolved.CanonicalPath != "acme/platform" {
		t.Fatalf("expected redirect to acme/platform, got %+v", resolved)
	}

	// 9. Verify alice provenance on moved org path.
	rec = doGet("/api/v1/rbac/provenance?principal_id=" + url.QueryEscape(alice.ID) + "&target=" + url.QueryEscape("acme/platform/api"))
	if rec.Code != http.StatusOK {
		t.Fatalf("provenance alice: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestParsePRRoute_SupportsDashSeparatorAndLegacy(t *testing.T) {
	cases := []struct {
		path   string
		tenant string
		repo   string
		pr     string
		ok     bool
	}{
		{"/acme/widgets/pulls/42", "acme", "widgets", "42", true},
		{"/acme/widgets/-/pulls/42", "acme", "widgets", "42", true},
		{"/acme/widgets/pulls/42/commits/3489f0b1234567890abcdef1234567890abcdef1", "acme", "widgets", "42", true},
		{"/acme/eng/widgets/pulls/42", "acme", "widgets", "42", true},
		{"/acme/eng/widgets/pulls/42/commits/3489f0b1234567890abcdef1234567890abcdef1", "acme", "widgets", "42", true},
		{"/acme/eng/payments/ledger/pulls/7", "acme", "ledger", "7", true},
		{"/acme/eng/payments/ledger/-/pulls/7", "acme", "ledger", "7", true},
		{"/acme/eng/payments/ledger/-/pulls/7/commits/3489f0b1234567890abcdef1234567890abcdef1", "acme", "ledger", "7", true},
		{"/acme/widgets/tree/main/pulls/42", "", "", "", false},
		{"/acme/eng/-/settings", "", "", "", false},
		{"/a/b/c/d/e/f/g/-/pulls/1", "", "", "", false},
		{"/a/b/c/d/e/f/pulls/1", "", "", "", false},
	}
	for _, tc := range cases {
		gotT, gotR, gotP, gotOK := parsePRRoute(tc.path)
		if gotOK != tc.ok || gotT != tc.tenant || gotR != tc.repo || gotP != tc.pr {
			t.Errorf("parsePRRoute(%q) = (%q, %q, %q, %v), want (%q, %q, %q, %v)",
				tc.path, gotT, gotR, gotP, gotOK, tc.tenant, tc.repo, tc.pr, tc.ok)
		}
	}
}

func TestListOrgChildrenBFF_RecursiveAndRepoCommitEnrichment(t *testing.T) {
	authStore := auth.NewMemoryStore()
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: authStore})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	ctx := tenant.WithTenant(context.Background(), "default")
	alice, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal alice: %v", err)
	}
	loginRes, err := authSvc.LoginWithPassword(ctx, "alice", "correct-horse-battery-staple", time.Hour)
	if err != nil {
		t.Fatalf("LoginWithPassword: %v", err)
	}

	rootOrg, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization acme: %v", err)
	}
	engOrg, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "eng",
		DisplayName: "Engineering",
		ParentID:    rootOrg.ID,
	})
	if err != nil {
		t.Fatalf("CreateOrganization eng: %v", err)
	}
	paymentsOrg, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "payments",
		DisplayName: "Payments",
		ParentID:    engOrg.ID,
	})
	if err != nil {
		t.Fatalf("CreateOrganization payments: %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "empty-sub",
		DisplayName: "Empty Sub",
		ParentID:    rootOrg.ID,
	}); err != nil {
		t.Fatalf("CreateOrganization empty-sub: %v", err)
	}

	authServer := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authServer.Close()

	reviewStore := review.NewMemoryStore()
	tOld := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	tMid := time.Date(2026, 11, 20, 15, 30, 0, 0, time.UTC)
	tNew := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)

	seedRepo := func(id, owner, name string, vis review.RepoVisibility, updatedAt time.Time) {
		if err := reviewStore.UpsertRepository(ctx, &review.Repository{
			ID:         id,
			TenantID:   "default",
			OwnerType:  review.RepoOwnerTypeOrg,
			OwnerSlug:  owner,
			Name:       name,
			FullName:   owner + "/" + name,
			Visibility: vis,
			UpdatedAt:  updatedAt,
			CreatedAt:  updatedAt,
		}); err != nil {
			t.Fatalf("UpsertRepository %s: %v", name, err)
		}
	}
	seedRepo("repo_1", "acme/eng", "core-api", review.RepoVisibilityPublic, tOld)
	seedRepo("repo_2", "acme/eng", "secret-ops", review.RepoVisibilityPrivate, tNew)
	seedRepo("repo_3", paymentsOrg.FullPath, "ledger", review.RepoVisibilityPublic, tMid)

	reviewSvc := review.NewService(
		reviewStore,
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{BaseURL: authServer.URL}),
		review.WithRouteMapPublisher(review.NewMemoryRouteMapPublisher()),
	)
	reviewServer := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewServer.Close()

	bff, err := NewHandler(Config{
		AuthUpstreamURL:   authServer.URL,
		ReviewUpstreamURL: reviewServer.URL,
		DefaultTenantID:   "default",
		AllowedOrigins:    []string{"http://localhost:8080"},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	fetchChildren := func(path string, authed bool) []auth.OrganizationView {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if authed {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: loginRes.SessionSecret})
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s (authed=%v): expected 200, got %d: %s", path, authed, rec.Code, rec.Body.String())
		}
		var resp struct {
			Organizations []auth.OrganizationView `json:"organizations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp.Organizations
	}

	// Authenticated recursive call: sees all 3 descendants, including private repo in acme/eng.
	authedOrgs := fetchChildren("/api/v1/orgs/acme/children?recursive=true", true)
	if len(authedOrgs) != 3 {
		t.Fatalf("expected 3 recursive descendants, got %d: %+v", len(authedOrgs), authedOrgs)
	}
	byPath := make(map[string]auth.OrganizationView, len(authedOrgs))
	for _, o := range authedOrgs {
		byPath[o.FullPath] = o
	}
	if byPath["acme/eng"].RepoCount != 2 || byPath["acme/eng"].LastCommitAt == nil || !byPath["acme/eng"].LastCommitAt.Equal(tNew) {
		t.Fatalf("expected acme/eng repo_count=2 last_commit_at=%v, got %+v", tNew, byPath["acme/eng"])
	}
	if byPath["acme/eng/payments"].RepoCount != 1 || byPath["acme/eng/payments"].LastCommitAt == nil || !byPath["acme/eng/payments"].LastCommitAt.Equal(tMid) {
		t.Fatalf("expected acme/eng/payments repo_count=1 last_commit_at=%v, got %+v", tMid, byPath["acme/eng/payments"])
	}
	if byPath["acme/empty-sub"].RepoCount != 0 || byPath["acme/empty-sub"].LastCommitAt != nil {
		t.Fatalf("expected acme/empty-sub repo_count=0 last_commit_at=nil, got %+v", byPath["acme/empty-sub"])
	}

	// Anonymous recursive call: private repo in acme/eng is excluded by RBAC, so repo_count=1 and last_commit_at=tOld.
	anonOrgs := fetchChildren("/api/v1/orgs/acme/children?recursive=true", false)
	anonByPath := make(map[string]auth.OrganizationView, len(anonOrgs))
	for _, o := range anonOrgs {
		anonByPath[o.FullPath] = o
	}
	if anonByPath["acme/eng"].RepoCount != 1 || anonByPath["acme/eng"].LastCommitAt == nil || !anonByPath["acme/eng"].LastCommitAt.Equal(tOld) {
		t.Fatalf("expected anon acme/eng repo_count=1 last_commit_at=%v, got %+v", tOld, anonByPath["acme/eng"])
	}
}
