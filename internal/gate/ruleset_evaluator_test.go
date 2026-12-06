package gate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestEvaluateRulesets_TableDriven_ApprovalsAndCodeowners(t *testing.T) {
	baseOID := "1111111111111111111111111111111111111111"
	headOID := "2222222222222222222222222222222222222222"
	prevOID := "3333333333333333333333333333333333333333"
	treeOID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	principals := map[string]PrincipalFact{
		"usr_author":    {PrincipalID: "usr_author", ActorKind: "human", RepoRole: "write"},
		"usr_initiator": {PrincipalID: "usr_initiator", ActorKind: "human", RepoRole: "maintainer"},
		"usr_co_maint":  {PrincipalID: "usr_co_maint", ActorKind: "human", RepoRole: "maintainer", TeamIDs: []string{"team_core"}},
		"usr_maint_2":   {PrincipalID: "usr_maint_2", ActorKind: "human", RepoRole: "maintainer", TeamIDs: []string{"team_core"}},
		"usr_maint_3":   {PrincipalID: "usr_maint_3", ActorKind: "human", RepoRole: "admin", TeamIDs: []string{"team_sec"}},
		"usr_writer":    {PrincipalID: "usr_writer", ActorKind: "human", RepoRole: "write"},
		"agt_bot":       {PrincipalID: "agt_bot", ActorKind: "agent", RepoRole: "maintainer"},
	}

	tests := []struct {
		name           string
		rulesets       []*Ruleset
		pr             PREvaluationFacts
		checks         []CommitCheckFact
		mergeMethod    string
		isQueueLand    bool
		wantMergeable  bool
		wantShadow     ShadowResult
		wantUnmetCodes []string
	}{
		{
			name: "1 CODEOWNERS + 2 maintainers overlapping (distinct_from_codeowners=false): 2 approvers suffice",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_co", RuleType: RuleCodeOwnersReview, Params: mustJSON(t, CodeOwnersReviewParams{MinApprovalsPerOwnerGroup: 1, MinRole: "write"})},
						{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 2, MinRole: "maintainer", DistinctFromCodeowners: false})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID: "usr_author",
				Approvals: []ApprovalFact{
					{ActorID: "usr_co_maint", ActorKind: "human", CommitOID: headOID},
					{ActorID: "usr_maint_2", ActorKind: "human", CommitOID: headOID},
				},
				Codeowners: &CodeownersEvaluationFact{
					Groups: []CodeownersGroupFact{{GroupID: "@acme/core", EligiblePrincipalIDs: []string{"usr_co_maint"}}},
				},
			},
			wantMergeable: true,
			wantShadow:    ShadowResultNone,
		},
		{
			name: "1 CODEOWNERS + 2 maintainers distinct (distinct_from_codeowners=true): 2 approvers fail, needs 3rd distinct maintainer",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_co", RuleType: RuleCodeOwnersReview, Params: mustJSON(t, CodeOwnersReviewParams{MinApprovalsPerOwnerGroup: 1, MinRole: "write"})},
						{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 2, MinRole: "maintainer", DistinctFromCodeowners: true})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_2", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID: "usr_author",
				Approvals: []ApprovalFact{
					{ActorID: "usr_co_maint", ActorKind: "human", CommitOID: headOID},
					{ActorID: "usr_maint_2", ActorKind: "human", CommitOID: headOID},
				},
				Codeowners: &CodeownersEvaluationFact{
					Groups: []CodeownersGroupFact{{GroupID: "@acme/core", EligiblePrincipalIDs: []string{"usr_co_maint"}}},
				},
			},
			wantMergeable:  false,
			wantShadow:     ShadowResultNone,
			wantUnmetCodes: []string{"APPROVALS_SHORT"},
		},
		{
			name: "1 CODEOWNERS + 2 maintainers distinct (distinct_from_codeowners=true): 3 distinct approvers pass",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_co", RuleType: RuleCodeOwnersReview, Params: mustJSON(t, CodeOwnersReviewParams{MinApprovalsPerOwnerGroup: 1, MinRole: "write"})},
						{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 2, MinRole: "maintainer", DistinctFromCodeowners: true})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_3", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID: "usr_author",
				Approvals: []ApprovalFact{
					{ActorID: "usr_co_maint", ActorKind: "human", CommitOID: headOID},
					{ActorID: "usr_maint_2", ActorKind: "human", CommitOID: headOID},
					{ActorID: "usr_maint_3", ActorKind: "human", CommitOID: headOID},
				},
				Codeowners: &CodeownersEvaluationFact{
					Groups: []CodeownersGroupFact{{GroupID: "@acme/core", EligiblePrincipalIDs: []string{"usr_co_maint"}}},
				},
			},
			wantMergeable: true,
			wantShadow:    ShadowResultNone,
		},
		{
			name: "agent approvals excluded by default (eligible_principal_kinds defaults to [human])",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_4", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID:  "usr_author",
				Approvals: []ApprovalFact{{ActorID: "agt_bot", ActorKind: "agent", CommitOID: headOID}},
			},
			wantMergeable:  false,
			wantShadow:     ShadowResultNone,
			wantUnmetCodes: []string{"APPROVALS_SHORT"},
		},
		{
			name: "universal SoD blocks PR initiator from approving their own agent PR",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_5", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID:    "agt_bot",
				InitiatorID: "usr_initiator",
				Approvals:   []ApprovalFact{{ActorID: "usr_initiator", ActorKind: "human", CommitOID: headOID}},
			},
			wantMergeable:  false,
			wantShadow:     ShadowResultNone,
			wantUnmetCodes: []string{"APPROVALS_SHORT"},
		},
		{
			name: "preserve_approvals_on_identical_tree keeps approval across commit amend",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{
							MinApprovals:                   1,
							MinRole:                        "maintainer",
							DismissStaleReviewsOnPush:      true,
							PreserveApprovalsOnIdenticalTr: true,
							RequireLastPushApproval:        true,
						})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_6", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID, HeadTreeOID: treeOID,
				AuthorID:     "usr_author",
				LastPusherID: "usr_author",
				Approvals:    []ApprovalFact{{ActorID: "usr_maint_2", ActorKind: "human", CommitOID: prevOID, TreeOID: treeOID}},
			},
			wantMergeable: true,
			wantShadow:    ShadowResultNone,
		},
		{
			name: "require_last_push_approval overrides preserve_approvals_on_identical_tree when approver pushed amend",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{
							MinApprovals:                   1,
							MinRole:                        "maintainer",
							DismissStaleReviewsOnPush:      true,
							PreserveApprovalsOnIdenticalTr: true,
							RequireLastPushApproval:        true,
						})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_7", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID, HeadTreeOID: treeOID,
				AuthorID:     "usr_author",
				LastPusherID: "usr_maint_2", // approver pushed the identical-tree amend -> disqualified!
				Approvals:    []ApprovalFact{{ActorID: "usr_maint_2", ActorKind: "human", CommitOID: prevOID, TreeOID: treeOID}},
			},
			wantMergeable:  false,
			wantShadow:     ShadowResultNone,
			wantUnmetCodes: []string{"APPROVALS_SHORT"},
		},
		{
			name: "required_status_checks rejects PR-head spoofed workflow and untrusted-pr pool with CHECK_UNTRUSTED",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "CI", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_chk", RuleType: RuleRequiredStatusChecks, Params: mustJSON(t, RequiredStatusChecksParams{
							Checks: []RequiredStatusCheckBinding{
								{
									CheckName:       "security-scan",
									AppID:           RunSourceID,
									WorkflowPath:    ".stravin/workflows/security.yml",
									WorkflowSource:  "target_branch",
									RunnerPoolClass: "trusted",
								},
							},
						})},
					},
				},
			},
			pr: PREvaluationFacts{PullRequestID: "pr_8", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID, AuthorID: "usr_author"},
			checks: []CommitCheckFact{
				{
					CheckName:       "security-scan",
					AppID:           RunSourceID,
					WorkflowPath:    ".stravin/workflows/security.yml",
					WorkflowSource:  "pr_head", // spoofed workflow modified in PR!
					RunnerPool:      "protected",
					RunnerPoolClass: "protected",
					Conclusion:      "success",
				},
			},
			wantMergeable:  false,
			wantShadow:     ShadowResultNone,
			wantUnmetCodes: []string{"CHECK_UNTRUSTED"},
		},
		{
			name: "required_status_checks accepts trusted target_branch SKIPPED and NEUTRAL when allowed",
			rulesets: []*Ruleset{
				{
					ID: "rs_1", Name: "CI", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_chk", RuleType: RuleRequiredStatusChecks, Params: mustJSON(t, RequiredStatusChecksParams{
							Checks: []RequiredStatusCheckBinding{
								{CheckName: "lint", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPoolClass: "trusted", AllowSkipped: boolPtr(true)},
								{CheckName: "docs", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPoolClass: "trusted", AllowNeutral: boolPtr(true)},
							},
						})},
					},
				},
			},
			pr: PREvaluationFacts{PullRequestID: "pr_9", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID, AuthorID: "usr_author"},
			checks: []CommitCheckFact{
				{CheckName: "lint", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPool: "protected", Conclusion: "skipped"},
				{CheckName: "docs", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPool: "gate", Conclusion: "neutral"},
			},
			wantMergeable: true,
			wantShadow:    ShadowResultNone,
		},
		{
			name: "evaluate (shadow) ruleset failure sets shadow_result=EVALUATE_FAILED without blocking active pass",
			rulesets: []*Ruleset{
				{
					ID: "rs_active", Name: "Active", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
					Rules: []RulesetRule{
						{ID: "rr_conv", RuleType: RuleRequireConversationResolved, Params: json.RawMessage(`{}`)},
					},
				},
				{
					ID: "rs_shadow", Name: "Shadow", ScopeType: RulesetScopeOrg, ScopeID: "org_acme",
					TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementEvaluate, PolicyVersion: 2,
					Rules: []RulesetRule{
						{ID: "rr_shadow_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 2, MinRole: "maintainer"})},
					},
				},
			},
			pr: PREvaluationFacts{
				PullRequestID: "pr_10", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID: "usr_author", UnresolvedThreadCount: 0,
			},
			wantMergeable: true,
			wantShadow:    ShadowResultEvaluateFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := EvaluateRulesets(RulesetEvalRequest{
				TenantID:        "acme",
				RepoID:          "acme/core",
				TargetRef:       "refs/heads/main",
				ExpectedBaseOID: baseOID,
				HeadOID:         headOID,
				MergeMethod:     tc.mergeMethod,
				IsQueueLand:     tc.isQueueLand,
				Rulesets:        tc.rulesets,
				PR:              tc.pr,
				Checks:          tc.checks,
				Principals:      principals,
			})
			if out.Mergeable != tc.wantMergeable {
				t.Fatalf("Mergeable = %v, want %v (unmet=%+v)", out.Mergeable, tc.wantMergeable, out.UnmetRequirements)
			}
			if out.ShadowResult != tc.wantShadow {
				t.Fatalf("ShadowResult = %q, want %q", out.ShadowResult, tc.wantShadow)
			}
			if !strings.HasPrefix(out.EvaluatedPolicyDigest, "epd_") || len(out.EvaluatedPolicyDigest) != 68 {
				t.Fatalf("unexpected EvaluatedPolicyDigest = %q", out.EvaluatedPolicyDigest)
			}
			for _, wantCode := range tc.wantUnmetCodes {
				found := false
				for _, u := range out.UnmetRequirements {
					if u.Code == wantCode {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected unmet code %q in %+v", wantCode, out.UnmetRequirements)
				}
			}
		})
	}
}

func TestEvaluateRulesets_MergeMethodsAndMergeQueue(t *testing.T) {
	rs := &Ruleset{
		ID: "rs_mq", Name: "Main", ScopeType: RulesetScopeRepo, ScopeID: "acme/core",
		TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
		Rules: []RulesetRule{
			{ID: "rr_mm", RuleType: RuleAllowedMergeMethods, Params: mustJSON(t, AllowedMergeMethodsParams{Methods: []string{"squash", "rebase"}})},
			{ID: "rr_mq", RuleType: RuleMergeQueue, Params: mustJSON(t, MergeQueueRuleParams{MaxBatchSize: 5})},
		},
	}
	baseReq := RulesetEvalRequest{
		TenantID: "acme", RepoID: "acme/core", TargetRef: "refs/heads/main",
		ExpectedBaseOID: "1111111111111111111111111111111111111111",
		HeadOID:         "2222222222222222222222222222222222222222",
		Rulesets:        []*Ruleset{rs},
		PR:              PREvaluationFacts{PullRequestID: "pr_1", RepoID: "acme/core"},
	}

	// Direct merge with merge method "merge" fails both MERGE_METHOD_DISALLOWED and MERGE_QUEUE_REQUIRED.
	directReq := baseReq
	directReq.MergeMethod = "merge"
	directReq.IsQueueLand = false
	out := EvaluateRulesets(directReq)
	if out.Mergeable {
		t.Fatalf("expected direct merge to fail when merge_queue is active and method=merge")
	}
	codes := make([]string, 0, len(out.UnmetRequirements))
	for _, u := range out.UnmetRequirements {
		codes = append(codes, u.Code)
	}
	if !slices.Contains(codes, "MERGE_METHOD_DISALLOWED") || !slices.Contains(codes, "MERGE_QUEUE_REQUIRED") {
		t.Fatalf("expected MERGE_METHOD_DISALLOWED and MERGE_QUEUE_REQUIRED, got %v", codes)
	}

	// Queue land with method "squash" passes.
	queueReq := baseReq
	queueReq.MergeMethod = "squash"
	queueReq.IsQueueLand = true
	out = EvaluateRulesets(queueReq)
	if !out.Mergeable {
		t.Fatalf("expected queue land with squash to pass, got unmet=%+v", out.UnmetRequirements)
	}
}
