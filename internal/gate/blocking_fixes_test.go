package gate

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.temporal.io/sdk/worker"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type contractRBACChecker struct {
	allowed map[string]bool
}

func (c *contractRBACChecker) CheckPermission(_ context.Context, _, principalID, repoID, minimumRole string) (bool, error) {
	return c.allowed[principalID+"|"+repoID+"|"+minimumRole], nil
}

// Blocking 1: Contract test exercising stravin-auth's real ResolvePrincipalsForRepo HTTP handler
// against gate's HTTPPrincipalFactProvider (verifying org_roles array wire decoding).
func TestHTTPPrincipalFactProvider_LiveAuthHandlerContract(t *testing.T) {
	t.Parallel()

	const tenantID = "acme"
	ctx := tenant.WithTenant(context.Background(), tenantID)

	authSvc, err := auth.NewService(auth.ServiceConfig{})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	owner, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username:      "alice",
		Email:         "alice@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	org, err := authSvc.CreateOrganization(ctx, owner.ID, auth.CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	team, err := authSvc.CreateOrgTeam(ctx, owner.ID, "acme", auth.CreateOrgTeamRequest{
		Slug: "platform",
		Name: "Platform",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam: %v", err)
	}
	if err := authSvc.UpsertOrgTeamMember(ctx, owner.ID, "acme", "platform", owner.Username, "maintainer"); err != nil {
		t.Fatalf("UpsertOrgTeamMember: %v", err)
	}

	srv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer srv.Close()

	provider := NewHTTPPrincipalFactProvider(srv.URL, srv.Client())
	facts, err := provider.ResolvePrincipalsForRepo(ctx, tenantID, "acme/monorepo", []string{owner.ID})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForRepo failed against live stravin-auth handler: %v", err)
	}

	pf, ok := facts[owner.ID]
	if !ok {
		t.Fatalf("expected principal %s in result, got %+v", owner.ID, facts)
	}
	if pf.ActorKind != string(auth.ActorKindHuman) {
		t.Fatalf("ActorKind = %q, want %q", pf.ActorKind, auth.ActorKindHuman)
	}
	if pf.RepoRole != string(auth.RoleOwner) {
		t.Fatalf("RepoRole = %q, want %q", pf.RepoRole, auth.RoleOwner)
	}
	if got := pf.OrgRoles[org.ID]; got != string(auth.RoleOwner) {
		t.Fatalf("OrgRoles[%s] = %q, want %q (all=%+v)", org.ID, got, auth.RoleOwner, pf.OrgRoles)
	}
	foundTeam := false
	for _, tid := range pf.TeamIDs {
		if tid == team.ID {
			foundTeam = true
			break
		}
	}
	if !foundTeam {
		t.Fatalf("expected team %s in TeamIDs %v", team.ID, pf.TeamIDs)
	}
}

// Blocking 2: Contract test exercising stravin-run's real GET /v1/repos/{repo_id}/commits/{commit_oid}/checks
// handler with RBAC enabled against gate's HTTPRunClient (both actor header and internal service token).
func TestHTTPRunClient_GetCommitChecks_LiveRunRBACContract(t *testing.T) {
	t.Parallel()

	const (
		tenantID      = "acme"
		repoID        = "acme/monorepo"
		commitOID     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		internalToken = "test-internal-service-token"
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)

	runSvc := run.NewService(run.NewMemoryStore())
	_, wantRev, err := runSvc.RecordCheckVerdict(ctx, run.RecordCheckVerdictInput{
		RepoID:         repoID,
		CommitOID:      commitOID,
		CheckName:      "ci/unit",
		AppID:          run.DefaultAppID,
		RunnerPool:     run.PoolProtected,
		WorkflowSource: run.WorkflowSourceTargetBranch,
		Conclusion:     run.ConclusionSuccess,
	})
	if err != nil {
		t.Fatalf("RecordCheckVerdict: %v", err)
	}

	checker := &contractRBACChecker{
		allowed: map[string]bool{
			"usr_reader|" + repoID + "|" + rbac.RoleRead: true,
		},
	}
	runHandler := run.NewHandler(
		runSvc,
		run.WithRBACChecker(checker),
		run.WithInternalToken(internalToken),
	)
	srv := httptest.NewServer(runHandler)
	defer srv.Close()

	// 1. Authorized actor propagated via context succeeds against RBAC-protected stravin-run.
	client := NewHTTPRunClient(srv.URL)
	client.Client = srv.Client()

	actorCtx := withActorID(ctx, "usr_reader")
	checks, rev, err := client.GetCommitChecks(actorCtx, tenantID, repoID, commitOID)
	if err != nil {
		t.Fatalf("GetCommitChecks with verified actor failed: %v", err)
	}
	if rev != wantRev {
		t.Fatalf("checks_state_rev = %d, want %d", rev, wantRev)
	}
	if len(checks) != 1 || checks[0].CheckName != "ci/unit" || checks[0].Conclusion != "SUCCESS" {
		t.Fatalf("unexpected checks: %+v", checks)
	}

	// 2. Unauthenticated request (no actor, no internal token) fails closed with HTTP 401.
	if _, _, err := client.GetCommitChecks(ctx, tenantID, repoID, commitOID); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected HTTP 401 without actor/internal token, got %v", err)
	}

	// 3. Internal service token (e.g. background queue land) succeeds against RBAC-protected stravin-run.
	internalClient := NewHTTPRunClient(srv.URL)
	internalClient.Client = srv.Client()
	internalClient.InternalToken = internalToken

	checks, rev, err = internalClient.GetCommitChecks(ctx, tenantID, repoID, commitOID)
	if err != nil {
		t.Fatalf("GetCommitChecks with internal token failed: %v", err)
	}
	if rev != wantRev || len(checks) != 1 {
		t.Fatalf("unexpected internal checks result: rev=%d checks=%+v", rev, checks)
	}
}

type spyTemporalWorker struct {
	worker.Worker
	workflows  []any
	activities []any
}

func (s *spyTemporalWorker) RegisterWorkflow(w any) {
	s.workflows = append(s.workflows, w)
}

func (s *spyTemporalWorker) RegisterActivity(a any) {
	s.activities = append(s.activities, a)
}

// Blocking 3: Unit test verifying RegisterTemporalWorker wires GateActivities.Service non-nil.
func TestRegisterTemporalWorker_WiresGateService(t *testing.T) {
	t.Parallel()

	core := NewLocalCoreClient()
	runClient := NewLocalRunClient()
	svc := NewService(NewMemoryStore(), WithCoreClient(core), WithRunClient(runClient))

	spy := &spyTemporalWorker{}
	acts := RegisterTemporalWorker(spy, core, runClient, svc)

	if acts == nil || acts.Service != svc {
		t.Fatalf("RegisterTemporalWorker returned acts=%+v, want Service=%p", acts, svc)
	}
	if len(spy.workflows) != 1 || len(spy.activities) != 1 {
		t.Fatalf("registered workflows=%d activities=%d, want 1 and 1", len(spy.workflows), len(spy.activities))
	}
	registered, ok := spy.activities[0].(*GateActivities)
	if !ok || registered.Service != svc {
		t.Fatalf("registered activity = %T (Service=%v), want *GateActivities with non-nil Service", spy.activities[0], registered)
	}

	// Calling DecideAndLandActivity must dispatch to svc.DecideAndLand (failing validation, NOT ErrGateUnavailable).
	ctx := tenant.WithTenant(context.Background(), "acme")
	_, err := registered.DecideAndLandActivity(ctx, DecideAndLandInput{})
	if errors.Is(err, ErrGateUnavailable) {
		t.Fatalf("DecideAndLandActivity returned ErrGateUnavailable despite wired Service: %v", err)
	}
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("DecideAndLandActivity err = %v, want ErrInvalidArgument from svc.DecideAndLand", err)
	}
}

type countingBatchStore struct {
	*MemoryStore
	getRulesetCalls       atomic.Int32
	getRulesetsByIDsCalls atomic.Int32
}

func (s *countingBatchStore) GetRuleset(ctx context.Context, tenantID, rulesetID string) (*Ruleset, error) {
	s.getRulesetCalls.Add(1)
	return s.MemoryStore.GetRuleset(ctx, tenantID, rulesetID)
}

func (s *countingBatchStore) GetRulesetsByIDs(ctx context.Context, tenantID string, rulesetIDs []string) ([]*Ruleset, error) {
	s.getRulesetsByIDsCalls.Add(1)
	return s.MemoryStore.GetRulesetsByIDs(ctx, tenantID, rulesetIDs)
}

// Blocking 4A: Verify loadMatchedBranchRulesetsWithVersion and readMatchedPolicyVersions use batched
// GetRulesetsByIDs with zero N+1 GetRuleset calls.
func TestLoadMatchedBranchRulesets_BatchedNoNPlusOne(t *testing.T) {
	t.Parallel()

	const (
		tenantID = "acme"
		repoID   = "acme/monorepo"
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)
	store := &countingBatchStore{MemoryStore: NewMemoryStore()}
	svc := NewService(store)

	var matches []RepoMatchedRuleset
	initialVers := make(map[string]int64)
	for i := 1; i <= 5; i++ {
		rsID := fmt.Sprintf("rs_batch_%d", i)
		rs := &Ruleset{
			ID:             rsID,
			TenantID:       tenantID,
			ScopeType:      RulesetScopeRepo,
			ScopeID:        repoID,
			Name:           fmt.Sprintf("rule-%d", i),
			TargetCategory: RulesetCategoryBranch,
			Enforcement:    EnforcementActive,
			RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
			PolicyVersion:  int64(i),
			Rules: []RulesetRule{
				{ID: fmt.Sprintf("rule_%d", i), RulesetID: rsID, RuleType: RulePullRequestApprovals},
			},
		}
		if err := store.CreateRuleset(ctx, rs); err != nil {
			t.Fatalf("CreateRuleset(%s): %v", rsID, err)
		}
		matches = append(matches, RepoMatchedRuleset{
			TenantID:       tenantID,
			RepoID:         repoID,
			RulesetID:      rsID,
			ScopeType:      RulesetScopeRepo,
			TargetCategory: RulesetCategoryBranch,
			Enforcement:    EnforcementActive,
			PolicyVersion:  int64(i),
		})
		initialVers[rsID] = int64(i)
	}
	if err := store.ReplaceRepoMatchedRulesets(ctx, tenantID, repoID, matches); err != nil {
		t.Fatalf("ReplaceRepoMatchedRulesets: %v", err)
	}

	store.getRulesetCalls.Store(0)
	store.getRulesetsByIDsCalls.Store(0)

	loaded, vers, _, err := svc.loadMatchedBranchRulesetsWithVersion(ctx, tenantID, repoID, "refs/heads/main")
	if err != nil {
		t.Fatalf("loadMatchedBranchRulesetsWithVersion: %v", err)
	}
	if len(loaded) != 5 || len(vers) != 5 {
		t.Fatalf("loaded=%d vers=%d, want 5 and 5", len(loaded), len(vers))
	}
	if got := store.getRulesetCalls.Load(); got != 0 {
		t.Fatalf("N+1 regression: GetRuleset called %d times, want 0", got)
	}
	if got := store.getRulesetsByIDsCalls.Load(); got != 1 {
		t.Fatalf("GetRulesetsByIDs called %d times, want 1", got)
	}

	// Verify readMatchedPolicyVersions fallback also batches missing IDs in 1 call (0 GetRuleset calls).
	if err := store.ReplaceRepoMatchedRulesets(ctx, tenantID, repoID, nil); err != nil {
		t.Fatalf("clear ReplaceRepoMatchedRulesets: %v", err)
	}
	store.getRulesetCalls.Store(0)
	store.getRulesetsByIDsCalls.Store(0)

	curVers, err := svc.readMatchedPolicyVersions(ctx, tenantID, repoID, initialVers)
	if err != nil {
		t.Fatalf("readMatchedPolicyVersions: %v", err)
	}
	if len(curVers) != 5 {
		t.Fatalf("curVers len = %d, want 5", len(curVers))
	}
	if got := store.getRulesetCalls.Load(); got != 0 {
		t.Fatalf("N+1 regression in readMatchedPolicyVersions: GetRuleset called %d times, want 0", got)
	}
	if got := store.getRulesetsByIDsCalls.Load(); got != 1 {
		t.Fatalf("GetRulesetsByIDs called %d times in readMatchedPolicyVersions, want 1", got)
	}
}

// Blocking 4B: Verify MemoryEvalCache bounds entries, checksRev, and rulesetVer with LRU + expiry eviction.
func TestMemoryEvalCache_BoundedLRUAndExpiryEviction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cache := NewMemoryEvalCacheWithLimit(func() time.Time { return now }, 3)
	ctx := context.Background()

	outcome := &RulesetEvaluationOutcome{Mergeable: true, EnforcedResult: EnforcedResultPassed}

	// Insert 3 entries, touch pr_1 so pr_2 becomes LRU, then insert pr_4 -> pr_2 must be evicted.
	for _, prID := range []string{"pr_1", "pr_2", "pr_3"} {
		if err := cache.Store(ctx, "acme", "repo", prID, "base", "head", "0", 1, "0", outcome, time.Minute); err != nil {
			t.Fatalf("Store(%s): %v", prID, err)
		}
	}
	if _, _, _, hit, _ := cache.Lookup(ctx, "acme", "repo", "pr_1", "base", "head", 1); !hit {
		t.Fatal("expected pr_1 cache hit")
	}
	if err := cache.Store(ctx, "acme", "repo", "pr_4", "base", "head", "0", 1, "0", outcome, time.Minute); err != nil {
		t.Fatalf("Store(pr_4): %v", err)
	}

	if got := cache.entries.len(); got != 3 {
		t.Fatalf("entries len = %d, want 3 (bounded)", got)
	}
	if _, _, _, hit, _ := cache.Lookup(ctx, "acme", "repo", "pr_2", "base", "head", 1); hit {
		t.Fatal("expected LRU entry pr_2 to be evicted")
	}
	for _, prID := range []string{"pr_1", "pr_3", "pr_4"} {
		if _, _, _, hit, _ := cache.Lookup(ctx, "acme", "repo", prID, "base", "head", 1); !hit {
			t.Fatalf("expected %s to remain cached", prID)
		}
	}

	// Advance clock past TTL -> Lookup evicts expired entry.
	now = now.Add(2 * time.Minute)
	if _, _, _, hit, _ := cache.Lookup(ctx, "acme", "repo", "pr_1", "base", "head", 1); hit {
		t.Fatal("expected expired pr_1 to miss")
	}
	if got := cache.entries.len(); got != 2 {
		t.Fatalf("entries len after expiry lookup = %d, want 2", got)
	}

	// Bound checksRev and rulesetVer maps as well.
	for i := 1; i <= 5; i++ {
		if err := cache.BumpChecksStateRev(ctx, "acme", "repo", fmt.Sprintf("commit_%d", i), int64(i)); err != nil {
			t.Fatalf("BumpChecksStateRev(%d): %v", i, err)
		}
		if err := cache.SetRulesetSetVersion(ctx, "acme", fmt.Sprintf("repo_%d", i), fmt.Sprintf("v%d", i)); err != nil {
			t.Fatalf("SetRulesetSetVersion(%d): %v", i, err)
		}
	}
	if got := cache.checksRev.len(); got != 3 {
		t.Fatalf("checksRev len = %d, want 3 (bounded)", got)
	}
	if got := cache.rulesetVer.len(); got != 3 {
		t.Fatalf("rulesetVer len = %d, want 3 (bounded)", got)
	}
}

// Contract test proving PrincipalFactAuditAuthorizer + HTTPPrincipalFactProvider authorize
// non-admin org auditors (top-level and nested orgs, 0 repos, repoDir == nil) against live stravin-auth.
func TestPrincipalFactAuditAuthorizer_OrgScopeLiveAuthNoRepoDir(t *testing.T) {
	t.Parallel()

	const tenantID = "acme"
	ctx := tenant.WithTenant(context.Background(), tenantID)

	authStore := auth.NewMemoryStore()
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: authStore})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	owner, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "owner", Email: "owner@acme.dev", EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(owner): %v", err)
	}
	auditor, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "auditor", Email: "auditor@acme.dev", EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(auditor): %v", err)
	}
	engAuditor, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "engauditor", Email: "engauditor@acme.dev", EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(engAuditor): %v", err)
	}
	member, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "member", Email: "member@acme.dev", EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(member): %v", err)
	}

	rootOrg, err := authSvc.CreateOrganization(ctx, owner.ID, auth.CreateOrganizationRequest{
		Slug: "acme", DisplayName: "Acme",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme): %v", err)
	}
	engOrg, err := authSvc.CreateOrganization(ctx, owner.ID, auth.CreateOrganizationRequest{
		ParentID: rootOrg.ID, Slug: "eng", DisplayName: "Engineering",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/eng): %v", err)
	}
	salesOrg, err := authSvc.CreateOrganization(ctx, owner.ID, auth.CreateOrganizationRequest{
		ParentID: rootOrg.ID, Slug: "sales", DisplayName: "Sales",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/sales): %v", err)
	}

	if err := authStore.UpsertOrgMembership(ctx, auth.OrgMembership{
		TenantID: tenantID, OrgID: rootOrg.ID, PrincipalID: auditor.ID, Role: auth.RoleRead,
	}); err != nil {
		t.Fatalf("UpsertOrgMembership(auditor): %v", err)
	}
	rootTeam, err := authSvc.CreateOrgTeam(ctx, owner.ID, rootOrg.FullPath, auth.CreateOrgTeamRequest{
		Slug: "infosec", Name: "InfoSec",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(root): %v", err)
	}
	if _, err := authSvc.UpdateOrgTeam(ctx, owner.ID, rootOrg.FullPath, rootTeam.Slug, auth.UpdateOrgTeamRequest{
		Settings: map[string]any{"audit_view": true},
	}); err != nil {
		t.Fatalf("UpdateOrgTeam(root): %v", err)
	}
	if err := authSvc.AddOrgTeamMember(ctx, owner.ID, rootOrg.FullPath, rootTeam.Slug, auditor.Username); err != nil {
		t.Fatalf("AddOrgTeamMember(root): %v", err)
	}

	if err := authStore.UpsertOrgMembership(ctx, auth.OrgMembership{
		TenantID: tenantID, OrgID: engOrg.ID, PrincipalID: engAuditor.ID, Role: auth.RoleRead,
	}); err != nil {
		t.Fatalf("UpsertOrgMembership(engAuditor): %v", err)
	}
	engTeam, err := authSvc.CreateOrgTeam(ctx, owner.ID, engOrg.FullPath, auth.CreateOrgTeamRequest{
		Slug: "eng-sec", Name: "Eng Sec",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(eng): %v", err)
	}
	if _, err := authSvc.UpdateOrgTeam(ctx, owner.ID, engOrg.FullPath, engTeam.Slug, auth.UpdateOrgTeamRequest{
		Settings: map[string]any{"audit_view": true},
	}); err != nil {
		t.Fatalf("UpdateOrgTeam(eng): %v", err)
	}
	if err := authSvc.AddOrgTeamMember(ctx, owner.ID, engOrg.FullPath, engTeam.Slug, engAuditor.Username); err != nil {
		t.Fatalf("AddOrgTeamMember(eng): %v", err)
	}

	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authSrv.Close()

	provider := NewHTTPPrincipalFactProvider(authSrv.URL, authSrv.Client())
	// repoDir == nil, 0 repos created in either org.
	authorizer := NewPrincipalFactAuditAuthorizer(provider, nil, nil)

	cases := []struct {
		name      string
		tenantID  string
		principal string
		scopeID   string
		want      bool
	}{
		{"root auditor on root org ID", tenantID, auditor.ID, rootOrg.ID, true},
		{"root auditor on root org slug", tenantID, auditor.ID, rootOrg.FullPath, true},
		{"root auditor on nested eng org ID", tenantID, auditor.ID, engOrg.ID, true},
		{"root auditor on nested eng org path", tenantID, auditor.ID, engOrg.FullPath, true},
		{"eng auditor on nested eng org ID", tenantID, engAuditor.ID, engOrg.ID, true},
		{"eng auditor on nested eng org path", tenantID, engAuditor.ID, engOrg.FullPath, true},
		{"eng auditor denied on parent root org", tenantID, engAuditor.ID, rootOrg.ID, false},
		{"eng auditor denied on sibling sales org", tenantID, engAuditor.ID, salesOrg.ID, false},
		{"regular member denied on root org", tenantID, member.ID, rootOrg.ID, false},
		{"regular member denied on eng org", tenantID, member.ID, engOrg.ID, false},
		{"cross-tenant denied on root org", "other-tenant", auditor.ID, rootOrg.ID, false},
	}

	for _, tc := range cases {
		allowed, err := authorizer.CheckAuditView(ctx, tc.tenantID, tc.principal, RulesetScopeOrg, tc.scopeID)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if allowed != tc.want {
			t.Fatalf("%s: CheckAuditView = %v, want %v", tc.name, allowed, tc.want)
		}
	}
}
