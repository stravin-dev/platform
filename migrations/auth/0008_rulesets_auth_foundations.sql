-- Geo-Ready PostgreSQL schema extension for stravin-auth (ADR-0007 / platform#429):
-- Persist principal actor_kind (human | agent | app | service) and index GPG key_id
-- for signing-key resolution.
-- Guardrails: leading tenant_id on all secondary indexes, no Postgres-only locks or LISTEN/NOTIFY.

ALTER TABLE auth.principals
    ADD COLUMN IF NOT EXISTS actor_kind TEXT NOT NULL DEFAULT 'human';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_principals_actor_kind'
    ) THEN
        ALTER TABLE auth.principals
            ADD CONSTRAINT chk_principals_actor_kind
            CHECK (actor_kind IN ('human', 'agent', 'app', 'service'));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_gpg_keys_tenant_key_id
    ON auth.gpg_keys (tenant_id, key_id);
