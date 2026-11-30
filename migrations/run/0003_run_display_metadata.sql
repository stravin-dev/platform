-- Add run display metadata columns (run_number, commit_title, actor_name) to run.workflow_runs.
-- Guardrails: idempotent ALTER TABLE ADD COLUMN IF NOT EXISTS; no SERIAL, no advisory locks.

ALTER TABLE run.workflow_runs
    ADD COLUMN IF NOT EXISTS run_number INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS commit_title TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS actor_name TEXT NOT NULL DEFAULT '';
