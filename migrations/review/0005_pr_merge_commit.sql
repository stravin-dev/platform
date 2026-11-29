-- Geo-Ready PostgreSQL schema extension for stravin-review (#143):
-- Persist the real Git merge commit OID returned by Stravin Core GitData/MergeRefs.

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS merge_commit_oid TEXT NOT NULL DEFAULT '';
