package gate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"stravin.dev/platform/pkg/db"
)

func TestPostgresStore_BatchParamBuilders(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	rs := &Ruleset{
		ID:        "rs_1",
		TenantID:  "t1",
		CreatedAt: now,
		UpdatedAt: now,
		Rules: []RulesetRule{
			{ID: "rr_1", RuleType: RuleDeletion},
			{ID: "rr_2", RuleType: RulePullRequestApprovals, Params: json.RawMessage(`{"min_approvals":2}`)},
		},
	}

	ids, types, params, created, updated := buildRulesBatchParams(rs)
	if len(ids) != 2 || len(types) != 2 || len(params) != 2 || len(created) != 2 || len(updated) != 2 {
		t.Fatalf("batch array length mismatch")
	}
	if params[0] != "{}" || params[1] != `{"min_approvals":2}` {
		t.Fatalf("unexpected paramsJSON: %v", params)
	}
	if !created[0].Equal(now) || !updated[0].Equal(now) {
		t.Fatalf("expected fallback timestamps from ruleset")
	}

	matches := []RepoMatchedRuleset{
		{
			ID:                "rmr_1",
			TenantID:          "t1",
			RepoID:            "repo_1",
			RulesetID:         "rs_1",
			ScopeType:         RulesetScopeOrg,
			ScopeID:           "org_1",
			ScopeDepth:        0,
			TargetCategory:    RulesetCategoryBranch,
			Enforcement:       EnforcementActive,
			PolicyVersion:     3,
			RulesetSetVersion: "rsv_abc",
			UpdatedAt:         now,
		},
	}
	mIDs, rsIDs, sTypes, sIDs, depths, cats, enfs, vers, setVers, mUpd := buildMatchedRulesetsBatchParams(matches)
	if len(mIDs) != 1 || rsIDs[0] != "rs_1" || sTypes[0] != "org" || sIDs[0] != "org_1" ||
		depths[0] != 0 || cats[0] != "branch" || enfs[0] != "active" || vers[0] != 3 ||
		setVers[0] != "rsv_abc" || !mUpd[0].Equal(now) {
		t.Fatalf("unexpected matched rulesets batch params")
	}

	dupErr := &pgconn.PgError{Code: "23505", ConstraintName: "idx_rulesets_tenant_scope_name"}
	if !errors.Is(mapRulesetPGError(dupErr), ErrDuplicateRulesetName) {
		t.Fatalf("expected ErrDuplicateRulesetName for unique constraint violation")
	}
}

func TestPostgresStore_RulesetsIntegration(t *testing.T) {
	dsn := os.Getenv("STRAVIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STRAVIN_TEST_POSTGRES_DSN not set; skipping live Postgres rulesets test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pool, err := db.NewPool(ctx, db.Config{DSN: dsn})
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer pool.Close()

	store := NewPostgresStore(pool)
	tenantID := "t_pg_rulesets_" + time.Now().UTC().Format("150405.000000")
	now := time.Now().UTC().Truncate(time.Microsecond)

	rs := &Ruleset{
		ID:             "rs_pg_1",
		TenantID:       tenantID,
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_pg_1",
		ScopePath:      "acme",
		Name:           "PG Integration Ruleset",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		PolicyVersion:  1,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "rr_pg_1", TenantID: tenantID, RulesetID: "rs_pg_1", RuleType: RuleDeletion, Params: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
			{ID: "rr_pg_2", TenantID: tenantID, RulesetID: "rs_pg_1", RuleType: RuleNonFastForward, Params: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := store.CreateRuleset(ctx, rs); err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	// Stale expectedVersion -> ErrPreconditionFailed.
	if err := store.UpdateRuleset(ctx, rs, 99); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("stale UpdateRuleset err = %v, want ErrPreconditionFailed", err)
	}

	// Matching expectedVersion -> bumps policy_version to 2.
	rs.Name = "PG Integration Ruleset v2"
	if err := store.UpdateRuleset(ctx, rs, 1); err != nil {
		t.Fatalf("UpdateRuleset: %v", err)
	}
	if rs.PolicyVersion != 2 {
		t.Fatalf("PolicyVersion = %d, want 2", rs.PolicyVersion)
	}

	// Batched ListRulesetsByScopes hydrates all rules in 2 queries.
	listed, err := store.ListRulesetsByScopes(ctx, tenantID, []RulesetScopeRef{{ScopeType: RulesetScopeOrg, ScopeID: "org_pg_1"}})
	if err != nil || len(listed) != 1 || len(listed[0].Rules) != 2 {
		t.Fatalf("ListRulesetsByScopes = (%+v, %v), want 1 ruleset with 2 rules", listed, err)
	}

	// Materialized ReplaceRepoMatchedRulesets + ListRepoMatchedRulesets.
	if err := store.ReplaceRepoMatchedRulesets(ctx, tenantID, "repo_pg_1", []RepoMatchedRuleset{
		{
			ID: "rmr_pg_1", TenantID: tenantID, RepoID: "repo_pg_1", RulesetID: rs.ID,
			ScopeType: rs.ScopeType, ScopeID: rs.ScopeID, ScopeDepth: 0,
			TargetCategory: rs.TargetCategory, Enforcement: rs.Enforcement,
			PolicyVersion: rs.PolicyVersion, RulesetSetVersion: "rsv_pg_1", UpdatedAt: now,
		},
	}); err != nil {
		t.Fatalf("ReplaceRepoMatchedRulesets: %v", err)
	}
	gotMatches, err := store.ListRepoMatchedRulesets(ctx, tenantID, "repo_pg_1")
	if err != nil || len(gotMatches) != 1 || gotMatches[0].RulesetSetVersion != "rsv_pg_1" {
		t.Fatalf("ListRepoMatchedRulesets = (%+v, %v)", gotMatches, err)
	}

	// Operational merge_decisions upsert/get.
	dec := &MergeDecision{
		ID: "dec_pg_1", TenantID: tenantID, RepoID: "repo_pg_1", TargetRef: "refs/heads/main",
		ExpectedBaseOID: "aaa", EvaluatedHeadOID: "bbb", EvaluatedPolicyDigest: "epd_123",
		EnforcedResult: "PASSED", Status: MergeDecisionLanded, MergedCommitOID: "ccc",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.UpsertMergeDecision(ctx, dec); err != nil {
		t.Fatalf("UpsertMergeDecision: %v", err)
	}
	gotDec, err := store.GetMergeDecision(ctx, tenantID, "dec_pg_1")
	if err != nil || gotDec.Status != MergeDecisionLanded {
		t.Fatalf("GetMergeDecision = (%+v, %v)", gotDec, err)
	}

	// Cleanup via DeleteRuleset with If-Match version 2.
	if err := store.DeleteRuleset(ctx, tenantID, RulesetScopeOrg, "org_pg_1", rs.ID, 2); err != nil {
		t.Fatalf("DeleteRuleset: %v", err)
	}
}
