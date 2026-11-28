-- Geo-Ready PostgreSQL schema extension for stravin-review Wave 10 (#60):
-- Decouple mutable nested organization full_path from immutable Core storage keys
-- (root_tenant_id, repo_id) so sub-org moves and renames require zero Git storage migration.

ALTER TABLE review.repositories
    ADD COLUMN IF NOT EXISTS core_tenant_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS core_repo_id TEXT NOT NULL DEFAULT '';
