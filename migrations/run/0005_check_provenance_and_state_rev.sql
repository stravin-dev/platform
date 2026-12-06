-- Geo-Ready PostgreSQL schema extension for stravin-run (ADR-0007 / platform#434):
-- Adds workflow provenance, check_binding_digest, fork trusted-check approval metadata,
-- indexed commit-check lookup, and atomic monotonic checks_state_rev per commit.
-- Guardrails: unbounded TEXT / TIMESTAMPTZ, composite (tenant_id, ...) PKs, leading tenant_id on all indexes.

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS workflow_source TEXT NOT NULL DEFAULT '';

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS workflow_source_oid TEXT NOT NULL DEFAULT '';

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS app_id TEXT NOT NULL DEFAULT 'stravin-run';

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS policy_version TEXT NOT NULL DEFAULT 'v1';

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS is_fork_pr BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS approved_by TEXT NOT NULL DEFAULT '';

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ;

ALTER TABLE run.verdicts
    ADD COLUMN IF NOT EXISTS workflow_path TEXT NOT NULL DEFAULT '';

ALTER TABLE run.verdicts
    ADD COLUMN IF NOT EXISTS workflow_source TEXT NOT NULL DEFAULT '';

ALTER TABLE run.verdicts
    ADD COLUMN IF NOT EXISTS workflow_source_oid TEXT NOT NULL DEFAULT '';

ALTER TABLE run.verdicts
    ADD COLUMN IF NOT EXISTS runner_pool_class TEXT NOT NULL DEFAULT '';

ALTER TABLE run.verdicts
    ADD COLUMN IF NOT EXISTS check_binding_digest TEXT NOT NULL DEFAULT '';

ALTER TABLE run.verdicts
    ADD COLUMN IF NOT EXISTS trigger_event TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_verdicts_tenant_tree_binding_reuse
    ON run.verdicts (
        tenant_id,
        repo_id,
        tree_oid,
        check_name,
        app_id,
        runner_pool,
        check_binding_digest,
        workflow_source_oid,
        created_at DESC
    );

CREATE INDEX IF NOT EXISTS idx_verdicts_tenant_repo_commit_check_created
    ON run.verdicts (
        tenant_id,
        repo_id,
        commit_oid,
        check_name,
        check_binding_digest,
        created_at DESC,
        id DESC
    );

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
