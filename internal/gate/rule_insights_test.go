package gate

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type stubPrincipalFactProvider struct {
	facts map[string]map[string]PrincipalFact // tenant|repo -> principal -> fact
}

func (p *stubPrincipalFactProvider) ResolvePrincipalsForRepo(_ context.Context, tenantID, repoID string, principalIDs []string) (map[string]PrincipalFact, error) {
	out := make(map[string]PrincipalFact)
	byRepo := p.facts[tenantID+"|"+repoID]
	for _, pid := range principalIDs {
		if f, ok := byRepo[pid]; ok {
			out[pid] = f
		}
	}
	return out, nil
}

type insightsStubScopeAuthorizer struct {
	orgRoles  map[string]string // tenant|principal|org -> role
	repoRoles map[string]string // tenant|principal|repo -> role
}

func (a *insightsStubScopeAuthorizer) CheckOrgRole(_ context.Context, tenantID, principalID, orgID, minRole string) (bool, error) {
	role := a.orgRoles[tenantID+"|"+principalID+"|"+orgID]
	return roleRankForTest(role) >= roleRankForTest(minRole), nil
}

func (a *insightsStubScopeAuthorizer) CheckRepoRole(_ context.Context, tenantID, principalID, repoID, minRole string) (bool, error) {
	role := a.repoRoles[tenantID+"|"+principalID+"|"+repoID]
	return roleRankForTest(role) >= roleRankForTest(minRole), nil
}

func roleRankForTest(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case rbac.RoleOwner:
		return 5
	case rbac.RoleAdmin:
		return 4
	case rbac.RoleMaintainer:
		return 3
	case rbac.RoleWrite:
		return 2
	case rbac.RoleRead:
		return 1
	default:
		return 0
	}
}

func seedRuleInsightsFixture(t *testing.T) (*MemoryStore, *AuditAppender, *AuditCheckpointJob, *AuditVerifier, *MemoryRepoDirectory, time.Time) {
	t.Helper()
	store := NewMemoryStore()
	baseTime := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	appender := NewAuditAppender(store, AuditAppenderConfig{
		LeaseOwner:    "test-appender",
		FlushInterval: 10 * time.Millisecond,
		Now:           func() time.Time { return baseTime },
	})
	t.Cleanup(appender.Close)

	signer := NewLocalKMSSigner()
	lockStore := NewMemoryObjectLockStore()
	checkpointJob := NewAuditCheckpointJob(store, signer, lockStore, AuditCheckpointJobConfig{
		Now: func() time.Time { return baseTime.Add(5 * time.Minute) },
	})
	verifier := NewAuditVerifier(store, signer, lockStore, AuditVerifierConfig{
		Now: func() time.Time { return baseTime.Add(6 * time.Minute) },
	})

	dir := NewMemoryRepoDirectory()
	dir.UpsertOrgAncestors("acme", "org_root", []OrgAncestor{
		{OrgID: "org_root", OrgPath: "acme", Depth: 0},
	})
	dir.UpsertOrgAncestors("acme", "org_eng", []OrgAncestor{
		{OrgID: "org_root", OrgPath: "acme", Depth: 0},
		{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
	})
	dir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_api",
		FullPath:      "acme/eng/api",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_root", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
	})
	dir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_web",
		FullPath:      "acme/web",
		DefaultBranch: "main",
		OrgID:         "org_root",
		OrgPath:       "acme",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_root", OrgPath: "acme", Depth: 0},
		},
	})

	ctx := context.Background()

	// Seed versioned ruleset audit log snapshot so Rule Insights joins after_json.
	afterSnap, _ := json.Marshal(map[string]any{
		"id":          "rs_main_protect",
		"name":        "Main Branch Protection",
		"scope_type":  "org",
		"scope_id":    "org_eng",
		"enforcement": "active",
	})
	appender.RecordConfigMutation(ctx, &RulesetAuditLogRecord{
		TenantID:      "acme",
		ID:            "cfg_01",
		Action:        AuditActionCreate,
		ActorID:       "usr_admin",
		ActorKind:     AuditActorHuman,
		ScopeType:     RulesetScopeOrg,
		ScopeID:       "org_eng",
		RulesetID:     "rs_main_protect",
		BeforeJSON:    json.RawMessage(`{}`),
		AfterJSON:     afterSnap,
		PolicyVersion: 3,
		DedupID:       "cfg_dedup_01",
		TraceID:       "4bf92f3577b34da6a3ce929d0e0e4736",
		OccurredAt:    baseTime.Add(-10 * time.Minute),
	})

	// Seed 3 evaluations in acme (2 in repo_api, 1 in repo_web) and 1 in tenant beta (isolation check).
	resBypass, _ := json.Marshal(NormalizedRulesetResults{
		Rulesets: []AuditRulesetRef{
			{RulesetID: "rs_main_protect", PolicyVersion: 3, Enforcement: EnforcementActive},
		},
		RuleOutcomes: []AuditRuleOutcome{
			{
				RuleID:          "rule_approvals",
				RulesetID:       "rs_main_protect",
				RuleType:        "pull_request_approvals",
				Result:          "BYPASSED",
				BypassActorID:   "usr_releng",
				BypassActorType: "team",
				BypassMode:      "pull_request_only",
				BypassReason:    "Sev-1 incident INC-4411 hotfix",
			},
		},
	})
	resReject, _ := json.Marshal(NormalizedRulesetResults{
		Rulesets: []AuditRulesetRef{
			{RulesetID: "rs_main_protect", PolicyVersion: 3, Enforcement: EnforcementActive},
		},
		RuleOutcomes: []AuditRuleOutcome{
			{
				RuleID:            "rule_nff",
				RulesetID:         "rs_main_protect",
				RuleType:          "non_fast_forward",
				Result:            "FAILED",
				UnmetRequirements: []string{"force push blocked on refs/heads/main"},
			},
		},
	})
	resExempt, _ := json.Marshal(NormalizedRulesetResults{
		Rulesets: []AuditRulesetRef{
			{RulesetID: "rs_release_tag", PolicyVersion: 1, Enforcement: EnforcementEvaluate},
		},
		RuleOutcomes: []AuditRuleOutcome{
			{
				RuleID:          "rule_tag",
				RulesetID:       "rs_release_tag",
				RuleType:        "tag_name_pattern",
				Result:          "EXEMPT",
				BypassActorID:   "app_release_bot",
				BypassActorType: "app",
				BypassMode:      "exempt",
				BypassReason:    "Automated release pipeline",
			},
		},
	})

	records := []*RuleEvaluationRecord{
		{
			TenantID:              "acme",
			ID:                    "ev_01",
			OrgID:                 "org_eng",
			RepoID:                "repo_api",
			TargetCategory:        RulesetCategoryBranch,
			TargetRef:             "refs/heads/main",
			EventKind:             AuditEventPRMerge,
			DecisionID:            "dec_01",
			Source:                AuditSourceGate,
			PullRequestID:         "pr_101",
			PRNumber:              101,
			BaseCommitOID:         "1111111111111111111111111111111111111111",
			HeadCommitOID:         "2222222222222222222222222222222222222222",
			MergedCommitOID:       "3333333333333333333333333333333333333333",
			ActorID:               "usr_releng",
			ActorKind:             AuditActorHuman,
			PRAuthorID:            "usr_dev",
			EnforcedResult:        AuditEnforcedBypassed,
			ShadowResult:          ShadowResultEvaluateFailed,
			BypassUsed:            true,
			EvaluatedPolicyDigest: "epd_c91f4e82a0b399887766554433221100",
			RulesetResultsJSON:    resBypass,
			TraceID:               "trace_01",
			OccurredAt:            baseTime.Add(1 * time.Minute),
		},
		{
			TenantID:              "acme",
			ID:                    "ev_02",
			OrgID:                 "org_eng",
			RepoID:                "repo_api",
			TargetCategory:        RulesetCategoryBranch,
			TargetRef:             "refs/heads/main",
			EventKind:             AuditEventPushRejected,
			DecisionID:            "verdict_02",
			Source:                AuditSourceCore,
			ActorID:               "agt_coder",
			ActorKind:             AuditActorAgent,
			EnforcedResult:        AuditEnforcedFailed,
			ShadowResult:          ShadowResultNone,
			EvaluatedPolicyDigest: "epd_abcdef0123456789",
			RulesetResultsJSON:    resReject,
			TraceID:               "trace_02",
			OccurredAt:            baseTime.Add(2 * time.Minute),
		},
		{
			TenantID:              "acme",
			ID:                    "ev_03",
			OrgID:                 "org_root",
			RepoID:                "repo_web",
			TargetCategory:        RulesetCategoryTag,
			TargetRef:             "refs/tags/v1.0.0",
			EventKind:             AuditEventTagPush,
			DecisionID:            "verdict_03",
			Source:                AuditSourceCore,
			ActorID:               "app_release_bot",
			ActorKind:             AuditActorApp,
			EnforcedResult:        AuditEnforcedExempt,
			ShadowResult:          ShadowResultEvaluatePassed,
			ExemptUsed:            true,
			EvaluatedPolicyDigest: "epd_fedcba9876543210",
			RulesetResultsJSON:    resExempt,
			TraceID:               "trace_03",
			OccurredAt:            baseTime.Add(3 * time.Minute),
		},
		{
			TenantID:              "beta",
			ID:                    "ev_beta_01",
			OrgID:                 "org_beta",
			RepoID:                "repo_api", // same repo_id in different tenant!
			TargetCategory:        RulesetCategoryBranch,
			TargetRef:             "refs/heads/main",
			EventKind:             AuditEventPRMerge,
			DecisionID:            "dec_beta_01",
			Source:                AuditSourceGate,
			ActorID:               "usr_beta",
			ActorKind:             AuditActorHuman,
			EnforcedResult:        AuditEnforcedPassed,
			ShadowResult:          ShadowResultNone,
			EvaluatedPolicyDigest: "epd_000000000000",
			RulesetResultsJSON:    json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
			OccurredAt:            baseTime.Add(4 * time.Minute),
		},
	}

	for _, rec := range records {
		if err := appender.EnqueueRuleEvaluation(ctx, rec, nil); err != nil {
			t.Fatalf("EnqueueRuleEvaluation(%s): %v", rec.ID, err)
		}
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if _, err := checkpointJob.CheckpointTenant(ctx, "acme"); err != nil {
		t.Fatalf("CheckpointTenant(acme): %v", err)
	}
	rep, err := verifier.VerifyTenantIncremental(ctx, "acme")
	if err != nil || !rep.Passed {
		t.Fatalf("VerifyTenantIncremental(acme): rep=%+v err=%v", rep, err)
	}

	return store, appender, checkpointJob, verifier, dir, baseTime
}

func TestRuleInsightsHTTP_RBAC_AuditorWithoutSettingsAccessAndTenantIsolation(t *testing.T) {
	t.Parallel()

	store, _, _, verifier, dir, _ := seedRuleInsightsFixture(t)
	principals := &stubPrincipalFactProvider{
		facts: map[string]map[string]PrincipalFact{
			"acme|repo_api": {
				// Infosec auditor: only read role (NO settings/admin access), but has audit_view_scopes on org_eng!
				"usr_auditor": {
					PrincipalID:     "usr_auditor",
					ActorKind:       "human",
					RepoRole:        rbac.RoleRead,
					OrgRoles:        map[string]string{"org_eng": rbac.RoleRead},
					AuditViewScopes: []string{"org_eng"},
				},
				// Regular member: write role, NO audit:view!
				"usr_member": {
					PrincipalID:     "usr_member",
					ActorKind:       "human",
					RepoRole:        rbac.RoleWrite,
					OrgRoles:        map[string]string{"org_eng": rbac.RoleWrite},
					AuditViewScopes: nil,
				},
				// Admin: has admin role (automatic audit:view).
				"usr_admin": {
					PrincipalID: "usr_admin",
					ActorKind:   "human",
					RepoRole:    rbac.RoleAdmin,
					OrgRoles:    map[string]string{"org_eng": rbac.RoleAdmin, "org_root": rbac.RoleAdmin},
				},
			},
			"beta|repo_api": {
				"usr_beta_auditor": {
					PrincipalID:     "usr_beta_auditor",
					ActorKind:       "human",
					RepoRole:        rbac.RoleRead,
					AuditViewScopes: []string{"repo_api"},
				},
			},
		},
	}
	scopeAuth := &insightsStubScopeAuthorizer{
		orgRoles: map[string]string{
			"acme|usr_admin|org_root":  rbac.RoleAdmin,
			"acme|usr_admin|org_eng":   rbac.RoleAdmin,
			"acme|usr_auditor|org_eng": rbac.RoleRead,
			"acme|usr_member|org_eng":  rbac.RoleWrite,
		},
		repoRoles: map[string]string{
			"acme|usr_admin|repo_api":   rbac.RoleAdmin,
			"acme|usr_auditor|repo_api": rbac.RoleRead,
			"acme|usr_member|repo_api":  rbac.RoleWrite,
		},
	}

	svc := NewService(store,
		WithRepoDirectory(dir),
		WithPrincipalFactProvider(principals),
		WithScopeAuthorizer(scopeAuth),
		WithAuditVerifier(verifier),
	)
	handler := NewHandler(svc, WithScopeAuthorizerHandler(scopeAuth))

	// 1. Unauthenticated request -> 401
	req := httptest.NewRequest(http.MethodGet, "/v1/repos/repo_api/rule-insights", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	// 2. Regular member WITHOUT audit:view -> 403 even if spoofing X-Stravin-Role: owner!
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/repo_api/rule-insights", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_member")
	req.Header.Set("X-Stravin-Role", "owner") // must NEVER be trusted
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member without audit:view status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	// 3. Regular member attempting export -> 403
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/repo_api/rule-insights/export?format=csv", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_member")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member export status = %d, want 403", rec.Code)
	}

	// 4. Auditor WITH audit:view CANNOT mutate repo Settings (POST /v1/repos/repo_api/rulesets -> 403)
	req = httptest.NewRequest(http.MethodPost, "/v1/repos/repo_api/rulesets", strings.NewReader(`{"name":"x"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_auditor")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("auditor settings mutation status = %d, want 403", rec.Code)
	}

	// 5. Auditor WITH audit:view CAN query repo Rule Insights (200) and sees verified badge + joined snapshot
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/repo_api/rule-insights", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_auditor")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auditor repo query status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var repoResp RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &repoResp); err != nil {
		t.Fatalf("decode repo response: %v", err)
	}
	if len(repoResp.Entries) != 2 {
		t.Fatalf("repo entries = %d, want 2", len(repoResp.Entries))
	}
	if !repoResp.Verification.Verified || repoResp.Verification.CheckpointID == "" || repoResp.Verification.LastVerifiedAt == nil {
		t.Fatalf("expected verified chain status with checkpoint_id and last_verified_at, got %+v", repoResp.Verification)
	}
	// Verify snapshot join from gate.ruleset_audit_log.after_json
	foundSnapshot := false
	for _, e := range repoResp.Entries {
		if e.ID == "ev_01" {
			if e.PolicyDigestShort != "epd_c91f4e82a0b3" {
				t.Fatalf("PolicyDigestShort = %q, want epd_c91f4e82a0b3", e.PolicyDigestShort)
			}
			if len(e.Rulesets) == 1 && e.Rulesets[0].Name == "Main Branch Protection" && len(e.Rulesets[0].Snapshot) > 0 {
				foundSnapshot = true
			}
		}
	}
	if !foundSnapshot {
		t.Fatalf("expected joined ruleset snapshot name 'Main Branch Protection' in entries: %+v", repoResp.Entries)
	}

	// 6. Auditor WITH audit:view CAN query org Rule Insights (org_eng) and export CSV + JSON
	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/org_eng/rule-insights", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_auditor")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auditor org_eng query status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// 7. Auditor scoped only to org_eng CANNOT view parent org_root (403)
	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/org_root/rule-insights", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_auditor")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("org_eng auditor accessing parent org_root status = %d, want 403", rec.Code)
	}

	// 8. Admin on org_root sees ALL descendant repos (repo_api + repo_web = 3 entries, NOT tenant beta!)
	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/org_root/rule-insights", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_admin")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin org_root query status = %d, want 200", rec.Code)
	}
	var orgResp RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &orgResp); err != nil {
		t.Fatalf("decode org response: %v", err)
	}
	if len(orgResp.Entries) != 3 {
		t.Fatalf("org_root entries (including descendants) = %d, want 3", len(orgResp.Entries))
	}
	for _, e := range orgResp.Entries {
		if e.TenantID != "acme" {
			t.Fatalf("cross-tenant leak detected: got tenant %q", e.TenantID)
		}
	}

	// 9. Cross-tenant isolation: beta auditor querying repo_api sees ONLY beta's 1 row
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/repo_api/rule-insights", nil)
	req.Header.Set(tenant.HeaderName, "beta")
	req.Header.Set("X-Stravin-Actor-ID", "usr_beta_auditor")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("beta auditor status = %d, want 200", rec.Code)
	}
	var betaResp RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &betaResp); err != nil {
		t.Fatalf("decode beta response: %v", err)
	}
	if len(betaResp.Entries) != 1 || betaResp.Entries[0].ID != "ev_beta_01" {
		t.Fatalf("beta entries = %+v, want only ev_beta_01", betaResp.Entries)
	}
}

func TestRuleInsightsHTTP_FiltersCursorPaginationConfigViewAndExports(t *testing.T) {
	t.Parallel()

	store, _, _, verifier, dir, baseTime := seedRuleInsightsFixture(t)
	svc := NewService(store,
		WithRepoDirectory(dir),
		WithAuditVerifier(verifier),
	)
	handler := NewHandler(svc)

	// Filter by bypass_used=true + enforced_result=BYPASSED + shadow_result=EVALUATE_FAILED + actor + ruleset_id + time range
	since := baseTime.Format(time.RFC3339)
	until := baseTime.Add(2 * time.Minute).Format(time.RFC3339)
	url := "/v1/orgs/org_root/rule-insights?bypass_used=true&enforced_result=BYPASSED&shadow_result=EVALUATE_FAILED&actor=usr_releng&ruleset_id=rs_main_protect&ref=main&since=" + since + "&until=" + until
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered query status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var filtered RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(filtered.Entries) != 1 || filtered.Entries[0].ID != "ev_01" {
		t.Fatalf("filtered entries = %+v, want [ev_01]", filtered.Entries)
	}

	// Cursor pagination: limit=2 on 3 org_root entries -> page 1 (2 items + next_cursor), page 2 (1 item + empty cursor)
	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/org_root/rule-insights?limit=2", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d", rec.Code)
	}
	var page1 RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Entries) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1 = %d entries, cursor=%q, want 2 + non-empty cursor", len(page1.Entries), page1.NextCursor)
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/org_root/rule-insights?limit=2&cursor="+page1.NextCursor, nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d", rec.Code)
	}
	var page2 RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(page2.Entries) != 1 || page2.NextCursor != "" {
		t.Fatalf("page2 = %d entries, cursor=%q, want 1 + empty cursor", len(page2.Entries), page2.NextCursor)
	}

	// Config changes view
	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/org_root/rule-insights?view=config_changes", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("config_changes status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var cfgResp RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cfgResp); err != nil {
		t.Fatalf("decode config_changes: %v", err)
	}
	if len(cfgResp.ConfigChanges) != 1 || cfgResp.ConfigChanges[0].RulesetID != "rs_main_protect" {
		t.Fatalf("config_changes = %+v, want 1 record for rs_main_protect", cfgResp.ConfigChanges)
	}

	// JSON Export with full-genesis verification metadata
	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/org_root/rule-insights/export?format=json", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("json export status = %d", rec.Code)
	}
	if rec.Header().Get("X-Stravin-Audit-Verification-Status") != "verified" {
		t.Fatalf("missing verification header: %q", rec.Header().Get("X-Stravin-Audit-Verification-Status"))
	}
	if rec.Header().Get("X-Stravin-Audit-Checkpoint-Id") == "" {
		t.Fatalf("missing checkpoint header")
	}
	var exportEnv RuleInsightsExportEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &exportEnv); err != nil {
		t.Fatalf("decode json export: %v", err)
	}
	if exportEnv.TotalEntries != 3 || exportEnv.FullVerification == nil || exportEnv.FullVerification.Mode != "genesis" || !exportEnv.FullVerification.Passed {
		t.Fatalf("unexpected export envelope: total=%d full=%+v", exportEnv.TotalEntries, exportEnv.FullVerification)
	}

	// CSV Export with verification columns & headers
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/repo_api/rule-insights/export?format=csv", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv export status = %d", rec.Code)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv content-type = %q", rec.Header().Get("Content-Type"))
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(rows) != 3 { // 1 header + 2 rows in repo_api
		t.Fatalf("csv rows = %d, want 3", len(rows))
	}
	if rows[0][0] != "occurred_at" || rows[1][25] != "verified" || rows[1][26] == "" {
		t.Fatalf("unexpected csv verification metadata: header=%v row1=%v", rows[0], rows[1])
	}
}

func TestSanitizeCSVCell(t *testing.T) {
	t.Parallel()
	if got := sanitizeCSVCell("=cmd|' /C calc'!A0"); !strings.HasPrefix(got, "'=") {
		t.Fatalf("expected formula prefix neutralization, got %q", got)
	}
	if got := sanitizeCSVCell("normal text"); got != "normal text" {
		t.Fatalf("expected normal text untouched, got %q", got)
	}
}
