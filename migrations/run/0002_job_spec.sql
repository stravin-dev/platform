-- Add job spec JSONB and immutable Core storage keys to stravin-run tables.
-- Guardrails: idempotent ALTER TABLE ADD COLUMN IF NOT EXISTS; no SERIAL, no advisory locks.

ALTER TABLE run.workflow_jobs
    ADD COLUMN IF NOT EXISTS spec_json JSONB;

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS core_tenant_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS core_repo_id TEXT NOT NULL DEFAULT '';
