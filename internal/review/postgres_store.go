package review

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store backed by a Geo-Ready PostgreSQL pgxpool.
// Every query leads with tenant_id in WHERE and uses composite PK (tenant_id, id).
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore wraps pool in a Geo-Ready PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

const prSelectColumns = `
	tenant_id, id, repo_id, number, title, description, author_id,
	source_branch, target_branch, head_commit_oid, base_commit_oid,
	object_format, state, COALESCE(stack_id, ''), COALESCE(parent_pull_request_id, ''),
	stack_position, stack_merge_mode, needs_rebase, head_signature_status,
	last_ref_ulid, created_at, updated_at`

func scanPR(row pgx.Row) (*PullRequest, error) {
	var pr PullRequest
	var state, mergeMode, sigStatus string
	err := row.Scan(
		&pr.TenantID, &pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Description, &pr.AuthorID,
		&pr.SourceBranch, &pr.TargetBranch, &pr.HeadCommitOID, &pr.BaseCommitOID,
		&pr.ObjectFormat, &state, &pr.StackID, &pr.ParentPullRequestID,
		&pr.StackPosition, &mergeMode, &pr.NeedsRebase, &sigStatus,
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
	_, err := s.pool.Exec(ctx, `
		INSERT INTO review.pull_requests (
			tenant_id, id, repo_id, number, title, description, author_id,
			source_branch, target_branch, head_commit_oid, base_commit_oid,
			object_format, state, stack_id, parent_pull_request_id,
			stack_position, stack_merge_mode, needs_rebase, head_signature_status,
			last_ref_ulid, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11,
			$12, $13, $14, $15,
			$16, $17, $18, $19,
			$20, $21, $22
		)`,
		pr.TenantID, pr.ID, pr.RepoID, pr.Number, pr.Title, pr.Description, pr.AuthorID,
		pr.SourceBranch, pr.TargetBranch, pr.HeadCommitOID, pr.BaseCommitOID,
		pr.ObjectFormat, string(pr.State), nullableText(pr.StackID), nullableText(pr.ParentPullRequestID),
		pr.StackPosition, string(pr.StackMergeMode), pr.NeedsRebase, string(pr.HeadSignatureStatus),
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
	rows, err := s.pool.Query(ctx, `SELECT `+prSelectColumns+`
		FROM review.pull_requests
		WHERE tenant_id = $1
		  AND ($2 = '' OR repo_id = $2)
		  AND ($3 = '' OR state = $3)
		ORDER BY number DESC
		LIMIT $4 OFFSET $5`,
		tenantID, filter.RepoID, string(filter.State), limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("list pull requests: %w", err)
	}
	defer rows.Close()
	return collectPRRows(rows)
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

func (s *PostgresStore) UpdatePullRequest(ctx context.Context, pr *PullRequest) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.pull_requests
		SET title = $3,
		    description = $4,
		    target_branch = $5,
		    head_commit_oid = $6,
		    base_commit_oid = $7,
		    state = $8,
		    stack_id = $9,
		    parent_pull_request_id = $10,
		    stack_position = $11,
		    stack_merge_mode = $12,
		    needs_rebase = $13,
		    head_signature_status = $14,
		    last_ref_ulid = $15,
		    updated_at = $16
		WHERE tenant_id = $1 AND id = $2`,
		pr.TenantID, pr.ID, pr.Title, pr.Description, pr.TargetBranch,
		pr.HeadCommitOID, pr.BaseCommitOID, string(pr.State),
		nullableText(pr.StackID), nullableText(pr.ParentPullRequestID),
		pr.StackPosition, string(pr.StackMergeMode), pr.NeedsRebase,
		string(pr.HeadSignatureStatus), pr.LastRefULID, pr.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update pull request: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateReview(ctx context.Context, rev *Review) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO review.reviews (
			tenant_id, id, pull_request_id, reviewer_id, decision, summary, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		rev.TenantID, rev.ID, rev.PullRequestID, rev.ReviewerID, string(rev.Decision), rev.Summary, rev.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert review: %w", err)
	}
	return nil
}

func (s *PostgresStore) ListReviews(ctx context.Context, tenantID, prID string) ([]*Review, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, pull_request_id, reviewer_id, decision, summary, created_at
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
		var r Review
		var decision string
		if err := rows.Scan(&r.TenantID, &r.ID, &r.PullRequestID, &r.ReviewerID, &decision, &r.Summary, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Decision = ReviewDecision(decision)
		out = append(out, &r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateInlineComment(ctx context.Context, c *InlineComment) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO review.inline_comments (
			tenant_id, id, pull_request_id, thread_id, author_id,
			file_path, line_number, commit_oid, body, resolved, outdated, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		c.TenantID, c.ID, c.PullRequestID, c.ThreadID, c.AuthorID,
		c.FilePath, c.LineNumber, c.CommitOID, c.Body, c.Resolved, c.Outdated, c.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert inline comment: %w", err)
	}
	return nil
}

func (s *PostgresStore) ListInlineComments(ctx context.Context, tenantID, prID string) ([]*InlineComment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, pull_request_id, thread_id, author_id,
		       file_path, line_number, commit_oid, body, resolved, outdated, created_at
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
		if err := rows.Scan(
			&c.TenantID, &c.ID, &c.PullRequestID, &c.ThreadID, &c.AuthorID,
			&c.FilePath, &c.LineNumber, &c.CommitOID, &c.Body, &c.Resolved, &c.Outdated, &c.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) SetThreadResolved(ctx context.Context, tenantID, prID, threadID string, resolved bool) (int, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE review.inline_comments
		SET resolved = $4
		WHERE tenant_id = $1 AND pull_request_id = $2 AND thread_id = $3`,
		tenantID, prID, threadID, resolved,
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
		  AND commit_oid <> '' AND commit_oid <> $3 AND outdated = FALSE`,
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
