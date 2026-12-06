package review

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgxQuerier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PostgresStore implements Store backed by a Geo-Ready PostgreSQL pgxpool.
// Every query leads with tenant_id in WHERE and uses composite PK (tenant_id, id).
type PostgresStore struct {
	pool pgxQuerier
}

// NewPostgresStore wraps pool in a Geo-Ready PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// EnsureSchema applies idempotent additive column upgrades for existing local Postgres volumes.
func (s *PostgresStore) EnsureSchema(ctx context.Context) error {
	const ddl = `
ALTER TABLE review.inline_comments ADD COLUMN IF NOT EXISTS resolved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE review.inline_comments ADD COLUMN IF NOT EXISTS resolved_at TIMESTAMPTZ;
ALTER TABLE review.inline_comments ADD COLUMN IF NOT EXISTS hidden_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE review.inline_comments ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ;
ALTER TABLE review.repositories ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE review.reviews ADD COLUMN IF NOT EXISTS commit_oid TEXT NOT NULL DEFAULT '';
ALTER TABLE review.reviews ADD COLUMN IF NOT EXISTS tree_oid TEXT NOT NULL DEFAULT '';
ALTER TABLE review.reviews ADD COLUMN IF NOT EXISTS actor_kind TEXT NOT NULL DEFAULT 'human';
ALTER TABLE review.reviews ADD COLUMN IF NOT EXISTS dismissed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE review.reviews ADD COLUMN IF NOT EXISTS dismissed_at TIMESTAMPTZ;
ALTER TABLE review.reviews ADD COLUMN IF NOT EXISTS dismissal_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE review.pull_requests ADD COLUMN IF NOT EXISTS last_pusher_id TEXT NOT NULL DEFAULT '';
ALTER TABLE review.pull_requests ADD COLUMN IF NOT EXISTS initiator_id TEXT NOT NULL DEFAULT '';
ALTER TABLE review.pull_requests ADD COLUMN IF NOT EXISTS review_state_rev BIGINT NOT NULL DEFAULT 1;
CREATE TABLE IF NOT EXISTS review.org_property_definitions (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    org_id TEXT NOT NULL,
    org_path TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    allowed_values TEXT[] NOT NULL DEFAULT '{}',
    required BOOLEAN NOT NULL DEFAULT FALSE,
    editor_min_role TEXT NOT NULL DEFAULT 'admin',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_org_property_definitions_tenant_org_name
    ON review.org_property_definitions (tenant_id, org_id, name);
CREATE INDEX IF NOT EXISTS idx_org_property_definitions_tenant_org
    ON review.org_property_definitions (tenant_id, org_id);
ALTER TABLE review.repositories ADD COLUMN IF NOT EXISTS custom_properties_json JSONB NOT NULL DEFAULT '{}'::jsonb;`
	if _, err := s.pool.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("ensure review schema: %w", err)
	}
	return nil
}

const prSelectColumns = `
	tenant_id, id, repo_id, number, title, description, author_id,
	initiator_id, last_pusher_id, review_state_rev,
	source_branch, target_branch, head_commit_oid, base_commit_oid, merge_commit_oid,
	object_format, state, COALESCE(stack_id, ''), COALESCE(parent_pull_request_id, ''),
	stack_position, stack_merge_mode, needs_rebase, head_signature_status,
	COALESCE(reviewers_json, '[]'::jsonb), COALESCE(assignees_json, '[]'::jsonb), COALESCE(labels_json, '[]'::jsonb),
	last_ref_ulid, created_at, updated_at`

func marshalPRSidebarJSON(reviewers []PRReviewer, assignees []PRAssignee, labels []RepoLabel) ([]byte, []byte, []byte, error) {
	if reviewers == nil {
		reviewers = []PRReviewer{}
	}
	if assignees == nil {
		assignees = []PRAssignee{}
	}
	if labels == nil {
		labels = []RepoLabel{}
	}
	revJSON, err := json.Marshal(reviewers)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal reviewers: %w", err)
	}
	asgJSON, err := json.Marshal(assignees)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal assignees: %w", err)
	}
	lblJSON, err := json.Marshal(labels)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal labels: %w", err)
	}
	return revJSON, asgJSON, lblJSON, nil
}

func unmarshalPRSidebarJSON(pr *PullRequest, revJSON, asgJSON, lblJSON []byte) error {
	if len(revJSON) > 0 {
		if err := json.Unmarshal(revJSON, &pr.Reviewers); err != nil {
			return fmt.Errorf("unmarshal reviewers: %w", err)
		}
		if len(pr.Reviewers) == 0 {
			pr.Reviewers = nil
		}
	}
	if len(asgJSON) > 0 {
		if err := json.Unmarshal(asgJSON, &pr.Assignees); err != nil {
			return fmt.Errorf("unmarshal assignees: %w", err)
		}
		if len(pr.Assignees) == 0 {
			pr.Assignees = nil
		}
	}
	if len(lblJSON) > 0 {
		if err := json.Unmarshal(lblJSON, &pr.Labels); err != nil {
			return fmt.Errorf("unmarshal labels: %w", err)
		}
		if len(pr.Labels) == 0 {
			pr.Labels = nil
		}
	}
	return nil
}

func scanPR(row pgx.Row) (*PullRequest, error) {
	var pr PullRequest
	var state, mergeMode, sigStatus string
	var revJSON, asgJSON, lblJSON []byte
	err := row.Scan(
		&pr.TenantID, &pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Description, &pr.AuthorID,
		&pr.InitiatorID, &pr.LastPusherID, &pr.ReviewStateRev,
		&pr.SourceBranch, &pr.TargetBranch, &pr.HeadCommitOID, &pr.BaseCommitOID, &pr.MergeCommitOID,
		&pr.ObjectFormat, &state, &pr.StackID, &pr.ParentPullRequestID,
		&pr.StackPosition, &mergeMode, &pr.NeedsRebase, &sigStatus,
		&revJSON, &asgJSON, &lblJSON,
		&pr.LastRefULID, &pr.CreatedAt, &pr.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	pr.State = PRState(state)
	pr.StackMergeMode = StackMergeMode(mergeMode)
	pr.HeadSignatureStatus = SignatureStatus(sigStatus)
	if err := unmarshalPRSidebarJSON(&pr, revJSON, asgJSON, lblJSON); err != nil {
		return nil, err
	}
	return &pr, nil
}

func nullableText(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func (s *PostgresStore) NextPRNumber(ctx context.Context, tenantID, repoID string) (int64, error) {
	var next int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(number), 0) + 1
		FROM review.pull_requests
		WHERE tenant_id = $1 AND repo_id = $2`,
		tenantID, repoID,
	).Scan(&next)
	if err != nil {
		return 0, fmt.Errorf("next pr number: %w", err)
	}
	return next, nil
}

func (s *PostgresStore) CreatePullRequest(ctx context.Context, pr *PullRequest) error {
	revJSON, asgJSON, lblJSON, err := marshalPRSidebarJSON(pr.Reviewers, pr.Assignees, pr.Labels)
	if err != nil {
		return err
	}
	reviewStateRev := pr.ReviewStateRev
	if reviewStateRev <= 0 {
		reviewStateRev = 1
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO review.pull_requests (
			tenant_id, id, repo_id, number, title, description, author_id,
			initiator_id, last_pusher_id, review_state_rev,
			source_branch, target_branch, head_commit_oid, base_commit_oid, merge_commit_oid,
			object_format, state, stack_id, parent_pull_request_id,
			stack_position, stack_merge_mode, needs_rebase, head_signature_status,
			reviewers_json, assignees_json, labels_json,
			last_ref_ulid, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10,
			$11, $12, $13, $14, $15,
			$16, $17, $18, $19,
			$20, $21, $22, $23,
			$24, $25, $26,
			$27, $28, $29
		)`,
		pr.TenantID, pr.ID, pr.RepoID, pr.Number, pr.Title, pr.Description, pr.AuthorID,
		pr.InitiatorID, pr.LastPusherID, reviewStateRev,
		pr.SourceBranch, pr.TargetBranch, pr.HeadCommitOID, pr.BaseCommitOID, pr.MergeCommitOID,
		pr.ObjectFormat, string(pr.State), nullableText(pr.StackID), nullableText(pr.ParentPullRequestID),
		pr.StackPosition, string(pr.StackMergeMode), pr.NeedsRebase, string(pr.HeadSignatureStatus),
		revJSON, asgJSON, lblJSON,
		pr.LastRefULID, pr.CreatedAt, pr.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert pull request: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetPullRequest(ctx context.Context, tenantID, prID string) (*PullRequest, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+prSelectColumns+`
		FROM review.pull_requests
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, prID,
	)
	return scanPR(row)
}

func (s *PostgresStore) GetPullRequestByNumber(ctx context.Context, tenantID, repoID string, number int64) (*PullRequest, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+prSelectColumns+`
		FROM review.pull_requests
		WHERE tenant_id = $1 AND repo_id = $2 AND number = $3`,
		tenantID, repoID, number,
	)
	return scanPR(row)
}

func (s *PostgresStore) ListPullRequests(ctx context.Context, tenantID string, filter ListPRFilter) ([]*PullRequest, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	rows, err := s.pool.Query(ctx, `
		SELECT
			pr.tenant_id, pr.id, pr.repo_id, pr.number, pr.title, pr.description, pr.author_id,
			pr.initiator_id, pr.last_pusher_id, pr.review_state_rev,
			pr.source_branch, pr.target_branch, pr.head_commit_oid, pr.base_commit_oid, pr.merge_commit_oid,
			pr.object_format, pr.state, COALESCE(pr.stack_id, ''), COALESCE(pr.parent_pull_request_id, ''),
			pr.stack_position, pr.stack_merge_mode, pr.needs_rebase, pr.head_signature_status,
			COALESCE(pr.reviewers_json, '[]'::jsonb), COALESCE(pr.assignees_json, '[]'::jsonb), COALESCE(pr.labels_json, '[]'::jsonb),
			pr.last_ref_ulid, pr.created_at, pr.updated_at,
			(SELECT COUNT(*) FROM review.inline_comments c
			 WHERE c.tenant_id = pr.tenant_id AND c.pull_request_id = pr.id) +
			(SELECT COUNT(*) FROM review.reviews rv
			 WHERE rv.tenant_id = pr.tenant_id AND rv.pull_request_id = pr.id AND BTRIM(rv.summary) <> '')
		FROM review.pull_requests pr
		WHERE pr.tenant_id = $1
		  AND ($2 = '' OR pr.repo_id = $2)
		  AND ($3 = '' OR pr.state = $3)
		ORDER BY pr.number DESC
		LIMIT $4 OFFSET $5`,
		tenantID, filter.RepoID, string(filter.State), limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("list pull requests: %w", err)
	}
	defer rows.Close()
	out := make([]*PullRequest, 0)
	for rows.Next() {
		var pr PullRequest
		var state, mergeMode, sigStatus string
		var revJSON, asgJSON, lblJSON []byte
		if scanErr := rows.Scan(
			&pr.TenantID, &pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Description, &pr.AuthorID,
			&pr.InitiatorID, &pr.LastPusherID, &pr.ReviewStateRev,
			&pr.SourceBranch, &pr.TargetBranch, &pr.HeadCommitOID, &pr.BaseCommitOID, &pr.MergeCommitOID,
			&pr.ObjectFormat, &state, &pr.StackID, &pr.ParentPullRequestID,
			&pr.StackPosition, &mergeMode, &pr.NeedsRebase, &sigStatus,
			&revJSON, &asgJSON, &lblJSON,
			&pr.LastRefULID, &pr.CreatedAt, &pr.UpdatedAt,
			&pr.CommentCount,
		); scanErr != nil {
			return nil, scanErr
		}
		pr.State = PRState(state)
		pr.StackMergeMode = StackMergeMode(mergeMode)
		pr.HeadSignatureStatus = SignatureStatus(sigStatus)
		if err := unmarshalPRSidebarJSON(&pr, revJSON, asgJSON, lblJSON); err != nil {
			return nil, err
		}
		out = append(out, &pr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PostgresStore) ListRecentPullRequests(ctx context.Context, tenantID string, filter ListRecentPRsFilter) ([]*RecentPullRequest, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}

	joinClause := "LEFT JOIN"
	visibilityClause := ""
	if filter.PublicOnly {
		joinClause = "INNER JOIN"
		visibilityClause = " AND r.visibility = 'public'"
	}
	stateClause := " AND pr.state IN ('OPEN', 'DRAFT')"
	if filter.IncludeAllStates {
		stateClause = ""
	}

	normalizedIDs := make([]string, 0, len(filter.RepoIDs))
	for _, rid := range filter.RepoIDs {
		if trimmed := strings.TrimSpace(rid); trimmed != "" {
			normalizedIDs = append(normalizedIDs, trimmed)
		}
	}

	query := fmt.Sprintf(`
		SELECT
			pr.tenant_id, pr.id, pr.repo_id, pr.number, pr.title, pr.description, pr.author_id,
			pr.initiator_id, pr.last_pusher_id, pr.review_state_rev,
			pr.source_branch, pr.target_branch, pr.head_commit_oid, pr.base_commit_oid, pr.merge_commit_oid,
			pr.object_format, pr.state, COALESCE(pr.stack_id, ''), COALESCE(pr.parent_pull_request_id, ''),
			pr.stack_position, pr.stack_merge_mode, pr.needs_rebase, pr.head_signature_status,
			COALESCE(pr.reviewers_json, '[]'::jsonb), COALESCE(pr.assignees_json, '[]'::jsonb), COALESCE(pr.labels_json, '[]'::jsonb),
			pr.last_ref_ulid, pr.created_at, pr.updated_at,
			(SELECT COUNT(*) FROM review.inline_comments c
			 WHERE c.tenant_id = pr.tenant_id AND c.pull_request_id = pr.id) +
			(SELECT COUNT(*) FROM review.reviews rv
			 WHERE rv.tenant_id = pr.tenant_id AND rv.pull_request_id = pr.id AND BTRIM(rv.summary) <> ''),
			COALESCE(r.owner_slug, ''), COALESCE(r.name, '')
		FROM review.pull_requests pr
		%s review.repositories r
		  ON r.tenant_id = pr.tenant_id
		 AND (r.id = pr.repo_id OR LOWER(r.owner_slug || '/' || r.name) = LOWER(pr.repo_id))
		WHERE pr.tenant_id = $1%s%s
		  AND (cardinality($2::text[]) = 0
		       OR pr.repo_id = ANY($2::text[])
		       OR r.id = ANY($2::text[])
		       OR LOWER(r.owner_slug || '/' || r.name) = ANY($2::text[]))
		ORDER BY pr.updated_at DESC, pr.number DESC
		LIMIT $3`, joinClause, stateClause, visibilityClause)

	rows, err := s.pool.Query(ctx, query, tenantID, normalizedIDs, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent pull requests: %w", err)
	}
	defer rows.Close()

	out := make([]*RecentPullRequest, 0)
	for rows.Next() {
		var item RecentPullRequest
		var state, mergeMode, sigStatus string
		var revJSON, asgJSON, lblJSON []byte
		if scanErr := rows.Scan(
			&item.TenantID, &item.ID, &item.RepoID, &item.Number, &item.Title, &item.Description, &item.AuthorID,
			&item.InitiatorID, &item.LastPusherID, &item.ReviewStateRev,
			&item.SourceBranch, &item.TargetBranch, &item.HeadCommitOID, &item.BaseCommitOID, &item.MergeCommitOID,
			&item.ObjectFormat, &state, &item.StackID, &item.ParentPullRequestID,
			&item.StackPosition, &mergeMode, &item.NeedsRebase, &sigStatus,
			&revJSON, &asgJSON, &lblJSON,
			&item.LastRefULID, &item.CreatedAt, &item.UpdatedAt,
			&item.CommentCount,
			&item.OwnerSlug, &item.RepoName,
		); scanErr != nil {
			return nil, scanErr
		}
		item.State = PRState(state)
		item.StackMergeMode = StackMergeMode(mergeMode)
		item.HeadSignatureStatus = SignatureStatus(sigStatus)
		if err := unmarshalPRSidebarJSON(&item.PullRequest, revJSON, asgJSON, lblJSON); err != nil {
			return nil, err
		}
		if item.OwnerSlug != "" && item.RepoName != "" {
			item.RepoFullName = item.OwnerSlug + "/" + item.RepoName
		} else if idx := strings.LastIndex(item.RepoID, "/"); idx > 0 {
			item.OwnerSlug = item.RepoID[:idx]
			item.RepoName = item.RepoID[idx+1:]
			item.RepoFullName = item.RepoID
		} else {
			item.RepoName = item.RepoID
			item.RepoFullName = item.RepoID
		}
		out = append(out, &item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PostgresStore) ListOpenByRepo(ctx context.Context, tenantID, repoID string) ([]*PullRequest, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+prSelectColumns+`
		FROM review.pull_requests
		WHERE tenant_id = $1 AND repo_id = $2 AND state IN ('OPEN', 'DRAFT')
		ORDER BY number ASC`,
		tenantID, repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list open pull requests: %w", err)
	}
	defer rows.Close()
	return collectPRRows(rows)
}

func (s *PostgresStore) ListByStack(ctx context.Context, tenantID, stackID string) ([]*PullRequest, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+prSelectColumns+`
		FROM review.pull_requests
		WHERE tenant_id = $1 AND stack_id = $2
		ORDER BY stack_position ASC, number ASC`,
		tenantID, stackID,
	)
	if err != nil {
		return nil, fmt.Errorf("list stack pull requests: %w", err)
	}
	defer rows.Close()
	return collectPRRows(rows)
}

func collectPRRows(rows pgx.Rows) ([]*PullRequest, error) {
	out := make([]*PullRequest, 0)
	for rows.Next() {
		pr, err := scanPR(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PostgresStore) GetPullRequestsByIDs(ctx context.Context, tenantID string, prIDs []string) ([]*PullRequest, error) {
	if len(prIDs) == 0 {
		return []*PullRequest{}, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+prSelectColumns+`
		FROM review.pull_requests
		WHERE tenant_id = $1 AND id = ANY($2)`,
		tenantID, prIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("get pull requests by ids: %w", err)
	}
	defer rows.Close()
	return collectPRRows(rows)
}

func (s *PostgresStore) UpdatePullRequest(ctx context.Context, pr *PullRequest) error {
	revJSON, asgJSON, lblJSON, err := marshalPRSidebarJSON(pr.Reviewers, pr.Assignees, pr.Labels)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.pull_requests
		SET title = $3,
		    description = $4,
		    initiator_id = $5,
		    last_pusher_id = $6,
		    target_branch = $7,
		    head_commit_oid = $8,
		    base_commit_oid = $9,
		    merge_commit_oid = $10,
		    state = $11,
		    stack_id = $12,
		    parent_pull_request_id = $13,
		    stack_position = $14,
		    stack_merge_mode = $15,
		    needs_rebase = $16,
		    head_signature_status = $17,
		    reviewers_json = $18,
		    assignees_json = $19,
		    labels_json = $20,
		    last_ref_ulid = $21,
		    updated_at = $22
		WHERE tenant_id = $1 AND id = $2`,
		pr.TenantID, pr.ID, pr.Title, pr.Description,
		pr.InitiatorID, pr.LastPusherID,
		pr.TargetBranch, pr.HeadCommitOID, pr.BaseCommitOID, pr.MergeCommitOID, string(pr.State),
		nullableText(pr.StackID), nullableText(pr.ParentPullRequestID),
		pr.StackPosition, string(pr.StackMergeMode), pr.NeedsRebase,
		string(pr.HeadSignatureStatus), revJSON, asgJSON, lblJSON, pr.LastRefULID, pr.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update pull request: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) IncrementReviewStateRev(ctx context.Context, tenantID, prID string) (int64, error) {
	var rev int64
	err := s.pool.QueryRow(ctx, `
		UPDATE review.pull_requests
		SET review_state_rev = review_state_rev + 1,
		    updated_at = NOW()
		WHERE tenant_id = $1 AND id = $2
		RETURNING review_state_rev`,
		tenantID, prID,
	).Scan(&rev)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, fmt.Errorf("increment review_state_rev: %w", err)
	}
	return rev, nil
}

const reviewSelectColumns = `
	tenant_id, id, pull_request_id, reviewer_id, decision, summary,
	commit_oid, tree_oid, actor_kind, dismissed_by, dismissed_at, dismissal_reason, created_at`

func scanReview(row pgx.Row) (*Review, error) {
	var r Review
	var decision, actorKind string
	var dismissedAt sql.NullTime
	if err := row.Scan(
		&r.TenantID, &r.ID, &r.PullRequestID, &r.ReviewerID, &decision, &r.Summary,
		&r.CommitOID, &r.TreeOID, &actorKind, &r.DismissedBy, &dismissedAt, &r.DismissalReason, &r.CreatedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r.Decision = ReviewDecision(decision)
	r.ActorKind = ActorKind(actorKind)
	if dismissedAt.Valid {
		t := dismissedAt.Time
		r.DismissedAt = &t
	}
	return &r, nil
}

func (s *PostgresStore) CreateReview(ctx context.Context, rev *Review) error {
	actorKind := string(rev.ActorKind)
	if actorKind == "" {
		actorKind = string(ActorKindHuman)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO review.reviews (
			tenant_id, id, pull_request_id, reviewer_id, decision, summary,
			commit_oid, tree_oid, actor_kind, dismissed_by, dismissed_at, dismissal_reason, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		rev.TenantID, rev.ID, rev.PullRequestID, rev.ReviewerID, string(rev.Decision), rev.Summary,
		rev.CommitOID, rev.TreeOID, actorKind, rev.DismissedBy, rev.DismissedAt, rev.DismissalReason, rev.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert review: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetReview(ctx context.Context, tenantID, prID, reviewID string) (*Review, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+reviewSelectColumns+`
		FROM review.reviews
		WHERE tenant_id = $1 AND pull_request_id = $2 AND id = $3`,
		tenantID, prID, reviewID,
	)
	return scanReview(row)
}

func (s *PostgresStore) ListReviews(ctx context.Context, tenantID, prID string) ([]*Review, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+reviewSelectColumns+`
		FROM review.reviews
		WHERE tenant_id = $1 AND pull_request_id = $2
		ORDER BY created_at ASC`,
		tenantID, prID,
	)
	if err != nil {
		return nil, fmt.Errorf("list reviews: %w", err)
	}
	defer rows.Close()

	out := make([]*Review, 0)
	for rows.Next() {
		r, err := scanReview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListReviewsByPRIDs(ctx context.Context, tenantID string, prIDs []string) (map[string][]*Review, error) {
	out := make(map[string][]*Review, len(prIDs))
	if len(prIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+reviewSelectColumns+`
		FROM review.reviews
		WHERE tenant_id = $1 AND pull_request_id = ANY($2)
		ORDER BY pull_request_id ASC, created_at ASC`,
		tenantID, prIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list reviews by pr ids: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		r, scanErr := scanReview(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out[r.PullRequestID] = append(out[r.PullRequestID], r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DismissReview(ctx context.Context, tenantID, prID, reviewID, dismissedBy, reason string, dismissedAt time.Time) (*Review, error) {
	row := s.pool.QueryRow(ctx, `
		UPDATE review.reviews
		SET dismissed_by = $4,
		    dismissed_at = $5,
		    dismissal_reason = $6
		WHERE tenant_id = $1 AND pull_request_id = $2 AND id = $3
		RETURNING `+reviewSelectColumns,
		tenantID, prID, reviewID, dismissedBy, dismissedAt, reason,
	)
	return scanReview(row)
}

func (s *PostgresStore) CreateInlineComment(ctx context.Context, c *InlineComment) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO review.inline_comments (
			tenant_id, id, pull_request_id, thread_id, author_id,
			file_path, line_number, commit_oid, body, hidden_reason,
			resolved, resolved_by, resolved_at, outdated, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		c.TenantID, c.ID, c.PullRequestID, c.ThreadID, c.AuthorID,
		c.FilePath, c.LineNumber, c.CommitOID, c.Body, c.HiddenReason,
		c.Resolved, c.ResolvedBy, c.ResolvedAt, c.Outdated, c.CreatedAt, c.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert inline comment: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetInlineComment(ctx context.Context, tenantID, prID, commentID string) (*InlineComment, error) {
	var c InlineComment
	var resolvedAt sql.NullTime
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, pull_request_id, thread_id, author_id,
		       file_path, line_number, commit_oid, body, hidden_reason, resolved,
		       COALESCE(resolved_by, ''), resolved_at, outdated, created_at, updated_at
		FROM review.inline_comments
		WHERE tenant_id = $1 AND pull_request_id = $2 AND id = $3`,
		tenantID, prID, commentID,
	).Scan(
		&c.TenantID, &c.ID, &c.PullRequestID, &c.ThreadID, &c.AuthorID,
		&c.FilePath, &c.LineNumber, &c.CommitOID, &c.Body, &c.HiddenReason, &c.Resolved,
		&c.ResolvedBy, &resolvedAt, &c.Outdated, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get inline comment: %w", err)
	}
	if resolvedAt.Valid {
		t := resolvedAt.Time
		c.ResolvedAt = &t
	}
	return &c, nil
}

func (s *PostgresStore) UpdateInlineComment(ctx context.Context, c *InlineComment) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.inline_comments
		SET body = $4, hidden_reason = $5, updated_at = $6
		WHERE tenant_id = $1 AND pull_request_id = $2 AND id = $3`,
		c.TenantID, c.PullRequestID, c.ID, c.Body, c.HiddenReason, c.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update inline comment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteInlineComment(ctx context.Context, tenantID, prID, commentID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM review.inline_comments
		WHERE tenant_id = $1 AND pull_request_id = $2 AND id = $3`,
		tenantID, prID, commentID,
	)
	if err != nil {
		return fmt.Errorf("delete inline comment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListInlineComments(ctx context.Context, tenantID, prID string) ([]*InlineComment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, pull_request_id, thread_id, author_id,
		       file_path, line_number, commit_oid, body, hidden_reason, resolved,
		       COALESCE(resolved_by, ''), resolved_at, outdated, created_at, updated_at
		FROM review.inline_comments
		WHERE tenant_id = $1 AND pull_request_id = $2
		ORDER BY created_at ASC`,
		tenantID, prID,
	)
	if err != nil {
		return nil, fmt.Errorf("list inline comments: %w", err)
	}
	defer rows.Close()

	out := make([]*InlineComment, 0)
	for rows.Next() {
		var c InlineComment
		var resolvedAt sql.NullTime
		if err := rows.Scan(
			&c.TenantID, &c.ID, &c.PullRequestID, &c.ThreadID, &c.AuthorID,
			&c.FilePath, &c.LineNumber, &c.CommitOID, &c.Body, &c.HiddenReason, &c.Resolved,
			&c.ResolvedBy, &resolvedAt, &c.Outdated, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if resolvedAt.Valid {
			t := resolvedAt.Time
			c.ResolvedAt = &t
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListInlineCommentsByPRIDs(ctx context.Context, tenantID string, prIDs []string) (map[string][]*InlineComment, error) {
	out := make(map[string][]*InlineComment, len(prIDs))
	if len(prIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, pull_request_id, thread_id, author_id,
		       file_path, line_number, commit_oid, body, hidden_reason, resolved,
		       COALESCE(resolved_by, ''), resolved_at, outdated, created_at, updated_at
		FROM review.inline_comments
		WHERE tenant_id = $1 AND pull_request_id = ANY($2)
		ORDER BY pull_request_id ASC, created_at ASC`,
		tenantID, prIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list inline comments by pr ids: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var c InlineComment
		var resolvedAt sql.NullTime
		if err := rows.Scan(
			&c.TenantID, &c.ID, &c.PullRequestID, &c.ThreadID, &c.AuthorID,
			&c.FilePath, &c.LineNumber, &c.CommitOID, &c.Body, &c.HiddenReason, &c.Resolved,
			&c.ResolvedBy, &resolvedAt, &c.Outdated, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if resolvedAt.Valid {
			t := resolvedAt.Time
			c.ResolvedAt = &t
		}
		out[c.PullRequestID] = append(out[c.PullRequestID], &c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) SetThreadResolved(ctx context.Context, tenantID, prID, threadID string, resolved bool, resolvedBy string, resolvedAt *time.Time) (int, error) {
	var dbResolvedBy string
	var dbResolvedAt *time.Time
	if resolved {
		dbResolvedBy = resolvedBy
		dbResolvedAt = resolvedAt
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.inline_comments
		SET resolved = $4,
		    resolved_by = $5,
		    resolved_at = $6
		WHERE tenant_id = $1 AND pull_request_id = $2 AND thread_id = $3`,
		tenantID, prID, threadID, resolved, dbResolvedBy, dbResolvedAt,
	)
	if err != nil {
		return 0, fmt.Errorf("set thread resolved: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrNotFound
	}
	return int(tag.RowsAffected()), nil
}

func (s *PostgresStore) MarkCommentsOutdated(ctx context.Context, tenantID, prID, activeCommitOID string) (int, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.inline_comments
		SET outdated = TRUE
		WHERE tenant_id = $1 AND pull_request_id = $2
		  AND file_path <> '' AND commit_oid <> '' AND commit_oid <> $3 AND outdated = FALSE`,
		tenantID, prID, activeCommitOID,
	)
	if err != nil {
		return 0, fmt.Errorf("mark comments outdated: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *PostgresStore) UpsertCommitSignature(ctx context.Context, sig *CommitSignature) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO review.commit_signatures (
			tenant_id, id, repo_id, commit_oid, status,
			signer_principal_id, key_fingerprint, verified_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (tenant_id, repo_id, commit_oid)
		DO UPDATE SET
			status = EXCLUDED.status,
			signer_principal_id = EXCLUDED.signer_principal_id,
			key_fingerprint = EXCLUDED.key_fingerprint,
			verified_at = EXCLUDED.verified_at`,
		sig.TenantID, sig.ID, sig.RepoID, sig.CommitOID, string(sig.Status),
		nullableText(sig.SignerPrincipalID), nullableText(sig.KeyFingerprint), sig.VerifiedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert commit signature: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetCommitSignature(ctx context.Context, tenantID, repoID, commitOID string) (*CommitSignature, error) {
	var sig CommitSignature
	var status string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, repo_id, commit_oid, status,
		       COALESCE(signer_principal_id, ''), COALESCE(key_fingerprint, ''), verified_at
		FROM review.commit_signatures
		WHERE tenant_id = $1 AND repo_id = $2 AND commit_oid = $3`,
		tenantID, repoID, commitOID,
	).Scan(
		&sig.TenantID, &sig.ID, &sig.RepoID, &sig.CommitOID, &status,
		&sig.SignerPrincipalID, &sig.KeyFingerprint, &sig.VerifiedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	sig.Status = SignatureStatus(status)
	return &sig, nil
}

func (s *PostgresStore) GetCommitSignaturesByCommits(ctx context.Context, tenantID string, keys []CommitSignatureKey) (map[CommitSignatureKey]*CommitSignature, error) {
	out := make(map[CommitSignatureKey]*CommitSignature, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	repoIDs := make([]string, len(keys))
	commitOIDs := make([]string, len(keys))
	for i, k := range keys {
		repoIDs[i] = k.RepoID
		commitOIDs[i] = k.CommitOID
	}
	rows, err := s.pool.Query(ctx, `
		SELECT s.tenant_id, s.id, s.repo_id, s.commit_oid, s.status,
		       COALESCE(s.signer_principal_id, ''), COALESCE(s.key_fingerprint, ''), s.verified_at
		FROM review.commit_signatures s
		JOIN unnest($2::text[], $3::text[]) AS k(repo_id, commit_oid)
		  ON s.repo_id = k.repo_id AND s.commit_oid = k.commit_oid
		WHERE s.tenant_id = $1`,
		tenantID, repoIDs, commitOIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("get commit signatures by commits: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var sig CommitSignature
		var status string
		if err := rows.Scan(
			&sig.TenantID, &sig.ID, &sig.RepoID, &sig.CommitOID, &status,
			&sig.SignerPrincipalID, &sig.KeyFingerprint, &sig.VerifiedAt,
		); err != nil {
			return nil, err
		}
		sig.Status = SignatureStatus(status)
		out[CommitSignatureKey{RepoID: sig.RepoID, CommitOID: sig.CommitOID}] = &sig
	}
	return out, rows.Err()
}

const repoSelectColumns = `
	tenant_id, id, owner_type, owner_slug, name, core_tenant_id, core_repo_id, description, topics,
	license_spdx, homepage_url, visibility, default_branch, languages_json,
	COALESCE(settings_json, '{}'::jsonb), COALESCE(custom_properties_json, '{}'::jsonb),
	latest_release_tag, latest_release_published_at, release_count,
	star_count, watch_count, open_pr_count, ci_status, updated_at, created_at`

func scanRepository(row pgx.Row) (*Repository, error) {
	var r Repository
	var ownerType, visibility, ciStatus string
	var langsRaw, settingsRaw, propsRaw []byte
	var relPublishedAt sql.NullTime

	err := row.Scan(
		&r.TenantID, &r.ID, &ownerType, &r.OwnerSlug, &r.Name, &r.CoreTenantID, &r.CoreRepoID, &r.Description, &r.Topics,
		&r.LicenseSPDX, &r.HomepageURL, &visibility, &r.DefaultBranch, &langsRaw, &settingsRaw, &propsRaw,
		&r.LatestReleaseTag, &relPublishedAt, &r.ReleaseCount,
		&r.StarCount, &r.WatchCount, &r.OpenPRCount, &ciStatus, &r.UpdatedAt, &r.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r.OwnerType = RepoOwnerType(ownerType)
	r.Visibility = RepoVisibility(visibility)
	r.CIStatus = RepoCIStatus(ciStatus)
	r.FullName = r.OwnerSlug + "/" + r.Name
	if r.Topics == nil {
		r.Topics = []string{}
	}
	if relPublishedAt.Valid {
		t := relPublishedAt.Time
		r.LatestReleasePublishedAt = &t
	}
	r.Languages = map[string]int64{}
	if len(langsRaw) > 0 {
		_ = json.Unmarshal(langsRaw, &r.Languages)
	}
	if len(settingsRaw) > 0 {
		var parsed map[string]any
		if err := json.Unmarshal(settingsRaw, &parsed); err == nil && len(parsed) > 0 {
			r.Settings = parsed
		}
	}
	if len(propsRaw) > 0 {
		var parsed map[string]string
		if err := json.Unmarshal(propsRaw, &parsed); err == nil && len(parsed) > 0 {
			r.CustomProperties = parsed
		}
	}
	return &r, nil
}

func marshalStringMapJSON(m map[string]string) ([]byte, error) {
	if len(m) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func nonNilStringSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func marshalSettingsJSON(m map[string]any) ([]byte, error) {
	if len(m) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func (s *PostgresStore) UpsertRepository(ctx context.Context, r *Repository) error {
	langsRaw, err := json.Marshal(r.Languages)
	if err != nil {
		return fmt.Errorf("marshal languages_json: %w", err)
	}
	settingsRaw, err := marshalSettingsJSON(r.Settings)
	if err != nil {
		return fmt.Errorf("marshal settings_json: %w", err)
	}
	topics := nonNilStringSlice(r.Topics)
	_, err = s.pool.Exec(ctx, `
		INSERT INTO review.repositories (
			tenant_id, id, owner_type, owner_slug, name, core_tenant_id, core_repo_id, description, topics,
			license_spdx, homepage_url, visibility, default_branch, languages_json, settings_json,
			latest_release_tag, latest_release_published_at, release_count,
			star_count, watch_count, open_pr_count, ci_status, updated_at, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9,
			$10, $11, $12, $13, $14::jsonb, $15::jsonb,
			$16, $17, $18,
			$19, $20, $21, $22, $23, $24
		)
		ON CONFLICT (tenant_id, owner_slug, name)
		DO UPDATE SET
			owner_type = EXCLUDED.owner_type,
			core_tenant_id = CASE WHEN EXCLUDED.core_tenant_id <> '' THEN EXCLUDED.core_tenant_id ELSE review.repositories.core_tenant_id END,
			core_repo_id = CASE WHEN EXCLUDED.core_repo_id <> '' THEN EXCLUDED.core_repo_id ELSE review.repositories.core_repo_id END,
			description = EXCLUDED.description,
			topics = EXCLUDED.topics,
			license_spdx = EXCLUDED.license_spdx,
			homepage_url = EXCLUDED.homepage_url,
			visibility = EXCLUDED.visibility,
			default_branch = EXCLUDED.default_branch,
			languages_json = EXCLUDED.languages_json,
			settings_json = CASE WHEN EXCLUDED.settings_json <> '{}'::jsonb THEN EXCLUDED.settings_json ELSE review.repositories.settings_json END,
			latest_release_tag = EXCLUDED.latest_release_tag,
			latest_release_published_at = EXCLUDED.latest_release_published_at,
			release_count = EXCLUDED.release_count,
			star_count = EXCLUDED.star_count,
			watch_count = EXCLUDED.watch_count,
			open_pr_count = EXCLUDED.open_pr_count,
			ci_status = EXCLUDED.ci_status,
			updated_at = EXCLUDED.updated_at`,
		r.TenantID, r.ID, string(r.OwnerType), strings.ToLower(r.OwnerSlug), strings.ToLower(r.Name),
		r.CoreTenantID, r.CoreRepoID,
		r.Description, topics, r.LicenseSPDX, r.HomepageURL, string(r.Visibility), r.DefaultBranch,
		string(langsRaw), string(settingsRaw), r.LatestReleaseTag, r.LatestReleasePublishedAt, r.ReleaseCount,
		r.StarCount, r.WatchCount, r.OpenPRCount, string(r.CIStatus), r.UpdatedAt, r.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert repository: %w", err)
	}
	return nil
}

func (s *PostgresStore) CreateRepository(ctx context.Context, r *Repository) error {
	langsRaw, err := json.Marshal(r.Languages)
	if err != nil {
		return fmt.Errorf("marshal languages_json: %w", err)
	}
	settingsRaw, err := marshalSettingsJSON(r.Settings)
	if err != nil {
		return fmt.Errorf("marshal settings_json: %w", err)
	}
	topics := nonNilStringSlice(r.Topics)
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO review.repositories (
			tenant_id, id, owner_type, owner_slug, name, core_tenant_id, core_repo_id, description, topics,
			license_spdx, homepage_url, visibility, default_branch, languages_json, settings_json,
			latest_release_tag, latest_release_published_at, release_count,
			star_count, watch_count, open_pr_count, ci_status, updated_at, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9,
			$10, $11, $12, $13, $14::jsonb, $15::jsonb,
			$16, $17, $18,
			$19, $20, $21, $22, $23, $24
		)
		ON CONFLICT (tenant_id, owner_slug, name) DO NOTHING`,
		r.TenantID, r.ID, string(r.OwnerType), strings.ToLower(r.OwnerSlug), strings.ToLower(r.Name),
		r.CoreTenantID, r.CoreRepoID,
		r.Description, topics, r.LicenseSPDX, r.HomepageURL, string(r.Visibility), r.DefaultBranch,
		string(langsRaw), string(settingsRaw), r.LatestReleaseTag, r.LatestReleasePublishedAt, r.ReleaseCount,
		r.StarCount, r.WatchCount, r.OpenPRCount, string(r.CIStatus), r.UpdatedAt, r.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("create repository: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: repository %s/%s already exists", ErrConflict, strings.ToLower(r.OwnerSlug), strings.ToLower(r.Name))
	}
	return nil
}

func (s *PostgresStore) UpdateRepository(ctx context.Context, tenantID, oldOwnerSlug, oldName string, r *Repository) error {
	settingsRaw, err := marshalSettingsJSON(r.Settings)
	if err != nil {
		return fmt.Errorf("marshal settings_json: %w", err)
	}
	topics := nonNilStringSlice(r.Topics)
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.repositories
		SET owner_type = $4,
		    owner_slug = $5,
		    name = $6,
		    description = $7,
		    topics = $8,
		    homepage_url = $9,
		    visibility = $10,
		    default_branch = $11,
		    settings_json = $12::jsonb,
		    updated_at = $13
		WHERE tenant_id = $1 AND owner_slug = $2 AND name = $3`,
		tenantID, strings.ToLower(oldOwnerSlug), strings.ToLower(oldName),
		string(r.OwnerType), strings.ToLower(r.OwnerSlug), strings.ToLower(r.Name),
		r.Description, topics, r.HomepageURL,
		string(r.Visibility), r.DefaultBranch, string(settingsRaw), r.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return fmt.Errorf("%w: repository %s/%s already exists", ErrConflict, strings.ToLower(r.OwnerSlug), strings.ToLower(r.Name))
		}
		return fmt.Errorf("update repository: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteRepository(ctx context.Context, tenantID, ownerSlug, name string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM review.repositories
		WHERE tenant_id = $1 AND owner_slug = $2 AND name = $3`,
		tenantID, strings.ToLower(ownerSlug), strings.ToLower(name),
	)
	if err != nil {
		return fmt.Errorf("delete repository: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteRepositoriesByOrg(ctx context.Context, tenantID, orgSlug string) (int, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM review.repositories
		WHERE tenant_id = $1 AND owner_slug = $2`,
		tenantID, strings.ToLower(strings.TrimSpace(orgSlug)),
	)
	if err != nil {
		return 0, fmt.Errorf("delete repositories by org: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *PostgresStore) MoveRepositoriesByOrg(ctx context.Context, tenantID, oldOrgPath, newOrgPath string) ([]*Repository, error) {
	oldPrefix := strings.ToLower(strings.Trim(strings.TrimSpace(oldOrgPath), "/"))
	newPrefix := strings.ToLower(strings.Trim(strings.TrimSpace(newOrgPath), "/"))
	if oldPrefix == "" || newPrefix == "" || oldPrefix == newPrefix {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		UPDATE review.repositories
		SET owner_slug = CASE
			WHEN owner_slug = $2 THEN $3
			ELSE $3 || substring(owner_slug FROM char_length($2) + 1)
		END,
		updated_at = NOW()
		WHERE tenant_id = $1
		  AND (owner_slug = $2 OR owner_slug LIKE $2 || '/%')
		RETURNING `+repoSelectColumns,
		tenantID, oldPrefix, newPrefix,
	)
	if err != nil {
		return nil, fmt.Errorf("move repositories by org: %w", err)
	}
	defer rows.Close()

	var moved []*Repository
	for rows.Next() {
		r, scanErr := scanRepository(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		moved = append(moved, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return moved, nil
}

func (s *PostgresStore) GetRepositoryByOwnerName(ctx context.Context, tenantID, ownerSlug, name string) (*Repository, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+repoSelectColumns+`
		FROM review.repositories
		WHERE tenant_id = $1 AND owner_slug = $2 AND name = $3`,
		tenantID, strings.ToLower(ownerSlug), strings.ToLower(name),
	)
	return scanRepository(row)
}

func (s *PostgresStore) GetRepositoryByCoreKeys(ctx context.Context, tenantID, coreTenantID, coreRepoID string) (*Repository, error) {
	ct := strings.TrimSpace(coreTenantID)
	cr := strings.TrimSpace(coreRepoID)
	row := s.pool.QueryRow(ctx, `SELECT `+repoSelectColumns+`
		FROM review.repositories
		WHERE tenant_id = $1
		  AND ((core_tenant_id = $2 AND core_repo_id = $3)
		    OR (owner_slug = $4 AND name = $5))
		LIMIT 1`,
		tenantID, ct, cr, strings.ToLower(ct), strings.ToLower(cr),
	)
	return scanRepository(row)
}

func (s *PostgresStore) ListRepositories(ctx context.Context, tenantID string, filter ListReposFilter) ([]*Repository, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+repoSelectColumns+`
		FROM review.repositories
		WHERE tenant_id = $1
		  AND ($2 = '' OR owner_type = $2)
		  AND ($3 = '' OR owner_slug = $3 OR ($5 AND left(owner_slug, char_length($3) + 1) = $3 || '/'))
		  AND ($4 = '' OR visibility = $4)
		ORDER BY updated_at DESC, name ASC`,
		tenantID, string(filter.OwnerType), strings.ToLower(filter.OwnerSlug), string(filter.Visibility), filter.IncludeSubOrgs,
	)
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	defer rows.Close()

	q := strings.ToLower(strings.TrimSpace(filter.Query))
	langFilter := strings.ToLower(strings.TrimSpace(filter.Language))

	out := make([]*Repository, 0)
	for rows.Next() {
		r, scanErr := scanRepository(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		if q != "" && !repoMatchesQuery(r, q) {
			continue
		}
		if langFilter != "" && !repoMatchesLanguage(r, langFilter) {
			continue
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	sortRepositories(out, filter.Sort)

	if filter.Offset > 0 {
		if filter.Offset >= len(out) {
			return []*Repository{}, nil
		}
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (s *PostgresStore) ListRepositoriesNeedingLanguageBackfill(ctx context.Context, limit int) ([]*Repository, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `SELECT `+repoSelectColumns+`
		FROM review.repositories
		WHERE languages_json IS NULL OR languages_json = '{}'::jsonb
		ORDER BY updated_at DESC, name ASC
		LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list repositories needing language backfill: %w", err)
	}
	defer rows.Close()

	out := make([]*Repository, 0)
	for rows.Next() {
		r, scanErr := scanRepository(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PostgresStore) UpdateRepositoryLanguages(ctx context.Context, tenantID, repoID string, languages map[string]int64, updatedAt time.Time) error {
	clean := make(map[string]int64, len(languages))
	for k, v := range languages {
		if v > 0 {
			clean[k] = v
		}
	}
	langsRaw, err := json.Marshal(clean)
	if err != nil {
		return fmt.Errorf("marshal languages_json: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.repositories
		SET languages_json = $3::jsonb, updated_at = $4
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, repoID, string(langsRaw), updatedAt,
	)
	if err != nil {
		return fmt.Errorf("update repository languages: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const orgPropDefSelectColumns = `
	tenant_id, id, org_id, org_path, name, allowed_values, required, editor_min_role, created_at, updated_at`

func scanOrgPropertyDefinition(row pgx.Row) (*OrgPropertyDefinition, error) {
	var d OrgPropertyDefinition
	err := row.Scan(
		&d.TenantID, &d.ID, &d.OrgID, &d.OrgPath, &d.Name,
		&d.AllowedValues, &d.Required, &d.EditorMinRole, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if d.AllowedValues == nil {
		d.AllowedValues = []string{}
	}
	return &d, nil
}

func (s *PostgresStore) CreateOrgPropertyDefinition(ctx context.Context, def *OrgPropertyDefinition) error {
	allowed := nonNilStringSlice(def.AllowedValues)
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO review.org_property_definitions (
			tenant_id, id, org_id, org_path, name, allowed_values, required, editor_min_role, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		)
		ON CONFLICT (tenant_id, org_id, name) DO NOTHING`,
		def.TenantID, def.ID, def.OrgID, def.OrgPath, strings.ToLower(def.Name),
		allowed, def.Required, def.EditorMinRole, def.CreatedAt, def.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create org property definition: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: property %q already exists on org %q", ErrConflict, strings.ToLower(def.Name), def.OrgID)
	}
	return nil
}

func (s *PostgresStore) GetOrgPropertyDefinition(ctx context.Context, tenantID, orgID, name string) (*OrgPropertyDefinition, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+orgPropDefSelectColumns+`
		FROM review.org_property_definitions
		WHERE tenant_id = $1 AND org_id = $2 AND name = $3`,
		tenantID, orgID, strings.ToLower(strings.TrimSpace(name)),
	)
	return scanOrgPropertyDefinition(row)
}

func (s *PostgresStore) ListOrgPropertyDefinitions(ctx context.Context, tenantID string, orgIDs []string) ([]*OrgPropertyDefinition, error) {
	if len(orgIDs) == 0 {
		return []*OrgPropertyDefinition{}, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+orgPropDefSelectColumns+`
		FROM review.org_property_definitions
		WHERE tenant_id = $1 AND org_id = ANY($2)
		ORDER BY org_id ASC, name ASC`,
		tenantID, nonNilStringSlice(orgIDs),
	)
	if err != nil {
		return nil, fmt.Errorf("list org property definitions: %w", err)
	}
	defer rows.Close()

	out := make([]*OrgPropertyDefinition, 0)
	for rows.Next() {
		d, scanErr := scanOrgPropertyDefinition(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PostgresStore) UpdateOrgPropertyDefinition(ctx context.Context, def *OrgPropertyDefinition) error {
	allowed := nonNilStringSlice(def.AllowedValues)
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.org_property_definitions
		SET allowed_values = $4,
		    required = $5,
		    editor_min_role = $6,
		    updated_at = $7
		WHERE tenant_id = $1 AND org_id = $2 AND name = $3`,
		def.TenantID, def.OrgID, strings.ToLower(def.Name),
		allowed, def.Required, def.EditorMinRole, def.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update org property definition: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteOrgPropertyDefinition(ctx context.Context, tenantID, orgID, name string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM review.org_property_definitions
		WHERE tenant_id = $1 AND org_id = $2 AND name = $3`,
		tenantID, orgID, strings.ToLower(strings.TrimSpace(name)),
	)
	if err != nil {
		return fmt.Errorf("delete org property definition: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpdateRepositoryCustomProperties(ctx context.Context, tenantID, ownerSlug, name string, props map[string]string, updatedAt time.Time) error {
	raw, err := marshalStringMapJSON(props)
	if err != nil {
		return fmt.Errorf("marshal custom_properties_json: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.repositories
		SET custom_properties_json = $4::jsonb,
		    updated_at = $5
		WHERE tenant_id = $1 AND owner_slug = $2 AND name = $3`,
		tenantID, strings.ToLower(ownerSlug), strings.ToLower(name),
		string(raw), updatedAt,
	)
	if err != nil {
		return fmt.Errorf("update repository custom properties: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
