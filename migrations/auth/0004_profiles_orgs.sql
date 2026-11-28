-- Geo-Ready PostgreSQL schema extension for stravin-auth Wave 5:
-- User profiles, follower relationships, organizations, org memberships, org teams,
-- and 1-year daily contribution heatmap counts.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE TABLE IF NOT EXISTS auth.user_profiles (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    bio TEXT NOT NULL DEFAULT '',
    company TEXT NOT NULL DEFAULT '',
    location TEXT NOT NULL DEFAULT '',
    website_url TEXT NOT NULL DEFAULT '',
    avatar_url TEXT NOT NULL DEFAULT '',
    pinned_repo_ids TEXT[] NOT NULL DEFAULT '{}',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_user_profiles_tenant_principal
    ON auth.user_profiles (tenant_id, principal_id);

CREATE TABLE IF NOT EXISTS auth.user_follows (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    follower_id TEXT NOT NULL,
    following_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, follower_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, following_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_user_follows_tenant_pair
    ON auth.user_follows (tenant_id, follower_id, following_id);

CREATE INDEX IF NOT EXISTS idx_user_follows_tenant_following
    ON auth.user_follows (tenant_id, following_id);

CREATE TABLE IF NOT EXISTS auth.organizations (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    slug TEXT NOT NULL,
    display_name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    verified_domain TEXT NOT NULL DEFAULT '',
    domain_verified BOOLEAN NOT NULL DEFAULT FALSE,
    location TEXT NOT NULL DEFAULT '',
    website_url TEXT NOT NULL DEFAULT '',
    avatar_url TEXT NOT NULL DEFAULT '',
    pinned_repo_ids TEXT[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_organizations_tenant_slug
    ON auth.organizations (tenant_id, slug);

CREATE TABLE IF NOT EXISTS auth.org_memberships (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    org_id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    role TEXT NOT NULL,
    visibility TEXT NOT NULL DEFAULT 'private',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, org_id)
        REFERENCES auth.organizations (tenant_id, id)
        ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_org_memberships_tenant_org_principal
    ON auth.org_memberships (tenant_id, org_id, principal_id);

CREATE INDEX IF NOT EXISTS idx_org_memberships_tenant_principal
    ON auth.org_memberships (tenant_id, principal_id);

CREATE TABLE IF NOT EXISTS auth.org_teams (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    org_id TEXT NOT NULL,
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, org_id)
        REFERENCES auth.organizations (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_org_teams_tenant_org_slug
    ON auth.org_teams (tenant_id, org_id, slug);

CREATE TABLE IF NOT EXISTS auth.org_team_members (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    team_id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, team_id)
        REFERENCES auth.org_teams (tenant_id, id)
        ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_org_team_members_tenant_team_principal
    ON auth.org_team_members (tenant_id, team_id, principal_id);

CREATE INDEX IF NOT EXISTS idx_org_team_members_tenant_principal
    ON auth.org_team_members (tenant_id, principal_id);

CREATE TABLE IF NOT EXISTS auth.contribution_daily (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    day DATE NOT NULL,
    repo_id TEXT NOT NULL,
    visibility TEXT NOT NULL DEFAULT 'private',
    commit_count INT NOT NULL DEFAULT 0,
    pr_count INT NOT NULL DEFAULT 0,
    review_count INT NOT NULL DEFAULT 0,
    merge_count INT NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, principal_id)
        REFERENCES auth.principals (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_contribution_daily_tenant_principal_day_repo
    ON auth.contribution_daily (tenant_id, principal_id, day, repo_id);

CREATE INDEX IF NOT EXISTS idx_contribution_daily_tenant_principal_day
    ON auth.contribution_daily (tenant_id, principal_id, day);
