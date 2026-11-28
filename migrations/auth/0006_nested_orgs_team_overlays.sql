-- Geo-Ready PostgreSQL schema extension for stravin-auth Wave 10 (#60):
-- Bounded nested organizations (depth 0..3, materialized full_path & ancestor_ids),
-- cross-cutting team role bindings (auth.team_role_bindings), and org redirect aliases.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), TIMESTAMPTZ, no Postgres-only locks or LISTEN/NOTIFY.

ALTER TABLE auth.organizations
    ADD COLUMN IF NOT EXISTS parent_id TEXT NULL;

ALTER TABLE auth.organizations
    ADD COLUMN IF NOT EXISTS depth INT NOT NULL DEFAULT 0 CHECK (depth >= 0 AND depth <= 3);

ALTER TABLE auth.organizations
    ADD COLUMN IF NOT EXISTS full_path TEXT NOT NULL DEFAULT '';

ALTER TABLE auth.organizations
    ADD COLUMN IF NOT EXISTS ancestor_ids TEXT[] NOT NULL DEFAULT '{}';

-- Backfill full_path for existing flat organizations idempotently.
UPDATE auth.organizations
SET full_path = slug
WHERE full_path = '';

-- Replace flat (tenant_id, slug) uniqueness with hierarchical (tenant_id, full_path) uniqueness
-- so sub-organizations under different parents may share leaf slugs.
DROP INDEX IF EXISTS auth.idx_organizations_tenant_slug;

CREATE UNIQUE INDEX IF NOT EXISTS idx_organizations_tenant_full_path
    ON auth.organizations (tenant_id, full_path);

CREATE INDEX IF NOT EXISTS idx_organizations_tenant_parent
    ON auth.organizations (tenant_id, parent_id);

CREATE INDEX IF NOT EXISTS idx_organizations_tenant_ancestors
    ON auth.organizations (tenant_id, ancestor_ids);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fk_organizations_parent'
    ) THEN
        ALTER TABLE auth.organizations
            ADD CONSTRAINT fk_organizations_parent
            FOREIGN KEY (tenant_id, parent_id)
            REFERENCES auth.organizations (tenant_id, id)
            ON DELETE CASCADE;
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_organizations_personal_leaf'
    ) THEN
        ALTER TABLE auth.organizations
            ADD CONSTRAINT chk_organizations_personal_leaf
            CHECK (NOT is_personal OR (parent_id IS NULL AND depth = 0 AND ancestor_ids = '{}'));
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS auth.team_role_bindings (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    team_id TEXT NOT NULL,
    target_type TEXT NOT NULL CHECK (target_type IN ('repo', 'org')),
    target_id TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('read', 'write', 'maintainer', 'admin', 'owner')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, team_id)
        REFERENCES auth.org_teams (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_team_role_bindings_tenant_team_target
    ON auth.team_role_bindings (tenant_id, team_id, target_type, target_id);

CREATE INDEX IF NOT EXISTS idx_team_role_bindings_tenant_target
    ON auth.team_role_bindings (tenant_id, target_type, target_id);

CREATE TABLE IF NOT EXISTS auth.org_redirect_aliases (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    old_full_path TEXT NOT NULL,
    org_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, org_id)
        REFERENCES auth.organizations (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_org_redirect_aliases_tenant_old_path
    ON auth.org_redirect_aliases (tenant_id, old_full_path);

CREATE INDEX IF NOT EXISTS idx_org_redirect_aliases_tenant_org
    ON auth.org_redirect_aliases (tenant_id, org_id);
