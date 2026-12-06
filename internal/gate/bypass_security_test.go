package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type bypassStubEligibility struct {
	calls     atomic.Int64
	snapshots map[string]*PREvaluationFacts
}

func (s *bypassStubEligibility) GetLivePREligibility(_ context.Context, _, _, prID, _, _ string) (*PREvaluationFacts, error) {
	s.calls.Add(1)
	pf, ok := s.snapshots[prID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *pf
	return &cp, nil
}

func (s *bypassStubEligibility) BatchGetLivePREligibility(ctx context.Context, tenantID, repoID string, items []BatchEligibilityRequestItem, actorID string) ([]*PREvaluationFacts, error) {
	out := make([]*PREvaluationFacts, 0, len(items))
	for _, it := range items {
		pf, err := s.GetLivePREligibility(ctx, tenantID, repoID, it.PullRequestID, it.HeadOID, actorID)
		if err != nil {
			return nil, err
		}
		out = append(out, pf)
	}
	return out, nil
}

type bypassStubChecks struct {
	checks map[string][]CommitCheckFact
	rev    int64
}

func (s *bypassStubChecks) GetCommitChecks(_ context.Context, _, _, commitOID string) ([]CommitCheckFact, int64, error) {
	return s.checks[commitOID], s.rev, nil
}

type bypassStubAuth struct {
	facts map[string]PrincipalFact
}

func (s *bypassStubAuth) ResolvePrincipalsForRepo(_ context.Context, _, _ string, principalIDs []string) (map[string]PrincipalFact, error) {
	out := make(map[string]PrincipalFact, len(principalIDs))
	for _, id := range principalIDs {
		if pf, ok := s.facts[id]; ok {
			out[id] = pf
		}
	}
	return out, nil
}

type bypassTestFixture struct {
	ctx       context.Context
	tenantID  string
	repoID    string
	store     *MemoryStore
	repoDir   *MemoryRepoDirectory
	teamDir   *MemoryTeamDirectory
	core      *LocalCoreClient
	elig      *bypassStubEligibility
	checks    *bypassStubChecks
	auth      *bypassStubAuth
	evalCache *MemoryEvalCache
	pub       *spyBypassEventPublisher
	appender  *AuditAppender
	svc       *Service
}

type spyBypassEventPublisher struct {
	mu        sync.Mutex
	envelopes []events.Envelope
}

func (p *spyBypassEventPublisher) Publish(_ context.Context, _ string, env events.Envelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.envelopes = append(p.envelopes, env)
	return nil
}

func (p *spyBypassEventPublisher) byType(eventType string) []events.Envelope {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []events.Envelope
	for _, e := range p.envelopes {
		if e.EventType == eventType {
			out = append(out, e)
		}
	}
	return out
}

func newBypassTestFixture(t *testing.T, bypassEnabled bool) *bypassTestFixture {
	t.Helper()
	tenantID := "t_bypass"
	repoID := "repo_1"
	ctx := tenant.WithTenant(context.Background(), tenantID)

	store := NewMemoryStore()
	repoDir := NewMemoryRepoDirectory()
	teamDir := NewMemoryTeamDirectory()
	core := NewLocalCoreClient()
	core.SetBranchHead(tenantID, repoID, "main", "base_111")

	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      tenantID,
		RepoID:        repoID,
		FullPath:      "acme/eng/payments/repo_1",
		DefaultBranch: "main",
		OrgID:         "org_child",
		OrgPath:       "acme/eng/payments",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_root", OrgPath: "acme", Depth: 0},
			{OrgID: "org_parent", OrgPath: "acme/eng", Depth: 1},
			{OrgID: "org_child", OrgPath: "acme/eng/payments", Depth: 2},
		},
	})
	teamDir.SetTeamOwner(tenantID, "team_root", "org_root")
	teamDir.SetTeamOwner(tenantID, "team_parent", "org_parent")
	teamDir.SetTeamOwner(tenantID, "team_child", "org_child")
	teamDir.SetTeamOwner(tenantID, "team_other", "org_unrelated")

	elig := &bypassStubEligibility{
		snapshots: map[string]*PREvaluationFacts{
			"pr_1": {
				PullRequestID:  "pr_1",
				PRNumber:       1,
				RepoID:         repoID,
				TargetRef:      "refs/heads/main",
				BaseCommitOID:  "base_111",
				HeadCommitOID:  "head_222",
				AuthorID:       "usr_author",
				InitiatorID:    "usr_initiator",
				LastPusherID:   "usr_pusher",
				ReviewStateRev: 1,
			},
		},
	}
	checks := &bypassStubChecks{
		checks: map[string][]CommitCheckFact{
			"head_222": {
				{
					CheckName:       "ci/test",
					AppID:           RunSourceID,
					RunnerPool:      "protected",
					RunnerPoolClass: "protected",
					WorkflowSource:  "target_branch",
					Conclusion:      "SUCCESS",
				},
			},
		},
		rev: 1,
	}
	auth := &bypassStubAuth{
		facts: map[string]PrincipalFact{
			"usr_root_owner": {
				PrincipalID:    "usr_root_owner",
				ActorKind:      "human",
				RepoRole:       "owner",
				OrgRoles:       map[string]string{"org_root": "owner", "org_parent": "owner", "org_child": "owner"},
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"usr_parent_owner": {
				PrincipalID:    "usr_parent_owner",
				ActorKind:      "human",
				RepoRole:       "owner",
				OrgRoles:       map[string]string{"org_parent": "owner", "org_child": "owner"},
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"usr_child_owner": {
				PrincipalID:    "usr_child_owner",
				ActorKind:      "human",
				RepoRole:       "owner",
				OrgRoles:       map[string]string{"org_child": "owner"},
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"usr_release": {
				PrincipalID:    "usr_release",
				ActorKind:      "human",
				RepoRole:       "maintainer",
				TeamIDs:        []string{"team_parent"},
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"usr_dev": {
				PrincipalID:    "usr_dev",
				ActorKind:      "human",
				RepoRole:       "write",
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"usr_author": {
				PrincipalID:    "usr_author",
				ActorKind:      "human",
				RepoRole:       "owner",
				OrgRoles:       map[string]string{"org_root": "owner", "org_parent": "owner", "org_child": "owner"},
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"usr_initiator": {
				PrincipalID:    "usr_initiator",
				ActorKind:      "human",
				RepoRole:       "owner",
				OrgRoles:       map[string]string{"org_root": "owner", "org_parent": "owner", "org_child": "owner"},
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"usr_pusher": {
				PrincipalID:    "usr_pusher",
				ActorKind:      "human",
				RepoRole:       "owner",
				OrgRoles:       map[string]string{"org_root": "owner", "org_parent": "owner", "org_child": "owner"},
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"agent_coder": {
				PrincipalID:    "agent_coder",
				ActorKind:      "agent",
				OnBehalfOf:     "usr_root_owner",
				RepoRole:       "write",
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
			"app_release_bot": {
				PrincipalID:    "app_release_bot",
				ActorKind:      "app",
				RepoRole:       "maintainer",
				OrgAncestorIDs: []string{"org_root", "org_parent", "org_child"},
			},
		},
	}

	evalCache := NewMemoryEvalCache(nil)
	pub := &spyBypassEventPublisher{}
	gateEvents := NewGateEventPublisher(pub)
	appender := NewAuditAppender(store, AuditAppenderConfig{
		Events: gateEvents,
	})
	t.Cleanup(func() { appender.Close() })

	opts := []ServiceOption{
		WithCoreClient(core),
		WithRepoDirectory(repoDir),
		WithTeamDirectory(teamDir),
		WithLiveEligibilityProvider(elig),
		WithCommitChecksProvider(checks),
		WithPrincipalFactProvider(auth),
		WithEvalCache(evalCache),
		WithEventPublisher(pub),
		WithTerminalAuditSink(appender),
		WithConfigAuditSink(appender),
		WithBypassEnabled(bypassEnabled),
	}
	svc := NewService(store, opts...)

	return &bypassTestFixture{
		ctx:       ctx,
		tenantID:  tenantID,
		repoID:    repoID,
		store:     store,
		repoDir:   repoDir,
		teamDir:   teamDir,
		core:      core,
		elig:      elig,
		checks:    checks,
		auth:      auth,
		evalCache: evalCache,
		pub:       pub,
		appender:  appender,
		svc:       svc,
	}
}

func TestBypass_FeatureFlagDefaultDisabled(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, false)
	if f.svc.BypassEnabled() {
		t.Fatalf("expected BypassEnabled() == false by default")
	}

	res, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        f.repoID,
		Name:           "Branch approvals",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
			{ActorType: BypassActorApp, ActorRef: "app_release_bot", BypassMode: BypassModeExempt, ExemptReason: "Release automation"},
		},
		Rules: []RulesetRule{
			{ID: "rr_appr", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`), BypassPolicy: BypassPolicyInherit},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	// 1. EvaluatePRPolicies reports BYPASS_NOT_ENABLED.
	evalOut, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_root_owner",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}
	ruleRes := evalOut.Rulesets[0].Rules[0]
	if ruleRes.ViewerCanBypass || ruleRes.NotBypassableReason == nil || *ruleRes.NotBypassableReason != "BYPASS_NOT_ENABLED" {
		t.Fatalf("expected viewer_can_bypass=false reason=BYPASS_NOT_ENABLED, got %+v", ruleRes)
	}

	// 2. Explicit bypass blocked with 422 BYPASS_NOT_AUTHORIZED.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassRuleIDs:         []string{res.Ruleset.Rules[0].ID},
		BypassReason:          "emergency",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if !errors.Is(err, ErrBypassNotAuthorized) {
		t.Fatalf("expected ErrBypassNotAuthorized when flag disabled, got %v", err)
	}

	// 3. Exempt app is ALSO blocked when rulesets.bypass_enabled is false.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		HeadOID:       "head_222",
		ActorID:       "app_release_bot",
	})
	if !errors.Is(err, ErrPolicyIneligible) {
		t.Fatalf("expected ErrPolicyIneligible for exempt app when flag disabled, got %v", err)
	}

	// 4. EnqueuePR with bypass is ALSO blocked when flag disabled.
	_, err = f.svc.EnqueuePR(f.ctx, EnqueuePRInput{
		RepoID:                f.repoID,
		TargetBranch:          "main",
		PullRequestID:         "pr_1",
		HeadCommitOID:         "head_222",
		EnqueuedBy:            "usr_root_owner",
		BypassRuleIDs:         []string{res.Ruleset.Rules[0].ID},
		BypassReason:          "emergency",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if !errors.Is(err, ErrBypassNotAuthorized) {
		t.Fatalf("expected ErrBypassNotAuthorized on EnqueuePR when flag disabled, got %v", err)
	}
}

func TestBypass_ActorScopeValidation_HTTPAndService(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)
	handler := NewHandler(f.svc)

	// 1. repo_role on org ruleset -> HTTP 422 INVALID_ACTOR_SCOPE.
	body, _ := json.Marshal(CreateRulesetInput{
		Name:           "Org bad repo_role",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorRepoRole, ActorRef: "admin", BypassMode: BypassModeAlways},
		},
		Rules: []RulesetRule{{RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`)}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/orgs/org_parent/rulesets", bytes.NewReader(body))
	req.Header.Set(tenant.HeaderName, f.tenantID)
	req.Header.Set(rbac.ActorHeaderName, "usr_parent_owner")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("repo_role on org ruleset: status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	var errResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if errResp["code"] != "INVALID_ACTOR_SCOPE" {
		t.Fatalf("expected code INVALID_ACTOR_SCOPE, got %+v", errResp)
	}

	// 2. team owned by child org or unrelated org on parent org ruleset -> 422 INVALID_ACTOR_SCOPE.
	for _, badTeam := range []string{"team_child", "team_other", "team_missing"} {
		_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
			ScopeType:      RulesetScopeOrg,
			ScopeID:        "org_parent",
			Name:           "Org bad team " + badTeam,
			TargetCategory: RulesetCategoryBranch,
			Enforcement:    EnforcementActive,
			RepoSelector:   RepoSelector{MatchAll: true},
			RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
			Rules: []RulesetRule{
				{
					RuleType:     RulePullRequestApprovals,
					Params:       json.RawMessage(`{"min_approvals":1}`),
					BypassPolicy: BypassPolicyOverride,
					BypassActors: []BypassActor{{ActorType: BypassActorTeam, ActorRef: badTeam, BypassMode: BypassModePullRequestOnly}},
				},
			},
		})
		if !errors.Is(err, ErrInvalidActorScope) {
			t.Fatalf("team %s on org_parent: err = %v, want ErrInvalidActorScope", badTeam, err)
		}
	}

	// Team owned by owning org (org_parent) or ancestor org (org_root) -> allowed.
	if _, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_parent",
		Name:           "Org valid ancestor team",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorTeam, ActorRef: "team_root", BypassMode: BypassModePullRequestOnly},
			{ActorType: BypassActorTeam, ActorRef: "team_parent", BypassMode: BypassModePullRequestOnly},
		},
		Rules: []RulesetRule{{RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`)}},
	}); err != nil {
		t.Fatalf("valid ancestor teams failed: %v", err)
	}

	// 3. exempt restricted to app only + mandatory exempt_reason.
	for _, bad := range []BypassActor{
		{ActorType: BypassActorUser, ActorRef: "usr_root_owner", BypassMode: BypassModeExempt, ExemptReason: "not allowed"},
		{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeExempt, ExemptReason: "not allowed"},
		{ActorType: BypassActorApp, ActorRef: "app_release_bot", BypassMode: BypassModeExempt, ExemptReason: ""},
		{ActorType: BypassActorApp, ActorRef: "app_release_bot", BypassMode: BypassModeExempt, ExemptReason: strings.Repeat("x", MaxBypassReasonChars+1)},
		{ActorType: BypassActorApp, ActorRef: ServiceGatePrincipal, BypassMode: BypassModeAlways},
		{ActorType: BypassActorUser, ActorRef: ServiceGatePrincipal, BypassMode: BypassModePullRequestOnly},
	} {
		_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
			ScopeType:           RulesetScopeRepo,
			ScopeID:             f.repoID,
			Name:                "Bad actor " + string(bad.ActorType) + "_" + bad.ActorRef,
			TargetCategory:      RulesetCategoryBranch,
			Enforcement:         EnforcementActive,
			RefSelector:         RefSelector{Include: []string{"refs/heads/main"}},
			DefaultBypassActors: []BypassActor{bad},
			Rules:               []RulesetRule{{RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`)}},
		})
		if !errors.Is(err, ErrInvalidActorScope) {
			t.Fatalf("bad actor %+v: err = %v, want ErrInvalidActorScope", bad, err)
		}
	}
}

func TestBypass_PerRulePolicyInheritOverrideNone(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)
	meta, _ := f.repoDir.GetRepoMetadata(f.ctx, f.tenantID, f.repoID)

	rs := &Ruleset{
		ID:        "rs_pol",
		TenantID:  f.tenantID,
		ScopeType: RulesetScopeRepo,
		ScopeID:   f.repoID,
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
		},
		Rules: []RulesetRule{
			{ID: "rr_inherit", RuleType: RulePullRequestApprovals, BypassPolicy: BypassPolicyInherit},
			{
				ID:           "rr_override",
				RuleType:     RulePullRequestApprovals,
				BypassPolicy: BypassPolicyOverride,
				BypassActors: []BypassActor{{ActorType: BypassActorTeam, ActorRef: "team_parent", BypassMode: BypassModePullRequestOnly}},
			},
			{ID: "rr_none", RuleType: RuleDeletion, BypassPolicy: BypassPolicyNone},
		},
	}

	rootOwner := f.auth.facts["usr_root_owner"]
	releaseEng := f.auth.facts["usr_release"]

	// inherit: rootOwner allowed, releaseEng denied.
	if m := EvaluateRuleBypassAuthority(f.ctx, f.tenantID, rs, rs.Rules[0], &rootOwner, nil, meta, f.teamDir); !m.Allowed {
		t.Fatalf("inherit: expected rootOwner allowed, got %+v", m)
	}
	if m := EvaluateRuleBypassAuthority(f.ctx, f.tenantID, rs, rs.Rules[0], &releaseEng, nil, meta, f.teamDir); m.Allowed {
		t.Fatalf("inherit: expected releaseEng denied, got %+v", m)
	}

	// override (replaces default): releaseEng allowed, rootOwner DENIED even though rootOwner is in default_bypass_actors!
	if m := EvaluateRuleBypassAuthority(f.ctx, f.tenantID, rs, rs.Rules[1], &releaseEng, nil, meta, f.teamDir); !m.Allowed {
		t.Fatalf("override: expected releaseEng allowed, got %+v", m)
	}
	if m := EvaluateRuleBypassAuthority(f.ctx, f.tenantID, rs, rs.Rules[1], &rootOwner, nil, meta, f.teamDir); m.Allowed {
		t.Fatalf("override must REPLACE default_bypass_actors; expected rootOwner denied, got %+v", m)
	}

	// none: nobody allowed, even rootOwner.
	if m := EvaluateRuleBypassAuthority(f.ctx, f.tenantID, rs, rs.Rules[2], &rootOwner, nil, meta, f.teamDir); m.Allowed || m.NotBypassableReason != "RULE_NON_BYPASSABLE" {
		t.Fatalf("none: expected non-bypassable, got %+v", m)
	}
}

func TestBypass_Security_ApprovalsBypassNeverBypassesDeletion(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)
	meta, _ := f.repoDir.GetRepoMetadata(f.ctx, f.tenantID, f.repoID)

	rs := &Ruleset{
		ID:          "rs_sec_del",
		TenantID:    f.tenantID,
		ScopeType:   RulesetScopeRepo,
		ScopeID:     f.repoID,
		Enforcement: EnforcementActive,
		Rules: []RulesetRule{
			{
				ID:           "rr_approvals",
				RuleType:     RulePullRequestApprovals,
				BypassPolicy: BypassPolicyOverride,
				BypassActors: []BypassActor{{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways}},
			},
			{
				ID:           "rr_deletion",
				RuleType:     RuleDeletion,
				BypassPolicy: BypassPolicyNone,
			},
		},
	}

	owner := f.auth.facts["usr_root_owner"]
	// Owner can bypass pull_request_approvals, NEVER deletion.
	if !EvaluateRuleBypassAuthority(f.ctx, f.tenantID, rs, rs.Rules[0], &owner, nil, meta, f.teamDir).Allowed {
		t.Fatalf("expected owner authorized for pull_request_approvals")
	}
	if EvaluateRuleBypassAuthority(f.ctx, f.tenantID, rs, rs.Rules[1], &owner, nil, meta, f.teamDir).Allowed {
		t.Fatalf("bypassing pull_request_approvals MUST NEVER bypass deletion")
	}

	// Per-rule intersection over {rr_approvals, rr_deletion} fails closed with blocking_rule_ids=[rr_deletion].
	digest := ComputeEvaluatedPolicyDigest([]*Ruleset{rs}, "base_111", "head_222", []string{"rr_approvals", "rr_deletion"})
	_, err := EvaluateBypassRequest(f.ctx, BypassEvalRequest{
		TenantID:              f.tenantID,
		BypassEnabled:         true,
		Rulesets:              []*Ruleset{rs},
		FailingRuleIDs:        []string{"rr_approvals", "rr_deletion"},
		EvaluatedPolicyDigest: digest,
		Actor:                 &owner,
		RepoMeta:              meta,
		TeamDir:               f.teamDir,
		BypassAllFailing:      true,
		AcknowledgedRuleIDs:   []string{"rr_approvals", "rr_deletion"},
		BypassReason:          "attempting bulk bypass",
		SubmittedDigest:       digest,
	})
	var mergeErr *MergeAPIError
	if !errors.As(err, &mergeErr) || mergeErr.Code != "BYPASS_NOT_AUTHORIZED" {
		t.Fatalf("expected 422 BYPASS_NOT_AUTHORIZED, got %v", err)
	}
	if len(mergeErr.BlockingRuleIDs) != 1 || mergeErr.BlockingRuleIDs[0] != "rr_deletion" {
		t.Fatalf("expected blocking_rule_ids=[rr_deletion], got %v", mergeErr.BlockingRuleIDs)
	}
}

func TestBypass_Security_ChildOrgOwnerCannotSatisfyParentOrgRole(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)

	_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_parent",
		Name:           "Parent Org Policy",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{
				ID:           "rr_parent_appr",
				RuleType:     RulePullRequestApprovals,
				Params:       json.RawMessage(`{"min_approvals":2}`),
				BypassPolicy: BypassPolicyOverride,
				BypassActors: []BypassActor{{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	evalOut, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_child_owner",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}
	if evalOut.Rulesets[0].Rules[0].ViewerCanBypass {
		t.Fatalf("child-org owner MUST NOT have viewer_can_bypass on parent org_role:owner rule")
	}

	// Child-org owner (even with repo_role=owner) MUST be rejected by DecideAndLand.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_child_owner",
		BypassRuleIDs:         []string{"rr_parent_appr"},
		BypassReason:          "child owner escalation attempt",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if !errors.Is(err, ErrBypassNotAuthorized) {
		t.Fatalf("child-org owner MUST fail parent org_role:owner bypass, got %v", err)
	}

	// Parent-org owner succeeds!
	res, err := f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_parent_owner",
		BypassRuleIDs:         []string{"rr_parent_appr"},
		BypassReason:          "Sev-1 incident INC-9001",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("parent-org owner should succeed: %v", err)
	}
	if res.EnforcedResult != EnforcedResultBypassed || len(res.BypassedRuleIDs) != 1 || res.BypassedRuleIDs[0] != "rr_parent_appr" {
		t.Fatalf("unexpected DecideAndLand result: %+v", res)
	}
}

func TestBypass_Security_AgentNeverInheritsOnBehalfOfHumanBypass(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)

	_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        f.repoID,
		Name:           "Human-only bypass",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{
				ID:           "rr_appr_human",
				RuleType:     RulePullRequestApprovals,
				Params:       json.RawMessage(`{"min_approvals":1}`),
				BypassPolicy: BypassPolicyOverride,
				BypassActors: []BypassActor{
					{ActorType: BypassActorUser, ActorRef: "usr_root_owner", BypassMode: BypassModeAlways},
					{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	evalOut, _ := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "agent_coder",
	})
	if evalOut.Rulesets[0].Rules[0].ViewerCanBypass {
		t.Fatalf("agent acting on_behalf_of human MUST NOT inherit human bypass")
	}

	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "agent_coder",
		BypassRuleIDs:         []string{"rr_appr_human"},
		BypassReason:          "agent attempting human bypass",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if !errors.Is(err, ErrBypassNotAuthorized) {
		t.Fatalf("agent MUST NOT inherit on_behalf_of bypass; got %v", err)
	}
}

func TestBypass_Security_AuthorInitiatorLastPusherGuard(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)

	_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        f.repoID,
		Name:           "Approvals with default author guard",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
		},
		Rules: []RulesetRule{
			{ID: "rr_appr_sod", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`), BypassPolicy: BypassPolicyInherit},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	evalOut, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_author",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}

	// All three (PR author, agent PR initiator, last pusher) have org_role:owner + always,
	// yet MUST be blocked with 422 BYPASS_DISALLOWED_FOR_AUTHOR.
	for _, blockedActor := range []string{"usr_author", "usr_initiator", "usr_pusher"} {
		_, err := f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
			RepoID:                f.repoID,
			PullRequestID:         "pr_1",
			TargetRef:             "refs/heads/main",
			HeadOID:               "head_222",
			ActorID:               blockedActor,
			BypassRuleIDs:         []string{"rr_appr_sod"},
			BypassReason:          "trying to self-bypass",
			EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
		})
		var mergeErr *MergeAPIError
		if !errors.As(err, &mergeErr) || !errors.Is(err, ErrBypassDisallowedAuthor) || mergeErr.Code != "BYPASS_DISALLOWED_FOR_AUTHOR" {
			t.Fatalf("actor %s: expected 422 BYPASS_DISALLOWED_FOR_AUTHOR, got %v", blockedActor, err)
		}
	}

	// Independent owner (not author/initiator/last_pusher) succeeds.
	res, err := f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassRuleIDs:         []string{"rr_appr_sod"},
		BypassReason:          "independent owner break-glass",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("independent owner should succeed: %v", err)
	}
	if res.EnforcedResult != EnforcedResultBypassed {
		t.Fatalf("EnforcedResult = %q, want BYPASSED", res.EnforcedResult)
	}
}

func TestBypass_DigestStaleAndReasonValidation(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)

	_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        f.repoID,
		Name:           "Digest and reason policy",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
		},
		Rules: []RulesetRule{
			{ID: "rr_appr_dr", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`), BypassPolicy: BypassPolicyInherit},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	evalOut, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_root_owner",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}

	// 1. Stale digest on bypass_rule_ids[] -> 409 POLICY_DIGEST_STALE.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassRuleIDs:         []string{"rr_appr_dr"},
		BypassReason:          "hotfix",
		EvaluatedPolicyDigest: "epd_stale_0000",
	})
	var mergeErr *MergeAPIError
	if !errors.As(err, &mergeErr) || mergeErr.HTTPStatus != http.StatusConflict || mergeErr.Code != "POLICY_DIGEST_STALE" {
		t.Fatalf("stale digest (bypass_rule_ids): got %v, want 409 POLICY_DIGEST_STALE", err)
	}

	// 2. Stale digest on bypass_all_failing + acknowledged_rule_ids[] -> 409 POLICY_DIGEST_STALE.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassAllFailing:      true,
		AcknowledgedRuleIDs:   []string{"rr_appr_dr"},
		BypassReason:          "hotfix",
		EvaluatedPolicyDigest: "epd_stale_0000",
	})
	if !errors.Is(err, ErrPolicyDigestStale) {
		t.Fatalf("stale digest (bypass_all_failing): got %v, want ErrPolicyDigestStale", err)
	}

	// 3. bypass_all_failing with missing acknowledged_rule_ids -> 409 POLICY_DIGEST_STALE.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassAllFailing:      true,
		AcknowledgedRuleIDs:   nil,
		BypassReason:          "hotfix",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if !errors.Is(err, ErrPolicyDigestStale) {
		t.Fatalf("missing acknowledged_rule_ids: got %v, want ErrPolicyDigestStale", err)
	}

	// 4. Missing bypass_reason -> 422 BYPASS_REASON_REQUIRED.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassRuleIDs:         []string{"rr_appr_dr"},
		BypassReason:          "   ",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if !errors.As(err, &mergeErr) || mergeErr.HTTPStatus != http.StatusUnprocessableEntity || mergeErr.Code != "BYPASS_REASON_REQUIRED" {
		t.Fatalf("missing reason: got %v, want 422 BYPASS_REASON_REQUIRED", err)
	}

	// 5. Over-length bypass_reason (> 1,000 chars) -> 422 BYPASS_REASON_REQUIRED.
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassRuleIDs:         []string{"rr_appr_dr"},
		BypassReason:          strings.Repeat("a", MaxBypassReasonChars+1),
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if !errors.Is(err, ErrBypassReasonRequired) {
		t.Fatalf("over-length reason: got %v, want ErrBypassReasonRequired", err)
	}

	// 6. Valid bypass_all_failing + acknowledged_rule_ids + 1,000-char reason + exact digest -> succeeds.
	res, err := f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassAllFailing:      true,
		AcknowledgedRuleIDs:   []string{"rr_appr_dr"},
		BypassReason:          strings.Repeat("b", MaxBypassReasonChars),
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("valid bypass_all_failing failed: %v", err)
	}
	if res.EnforcedResult != EnforcedResultBypassed || len(res.BypassedRuleIDs) != 1 || res.BypassedRuleIDs[0] != "rr_appr_dr" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestBypass_BypassAndEnqueue_Vs_BypassQueueAndMergeNow(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)

	// Configure legacy branch policy so merge queue is enabled on main with ci/test speculative check.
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

	// Remove auto-synced ruleset and create explicit layered ruleset with merge_queue + approvals + checks.
	existingRS, _ := f.svc.ListRulesets(f.ctx, RulesetScopeRepo, f.repoID)
	for _, rs := range existingRS {
		_ = f.svc.DeleteRuleset(f.ctx, RulesetScopeRepo, f.repoID, rs.ID, rs.PolicyVersion)
	}

	_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        f.repoID,
		Name:           "Queue + Approvals",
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
					{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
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

	// 1. usr_release (team_parent, NOT owner) tries Bypass Queue & Merge Now -> blocked on rr_q_mq!
	directEval, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_release",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(direct): %v", err)
	}
	_, err = f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_release",
		BypassAllFailing:      true,
		AcknowledgedRuleIDs:   directEval.FailingRuleIDs,
		BypassReason:          "trying to skip queue",
		EvaluatedPolicyDigest: directEval.EvaluatedPolicyDigest,
	})
	var mergeErr *MergeAPIError
	if !errors.As(err, &mergeErr) || mergeErr.Code != "BYPASS_NOT_AUTHORIZED" {
		t.Fatalf("usr_release skipping merge_queue: got %v, want BYPASS_NOT_AUTHORIZED", err)
	}

	// 2. usr_release uses Bypass & Enqueue -> waives rr_q_appr while keeping speculative CI running!
	queueEval, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_release",
		IsQueueLand:   true,
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(queue): %v", err)
	}
	entry, err := f.svc.EnqueuePR(f.ctx, EnqueuePRInput{
		RepoID:                f.repoID,
		TargetBranch:          "main",
		PullRequestID:         "pr_1",
		HeadCommitOID:         "head_222",
		TreeOID:               "tree_222",
		EnqueuedBy:            "usr_release",
		BypassRuleIDs:         []string{"rr_q_appr"},
		BypassReason:          "Sev-1 hotfix; still run speculative CI",
		EvaluatedPolicyDigest: queueEval.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("Bypass & Enqueue failed: %v", err)
	}
	if entry.State != EntryStateTesting || entry.SpeculativeBatchID == "" {
		t.Fatalf("expected enqueued entry in TESTING with speculative batch, got state=%s batch=%s", entry.State, entry.SpeculativeBatchID)
	}

	// Speculative CI runs on gate pool and passes -> queue lands via DecideAndLand with BYPASSED attribution!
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
	vRes, err := f.svc.RecordVerdict(f.ctx, RecordVerdictInput{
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
	if err != nil {
		t.Fatalf("RecordVerdict: %v", err)
	}
	if vRes.Action != "merged" {
		t.Fatalf("expected queue action=merged after speculative CI passed, got %+v", vRes)
	}

	// 3. usr_root_owner (has bypass authority on BOTH rr_q_mq and rr_q_appr) uses Bypass Queue & Merge Now!
	// Reset head for second PR.
	f.core.SetBranchHead(f.tenantID, f.repoID, "main", "base_222")
	f.elig.snapshots["pr_2"] = &PREvaluationFacts{
		PullRequestID:  "pr_2",
		PRNumber:       2,
		RepoID:         f.repoID,
		TargetRef:      "refs/heads/main",
		BaseCommitOID:  "base_222",
		HeadCommitOID:  "head_333",
		AuthorID:       "usr_author",
		ReviewStateRev: 1,
	}
	f.checks.checks["head_333"] = []CommitCheckFact{
		{
			CheckName:       "ci/test",
			AppID:           RunSourceID,
			RunnerPool:      "protected",
			RunnerPoolClass: "protected",
			WorkflowSource:  "target_branch",
			Conclusion:      "SUCCESS",
		},
	}
	ownerEval, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_2",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_222",
		HeadOID:       "head_333",
		ViewerID:      "usr_root_owner",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(owner): %v", err)
	}
	mergeNow, err := f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_2",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_333",
		ActorID:               "usr_root_owner",
		BypassRuleIDs:         []string{"rr_q_appr", "rr_q_mq"},
		BypassReason:          "Break-glass Bypass Queue & Merge Now",
		EvaluatedPolicyDigest: ownerEval.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("Bypass Queue & Merge Now failed for owner: %v", err)
	}
	if mergeNow.EnforcedResult != EnforcedResultBypassed || len(mergeNow.BypassedRuleIDs) != 2 {
		t.Fatalf("expected 2 bypassed rules (rr_q_appr, rr_q_mq), got %+v", mergeNow)
	}
}

func TestBypass_PerViewerOverlay_ZeroCachePollution(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)

	_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_parent",
		Name:           "Overlay Policy",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{
				ID:           "rr_ov_appr",
				RuleType:     RulePullRequestApprovals,
				Params:       json.RawMessage(`{"min_approvals":1}`),
				BypassPolicy: BypassPolicyOverride,
				BypassActors: []BypassActor{
					{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModePullRequestOnly},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	// Call 1 (cache miss): authorized viewer usr_parent_owner.
	out1, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:         f.repoID,
		PullRequestID:  "pr_1",
		TargetRef:      "refs/heads/main",
		BaseOID:        "base_111",
		HeadOID:        "head_222",
		ReviewStateRev: 1,
		ViewerID:       "usr_parent_owner",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(owner): %v", err)
	}
	r1 := out1.Rulesets[0].Rules[0]
	if !r1.ViewerCanBypass || r1.ViewerBypassAuthority == nil || r1.ViewerBypassAuthority.ActorType != "org_role" || r1.NotBypassableReason != nil {
		t.Fatalf("expected owner viewer_can_bypass=true, got %+v", r1)
	}

	// Verify shared Valkey/MemoryEvalCache contains ZERO viewer fields.
	rawCached, _, _, hit, _ := f.evalCache.Lookup(f.ctx, f.tenantID, f.repoID, "pr_1", "base_111", "head_222", 1)
	if !hit || rawCached == nil {
		t.Fatalf("expected cache entry to be stored")
	}
	if rawCached.Rulesets[0].Rules[0].ViewerCanBypass || rawCached.Rulesets[0].Rules[0].ViewerBypassAuthority != nil || rawCached.Rulesets[0].Rules[0].NotBypassableReason != nil {
		t.Fatalf("shared cache polluted with viewer bypass fields: %+v", rawCached.Rulesets[0].Rules[0])
	}

	// Call 2 (cache HIT): unauthorized viewer usr_dev -> 0 Review/Run RPCs!
	callsBefore := f.elig.calls.Load()
	out2, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:         f.repoID,
		PullRequestID:  "pr_1",
		TargetRef:      "refs/heads/main",
		BaseOID:        "base_111",
		HeadOID:        "head_222",
		ReviewStateRev: 1,
		ViewerID:       "usr_dev",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(dev): %v", err)
	}
	if f.elig.calls.Load() != callsBefore {
		t.Fatalf("expected 0 Review RPCs on cache hit, got %d", f.elig.calls.Load()-callsBefore)
	}
	r2 := out2.Rulesets[0].Rules[0]
	if r2.ViewerCanBypass || r2.NotBypassableReason == nil || *r2.NotBypassableReason != "ACTOR_NOT_AUTHORIZED" {
		t.Fatalf("expected dev viewer_can_bypass=false ACTOR_NOT_AUTHORIZED, got %+v", r2)
	}

	// Call 3 (cache HIT): PR author usr_author (who ALSO holds org_role:owner) -> blocked by author guard on cache HIT!
	out3, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:         f.repoID,
		PullRequestID:  "pr_1",
		TargetRef:      "refs/heads/main",
		BaseOID:        "base_111",
		HeadOID:        "head_222",
		ReviewStateRev: 1,
		ViewerID:       "usr_author",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(author): %v", err)
	}
	if f.elig.calls.Load() != callsBefore {
		t.Fatalf("expected 0 Review RPCs on author cache hit")
	}
	r3 := out3.Rulesets[0].Rules[0]
	if r3.ViewerCanBypass || r3.NotBypassableReason == nil || *r3.NotBypassableReason != "BYPASS_DISALLOWED_FOR_AUTHOR" {
		t.Fatalf("expected author viewer_can_bypass=false BYPASS_DISALLOWED_FOR_AUTHOR, got %+v", r3)
	}
}

func TestBypass_AuditAndAlerts_BypassedAndExempt(t *testing.T) {
	t.Parallel()
	f := newBypassTestFixture(t, true)

	_, err := f.svc.CreateRuleset(f.ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        f.repoID,
		Name:           "Audit Bypass & Exempt",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		DefaultBypassActors: []BypassActor{
			{ActorType: BypassActorOrgRole, ActorRef: "owner", BypassMode: BypassModeAlways},
			{ActorType: BypassActorApp, ActorRef: "app_release_bot", BypassMode: BypassModeExempt, ExemptReason: "Signed release bot automation"},
		},
		Rules: []RulesetRule{
			{ID: "rr_audit_appr", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":1}`), BypassPolicy: BypassPolicyInherit},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	// 1. Human BYPASSED merge -> persisted in gate.rule_evaluations + high-priority gate.rule.bypassed event.
	evalOut, err := f.svc.EvaluatePRPolicies(f.ctx, EvaluatePRPoliciesInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_222",
		ViewerID:      "usr_root_owner",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}
	bypassRes, err := f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:                f.repoID,
		PullRequestID:         "pr_1",
		TargetRef:             "refs/heads/main",
		HeadOID:               "head_222",
		ActorID:               "usr_root_owner",
		BypassRuleIDs:         []string{"rr_audit_appr"},
		BypassReason:          "Sev-1 incident INC-4411",
		EvaluatedPolicyDigest: evalOut.EvaluatedPolicyDigest,
	})
	if err != nil {
		t.Fatalf("DecideAndLand(bypass): %v", err)
	}
	if bypassRes.EnforcedResult != EnforcedResultBypassed {
		t.Fatalf("EnforcedResult = %q, want BYPASSED", bypassRes.EnforcedResult)
	}

	// 2. App EXEMPT merge (no explicit bypass flags needed!) -> persisted in gate.rule_evaluations + gate.rule.exempted event.
	f.core.SetBranchHead(f.tenantID, f.repoID, "main", bypassRes.MergedCommitOID)
	f.elig.snapshots["pr_exempt"] = &PREvaluationFacts{
		PullRequestID:  "pr_exempt",
		PRNumber:       9,
		RepoID:         f.repoID,
		TargetRef:      "refs/heads/main",
		BaseCommitOID:  bypassRes.MergedCommitOID,
		HeadCommitOID:  "head_999",
		AuthorID:       "usr_author",
		ReviewStateRev: 1,
	}
	exemptRes, err := f.svc.DecideAndLand(f.ctx, DecideAndLandInput{
		RepoID:        f.repoID,
		PullRequestID: "pr_exempt",
		TargetRef:     "refs/heads/main",
		HeadOID:       "head_999",
		ActorID:       "app_release_bot",
	})
	if err != nil {
		t.Fatalf("DecideAndLand(exempt): %v", err)
	}
	if exemptRes.EnforcedResult != EnforcedResultExempt || len(exemptRes.ExemptedRuleIDs) != 1 || exemptRes.ExemptedRuleIDs[0] != "rr_audit_appr" {
		t.Fatalf("unexpected exempt result: %+v", exemptRes)
	}

	// Flush async audit appender and verify gate.rule_evaluations rows & alerts.
	flushCtx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	if err := f.appender.Flush(flushCtx); err != nil {
		t.Fatalf("AuditAppender.Flush: %v", err)
	}

	var allRecs []*RuleEvaluationRecord
	for part := int16(0); part < 16; part++ {
		recs, listErr := f.store.ListRuleEvaluationsByChain(f.ctx, f.tenantID, f.repoID, part, 0, 50)
		if listErr != nil {
			t.Fatalf("ListRuleEvaluationsByChain: %v", listErr)
		}
		allRecs = append(allRecs, recs...)
	}
	if len(allRecs) != 2 {
		t.Fatalf("expected 2 chained gate.rule_evaluations rows, got %d", len(allRecs))
	}

	var foundBypassRow, foundExemptRow bool
	for _, rec := range allRecs {
		var parsed NormalizedRulesetResults
		if err := json.Unmarshal(rec.RulesetResultsJSON, &parsed); err != nil {
			t.Fatalf("unmarshal ruleset_results_json: %v", err)
		}
		if len(parsed.RuleOutcomes) != 1 {
			t.Fatalf("expected 1 rule outcome, got %d", len(parsed.RuleOutcomes))
		}
		ro := parsed.RuleOutcomes[0]
		if rec.DecisionID == bypassRes.DecisionID {
			foundBypassRow = true
			if rec.EnforcedResult != AuditEnforcedBypassed || !rec.BypassUsed {
				t.Fatalf("bypass row flags wrong: enforced=%s bypass_used=%v", rec.EnforcedResult, rec.BypassUsed)
			}
			if ro.Result != "BYPASSED" || ro.BypassActorID != "usr_root_owner" || ro.BypassActorType != "org_role" || ro.BypassMode != "always" || ro.BypassReason != "Sev-1 incident INC-4411" {
				t.Fatalf("unexpected bypass rule outcome attribution: %+v", ro)
			}
		}
		if rec.DecisionID == exemptRes.DecisionID {
			foundExemptRow = true
			if rec.EnforcedResult != AuditEnforcedExempt || !rec.ExemptUsed {
				t.Fatalf("exempt row flags wrong: enforced=%s exempt_used=%v", rec.EnforcedResult, rec.ExemptUsed)
			}
			if ro.Result != "EXEMPT" || ro.BypassActorID != "app_release_bot" || ro.BypassActorType != "app" || ro.BypassMode != "exempt" || ro.BypassReason != "Signed release bot automation" {
				t.Fatalf("unexpected exempt rule outcome attribution: %+v", ro)
			}
		}
	}
	if !foundBypassRow || !foundExemptRow {
		t.Fatalf("missing audit rows: foundBypass=%v foundExempt=%v", foundBypassRow, foundExemptRow)
	}

	// Verify high-priority gate.rule.bypassed and normal-priority gate.rule.exempted alerts fired.
	bypassEvents := f.pub.byType(EventRuleBypassed)
	if len(bypassEvents) != 1 {
		t.Fatalf("expected 1 gate.rule.bypassed event, got %d", len(bypassEvents))
	}
	var bp RuleBypassedEventPayload
	if err := json.Unmarshal(bypassEvents[0].Payload, &bp); err != nil {
		t.Fatalf("unmarshal RuleBypassedEventPayload: %v", err)
	}
	if bp.Priority != EventPriorityHigh || len(bp.BypassedRules) != 1 || bp.BypassedRules[0].BypassReason != "Sev-1 incident INC-4411" {
		t.Fatalf("unexpected rule.bypassed alert payload: %+v", bp)
	}

	exemptEvents := f.pub.byType(EventRuleExempted)
	if len(exemptEvents) != 1 {
		t.Fatalf("expected 1 gate.rule.exempted event, got %d", len(exemptEvents))
	}
	var ep RuleExemptedEventPayload
	if err := json.Unmarshal(exemptEvents[0].Payload, &ep); err != nil {
		t.Fatalf("unmarshal RuleExemptedEventPayload: %v", err)
	}
	if len(ep.ExemptedRules) != 1 || ep.ExemptedRules[0].BypassActorID != "app_release_bot" || ep.ExemptedRules[0].BypassReason != "Signed release bot automation" {
		t.Fatalf("unexpected rule.exempted alert payload: %+v", ep)
	}
}
