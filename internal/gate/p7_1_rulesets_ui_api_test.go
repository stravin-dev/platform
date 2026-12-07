package gate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type stubCodeOwnersHealthChecker struct {
	groups []string
}

func (s *stubCodeOwnersHealthChecker) FindUnsatisfiableCodeOwnersGroups(
	_ context.Context, _, _, _ string, _ []EffectiveCodeOwnersRule,
) ([]string, error) {
	return s.groups, nil
}

func TestEffectiveRules_MergeMethodConflictAndCodeOwnersUnsatisfiableWarnings(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	store := NewMemoryStore()
	repoDir := NewMemoryRepoDirectory()
	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "acme/eng/payments",
		FullPath:      "acme/eng/payments",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
	})

	svc := NewService(
		store,
		WithRepoDirectory(repoDir),
		WithCodeOwnersHealthChecker(&stubCodeOwnersHealthChecker{
			groups: []string{"@acme/empty-security-team"},
		}),
	)

	// 1. Create repo ruleset allowing only "merge" + CODEOWNERS review first.
	_, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "acme/eng/payments",
		Name:           "Repo Main Policy",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"main"}},
		Rules: []RulesetRule{
			{
				RuleType: RuleAllowedMergeMethods,
				Params:   json.RawMessage(`{"methods":["merge"]}`),
			},
			{
				RuleType: RuleCodeOwnersReview,
				Params:   json.RawMessage(`{"min_approvals_per_owner_group":1,"min_role":"maintainer"}`),
			},
		},
	})
	if err != nil {
		t.Fatalf("create repo ruleset: %v", err)
	}

	// 2. Parent org save succeeds (parents are never blocked by descendants) and requires squash only,
	//    producing an empty allowed_merge_methods intersection on acme/eng/payments!
	_, err = svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_acme",
		ScopePath:      "acme",
		Name:           "Root Org Linear Policy",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"~DEFAULT_BRANCH"}},
		Rules: []RulesetRule{
			{
				RuleType: RuleAllowedMergeMethods,
				Params:   json.RawMessage(`{"methods":["squash"]}`),
			},
		},
	})
	if err != nil {
		t.Fatalf("create root org ruleset: %v", err)
	}

	eff, err := svc.GetEffectiveRules(ctx, "acme/eng/payments", "main")
	if err != nil {
		t.Fatalf("GetEffectiveRules: %v", err)
	}
	if !eff.MergeMethodConflict || eff.MergeMethodConflictCode != "MERGE_METHOD_CONFLICT" {
		t.Fatalf("expected MERGE_METHOD_CONFLICT, got conflict=%v code=%q", eff.MergeMethodConflict, eff.MergeMethodConflictCode)
	}

	warningByCode := make(map[string]RulesetWarning)
	for _, w := range eff.Warnings {
		warningByCode[w.Code] = w
	}
	if _, ok := warningByCode["MERGE_METHOD_CONFLICT"]; !ok {
		t.Fatalf("expected MERGE_METHOD_CONFLICT warning in warnings, got %+v", eff.Warnings)
	}
	coWarn, ok := warningByCode["CODEOWNERS_GROUP_UNSATISFIABLE"]
	if !ok {
		t.Fatalf("expected CODEOWNERS_GROUP_UNSATISFIABLE warning in warnings, got %+v", eff.Warnings)
	}
	if len(coWarn.UnsatisfiableGroups) != 1 || coWarn.UnsatisfiableGroups[0] != "@acme/empty-security-team" {
		t.Fatalf("unexpected unsatisfiable_groups: %+v", coWarn.UnsatisfiableGroups)
	}
}

func TestRulesets_IncludeInheritedAndShadowImpact(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	store := NewMemoryStore()
	repoDir := NewMemoryRepoDirectory()
	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "acme/eng/payments",
		FullPath:      "acme/eng/payments",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
	})

	svc := NewService(store, WithRepoDirectory(repoDir))

	// Create root-org Push ruleset (active) and repo Branch ruleset (evaluate).
	rootRes, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_acme",
		ScopePath:      "acme",
		Name:           "Root Push Guard",
		TargetCategory: RulesetCategoryPush,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		Rules: []RulesetRule{
			{
				RuleType: RuleFileExtensionRestriction,
				Params:   json.RawMessage(`{"extensions":[".pem",".key"]}`),
			},
		},
	})
	if err != nil {
		t.Fatalf("create root push ruleset: %v", err)
	}

	evalRes, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "acme/eng/payments",
		Name:           "Shadow Approvals Policy",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementEvaluate,
		RefSelector:    RefSelector{Include: []string{"main"}},
		Rules: []RulesetRule{
			{
				RuleType: RulePullRequestApprovals,
				Params:   json.RawMessage(`{"min_approvals":2,"min_role":"maintainer"}`),
			},
		},
	})
	if err != nil {
		t.Fatalf("create evaluate ruleset: %v", err)
	}

	// Seed 3 terminal rule evaluations: 2 would have been blocked by evalRes, 1 passed.
	now := time.Now().UTC()
	appender := NewAuditAppender(store, AuditAppenderConfig{
		LeaseOwner:    "test-shadow-worker",
		MaxBatchSize:  10,
		FlushInterval: 5 * time.Millisecond,
	})
	defer appender.Close()
	for i, tc := range []struct {
		id     string
		dec    string
		prNum  int64
		result string
		shadow ShadowResult
	}{
		{"ev_1", "dec_1", 101, "EVALUATE_FAILED", ShadowResultEvaluateFailed},
		{"ev_2", "dec_2", 102, "PASSED", ShadowResultEvaluatePassed},
		{"ev_3", "dec_3", 103, "FAILED", ShadowResultEvaluateFailed},
	} {
		payload, _ := json.Marshal(NormalizedRulesetResults{
			Rulesets: []AuditRulesetRef{
				{RulesetID: evalRes.Ruleset.ID, PolicyVersion: 1, Enforcement: EnforcementEvaluate},
			},
			RuleOutcomes: []AuditRuleOutcome{
				{
					RuleID:    evalRes.Ruleset.Rules[0].ID,
					RulesetID: evalRes.Ruleset.ID,
					RuleType:  string(RulePullRequestApprovals),
					Result:    tc.result,
				},
			},
		})
		if err := appender.EnqueueRuleEvaluation(ctx, &RuleEvaluationRecord{
			TenantID:           "acme",
			ID:                 tc.id,
			OrgID:              "org_eng",
			RepoID:             "acme/eng/payments",
			TargetCategory:     RulesetCategoryBranch,
			TargetRef:          "refs/heads/main",
			EventKind:          AuditEventPRMerge,
			DecisionID:         tc.dec,
			Source:             AuditSourceGate,
			PullRequestID:      "pr_" + tc.dec,
			PRNumber:           tc.prNum,
			HeadCommitOID:      "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111",
			ActorID:            "usr_dev",
			ActorKind:          AuditActorHuman,
			EnforcedResult:     AuditEnforcedPassed,
			ShadowResult:       tc.shadow,
			RulesetResultsJSON: payload,
			OccurredAt:         now.Add(time.Duration(i) * time.Second),
		}, nil); err != nil {
			t.Fatalf("enqueue eval %s: %v", tc.id, err)
		}
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("flush audit appender: %v", err)
	}

	h := NewHandler(svc)

	// 1. Test include_inherited=true on repo rulesets list.
	req := httptest.NewRequest(http.MethodGet, "/v1/repos/acme%2Feng%2Fpayments/rulesets?include_inherited=true", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(rbac.ActorHeaderName, "usr_admin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list include_inherited status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Rulesets          []*Ruleset `json:"rulesets"`
		InheritedRulesets []*Ruleset `json:"inherited_rulesets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list resp: %v", err)
	}
	if len(listResp.Rulesets) != 1 || listResp.Rulesets[0].ID != evalRes.Ruleset.ID {
		t.Fatalf("unexpected own rulesets: %+v", listResp.Rulesets)
	}
	if len(listResp.InheritedRulesets) != 1 || listResp.InheritedRulesets[0].ID != rootRes.Ruleset.ID {
		t.Fatalf("expected 1 inherited root ruleset, got %+v", listResp.InheritedRulesets)
	}

	// 2. Test GET /v1/repos/{repo_id}/rulesets/{ruleset_id}/shadow-impact?last=50
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/acme%2Feng%2Fpayments/rulesets/"+evalRes.Ruleset.ID+"/shadow-impact?last=50", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(rbac.ActorHeaderName, "usr_admin")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("shadow-impact status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var impact ShadowImpactResult
	if err := json.Unmarshal(rec.Body.Bytes(), &impact); err != nil {
		t.Fatalf("decode shadow-impact: %v", err)
	}
	if impact.TotalEvaluated != 3 || impact.WouldHaveBlocked != 2 {
		t.Fatalf("shadow-impact got total=%d blocked=%d, want 3 / 2", impact.TotalEvaluated, impact.WouldHaveBlocked)
	}
	if len(impact.BlockedDecisions) != 2 {
		t.Fatalf("expected 2 blocked decisions, got %d", len(impact.BlockedDecisions))
	}
}
