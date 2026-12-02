package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/tenant"
)

func TestBFF_UpdateNestedSubOrgSettingsAndRBAC(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{bff: bff, authSvc: authSvc}

	ownerCookies, ownerCSRF, ownerID := env.createUserAndLogin(t, "acme", "alice", "alice-pass-123")
	parentOwnerCookies, parentOwnerCSRF, _ := env.createUserAndLogin(t, "acme", "bob", "bob-pass-123")
	outsiderCookies, outsiderCSRF, _ := env.createUserAndLogin(t, "acme", "eve", "eve-pass-123")

	parentOrg, err := authSvc.CreateOrganization(ctx, ownerID, auth.CreateOrganizationRequest{
		Slug: "parent", DisplayName: "Parent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.UpsertOrgMembership(ctx, ownerID, parentOrg.FullPath, "bob", auth.RoleOwner, auth.MembershipVisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	worldOrg, err := authSvc.CreateOrganization(ctx, ownerID, auth.CreateOrganizationRequest{
		Slug: "world", DisplayName: "World", ParentPath: "parent",
	})
	if err != nil {
		t.Fatal(err)
	}
	teamOrg, err := authSvc.CreateOrganization(ctx, ownerID, auth.CreateOrganizationRequest{
		Slug: "team", DisplayName: "Team", ParentPath: worldOrg.FullPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	leafOrg, err := authSvc.CreateOrganization(ctx, ownerID, auth.CreateOrganizationRequest{
		Slug: "leaf", DisplayName: "Leaf", ParentPath: teamOrg.FullPath,
	})
	if err != nil {
		t.Fatal(err)
	}

	sendPatch := func(cookies []*http.Cookie, csrf, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. Direct owner updates depth-2 sub-org via BFF with %2F-encoded full path.
	rec := sendPatch(ownerCookies, ownerCSRF, "/api/v1/orgs/parent%2Fworld",
		`{"display_name":"world","description":"something to describe what this org is for","location":"Portland","verified_domain":"stravin.dev","website_url":"https://stravin.dev"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("BFF PATCH /api/v1/orgs/parent%%2Fworld: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var view auth.OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ID != worldOrg.ID || view.FullPath != "parent/world" || view.Description != "something to describe what this org is for" {
		t.Fatalf("unexpected view: %+v", view)
	}

	// 2. Inherited parent owner updates depth-4 sub-org via BFF.
	rec = sendPatch(parentOwnerCookies, parentOwnerCSRF, "/api/v1/orgs/parent%2Fworld%2Fteam%2Fleaf",
		`{"description":"depth-4 updated by inherited owner"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("BFF PATCH depth-4 sub-org: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var leafView auth.OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &leafView); err != nil {
		t.Fatal(err)
	}
	if leafView.ID != leafOrg.ID || leafView.FullPath != "parent/world/team/leaf" || leafView.Description != "depth-4 updated by inherited owner" {
		t.Fatalf("unexpected leafView: %+v", leafView)
	}

	// 3. Unauthorized outsider -> 403; anonymous (with valid CSRF double-submit) -> 401.
	if rec := sendPatch(outsiderCookies, outsiderCSRF, "/api/v1/orgs/parent%2Fworld", `{"description":"blocked"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider BFF PATCH sub-org: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	anonCSRF := []*http.Cookie{{Name: web.CSRFCookieName, Value: "anon-csrf-token"}}
	if rec := sendPatch(anonCSRF, "anon-csrf-token", "/api/v1/orgs/parent%2Fworld", `{"description":"anon"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous BFF PATCH sub-org: got %d (%s), want 401", rec.Code, rec.Body.String())
	}
}

func TestBFF_SubOrgRepoAndTeamSettingsRoundTrip(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(reviewStore, review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{
		BaseURL: authSrv.URL,
		Client:  authSrv.Client(),
	}))
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	t.Cleanup(reviewSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{bff: bff, authSvc: authSvc}
	ownerCookies, ownerCSRF, ownerID := env.createUserAndLogin(t, "acme", "alice", "alice-pass-123")

	if _, err := authSvc.CreateOrganization(ctx, ownerID, auth.CreateOrganizationRequest{
		Slug: "parent", DisplayName: "Parent",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.CreateOrganization(ctx, ownerID, auth.CreateOrganizationRequest{
		Slug: "world", DisplayName: "World", ParentPath: "parent",
	}); err != nil {
		t.Fatal(err)
	}

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		var rBody *strings.Reader
		if body != "" {
			rBody = strings.NewReader(body)
		} else {
			rBody = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, rBody)
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-CSRF-Token", ownerCSRF)
		for _, c := range ownerCookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create sub-org repo via BFF
	if rec := doReq(http.MethodPost, "/api/v1/orgs/parent%2Fworld/repos", `{"name":"app","visibility":"private"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create sub-org repo: got %d (%s)", rec.Code, rec.Body.String())
	}
	// 2. PATCH description + visibility + settings via BFF
	if rec := doReq(http.MethodPatch, "/api/v1/orgs/parent%2Fworld/repos/app", `{"description":"Persisted via BFF","visibility":"public","settings":{"is_template":true}}`); rec.Code != http.StatusOK {
		t.Fatalf("patch sub-org repo: got %d (%s)", rec.Code, rec.Body.String())
	}
	// 3. Reload via GET overview AND GET org repos list
	overviewRec := doReq(http.MethodGet, "/api/v1/repos/parent%2Fworld/app/overview", "")
	if overviewRec.Code != http.StatusOK {
		t.Fatalf("get sub-org overview: got %d (%s)", overviewRec.Code, overviewRec.Body.String())
	}
	var overview review.RepoOverviewResponse
	if err := json.Unmarshal(overviewRec.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if overview.Repository == nil || overview.Repository.Description != "Persisted via BFF" || overview.Repository.Settings["is_template"] != true {
		t.Fatalf("unexpected overview repo: %+v", overview.Repository)
	}

	listRec := doReq(http.MethodGet, "/api/v1/orgs/parent%2Fworld/repos", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("list sub-org repos: got %d (%s)", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Repositories []*review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Repositories) != 1 || listResp.Repositories[0].Description != "Persisted via BFF" {
		t.Fatalf("expected updated description in repo list, got %+v", listResp.Repositories)
	}

	// 4. Create, PATCH, manage members, and DELETE team via BFF
	if rec := doReq(http.MethodPost, "/api/v1/orgs/parent%2Fworld/teams", `{"slug":"core-eng","name":"Core"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create team: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPatch, "/api/v1/orgs/parent%2Fworld/teams/core-eng", `{"description":"Updated team","settings":{"visibility":"secret"}}`); rec.Code != http.StatusOK {
		t.Fatalf("patch team: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/orgs/parent%2Fworld/teams/core-eng/members/alice", `{"role":"maintainer"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("add team member: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v1/orgs/parent%2Fworld/teams/core-eng/members", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"maintainer"`) {
		t.Fatalf("list team members: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/api/v1/orgs/parent%2Fworld/teams/core-eng", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete team: got %d (%s)", rec.Code, rec.Body.String())
	}
}
