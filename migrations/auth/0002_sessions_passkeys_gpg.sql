-- Geo-Ready PostgreSQL schema extension for stravin-auth:
-- sessions, WebAuthn passkeys & challenges, and GPG public keys.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE TABLE IF NOT EXISTS auth.sessions (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    token_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_tenant_token_hash
    ON auth.sessions (tenant_id, token_hash);

CREATE INDEX IF NOT EXISTS idx_sessions_tenant_principal
    ON auth.sessions (tenant_id, principal_id);

CREATE TABLE IF NOT EXISTS auth.passkey_credentials (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    credential_id TEXT NOT NULL,
    public_key_cose BYTEA NOT NULL,
    sign_count BIGINT NOT NULL DEFAULT 0,
    name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_passkey_credentials_tenant_cred_id
    ON auth.passkey_credentials (tenant_id, credential_id);

CREATE INDEX IF NOT EXISTS idx_passkey_credentials_tenant_principal
    ON auth.passkey_credentials (tenant_id, principal_id);

CREATE TABLE IF NOT EXISTS auth.passkey_challenges (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    challenge TEXT NOT NULL,
    kind TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_passkey_challenges_tenant_challenge
    ON auth.passkey_challenges (tenant_id, challenge);

CREATE TABLE IF NOT EXISTS auth.gpg_keys (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    key_id TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    algorithm TEXT NOT NULL,
    emails TEXT[] NOT NULL DEFAULT '{}',
    armored_key TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_gpg_keys_tenant_fingerprint
    ON auth.gpg_keys (tenant_id, fingerprint);

CREATE INDEX IF NOT EXISTS idx_gpg_keys_tenant_principal
    ON auth.gpg_keys (tenant_id, principal_id);
