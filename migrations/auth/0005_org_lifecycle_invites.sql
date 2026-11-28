-- Geo-Ready PostgreSQL schema extension for stravin-auth Wave 6:
-- Personal-org flag on auth.organizations and email-verified auth.org_invitations table.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), TIMESTAMPTZ, no Postgres-only locks or LISTEN/NOTIFY.

ALTER TABLE auth.organizations
    ADD COLUMN IF NOT EXISTS is_personal BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE IF NOT EXISTS auth.org_invitations (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    org_id TEXT NOT NULL,
    email TEXT NOT NULL,
    role TEXT NOT NULL,
    token_hash TEXT NOT NULL,
    invited_by TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    accepted_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, org_id)
        REFERENCES auth.organizations (tenant_id, id)
        ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, invited_by)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_org_invitations_tenant_token_hash
    ON auth.org_invitations (tenant_id, token_hash);

CREATE INDEX IF NOT EXISTS idx_org_invitations_tenant_org_status
    ON auth.org_invitations (tenant_id, org_id, status);

CREATE INDEX IF NOT EXISTS idx_org_invitations_tenant_email
    ON auth.org_invitations (tenant_id, email);
