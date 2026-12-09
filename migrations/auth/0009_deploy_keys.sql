-- Geo-Ready PostgreSQL schema extension for stravin-auth (platform#477, platform#478):
-- Repository-scoped SSH deploy keys and secondary indexes for repo collaborator RBAC listings.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE TABLE IF NOT EXISTS auth.deploy_keys (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    title TEXT NOT NULL,
    algorithm TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    public_key_material TEXT NOT NULL,
    read_only BOOLEAN NOT NULL DEFAULT TRUE,
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_deploy_keys_tenant_repo_fingerprint
    ON auth.deploy_keys (tenant_id, repo_id, fingerprint);

CREATE INDEX IF NOT EXISTS idx_deploy_keys_tenant_repo
    ON auth.deploy_keys (tenant_id, repo_id);

CREATE INDEX IF NOT EXISTS idx_deploy_keys_tenant_fingerprint
    ON auth.deploy_keys (tenant_id, fingerprint);

CREATE INDEX IF NOT EXISTS idx_role_bindings_tenant_repo
    ON auth.role_bindings (tenant_id, repo_id);

CREATE INDEX IF NOT EXISTS idx_team_role_bindings_tenant_target
    ON auth.team_role_bindings (tenant_id, target_type, target_id);
