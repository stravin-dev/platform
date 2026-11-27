-- Geo-Ready PostgreSQL schema for stravin-review.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE SCHEMA IF NOT EXISTS review;

CREATE TABLE IF NOT EXISTS review.pull_requests (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    number BIGINT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    author_id TEXT NOT NULL,
    source_branch TEXT NOT NULL,
    target_branch TEXT NOT NULL,
    head_commit_oid TEXT NOT NULL,
    base_commit_oid TEXT NOT NULL,
    state TEXT NOT NULL,
    stack_id TEXT,
    parent_pull_request_id TEXT,
    stack_merge_mode TEXT NOT NULL DEFAULT 'FULL_STACK_ATOMIC',
    head_signature_status TEXT NOT NULL DEFAULT 'UNVERIFIED',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_pull_requests_tenant_repo_number
    ON review.pull_requests (tenant_id, repo_id, number);

CREATE INDEX IF NOT EXISTS idx_pull_requests_tenant_repo_state
    ON review.pull_requests (tenant_id, repo_id, state);

CREATE INDEX IF NOT EXISTS idx_pull_requests_tenant_stack
    ON review.pull_requests (tenant_id, stack_id);

CREATE TABLE IF NOT EXISTS review.inline_comments (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    pull_request_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    author_id TEXT NOT NULL,
    file_path TEXT NOT NULL,
    line_number INTEGER NOT NULL,
    commit_oid TEXT NOT NULL,
    body TEXT NOT NULL,
    resolved BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, pull_request_id)
        REFERENCES review.pull_requests (tenant_id, id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_inline_comments_tenant_pr
    ON review.inline_comments (tenant_id, pull_request_id, thread_id);

CREATE TABLE IF NOT EXISTS review.reviews (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    pull_request_id TEXT NOT NULL,
    reviewer_id TEXT NOT NULL,
    decision TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, pull_request_id)
        REFERENCES review.pull_requests (tenant_id, id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_reviews_tenant_pr
    ON review.reviews (tenant_id, pull_request_id);

CREATE TABLE IF NOT EXISTS review.commit_signatures (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    commit_oid TEXT NOT NULL,
    status TEXT NOT NULL,
    signer_principal_id TEXT,
    key_fingerprint TEXT,
    verified_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_commit_signatures_tenant_repo_commit
    ON review.commit_signatures (tenant_id, repo_id, commit_oid);
