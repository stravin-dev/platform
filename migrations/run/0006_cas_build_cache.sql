-- Geo-Ready PostgreSQL schema for content-addressed (CAS) build cache (stravin-dev/platform#462).
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only extensions or advisory locks.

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
