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
	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestBFF_MigrateLegacyRulesets_RBAC_Parity_And_Idempotency(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())

	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(
		reviewStore,
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{BaseURL: authSrv.URL, Client: authSrv.Client()}),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

	gateStore := gate.NewMemoryStore()
	repoID := "acme-org/payments"
	repoDir := gate.NewMemoryRepoDirectory()
	repoDir.UpsertRepo(gate.RepoMetadata{
		TenantID:      "acme",
		RepoID:        repoID,
		FullPath:      repoID,
		DefaultBranch: "main",
	})
	gateSvc := gate.NewService(gateStore, gate.WithRepoDirectory(repoDir))
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		GateUpstreamURL:   gateSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "mig-admin", "admin-strong-pass")
	devCookies, devCSRF, devID := env.createUserAndLogin(t, "acme", "mig-dev", "dev-strong-pass")

	// Create org + repo in review with legacy settings.tag_rules.
	if _, err := authSvc.CreateOrganization(ctx, adminID, auth.CreateOrganizationRequest{Slug: "acme-org", DisplayName: "Acme Org"}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, adminID, repoID, auth.RoleAdmin); err != nil {
		t.Fatalf("grant admin: %v", err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, devID, repoID, auth.RoleWrite); err != nil {
		t.Fatalf("grant dev: %v", err)
	}

	send := func(method string, cookies []*http.Cookie, csrf, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// Create repo and seed legacy settings.tag_rules via BFF.
	if rec := send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/orgs/acme-org/repos", `{"name":"payments","visibility":"private"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create repo status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := send(http.MethodPatch, adminCookies, adminCSRF, "/api/v1/orgs/acme-org/repos/payments", `{"settings":{"tag_rules":[{"id":"tag-rule-1","pattern":"v*","disallowDeletion":true,"disallowForceUpdate":true}]}}`); rec.Code != http.StatusOK {
		t.Fatalf("patch repo tag_rules status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Seed legacy BranchPolicy in gate store.
	legacyBP := &gate.BranchPolicy{
		ID:                "bp_bff_1",
		TenantID:          "acme",
		RepoID:            repoID,
		BranchPattern:     "main",
		RequiredApprovals: 2,
		RequiredChecks:    []gate.RequiredCheck{{CheckName: "ci-test", AppID: "stravin-run"}},
		DisallowDeletion:  true,
		DisallowForcePush: true,
		RequireCodeowners: true,
	}
	if err := gate.NormalizeAndValidatePolicy(legacyBP); err != nil {
		t.Fatalf("NormalizeAndValidatePolicy: %v", err)
	}
	if err := gateStore.UpsertBranchPolicy(ctx, legacyBP); err != nil {
		t.Fatalf("UpsertBranchPolicy: %v", err)
	}

	escapedRepo := url.PathEscape(repoID)
	gatePath := "/api/v1/gate/repos/" + escapedRepo + "/rulesets/migrate-legacy"
	aliasPath := "/api/v1/repos/" + escapedRepo + "/rulesets/migrate-legacy"

	// 1. Unauthenticated -> 401 on both BFF paths.
	for _, p := range []string{gatePath, aliasPath} {
		// Provide CSRF cookie/header so CSRF middleware passes and auth check returns 401.
		req := httptest.NewRequest(http.MethodPost, p, nil)
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set(web.CSRFHeaderName, "csrf-tok")
		req.AddCookie(&http.Cookie{Name: web.CSRFCookieName, Value: "csrf-tok"})
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated POST %s = %d, want 401; body = %s", p, rec.Code, rec.Body.String())
		}
	}

	// 2. Non-admin developer -> 403 on both BFF paths.
	for _, p := range []string{gatePath, aliasPath} {
		rec := send(http.MethodPost, devCookies, devCSRF, p, "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("dev POST %s = %d, want 403; body = %s", p, rec.Code, rec.Body.String())
		}
	}

	// 3. Repo admin -> 200 OK, creates both branch and tag rulesets, clears legacy records.
	rec1 := send(http.MethodPost, adminCookies, adminCSRF, gatePath, "")
	if rec1.Code != http.StatusOK {
		t.Fatalf("admin POST %s = %d, want 200; body = %s", gatePath, rec1.Code, rec1.Body.String())
	}
	var res1 gate.MigrateLegacyRulesetsResult
	if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil {
		t.Fatalf("unmarshal migrate response: %v", err)
	}
	if res1.Created != 2 || res1.AlreadyMigrated != 0 || len(res1.Rulesets) != 2 {
		t.Fatalf("first BFF migrate = (created=%d, already_migrated=%d, rulesets=%d), want (2, 0, 2)",
			res1.Created, res1.AlreadyMigrated, len(res1.Rulesets))
	}

	// Verify settings.tag_rules was cleared in review store.
	repoRecord, err := reviewStore.GetRepositoryByOwnerName(ctx, "acme", "acme-org", "payments")
	if err != nil {
		t.Fatalf("GetRepositoryByOwnerName: %v", err)
	}
	if rawTagRules, ok := repoRecord.Settings["tag_rules"]; ok {
		if slice, isSlice := rawTagRules.([]any); isSlice && len(slice) != 0 {
			t.Fatalf("expected settings.tag_rules to be cleared, got %+v", slice)
		}
	}

	// 4. Second call via alias path -> strictly idempotent (created=0, already_migrated=2).
	rec2 := send(http.MethodPost, adminCookies, adminCSRF, aliasPath, "")
	if rec2.Code != http.StatusOK {
		t.Fatalf("second POST %s = %d, want 200; body = %s", aliasPath, rec2.Code, rec2.Body.String())
	}
	var res2 gate.MigrateLegacyRulesetsResult
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
		t.Fatalf("unmarshal second migrate response: %v", err)
	}
	if res2.Created != 0 || res2.AlreadyMigrated != 2 || len(res2.Rulesets) != 2 {
		t.Fatalf("second BFF migrate = (created=%d, already_migrated=%d, rulesets=%d), want (0, 2, 2)",
			res2.Created, res2.AlreadyMigrated, len(res2.Rulesets))
	}
}
