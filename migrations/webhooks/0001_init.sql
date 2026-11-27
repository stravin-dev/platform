-- Geo-Ready PostgreSQL schema for stravin-webhooks.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE SCHEMA IF NOT EXISTS webhooks;

CREATE TABLE IF NOT EXISTS webhooks.endpoints (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL DEFAULT '*',
    url TEXT NOT NULL,
    events_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ref_globs_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    signing_secret_ciphertext BYTEA NOT NULL DEFAULT ''::bytea,
    previous_secret_ciphertext BYTEA,
    secret_rotated_at TIMESTAMPTZ,
    active BOOLEAN NOT NULL DEFAULT TRUE,
    max_deliveries_per_second INTEGER NOT NULL DEFAULT 25,
    circuit_state TEXT NOT NULL DEFAULT 'closed',
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    circuit_opened_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_webhooks_endpoints_tenant_repo_active
    ON webhooks.endpoints (tenant_id, repo_id, active);

CREATE TABLE IF NOT EXISTS webhooks.deliveries (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    endpoint_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    status TEXT NOT NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    http_status_code INTEGER NOT NULL DEFAULT 0,
    latency_ms INTEGER NOT NULL DEFAULT 0,
    error_class TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    request_headers_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    response_body_snippet TEXT NOT NULL DEFAULT '',
    trace_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, endpoint_id)
        REFERENCES webhooks.endpoints (tenant_id, id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_webhooks_deliveries_tenant_endpoint_created
    ON webhooks.deliveries (tenant_id, endpoint_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_webhooks_deliveries_tenant_endpoint_status
    ON webhooks.deliveries (tenant_id, endpoint_id, status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_webhooks_deliveries_tenant_event_endpoint
    ON webhooks.deliveries (tenant_id, event_id, endpoint_id);

CREATE TABLE IF NOT EXISTS webhooks.dlq_entries (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    endpoint_id TEXT NOT NULL,
    delivery_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    payload_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    failure_reason TEXT NOT NULL DEFAULT '',
    attempt_count INTEGER NOT NULL DEFAULT 0,
    dead_lettered_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    replayed_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, endpoint_id)
        REFERENCES webhooks.endpoints (tenant_id, id)
        ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, delivery_id)
        REFERENCES webhooks.deliveries (tenant_id, id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_webhooks_dlq_tenant_endpoint_time
    ON webhooks.dlq_entries (tenant_id, endpoint_id, dead_lettered_at DESC);

CREATE INDEX IF NOT EXISTS idx_webhooks_dlq_tenant_delivery
    ON webhooks.dlq_entries (tenant_id, delivery_id);
