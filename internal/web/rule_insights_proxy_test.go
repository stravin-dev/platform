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
}
