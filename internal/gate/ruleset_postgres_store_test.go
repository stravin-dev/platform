package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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

	ids, types, params, bypassPols, bypassActors, disallowAuth, created, updated := buildRulesBatchParams(rs)
	if len(ids) != 2 || len(types) != 2 || len(params) != 2 || len(bypassPols) != 2 || len(bypassActors) != 2 || len(disallowAuth) != 2 || len(created) != 2 || len(updated) != 2 {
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
	mIDs, mRepoIDs, rsIDs, sTypes, sIDs, depths, cats, enfs, vers, setVers, mUpd := buildMatchedRulesetsBatchParams(matches)
	if len(mIDs) != 1 || mRepoIDs[0] != "repo_1" || rsIDs[0] != "rs_1" || sTypes[0] != "org" || sIDs[0] != "org_1" ||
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

type recordedSQL struct {
	query string
	args  []any
}

type fakePgRows struct {
	pgx.Rows
	rows   [][]any
	idx    int
	closed bool
}

func (f *fakePgRows) Next() bool {
	if f.idx >= len(f.rows) {
		return false
	}
	f.idx++
	return true
}

func (f *fakePgRows) Scan(dest ...any) error {
	row := f.rows[f.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan dest len %d != row len %d", len(dest), len(row))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *int64:
			*d = row[i].(int64)
		default:
			return fmt.Errorf("unsupported fake scan type %T", dest[i])
		}
	}
	return nil
}

func (f *fakePgRows) Err() error { return nil }
func (f *fakePgRows) Close()     { f.closed = true }

type fakePgTx struct {
	execs      []recordedSQL
	queries    []recordedSQL
	queryQueue [][][]any
}

func (f *fakePgTx) Exec(_ context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	f.execs = append(f.execs, recordedSQL{query: sql, args: arguments})
	return pgconn.CommandTag{}, nil
}

func (f *fakePgTx) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.queries = append(f.queries, recordedSQL{query: sql, args: args})
	var rows [][]any
	if len(f.queryQueue) > 0 {
		rows = f.queryQueue[0]
		f.queryQueue = f.queryQueue[1:]
	}
	return &fakePgRows{rows: rows}, nil
}

func TestPostgresStore_ReplaceReposMatchedRulesetsTx_BatchedSQL(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	const numRepos = 25
	matchesByRepo := make(map[string][]RepoMatchedRuleset, numRepos)
	for i := 0; i < numRepos; i++ {
		repoID := fmt.Sprintf("repo_%02d", i)
		matchesByRepo[repoID] = []RepoMatchedRuleset{
			{
				ID: "rmr_" + repoID + "_1", TenantID: "acme", RepoID: repoID, RulesetID: "rs_1",
				ScopeType: RulesetScopeOrg, ScopeID: "org_root", ScopeDepth: 0,
				TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
				PolicyVersion: 1, RulesetSetVersion: "rsv_1", UpdatedAt: now,
			},
			{
				ID: "rmr_" + repoID + "_2", TenantID: "acme", RepoID: repoID, RulesetID: "rs_2",
				ScopeType: RulesetScopeOrg, ScopeID: "org_eng", ScopeDepth: 1,
				TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
				PolicyVersion: 2, RulesetSetVersion: "rsv_1", UpdatedAt: now,
			},
		}
	}

	tx := &fakePgTx{}
	if err := replaceReposMatchedRulesetsTx(context.Background(), tx, "acme", matchesByRepo); err != nil {
		t.Fatalf("replaceReposMatchedRulesetsTx: %v", err)
	}
	if len(tx.queries) != 0 || len(tx.execs) != 2 {
		t.Fatalf("SQL calls = (%d queries, %d execs), want (0, 2) for %d repos", len(tx.queries), len(tx.execs), numRepos)
	}
	if !strings.Contains(tx.execs[0].query, "repo_id = ANY($2)") {
		t.Fatalf("expected batched ANY($2) DELETE, got: %s", tx.execs[0].query)
	}
	if repoIDs, ok := tx.execs[0].args[1].([]string); !ok || len(repoIDs) != numRepos {
		t.Fatalf("DELETE repo_ids arg len = %v, want %d", tx.execs[0].args[1], numRepos)
	}
	if !strings.Contains(tx.execs[1].query, "FROM UNNEST(") {
		t.Fatalf("expected batched UNNEST INSERT, got: %s", tx.execs[1].query)
	}
	if ids, ok := tx.execs[1].args[1].([]string); !ok || len(ids) != numRepos*2 {
		t.Fatalf("INSERT ids arg len = %v, want %d", tx.execs[1].args[1], numRepos*2)
	}

	// Clearing repos with zero matches performs only 1 batched DELETE.
	txClear := &fakePgTx{}
	if err := replaceReposMatchedRulesetsTx(context.Background(), txClear, "acme", map[string][]RepoMatchedRuleset{"repo_00": nil, "repo_01": nil}); err != nil {
		t.Fatalf("replaceReposMatchedRulesetsTx clear: %v", err)
	}
	if len(txClear.execs) != 1 {
		t.Fatalf("clear execs = %d, want 1", len(txClear.execs))
	}
}

func TestPostgresStore_MigrateBranchPoliciesTx_BatchedSQL(t *testing.T) {
	t.Parallel()

	const numPolicies = 20
	insertedRows := make([][]any, numPolicies)
	matchRows := make([][]any, numPolicies)
	for i := 0; i < numPolicies; i++ {
		rsID := fmt.Sprintf("rs_bp_%02d", i)
		repoID := fmt.Sprintf("repo_%02d", i)
		insertedRows[i] = []any{rsID, repoID}
		matchRows[i] = []any{repoID, rsID, string(EnforcementActive), int64(1)}
	}

	tx := &fakePgTx{
		queryQueue: [][][]any{insertedRows, matchRows},
	}
	migrated, err := migrateBranchPoliciesTx(context.Background(), tx, "acme")
	if err != nil {
		t.Fatalf("migrateBranchPoliciesTx: %v", err)
	}
	if migrated != numPolicies {
		t.Fatalf("migrated = %d, want %d", migrated, numPolicies)
	}
	// Strictly O(1) SQL statements: 2 queries + 3 execs = 5 statements regardless of numPolicies.
	if len(tx.queries) != 2 || len(tx.execs) != 3 {
		t.Fatalf("SQL calls = (%d queries, %d execs), want (2, 3) for %d policies", len(tx.queries), len(tx.execs), numPolicies)
	}
	if !strings.Contains(tx.queries[0].query, "INSERT INTO gate.rulesets") || !strings.Contains(tx.queries[0].query, "RETURNING id, scope_id") {
		t.Fatalf("expected batched rulesets INSERT RETURNING, got: %s", tx.queries[0].query)
	}
	if !strings.Contains(tx.execs[0].query, "INSERT INTO gate.ruleset_rules") || !strings.Contains(tx.execs[0].query, "rs.id = ANY($2)") {
		t.Fatalf("expected batched ruleset_rules INSERT, got: %s", tx.execs[0].query)
	}
	if !strings.Contains(tx.execs[1].query, "INSERT INTO gate.repo_matched_rulesets") || !strings.Contains(tx.execs[1].query, "rs.id = ANY($2)") {
		t.Fatalf("expected batched repo_matched_rulesets INSERT, got: %s", tx.execs[1].query)
	}
	if !strings.Contains(tx.execs[2].query, "UPDATE gate.repo_matched_rulesets") || !strings.Contains(tx.execs[2].query, "FROM UNNEST(") {
		t.Fatalf("expected batched UNNEST ruleset_set_version UPDATE, got: %s", tx.execs[2].query)
	}
	wantVer := ComputeRulesetSetVersion([]RepoMatchedRuleset{{
		RepoID: "repo_00", RulesetID: "rs_bp_00", Enforcement: EnforcementActive, PolicyVersion: 1,
	}})
	gotVers, ok := tx.execs[2].args[2].([]string)
	if !ok || len(gotVers) != numPolicies || gotVers[0] != wantVer {
		t.Fatalf("batched setVersions[0] = %v, want %q (len %d)", gotVers, wantVer, numPolicies)
	}

	// Idempotent re-run when 0 new rows are inserted executes only 1 SQL query and 0 execs.
	txNoop := &fakePgTx{queryQueue: [][][]any{{}}}
	migrated2, err := migrateBranchPoliciesTx(context.Background(), txNoop, "acme")
	if err != nil || migrated2 != 0 {
		t.Fatalf("idempotent migrateBranchPoliciesTx = (%d, %v), want (0, nil)", migrated2, err)
	}
	if len(txNoop.queries) != 1 || len(txNoop.execs) != 0 {
		t.Fatalf("idempotent SQL calls = (%d queries, %d execs), want (1, 0)", len(txNoop.queries), len(txNoop.execs))
	}
}

type fakeQueueEntryRow struct {
	vals []any
}

func (r fakeQueueEntryRow) Scan(dest ...any) error {
	if len(dest) != len(r.vals) {
		return fmt.Errorf("scan dest count %d != vals count %d", len(dest), len(r.vals))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = r.vals[i].(string)
		case *int:
			*d = r.vals[i].(int)
		case *bool:
			*d = r.vals[i].(bool)
		case *[]byte:
			*d = r.vals[i].([]byte)
		case *time.Time:
			*d = r.vals[i].(time.Time)
		default:
			return fmt.Errorf("unsupported scan dest type %T at index %d", dest[i], i)
		}
	}
	return nil
}

func TestPostgresStore_QueueEntryBypassScanRoundTrip(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Microsecond)
	orig := &MergeQueueEntry{
		ID:                          "qe_bypass_1",
		TenantID:                    "t_pg_q",
		RepoID:                      "repo_1",
		TargetBranch:                "main",
		PullRequestID:               "pr_42",
		StackID:                     "stk_1",
		StackMergeMode:              StackMergeModeFullStackAtomic,
		HeadCommitOID:               "head_aaa",
		TreeOID:                     "tree_aaa",
		SpeculativeBatchID:          "sb_1",
		PolicyVersion:               "pv_1",
		Priority:                    PriorityHigh,
		Position:                    1,
		State:                       EntryStateTesting,
		InfraRetryCount:             0,
		EnqueuedBy:                  "usr_release",
		BypassRuleIDs:               []string{"rr_appr", "rr_codeowners"},
		BypassAllFailing:            true,
		AcknowledgedRuleIDs:         []string{"rr_appr", "rr_codeowners", "rr_mq"},
		BypassReason:                "Sev-1 hotfix",
		BypassEvaluatedPolicyDigest: "epd_deadbeef",
		BypassRulesetVersions: []RulesetVersionSnapshot{
			{RulesetID: "rs_org", PolicyVersion: 2},
			{RulesetID: "rs_repo", PolicyVersion: 5},
		},
		EnqueuedAt: now,
		UpdatedAt:  now,
	}

	bypassJSON, ackJSON, rsVerJSON, err := marshalQueueEntryBypassJSON(orig)
	if err != nil {
		t.Fatalf("marshalQueueEntryBypassJSON: %v", err)
	}
	row := fakeQueueEntryRow{
		vals: []any{
			orig.TenantID, orig.ID, orig.RepoID, orig.TargetBranch, orig.PullRequestID,
			orig.StackID, string(orig.StackMergeMode), []byte("[]"), orig.HeadCommitOID, orig.TreeOID,
			orig.SpeculativeBatchID, orig.PolicyVersion, string(orig.Priority), orig.Position, string(orig.State),
			orig.InfraRetryCount, orig.EvictionReason, orig.EnqueuedBy,
			bypassJSON, orig.BypassAllFailing, ackJSON,
			orig.BypassReason, orig.BypassEvaluatedPolicyDigest, rsVerJSON,
			orig.EnqueuedAt, orig.UpdatedAt,
		},
	}

	got, err := scanQueueEntry(row)
	if err != nil {
		t.Fatalf("scanQueueEntry: %v", err)
	}
	if len(got.BypassRuleIDs) != 2 || got.BypassRuleIDs[0] != "rr_appr" || got.BypassRuleIDs[1] != "rr_codeowners" {
		t.Fatalf("BypassRuleIDs = %v, want %v", got.BypassRuleIDs, orig.BypassRuleIDs)
	}
	if !got.BypassAllFailing {
		t.Fatalf("BypassAllFailing = false, want true")
	}
	if len(got.AcknowledgedRuleIDs) != 3 || got.AcknowledgedRuleIDs[2] != "rr_mq" {
		t.Fatalf("AcknowledgedRuleIDs = %v, want %v", got.AcknowledgedRuleIDs, orig.AcknowledgedRuleIDs)
	}
	if got.BypassReason != orig.BypassReason || got.BypassEvaluatedPolicyDigest != orig.BypassEvaluatedPolicyDigest {
		t.Fatalf("bypass reason/digest mismatch: got (%q, %q), want (%q, %q)",
			got.BypassReason, got.BypassEvaluatedPolicyDigest, orig.BypassReason, orig.BypassEvaluatedPolicyDigest)
	}
	if len(got.BypassRulesetVersions) != 2 || got.BypassRulesetVersions[0].RulesetID != "rs_org" || got.BypassRulesetVersions[1].PolicyVersion != 5 {
		t.Fatalf("BypassRulesetVersions = %+v, want %+v", got.BypassRulesetVersions, orig.BypassRulesetVersions)
	}
}

func TestPostgresStore_QueueEntryBypassIntegration(t *testing.T) {
	dsn := os.Getenv("STRAVIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STRAVIN_TEST_POSTGRES_DSN not set; skipping live Postgres queue bypass round-trip test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pool, err := db.NewPool(ctx, db.Config{DSN: dsn})
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer pool.Close()

	store := NewPostgresStore(pool)
	tenantID := "t_pg_q_bypass_" + time.Now().UTC().Format("150405.000000")
	now := time.Now().UTC().Truncate(time.Microsecond)

	entry := &MergeQueueEntry{
		ID:                          "qe_pg_bypass_1",
		TenantID:                    tenantID,
		RepoID:                      "repo_pg_1",
		TargetBranch:                "main",
		PullRequestID:               "pr_pg_1",
		StackMergeMode:              StackMergeModeFullStackAtomic,
		HeadCommitOID:               "head_111",
		TreeOID:                     "tree_111",
		PolicyVersion:               "pv_1",
		Priority:                    PriorityNormal,
		Position:                    1,
		State:                       EntryStateQueued,
		EnqueuedBy:                  "usr_release",
		BypassRuleIDs:               []string{"rr_appr"},
		BypassAllFailing:            true,
		AcknowledgedRuleIDs:         []string{"rr_appr", "rr_mq"},
		BypassReason:                "Emergency production fix",
		BypassEvaluatedPolicyDigest: "epd_1234567890",
		BypassRulesetVersions:       []RulesetVersionSnapshot{{RulesetID: "rs_1", PolicyVersion: 3}},
		EnqueuedAt:                  now,
		UpdatedAt:                   now,
	}
	if err := store.CreateQueueEntry(ctx, entry); err != nil {
		t.Fatalf("CreateQueueEntry: %v", err)
	}

	got, err := store.GetQueueEntry(ctx, tenantID, entry.ID)
	if err != nil {
		t.Fatalf("GetQueueEntry(after create): %v", err)
	}
	if len(got.BypassRuleIDs) != 1 || got.BypassRuleIDs[0] != "rr_appr" || !got.BypassAllFailing ||
		len(got.AcknowledgedRuleIDs) != 2 || got.BypassReason != entry.BypassReason ||
		got.BypassEvaluatedPolicyDigest != entry.BypassEvaluatedPolicyDigest ||
		len(got.BypassRulesetVersions) != 1 || got.BypassRulesetVersions[0].PolicyVersion != 3 {
		t.Fatalf("GetQueueEntry(after create) dropped bypass fields: %+v", got)
	}

	got.State = EntryStateTesting
	got.BypassReason = "Updated emergency justification"
	got.BypassRuleIDs = []string{"rr_appr", "rr_sig"}
	got.UpdatedAt = now.Add(time.Second)
	if err := store.UpdateQueueEntry(ctx, got); err != nil {
		t.Fatalf("UpdateQueueEntry: %v", err)
	}

	got2, err := store.GetQueueEntry(ctx, tenantID, entry.ID)
	if err != nil {
		t.Fatalf("GetQueueEntry(after update): %v", err)
	}
	if got2.State != EntryStateTesting || got2.BypassReason != "Updated emergency justification" ||
		len(got2.BypassRuleIDs) != 2 || got2.BypassRuleIDs[1] != "rr_sig" ||
		len(got2.BypassRulesetVersions) != 1 || got2.BypassRulesetVersions[0].RulesetID != "rs_1" {
		t.Fatalf("GetQueueEntry(after update) mismatch: %+v", got2)
	}
}
