-- Additive Geo-Ready schema extension for stravin-review (#267):
-- Persist PR requested reviewers (users & teams), assignees, and labels as JSONB
-- with safe empty-array defaults so existing rows remain valid without backfill.

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS reviewers_json JSONB NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS assignees_json JSONB NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS labels_json JSONB NOT NULL DEFAULT '[]'::jsonb;
