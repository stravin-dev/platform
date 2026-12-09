package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"stravin.dev/platform/pkg/workflow"
)

type pgxQuerier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PostgresStore implements Store against Geo-Ready PostgreSQL (migrations/run/0001_init.sql).
// Every query leads with tenant_id and avoids Postgres-only extensions or advisory locks.
type PostgresStore struct {
	pool pgxQuerier
}

// NewPostgresStore creates a Geo-Ready PostgresStore backed by pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func newPostgresStoreWithQuerier(q pgxQuerier) *PostgresStore {
	return &PostgresStore{pool: q}
}

// EnsureSchema applies idempotent additive column upgrades for existing local Postgres volumes.
func (s *PostgresStore) EnsureSchema(ctx context.Context) error {
	const ddl = `
ALTER TABLE run.workflow_jobs ADD COLUMN IF NOT EXISTS spec_json JSONB;
ALTER TABLE run.workflow_jobs ADD COLUMN IF NOT EXISTS log_object_key TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS core_tenant_id TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS core_repo_id TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS run_number INTEGER NOT NULL DEFAULT 0;
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS commit_title TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS actor_name TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS workflow_source TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS workflow_source_oid TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS app_id TEXT NOT NULL DEFAULT 'stravin-run';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS policy_version TEXT NOT NULL DEFAULT 'v1';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS is_fork_pr BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS approved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ;
ALTER TABLE run.verdicts ADD COLUMN IF NOT EXISTS workflow_path TEXT NOT NULL DEFAULT '';
ALTER TABLE run.verdicts ADD COLUMN IF NOT EXISTS workflow_source TEXT NOT NULL DEFAULT '';
ALTER TABLE run.verdicts ADD COLUMN IF NOT EXISTS workflow_source_oid TEXT NOT NULL DEFAULT '';
ALTER TABLE run.verdicts ADD COLUMN IF NOT EXISTS runner_pool_class TEXT NOT NULL DEFAULT '';
ALTER TABLE run.verdicts ADD COLUMN IF NOT EXISTS check_binding_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE run.verdicts ADD COLUMN IF NOT EXISTS trigger_event TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_verdicts_tenant_tree_binding_reuse
    ON run.verdicts (tenant_id, repo_id, tree_oid, check_name, app_id, runner_pool, check_binding_digest, workflow_source_oid, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_verdicts_tenant_repo_commit_check_created
    ON run.verdicts (tenant_id, repo_id, commit_oid, check_name, check_binding_digest, created_at DESC, id DESC);
CREATE TABLE IF NOT EXISTS run.commit_check_revisions (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    commit_oid TEXT NOT NULL,
    checks_state_rev BIGINT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_commit_check_revisions_tenant_repo_commit
    ON run.commit_check_revisions (tenant_id, repo_id, commit_oid);
CREATE TABLE IF NOT EXISTS run.cas_blobs (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    ref_scope TEXT NOT NULL,
    runner_pool TEXT NOT NULL,
    digest TEXT NOT NULL,
    size_bytes BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    s3_key TEXT NOT NULL,
    last_accessed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    committed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_cas_blobs_tenant_scope_digest
    ON run.cas_blobs (tenant_id, repo_id, ref_scope, digest);
CREATE INDEX IF NOT EXISTS idx_cas_blobs_tenant_repo_lru
    ON run.cas_blobs (tenant_id, repo_id, last_accessed_at);
CREATE TABLE IF NOT EXISTS run.cas_action_results (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    ref_scope TEXT NOT NULL,
    runner_pool TEXT NOT NULL,
    action_digest TEXT NOT NULL,
    command_digest TEXT NOT NULL,
    input_root_digest TEXT NOT NULL,
    platform_hash TEXT NOT NULL DEFAULT '',
    output_files_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    stdout_digest TEXT NOT NULL DEFAULT '',
    stderr_digest TEXT NOT NULL DEFAULT '',
    exit_code INTEGER NOT NULL DEFAULT 0,
    last_accessed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_cas_action_results_tenant_scope_digest
    ON run.cas_action_results (tenant_id, repo_id, ref_scope, action_digest);
CREATE INDEX IF NOT EXISTS idx_cas_action_results_tenant_repo_lru
    ON run.cas_action_results (tenant_id, repo_id, last_accessed_at);
CREATE TABLE IF NOT EXISTS run.secrets (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    scope TEXT NOT NULL CHECK (scope IN ('org', 'repo')),
    scope_id TEXT NOT NULL,
    name TEXT NOT NULL,
    ciphertext BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_secrets_tenant_scope_name
    ON run.secrets (tenant_id, scope, scope_id, name);
CREATE INDEX IF NOT EXISTS idx_secrets_tenant_scope_updated
    ON run.secrets (tenant_id, scope, scope_id, updated_at DESC, name ASC);`
	_, err := s.pool.Exec(ctx, ddl)
	if err != nil {
		return fmt.Errorf("ensure run schema: %w", err)
	}
	return nil
}

func (s *PostgresStore) CreateRun(ctx context.Context, r WorkflowRun) (WorkflowRun, error) {
	const q = `
INSERT INTO run.workflow_runs (
	tenant_id, id, repo_id, core_tenant_id, core_repo_id, workflow_path, workflow_name,
	workflow_source, workflow_source_oid, app_id, policy_version, is_fork_pr, approved_by, approved_at,
	trigger_event, ref_name, commit_oid, tree_oid, status, conclusion,
	temporal_workflow_id, temporal_run_id, actor_id,
	run_number, commit_title, actor_name,
	created_at, started_at, completed_at, updated_at
) VALUES (
	$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,
	CASE WHEN $24 > 0 THEN $24 ELSE (SELECT COALESCE(MAX(run_number), 0) + 1 FROM run.workflow_runs WHERE tenant_id = $1 AND repo_id = $3) END,
	$25,$26,$27,$28,$29,$30
) RETURNING run_number`
	err := s.pool.QueryRow(ctx, q,
		r.TenantID, r.ID, r.RepoID, r.CoreTenantID, r.CoreRepoID, r.WorkflowPath, r.WorkflowName,
		string(r.WorkflowSource), r.WorkflowSourceOID, r.AppID, r.PolicyVersion, r.IsForkPR, r.ApprovedBy, r.ApprovedAt,
		r.TriggerEvent, r.RefName, r.CommitOID, r.TreeOID, string(r.Status), string(r.Conclusion),
		r.TemporalWorkflowID, r.TemporalRunID, r.ActorID,
		r.RunNumber, r.CommitTitle, r.ActorName,
		r.CreatedAt, r.StartedAt, r.CompletedAt, r.UpdatedAt,
	).Scan(&r.RunNumber)
	if err != nil {
		return WorkflowRun{}, fmt.Errorf("insert workflow_run: %w", err)
	}
	return r, nil
}

func (s *PostgresStore) GetRun(ctx context.Context, tenantID, runID string) (WorkflowRun, error) {
	const q = `
SELECT tenant_id, id, repo_id, core_tenant_id, core_repo_id, workflow_path, workflow_name,
       workflow_source, workflow_source_oid, app_id, policy_version, is_fork_pr, approved_by, approved_at,
       trigger_event, ref_name, commit_oid, tree_oid, status, conclusion,
       temporal_workflow_id, temporal_run_id, actor_id,
       run_number, commit_title, actor_name,
       created_at, started_at, completed_at, updated_at
FROM run.workflow_runs
WHERE tenant_id = $1 AND id = $2`
	var r WorkflowRun
	var status, conclusion, wfSource string
	err := s.pool.QueryRow(ctx, q, tenantID, runID).Scan(
		&r.TenantID, &r.ID, &r.RepoID, &r.CoreTenantID, &r.CoreRepoID, &r.WorkflowPath, &r.WorkflowName,
		&wfSource, &r.WorkflowSourceOID, &r.AppID, &r.PolicyVersion, &r.IsForkPR, &r.ApprovedBy, &r.ApprovedAt,
		&r.TriggerEvent, &r.RefName, &r.CommitOID, &r.TreeOID, &status, &conclusion,
		&r.TemporalWorkflowID, &r.TemporalRunID, &r.ActorID,
		&r.RunNumber, &r.CommitTitle, &r.ActorName,
		&r.CreatedAt, &r.StartedAt, &r.CompletedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkflowRun{}, fmt.Errorf("%w: run %s", ErrNotFound, runID)
	}
	if err != nil {
		return WorkflowRun{}, fmt.Errorf("select workflow_run: %w", err)
	}
	r.WorkflowSource = WorkflowSourceKind(wfSource)
	r.Status = RunStatus(status)
	r.Conclusion = Conclusion(conclusion)
	return r, nil
}

func (s *PostgresStore) ListRuns(ctx context.Context, tenantID string, filter ListRunsFilter) ([]WorkflowRun, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	const q = `
SELECT tenant_id, id, repo_id, core_tenant_id, core_repo_id, workflow_path, workflow_name,
       workflow_source, workflow_source_oid, app_id, policy_version, is_fork_pr, approved_by, approved_at,
       trigger_event, ref_name, commit_oid, tree_oid, status, conclusion,
       temporal_workflow_id, temporal_run_id, actor_id,
       run_number, commit_title, actor_name,
       created_at, started_at, completed_at, updated_at
FROM run.workflow_runs
WHERE tenant_id = $1
  AND ($2 = '' OR repo_id = $2)
  AND ($3 = '' OR status = $3)
ORDER BY created_at DESC
LIMIT $4 OFFSET $5`
	rows, err := s.pool.Query(ctx, q, tenantID, filter.RepoID, string(filter.Status), limit, filter.Offset)
	if err != nil {
		return nil, fmt.Errorf("list workflow_runs: %w", err)
	}
	defer rows.Close()

	var out []WorkflowRun
	for rows.Next() {
		var r WorkflowRun
		var status, conclusion, wfSource string
		if err := rows.Scan(
			&r.TenantID, &r.ID, &r.RepoID, &r.CoreTenantID, &r.CoreRepoID, &r.WorkflowPath, &r.WorkflowName,
			&wfSource, &r.WorkflowSourceOID, &r.AppID, &r.PolicyVersion, &r.IsForkPR, &r.ApprovedBy, &r.ApprovedAt,
			&r.TriggerEvent, &r.RefName, &r.CommitOID, &r.TreeOID, &status, &conclusion,
			&r.TemporalWorkflowID, &r.TemporalRunID, &r.ActorID,
			&r.RunNumber, &r.CommitTitle, &r.ActorName,
			&r.CreatedAt, &r.StartedAt, &r.CompletedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan workflow_run: %w", err)
		}
		r.WorkflowSource = WorkflowSourceKind(wfSource)
		r.Status = RunStatus(status)
		r.Conclusion = Conclusion(conclusion)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateRunStatus(ctx context.Context, tenantID, runID string, status RunStatus, conclusion Conclusion, temporalWorkflowID, temporalRunID string) (WorkflowRun, error) {
	now := time.Now().UTC()
	const q = `
UPDATE run.workflow_runs
SET status = $3,
    conclusion = CASE WHEN $4 <> '' THEN $4 ELSE conclusion END,
    temporal_workflow_id = CASE WHEN $5 <> '' THEN $5 ELSE temporal_workflow_id END,
    temporal_run_id = CASE WHEN $6 <> '' THEN $6 ELSE temporal_run_id END,
    started_at = CASE WHEN $3 = 'IN_PROGRESS' AND started_at IS NULL THEN $7 ELSE started_at END,
    completed_at = CASE WHEN $3 IN ('COMPLETED', 'CANCELLED') THEN $7 ELSE completed_at END,
    updated_at = $7
WHERE tenant_id = $1 AND id = $2`
	tag, err := s.pool.Exec(ctx, q, tenantID, runID, string(status), string(conclusion), temporalWorkflowID, temporalRunID, now)
	if err != nil {
		return WorkflowRun{}, fmt.Errorf("update workflow_run: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return WorkflowRun{}, fmt.Errorf("%w: run %s", ErrNotFound, runID)
	}
	return s.GetRun(ctx, tenantID, runID)
}

func (s *PostgresStore) CreateJobs(ctx context.Context, jobs []WorkflowJob) error {
	const q = `
INSERT INTO run.workflow_jobs (
	tenant_id, id, run_id, repo_id, job_key, name, runner_pool,
	labels_json, needs_json, matrix_json, spec_json, status, conclusion, attempt, log_object_key,
	created_at, started_at, completed_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`
	for _, j := range jobs {
		labelsRaw, _ := json.Marshal(j.Labels)
		needsRaw, _ := json.Marshal(j.Needs)
		matrixRaw, _ := json.Marshal(j.Matrix)
		var specRaw []byte
		if j.Spec != nil {
			specRaw, _ = json.Marshal(j.Spec)
		}
		if _, err := s.pool.Exec(ctx, q,
			j.TenantID, j.ID, j.RunID, j.RepoID, j.JobKey, j.Name, j.RunnerPool,
			labelsRaw, needsRaw, matrixRaw, specRaw, string(j.Status), string(j.Conclusion), j.Attempt, j.LogObjectKey,
			j.CreatedAt, j.StartedAt, j.CompletedAt, j.UpdatedAt,
		); err != nil {
			return fmt.Errorf("insert workflow_job %s: %w", j.ID, err)
		}
	}
	return nil
}

func (s *PostgresStore) GetJob(ctx context.Context, tenantID, jobID string) (WorkflowJob, error) {
	const q = `
SELECT tenant_id, id, run_id, repo_id, job_key, name, runner_pool,
       labels_json, needs_json, matrix_json, spec_json, status, conclusion, attempt, log_object_key,
       created_at, started_at, completed_at, updated_at
FROM run.workflow_jobs
WHERE tenant_id = $1 AND id = $2`
	return scanJob(s.pool.QueryRow(ctx, q, tenantID, jobID), jobID)
}

func (s *PostgresStore) ListJobsByRun(ctx context.Context, tenantID, runID string) ([]WorkflowJob, error) {
	const q = `
SELECT tenant_id, id, run_id, repo_id, job_key, name, runner_pool,
       labels_json, needs_json, matrix_json, spec_json, status, conclusion, attempt, log_object_key,
       created_at, started_at, completed_at, updated_at
FROM run.workflow_jobs
WHERE tenant_id = $1 AND run_id = $2
ORDER BY created_at ASC, job_key ASC`
	rows, err := s.pool.Query(ctx, q, tenantID, runID)
	if err != nil {
		return nil, fmt.Errorf("list workflow_jobs: %w", err)
	}
	defer rows.Close()

	var out []WorkflowJob
	for rows.Next() {
		j, err := scanJob(rows, "")
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateJob(ctx context.Context, job WorkflowJob) error {
	const q = `
UPDATE run.workflow_jobs
SET status = $3, conclusion = $4, attempt = $5,
    log_object_key = CASE WHEN $6 <> '' THEN $6 ELSE log_object_key END,
    started_at = $7, completed_at = $8, updated_at = $9
WHERE tenant_id = $1 AND id = $2`
	tag, err := s.pool.Exec(ctx, q,
		job.TenantID, job.ID, string(job.Status), string(job.Conclusion), job.Attempt,
		job.LogObjectKey, job.StartedAt, job.CompletedAt, time.Now().UTC(),
	)
	if err != nil {
		return fmt.Errorf("update workflow_job: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: job %s", ErrNotFound, job.ID)
	}
	return nil
}

func (s *PostgresStore) SetJobLogObjectKey(ctx context.Context, tenantID, jobID, objectKey string) error {
	const q = `
UPDATE run.workflow_jobs
SET log_object_key = $3, updated_at = $4
WHERE tenant_id = $1 AND id = $2`
	tag, err := s.pool.Exec(ctx, q, tenantID, jobID, objectKey, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("set job log_object_key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: job %s", ErrNotFound, jobID)
	}
	return nil
}

func (s *PostgresStore) FindQueuedJobForPool(ctx context.Context, tenantID, runnerPool string, labels []string) (WorkflowJob, error) {
	const q = `
SELECT tenant_id, id, run_id, repo_id, job_key, name, runner_pool,
       labels_json, needs_json, matrix_json, spec_json, status, conclusion, attempt, log_object_key,
       created_at, started_at, completed_at, updated_at
FROM run.workflow_jobs
WHERE tenant_id = $1 AND runner_pool = $2 AND status = 'QUEUED'
ORDER BY created_at ASC, id ASC`
	rows, err := s.pool.Query(ctx, q, tenantID, runnerPool)
	if err != nil {
		return WorkflowJob{}, fmt.Errorf("find queued job: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		j, err := scanJob(rows, "")
		if err != nil {
			return WorkflowJob{}, err
		}
		if labelsSatisfied(j.Labels, labels) {
			return j, nil
		}
	}
	if err := rows.Err(); err != nil {
		return WorkflowJob{}, err
	}
	return WorkflowJob{}, fmt.Errorf("%w: no queued job for pool %s", ErrNotFound, runnerPool)
}

func (s *PostgresStore) CreateLease(ctx context.Context, lease RunnerLease) error {
	const q = `
INSERT INTO run.runner_leases (
	tenant_id, id, repo_id, job_id, attempt_id, runner_pool,
	runner_instance_id, token_jti, state, heartbeat_at, expires_at, created_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
ON CONFLICT (tenant_id, job_id, attempt_id) DO NOTHING`
	tag, err := s.pool.Exec(ctx, q,
		lease.TenantID, lease.LeaseID, lease.RepoID, lease.JobID, lease.AttemptID, lease.RunnerPool,
		lease.RunnerInstanceID, lease.TokenJTI, string(lease.State), lease.HeartbeatAt, lease.ExpiresAt, lease.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert runner_lease: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: lease already exists for job %s attempt %s", ErrConflict, lease.JobID, lease.AttemptID)
	}
	return nil
}

func (s *PostgresStore) GetLease(ctx context.Context, tenantID, leaseID string) (RunnerLease, error) {
	const q = `
SELECT l.tenant_id, l.id, l.repo_id, j.run_id, l.job_id, l.attempt_id,
       l.runner_pool, l.runner_instance_id, l.token_jti, l.state,
       l.heartbeat_at, l.expires_at, l.created_at
FROM run.runner_leases l
JOIN run.workflow_jobs j ON j.tenant_id = l.tenant_id AND j.id = l.job_id
WHERE l.tenant_id = $1 AND l.id = $2`
	var l RunnerLease
	var state string
	err := s.pool.QueryRow(ctx, q, tenantID, leaseID).Scan(
		&l.TenantID, &l.LeaseID, &l.RepoID, &l.RunID, &l.JobID, &l.AttemptID,
		&l.RunnerPool, &l.RunnerInstanceID, &l.TokenJTI, &state,
		&l.HeartbeatAt, &l.ExpiresAt, &l.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunnerLease{}, fmt.Errorf("%w: lease %s", ErrNotFound, leaseID)
	}
	if err != nil {
		return RunnerLease{}, fmt.Errorf("select runner_lease: %w", err)
	}
	l.State = LeaseState(state)
	l.CancelRequested = l.State == LeaseStateCancelled
	return l, nil
}

func (s *PostgresStore) UpdateLease(ctx context.Context, lease RunnerLease) error {
	const q = `
UPDATE run.runner_leases
SET state = $3, token_jti = $4, heartbeat_at = $5, expires_at = $6
WHERE tenant_id = $1 AND id = $2`
	tag, err := s.pool.Exec(ctx, q,
		lease.TenantID, lease.LeaseID, string(lease.State), lease.TokenJTI, lease.HeartbeatAt, lease.ExpiresAt,
	)
	if err != nil {
		return fmt.Errorf("update runner_lease: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: lease %s", ErrNotFound, lease.LeaseID)
	}
	return nil
}

func (s *PostgresStore) ListActiveLeasesByRun(ctx context.Context, tenantID, runID string) ([]RunnerLease, error) {
	const q = `
SELECT l.tenant_id, l.id, l.repo_id, j.run_id, l.job_id, l.attempt_id,
       l.runner_pool, l.runner_instance_id, l.token_jti, l.state,
       l.heartbeat_at, l.expires_at, l.created_at
FROM run.runner_leases l
JOIN run.workflow_jobs j ON j.tenant_id = l.tenant_id AND j.id = l.job_id
WHERE l.tenant_id = $1 AND j.run_id = $2 AND l.state = 'ACTIVE'`
	rows, err := s.pool.Query(ctx, q, tenantID, runID)
	if err != nil {
		return nil, fmt.Errorf("list active leases: %w", err)
	}
	defer rows.Close()

	var out []RunnerLease
	for rows.Next() {
		var l RunnerLease
		var state string
		if err := rows.Scan(
			&l.TenantID, &l.LeaseID, &l.RepoID, &l.RunID, &l.JobID, &l.AttemptID,
			&l.RunnerPool, &l.RunnerInstanceID, &l.TokenJTI, &state,
			&l.HeartbeatAt, &l.ExpiresAt, &l.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan lease: %w", err)
		}
		l.State = LeaseState(state)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *PostgresStore) RecordVerdict(ctx context.Context, v CheckVerdict) error {
	v = normalizeVerdictProvenance(v)
	const q = `
INSERT INTO run.verdicts (
	tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
	commit_oid, tree_oid, check_name, app_id, runner_pool, runner_pool_class,
	workflow_path, workflow_source, workflow_source_oid, trigger_event, check_binding_digest,
	policy_version, conclusion, reused_from_tree_oid, created_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)`
	_, err := s.pool.Exec(ctx, q,
		v.TenantID, v.ID, v.RepoID, v.RunID, v.BatchRunID, v.QueueEntryID,
		v.CommitOID, v.TreeOID, v.CheckName, v.AppID, v.RunnerPool, string(v.RunnerPoolClass),
		v.WorkflowPath, string(v.WorkflowSource), v.WorkflowSourceOID, v.TriggerEvent, v.CheckBindingDigest,
		v.PolicyVersion, string(v.Conclusion), v.ReusedFromTreeOID, v.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert verdict: %w", err)
	}
	return nil
}

func (s *PostgresStore) FindReusableVerdict(ctx context.Context, key TreeOIDReuseKey) (CheckVerdict, bool, error) {
	var row pgx.Row
	if key.CheckBindingDigest != "" {
		const q = `
SELECT tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
       commit_oid, tree_oid, check_name, app_id, runner_pool, runner_pool_class,
       workflow_path, workflow_source, workflow_source_oid, trigger_event, check_binding_digest,
       policy_version, conclusion, reused_from_tree_oid, created_at
FROM run.verdicts
WHERE tenant_id = $1 AND repo_id = $2 AND tree_oid = $3
  AND check_name = $4 AND app_id = $5 AND runner_pool = $6
  AND check_binding_digest = $7 AND workflow_source_oid = $8
  AND conclusion = 'SUCCESS'
ORDER BY created_at DESC
LIMIT 1`
		row = s.pool.QueryRow(ctx, q,
			key.TenantID, key.RepoID, key.TreeOID, key.CheckName, key.AppID, key.RunnerPool,
			key.CheckBindingDigest, key.WorkflowSourceOID,
		)
	} else {
		const q = `
SELECT tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
       commit_oid, tree_oid, check_name, app_id, runner_pool, runner_pool_class,
       workflow_path, workflow_source, workflow_source_oid, trigger_event, check_binding_digest,
       policy_version, conclusion, reused_from_tree_oid, created_at
FROM run.verdicts
WHERE tenant_id = $1 AND repo_id = $2 AND tree_oid = $3
  AND check_name = $4 AND app_id = $5 AND runner_pool = $6 AND policy_version = $7
  AND conclusion = 'SUCCESS'
ORDER BY created_at DESC
LIMIT 1`
		row = s.pool.QueryRow(ctx, q,
			key.TenantID, key.RepoID, key.TreeOID, key.CheckName, key.AppID, key.RunnerPool, key.PolicyVersion,
		)
	}
	v, err := scanVerdict(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return CheckVerdict{}, false, nil
	}
	if err != nil {
		return CheckVerdict{}, false, fmt.Errorf("find reusable verdict: %w", err)
	}
	return v, true, nil
}

func (s *PostgresStore) ListVerdictsByRun(ctx context.Context, tenantID, runID string) ([]CheckVerdict, error) {
	const q = `
SELECT tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
       commit_oid, tree_oid, check_name, app_id, runner_pool, runner_pool_class,
       workflow_path, workflow_source, workflow_source_oid, trigger_event, check_binding_digest,
       policy_version, conclusion, reused_from_tree_oid, created_at
FROM run.verdicts
WHERE tenant_id = $1 AND run_id = $2
ORDER BY created_at ASC`
	rows, err := s.pool.Query(ctx, q, tenantID, runID)
	if err != nil {
		return nil, fmt.Errorf("list verdicts: %w", err)
	}
	defer rows.Close()

	var out []CheckVerdict
	for rows.Next() {
		v, err := scanVerdict(rows)
		if err != nil {
			return nil, fmt.Errorf("scan verdict: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *PostgresStore) BumpCommitChecksStateRev(ctx context.Context, tenantID, repoID, commitOID string) (int64, error) {
	const q = `
INSERT INTO run.commit_check_revisions (tenant_id, id, repo_id, commit_oid, checks_state_rev, updated_at)
VALUES ($1, $2, $3, $4, 1, $5)
ON CONFLICT (tenant_id, id)
DO UPDATE SET checks_state_rev = run.commit_check_revisions.checks_state_rev + 1, updated_at = EXCLUDED.updated_at
RETURNING checks_state_rev`
	var rev int64
	if err := s.pool.QueryRow(ctx, q, tenantID, repoID+":"+commitOID, repoID, commitOID, time.Now().UTC()).Scan(&rev); err != nil {
		return 0, fmt.Errorf("bump commit checks_state_rev: %w", err)
	}
	return rev, nil
}

func (s *PostgresStore) ListCommitChecks(ctx context.Context, tenantID, repoID, commitOID string) (CommitChecksResult, error) {
	var rev int64
	const revQ = `
SELECT checks_state_rev
FROM run.commit_check_revisions
WHERE tenant_id = $1 AND repo_id = $2 AND commit_oid = $3`
	if err := s.pool.QueryRow(ctx, revQ, tenantID, repoID, commitOID).Scan(&rev); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return CommitChecksResult{}, fmt.Errorf("select commit checks_state_rev: %w", err)
	}

	const verdictsQ = `
SELECT DISTINCT ON (check_name, check_binding_digest)
       tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
       commit_oid, tree_oid, check_name, app_id, runner_pool, runner_pool_class,
       workflow_path, workflow_source, workflow_source_oid, trigger_event, check_binding_digest,
       policy_version, conclusion, reused_from_tree_oid, created_at
FROM run.verdicts
WHERE tenant_id = $1 AND repo_id = $2 AND commit_oid = $3
ORDER BY check_name ASC, check_binding_digest ASC, created_at DESC, id DESC`
	vRows, err := s.pool.Query(ctx, verdictsQ, tenantID, repoID, commitOID)
	if err != nil {
		return CommitChecksResult{}, fmt.Errorf("list commit verdicts: %w", err)
	}
	defer vRows.Close()

	latest := make(map[string]CommitCheckStatus)
	for vRows.Next() {
		v, sErr := scanVerdict(vRows)
		if sErr != nil {
			return CommitChecksResult{}, fmt.Errorf("scan commit verdict: %w", sErr)
		}
		poolClass := v.RunnerPoolClass
		if poolClass == "" {
			poolClass = ClassifyRunnerPool(v.RunnerPool)
		}
		digest := v.CheckBindingDigest
		if digest == "" {
			digest = ComputeCheckBindingDigest(CheckBinding{
				AppID:           v.AppID,
				CheckName:       v.CheckName,
				RunnerPoolClass: poolClass,
				WorkflowPath:    v.WorkflowPath,
				WorkflowSource:  v.WorkflowSource,
			})
		}
		status := verdictStatus(v.Conclusion)
		k := v.CheckName + "\x00" + digest
		latest[k] = CommitCheckStatus{
			CheckName:          v.CheckName,
			Status:             status,
			Conclusion:         v.Conclusion,
			RunID:              v.RunID,
			VerdictID:          v.ID,
			AppID:              v.AppID,
			WorkflowPath:       v.WorkflowPath,
			WorkflowSource:     v.WorkflowSource,
			WorkflowSourceOID:  v.WorkflowSourceOID,
			RunnerPool:         v.RunnerPool,
			RunnerPoolClass:    poolClass,
			TriggerEvent:       v.TriggerEvent,
			CheckBindingDigest: digest,
			ReusedFromTreeOID:  v.ReusedFromTreeOID,
			UpdatedAt:          v.CreatedAt,
		}
	}
	if err := vRows.Err(); err != nil {
		return CommitChecksResult{}, fmt.Errorf("iterate commit verdicts: %w", err)
	}

	// Single batched query for active (QUEUED / LEASED / IN_PROGRESS) jobs on this commit.
	const activeJobsQ = `
SELECT j.id, j.run_id, j.job_key, j.runner_pool, j.status, j.updated_at,
       r.app_id, r.workflow_path, r.workflow_source, r.workflow_source_oid, r.trigger_event
FROM run.workflow_jobs j
JOIN run.workflow_runs r ON r.tenant_id = j.tenant_id AND r.id = j.run_id
WHERE r.tenant_id = $1 AND r.repo_id = $2 AND r.commit_oid = $3
  AND j.status IN ('QUEUED', 'LEASED', 'IN_PROGRESS')
ORDER BY j.updated_at DESC, j.id DESC`
	jRows, err := s.pool.Query(ctx, activeJobsQ, tenantID, repoID, commitOID)
	if err != nil {
		return CommitChecksResult{}, fmt.Errorf("list active commit jobs: %w", err)
	}
	defer jRows.Close()

	for jRows.Next() {
		var jobID, runID, jobKey, runnerPool, statusStr, appID, wfPath, wfSourceStr, wfSourceOID, triggerEvent string
		var updatedAt time.Time
		if err := jRows.Scan(
			&jobID, &runID, &jobKey, &runnerPool, &statusStr, &updatedAt,
			&appID, &wfPath, &wfSourceStr, &wfSourceOID, &triggerEvent,
		); err != nil {
			return CommitChecksResult{}, fmt.Errorf("scan active commit job: %w", err)
		}
		if appID == "" {
			appID = DefaultAppID
		}
		wfSource := NormalizeWorkflowSource(WorkflowSourceKind(wfSourceStr), triggerEvent)
		poolClass := ClassifyRunnerPool(runnerPool)
		digest := ComputeCheckBindingDigest(CheckBinding{
			AppID:           appID,
			CheckName:       jobKey,
			RunnerPoolClass: poolClass,
			WorkflowPath:    wfPath,
			WorkflowSource:  wfSource,
		})
		conc := ConclusionQueued
		status := string(JobStatusQueued)
		if JobStatus(statusStr) == JobStatusLeased || JobStatus(statusStr) == JobStatusInProgress {
			conc = ConclusionInProgress
			status = string(JobStatusInProgress)
		}
		k := jobKey + "\x00" + digest
		prev, exists := latest[k]
		if !exists || updatedAt.After(prev.UpdatedAt) {
			latest[k] = CommitCheckStatus{
				CheckName:          jobKey,
				Status:             status,
				Conclusion:         conc,
				RunID:              runID,
				JobID:              jobID,
				AppID:              appID,
				WorkflowPath:       wfPath,
				WorkflowSource:     wfSource,
				WorkflowSourceOID:  wfSourceOID,
				RunnerPool:         runnerPool,
				RunnerPoolClass:    poolClass,
				TriggerEvent:       triggerEvent,
				CheckBindingDigest: digest,
				UpdatedAt:          updatedAt,
			}
		}
	}
	if err := jRows.Err(); err != nil {
		return CommitChecksResult{}, fmt.Errorf("iterate active commit jobs: %w", err)
	}

	checks := make([]CommitCheckStatus, 0, len(latest))
	for _, c := range latest {
		checks = append(checks, c)
	}
	sort.Slice(checks, func(i, j int) bool {
		if checks[i].CheckName != checks[j].CheckName {
			return checks[i].CheckName < checks[j].CheckName
		}
		return checks[i].CheckBindingDigest < checks[j].CheckBindingDigest
	})

	return CommitChecksResult{
		TenantID:       tenantID,
		RepoID:         repoID,
		CommitOID:      commitOID,
		ChecksStateRev: rev,
		Checks:         checks,
	}, nil
}

func scanVerdict(row rowScanner) (CheckVerdict, error) {
	var v CheckVerdict
	var poolClass, wfSource, conc string
	err := row.Scan(
		&v.TenantID, &v.ID, &v.RepoID, &v.RunID, &v.BatchRunID, &v.QueueEntryID,
		&v.CommitOID, &v.TreeOID, &v.CheckName, &v.AppID, &v.RunnerPool, &poolClass,
		&v.WorkflowPath, &wfSource, &v.WorkflowSourceOID, &v.TriggerEvent, &v.CheckBindingDigest,
		&v.PolicyVersion, &conc, &v.ReusedFromTreeOID, &v.CreatedAt,
	)
	if err != nil {
		return CheckVerdict{}, err
	}
	v.RunnerPoolClass = RunnerPoolClass(poolClass)
	v.WorkflowSource = WorkflowSourceKind(wfSource)
	v.Conclusion = Conclusion(conc)
	return v, nil
}

func (s *PostgresStore) CreateArtifact(ctx context.Context, art Artifact, overwrite bool) error {
	if overwrite {
		const del = `DELETE FROM run.artifacts WHERE tenant_id = $1 AND repo_id = $2 AND run_id = $3 AND name = $4`
		if _, err := s.pool.Exec(ctx, del, art.TenantID, art.RepoID, art.RunID, art.Name); err != nil {
			return fmt.Errorf("delete existing artifact: %w", err)
		}
	}
	const q = `
INSERT INTO run.artifacts (
	tenant_id, id, repo_id, run_id, job_id, name, archive_format, status,
	upload_id, s3_key, archive_sha256, total_bytes, uncompressed_bytes,
	file_count, manifest_json, expires_at, created_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
ON CONFLICT (tenant_id, repo_id, run_id, name) DO NOTHING`
	manifestRaw, _ := json.Marshal(art.Manifest)
	tag, err := s.pool.Exec(ctx, q,
		art.TenantID, art.ID, art.RepoID, art.RunID, art.JobID, art.Name, art.ArchiveFormat, string(art.Status),
		art.UploadID, art.S3Key, art.ArchiveSHA256, art.TotalBytes, art.UncompressedBytes,
		art.FileCount, manifestRaw, art.ExpiresAt, art.CreatedAt, art.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert artifact: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: artifact %q already exists", ErrArtifactAlreadyExists, art.Name)
	}
	return nil
}

func (s *PostgresStore) GetArtifact(ctx context.Context, tenantID, artifactID string) (Artifact, error) {
	const q = `
SELECT tenant_id, id, repo_id, run_id, job_id, name, archive_format, status,
       upload_id, s3_key, archive_sha256, total_bytes, uncompressed_bytes,
       file_count, manifest_json, expires_at, created_at, updated_at
FROM run.artifacts
WHERE tenant_id = $1 AND id = $2`
	return scanArtifact(s.pool.QueryRow(ctx, q, tenantID, artifactID), artifactID)
}

func (s *PostgresStore) FinalizeArtifact(ctx context.Context, tenantID, artifactID, uploadID, archiveSHA256 string, totalBytes, uncompressedBytes int64, fileCount int, manifest []ArtifactManifestEntry) (Artifact, error) {
	manifestRaw, _ := json.Marshal(manifest)
	const q = `
UPDATE run.artifacts
SET status = 'READY', archive_sha256 = $4, total_bytes = $5,
    uncompressed_bytes = $6, file_count = $7, manifest_json = $8, updated_at = $9
WHERE tenant_id = $1 AND id = $2 AND upload_id = $3`
	tag, err := s.pool.Exec(ctx, q,
		tenantID, artifactID, uploadID, archiveSHA256, totalBytes, uncompressedBytes, fileCount, manifestRaw, time.Now().UTC(),
	)
	if err != nil {
		return Artifact{}, fmt.Errorf("finalize artifact: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Artifact{}, fmt.Errorf("%w: artifact %s", ErrNotFound, artifactID)
	}
	return s.GetArtifact(ctx, tenantID, artifactID)
}

func (s *PostgresStore) ListArtifacts(ctx context.Context, tenantID, runID, nameFilter string) ([]Artifact, error) {
	const q = `
SELECT tenant_id, id, repo_id, run_id, job_id, name, archive_format, status,
       upload_id, s3_key, archive_sha256, total_bytes, uncompressed_bytes,
       file_count, manifest_json, expires_at, created_at, updated_at
FROM run.artifacts
WHERE tenant_id = $1 AND run_id = $2 AND status = 'READY'
ORDER BY created_at ASC`
	rows, err := s.pool.Query(ctx, q, tenantID, runID)
	if err != nil {
		return nil, fmt.Errorf("list artifacts: %w", err)
	}
	defer rows.Close()

	var out []Artifact
	for rows.Next() {
		a, err := scanArtifact(rows, "")
		if err != nil {
			return nil, err
		}
		if nameFilter != "" {
			matched, _ := path.Match(nameFilter, a.Name)
			if !matched && a.Name != nameFilter {
				continue
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *PostgresStore) LookupCacheExact(ctx context.Context, tenantID, repoID, refScope, version, primaryKey string) (CacheEntry, bool, error) {
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, primary_key, version,
       archive_format, status, upload_id, s3_key, archive_sha256, total_bytes,
       last_accessed_at, committed_at, created_at
FROM run.cache_entries
WHERE tenant_id = $1 AND repo_id = $2 AND ref_scope = $3 AND version = $4 AND primary_key = $5
  AND status = 'COMMITTED'
LIMIT 1`
	c, err := scanCacheEntry(s.pool.QueryRow(ctx, q, tenantID, repoID, refScope, version, primaryKey))
	if errors.Is(err, ErrNotFound) {
		return CacheEntry{}, false, nil
	}
	if err != nil {
		return CacheEntry{}, false, err
	}
	return c, true, nil
}

func (s *PostgresStore) LookupCachePrefix(ctx context.Context, tenantID, repoID, refScope, version, keyPrefix string) (CacheEntry, bool, error) {
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, primary_key, version,
       archive_format, status, upload_id, s3_key, archive_sha256, total_bytes,
       last_accessed_at, committed_at, created_at
FROM run.cache_entries
WHERE tenant_id = $1 AND repo_id = $2 AND ref_scope = $3 AND version = $4
  AND status = 'COMMITTED' AND primary_key LIKE $5
ORDER BY committed_at DESC NULLS LAST, id DESC
LIMIT 1`
	c, err := scanCacheEntry(s.pool.QueryRow(ctx, q, tenantID, repoID, refScope, version, keyPrefix+"%"))
	if errors.Is(err, ErrNotFound) {
		return CacheEntry{}, false, nil
	}
	if err != nil {
		return CacheEntry{}, false, err
	}
	return c, true, nil
}

func (s *PostgresStore) TouchCacheAccessed(ctx context.Context, tenantID, cacheID string, at time.Time) error {
	const q = `UPDATE run.cache_entries SET last_accessed_at = $3 WHERE tenant_id = $1 AND id = $2`
	_, err := s.pool.Exec(ctx, q, tenantID, cacheID, at)
	return err
}

func (s *PostgresStore) ReserveCache(ctx context.Context, entry CacheEntry) error {
	const q = `
INSERT INTO run.cache_entries (
	tenant_id, id, repo_id, ref_scope, runner_pool, primary_key, version,
	archive_format, status, upload_id, s3_key, archive_sha256, total_bytes,
	last_accessed_at, committed_at, created_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
ON CONFLICT (tenant_id, repo_id, ref_scope, version, primary_key) DO NOTHING`
	tag, err := s.pool.Exec(ctx, q,
		entry.TenantID, entry.ID, entry.RepoID, entry.RefScope, entry.RunnerPool, entry.PrimaryKey, entry.Version,
		entry.ArchiveFormat, string(entry.Status), entry.UploadID, entry.S3Key, entry.ArchiveSHA256, entry.TotalBytes,
		entry.LastAccessedAt, entry.CommittedAt, entry.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("reserve cache: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: cache key %q already exists or in flight", ErrCacheAlreadyExists, entry.PrimaryKey)
	}
	return nil
}

func (s *PostgresStore) GetCacheEntry(ctx context.Context, tenantID, cacheID string) (CacheEntry, error) {
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, primary_key, version,
       archive_format, status, upload_id, s3_key, archive_sha256, total_bytes,
       last_accessed_at, committed_at, created_at
FROM run.cache_entries
WHERE tenant_id = $1 AND id = $2`
	return scanCacheEntry(s.pool.QueryRow(ctx, q, tenantID, cacheID))
}

func (s *PostgresStore) CommitCache(ctx context.Context, tenantID, cacheID, uploadID, archiveSHA256 string, totalBytes int64) (CacheEntry, error) {
	now := time.Now().UTC()
	const q = `
UPDATE run.cache_entries
SET status = 'COMMITTED', archive_sha256 = $4, total_bytes = $5,
    committed_at = $6, last_accessed_at = $6
WHERE tenant_id = $1 AND id = $2 AND upload_id = $3`
	tag, err := s.pool.Exec(ctx, q, tenantID, cacheID, uploadID, archiveSHA256, totalBytes, now)
	if err != nil {
		return CacheEntry{}, fmt.Errorf("commit cache: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return CacheEntry{}, fmt.Errorf("%w: cache %s", ErrNotFound, cacheID)
	}
	return s.GetCacheEntry(ctx, tenantID, cacheID)
}

func (s *PostgresStore) EvictCacheLRU(ctx context.Context, tenantID, repoID string, quotaBytes int64) ([]CacheEntry, error) {
	if quotaBytes <= 0 {
		return nil, nil
	}
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, primary_key, version,
       archive_format, status, upload_id, s3_key, archive_sha256, total_bytes,
       last_accessed_at, committed_at, created_at
FROM run.cache_entries
WHERE tenant_id = $1 AND repo_id = $2 AND status = 'COMMITTED'
ORDER BY last_accessed_at ASC, id ASC`
	rows, err := s.pool.Query(ctx, q, tenantID, repoID)
	if err != nil {
		return nil, fmt.Errorf("query cache lru: %w", err)
	}
	defer rows.Close()

	var entries []CacheEntry
	var total int64
	for rows.Next() {
		c, err := scanCacheEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, c)
		total += c.TotalBytes
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if total <= quotaBytes {
		return nil, nil
	}

	target := (quotaBytes * 90) / 100
	var evicted []CacheEntry
	for _, e := range entries {
		if total <= target {
			break
		}
		if _, err := s.pool.Exec(ctx, `DELETE FROM run.cache_entries WHERE tenant_id = $1 AND id = $2`, e.TenantID, e.ID); err != nil {
			return evicted, fmt.Errorf("evict cache %s: %w", e.ID, err)
		}
		total -= e.TotalBytes
		evicted = append(evicted, e)
	}
	return evicted, nil
}

func (s *PostgresStore) FindPresentCASBlobs(ctx context.Context, tenantID, repoID string, refScopes, digests []string) ([]CASBlob, error) {
	if len(refScopes) == 0 || len(digests) == 0 {
		return nil, nil
	}
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, digest, size_bytes,
       status, s3_key, last_accessed_at, committed_at, created_at
FROM run.cas_blobs
WHERE tenant_id = $1 AND repo_id = $2
  AND ref_scope = ANY($3)
  AND digest = ANY($4)
  AND status = 'COMMITTED'`
	rows, err := s.pool.Query(ctx, q, tenantID, repoID, refScopes, digests)
	if err != nil {
		return nil, fmt.Errorf("find present cas blobs: %w", err)
	}
	defer rows.Close()

	out := make([]CASBlob, 0, len(digests))
	for rows.Next() {
		b, err := scanCASBlob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PostgresStore) LookupCASBlob(ctx context.Context, tenantID, repoID string, refScopes []string, digest string, excludeUntrusted bool) (CASBlob, bool, error) {
	if len(refScopes) == 0 {
		return CASBlob{}, false, nil
	}
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, digest, size_bytes,
       status, s3_key, last_accessed_at, committed_at, created_at
FROM run.cas_blobs
WHERE tenant_id = $1 AND repo_id = $2
  AND ref_scope = ANY($3)
  AND digest = $4
  AND status = 'COMMITTED'`
	rows, err := s.pool.Query(ctx, q, tenantID, repoID, refScopes, digest)
	if err != nil {
		return CASBlob{}, false, fmt.Errorf("lookup cas blob: %w", err)
	}
	defer rows.Close()

	scopeRank := make(map[string]int, len(refScopes))
	for i, sc := range refScopes {
		scopeRank[sc] = i
	}
	var best CASBlob
	bestRank := len(refScopes)
	for rows.Next() {
		b, err := scanCASBlob(rows)
		if err != nil {
			return CASBlob{}, false, err
		}
		if excludeUntrusted && (IsUntrustedPool(b.RunnerPool) || IsPRRefScope(b.RefScope)) {
			continue
		}
		if r, ok := scopeRank[b.RefScope]; ok && r < bestRank {
			best = b
			bestRank = r
		}
	}
	if err := rows.Err(); err != nil {
		return CASBlob{}, false, err
	}
	if bestRank == len(refScopes) {
		return CASBlob{}, false, nil
	}
	return best, true, nil
}

func (s *PostgresStore) TouchCASBlobAccessed(ctx context.Context, tenantID, blobID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE run.cas_blobs SET last_accessed_at = $3 WHERE tenant_id = $1 AND id = $2`, tenantID, blobID, at)
	return err
}

func (s *PostgresStore) ReserveCASBlob(ctx context.Context, blob CASBlob) (CASBlob, bool, error) {
	const insertQ = `
INSERT INTO run.cas_blobs (
	tenant_id, id, repo_id, ref_scope, runner_pool, digest, size_bytes,
	status, s3_key, last_accessed_at, created_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
ON CONFLICT (tenant_id, repo_id, ref_scope, digest) DO NOTHING`
	tag, err := s.pool.Exec(ctx, insertQ,
		blob.TenantID, blob.ID, blob.RepoID, blob.RefScope, blob.RunnerPool, blob.Digest,
		blob.SizeBytes, string(blob.Status), blob.S3Key, blob.LastAccessedAt, blob.CreatedAt,
	)
	if err != nil {
		return CASBlob{}, false, fmt.Errorf("reserve cas blob: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return blob, false, nil
	}

	const selectQ = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, digest, size_bytes,
       status, s3_key, last_accessed_at, committed_at, created_at
FROM run.cas_blobs
WHERE tenant_id = $1 AND repo_id = $2 AND ref_scope = $3 AND digest = $4`
	existing, err := scanCASBlob(s.pool.QueryRow(ctx, selectQ, blob.TenantID, blob.RepoID, blob.RefScope, blob.Digest))
	if err != nil {
		return CASBlob{}, false, fmt.Errorf("fetch existing cas blob: %w", err)
	}
	return existing, existing.Status == CacheStatusCommitted, nil
}

func (s *PostgresStore) CommitCASBlob(ctx context.Context, tenantID, repoID, refScope, digest string, sizeBytes int64) (CASBlob, error) {
	now := time.Now().UTC()
	const q = `
UPDATE run.cas_blobs
SET status = 'COMMITTED', size_bytes = $5, committed_at = COALESCE(committed_at, $6), last_accessed_at = $6
WHERE tenant_id = $1 AND repo_id = $2 AND ref_scope = $3 AND digest = $4
RETURNING tenant_id, id, repo_id, ref_scope, runner_pool, digest, size_bytes,
          status, s3_key, last_accessed_at, committed_at, created_at`
	b, err := scanCASBlob(s.pool.QueryRow(ctx, q, tenantID, repoID, refScope, digest, sizeBytes, now))
	if errors.Is(err, ErrNotFound) {
		return CASBlob{}, fmt.Errorf("%w: cas blob %s", ErrNotFound, digest)
	}
	if err != nil {
		return CASBlob{}, fmt.Errorf("commit cas blob: %w", err)
	}
	return b, nil
}

func (s *PostgresStore) EvictCASBlobsLRU(ctx context.Context, tenantID, repoID string, quotaBytes int64) ([]CASBlob, error) {
	if quotaBytes <= 0 {
		return nil, nil
	}
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, digest, size_bytes,
       status, s3_key, last_accessed_at, committed_at, created_at
FROM run.cas_blobs
WHERE tenant_id = $1 AND repo_id = $2 AND status = 'COMMITTED'
ORDER BY last_accessed_at ASC, id ASC`
	rows, err := s.pool.Query(ctx, q, tenantID, repoID)
	if err != nil {
		return nil, fmt.Errorf("query cas blob lru: %w", err)
	}
	defer rows.Close()

	var entries []CASBlob
	var total int64
	for rows.Next() {
		b, err := scanCASBlob(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, b)
		total += b.SizeBytes
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if total <= quotaBytes {
		return nil, nil
	}

	target := (quotaBytes * 90) / 100
	var evicted []CASBlob
	evictIDs := make([]string, 0)
	for _, b := range entries {
		if total <= target {
			break
		}
		total -= b.SizeBytes
		evicted = append(evicted, b)
		evictIDs = append(evictIDs, b.ID)
	}
	if len(evictIDs) == 0 {
		return nil, nil
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM run.cas_blobs WHERE tenant_id = $1 AND id = ANY($2)`, tenantID, evictIDs); err != nil {
		return nil, fmt.Errorf("evict cas blobs: %w", err)
	}
	return evicted, nil
}

func (s *PostgresStore) LookupCASActionResult(ctx context.Context, tenantID, repoID string, refScopes []string, actionDigest string, excludeUntrusted bool) (CASActionResult, bool, error) {
	if len(refScopes) == 0 {
		return CASActionResult{}, false, nil
	}
	const q = `
SELECT tenant_id, id, repo_id, ref_scope, runner_pool, action_digest,
       command_digest, input_root_digest, platform_hash, output_files_json,
       stdout_digest, stderr_digest, exit_code, last_accessed_at, created_at, updated_at
FROM run.cas_action_results
WHERE tenant_id = $1 AND repo_id = $2
  AND ref_scope = ANY($3)
  AND action_digest = $4`
	rows, err := s.pool.Query(ctx, q, tenantID, repoID, refScopes, actionDigest)
	if err != nil {
		return CASActionResult{}, false, fmt.Errorf("lookup cas action result: %w", err)
	}
	defer rows.Close()

	scopeRank := make(map[string]int, len(refScopes))
	for i, sc := range refScopes {
		scopeRank[sc] = i
	}
	var best CASActionResult
	bestRank := len(refScopes)
	for rows.Next() {
		res, err := scanCASActionResult(rows)
		if err != nil {
			return CASActionResult{}, false, err
		}
		if excludeUntrusted && (IsUntrustedPool(res.RunnerPool) || IsPRRefScope(res.RefScope)) {
			continue
		}
		if r, ok := scopeRank[res.RefScope]; ok && r < bestRank {
			best = res
			bestRank = r
		}
	}
	if err := rows.Err(); err != nil {
		return CASActionResult{}, false, err
	}
	if bestRank == len(refScopes) {
		return CASActionResult{}, false, nil
	}
	return best, true, nil
}

func (s *PostgresStore) TouchCASActionAccessed(ctx context.Context, tenantID, actionID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE run.cas_action_results SET last_accessed_at = $3 WHERE tenant_id = $1 AND id = $2`, tenantID, actionID, at)
	return err
}

func (s *PostgresStore) PutCASActionResult(ctx context.Context, result CASActionResult) (CASActionResult, error) {
	filesJSON, err := json.Marshal(result.OutputFiles)
	if err != nil {
		return CASActionResult{}, fmt.Errorf("marshal output_files: %w", err)
	}
	if len(result.OutputFiles) == 0 {
		filesJSON = []byte("[]")
	}
	const q = `
INSERT INTO run.cas_action_results (
	tenant_id, id, repo_id, ref_scope, runner_pool, action_digest,
	command_digest, input_root_digest, platform_hash, output_files_json,
	stdout_digest, stderr_digest, exit_code, last_accessed_at, created_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
ON CONFLICT (tenant_id, repo_id, ref_scope, action_digest) DO UPDATE
SET runner_pool = EXCLUDED.runner_pool,
    command_digest = EXCLUDED.command_digest,
    input_root_digest = EXCLUDED.input_root_digest,
    platform_hash = EXCLUDED.platform_hash,
    output_files_json = EXCLUDED.output_files_json,
    stdout_digest = EXCLUDED.stdout_digest,
    stderr_digest = EXCLUDED.stderr_digest,
    exit_code = EXCLUDED.exit_code,
    last_accessed_at = EXCLUDED.last_accessed_at,
    updated_at = EXCLUDED.updated_at
RETURNING tenant_id, id, repo_id, ref_scope, runner_pool, action_digest,
          command_digest, input_root_digest, platform_hash, output_files_json,
          stdout_digest, stderr_digest, exit_code, last_accessed_at, created_at, updated_at`
	stored, err := scanCASActionResult(s.pool.QueryRow(ctx, q,
		result.TenantID, result.ID, result.RepoID, result.RefScope, result.RunnerPool, result.ActionDigest,
		result.CommandDigest, result.InputRootDigest, result.PlatformHash, filesJSON,
		result.StdoutDigest, result.StderrDigest, result.ExitCode, result.LastAccessedAt, result.CreatedAt, result.UpdatedAt,
	))
	if err != nil {
		return CASActionResult{}, fmt.Errorf("upsert cas action result: %w", err)
	}
	return stored, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanJob(row rowScanner, idHint string) (WorkflowJob, error) {
	var j WorkflowJob
	var labelsRaw, needsRaw, matrixRaw, specRaw []byte
	var status, conc string
	err := row.Scan(
		&j.TenantID, &j.ID, &j.RunID, &j.RepoID, &j.JobKey, &j.Name, &j.RunnerPool,
		&labelsRaw, &needsRaw, &matrixRaw, &specRaw, &status, &conc, &j.Attempt, &j.LogObjectKey,
		&j.CreatedAt, &j.StartedAt, &j.CompletedAt, &j.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkflowJob{}, fmt.Errorf("%w: job %s", ErrNotFound, idHint)
	}
	if err != nil {
		return WorkflowJob{}, fmt.Errorf("scan workflow_job: %w", err)
	}
	j.Status = JobStatus(status)
	j.Conclusion = Conclusion(conc)
	_ = json.Unmarshal(labelsRaw, &j.Labels)
	_ = json.Unmarshal(needsRaw, &j.Needs)
	_ = json.Unmarshal(matrixRaw, &j.Matrix)
	if len(specRaw) > 0 {
		var spec workflow.JobIR
		if err := json.Unmarshal(specRaw, &spec); err == nil {
			j.Spec = &spec
		}
	}
	return j, nil
}

func scanArtifact(row rowScanner, idHint string) (Artifact, error) {
	var a Artifact
	var status string
	var manifestRaw []byte
	err := row.Scan(
		&a.TenantID, &a.ID, &a.RepoID, &a.RunID, &a.JobID, &a.Name, &a.ArchiveFormat, &status,
		&a.UploadID, &a.S3Key, &a.ArchiveSHA256, &a.TotalBytes, &a.UncompressedBytes,
		&a.FileCount, &manifestRaw, &a.ExpiresAt, &a.CreatedAt, &a.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Artifact{}, fmt.Errorf("%w: artifact %s", ErrNotFound, idHint)
	}
	if err != nil {
		return Artifact{}, fmt.Errorf("scan artifact: %w", err)
	}
	a.Status = ArtifactStatus(status)
	_ = json.Unmarshal(manifestRaw, &a.Manifest)
	return a, nil
}

func scanCacheEntry(row rowScanner) (CacheEntry, error) {
	var c CacheEntry
	var status string
	err := row.Scan(
		&c.TenantID, &c.ID, &c.RepoID, &c.RefScope, &c.RunnerPool, &c.PrimaryKey, &c.Version,
		&c.ArchiveFormat, &status, &c.UploadID, &c.S3Key, &c.ArchiveSHA256, &c.TotalBytes,
		&c.LastAccessedAt, &c.CommittedAt, &c.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return CacheEntry{}, ErrNotFound
	}
	if err != nil {
		return CacheEntry{}, fmt.Errorf("scan cache_entry: %w", err)
	}
	c.Status = CacheStatus(status)
	return c, nil
}

func scanCASBlob(row rowScanner) (CASBlob, error) {
	var b CASBlob
	var status string
	err := row.Scan(
		&b.TenantID, &b.ID, &b.RepoID, &b.RefScope, &b.RunnerPool, &b.Digest, &b.SizeBytes,
		&status, &b.S3Key, &b.LastAccessedAt, &b.CommittedAt, &b.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return CASBlob{}, ErrNotFound
	}
	if err != nil {
		return CASBlob{}, fmt.Errorf("scan cas_blob: %w", err)
	}
	b.Status = CacheStatus(status)
	return b, nil
}

func scanCASActionResult(row rowScanner) (CASActionResult, error) {
	var r CASActionResult
	var filesRaw []byte
	err := row.Scan(
		&r.TenantID, &r.ID, &r.RepoID, &r.RefScope, &r.RunnerPool, &r.ActionDigest,
		&r.CommandDigest, &r.InputRootDigest, &r.PlatformHash, &filesRaw,
		&r.StdoutDigest, &r.StderrDigest, &r.ExitCode, &r.LastAccessedAt, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return CASActionResult{}, ErrNotFound
	}
	if err != nil {
		return CASActionResult{}, fmt.Errorf("scan cas_action_result: %w", err)
	}
	_ = json.Unmarshal(filesRaw, &r.OutputFiles)
	return r, nil
}

func (s *PostgresStore) UpsertSecret(ctx context.Context, secret StoredSecret) (SecretMetadata, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO run.secrets (tenant_id, id, scope, scope_id, name, ciphertext, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (tenant_id, scope, scope_id, name) DO UPDATE
		SET ciphertext = EXCLUDED.ciphertext,
		    updated_at = EXCLUDED.updated_at
		RETURNING tenant_id, id, scope, scope_id, name, created_at, updated_at
	`, secret.TenantID, secret.ID, string(secret.Scope), secret.ScopeID, secret.Name, secret.Ciphertext, secret.CreatedAt, secret.UpdatedAt)
	return scanSecretMetadata(row)
}

func (s *PostgresStore) ListSecrets(ctx context.Context, tenantID string, scope SecretScope, scopeID string) ([]SecretMetadata, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, scope, scope_id, name, created_at, updated_at
		FROM run.secrets
		WHERE tenant_id = $1 AND scope = $2 AND scope_id = $3
		ORDER BY updated_at DESC, name ASC
	`, tenantID, string(scope), scopeID)
	if err != nil {
		return nil, fmt.Errorf("list secrets: %w", err)
	}
	defer rows.Close()

	var out []SecretMetadata
	for rows.Next() {
		meta, scanErr := scanSecretMetadata(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, meta)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate secrets: %w", err)
	}
	return out, nil
}

func (s *PostgresStore) GetSecret(ctx context.Context, tenantID string, scope SecretScope, scopeID, name string) (StoredSecret, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, scope, scope_id, name, ciphertext, created_at, updated_at
		FROM run.secrets
		WHERE tenant_id = $1 AND scope = $2 AND scope_id = $3 AND name = $4
	`, tenantID, string(scope), scopeID, name)
	var out StoredSecret
	var rawScope string
	err := row.Scan(
		&out.TenantID, &out.ID, &rawScope, &out.ScopeID, &out.Name,
		&out.Ciphertext, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return StoredSecret{}, ErrNotFound
	}
	if err != nil {
		return StoredSecret{}, fmt.Errorf("scan stored secret: %w", err)
	}
	out.Scope = SecretScope(rawScope)
	return out, nil
}

func (s *PostgresStore) DeleteSecret(ctx context.Context, tenantID string, scope SecretScope, scopeID, name string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM run.secrets
		WHERE tenant_id = $1 AND scope = $2 AND scope_id = $3 AND name = $4
	`, tenantID, string(scope), scopeID, name)
	if err != nil {
		return fmt.Errorf("delete secret: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func scanSecretMetadata(row rowScanner) (SecretMetadata, error) {
	var m SecretMetadata
	var rawScope string
	err := row.Scan(&m.TenantID, &m.ID, &rawScope, &m.ScopeID, &m.Name, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SecretMetadata{}, ErrNotFound
	}
	if err != nil {
		return SecretMetadata{}, fmt.Errorf("scan secret metadata: %w", err)
	}
	m.Scope = SecretScope(rawScope)
	return m, nil
}
