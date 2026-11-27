-- Geo-Ready PostgreSQL schema extension for stravin-auth Wave 4:
-- Enterprise SSO providers, single-use OIDC/PKCE auth states, external identity bindings,
-- per-tenant SCIM 2.0 bearer tokens, and directory groups with RBAC role mappings.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE TABLE IF NOT EXISTS auth.sso_providers (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    protocol TEXT NOT NULL,
    display_name TEXT NOT NULL,
    issuer_url TEXT NOT NULL DEFAULT '',
    client_id TEXT NOT NULL DEFAULT '',
    client_secret TEXT NOT NULL DEFAULT '',
    redirect_uri TEXT NOT NULL DEFAULT '',
    scopes TEXT[] NOT NULL DEFAULT '{}',
    hosted_domain TEXT NOT NULL DEFAULT '',
    workos_connection_id TEXT NOT NULL DEFAULT '',
    workos_organization_id TEXT NOT NULL DEFAULT '',
    workos_api_base_url TEXT NOT NULL DEFAULT '',
    workos_webhook_secret TEXT NOT NULL DEFAULT '',
    auto_provision BOOLEAN NOT NULL DEFAULT TRUE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_sso_providers_tenant_protocol
    ON auth.sso_providers (tenant_id, protocol);

CREATE TABLE IF NOT EXISTS auth.sso_auth_states (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    provider_id TEXT NOT NULL,
    state TEXT NOT NULL,
    nonce TEXT NOT NULL,
    pkce_verifier TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_sso_auth_states_tenant_state
    ON auth.sso_auth_states (tenant_id, state);

CREATE TABLE IF NOT EXISTS auth.external_identities (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    idp_id TEXT NOT NULL,
    external_sub TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    email TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_external_identities_tenant_idp_sub
    ON auth.external_identities (tenant_id, idp_id, external_sub);

CREATE INDEX IF NOT EXISTS idx_external_identities_tenant_principal
    ON auth.external_identities (tenant_id, principal_id);

CREATE TABLE IF NOT EXISTS auth.scim_tokens (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    idp_id TEXT NOT NULL,
    name TEXT NOT NULL,
    token_prefix TEXT NOT NULL,
    token_hash TEXT NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_scim_tokens_tenant_hash
    ON auth.scim_tokens (tenant_id, token_hash);

CREATE TABLE IF NOT EXISTS auth.directory_groups (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    idp_id TEXT NOT NULL,
    external_group_id TEXT NOT NULL,
    display_name TEXT NOT NULL,
    mapped_repo_id TEXT NOT NULL DEFAULT '*',
    mapped_role TEXT NOT NULL DEFAULT '',
    member_principal_ids TEXT[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_directory_groups_tenant_idp_ext
    ON auth.directory_groups (tenant_id, idp_id, external_group_id);
