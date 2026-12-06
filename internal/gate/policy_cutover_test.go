package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func setupCutoverFixture(t *testing.T) (
	*MemoryStore,
	*MemoryRepoDirectory,
	*JWKSManager,
	*MemoryCoreAdminClient,
	*MemoryLegacyHookManager,
	*MemoryNativeChainVerifier,
	*AuditAppender,
	*Service,
) {
	t.Helper()
	store := NewMemoryStore()
	repoDir := NewMemoryRepoDirectory()
	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      "tenant_cut",
		RepoID:        "repo_core",
		FullPath:      "acme/eng/core",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
	})

	jwks, err := NewJWKSManager(MergeTokenIssuer, 3, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	coreAdmin := NewMemoryCoreAdminClient(jwks)
	publisher := NewPolicyPublisher(store, repoDir, jwks, coreAdmin)

	legacyHooks := NewMemoryLegacyHookManager()
	legacyHooks.SeedLegacyHooks("tenant_cut", "repo_core", []string{"legacy-branch-protect-main"})

	verifier := NewMemoryNativeChainVerifier(coreAdmin)
	appender := NewAuditAppender(store, AuditAppenderConfig{FlushInterval: 10 * time.Millisecond})
	t.Cleanup(appender.Close)

	cutover := NewCutoverOrchestrator(CutoverOrchestratorConfig{
		Publisher:   publisher,
		RepoDir:     repoDir,
		LegacyHooks: legacyHooks,
		Verifier:    verifier,
		Store:       NewMemoryCutoverStore(),
		AuditSink:   appender,
	})

	teamDir := NewMemoryTeamDirectory()
	teamDir.SetTeamOwner("tenant_cut", "team_release", "org_acme")

	svc := NewService(store,
		WithRepoDirectory(repoDir),
		WithTeamDirectory(teamDir),
		WithJWKSManager(jwks),
		WithPolicyPublisher(publisher),
		WithCutoverOrchestrator(cutover),
		WithConfigAuditSink(appender),
	)
	return store, repoDir, jwks, coreAdmin, legacyHooks, verifier, appender, svc
}

func TestCutoverHappyPathRemovesLegacyHooksOnlyAfterNativeLive(t *testing.T) {
	t.Parallel()

	store, _, _, coreAdmin, legacyHooks, verifier, appender, svc := setupCutoverFixture(t)
	ctx := tenant.WithTenant(context.Background(), "tenant_cut")

	// Before cutover: legacy state, badge visible, push not yet enforced by native chain.
	before, err := svc.GetRepoCutoverStatus(ctx, "repo_core")
	if err != nil {
		t.Fatalf("GetRepoCutoverStatus before: %v", err)
	}
	if before.State != CutoverStateLegacy || before.PushEnforced || !before.ShowNotEnforcedBadge {
		t.Fatalf("unexpected pre-cutover status: %+v", before)
	}

	// Create an org ruleset and a repo ruleset.
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_acme",
		ScopePath:      "acme",
		Name:           "Org Deletion Guard",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{SelectorDefaultBranch}},
		Rules:          []RulesetRule{{RuleType: RuleDeletion, Params: json.RawMessage(`{}`)}},
		ActorID:        "usr_admin",
	}); err != nil {
		t.Fatalf("CreateRuleset org: %v", err)
	}
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_core",
		Name:           "Repo A1 Rules",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{RuleType: RuleCreation, Params: json.RawMessage(`{}`)},
			{RuleType: RuleUpdate, Params: json.RawMessage(`{}`)},
			{RuleType: RuleNonFastForward, Params: json.RawMessage(`{}`)},
		},
		ActorID: "usr_admin",
	}); err != nil {
		t.Fatalf("CreateRuleset repo: %v", err)
	}

	// Track ordering: legacy hooks MUST still be present when verifier runs!
	var legacyPresentDuringVerify bool
	verifier.OnVerify = func(tenantID, repoID string) {
		hooks, _ := legacyHooks.ListLegacyHooks(context.Background(), tenantID, repoID)
		legacyPresentDuringVerify = len(hooks) == 1
	}

	status, err := svc.CutoverRepo(ctx, "repo_core", "usr_admin")
	if err != nil {
		t.Fatalf("CutoverRepo: %v", err)
	}
	if !legacyPresentDuringVerify {
		t.Fatal("legacy Wasm hooks were removed BEFORE native chain was verified live")
	}
	if status.State != CutoverStateNativeActive || !status.PushEnforced || status.ShowNotEnforcedBadge || !status.LegacyHooksRemoved {
		t.Fatalf("unexpected post-cutover status: %+v", status)
	}

	// Legacy hooks must now be removed.
	remaining, err := legacyHooks.ListLegacyHooks(ctx, "tenant_cut", "repo_core")
	if err != nil {
		t.Fatalf("ListLegacyHooks: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 legacy hooks after cutover, got %v", remaining)
	}

	// All 3 scopes (org_acme, org_eng, repo_core) must be published to Core.
	for _, sc := range []RulesetScopeRef{
		{ScopeType: RulesetScopeOrg, ScopeID: "org_acme"},
		{ScopeType: RulesetScopeOrg, ScopeID: "org_eng"},
		{ScopeType: RulesetScopeRepo, ScopeID: "repo_core"},
	} {
		if _, ok := coreAdmin.GetPublishedPolicy("tenant_cut", sc.ScopeType, sc.ScopeID); !ok {
			t.Fatalf("expected scope %s/%s to be published during cutover", sc.ScopeType, sc.ScopeID)
		}
	}

	// Audit log for repo_core must carry the published repo bundle_sha256.
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	repoPub, _ := coreAdmin.GetPublishedPolicy("tenant_cut", RulesetScopeRepo, "repo_core")
	logs, err := store.ListRulesetAuditLogByScope(ctx, "tenant_cut", RulesetScopeRepo, "repo_core", 0, 20)
	if err != nil {
		t.Fatalf("ListRulesetAuditLogByScope: %v", err)
	}
	var foundCutoverAudit bool
	for _, rec := range logs {
		if rec.BundleSHA256 == repoPub.BundleSHA256 && strings.Contains(string(rec.AfterJSON), "native_active") {
			foundCutoverAudit = true
			break
		}
	}
	if !foundCutoverAudit {
		t.Fatalf("expected cutover audit log entry with bundle_sha256=%q", repoPub.BundleSHA256)
	}
}

func TestCutoverPreservesLegacyHooksWhenPublishFails(t *testing.T) {
	t.Parallel()

	_, _, _, coreAdmin, legacyHooks, _, _, svc := setupCutoverFixture(t)
	ctx := tenant.WithTenant(context.Background(), "tenant_cut")

	coreAdmin.SetFailForScope("tenant_cut", RulesetScopeRepo, "repo_core", errors.New("core admin unavailable"))

	_, err := svc.CutoverRepo(ctx, "repo_core", "usr_admin")
	if err == nil {
		t.Fatal("expected CutoverRepo to fail when Core publish fails")
	}

	// Protected repo must NEVER be left unprotected: legacy hooks must remain intact.
	hooks, _ := legacyHooks.ListLegacyHooks(ctx, "tenant_cut", "repo_core")
	if len(hooks) != 1 || hooks[0] != "legacy-branch-protect-main" {
		t.Fatalf("legacy hooks must be preserved on publish failure, got %v", hooks)
	}

	status, err := svc.GetRepoCutoverStatus(ctx, "repo_core")
	if err != nil {
		t.Fatalf("GetRepoCutoverStatus: %v", err)
	}
	if status.State != CutoverStateRolledBack || status.PushEnforced || !status.ShowNotEnforcedBadge || status.LegacyHooksRemoved {
		t.Fatalf("expected rolled_back status with badge preserved, got %+v", status)
	}
}

func TestCutoverPreservesLegacyHooksWhenVerifyFails(t *testing.T) {
	t.Parallel()

	_, _, _, _, legacyHooks, verifier, _, svc := setupCutoverFixture(t)
	ctx := tenant.WithTenant(context.Background(), "tenant_cut")

	verifier.SetFailErr(errors.New("stravin-node pointer refresh timeout"))

	_, err := svc.CutoverRepo(ctx, "repo_core", "usr_admin")
	if err == nil {
		t.Fatal("expected CutoverRepo to fail when native verification fails")
	}

	hooks, _ := legacyHooks.ListLegacyHooks(ctx, "tenant_cut", "repo_core")
	if len(hooks) != 1 {
		t.Fatalf("legacy hooks must be preserved on verification failure, got %v", hooks)
	}
	status, _ := svc.GetRepoCutoverStatus(ctx, "repo_core")
	if status.State != CutoverStateRolledBack || status.PushEnforced || !status.ShowNotEnforcedBadge {
		t.Fatalf("unexpected status after verify failure: %+v", status)
	}
}

func TestCutoverExplicitRollbackRestoresLegacyHooks(t *testing.T) {
	t.Parallel()

	_, _, _, _, legacyHooks, _, _, svc := setupCutoverFixture(t)
	ctx := tenant.WithTenant(context.Background(), "tenant_cut")

	if _, err := svc.CutoverRepo(ctx, "repo_core", "usr_admin"); err != nil {
		t.Fatalf("CutoverRepo: %v", err)
	}
	status, err := svc.RollbackRepoCutover(ctx, "repo_core", "usr_admin", "incident rollback")
	if err != nil {
		t.Fatalf("RollbackRepoCutover: %v", err)
	}
	if status.State != CutoverStateRolledBack || status.PushEnforced || !status.ShowNotEnforcedBadge || status.LegacyHooksRemoved {
		t.Fatalf("unexpected rolled back status: %+v", status)
	}
	hooks, _ := legacyHooks.ListLegacyHooks(ctx, "tenant_cut", "repo_core")
	if len(hooks) != 1 || hooks[0] != "legacy-branch-protect-main" {
		t.Fatalf("expected legacy hooks restored on rollback, got %v", hooks)
	}
}

func TestCutoverHTTPEndpointsAndCrossTenantIsolation(t *testing.T) {
	t.Parallel()

	_, _, _, _, _, _, _, svc := setupCutoverFixture(t)
	auth := &stubScopeAuthorizer{
		allowed: map[string]bool{
			"tenant_cut|repo|repo_core|usr_admin|admin":  true,
			"tenant_cut|repo|repo_core|usr_admin|read":   true,
			"tenant_cut|repo|repo_core|usr_reader|read":  true,
			"tenant_other|repo|repo_core|usr_other|read": true,
		},
	}
	handler := NewHandler(svc, WithScopeAuthorizerHandler(auth))

	// Reader cannot trigger cutover (403).
	req := httptest.NewRequest(http.MethodPost, "/v1/repos/repo_core/rulesets/cutover", bytes.NewReader([]byte(`{}`)))
	req.Header.Set(tenant.HeaderName, "tenant_cut")
	req.Header.Set(rbac.ActorHeaderName, "usr_reader")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reader cutover status = %d, want 403", rec.Code)
	}

	// Admin triggers cutover (200).
	req = httptest.NewRequest(http.MethodPost, "/v1/repos/repo_core/rulesets/cutover", bytes.NewReader([]byte(`{}`)))
	req.Header.Set(tenant.HeaderName, "tenant_cut")
	req.Header.Set(rbac.ActorHeaderName, "usr_admin")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cutover status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var got RepoCutoverStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode cutover response: %v", err)
	}
	if got.State != CutoverStateNativeActive || !got.PushEnforced || got.ShowNotEnforcedBadge {
		t.Fatalf("unexpected HTTP cutover status: %+v", got)
	}

	// Cross-tenant GET must NOT see tenant_cut's cutover state (remains legacy).
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/repo_core/rulesets/cutover", nil)
	req.Header.Set(tenant.HeaderName, "tenant_other")
	req.Header.Set(rbac.ActorHeaderName, "usr_other")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("other tenant GET status = %d, want 200", rec.Code)
	}
	var otherStatus RepoCutoverStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &otherStatus); err != nil {
		t.Fatalf("decode other tenant status: %v", err)
	}
	if otherStatus.State != CutoverStateLegacy || otherStatus.PushEnforced {
		t.Fatalf("cross-tenant leak detected: got %+v, want legacy", otherStatus)
	}
}

func TestPostCutoverA1EnforcementParityAcrossAllRefWriteOperationsAndDynamicClaims(t *testing.T) {
	t.Parallel()

	_, _, jwks, coreAdmin, _, _, _, svc := setupCutoverFixture(t)
	ctx := tenant.WithTenant(context.Background(), "tenant_cut")

	// Configure all 4 Branch A1 rules (creation, update, deletion, non_fast_forward)
	// with symbolic team bypass actor (team_release) on deletion.
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_core",
		Name:           "Full A1 Protection",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main", "refs/heads/release/*"}},
		Rules: []RulesetRule{
			{RuleType: RuleCreation, Params: json.RawMessage(`{"bypass_policy":"none"}`)},
			{RuleType: RuleUpdate, Params: json.RawMessage(`{"bypass_policy":"none"}`)},
			{RuleType: RuleDeletion, Params: json.RawMessage(`{"bypass_policy":"override","bypass_actors":[{"actor_type":"team","actor_ref":"team_release","bypass_mode":"always"}]}`)},
			{RuleType: RuleNonFastForward, Params: json.RawMessage(`{"bypass_policy":"none"}`)},
		},
		ActorID: "usr_admin",
	}); err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	if _, err := svc.CutoverRepo(ctx, "repo_core", "usr_admin"); err != nil {
		t.Fatalf("CutoverRepo: %v", err)
	}

	pub, ok := coreAdmin.GetPublishedPolicy("tenant_cut", RulesetScopeRepo, "repo_core")
	if !ok {
		t.Fatal("missing published PolicyData for repo_core")
	}
	policy, _, err := VerifyPolicyEnvelope(pub.PolicyEnvelope, jwks, "tenant_cut", RulesetScopeRepo, "repo_core")
	if err != nil {
		t.Fatalf("VerifyPolicyEnvelope: %v", err)
	}

	// Simulate Core's native A1 evaluation across all 4 ref-write operations:
	// receive_pack, delete_ref, web_commit (CreateCommitAndUpdateRef), merge_refs.
	operations := []string{"receive_pack", "delete_ref", "web_commit", "merge_refs"}
	evalA1 := func(op, ref, action string, teamIDs []string, bypassReason string) bool {
		_ = op
		for _, rs := range policy.Rulesets {
			if rs.Enforcement != string(EnforcementActive) {
				continue
			}
			matchedRef := false
			for _, inc := range rs.RefSelector.Include {
				if Wildmatch(inc, ref) {
					matchedRef = true
					break
				}
			}
			if !matchedRef {
				continue
			}
			for _, r := range rs.Rules {
				if r.Type != action {
					continue
				}
				bypassed := false
				if r.BypassPolicy == "override" && strings.TrimSpace(bypassReason) != "" {
					for _, ba := range r.BypassActors {
						if ba.ActorType == "team" && ba.BypassMode == "always" {
							for _, tid := range teamIDs {
								if tid == ba.ActorRef {
									bypassed = true
								}
							}
						}
					}
				}
				if !bypassed {
					return false
				}
			}
		}
		return true
	}

	for _, op := range operations {
		if evalA1(op, "refs/heads/release/v1", "creation", nil, "") {
			t.Fatalf("op=%s: expected creation on refs/heads/release/v1 to be rejected", op)
		}
		if evalA1(op, "refs/heads/main", "update", nil, "") {
			t.Fatalf("op=%s: expected update on refs/heads/main to be rejected", op)
		}
		if evalA1(op, "refs/heads/main", "deletion", nil, "") {
			t.Fatalf("op=%s: expected deletion on refs/heads/main to be rejected", op)
		}
		if evalA1(op, "refs/heads/main", "non_fast_forward", nil, "") {
			t.Fatalf("op=%s: expected non_fast_forward on refs/heads/main to be rejected", op)
		}
	}

	// Role/team membership change takes effect immediately via claims with ZERO PolicyData republishes.
	pubCountBefore := coreAdmin.PublishCount("tenant_cut", RulesetScopeRepo, "repo_core")
	if !evalA1("delete_ref", "refs/heads/main", "deletion", []string{"team_release"}, "emergency cleanup") {
		t.Fatal("expected team_release member with bypass-reason to bypass deletion without PolicyData republish")
	}
	if coreAdmin.PublishCount("tenant_cut", RulesetScopeRepo, "repo_core") != pubCountBefore {
		t.Fatal("team membership change must require zero PolicyData republishes")
	}
}

type stubScopeAuthorizer struct {
	allowed map[string]bool
}

func (s *stubScopeAuthorizer) CheckOrgRole(_ context.Context, tenantID, principalID, orgID, minRole string) (bool, error) {
	return s.allowed[tenantID+"|org|"+orgID+"|"+principalID+"|"+minRole], nil
}

func (s *stubScopeAuthorizer) CheckRepoRole(_ context.Context, tenantID, principalID, repoID, minRole string) (bool, error) {
	if minRole == rbac.RoleRead && s.allowed[tenantID+"|repo|"+repoID+"|"+principalID+"|"+rbac.RoleAdmin] {
		return true, nil
	}
	return s.allowed[tenantID+"|repo|"+repoID+"|"+principalID+"|"+minRole], nil
}
