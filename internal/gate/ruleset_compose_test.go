package gate

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return b
}

func boolPtr(b bool) *bool { return &b }

func TestComposeEffectiveRules_RootParentRepoLayering(t *testing.T) {
	t.Parallel()

	rootRS := &Ruleset{
		ID:             "rs_root",
		TenantID:       "t1",
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_root",
		ScopePath:      "acme",
		Name:           "Root Baseline",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		PolicyVersion:  2,
		RefSelector:    RefSelector{Include: []string{SelectorDefaultBranch}},
		Rules: []RulesetRule{
			{ID: "r_root_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "write"})},
			{ID: "r_root_mm", RuleType: RuleAllowedMergeMethods, Params: mustJSON(t, AllowedMergeMethodsParams{Methods: []string{"merge", "squash", "rebase"}})},
			{ID: "r_root_chk", RuleType: RuleRequiredStatusChecks, Params: mustJSON(t, RequiredStatusChecksParams{
				RequireBranchUpToDate: false,
				Checks: []RequiredStatusCheckBinding{
					{CheckName: "security-scan", AppID: "stravin-run", WorkflowPath: ".stravin/sec.yml", AllowSkipped: boolPtr(true), AllowNeutral: boolPtr(true)},
				},
			})},
			{ID: "r_root_del", RuleType: RuleDeletion, Params: json.RawMessage(`{}`)},
		},
	}

	parentRS := &Ruleset{
		ID:             "rs_parent",
		TenantID:       "t1",
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_eng",
		ScopePath:      "acme/eng",
		Name:           "Eng Policy",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		PolicyVersion:  1,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r_parent_co", RuleType: RuleCodeOwnersReview, Params: mustJSON(t, CodeOwnersReviewParams{MinApprovalsPerOwnerGroup: 1})},
			{ID: "r_parent_lin", RuleType: RuleRequiredLinearHistory, Params: json.RawMessage(`{}`)},
			{ID: "r_parent_mq", RuleType: RuleMergeQueue, Params: mustJSON(t, MergeQueueRuleParams{MaxBatchSize: 3, DefaultStackMergeMode: StackMergeModeFullStackAtomic})},
			{ID: "r_parent_chk", RuleType: RuleRequiredStatusChecks, Params: mustJSON(t, RequiredStatusChecksParams{
				RequireBranchUpToDate: true,
				Checks: []RequiredStatusCheckBinding{
					{CheckName: "security-scan", AppID: "stravin-run", WorkflowPath: ".stravin/eng-sec.yml", AllowSkipped: boolPtr(false), AllowNeutral: boolPtr(true)},
					{CheckName: "unit-tests", AppID: "stravin-run", AllowSkipped: boolPtr(true), AllowNeutral: boolPtr(false)},
				},
			})},
		},
	}

	repoRS := &Ruleset{
		ID:             "rs_repo",
		TenantID:       "t1",
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_pay",
		Name:           "Payments Repo",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		PolicyVersion:  4,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r_repo_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 2, MinRole: "maintainer"})},
			{ID: "r_repo_mm", RuleType: RuleAllowedMergeMethods, Params: mustJSON(t, AllowedMergeMethodsParams{Methods: []string{"squash", "fast_forward"}})},
			{ID: "r_repo_conv", RuleType: RuleRequireConversationResolved, Params: json.RawMessage(`{}`)},
			{ID: "r_repo_nff", RuleType: RuleNonFastForward, Params: json.RawMessage(`{}`)},
		},
	}

	shadowRS := &Ruleset{
		ID:             "rs_shadow",
		TenantID:       "t1",
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_pay",
		Name:           "Shadow Signatures",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementEvaluate,
		PolicyVersion:  1,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r_shadow_sig", RuleType: RuleRequiredSignatures, Params: json.RawMessage(`{}`)},
		},
	}

	eff := ComposeEffectiveRules("repo_pay", "refs/heads/main", "rsv_test", []ScopedRuleset{
		{Ruleset: repoRS, ScopeDepth: repoScopeDepth},
		{Ruleset: shadowRS, ScopeDepth: repoScopeDepth},
		{Ruleset: parentRS, ScopeDepth: 1},
		{Ruleset: rootRS, ScopeDepth: 0},
	})

	// Approval rules are evaluated independently (both root and repo present, ordered root -> repo).
	if len(eff.ApprovalRules) != 2 {
		t.Fatalf("len(ApprovalRules) = %d, want 2", len(eff.ApprovalRules))
	}
	if eff.ApprovalRules[0].Provenance.RulesetID != "rs_root" || eff.ApprovalRules[1].Provenance.RulesetID != "rs_repo" {
		t.Fatalf("unexpected approval order: %+v", eff.ApprovalRules)
	}
	if len(eff.CodeOwnersRules) != 1 || eff.CodeOwnersRules[0].Provenance.RulesetID != "rs_parent" {
		t.Fatalf("unexpected code_owners_rules: %+v", eff.CodeOwnersRules)
	}

	// allowed_merge_methods: root {merge,squash,rebase} ∩ linear_history (removes merge) ∩ repo {squash,fast_forward} = {squash}.
	if !reflect.DeepEqual(eff.AllowedMergeMethods, []string{"squash"}) {
		t.Fatalf("AllowedMergeMethods = %v, want [squash]", eff.AllowedMergeMethods)
	}
	if eff.MergeMethodConflict {
		t.Fatalf("expected no merge method conflict")
	}

	// merge_queue singleton owned by parent org.
	if eff.MergeQueue == nil || eff.MergeQueue.Owner.RulesetID != "rs_parent" || eff.MergeQueue.Params.MaxBatchSize != 3 {
		t.Fatalf("unexpected merge_queue: %+v", eff.MergeQueue)
	}

	// required_status_checks union + allow_skipped/allow_neutral AND + conflicting binding warning.
	if len(eff.RequiredStatusChecks) != 2 {
		t.Fatalf("len(RequiredStatusChecks) = %d, want 2", len(eff.RequiredStatusChecks))
	}
	sec := eff.RequiredStatusChecks[0]
	if sec.CheckName != "security-scan" || sec.AllowSkipped != false || sec.AllowNeutral != true || len(sec.Bindings) != 2 {
		t.Fatalf("unexpected security-scan check composition: %+v", sec)
	}
	if !eff.RequireBranchUpToDate.Enabled || !eff.RequireConversationResolution.Enabled ||
		!eff.DeletionBlocked.Enabled || !eff.NonFastForwardBlocked.Enabled || !eff.RequiredLinearHistory.Enabled {
		t.Fatalf("expected OR boolean rules enabled: %+v", eff)
	}
	// Shadow (evaluate) ruleset does not turn on active required_signatures, but is listed in MatchedRulesets.
	if eff.RequiredSignatures.Enabled {
		t.Fatalf("evaluate-mode ruleset must not activate blocking required_signatures")
	}
	if len(eff.MatchedRulesets) != 4 {
		t.Fatalf("len(MatchedRulesets) = %d, want 4", len(eff.MatchedRulesets))
	}
	if len(eff.Warnings) != 1 || eff.Warnings[0].Code != "CONFLICTING_CHECK_BINDINGS" {
		t.Fatalf("expected CONFLICTING_CHECK_BINDINGS warning, got %+v", eff.Warnings)
	}
}

func TestValidateSaveTimeComposition_TableDriven(t *testing.T) {
	t.Parallel()

	parentLinearAndSquash := &Ruleset{
		ID:             "rs_parent_mm",
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_root",
		Name:           "Root Squash Only",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r1", RuleType: RuleAllowedMergeMethods, Params: mustJSON(t, AllowedMergeMethodsParams{Methods: []string{"squash"}})},
		},
	}

	childRebaseOnly := &Ruleset{
		ID:             "rs_child_mm",
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_1",
		Name:           "Repo Rebase Only",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r2", RuleType: RuleAllowedMergeMethods, Params: mustJSON(t, AllowedMergeMethodsParams{Methods: []string{"rebase"}})},
		},
	}

	parentMQ := &Ruleset{
		ID:             "rs_parent_mq",
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_root",
		Name:           "Root MQ",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r3", RuleType: RuleMergeQueue, Params: mustJSON(t, MergeQueueRuleParams{MaxBatchSize: 5})},
		},
	}

	childMQ := &Ruleset{
		ID:             "rs_child_mq",
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_1",
		Name:           "Repo MQ",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r4", RuleType: RuleMergeQueue, Params: mustJSON(t, MergeQueueRuleParams{MaxBatchSize: 2})},
		},
	}

	cases := []struct {
		name        string
		candidate   ScopedRuleset
		existing    []ScopedRuleset
		wantErr     error
		wantCode    string
		wantWarnCnt int
		wantWarnCod string
	}{
		{
			name:      "child empty allowed_merge_methods rejected with 422 RULESET_CONFLICT",
			candidate: ScopedRuleset{Ruleset: childRebaseOnly, ScopeDepth: repoScopeDepth},
			existing:  []ScopedRuleset{{Ruleset: parentLinearAndSquash, ScopeDepth: 0}},
			wantErr:   ErrRulesetConflict,
			wantCode:  "RULESET_CONFLICT",
		},
		{
			name:        "parent save causing empty child allowed_merge_methods succeeds with warning",
			candidate:   ScopedRuleset{Ruleset: parentLinearAndSquash, ScopeDepth: 0},
			existing:    []ScopedRuleset{{Ruleset: childRebaseOnly, ScopeDepth: repoScopeDepth}},
			wantWarnCnt: 1,
			wantWarnCod: "DESCENDANT_MERGE_METHOD_CONFLICT",
		},
		{
			name:      "child merge_queue rejected when ancestor owns merge_queue",
			candidate: ScopedRuleset{Ruleset: childMQ, ScopeDepth: repoScopeDepth},
			existing:  []ScopedRuleset{{Ruleset: parentMQ, ScopeDepth: 0}},
			wantErr:   ErrMergeQueueOwnedByAncestor,
			wantCode:  "MERGE_QUEUE_OWNED_BY_ANCESTOR",
		},
		{
			name:        "parent merge_queue succeeds with warning when child already had merge_queue",
			candidate:   ScopedRuleset{Ruleset: parentMQ, ScopeDepth: 0},
			existing:    []ScopedRuleset{{Ruleset: childMQ, ScopeDepth: repoScopeDepth}},
			wantWarnCnt: 1,
			wantWarnCod: "DESCENDANT_MERGE_QUEUE_OVERRIDDEN",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			warnings, err := ValidateSaveTimeComposition(tc.candidate, tc.existing, "repo_1", "main")
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				var ce *RulesetConflictError
				if !errors.As(err, &ce) || ce.Code != tc.wantCode {
					t.Fatalf("conflict code = %+v, want %q", ce, tc.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if len(warnings) != tc.wantWarnCnt {
				t.Fatalf("len(warnings) = %d (%+v), want %d", len(warnings), warnings, tc.wantWarnCnt)
			}
			if tc.wantWarnCod != "" && warnings[0].Code != tc.wantWarnCod {
				t.Fatalf("warning code = %q, want %q", warnings[0].Code, tc.wantWarnCod)
			}
		})
	}
}

func TestNormalizeAndValidateRuleset_SchemaReservedRejection(t *testing.T) {
	t.Parallel()

	for _, rt := range []RuleType{RuleRequiredDeployments, RuleCodeScanning} {
		active := &Ruleset{
			TenantID:       "t1",
			ScopeType:      RulesetScopeRepo,
			ScopeID:        "repo_1",
			Name:           "Reserved Active",
			TargetCategory: RulesetCategoryBranch,
			Enforcement:    EnforcementActive,
			RefSelector:    RefSelector{Include: []string{"main"}},
			Rules:          []RulesetRule{{RuleType: rt, Params: json.RawMessage(`{}`)}},
		}
		if err := NormalizeAndValidateRuleset(active); !errors.Is(err, ErrUnsupportedRuleType) {
			t.Fatalf("active %s err = %v, want ErrUnsupportedRuleType", rt, err)
		}

		draft := *active
		draft.Enforcement = EnforcementDisabled
		if err := NormalizeAndValidateRuleset(&draft); err != nil {
			t.Fatalf("disabled draft %s unexpected err: %v", rt, err)
		}
	}
}

func TestComputeRulesetSetVersion_Deterministic(t *testing.T) {
	t.Parallel()

	m1 := []RepoMatchedRuleset{
		{RulesetID: "rs_b", PolicyVersion: 2, Enforcement: EnforcementActive},
		{RulesetID: "rs_a", PolicyVersion: 1, Enforcement: EnforcementEvaluate},
		{RulesetID: "rs_c", PolicyVersion: 9, Enforcement: EnforcementDisabled},
	}
	m2 := []RepoMatchedRuleset{
		{RulesetID: "rs_a", PolicyVersion: 1, Enforcement: EnforcementEvaluate},
		{RulesetID: "rs_b", PolicyVersion: 2, Enforcement: EnforcementActive},
	}
	v1 := ComputeRulesetSetVersion(m1)
	v2 := ComputeRulesetSetVersion(m2)
	if v1 != v2 {
		t.Fatalf("version mismatch regardless of order/disabled: %q vs %q", v1, v2)
	}
	m2[0].PolicyVersion = 2
	v3 := ComputeRulesetSetVersion(m2)
	if v3 == v1 {
		t.Fatalf("version must change when policy_version bumps")
	}
}
