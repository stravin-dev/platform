-- Geo-Ready PostgreSQL schema extension for stravin-review:
-- Persist repository settings JSONB (template flag, release immutability, features,
-- archived state, collaborators, rulesets, tag rules, actions config, environments,
-- deploy keys, secret metadata, and workflow variables) on review.repositories.

ALTER TABLE review.repositories
    ADD COLUMN IF NOT EXISTS settings_json JSONB NOT NULL DEFAULT '{}'::jsonb;
