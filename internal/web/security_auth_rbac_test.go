package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/tenant"
)

func TestSecurity_BFFProvenanceTeamBindingsAndDomainVerified(t *testing.T) {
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

	victimCookies, _, victimID := env.createUserAndLogin(t, "acme", "victim", "victim-pass-123")
	attackerCookies, attackerCSRF, attackerID := env.createUserAndLogin(t, "acme", "attacker", "attacker-pass-123")

	sendAs := func(cookies []*http.Cookie, csrf, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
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

	victimOrg, err := authSvc.CreateOrganization(ctx, victimID, auth.CreateOrganizationRequest{
		Slug: "victim-org", DisplayName: "Victim Org",
	})
	if err != nil {
		t.Fatal(err)
	}

	// #121: POST /api/v1/orgs with domain_verified=true must force domain_verified=false.
	rec := sendAs(attackerCookies, attackerCSRF, http.MethodPost, "/api/v1/orgs",
		`{"slug":"attacker-org","display_name":"Attacker Org","verified_domain":"stravin.dev","domain_verified":true}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create attacker org: got %d (%s), want 201", rec.Code, rec.Body.String())
	}
	var orgView auth.OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &orgView); err != nil {
		t.Fatal(err)
	}
	if orgView.DomainVerified {
		t.Fatalf("BFF POST /api/v1/orgs allowed self-asserted domain_verified=true")
	}

	rec = sendAs(attackerCookies, attackerCSRF, http.MethodPatch, "/api/v1/orgs/attacker-org",
		`{"domain_verified":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch attacker org: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &orgView); err != nil {
		t.Fatal(err)
	}
	if orgView.DomainVerified {
		t.Fatalf("BFF PATCH /api/v1/orgs allowed self-asserted domain_verified=true")
	}

	// #115: Attacker creates team in attacker-org and tries wildcard & cross-org bindings via BFF.
	if rec := sendAs(attackerCookies, attackerCSRF, http.MethodPost, "/api/v1/orgs/attacker-org/teams",
		`{"slug":"pwn","name":"Pwn"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create attacker team: got %d (%s), want 201", rec.Code, rec.Body.String())
	}
	if rec := sendAs(attackerCookies, attackerCSRF, http.MethodPut, "/api/v1/orgs/attacker-org/teams/pwn/members/attacker", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("add attacker to team: got %d (%s), want 204", rec.Code, rec.Body.String())
	}
	if rec := sendAs(attackerCookies, attackerCSRF, http.MethodPost, "/api/v1/orgs/attacker-org/teams/pwn/bindings",
		`{"target_type":"repo","target_id":"*","role":"owner"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("BFF wildcard binding: got %d (%s), want 400", rec.Code, rec.Body.String())
	}
	if rec := sendAs(attackerCookies, attackerCSRF, http.MethodPost, "/api/v1/orgs/attacker-org/teams/pwn/bindings",
		`{"target_type":"org","target_id":"`+victimOrg.ID+`","role":"owner"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("BFF cross-org binding: got %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// #119: GET /api/v1/rbac/provenance must require auth (401 anonymous) and enforce authorization (403 outsider, 200 owner).
	provPath := "/api/v1/rbac/provenance?principal_id=" + url.QueryEscape(victimID) + "&target=" + url.QueryEscape("victim-org/secret-repo")
	if rec := sendAs(nil, "", http.MethodGet, provPath, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /api/v1/rbac/provenance: got %d (%s), want 401", rec.Code, rec.Body.String())
	}
	if rec := sendAs(attackerCookies, "", http.MethodGet, provPath, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider GET /api/v1/rbac/provenance: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := sendAs(victimCookies, "", http.MethodGet, provPath, ""); rec.Code != http.StatusOK {
		t.Fatalf("owner GET /api/v1/rbac/provenance: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	_ = attackerID
}
