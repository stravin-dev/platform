package gate

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestMigrateLegacyRulesets_BranchAndTagParity_Idempotent(t *testing.T) {
	t.Parallel()

	tagStore := NewMemoryLegacyTagRuleStore()
	tagStore.Seed("acme", "repo_pay", []LegacyTagRule{
		{
			ID:                  "tag-rule-1",
			Pattern:             "v*",
			DisallowDeletion:    true,
			DisallowForceUpdate: true,
		},
	})

	store := NewMemoryStore()
	auth := &mapScopeAuthorizer{
		orgRoles: map[string]string{},
		repoRoles: map[string]string{
			"acme|usr_repo_admin|repo_pay": "admin",
			"acme|usr_reader|repo_pay":     "read",
		},
	}

	repoDir := NewMemoryRepoDirectory()
	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_pay",
		FullPath:      "acme/payments",
		DefaultBranch: "main",
	})

	svc := NewService(store,
		WithRepoDirectory(repoDir),
		WithScopeAuthorizer(auth),
		WithLegacyTagRuleStore(tagStore),
	)
	h := NewHandler(svc, WithScopeAuthorizerHandler(auth))

	ctx := tenant.WithTenant(context.Background(), "acme")

	// Seed a legacy BranchPolicy directly in store with all protection toggles enabled.
	legacyBP := &BranchPolicy{
		ID:                    "bp_legacy_full",
		TenantID:              "acme",
		RepoID:                "repo_pay",
		BranchPattern:         "main",
		RequireSignedCommits:  true,
		RequireLinearHistory:  true,
		RequiredApprovals:     2,
		RequiredChecks:        []RequiredCheck{{CheckName: "ci-build", AppID: "stravin-run"}},
		AllowTreeOIDReuse:     true,
		MergeQueueEnabled:     true,
		DefaultStackMergeMode: StackMergeModeFullStackAtomic,
		MaxBatchSize:          5,
		TimeoutSeconds:        1800,
		MaxInfraRetries:       2,
		DisallowDeletion:      true,
		DisallowForcePush:     true,
		RequireCodeowners:     true,
	}
	if err := NormalizeAndValidatePolicy(legacyBP); err != nil {
		t.Fatalf("normalize legacy policy: %v", err)
	}
	if err := store.UpsertBranchPolicy(ctx, legacyBP); err != nil {
		t.Fatalf("upsert legacy policy: %v", err)
	}

	// First migration call via HTTP as repo admin.
	rec1 := doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets/migrate-legacy", "acme", "usr_repo_admin", "", nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first migrate status = %d, want 200; body = %s", rec1.Code, rec1.Body.String())
	}
	var res1 MigrateLegacyRulesetsResult
	if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil {
		t.Fatalf("unmarshal migrate response: %v", err)
	}
	if res1.Created != 2 || res1.AlreadyMigrated != 0 {
		t.Fatalf("first migrate counts = (created=%d, already_migrated=%d), want (2, 0)", res1.Created, res1.AlreadyMigrated)
	}
	if res1.ClearedPolicies != 1 || res1.ClearedTagRules != 1 {
		t.Fatalf("first migrate cleared = (policies=%d, tag_rules=%d), want (1, 1)", res1.ClearedPolicies, res1.ClearedTagRules)
	}
	if len(res1.Rulesets) != 2 {
		t.Fatalf("first migrate rulesets len = %d, want 2", len(res1.Rulesets))
	}

	// Verify legacy records were cleared.
	remPolicies, err := store.ListBranchPolicies(ctx, "acme", "repo_pay")
	if err != nil {
		t.Fatalf("ListBranchPolicies: %v", err)
	}
	if len(remPolicies) != 0 {
		t.Fatalf("remaining legacy branch policies = %d, want 0", len(remPolicies))
	}
	remTagRules, err := tagStore.ListLegacyTagRules(ctx, "acme", "repo_pay")
	if err != nil {
		t.Fatalf("ListLegacyTagRules: %v", err)
	}
	if len(remTagRules) != 0 {
		t.Fatalf("remaining legacy tag rules = %d, want 0", len(remTagRules))
	}

	// Verify Branch ruleset parity and Tag ruleset parity.
	var branchRS, tagRS *Ruleset
	for _, rs := range res1.Rulesets {
		switch rs.TargetCategory {
		case RulesetCategoryBranch:
			branchRS = rs
		case RulesetCategoryTag:
			tagRS = rs
		}
	}
	if branchRS == nil || tagRS == nil {
		t.Fatalf("expected 1 branch and 1 tag ruleset, got branch=%v tag=%v", branchRS != nil, tagRS != nil)
	}
	if branchRS.Enforcement != EnforcementActive || len(branchRS.RefSelector.Include) != 1 || branchRS.RefSelector.Include[0] != "refs/heads/main" {
		t.Fatalf("unexpected branch ruleset header: enforcement=%s refs=%v", branchRS.Enforcement, branchRS.RefSelector.Include)
	}
	branchRuleTypes := make(map[RuleType]json.RawMessage, len(branchRS.Rules))
	for _, r := range branchRS.Rules {
		branchRuleTypes[r.RuleType] = r.Params
	}
	for _, want := range []RuleType{
		RuleDeletion,
		RuleNonFastForward,
		RulePullRequestApprovals,
		RuleCodeOwnersReview,
		RuleRequiredStatusChecks,
		RuleRequiredLinearHistory,
		RuleRequiredSignatures,
		RuleMergeQueue,
	} {
		if _, ok := branchRuleTypes[want]; !ok {
			t.Errorf("branch ruleset missing expected rule %q; got %+v", want, branchRS.Rules)
		}
	}
	var approvalsParams PullRequestApprovalsParams
	if err := json.Unmarshal(branchRuleTypes[RulePullRequestApprovals], &approvalsParams); err != nil {
		t.Fatalf("unmarshal approvals params: %v", err)
	}
	if approvalsParams.MinApprovals != 2 {
		t.Errorf("approvals min_approvals = %d, want 2", approvalsParams.MinApprovals)
	}

	if tagRS.Enforcement != EnforcementActive || len(tagRS.RefSelector.Include) != 1 || tagRS.RefSelector.Include[0] != "refs/tags/v*" {
		t.Fatalf("unexpected tag ruleset header: enforcement=%s refs=%v", tagRS.Enforcement, tagRS.RefSelector.Include)
	}
	tagRuleTypes := make(map[RuleType]bool, len(tagRS.Rules))
	for _, r := range tagRS.Rules {
		tagRuleTypes[r.RuleType] = true
	}
	if !tagRuleTypes[RuleDeletion] || !tagRuleTypes[RuleUpdate] {
		t.Fatalf("tag ruleset rules = %+v, want deletion and update", tagRS.Rules)
	}

	// Second migration call (empty body): strictly idempotent, 0 created, 2 already_migrated.
	rec2 := doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets/migrate-legacy", "acme", "usr_repo_admin", "", nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second migrate status = %d, want 200; body = %s", rec2.Code, rec2.Body.String())
	}
	var res2 MigrateLegacyRulesetsResult
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
		t.Fatalf("unmarshal second migrate response: %v", err)
	}
	if res2.Created != 0 || res2.AlreadyMigrated != 2 {
		t.Fatalf("second migrate counts = (created=%d, already_migrated=%d), want (0, 2)", res2.Created, res2.AlreadyMigrated)
	}

	// Third migration call re-sending the same camelCase tag_rules in body: still 0 created, no duplicates.
	rec3 := doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets/migrate-legacy", "acme", "usr_repo_admin", "", map[string]any{
		"tag_rules": []map[string]any{
			{"id": "tag-rule-retry", "pattern": "v*", "disallowDeletion": true, "disallowForceUpdate": true},
		},
	})
	if rec3.Code != http.StatusOK {
		t.Fatalf("third migrate status = %d, want 200; body = %s", rec3.Code, rec3.Body.String())
	}
	var res3 MigrateLegacyRulesetsResult
	if err := json.Unmarshal(rec3.Body.Bytes(), &res3); err != nil {
		t.Fatalf("unmarshal third migrate response: %v", err)
	}
	if res3.Created != 0 || res3.AlreadyMigrated != 2 {
		t.Fatalf("third migrate counts = (created=%d, already_migrated=%d), want (0, 2)", res3.Created, res3.AlreadyMigrated)
	}

	// Verify total stored rulesets for repo_pay is still exactly 2.
	allRS, err := store.ListRulesetsByScope(ctx, "acme", RulesetScopeRepo, "repo_pay")
	if err != nil {
		t.Fatalf("ListRulesetsByScope: %v", err)
	}
	if len(allRS) != 2 {
		t.Fatalf("stored rulesets count = %d, want 2", len(allRS))
	}
}

func TestMigrateLegacyRulesets_RBAC(t *testing.T) {
	t.Parallel()

	_, _, _, _, h := setupRulesetTestEnv()

	// Unauthenticated -> 401
	if rec := doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets/migrate-legacy", "acme", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated migrate status = %d, want 401", rec.Code)
	}

	// Non-admin reader -> 403
	if rec := doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets/migrate-legacy", "acme", "usr_reader", "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("reader migrate status = %d, want 403", rec.Code)
	}

	// Repo admin -> 200 (even with zero legacy records)
	rec := doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets/migrate-legacy", "acme", "usr_repo_admin", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin migrate status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
}
