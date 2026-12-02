-- Geo-Ready PostgreSQL schema extension for stravin-review (#270):
-- Persist optional hidden_reason and updated_at on review.inline_comments
-- for standard PR conversation comment editing and moderation hiding.

ALTER TABLE review.inline_comments
    ADD COLUMN IF NOT EXISTS hidden_reason TEXT NOT NULL DEFAULT '';

ALTER TABLE review.inline_comments
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ;
