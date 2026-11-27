-- Additive Geo-Ready PostgreSQL columns for stravin-gate wave 3 features.
-- Guardrails: idempotent ALTER TABLE ADD COLUMN IF NOT EXISTS; no SERIAL, no advisory locks.

ALTER TABLE gate.branch_policies
    ADD COLUMN IF NOT EXISTS require_linear_history BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE gate.branch_policies
    ADD COLUMN IF NOT EXISTS max_infra_retries INTEGER NOT NULL DEFAULT 2;

ALTER TABLE gate.merge_queue_entries
    ADD COLUMN IF NOT EXISTS priority TEXT NOT NULL DEFAULT 'normal';

ALTER TABLE gate.merge_queue_entries
    ADD COLUMN IF NOT EXISTS tree_oid TEXT NOT NULL DEFAULT '';

ALTER TABLE gate.merge_queue_entries
    ADD COLUMN IF NOT EXISTS stack_items_json JSONB NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE gate.gate_verdicts
    ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'stravin-run';
