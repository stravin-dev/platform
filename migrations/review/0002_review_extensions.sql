-- Additive Geo-Ready schema extensions for stravin-review.
-- Supports object_format (sha1/sha256), stack ordering, needs_rebase tracking,
-- ref.updated ULID idempotency, and inline comment outdated tracking.

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS object_format TEXT NOT NULL DEFAULT 'sha1';

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS stack_position INTEGER NOT NULL DEFAULT 0;

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS needs_rebase BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE review.pull_requests
    ADD COLUMN IF NOT EXISTS last_ref_ulid TEXT NOT NULL DEFAULT '';

ALTER TABLE review.inline_comments
    ADD COLUMN IF NOT EXISTS outdated BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_pull_requests_tenant_repo_branches
    ON review.pull_requests (tenant_id, repo_id, source_branch, target_branch);

CREATE INDEX IF NOT EXISTS idx_pull_requests_tenant_parent
    ON review.pull_requests (tenant_id, parent_pull_request_id);
