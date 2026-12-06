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

	"github.com/jackc/pgx/v5/pgconn"

	"stravin.dev/platform/pkg/db"
)

type auditFakePgTx struct {
	fakePgTx
	execTags []pgconn.CommandTag
}

func (f *auditFakePgTx) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	_, _ = f.fakePgTx.Exec(ctx, sql, arguments...)
	if len(f.execTags) > 0 {
		tag := f.execTags[0]
		f.execTags = f.execTags[1:]
		return tag, nil
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func TestPostgresStore_CommitRuleEvaluationBatchTx_BatchedSQLAndPreHashDedup(t *testing.T) {
	t.Parallel()

	chain := AuditChainKey{
		TenantID:       "acme",
		TableName:      AuditTableRuleEvaluations,
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_1",
		ChainPartition: 3,
	}
	genesis := ComputeGenesisHash("acme", chain.ChainID())
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 25 candidates: 5 already committed in DB, 2 in-batch duplicates -> 18 net new rows.
	candidates := make([]*RuleEvaluationRecord, 0, 25)
	for i := 0; i < 23; i++ {
		candidates = append(candidates, &RuleEvaluationRecord{
			TenantID:           "acme",
			ID:                 fmt.Sprintf("ev_%02d", i),
			OrgID:              "org_1",
			RepoID:             "repo_1",
			TargetCategory:     RulesetCategoryBranch,
			TargetRef:          "refs/heads/main",
			EventKind:          AuditEventPRMerge,
			DecisionID:         fmt.Sprintf("dec_%02d", i),
			Source:             AuditSourceGate,
			ActorID:            "usr_1",
			ActorKind:          AuditActorHuman,
			EnforcedResult:     AuditEnforcedPassed,
			ShadowResult:       ShadowResultNone,
			RulesetResultsJSON: json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
			ChainPartition:     3,
			OccurredAt:         now,
		})
	}
	// Add 2 in-batch duplicates (dec_10, dec_11).
	candidates = append(candidates,
		&RuleEvaluationRecord{TenantID: "acme", ID: "ev_dup_1", RepoID: "repo_1", DecisionID: "dec_10", OccurredAt: now},
		&RuleEvaluationRecord{TenantID: "acme", ID: "ev_dup_2", RepoID: "repo_1", DecisionID: "dec_11", OccurredAt: now},
	)

	// Simulate DB already having dec_00..dec_04 committed.
	headRows := [][]any{{int64(5), genesis, "worker-1", int64(2)}}
	committedRows := [][]any{{"dec_00"}, {"dec_01"}, {"dec_02"}, {"dec_03"}, {"dec_04"}}

	tx := &auditFakePgTx{
		fakePgTx: fakePgTx{
			queryQueue: [][][]any{headRows, committedRows},
		},
		execTags: []pgconn.CommandTag{
			pgconn.NewCommandTag("INSERT 0 18"),
			pgconn.NewCommandTag("UPDATE 1"),
		},
	}

	var linkedInputCount int
	res, err := commitRuleEvaluationBatchTx(
		context.Background(),
		tx,
		chain,
		"worker-1",
		2,
		candidates,
		func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error) {
			linkedInputCount = len(newCandidates)
			return LinkRuleEvaluationBatch(head, newCandidates)
		},
	)
	if err != nil {
		t.Fatalf("commitRuleEvaluationBatchTx: %v", err)
	}
	if linkedInputCount != 18 || res.Inserted != 18 || res.Deduped != 7 || res.NewHeadSeq != 23 {
		t.Fatalf("result = %+v (linkedInputCount=%d), want Inserted=18 Deduped=7 NewHeadSeq=23", res, linkedInputCount)
	}
	// Strictly O(1) SQL statements: 2 queries + 2 execs = 4 statements total (ZERO N+1 SQL).
	if len(tx.queries) != 2 || len(tx.execs) != 2 {
		t.Fatalf("SQL calls = (%d queries, %d execs), want (2, 2)", len(tx.queries), len(tx.execs))
	}
	if !strings.Contains(tx.queries[1].query, "decision_id = ANY($2)") {
		t.Fatalf("expected batched ANY($2) pre-hash dedup query, got: %s", tx.queries[1].query)
	}
	if !strings.Contains(tx.execs[0].query, "FROM UNNEST(") {
		t.Fatalf("expected single multi-row UNNEST INSERT, got: %s", tx.execs[0].query)
	}
	if ids, ok := tx.execs[0].args[1].([]string); !ok || len(ids) != 18 {
		t.Fatalf("UNNEST INSERT ids len = %v, want 18", tx.execs[0].args[1])
	}
	if !strings.Contains(tx.execs[1].query, "UPDATE gate.audit_chain_heads") || !strings.Contains(tx.execs[1].query, "lease_token = $4") {
		t.Fatalf("expected fenced audit_chain_heads UPDATE, got: %s", tx.execs[1].query)
	}

	// Fenced UPDATE affecting 0 rows MUST return ErrAuditLeaseConflict.
	txConflict := &auditFakePgTx{
		fakePgTx: fakePgTx{
			queryQueue: [][][]any{headRows, {}},
		},
		execTags: []pgconn.CommandTag{
			pgconn.NewCommandTag("INSERT 0 1"),
			pgconn.NewCommandTag("UPDATE 0"),
		},
	}
	_, err = commitRuleEvaluationBatchTx(context.Background(), txConflict, chain, "worker-1", 2, candidates[:1], LinkRuleEvaluationBatch)
	if !errors.Is(err, ErrAuditLeaseConflict) {
		t.Fatalf("expected ErrAuditLeaseConflict when fenced UPDATE affects 0 rows, got: %v", err)
	}
}

func TestPostgresStore_CommitRulesetAuditLogBatchTx_BatchedSQL(t *testing.T) {
	t.Parallel()

	chain := AuditChainKey{
		TenantID:       "acme",
		TableName:      AuditTableRulesetAuditLog,
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_1",
		ChainPartition: 0,
	}
	genesis := ComputeGenesisHash("acme", chain.ChainID())
	now := time.Now().UTC().Truncate(time.Microsecond)

	candidates := []*RulesetAuditLogRecord{
		{
			TenantID:   "acme",
			ID:         "ral_1",
			Action:     AuditActionCreate,
			ActorID:    "usr_1",
			ActorKind:  AuditActorHuman,
			ScopeType:  RulesetScopeOrg,
			ScopeID:    "org_1",
			RulesetID:  "rs_1",
			BeforeJSON: json.RawMessage(`{}`),
			AfterJSON:  json.RawMessage(`{"name":"main"}`),
			DedupID:    "dedup_1",
			OccurredAt: now,
		},
		{
			TenantID:   "acme",
			ID:         "ral_2",
			Action:     AuditActionEnforcementChange,
			ActorID:    "usr_1",
			ActorKind:  AuditActorHuman,
			ScopeType:  RulesetScopeOrg,
			ScopeID:    "org_1",
			RulesetID:  "rs_1",
			BeforeJSON: json.RawMessage(`{"enforcement":"active"}`),
			AfterJSON:  json.RawMessage(`{"enforcement":"evaluate"}`),
			DedupID:    "dedup_2",
			OccurredAt: now,
		},
	}

	tx := &auditFakePgTx{
		fakePgTx: fakePgTx{
			queryQueue: [][][]any{
				{{int64(0), genesis, "worker-cfg", int64(1)}},
				{{"dedup_1"}}, // dedup_1 already committed
			},
		},
		execTags: []pgconn.CommandTag{
			pgconn.NewCommandTag("INSERT 0 1"),
			pgconn.NewCommandTag("UPDATE 1"),
		},
	}

	res, err := commitRulesetAuditLogBatchTx(context.Background(), tx, chain, "worker-cfg", 1, candidates, LinkRulesetAuditLogBatch)
	if err != nil {
		t.Fatalf("commitRulesetAuditLogBatchTx: %v", err)
	}
	if res.Inserted != 1 || res.Deduped != 1 || res.NewHeadSeq != 1 {
		t.Fatalf("result = %+v, want Inserted=1 Deduped=1 NewHeadSeq=1", res)
	}
	if len(tx.queries) != 2 || len(tx.execs) != 2 {
		t.Fatalf("SQL calls = (%d queries, %d execs), want (2, 2)", len(tx.queries), len(tx.execs))
	}
	if !strings.Contains(tx.execs[0].query, "FROM UNNEST(") {
		t.Fatalf("expected UNNEST INSERT, got: %s", tx.execs[0].query)
	}
}

func TestPostgresStore_AuditIntegration(t *testing.T) {
	dsn := os.Getenv("STRAVIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STRAVIN_TEST_POSTGRES_DSN not set; skipping live Postgres audit test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pool, err := db.NewPool(ctx, db.Config{DSN: dsn})
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer pool.Close()

	store := NewPostgresStore(pool)
	tenantID := "t_pg_audit_" + time.Now().UTC().Format("150405.000000")
	now := time.Now().UTC().Truncate(time.Microsecond)

	if err := store.EnsureMonthlyPartition(ctx, AuditTableRuleEvaluations, now); err != nil {
		t.Fatalf("EnsureMonthlyPartition: %v", err)
	}

	part := ChainPartitionForEventID("ev_pg_1")
	chain := AuditChainKey{
		TenantID:       tenantID,
		TableName:      AuditTableRuleEvaluations,
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_pg_1",
		ChainPartition: part,
	}
	head, err := store.AcquireAuditChainLease(ctx, AcquireChainLeaseRequest{
		Chain:      chain,
		LeaseOwner: "pg-test-worker",
		LeaseTTL:   30 * time.Second,
		Now:        now,
	})
	if err != nil {
		t.Fatalf("AcquireAuditChainLease: %v", err)
	}

	res, err := store.CommitRuleEvaluationBatch(ctx, chain, "pg-test-worker", head.LeaseToken, []*RuleEvaluationRecord{
		{
			TenantID:           tenantID,
			ID:                 "ev_pg_1",
			OrgID:              "org_pg_1",
			RepoID:             "repo_pg_1",
			TargetCategory:     RulesetCategoryBranch,
			TargetRef:          "refs/heads/main",
			EventKind:          AuditEventPRMerge,
			DecisionID:         "dec_pg_audit_1",
			Source:             AuditSourceGate,
			ActorID:            "usr_1",
			ActorKind:          AuditActorHuman,
			EnforcedResult:     AuditEnforcedPassed,
			ShadowResult:       ShadowResultNone,
			RulesetResultsJSON: json.RawMessage(`{"rulesets":[{"ruleset_id":"rs_1","policy_version":1,"enforcement":"active"}],"rule_outcomes":[]}`),
			ChainPartition:     part,
			OccurredAt:         now,
		},
	}, LinkRuleEvaluationBatch)
	if err != nil || res.Inserted != 1 {
		t.Fatalf("CommitRuleEvaluationBatch = (%+v, %v)", res, err)
	}

	rows, err := store.ListRuleEvaluationsByChain(ctx, tenantID, "repo_pg_1", part, 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListRuleEvaluationsByChain = (%d, %v)", len(rows), err)
	}
	if err := VerifyRuleEvaluationChain(tenantID, "repo_pg_1", part, rows); err != nil {
		t.Fatalf("VerifyRuleEvaluationChain after Postgres round-trip failed: %v", err)
	}

	if err := store.UpsertAuditRetentionPolicy(ctx, &AuditRetentionPolicy{
		TenantID:             tenantID,
		ScopeType:            RulesetScopeOrg,
		ScopeID:              "org_pg_1",
		RetentionYears:       7,
		AuditAllPassedPushes: true,
		LegalHold:            true,
		LegalHoldReason:      "SOC2 audit",
	}); err != nil {
		t.Fatalf("UpsertAuditRetentionPolicy: %v", err)
	}
	pol, err := store.GetAuditRetentionPolicy(ctx, tenantID, RulesetScopeOrg, "org_pg_1")
	if err != nil || !pol.AuditAllPassedPushes || !pol.LegalHold {
		t.Fatalf("GetAuditRetentionPolicy = (%+v, %v)", pol, err)
	}
}
