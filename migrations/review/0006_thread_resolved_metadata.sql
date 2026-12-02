-- Geo-Ready PostgreSQL schema extension for stravin-review (#261):
-- Track who resolved a PR conversation/inline thread and when.

ALTER TABLE review.inline_comments
    ADD COLUMN IF NOT EXISTS resolved_by TEXT NOT NULL DEFAULT '';

ALTER TABLE review.inline_comments
    ADD COLUMN IF NOT EXISTS resolved_at TIMESTAMPTZ;
