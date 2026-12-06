-- Geo-Ready PostgreSQL schema extension for stravin-review (ADR-0007 / platform#430):
-- Adds commit/tree/actor_kind and manual-dismissal columns on review.reviews,
-- plus last_pusher_id, initiator_id, and monotonic review_state_rev on review.pull_requests.
-- All text/timestamp columns use unbounded TEXT and TIMESTAMPTZ.

ALTER TABLE review.reviews
    ADD COLUMN IF NOT EXISTS commit_oid TEXT NOT NULL DEFAULT '';

ALTER TABLE review.reviews
    ADD COLUMN IF NOT EXISTS tree_oid TEXT NOT NULL DEFAULT '';

ALTER TABLE review.reviews
    ADD COLUMN IF NOT EXISTS actor_kind TEXT NOT NULL DEFAULT 'human';

ALTER TABLE review.reviews
    ADD COLUMN IF NOT EXISTS dismissed_by TEXT NOT NULL DEFAULT '';

ALTER TABLE review.reviews
    ADD COLUMN IF NOT EXISTS dismissed_at TIMESTAMPTZ;

ALTER TABLE review.reviews
    ADD COLUMN IF NOT EXISTS dismissal_reason TEXT NOT NULL DEFAULT '';

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS last_pusher_id TEXT NOT NULL DEFAULT '';

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS initiator_id TEXT NOT NULL DEFAULT '';

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS review_state_rev BIGINT NOT NULL DEFAULT 1;
