-- Geo-Ready PostgreSQL schema extension for scoped per-rule bypasses (ADR-0007 §3 / platform#441):
-- Adds ruleset-level default_bypass_actors_json and require_bypass_reason to gate.rulesets,
-- and per-rule bypass_policy, bypass_actors_json, and bypass_disallowed_for_author to gate.ruleset_rules.
-- Idempotent (ADD COLUMN IF NOT EXISTS) and Geo-Ready compatible.

ALTER TABLE gate.rulesets
    ADD COLUMN IF NOT EXISTS default_bypass_actors_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS require_bypass_reason BOOLEAN NOT NULL DEFAULT true;

ALTER TABLE gate.ruleset_rules
    ADD COLUMN IF NOT EXISTS bypass_policy TEXT NOT NULL DEFAULT 'inherit',
    ADD COLUMN IF NOT EXISTS bypass_actors_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS bypass_disallowed_for_author BOOLEAN;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'chk_ruleset_rules_bypass_policy'
          AND conrelid = 'gate.ruleset_rules'::regclass
    ) THEN
        ALTER TABLE gate.ruleset_rules
            ADD CONSTRAINT chk_ruleset_rules_bypass_policy
            CHECK (bypass_policy IN ('inherit', 'override', 'none'));
    END IF;
END
$$;
