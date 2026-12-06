package review

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestNonNilStringSliceForRepositoryTopics(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		in   []string
		want string
	}{
		{name: "nil topics", in: nil, want: "{}"},
		{name: "empty topics", in: []string{}, want: "{}"},
		{name: "populated topics", in: []string{"git", "stravin"}, want: "{git,stravin}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := pgtype.NewMap()
			got := nonNilStringSlice(tc.in)
			if got == nil {
				t.Fatalf("nonNilStringSlice(%#v) returned nil", tc.in)
			}
			buf, err := m.Encode(pgtype.TextArrayOID, pgtype.TextFormatCode, got, nil)
			if err != nil {
				t.Fatalf("pgx encode failed: %v", err)
			}
			if buf == nil {
				t.Fatalf("pgx encoded %#v as SQL NULL", got)
			}
			if string(buf) != tc.want {
				t.Fatalf("pgx encoded = %q, want %q", string(buf), tc.want)
			}
		})
	}
}

type recordedQuery struct {
	sql  string
	args []any
}

type fakeRow struct {
	values []any
	err    error
}

func (r *fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return copyScanValues(dest, r.values)
}

type fakeRows struct {
	data   [][]any
	idx    int
	closed bool
	err    error
}

func (r *fakeRows) Close()                                       { r.closed = true }
func (r *fakeRows) Err() error                                   { return r.err }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return nil, nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }

func (r *fakeRows) Next() bool {
	if r.closed || r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	return copyScanValues(dest, r.data[r.idx-1])
}

func copyScanValues(dest []any, src []any) error {
	if len(dest) != len(src) {
		return fmt.Errorf("scan column count mismatch: dest=%d src=%d", len(dest), len(src))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = src[i].(string)
		case *int64:
			*d = src[i].(int64)
		case *int32:
			*d = src[i].(int32)
		case *int:
			*d = src[i].(int)
		case *bool:
			*d = src[i].(bool)
		case *time.Time:
			*d = src[i].(time.Time)
		case *sql.NullTime:
			if src[i] == nil {
				*d = sql.NullTime{}
			} else {
				*d = sql.NullTime{Time: src[i].(time.Time), Valid: true}
			}
		case *[]byte:
			*d = src[i].([]byte)
		case *[]string:
			*d = src[i].([]string)
		case **time.Time:
			if src[i] == nil {
				*d = nil
			} else {
				t := src[i].(time.Time)
				*d = &t
			}
		default:
			return fmt.Errorf("unsupported fake scan dest %T at col %d", dest[i], i)
		}
	}
	return nil
}

type fakePgxPool struct {
	queries   []recordedQuery
	execTag   pgconn.CommandTag
	execErr   error
	row       pgx.Row
	rowsQueue []pgx.Rows
	queryErr  error
}

func (f *fakePgxPool) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	f.queries = append(f.queries, recordedQuery{sql: query, args: args})
	return f.execTag, f.execErr
}

func (f *fakePgxPool) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	f.queries = append(f.queries, recordedQuery{sql: query, args: args})
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if len(f.rowsQueue) == 0 {
		return &fakeRows{}, nil
	}
	next := f.rowsQueue[0]
	f.rowsQueue = f.rowsQueue[1:]
	return next, nil
}

func (f *fakePgxPool) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	f.queries = append(f.queries, recordedQuery{sql: query, args: args})
	if f.row == nil {
		return &fakeRow{err: pgx.ErrNoRows}
	}
	return f.row
}

func TestPostgresStore_EnsureSchema_0010Columns(t *testing.T) {
	t.Parallel()

	fp := &fakePgxPool{}
	store := &PostgresStore{pool: fp}
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if len(fp.queries) != 1 {
		t.Fatalf("expected 1 DDL exec, got %d", len(fp.queries))
	}
	ddl := fp.queries[0].sql
	for _, col := range []string{
		"commit_oid", "tree_oid", "actor_kind",
		"dismissed_by", "dismissed_at", "dismissal_reason",
		"last_pusher_id", "initiator_id", "review_state_rev",
	} {
		if !strings.Contains(ddl, col) {
			t.Fatalf("EnsureSchema DDL missing 0010 column %q", col)
		}
	}
}

func TestPostgresStore_UpdatePullRequest_AndIncrementReviewStateRev(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	fp := &fakePgxPool{execTag: pgconn.NewCommandTag("UPDATE 1")}
	store := &PostgresStore{pool: fp}
	err := store.UpdatePullRequest(context.Background(), &PullRequest{
		TenantID:       "acme",
		ID:             "pr_1",
		Title:          "Updated",
		InitiatorID:    "usr_init",
		LastPusherID:   "usr_push",
		ReviewStateRev: 99,
		TargetBranch:   "main",
		State:          PRStateOpen,
		UpdatedAt:      now,
	})
	if err != nil {
		t.Fatalf("UpdatePullRequest: %v", err)
	}
	if len(fp.queries) != 1 {
		t.Fatalf("expected 1 Exec, got %d", len(fp.queries))
	}
	if strings.Contains(fp.queries[0].sql, "review_state_rev") || strings.Contains(fp.queries[0].sql, "GREATEST") {
		t.Fatalf("UpdatePullRequest must not overwrite review_state_rev: %s", fp.queries[0].sql)
	}

	// RowsAffected == 0 -> ErrNotFound.
	fpNotFound := &fakePgxPool{execTag: pgconn.NewCommandTag("UPDATE 0")}
	if err := (&PostgresStore{pool: fpNotFound}).UpdatePullRequest(context.Background(), &PullRequest{TenantID: "acme", ID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdatePullRequest missing err = %v, want ErrNotFound", err)
	}

	// IncrementReviewStateRev executes atomic review_state_rev = review_state_rev + 1.
	fpInc := &fakePgxPool{row: &fakeRow{values: []any{int64(7)}}}
	rev, err := (&PostgresStore{pool: fpInc}).IncrementReviewStateRev(context.Background(), "acme", "pr_1")
	if err != nil || rev != 7 {
		t.Fatalf("IncrementReviewStateRev = (%d, %v), want (7, nil)", rev, err)
	}
	if !strings.Contains(fpInc.queries[0].sql, "review_state_rev = review_state_rev + 1") {
		t.Fatalf("expected atomic SQL increment, got: %s", fpInc.queries[0].sql)
	}

	// IncrementReviewStateRev missing -> ErrNotFound.
	fpIncMissing := &fakePgxPool{row: &fakeRow{err: pgx.ErrNoRows}}
	if _, err := (&PostgresStore{pool: fpIncMissing}).IncrementReviewStateRev(context.Background(), "acme", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("IncrementReviewStateRev missing err = %v, want ErrNotFound", err)
	}
}

func TestPostgresStore_Review0010Columns_GetAndDismiss(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	dismissedAt := now.Add(time.Minute)

	fp := &fakePgxPool{
		row: &fakeRow{values: []any{
			"acme", "rev_1", "pr_1", "usr_bob", string(ReviewDecisionApproved), "lgtm",
			"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			string(ActorKindAgent), "", nil, "", now,
		}},
	}
	store := &PostgresStore{pool: fp}
	got, err := store.GetReview(context.Background(), "acme", "pr_1", "rev_1")
	if err != nil {
		t.Fatalf("GetReview: %v", err)
	}
	if got.CommitOID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || got.TreeOID != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" || got.ActorKind != ActorKindAgent || got.DismissedAt != nil {
		t.Fatalf("unexpected GetReview result: %+v", got)
	}

	fpDismiss := &fakePgxPool{
		row: &fakeRow{values: []any{
			"acme", "rev_1", "pr_1", "usr_bob", string(ReviewDecisionApproved), "lgtm",
			"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			string(ActorKindHuman), "usr_maint", dismissedAt, "outdated", now,
		}},
	}
	dismissed, err := (&PostgresStore{pool: fpDismiss}).DismissReview(context.Background(), "acme", "pr_1", "rev_1", "usr_maint", "outdated", dismissedAt)
	if err != nil {
		t.Fatalf("DismissReview: %v", err)
	}
	if dismissed.DismissedBy != "usr_maint" || dismissed.DismissedAt == nil || !dismissed.DismissedAt.Equal(dismissedAt) || dismissed.DismissalReason != "outdated" {
		t.Fatalf("unexpected DismissReview result: %+v", dismissed)
	}
}

func TestPostgresStore_BatchQueries_0010(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	// Empty inputs short-circuit with 0 SQL queries.
	fpEmpty := &fakePgxPool{}
	emptyStore := &PostgresStore{pool: fpEmpty}
	if prs, err := emptyStore.GetPullRequestsByIDs(context.Background(), "acme", nil); err != nil || len(prs) != 0 {
		t.Fatalf("empty GetPullRequestsByIDs = (%v, %v)", prs, err)
	}
	if revs, err := emptyStore.ListReviewsByPRIDs(context.Background(), "acme", nil); err != nil || len(revs) != 0 {
		t.Fatalf("empty ListReviewsByPRIDs = (%v, %v)", revs, err)
	}
	if cmts, err := emptyStore.ListInlineCommentsByPRIDs(context.Background(), "acme", nil); err != nil || len(cmts) != 0 {
		t.Fatalf("empty ListInlineCommentsByPRIDs = (%v, %v)", cmts, err)
	}
	if sigs, err := emptyStore.GetCommitSignaturesByCommits(context.Background(), "acme", nil); err != nil || len(sigs) != 0 {
		t.Fatalf("empty GetCommitSignaturesByCommits = (%v, %v)", sigs, err)
	}
	if len(fpEmpty.queries) != 0 {
		t.Fatalf("empty batch calls should execute 0 SQL queries, got %d", len(fpEmpty.queries))
	}

	// Populated batch queries execute 1 batched query each with ANY($2) / unnest.
	fp := &fakePgxPool{
		rowsQueue: []pgx.Rows{
			&fakeRows{data: [][]any{
				{
					"acme", "pr_1", "repo-1", int64(1), "PR 1", "desc", "agt_1",
					"usr_init", "usr_push", int64(5),
					"feat/1", "main", "1111111111111111111111111111111111111111", "0000000000000000000000000000000000000000", "",
					"sha1", string(PRStateOpen), "", "",
					0, string(StackMergeModeFullStackAtomic), false, string(SignatureStatusUnverified),
					[]byte("[]"), []byte("[]"), []byte("[]"),
					"", now, now,
				},
			}},
			&fakeRows{data: [][]any{
				{
					"acme", "rev_1", "pr_1", "usr_bob", string(ReviewDecisionApproved), "ok",
					"1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222",
					string(ActorKindHuman), "", nil, "", now,
				},
			}},
			&fakeRows{data: [][]any{
				{
					"acme", "cmt_1", "pr_1", "thr_1", "usr_bob",
					"main.go", int32(10), "1111111111111111111111111111111111111111", "nit", "", false,
					"", nil, false, now, nil,
				},
			}},
			&fakeRows{data: [][]any{
				{
					"acme", "sig_1", "repo-1", "1111111111111111111111111111111111111111",
					string(SignatureStatusVerified), "usr_alice", "FP123", now,
				},
			}},
		},
	}
	store := &PostgresStore{pool: fp}

	prs, err := store.GetPullRequestsByIDs(context.Background(), "acme", []string{"pr_1", "pr_2"})
	if err != nil || len(prs) != 1 || prs[0].InitiatorID != "usr_init" || prs[0].LastPusherID != "usr_push" || prs[0].ReviewStateRev != 5 {
		t.Fatalf("GetPullRequestsByIDs = (%+v, %v)", prs, err)
	}
	revs, err := store.ListReviewsByPRIDs(context.Background(), "acme", []string{"pr_1", "pr_2"})
	if err != nil || len(revs["pr_1"]) != 1 || revs["pr_1"][0].TreeOID != "2222222222222222222222222222222222222222" {
		t.Fatalf("ListReviewsByPRIDs = (%+v, %v)", revs, err)
	}
	cmts, err := store.ListInlineCommentsByPRIDs(context.Background(), "acme", []string{"pr_1", "pr_2"})
	if err != nil || len(cmts["pr_1"]) != 1 || cmts["pr_1"][0].ThreadID != "thr_1" {
		t.Fatalf("ListInlineCommentsByPRIDs = (%+v, %v)", cmts, err)
	}
	key := CommitSignatureKey{RepoID: "repo-1", CommitOID: "1111111111111111111111111111111111111111"}
	sigs, err := store.GetCommitSignaturesByCommits(context.Background(), "acme", []CommitSignatureKey{key})
	if err != nil || sigs[key] == nil || sigs[key].Status != SignatureStatusVerified {
		t.Fatalf("GetCommitSignaturesByCommits = (%+v, %v)", sigs, err)
	}

	if len(fp.queries) != 4 {
		t.Fatalf("expected 4 batched SQL queries, got %d", len(fp.queries))
	}
	for i := range 3 {
		if !strings.Contains(fp.queries[i].sql, "tenant_id = $1") || !strings.Contains(fp.queries[i].sql, "ANY($2)") {
			t.Fatalf("query[%d] missing tenant_id/ANY($2): %s", i, fp.queries[i].sql)
		}
	}
	if !strings.Contains(fp.queries[3].sql, "unnest($2::text[], $3::text[])") || !strings.Contains(fp.queries[3].sql, "tenant_id = $1") {
		t.Fatalf("signature batch query missing unnest/tenant_id: %s", fp.queries[3].sql)
	}
}

func TestPostgresStoreEnsureSchemaIncludesOrgCustomProperties(t *testing.T) {
	t.Parallel()

	fp := &fakePgxPool{}
	store := &PostgresStore{pool: fp}
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if len(fp.queries) != 1 {
		t.Fatalf("expected 1 DDL exec, got %d", len(fp.queries))
	}
	ddl := fp.queries[0].sql
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS review.org_property_definitions",
		"PRIMARY KEY (tenant_id, id)",
		"idx_org_property_definitions_tenant_org_name",
		"ADD COLUMN IF NOT EXISTS custom_properties_json JSONB NOT NULL DEFAULT '{}'::jsonb",
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("EnsureSchema DDL missing %q:\n%s", want, ddl)
		}
	}
}

func TestPostgresStoreOrgPropertyDefinitionsAndRepoCustomProperties(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)

	t.Run("create_and_conflict", func(t *testing.T) {
		t.Parallel()
		fp := &fakePgxPool{execTag: pgconn.NewCommandTag("INSERT 0 1")}
		store := &PostgresStore{pool: fp}
		def := &OrgPropertyDefinition{
			ID:            "prop_1",
			TenantID:      "acme",
			OrgID:         "org_corp",
			OrgPath:       "corp",
			Name:          "compliance_tier",
			AllowedValues: []string{"tier-1", "tier-2"},
			Required:      true,
			EditorMinRole: "admin",
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if err := store.CreateOrgPropertyDefinition(context.Background(), def); err != nil {
			t.Fatalf("CreateOrgPropertyDefinition: %v", err)
		}
		if !strings.Contains(fp.queries[0].sql, "INSERT INTO review.org_property_definitions") {
			t.Fatalf("unexpected SQL: %s", fp.queries[0].sql)
		}

		fp.execTag = pgconn.NewCommandTag("INSERT 0 0")
		if err := store.CreateOrgPropertyDefinition(context.Background(), def); !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict on 0 rows affected, got %v", err)
		}
	})

	t.Run("get_list_update_delete_and_repo_props", func(t *testing.T) {
		t.Parallel()
		fp := &fakePgxPool{
			execTag: pgconn.NewCommandTag("UPDATE 1"),
			row: &fakeRow{
				values: []any{
					"acme", "prop_1", "org_corp", "corp", "compliance_tier",
					[]string{"tier-1", "tier-2"}, true, "admin", now, now,
				},
			},
			rowsQueue: []pgx.Rows{
				&fakeRows{data: [][]any{
					{
						"acme", "prop_1", "org_corp", "corp", "compliance_tier",
						[]string{"tier-1", "tier-2"}, true, "admin", now, now,
					},
				}},
			},
		}
		store := &PostgresStore{pool: fp}

		got, err := store.GetOrgPropertyDefinition(context.Background(), "acme", "org_corp", "compliance_tier")
		if err != nil || got.Name != "compliance_tier" || !got.Required || len(got.AllowedValues) != 2 {
			t.Fatalf("GetOrgPropertyDefinition = (%+v, %v)", got, err)
		}
		list, err := store.ListOrgPropertyDefinitions(context.Background(), "acme", []string{"org_corp"})
		if err != nil || len(list) != 1 || list[0].OrgID != "org_corp" {
			t.Fatalf("ListOrgPropertyDefinitions = (%+v, %v)", list, err)
		}
		if err := store.UpdateOrgPropertyDefinition(context.Background(), got); err != nil {
			t.Fatalf("UpdateOrgPropertyDefinition: %v", err)
		}
		if err := store.DeleteOrgPropertyDefinition(context.Background(), "acme", "org_corp", "compliance_tier"); err != nil {
			t.Fatalf("DeleteOrgPropertyDefinition: %v", err)
		}
		if err := store.UpdateRepositoryCustomProperties(context.Background(), "acme", "corp/eng", "api", map[string]string{"compliance_tier": "tier-1"}, now); err != nil {
			t.Fatalf("UpdateRepositoryCustomProperties: %v", err)
		}

		for i, q := range fp.queries {
			if !strings.Contains(q.sql, "tenant_id = $1") {
				t.Fatalf("query[%d] must lead with tenant_id = $1: %s", i, q.sql)
			}
		}
		if !strings.Contains(fp.queries[4].sql, "custom_properties_json = $4::jsonb") {
			t.Fatalf("expected custom_properties_json update SQL, got %s", fp.queries[4].sql)
		}

		// Verify scanRepository decodes custom_properties_json.
		fp.row = &fakeRow{
			values: []any{
				"acme", "repo_1", "org", "corp/eng", "api", "acme", "repo_1", "desc", []string{"go"},
				"MIT", "", "private", "main", []byte(`{"Go":100}`), []byte(`{}`), []byte(`{"compliance_tier":"tier-1"}`),
				"", nil, 0, 0, 0, 0, "none", now, now,
			},
		}
		repo, err := store.GetRepositoryByOwnerName(context.Background(), "acme", "corp/eng", "api")
		if err != nil || repo.CustomProperties["compliance_tier"] != "tier-1" {
			t.Fatalf("GetRepositoryByOwnerName custom properties = (%+v, %v)", repo, err)
		}
	})
}
