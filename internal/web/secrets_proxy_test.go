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
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestBFFSecretsProxyRBACAndWriteOnlyStorage(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())
	runSvc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(runSvc, run.WithRBACChecker(checker)))
	t.Cleanup(runSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		RunUpstreamURL:  runSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "admin-alice", "StravinPassword!123")
	writerCookies, writerCSRF, writerID := env.createUserAndLogin(t, "acme", "writer-bob", "StravinPassword!123")

	// Grant admin-alice RoleAdmin on org "stravin-dev" and repo "stravin-dev/platform".
	if _, err := authSvc.SetRoleBinding(ctx, adminID, "stravin-dev", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, adminID, "stravin-dev/platform", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	// Grant writer-bob only RoleWrite (must be denied RoleAdmin secrets access).
	if _, err := authSvc.SetRoleBinding(ctx, writerID, "stravin-dev", auth.RoleWrite); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, writerID, "stravin-dev/platform", auth.RoleWrite); err != nil {
		t.Fatal(err)
	}

	sendAs := func(cookies []*http.Cookie, csrf, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" && method != http.MethodGet {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	orgBase := "/api/v1/run/orgs/stravin-dev/secrets"
	repoBase := "/api/v1/run/repos/" + url.PathEscape("stravin-dev/platform") + "/secrets"

	// 1. Unauthenticated -> 401
	if rec := sendAs(nil, "", http.MethodGet, orgBase, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET org secrets = %d, want 401", rec.Code)
	}
	if rec := sendAs(nil, "", http.MethodGet, repoBase, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET repo secrets = %d, want 401", rec.Code)
	}

	// 2. Non-admin (writer) -> 403
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, orgBase, ""},
		{http.MethodPut, orgBase + "/ORG_SECRET", `{"value":"top-secret"}`},
		{http.MethodDelete, orgBase + "/ORG_SECRET", ""},
		{http.MethodGet, repoBase, ""},
		{http.MethodPut, repoBase + "/REPO_SECRET", `{"value":"top-secret"}`},
		{http.MethodDelete, repoBase + "/REPO_SECRET", ""},
	} {
		rec := sendAs(writerCookies, writerCSRF, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("writer %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// 3. Admin CRUD on Org and Repo secrets; plaintext encrypted in backend & never returned on GET
	const orgVal = "org-secret-plaintext-999"
	rec := sendAs(adminCookies, adminCSRF, http.MethodPut, orgBase+"/DEPLOY_TOKEN", `{"value":"`+orgVal+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin PUT org secret = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), orgVal) {
		t.Fatalf("PUT org secret response leaked plaintext: %s", rec.Body.String())
	}

	rec = sendAs(adminCookies, adminCSRF, http.MethodGet, orgBase, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET org secrets = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), orgVal) {
		t.Fatalf("GET org secrets leaked plaintext: %s", rec.Body.String())
	}
	var orgList struct {
		Secrets []run.SecretMetadata `json:"secrets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &orgList); err != nil || len(orgList.Secrets) != 1 || orgList.Secrets[0].Name != "DEPLOY_TOKEN" {
		t.Fatalf("unexpected org secrets list: %s (err=%v)", rec.Body.String(), err)
	}

	// Confirm real encrypted value persisted in runSvc
	resolvedOrg, err := runSvc.ResolveSecretValue(ctx, run.SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN")
	if err != nil || resolvedOrg != orgVal {
		t.Fatalf("ResolveSecretValue org = (%q, %v), want (%q, nil)", resolvedOrg, err, orgVal)
	}

	const repoVal = "repo-secret-plaintext-888"
	rec = sendAs(adminCookies, adminCSRF, http.MethodPut, repoBase+"/API_TOKEN", `{"value":"`+repoVal+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin PUT repo secret = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = sendAs(adminCookies, adminCSRF, http.MethodGet, repoBase, "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), repoVal) {
		t.Fatalf("admin GET repo secrets = %d, body = %s", rec.Code, rec.Body.String())
	}
	resolvedRepo, err := runSvc.ResolveSecretValue(ctx, run.SecretScopeRepo, "stravin-dev/platform", "API_TOKEN")
	if err != nil || resolvedRepo != repoVal {
		t.Fatalf("ResolveSecretValue repo = (%q, %v), want (%q, nil)", resolvedRepo, err, repoVal)
	}

	// Delete both
	if rec = sendAs(adminCookies, adminCSRF, http.MethodDelete, orgBase+"/DEPLOY_TOKEN", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("admin DELETE org secret = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec = sendAs(adminCookies, adminCSRF, http.MethodDelete, repoBase+"/API_TOKEN", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("admin DELETE repo secret = %d, body = %s", rec.Code, rec.Body.String())
	}
}
