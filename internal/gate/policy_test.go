package gate

import (
	"context"
	"errors"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestBranchPolicy_CRUDAndGlobMatching(t *testing.T) {
	svc := NewService(NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "acme")

	p1, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:               "monorepo",
		BranchPattern:        "refs/heads/main",
		RequireSignedCommits: true,
		RequireLinearHistory: true,
		RequiredApprovals:    2,
		RequiredChecks: []RequiredCheck{
			{CheckName: "go-test-race", AppID: RunSourceID},
			{CheckName: "security-scan", AppID: "app_sec"},
		},
		MaxBatchSize:   4,
		TimeoutSeconds: 900,
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy(main) error: %v", err)
	}
	if p1.BranchPattern != "main" {
		t.Fatalf("expected normalized branch pattern 'main', got %q", p1.BranchPattern)
	}
	if p1.PolicyVersion == "" {
		t.Fatal("expected non-empty policy_version")
	}

	// Wildcard policy for release branches.
	pRel, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "release/*",
		RequiredApprovals: 1,
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy(release/*) error: %v", err)
	}

	gotMain, err := svc.GetBranchPolicy(ctx, "monorepo", "refs/heads/main")
	if err != nil || gotMain.ID != p1.ID {
		t.Fatalf("GetBranchPolicy(main) = %+v, err=%v", gotMain, err)
	}
	gotRel, err := svc.GetBranchPolicy(ctx, "monorepo", "release/v2.0")
	if err != nil || gotRel.ID != pRel.ID {
		t.Fatalf("GetBranchPolicy(release/v2.0) = %+v, err=%v", gotRel, err)
	}

	list, err := svc.ListBranchPolicies(ctx, "monorepo")
	if err != nil || len(list) != 2 {
		t.Fatalf("ListBranchPolicies = %d, err=%v", len(list), err)
	}

	// Updating policy rules must produce a new policy_version while preserving ID.
	p1Updated, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:               "monorepo",
		BranchPattern:        "main",
		RequireSignedCommits: true,
		RequireLinearHistory: true,
		RequiredApprovals:    3,
		RequiredChecks: []RequiredCheck{
			{CheckName: "go-test-race", AppID: RunSourceID},
		},
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy(update) error: %v", err)
	}
	if p1Updated.ID != p1.ID {
		t.Fatalf("expected same policy ID on upsert: got %s want %s", p1Updated.ID, p1.ID)
	}
	if p1Updated.PolicyVersion == p1.PolicyVersion {
		t.Fatalf("expected policy_version to change when rules change, stayed %s", p1.PolicyVersion)
	}

	// Tenant isolation: another tenant cannot see acme's policy.
	otherCtx := tenant.WithTenant(context.Background(), "globex")
	if _, err := svc.GetBranchPolicy(otherCtx, "monorepo", "main"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant GetBranchPolicy, got %v", err)
	}
}

func TestPolicyEvaluator_RulesAndSixTupleVerdicts(t *testing.T) {
	svc := NewService(NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "acme")

	policy, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:               "monorepo",
		BranchPattern:        "main",
		RequireSignedCommits: true,
		RequireLinearHistory: true,
		RequiredApprovals:    2,
		RequiredChecks: []RequiredCheck{
			{CheckName: "unit-tests", AppID: RunSourceID},
			{CheckName: "compliance", AppID: "app_compliance"},
		},
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}

	// Fail all rules at once.
	failRes, err := svc.EvaluatePolicy(ctx, EvaluatePolicyInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		CommitOID:     "commit_aaa",
		TreeOID:       "tree_aaa",
		RequireChecks: true,
		Eligibility: EligibilitySnapshot{
			IsDraft:               true,
			UnresolvedThreadCount: 2,
			ChangesRequestedBy:    []string{"usr_carol"},
			Approvals: []ApprovalRecord{
				{ActorID: "usr_bob", CommitOID: "stale_commit"},
			},
			SignatureVerified: false,
			IsLinearHistory:   false,
		},
		Verdicts: []*GateVerdict{
			// Wrong app_id for compliance check -> must NOT satisfy.
			{
				TenantID:      "acme",
				RepoID:        "monorepo",
				CommitOID:     "commit_aaa",
				TreeOID:       "tree_aaa",
				PolicyVersion: policy.PolicyVersion,
				AppID:         RunSourceID,
				RunnerPool:    DefaultGatePool,
				CheckName:     "compliance",
				Conclusion:    VerdictPassed,
			},
			// Untrusted pool -> must NOT satisfy.
			{
				TenantID:      "acme",
				RepoID:        "monorepo",
				CommitOID:     "commit_aaa",
				TreeOID:       "tree_aaa",
				PolicyVersion: policy.PolicyVersion,
				AppID:         RunSourceID,
				RunnerPool:    UntrustedPRPool,
				CheckName:     "unit-tests",
				Conclusion:    VerdictPassed,
			},
		},
	})
	if err != nil {
		t.Fatalf("EvaluatePolicy error: %v", err)
	}
	if failRes.Eligible {
		t.Fatal("expected policy evaluation to fail")
	}
	codes := make(map[string]bool)
	for _, u := range failRes.UnmetRequirements {
		codes[u.Code] = true
	}
	for _, want := range []string{
		"PR_IS_DRAFT", "UNRESOLVED_THREADS", "CHANGES_REQUESTED",
		"INSUFFICIENT_APPROVALS", "UNSIGNED_COMMIT", "NON_LINEAR_HISTORY",
		"MISSING_REQUIRED_CHECK",
	} {
		if !codes[want] {
			t.Errorf("expected unmet requirement %q, got %+v", want, failRes.UnmetRequirements)
		}
	}

	// Pass all rules with valid 6-tuple verdicts.
	passRes, err := svc.EvaluatePolicy(ctx, EvaluatePolicyInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		CommitOID:     "commit_aaa",
		TreeOID:       "tree_aaa",
		RequireChecks: true,
		Eligibility: EligibilitySnapshot{
			Approvals: []ApprovalRecord{
				{ActorID: "usr_bob", CommitOID: "commit_aaa"},
				{ActorID: "usr_alice", CommitOID: "commit_aaa"},
			},
			SignatureVerified: true,
			IsLinearHistory:   true,
		},
		Verdicts: []*GateVerdict{
			{
				TenantID:      "acme",
				RepoID:        "monorepo",
				CommitOID:     "commit_aaa",
				TreeOID:       "tree_aaa",
				PolicyVersion: policy.PolicyVersion,
				AppID:         RunSourceID,
				RunnerPool:    DefaultGatePool,
				CheckName:     "unit-tests",
				Conclusion:    VerdictPassed,
			},
			{
				TenantID:      "acme",
				RepoID:        "monorepo",
				CommitOID:     "commit_aaa",
				TreeOID:       "tree_aaa",
				PolicyVersion: policy.PolicyVersion,
				AppID:         "app_compliance",
				RunnerPool:    "protected",
				CheckName:     "compliance",
				Conclusion:    VerdictPassed,
			},
		},
	})
	if err != nil {
		t.Fatalf("EvaluatePolicy(pass) error: %v", err)
	}
	if !passRes.Eligible {
		t.Fatalf("expected eligible=true, got unmet: %+v", passRes.UnmetRequirements)
	}
}
