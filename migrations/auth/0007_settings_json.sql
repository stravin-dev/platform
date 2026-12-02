-- Geo-Ready PostgreSQL schema extension for stravin-auth:
-- Persist user, organization, and team settings JSONB plus team member roles.

ALTER TABLE auth.user_profiles
    ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE auth.organizations
    ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE auth.org_teams
    ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE auth.org_team_members
    ADD COLUMN IF NOT EXISTS role TEXT NOT NULL DEFAULT 'member';
