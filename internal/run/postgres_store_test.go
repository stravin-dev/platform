package run

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type recordedSQL struct {
	sql  string
	args []any
}

type fakePGXRow struct {
	values []any
	err    error
}

func (r *fakePGXRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return scanFakeValues(dest, r.values)
}

type fakePGXRows struct {
	data   [][]any
	idx    int
	closed bool
	err    error
}

func (r *fakePGXRows) Close()                                       { r.closed = true }
func (r *fakePGXRows) Err() error                                   { return r.err }
func (r *fakePGXRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakePGXRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakePGXRows) RawValues() [][]byte                          { return nil }
func (r *fakePGXRows) Conn() *pgx.Conn                              { return nil }
func (r *fakePGXRows) Values() ([]any, error)                       { return nil, nil }
func (r *fakePGXRows) TypeMap() *pgtype.Map                         { return nil }

func (r *fakePGXRows) Next() bool {
	if r.closed || r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *fakePGXRows) Scan(dest ...any) error {
	return scanFakeValues(dest, r.data[r.idx-1])
}

func scanFakeValues(dest, src []any) error {
	if len(dest) != len(src) {
		return fmt.Errorf("scan column mismatch: dest=%d src=%d", len(dest), len(src))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = src[i].(string)
		case *[]byte:
			*d = append([]byte(nil), src[i].([]byte)...)
		case *int64:
			*d = src[i].(int64)
		case *int:
			*d = src[i].(int)
		case *bool:
			*d = src[i].(bool)
		case *time.Time:
			*d = src[i].(time.Time)
		case **time.Time:
			if src[i] == nil {
				*d = nil
			} else {
				*d = src[i].(*time.Time)
			}
		default:
			return fmt.Errorf("unsupported scan dest %T", dest[i])
		}
	}
	return nil
}

type fakePGXQuerier struct {
	recorded []recordedSQL
	execErr  error
	rowQueue []*fakePGXRow
	rowsSeq  []*fakePGXRows
}

func (q *fakePGXQuerier) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	q.recorded = append(q.recorded, recordedSQL{sql: sql, args: args})
	if q.execErr != nil {
		return pgconn.CommandTag{}, q.execErr
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (q *fakePGXQuerier) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.recorded = append(q.recorded, recordedSQL{sql: sql, args: args})
	if len(q.rowsSeq) == 0 {
		return &fakePGXRows{}, nil
	}
	r := q.rowsSeq[0]
	q.rowsSeq = q.rowsSeq[1:]
	return r, nil
}

func (q *fakePGXQuerier) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.recorded = append(q.recorded, recordedSQL{sql: sql, args: args})
	if len(q.rowQueue) == 0 {
		return &fakePGXRow{err: pgx.ErrNoRows}
	}
	r := q.rowQueue[0]
	q.rowQueue = q.rowQueue[1:]
	return r
}

func TestPostgresStore_EnsureSchemaIncludesProvenanceAndRevisions(t *testing.T) {
	t.Parallel()

	fq := &fakePGXQuerier{}
	store := newPostgresStoreWithQuerier(fq)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if len(fq.recorded) != 1 {
		t.Fatalf("expected 1 DDL exec, got %d", len(fq.recorded))
	}
	ddl := fq.recorded[0].sql
	for _, want := range []string{
		"workflow_source",
		"workflow_source_oid",
		"runner_pool_class",
		"check_binding_digest",
		"run.commit_check_revisions",
		"PRIMARY KEY (tenant_id, id)",
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("EnsureSchema DDL missing %q", want)
		}
	}
}

func TestPostgresStore_RecordAndFindReusableVerdictByBindingDigest(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	digest := ComputeCheckBindingDigest(CheckBinding{
		AppID:           DefaultAppID,
		CheckName:       "security-scan",
		RunnerPoolClass: RunnerPoolClassTrusted,
		WorkflowPath:    ".stravin/workflows/security.yml",
		WorkflowSource:  WorkflowSourceTargetBranch,
	})

	fq := &fakePGXQuerier{
		rowQueue: []*fakePGXRow{
			{
				values: []any{
					"acme", "vrd_1", "acme/app", "run_1", "", "",
					"1111", "tree_1", "security-scan", DefaultAppID, PoolGate, string(RunnerPoolClassTrusted),
					".stravin/workflows/security.yml", string(WorkflowSourceTargetBranch), "base_oid_1", "merge_group", digest,
					"v1", string(ConclusionSuccess), false, now,
				},
			},
		},
	}
	store := newPostgresStoreWithQuerier(fq)

	if err := store.RecordVerdict(context.Background(), CheckVerdict{
		ID:                "vrd_1",
		TenantID:          "acme",
		RepoID:            "acme/app",
		RunID:             "run_1",
		CommitOID:         "1111",
		TreeOID:           "tree_1",
		CheckName:         "security-scan",
		AppID:             DefaultAppID,
		RunnerPool:        PoolGate,
		WorkflowPath:      ".stravin/workflows/security.yml",
		WorkflowSource:    WorkflowSourceTargetBranch,
		WorkflowSourceOID: "base_oid_1",
		TriggerEvent:      "merge_group",
		PolicyVersion:     "v1",
		Conclusion:        ConclusionSuccess,
		CreatedAt:         now,
	}); err != nil {
		t.Fatalf("RecordVerdict: %v", err)
	}

	got, ok, err := store.FindReusableVerdict(context.Background(), TreeOIDReuseKey{
		TenantID:           "acme",
		RepoID:             "acme/app",
		TreeOID:            "tree_1",
		CheckName:          "security-scan",
		AppID:              DefaultAppID,
		RunnerPool:         PoolGate,
		CheckBindingDigest: digest,
		WorkflowSourceOID:  "base_oid_1",
		PolicyVersion:      "v99", // unrelated ruleset edit must not appear in WHERE
	})
	if err != nil || !ok {
		t.Fatalf("FindReusableVerdict: ok=%v err=%v", ok, err)
	}
	if got.CheckBindingDigest != digest || got.WorkflowSourceOID != "base_oid_1" {
		t.Fatalf("unexpected verdict: %+v", got)
	}

	// Verify SQL binds on check_binding_digest + workflow_source_oid (NOT policy_version) with leading tenant_id.
	findSQL := fq.recorded[1].sql
	if !strings.Contains(findSQL, "WHERE tenant_id = $1") {
		t.Fatalf("missing leading tenant_id predicate: %s", findSQL)
	}
	if !strings.Contains(findSQL, "check_binding_digest = $7 AND workflow_source_oid = $8") {
		t.Fatalf("expected check_binding_digest + workflow_source_oid filter, got: %s", findSQL)
	}
	if strings.Contains(findSQL, "policy_version =") {
		t.Fatalf("FindReusableVerdict with CheckBindingDigest must NOT filter on policy_version: %s", findSQL)
	}
}

func TestPostgresStore_BumpAndListCommitChecksBatchedZeroNPlus1(t *testing.T) {
	t.Parallel()

	t1 := time.Now().UTC().Add(-2 * time.Minute)
	t2 := time.Now().UTC().Add(-1 * time.Minute)
	digestSec := ComputeCheckBindingDigest(CheckBinding{
		AppID:           DefaultAppID,
		CheckName:       "security-scan",
		RunnerPoolClass: RunnerPoolClassTrusted,
		WorkflowPath:    ".stravin/workflows/security.yml",
		WorkflowSource:  WorkflowSourceTargetBranch,
	})

	fq := &fakePGXQuerier{
		rowQueue: []*fakePGXRow{
			{values: []any{int64(7)}}, // BumpCommitChecksStateRev
			{values: []any{int64(7)}}, // ListCommitChecks rev query
		},
		rowsSeq: []*fakePGXRows{
			{
				// Verdicts query (DISTINCT ON)
				data: [][]any{
					{
						"acme", "vrd_sec", "acme/app", "run_1", "", "",
						"cccc", "tree_1", "security-scan", DefaultAppID, PoolProtected, string(RunnerPoolClassTrusted),
						".stravin/workflows/security.yml", string(WorkflowSourceTargetBranch), "base_1", "pull_request", digestSec,
						"v1", string(ConclusionSkipped), false, t1,
					},
				},
			},
			{
				// Active jobs query (single batched JOIN)
				data: [][]any{
					{
						"job_lint", "run_2", "lint", PoolProtected, string(JobStatusInProgress), t2,
						DefaultAppID, ".stravin/workflows/ci.yml", string(WorkflowSourceTargetBranch), "base_1", "pull_request",
					},
				},
			},
		},
	}

	store := newPostgresStoreWithQuerier(fq)

	rev, err := store.BumpCommitChecksStateRev(context.Background(), "acme", "acme/app", "cccc")
	if err != nil {
		t.Fatalf("BumpCommitChecksStateRev: %v", err)
	}
	if rev != 7 {
		t.Fatalf("expected rev=7, got %d", rev)
	}

	res, err := store.ListCommitChecks(context.Background(), "acme", "acme/app", "cccc")
	if err != nil {
		t.Fatalf("ListCommitChecks: %v", err)
	}
	if res.ChecksStateRev != 7 || len(res.Checks) != 2 {
		t.Fatalf("unexpected ListCommitChecks result: %+v", res)
	}
	// Total queries: 1 bump + 3 batched queries for ListCommitChecks (zero N+1).
	if len(fq.recorded) != 4 {
		t.Fatalf("expected 4 total queries (1 bump + 3 batched), got %d", len(fq.recorded))
	}
	for i, q := range fq.recorded {
		if q.args[0] != "acme" {
			t.Fatalf("query %d missing leading tenant_id arg: %v", i, q.args)
		}
	}
	if res.Checks[0].CheckName != "lint" || res.Checks[0].Conclusion != ConclusionInProgress {
		t.Fatalf("expected active lint job IN_PROGRESS, got %+v", res.Checks[0])
	}
	if res.Checks[1].CheckName != "security-scan" || res.Checks[1].Conclusion != ConclusionSkipped || res.Checks[1].CheckBindingDigest != digestSec {
		t.Fatalf("expected security-scan SKIPPED with digest, got %+v", res.Checks[1])
	}
}
