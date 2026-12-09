-- Encrypted organization and repository workflow secrets (stravin-dev/platform#469, #474).
-- Geo-Ready: every table and index leads with tenant_id; ciphertext is AES-256-GCM envelope-encrypted at rest.

CREATE TABLE IF NOT EXISTS run.secrets (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    scope TEXT NOT NULL CHECK (scope IN ('org', 'repo')),
    scope_id TEXT NOT NULL,
    name TEXT NOT NULL,
    ciphertext BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_secrets_tenant_scope_name
    ON run.secrets (tenant_id, scope, scope_id, name);

CREATE INDEX IF NOT EXISTS idx_secrets_tenant_scope_updated
    ON run.secrets (tenant_id, scope, scope_id, updated_at DESC, name ASC);
