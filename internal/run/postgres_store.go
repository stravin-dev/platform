package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"stravin.dev/platform/pkg/workflow"
)

// PostgresStore implements Store against Geo-Ready PostgreSQL (migrations/run/0001_init.sql).
// Every query leads with tenant_id and avoids Postgres-only extensions or advisory locks.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore creates a Geo-Ready PostgresStore backed by pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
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
ALTER TABLE run.workflow_runs ADD COLUMN IF NOT EXISTS actor_name TEXT NOT NULL DEFAULT '';`
	_, err := s.pool.Exec(ctx, ddl)
	if err != nil {
		return fmt.Errorf("ensure run schema: %w", err)
	}
	return nil
}

func (s *PostgresStore) CreateRun(ctx context.Context, r WorkflowRun) (WorkflowRun, error) {
	const q = `
INSERT INTO run.workflow_runs (
	tenant_id, id, repo_id, core_tenant_id, core_repo_id, workflow_path, workflow_name, trigger_event,
	ref_name, commit_oid, tree_oid, status, conclusion,
	temporal_workflow_id, temporal_run_id, actor_id,
	run_number, commit_title, actor_name,
	created_at, started_at, completed_at, updated_at
) VALUES (
	$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,
	CASE WHEN $17 > 0 THEN $17 ELSE (SELECT COALESCE(MAX(run_number), 0) + 1 FROM run.workflow_runs WHERE tenant_id = $1 AND repo_id = $3) END,
	$18,$19,$20,$21,$22,$23
) RETURNING run_number`
	err := s.pool.QueryRow(ctx, q,
		r.TenantID, r.ID, r.RepoID, r.CoreTenantID, r.CoreRepoID, r.WorkflowPath, r.WorkflowName, r.TriggerEvent,
		r.RefName, r.CommitOID, r.TreeOID, string(r.Status), string(r.Conclusion),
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
SELECT tenant_id, id, repo_id, core_tenant_id, core_repo_id, workflow_path, workflow_name, trigger_event,
       ref_name, commit_oid, tree_oid, status, conclusion,
       temporal_workflow_id, temporal_run_id, actor_id,
       run_number, commit_title, actor_name,
       created_at, started_at, completed_at, updated_at
FROM run.workflow_runs
WHERE tenant_id = $1 AND id = $2`
	var r WorkflowRun
	var status, conclusion string
	err := s.pool.QueryRow(ctx, q, tenantID, runID).Scan(
		&r.TenantID, &r.ID, &r.RepoID, &r.CoreTenantID, &r.CoreRepoID, &r.WorkflowPath, &r.WorkflowName, &r.TriggerEvent,
		&r.RefName, &r.CommitOID, &r.TreeOID, &status, &conclusion,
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
SELECT tenant_id, id, repo_id, core_tenant_id, core_repo_id, workflow_path, workflow_name, trigger_event,
       ref_name, commit_oid, tree_oid, status, conclusion,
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
		var status, conclusion string
		if err := rows.Scan(
			&r.TenantID, &r.ID, &r.RepoID, &r.CoreTenantID, &r.CoreRepoID, &r.WorkflowPath, &r.WorkflowName, &r.TriggerEvent,
			&r.RefName, &r.CommitOID, &r.TreeOID, &status, &conclusion,
			&r.TemporalWorkflowID, &r.TemporalRunID, &r.ActorID,
			&r.RunNumber, &r.CommitTitle, &r.ActorName,
			&r.CreatedAt, &r.StartedAt, &r.CompletedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan workflow_run: %w", err)
		}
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
	const q = `
INSERT INTO run.verdicts (
	tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
	commit_oid, tree_oid, check_name, app_id, runner_pool, policy_version,
	conclusion, reused_from_tree_oid, created_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`
	_, err := s.pool.Exec(ctx, q,
		v.TenantID, v.ID, v.RepoID, v.RunID, v.BatchRunID, v.QueueEntryID,
		v.CommitOID, v.TreeOID, v.CheckName, v.AppID, v.RunnerPool, v.PolicyVersion,
		string(v.Conclusion), v.ReusedFromTreeOID, v.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert verdict: %w", err)
	}
	return nil
}

func (s *PostgresStore) FindReusableVerdict(ctx context.Context, key TreeOIDReuseKey) (CheckVerdict, bool, error) {
	const q = `
SELECT tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
       commit_oid, tree_oid, check_name, app_id, runner_pool, policy_version,
       conclusion, reused_from_tree_oid, created_at
FROM run.verdicts
WHERE tenant_id = $1 AND repo_id = $2 AND tree_oid = $3
  AND check_name = $4 AND app_id = $5 AND runner_pool = $6 AND policy_version = $7
  AND conclusion = 'SUCCESS'
ORDER BY created_at DESC
LIMIT 1`
	var v CheckVerdict
	var conc string
	err := s.pool.QueryRow(ctx, q,
		key.TenantID, key.RepoID, key.TreeOID, key.CheckName, key.AppID, key.RunnerPool, key.PolicyVersion,
	).Scan(
		&v.TenantID, &v.ID, &v.RepoID, &v.RunID, &v.BatchRunID, &v.QueueEntryID,
		&v.CommitOID, &v.TreeOID, &v.CheckName, &v.AppID, &v.RunnerPool, &v.PolicyVersion,
		&conc, &v.ReusedFromTreeOID, &v.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return CheckVerdict{}, false, nil
	}
	if err != nil {
		return CheckVerdict{}, false, fmt.Errorf("find reusable verdict: %w", err)
	}
	v.Conclusion = Conclusion(conc)
	return v, true, nil
}

func (s *PostgresStore) ListVerdictsByRun(ctx context.Context, tenantID, runID string) ([]CheckVerdict, error) {
	const q = `
SELECT tenant_id, id, repo_id, run_id, batch_run_id, queue_entry_id,
       commit_oid, tree_oid, check_name, app_id, runner_pool, policy_version,
       conclusion, reused_from_tree_oid, created_at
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
		var v CheckVerdict
		var conc string
		if err := rows.Scan(
			&v.TenantID, &v.ID, &v.RepoID, &v.RunID, &v.BatchRunID, &v.QueueEntryID,
			&v.CommitOID, &v.TreeOID, &v.CheckName, &v.AppID, &v.RunnerPool, &v.PolicyVersion,
			&conc, &v.ReusedFromTreeOID, &v.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan verdict: %w", err)
		}
		v.Conclusion = Conclusion(conc)
		out = append(out, v)
	}
	return out, rows.Err()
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
