-- Geo-Ready PostgreSQL schema for stravin-gate.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE SCHEMA IF NOT EXISTS gate;

CREATE TABLE IF NOT EXISTS gate.branch_policies (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    branch_pattern TEXT NOT NULL,
    policy_version TEXT NOT NULL,
    require_signed_commits BOOLEAN NOT NULL DEFAULT FALSE,
    required_approvals INTEGER NOT NULL DEFAULT 1,
    required_checks_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_app_ids_json JSONB NOT NULL DEFAULT '["stravin-run"]'::jsonb,
    allow_tree_oid_reuse BOOLEAN NOT NULL DEFAULT TRUE,
    merge_queue_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    default_stack_merge_mode TEXT NOT NULL DEFAULT 'FULL_STACK_ATOMIC',
    max_batch_size INTEGER NOT NULL DEFAULT 5,
    build_timeout_seconds INTEGER NOT NULL DEFAULT 1800,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_branch_policies_tenant_repo_pattern
    ON gate.branch_policies (tenant_id, repo_id, branch_pattern);

CREATE TABLE IF NOT EXISTS gate.speculative_batches (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    target_branch TEXT NOT NULL,
    policy_version TEXT NOT NULL,
    base_commit_oid TEXT NOT NULL,
    speculative_ref TEXT NOT NULL,
    speculative_commit_oid TEXT NOT NULL DEFAULT '',
    speculative_tree_oid TEXT NOT NULL DEFAULT '',
    batch_run_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    temporal_workflow_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_speculative_batches_tenant_repo_target
    ON gate.speculative_batches (tenant_id, repo_id, target_branch, state);

CREATE TABLE IF NOT EXISTS gate.merge_queue_entries (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    target_branch TEXT NOT NULL,
    pull_request_id TEXT NOT NULL,
    stack_id TEXT NOT NULL DEFAULT '',
    stack_merge_mode TEXT NOT NULL DEFAULT 'FULL_STACK_ATOMIC',
    head_commit_oid TEXT NOT NULL,
    speculative_batch_id TEXT,
    policy_version TEXT NOT NULL,
    position INTEGER NOT NULL,
    state TEXT NOT NULL,
    infra_retry_count INTEGER NOT NULL DEFAULT 0,
    eviction_reason TEXT NOT NULL DEFAULT '',
    enqueued_by TEXT NOT NULL,
    enqueued_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, speculative_batch_id)
        REFERENCES gate.speculative_batches (tenant_id, id)
        ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_merge_queue_entries_tenant_repo_target_pos
    ON gate.merge_queue_entries (tenant_id, repo_id, target_branch, position);

CREATE INDEX IF NOT EXISTS idx_merge_queue_entries_tenant_pr
    ON gate.merge_queue_entries (tenant_id, repo_id, pull_request_id);

CREATE TABLE IF NOT EXISTS gate.gate_verdicts (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    queue_entry_id TEXT NOT NULL,
    batch_run_id TEXT NOT NULL,
    commit_oid TEXT NOT NULL,
    tree_oid TEXT NOT NULL,
    policy_version TEXT NOT NULL,
    app_id TEXT NOT NULL,
    runner_pool TEXT NOT NULL,
    check_name TEXT NOT NULL,
    conclusion TEXT NOT NULL,
    reused_from_tree_oid BOOLEAN NOT NULL DEFAULT FALSE,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, queue_entry_id)
        REFERENCES gate.merge_queue_entries (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_gate_verdicts_tenant_binding
    ON gate.gate_verdicts (tenant_id, repo_id, queue_entry_id, commit_oid, tree_oid, policy_version, app_id, check_name);

CREATE INDEX IF NOT EXISTS idx_gate_verdicts_tenant_batch
    ON gate.gate_verdicts (tenant_id, batch_run_id);
