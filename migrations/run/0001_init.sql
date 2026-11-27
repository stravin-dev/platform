-- Geo-Ready PostgreSQL schema for stravin-run.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE SCHEMA IF NOT EXISTS run;

CREATE TABLE IF NOT EXISTS run.workflow_runs (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    workflow_path TEXT NOT NULL,
    workflow_name TEXT NOT NULL,
    trigger_event TEXT NOT NULL,
    ref_name TEXT NOT NULL,
    commit_oid TEXT NOT NULL,
    tree_oid TEXT NOT NULL,
    status TEXT NOT NULL,
    conclusion TEXT NOT NULL DEFAULT '',
    temporal_workflow_id TEXT NOT NULL DEFAULT '',
    temporal_run_id TEXT NOT NULL DEFAULT '',
    actor_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_workflow_runs_tenant_repo_created
    ON run.workflow_runs (tenant_id, repo_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_workflow_runs_tenant_repo_commit
    ON run.workflow_runs (tenant_id, repo_id, commit_oid);

CREATE INDEX IF NOT EXISTS idx_workflow_runs_tenant_status
    ON run.workflow_runs (tenant_id, status);

CREATE TABLE IF NOT EXISTS run.workflow_jobs (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    job_key TEXT NOT NULL,
    name TEXT NOT NULL,
    runner_pool TEXT NOT NULL,
    labels_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    needs_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    matrix_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL,
    conclusion TEXT NOT NULL DEFAULT '',
    attempt INTEGER NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, run_id)
        REFERENCES run.workflow_runs (tenant_id, id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_workflow_jobs_tenant_run
    ON run.workflow_jobs (tenant_id, run_id);

CREATE INDEX IF NOT EXISTS idx_workflow_jobs_tenant_pool_status
    ON run.workflow_jobs (tenant_id, runner_pool, status);

CREATE TABLE IF NOT EXISTS run.runner_leases (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    job_id TEXT NOT NULL,
    attempt_id TEXT NOT NULL,
    runner_pool TEXT NOT NULL,
    runner_instance_id TEXT NOT NULL,
    token_jti TEXT NOT NULL,
    state TEXT NOT NULL,
    heartbeat_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, job_id)
        REFERENCES run.workflow_jobs (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_runner_leases_tenant_job_attempt
    ON run.runner_leases (tenant_id, job_id, attempt_id);

CREATE INDEX IF NOT EXISTS idx_runner_leases_tenant_expires
    ON run.runner_leases (tenant_id, state, expires_at);

CREATE TABLE IF NOT EXISTS run.artifacts (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    job_id TEXT NOT NULL,
    name TEXT NOT NULL,
    archive_format TEXT NOT NULL DEFAULT 'tar.zst',
    status TEXT NOT NULL,
    upload_id TEXT NOT NULL DEFAULT '',
    s3_key TEXT NOT NULL,
    archive_sha256 TEXT NOT NULL DEFAULT '',
    total_bytes BIGINT NOT NULL DEFAULT 0,
    uncompressed_bytes BIGINT NOT NULL DEFAULT 0,
    file_count INTEGER NOT NULL DEFAULT 0,
    manifest_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, run_id)
        REFERENCES run.workflow_runs (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_artifacts_tenant_run_name
    ON run.artifacts (tenant_id, repo_id, run_id, name);

CREATE INDEX IF NOT EXISTS idx_artifacts_tenant_expires
    ON run.artifacts (tenant_id, expires_at);

CREATE TABLE IF NOT EXISTS run.cache_entries (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    ref_scope TEXT NOT NULL,
    runner_pool TEXT NOT NULL,
    primary_key TEXT NOT NULL,
    version TEXT NOT NULL,
    archive_format TEXT NOT NULL DEFAULT 'tar.zst',
    status TEXT NOT NULL,
    upload_id TEXT NOT NULL DEFAULT '',
    s3_key TEXT NOT NULL,
    archive_sha256 TEXT NOT NULL DEFAULT '',
    total_bytes BIGINT NOT NULL DEFAULT 0,
    last_accessed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    committed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_cache_entries_tenant_scope_key
    ON run.cache_entries (tenant_id, repo_id, ref_scope, version, primary_key);

CREATE INDEX IF NOT EXISTS idx_cache_entries_tenant_repo_lru
    ON run.cache_entries (tenant_id, repo_id, last_accessed_at);

CREATE TABLE IF NOT EXISTS run.verdicts (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    batch_run_id TEXT NOT NULL DEFAULT '',
    queue_entry_id TEXT NOT NULL DEFAULT '',
    commit_oid TEXT NOT NULL,
    tree_oid TEXT NOT NULL,
    check_name TEXT NOT NULL,
    app_id TEXT NOT NULL,
    runner_pool TEXT NOT NULL,
    policy_version TEXT NOT NULL,
    conclusion TEXT NOT NULL,
    reused_from_tree_oid BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_verdicts_tenant_tree_reuse
    ON run.verdicts (tenant_id, repo_id, tree_oid, check_name, app_id, runner_pool, policy_version);

CREATE INDEX IF NOT EXISTS idx_verdicts_tenant_commit
    ON run.verdicts (tenant_id, repo_id, commit_oid);
