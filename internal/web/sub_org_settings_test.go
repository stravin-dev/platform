package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/internal/auth"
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
