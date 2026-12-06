package gate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/pkg/tenant"
)

type failingTeamDirectory struct {
	err error
}

func (f failingTeamDirectory) GetTeamOwnerOrgID(_ context.Context, _, _ string) (string, error) {
	return "", f.err
}

func TestBypass_TeamDirectoryNil_FailsClosedAtSaveAndEval(t *testing.T) {
	t.Parallel()

	ctx := tenant.WithTenant(context.Background(), "t_fail_closed")
	store := NewMemoryStore()
	repoDir := NewMemoryRepoDirectory()
	repoDir.UpsertOrgAncestors("t_fail_closed", "org_parent", []OrgAncestor{{OrgID: "org_parent", OrgPath: "parent"}})

	// Service with teamDir == nil must fail CLOSED on team bypass actors.
	svc := NewService(store,
		WithRepoDirectory(repoDir),
		WithBypassEnabled(true),
	)

	_, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_parent",
		Name:           "Nil TeamDir Rejected",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorTeam, ActorRef: "team_any", BypassMode: BypassModePullRequestOnly},
		},
		Rules: []RulesetRule{
			{ID: "rr_1", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`)},
		},
	})
	var conflictErr *RulesetConflictError
	if !errors.As(err, &conflictErr) || conflictErr.Code != "INVALID_ACTOR_SCOPE" || !errors.Is(err, ErrInvalidActorScope) {
		t.Fatalf("CreateRuleset with teamDir==nil: got %v, want 422 INVALID_ACTOR_SCOPE", err)
	}

	// Non-team bypass actors must still succeed even when teamDir == nil.
	rs, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_parent",
		Name:           "OrgRole Allowed Without TeamDir",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorOrgRole, ActorRef: "admin", BypassMode: BypassModeAlways},
		},
		Rules: []RulesetRule{
			{ID: "rr_2", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`)},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset with org_role and teamDir==nil should succeed: %v", err)
	}

	// Evaluation time with teamDir == nil must fail CLOSED.
	teamRule := RulesetRule{
		ID:           "rr_team",
		RuleType:     RulePullRequestApprovals,
		BypassPolicy: BypassPolicyOverride,
		BypassActors: []BypassActor{
			{ActorType: BypassActorTeam, ActorRef: "team_child", BypassMode: BypassModeAlways},
		},
	}
	actor := &PrincipalFact{
		PrincipalID:    "usr_child_member",
		ActorKind:      "human",
		TeamIDs:        []string{"team_child"},
		OrgAncestorIDs: []string{"org_parent", "org_child"},
	}
	repoMeta := &RepoMetadata{
		RepoID: "repo_1",
		OrgID:  "org_child",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_parent", OrgPath: "parent"},
			{OrgID: "org_child", OrgPath: "parent/child"},
		},
	}
	matchNil := EvaluateRuleBypassAuthority(ctx, "t_fail_closed", rs.Ruleset, teamRule, actor, nil, repoMeta, nil)
	if matchNil.Allowed {
		t.Fatalf("EvaluateRuleBypassAuthority with teamDir==nil must fail closed, got %+v", matchNil)
	}

	// Evaluation time with lookup error must fail CLOSED.
	matchErr := EvaluateRuleBypassAuthority(ctx, "t_fail_closed", rs.Ruleset, teamRule, actor, nil, repoMeta, failingTeamDirectory{err: errors.New("auth down")})
	if matchErr.Allowed {
		t.Fatalf("EvaluateRuleBypassAuthority with teamDir error must fail closed, got %+v", matchErr)
	}
}

func TestBypass_HTTPTeamDirectory_AuthIntegration_ChildOrgRejected(t *testing.T) {
	t.Parallel()

	const tenantID = "t_http_teamdir"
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
	parentOrg, err := authSvc.CreateOrganization(ctx, owner.ID, auth.CreateOrganizationRequest{
		Slug:        "parent",
		DisplayName: "Parent Org",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(parent): %v", err)
	}
	childOrg, err := authSvc.CreateOrganization(ctx, owner.ID, auth.CreateOrganizationRequest{
		Slug:        "child",
		DisplayName: "Child Org",
		ParentID:    parentOrg.ID,
	})
	if err != nil {
		t.Fatalf("CreateOrganization(child): %v", err)
	}
	parentTeam, err := authSvc.CreateOrgTeam(ctx, owner.ID, parentOrg.ID, auth.CreateOrgTeamRequest{
		Slug: "release-eng",
		Name: "Release Eng",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(parent): %v", err)
	}
	childTeam, err := authSvc.CreateOrgTeam(ctx, owner.ID, childOrg.ID, auth.CreateOrgTeamRequest{
		Slug: "child-team",
		Name: "Child Team",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(child): %v", err)
	}

	// Create a team in another tenant to verify tenant isolation.
	otherCtx := tenant.WithTenant(context.Background(), "t_other_tenant")
	otherOwner, err := authSvc.CreatePrincipal(otherCtx, auth.CreatePrincipalRequest{
		Username:      "bob",
		Email:         "bob@other.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(other): %v", err)
	}
	otherOrg, err := authSvc.CreateOrganization(otherCtx, otherOwner.ID, auth.CreateOrganizationRequest{
		Slug:        "other",
		DisplayName: "Other Org",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(other): %v", err)
	}
	otherTeam, err := authSvc.CreateOrgTeam(otherCtx, otherOwner.ID, otherOrg.ID, auth.CreateOrgTeamRequest{
		Slug: "other-team",
		Name: "Other Team",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(other): %v", err)
	}

	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authSrv.Close()

	httpTeamDir := NewHTTPTeamDirectory(authSrv.URL, authSrv.Client())

	// Direct lookups via HTTPTeamDirectory.
	gotParentOrg, err := httpTeamDir.GetTeamOwnerOrgID(ctx, tenantID, parentTeam.ID)
	if err != nil || gotParentOrg != parentOrg.ID {
		t.Fatalf("GetTeamOwnerOrgID(parentTeam) = (%q, %v), want (%q, nil)", gotParentOrg, err, parentOrg.ID)
	}
	gotChildOrg, err := httpTeamDir.GetTeamOwnerOrgID(ctx, tenantID, childTeam.ID)
	if err != nil || gotChildOrg != childOrg.ID {
		t.Fatalf("GetTeamOwnerOrgID(childTeam) = (%q, %v), want (%q, nil)", gotChildOrg, err, childOrg.ID)
	}
	if _, err := httpTeamDir.GetTeamOwnerOrgID(ctx, tenantID, otherTeam.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant GetTeamOwnerOrgID: got %v, want ErrNotFound", err)
	}

	// Wire HTTPTeamDirectory into Gate service.
	store := NewMemoryStore()
	repoDir := NewMemoryRepoDirectory()
	repoDir.UpsertOrgAncestors(tenantID, parentOrg.ID, []OrgAncestor{{OrgID: parentOrg.ID, OrgPath: "parent"}})
	repoDir.UpsertOrgAncestors(tenantID, childOrg.ID, []OrgAncestor{
		{OrgID: parentOrg.ID, OrgPath: "parent"},
		{OrgID: childOrg.ID, OrgPath: "parent/child"},
	})
	svc := NewService(store,
		WithRepoDirectory(repoDir),
		WithTeamDirectory(httpTeamDir),
		WithBypassEnabled(true),
	)

	// Child-org team MUST be rejected at save time on parent-org ruleset (422 INVALID_ACTOR_SCOPE).
	_, err = svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        parentOrg.ID,
		Name:           "Parent Ruleset Rejects Child Team",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorTeam, ActorRef: childTeam.ID, BypassMode: BypassModePullRequestOnly},
		},
		Rules: []RulesetRule{
			{ID: "rr_child_reject", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`)},
		},
	})
	var conflictErr *RulesetConflictError
	if !errors.As(err, &conflictErr) || conflictErr.Code != "INVALID_ACTOR_SCOPE" {
		t.Fatalf("CreateRuleset with child-org team on parent ruleset: got %v, want 422 INVALID_ACTOR_SCOPE", err)
	}

	// Parent-org team MUST be accepted at save time on parent-org ruleset.
	parentRS, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        parentOrg.ID,
		Name:           "Parent Ruleset Accepts Parent Team",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorTeam, ActorRef: parentTeam.ID, BypassMode: BypassModeAlways},
		},
		Rules: []RulesetRule{
			{ID: "rr_parent_ok", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`)},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset with parent-org team failed: %v", err)
	}

	// Evaluation time: child-org team rejected, parent-org team allowed.
	repoMeta := &RepoMetadata{
		RepoID: "repo_1",
		OrgID:  childOrg.ID,
		OrgAncestors: []OrgAncestor{
			{OrgID: parentOrg.ID, OrgPath: "parent"},
			{OrgID: childOrg.ID, OrgPath: "parent/child"},
		},
	}
	childRule := RulesetRule{
		ID:           "rr_eval_child",
		RuleType:     RulePullRequestApprovals,
		BypassPolicy: BypassPolicyOverride,
		BypassActors: []BypassActor{{ActorType: BypassActorTeam, ActorRef: childTeam.ID, BypassMode: BypassModeAlways}},
	}
	childActor := &PrincipalFact{
		PrincipalID:    "usr_child",
		ActorKind:      "human",
		TeamIDs:        []string{childTeam.ID},
		OrgAncestorIDs: []string{parentOrg.ID, childOrg.ID},
	}
	if m := EvaluateRuleBypassAuthority(ctx, tenantID, parentRS.Ruleset, childRule, childActor, nil, repoMeta, httpTeamDir); m.Allowed {
		t.Fatalf("child-org team must be rejected at eval time for parent-org ruleset, got %+v", m)
	}

	parentActor := &PrincipalFact{
		PrincipalID:    "usr_parent",
		ActorKind:      "human",
		TeamIDs:        []string{parentTeam.ID},
		OrgAncestorIDs: []string{parentOrg.ID, childOrg.ID},
	}
	if m := EvaluateRuleBypassAuthority(ctx, tenantID, parentRS.Ruleset, parentRS.Ruleset.Rules[0], parentActor, nil, repoMeta, httpTeamDir); !m.Allowed {
		t.Fatalf("parent-org team must be allowed at eval time for parent-org ruleset, got %+v", m)
	}
}

func setupQueueBypassRuleset(t *testing.T, f *bypassTestFixture) *Ruleset {
	t.Helper()
	mqEnabled := true
	if _, err := f.svc.SetBranchPolicy(f.ctx, SetBranchPolicyInput{
		RepoID:            f.repoID,
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "ci/test", AppID: RunSourceID}},
		MergeQueueEnabled: &mqEnabled,
	}); err != nil {
		t.Fatalf("SetBranchPolicy: %v", err)
	}
	existingRS, _ := f.svc.ListRulesets(f.ctx, RulesetScopeRepo, f.repoID)
	for _, rs := range existingRS {
		_ = f.svc.DeleteRuleset(f.ctx, RulesetScopeRepo, f.repoID, rs.ID, rs.PolicyVersion)
	}
	res, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        f.repoID,
		Name:           "Queue + Approvals + Checks",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{
				ID:           "rr_q_appr",
				RuleType:     RulePullRequestApprovals,
				Params:       json.RawMessage(`{"min_approvals":1}`),
				BypassPolicy: BypassPolicyOverride,
				BypassActors: []BypassActor{
					{ActorType: BypassActorTeam, ActorRef: "team_parent", BypassMode: BypassModePullRequestOnly},
				},
			},
			{
				ID:           "rr_q_checks",
				RuleType:     RuleRequiredStatusChecks,
				Params:       json.RawMessage(`{"checks":[{"check_name":"ci/test","app_id":"stravin-run","workflow_source":"target_branch","runner_pool_class":"trusted"}]}`),
				BypassPolicy: BypassPolicyNone,
			},
			{
				ID:           "rr_q_mq",
				RuleType:     RuleMergeQueue,
				Params:       json.RawMessage(`{"max_batch_size":5}`),
				BypassPolicy: BypassPolicyOverride,
				BypassActors: []BypassActor{
					{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}
	return res.Ruleset
}

func TestBypass_EnqueueAcceptsMergeBoxDigestWhenQueueAndChecksFail(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)
	setupQueueBypassRuleset(t, f)

	// Clear checks on head_222 so BOTH required_status_checks AND merge_queue fail during merge-box evaluate.
	delete(f.checks.checks, "head_222")

	// Merge-box evaluate (IsQueueLand defaults to false).
	mergeBoxEval, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_release",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(merge-box): %v", err)
	}
	if len(mergeBoxEval.FailingRuleIDs) != 3 {
		t.Fatalf("expected 3 failing rules (approvals, checks, merge_queue), got %v", mergeBoxEval.FailingRuleIDs)
	}

	// Tampered digest MUST still be rejected with 409 POLICY_DIGEST_STALE.
	_, err = f.svc.EnqueuePR(f.ctx, EnqueuePRInput{
		RepoID:                f.repoID,
		TargetBranch:          "main",
		PullRequestID:         "pr_1",
		HeadCommitOID:         "head_222",
		TreeOID:               "tree_222",
		EnqueuedBy:            "usr_release",
		BypassRuleIDs:         []string{"rr_q_appr"},
		BypassReason:          "Sev-1 hotfix",
		EvaluatedPolicyDigest: "epd_tampered_digest",
	})
	var mergeErr *MergeAPIError
	if !errors.As(err, &mergeErr) || mergeErr.Code != "POLICY_DIGEST_STALE" {
		t.Fatalf("tampered digest on EnqueuePR: got %v, want 409 POLICY_DIGEST_STALE", err)
	}

	// Merge-box digest MUST be accepted directly by EnqueuePR for Bypass & Enqueue.
	entry, err := f.svc.EnqueuePR(f.ctx, EnqueuePRInput{
		RepoID:                f.repoID,
		TargetBranch:          "main",
		PullRequestID:         "pr_1",
		HeadCommitOID:         "head_222",
		TreeOID:               "tree_222",
		EnqueuedBy:            "usr_release",
		BypassRuleIDs:         []string{"rr_q_appr"},
		BypassReason:          "Sev-1 hotfix with merge-box digest",
		EvaluatedPolicyDigest: mergeBoxEval.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("EnqueuePR with merge-box digest failed: %v", err)
	}
	if entry.State != EntryStateTesting || len(entry.BypassRulesetVersions) == 0 {
		t.Fatalf("expected TESTING entry with BypassRulesetVersions snapshot, got state=%s versions=%+v", entry.State, entry.BypassRulesetVersions)
	}
}

func TestBypass_QueueLandRejectsPolicyEditWhileQueued(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)
	rs := setupQueueBypassRuleset(t, f)

	// Clear checks on head_222 and enqueue using merge-box evaluate digest.
	delete(f.checks.checks, "head_222")
	mergeBoxEval, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_release",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}
	entry, err := f.svc.EnqueuePR(f.ctx, EnqueuePRInput{
		RepoID:                f.repoID,
		TargetBranch:          "main",
		PullRequestID:         "pr_1",
		HeadCommitOID:         "head_222",
		TreeOID:               "tree_222",
		EnqueuedBy:            "usr_release",
		BypassRuleIDs:         []string{"rr_q_appr"},
		BypassReason:          "Sev-1 hotfix",
		EvaluatedPolicyDigest: mergeBoxEval.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("EnqueuePR: %v", err)
	}

	// Edit the ruleset (bumping policy_version) while the bypassed PR is waiting in the queue!
	editedName := rs.Name + " (Edited)"
	_, err = f.svc.UpdateRuleset(f.ctx, UpdateRulesetInput{
		ScopeType:       RulesetScopeRepo,
		ScopeID:         f.repoID,
		RulesetID:       rs.ID,
		ExpectedVersion: rs.PolicyVersion,
		Name:            &editedName,
	})
	if err != nil {
		t.Fatalf("UpdateRuleset: %v", err)
	}

	// Speculative CI passes, triggering queue-land DecideAndLand -> MUST reject with 409 POLICY_DIGEST_STALE.
	batch, _, err := f.svc.GetSpeculativeBatch(f.ctx, entry.SpeculativeBatchID)
	if err != nil {
		t.Fatalf("GetSpeculativeBatch: %v", err)
	}
	f.checks.checks[batch.SpeculativeCommitOID] = []CommitCheckFact{
		{
			CheckName:       "ci/test",
			AppID:           RunSourceID,
			RunnerPool:      DefaultGatePool,
			RunnerPoolClass: DefaultGatePool,
			WorkflowSource:  "target_branch",
			Conclusion:      "SUCCESS",
		},
	}
	_, err = f.svc.RecordVerdict(f.ctx, RecordVerdictInput{
		RepoID:        f.repoID,
		QueueEntryID:  entry.ID,
		BatchRunID:    batch.BatchRunID,
		CommitOID:     batch.SpeculativeCommitOID,
		TreeOID:       batch.SpeculativeTreeOID,
		PolicyVersion: batch.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "ci/test",
		Conclusion:    VerdictPassed,
	})
	var mergeErr *MergeAPIError
	if !errors.As(err, &mergeErr) || mergeErr.Code != "POLICY_DIGEST_STALE" || mergeErr.HTTPStatus != 409 {
		t.Fatalf("queue-land after ruleset policy_version bump: got %v, want 409 POLICY_DIGEST_STALE", err)
	}
}
