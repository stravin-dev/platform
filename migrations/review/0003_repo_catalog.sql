-- Geo-Ready PostgreSQL schema extension for stravin-review Wave 5:
-- Repository catalog metadata for Repository Overview and User/Org profile listings.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes,
-- UUIDv7/ULID text IDs (no SERIAL/BIGSERIAL), TIMESTAMPTZ, no Postgres-only locks or LISTEN/NOTIFY.

CREATE TABLE IF NOT EXISTS review.repositories (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    owner_type TEXT NOT NULL DEFAULT 'org',
    owner_slug TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    topics TEXT[] NOT NULL DEFAULT '{}',
    license_spdx TEXT NOT NULL DEFAULT '',
    homepage_url TEXT NOT NULL DEFAULT '',
    visibility TEXT NOT NULL DEFAULT 'private',
    default_branch TEXT NOT NULL DEFAULT 'main',
    languages_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    latest_release_tag TEXT NOT NULL DEFAULT '',
    latest_release_published_at TIMESTAMPTZ,
    release_count INTEGER NOT NULL DEFAULT 0,
    star_count INTEGER NOT NULL DEFAULT 0,
    watch_count INTEGER NOT NULL DEFAULT 0,
    open_pr_count INTEGER NOT NULL DEFAULT 0,
    ci_status TEXT NOT NULL DEFAULT 'none',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_repositories_tenant_owner_name
    ON review.repositories (tenant_id, owner_slug, name);

CREATE INDEX IF NOT EXISTS idx_repositories_tenant_owner_type_slug
    ON review.repositories (tenant_id, owner_type, owner_slug);

CREATE INDEX IF NOT EXISTS idx_repositories_tenant_visibility_updated
    ON review.repositories (tenant_id, visibility, updated_at DESC);
