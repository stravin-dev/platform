package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestGateRuleInsightsProxy_AuditViewRBACAndEndToEndContract(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authStore := auth.NewMemoryStore()
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: authStore})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())
	principals := gate.NewHTTPPrincipalFactProvider(authSrv.URL, authSrv.Client())

	// Seed Gate audit store + verifier
	gateStore := gate.NewMemoryStore()
	baseTime := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	appender := gate.NewAuditAppender(gateStore, gate.AuditAppenderConfig{
		LeaseOwner:    "web-test-appender",
		FlushInterval: 10 * time.Millisecond,
		Now:           func() time.Time { return baseTime },
	})
	t.Cleanup(appender.Close)

	signer := gate.NewLocalKMSSigner()
	lockStore := gate.NewMemoryObjectLockStore()
	cpJob := gate.NewAuditCheckpointJob(gateStore, signer, lockStore, gate.AuditCheckpointJobConfig{
		Now: func() time.Time { return baseTime.Add(5 * time.Minute) },
	})
	verifier := gate.NewAuditVerifier(gateStore, signer, lockStore, gate.AuditVerifierConfig{
		Now: func() time.Time { return baseTime.Add(6 * time.Minute) },
	})

	// Create org "acme", admin, auditor (team with audit_view: true, read-only), and regular member (write, no audit:view).
	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{bff: bff, authSvc: authSvc}
	adminCookies, _, adminID := env.createUserAndLogin(t, "acme", "adminuser", "admin-strong-pass")
	auditorCookies, _, auditorID := env.createUserAndLogin(t, "acme", "auditoruser", "auditor-strong-pass")
	memberCookies, _, memberID := env.createUserAndLogin(t, "acme", "memberuser", "member-strong-pass")

	org, err := authSvc.CreateOrganization(ctx, adminID, auth.CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if err := authStore.UpsertOrgMembership(ctx, auth.OrgMembership{
		TenantID:    "acme",
		OrgID:       org.ID,
		PrincipalID: auditorID,
		Role:        auth.RoleRead,
		Visibility:  auth.MembershipVisibilityPrivate,
		CreatedAt:   baseTime,
	}); err != nil {
		t.Fatalf("UpsertOrgMembership: %v", err)
	}
	team, err := authSvc.CreateOrgTeam(ctx, adminID, org.Slug, auth.CreateOrgTeamRequest{
		Slug: "infosec-auditors",
		Name: "InfoSec Auditors",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam: %v", err)
	}
	if _, err := authSvc.UpdateOrgTeam(ctx, adminID, org.Slug, team.Slug, auth.UpdateOrgTeamRequest{
		Settings: map[string]any{"audit_view": true},
	}); err != nil {
		t.Fatalf("UpdateOrgTeam: %v", err)
	}
	if err := authSvc.AddOrgTeamMember(ctx, adminID, org.Slug, team.Slug, "auditoruser"); err != nil {
		t.Fatalf("AddOrgTeamMember: %v", err)
	}

	repoID := "acme/widgets"
	if _, err := authSvc.SetRoleBinding(ctx, auditorID, repoID, auth.RoleRead); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, memberID, repoID, auth.RoleWrite); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, adminID, repoID, auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	dir := gate.NewMemoryRepoDirectory()
	dir.UpsertOrgAncestors("acme", org.ID, []gate.OrgAncestor{{OrgID: org.ID, OrgPath: "acme", Depth: 0}})
	dir.UpsertRepo(gate.RepoMetadata{
		TenantID:      "acme",
		RepoID:        repoID,
		FullPath:      repoID,
		DefaultBranch: "main",
		OrgID:         org.ID,
		OrgPath:       "acme",
		OrgAncestors:  []gate.OrgAncestor{{OrgID: org.ID, OrgPath: "acme", Depth: 0}},
	})

	if err := appender.EnqueueRuleEvaluation(ctx, &gate.RuleEvaluationRecord{
		TenantID:              "acme",
		ID:                    "ev_web_01",
		OrgID:                 org.ID,
		RepoID:                repoID,
		TargetCategory:        gate.RulesetCategoryBranch,
		TargetRef:             "refs/heads/main",
		EventKind:             gate.AuditEventPRMerge,
		DecisionID:            "dec_web_01",
		Source:                gate.AuditSourceGate,
		PRNumber:              42,
		ActorID:               adminID,
		ActorKind:             gate.AuditActorHuman,
		EnforcedResult:        gate.AuditEnforcedBypassed,
		ShadowResult:          gate.ShadowResultNone,
		BypassUsed:            true,
		EvaluatedPolicyDigest: "epd_1234567890abcdef",
		RulesetResultsJSON:    json.RawMessage(`{"rulesets":[],"rule_outcomes":[{"rule_id":"r1","result":"BYPASSED","bypass_reason":"emergency fix"}]}`),
		OccurredAt:            baseTime,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cpJob.CheckpointTenant(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.VerifyTenantIncremental(ctx, "acme"); err != nil {
		t.Fatal(err)
	}

	gateSvc := gate.NewService(
		gateStore,
		gate.WithRepoDirectory(dir),
		gate.WithPrincipalFactProvider(principals),
		gate.WithScopeAuthorizer(gate.NewRBACScopeAuthorizer(checker)),
		gate.WithAuditVerifier(verifier),
	)
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	bff, err = web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		GateUpstreamURL: gateSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	escapedRepo := url.PathEscape(repoID)
	repoInsightsURL := "/api/v1/gate/repos/" + escapedRepo + "/rule-insights"
	repoExportURL := "/api/v1/gate/repos/" + escapedRepo + "/rule-insights/export?format=csv"

	// 1. Unauthenticated -> 401
	req := httptest.NewRequest(http.MethodGet, repoInsightsURL, nil)
	rec := httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	// 2. Regular member without audit:view -> 403 even with spoofed X-Stravin-Role: owner
	req = httptest.NewRequest(http.MethodGet, repoInsightsURL, nil)
	for _, c := range memberCookies {
		req.AddCookie(c)
	}
	req.Header.Set("X-Stravin-Role", "owner")
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member without audit:view status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	// 3. Auditor WITH audit:view (read-only, NO settings access) -> 200 on query AND CSV export!
	req = httptest.NewRequest(http.MethodGet, repoInsightsURL, nil)
	for _, c := range auditorCookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auditor query status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var resp gate.RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Entries) != 1 || resp.Entries[0].ID != "ev_web_01" || !resp.Verification.Verified {
		t.Fatalf("unexpected auditor response: entries=%d verified=%v", len(resp.Entries), resp.Verification.Verified)
	}

	req = httptest.NewRequest(http.MethodGet, repoExportURL, nil)
	for _, c := range auditorCookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("auditor csv export = %d content-type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 4. Admin can query org-level Rule Insights (org.ID)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/gate/orgs/"+url.PathEscape(org.ID)+"/rule-insights", nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin org rule-insights status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// 5. Non-admin auditor (audit:view team, read-only, no settings access) succeeds on
	//    org-level Rule Insights query AND export (both org.ID and slug).
	for _, orgRef := range []string{org.ID, org.Slug} {
		req = httptest.NewRequest(http.MethodGet, "/api/v1/gate/orgs/"+url.PathEscape(orgRef)+"/rule-insights", nil)
		for _, c := range auditorCookies {
			req.AddCookie(c)
		}
		rec = httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("auditor org(%s) rule-insights status = %d, want 200 (body=%s)", orgRef, rec.Code, rec.Body.String())
		}

		req = httptest.NewRequest(http.MethodGet, "/api/v1/gate/orgs/"+url.PathEscape(orgRef)+"/rule-insights/export?format=csv", nil)
		for _, c := range auditorCookies {
			req.AddCookie(c)
		}
		rec = httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
			t.Fatalf("auditor org(%s) csv export = %d content-type=%q (body=%s)", orgRef, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
	}

	// 6. Regular member without audit:view -> 403 on org-level query and export even with spoofed role header.
	for _, target := range []string{
		"/api/v1/gate/orgs/" + url.PathEscape(org.ID) + "/rule-insights",
		"/api/v1/gate/orgs/" + url.PathEscape(org.ID) + "/rule-insights/export?format=csv",
	} {
		req = httptest.NewRequest(http.MethodGet, target, nil)
		for _, c := range memberCookies {
			req.AddCookie(c)
		}
		req.Header.Set("X-Stravin-Role", "owner")
		rec = httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("member on %s status = %d, want 403 (body=%s)", target, rec.Code, rec.Body.String())
		}
	}
}

func TestRuleInsightsProxy_OrgAuditor_NestedEmptyOrgAndNoRepoDir(t *testing.T) {
	t.Parallel()

	ctx := tenant.WithTenant(context.Background(), "acme")
	baseTime := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)

	authStore := auth.NewMemoryStore()
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: authStore})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())
	principals := gate.NewHTTPPrincipalFactProvider(authSrv.URL, authSrv.Client())

	// Intentionally omit gate.WithRepoDirectory (repoDir == nil) and create 0 repos in all orgs.
	gateStore := gate.NewMemoryStore()
	gateSvc := gate.NewService(
		gateStore,
		gate.WithPrincipalFactProvider(principals),
		gate.WithScopeAuthorizer(gate.NewRBACScopeAuthorizer(checker)),
	)
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		GateUpstreamURL: gateSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	_, _, adminID := env.createUserAndLogin(t, "acme", "admin2", "admin2-strong-pass")
	rootAuditorCookies, _, rootAuditorID := env.createUserAndLogin(t, "acme", "rootaud", "rootaud-strong-pass")
	engAuditorCookies, _, engAuditorID := env.createUserAndLogin(t, "acme", "engaud", "engaud-strong-pass")
	memberCookies, _, memberID := env.createUserAndLogin(t, "acme", "mem2", "mem2-strong-pass")

	rootOrg, err := authSvc.CreateOrganization(ctx, adminID, auth.CreateOrganizationRequest{
		Slug: "acme", DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme): %v", err)
	}
	engOrg, err := authSvc.CreateOrganization(ctx, adminID, auth.CreateOrganizationRequest{
		ParentID: rootOrg.ID, Slug: "eng", DisplayName: "Engineering",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/eng): %v", err)
	}
	salesOrg, err := authSvc.CreateOrganization(ctx, adminID, auth.CreateOrganizationRequest{
		ParentID: rootOrg.ID, Slug: "sales", DisplayName: "Sales",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/sales): %v", err)
	}

	// Non-admin root auditor (read-only + audit_view team on acme).
	if err := authStore.UpsertOrgMembership(ctx, auth.OrgMembership{
		TenantID: "acme", OrgID: rootOrg.ID, PrincipalID: rootAuditorID, Role: auth.RoleRead, CreatedAt: baseTime,
	}); err != nil {
		t.Fatal(err)
	}
	rootTeam, err := authSvc.CreateOrgTeam(ctx, adminID, rootOrg.FullPath, auth.CreateOrgTeamRequest{
		Slug: "root-auditors", Name: "Root Auditors",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.UpdateOrgTeam(ctx, adminID, rootOrg.FullPath, rootTeam.Slug, auth.UpdateOrgTeamRequest{
		Settings: map[string]any{"audit_view": true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := authSvc.AddOrgTeamMember(ctx, adminID, rootOrg.FullPath, rootTeam.Slug, "rootaud"); err != nil {
		t.Fatal(err)
	}

	// Non-admin nested org auditor (read-only + audit_view team on acme/eng).
	if err := authStore.UpsertOrgMembership(ctx, auth.OrgMembership{
		TenantID: "acme", OrgID: engOrg.ID, PrincipalID: engAuditorID, Role: auth.RoleRead, CreatedAt: baseTime,
	}); err != nil {
		t.Fatal(err)
	}
	engTeam, err := authSvc.CreateOrgTeam(ctx, adminID, engOrg.FullPath, auth.CreateOrgTeamRequest{
		Slug: "eng-auditors", Name: "Eng Auditors",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.UpdateOrgTeam(ctx, adminID, engOrg.FullPath, engTeam.Slug, auth.UpdateOrgTeamRequest{
		Settings: map[string]any{"audit_view": true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := authSvc.AddOrgTeamMember(ctx, adminID, engOrg.FullPath, engTeam.Slug, "engaud"); err != nil {
		t.Fatal(err)
	}

	// Regular member (write on engOrg, no audit_view).
	if err := authStore.UpsertOrgMembership(ctx, auth.OrgMembership{
		TenantID: "acme", OrgID: engOrg.ID, PrincipalID: memberID, Role: auth.RoleWrite, CreatedAt: baseTime,
	}); err != nil {
		t.Fatal(err)
	}

	doGet := func(target string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// Root auditor gets 200 on empty root org and empty nested eng org (query + export, by ID and path).
	for _, ref := range []string{rootOrg.ID, rootOrg.FullPath, engOrg.ID, engOrg.FullPath} {
		for _, suffix := range []string{"/rule-insights", "/rule-insights/export?format=json"} {
			rec := doGet("/api/v1/gate/orgs/"+url.PathEscape(ref)+suffix, rootAuditorCookies)
			if rec.Code != http.StatusOK {
				t.Fatalf("rootAuditor GET org(%s)%s = %d, want 200 (body=%s)", ref, suffix, rec.Code, rec.Body.String())
			}
		}
	}

	// Nested eng auditor gets 200 on empty eng org (ID and full_path, query + export).
	for _, ref := range []string{engOrg.ID, engOrg.FullPath} {
		for _, suffix := range []string{"/rule-insights", "/rule-insights/export?format=csv"} {
			rec := doGet("/api/v1/gate/orgs/"+url.PathEscape(ref)+suffix, engAuditorCookies)
			if rec.Code != http.StatusOK {
				t.Fatalf("engAuditor GET org(%s)%s = %d, want 200 (body=%s)", ref, suffix, rec.Code, rec.Body.String())
			}
		}
	}

	// Nested eng auditor gets 403 on parent root org and sibling sales org.
	for _, ref := range []string{rootOrg.ID, rootOrg.FullPath, salesOrg.ID, salesOrg.FullPath} {
		rec := doGet("/api/v1/gate/orgs/"+url.PathEscape(ref)+"/rule-insights", engAuditorCookies)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("engAuditor GET org(%s)/rule-insights = %d, want 403 (body=%s)", ref, rec.Code, rec.Body.String())
		}
	}

	// Regular member gets 403 on eng org query and export.
	for _, suffix := range []string{"/rule-insights", "/rule-insights/export?format=csv"} {
		rec := doGet("/api/v1/gate/orgs/"+url.PathEscape(engOrg.ID)+suffix, memberCookies)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("member GET org(%s)%s = %d, want 403 (body=%s)", engOrg.ID, suffix, rec.Code, rec.Body.String())
		}
	}
}
