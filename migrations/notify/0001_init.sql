-- Geo-Ready PostgreSQL schema for stravin-notify.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- ULID/UUIDv7 text IDs (no SERIAL/BIGSERIAL), no Postgres-only locks or LISTEN/NOTIFY.

CREATE SCHEMA IF NOT EXISTS notify;

CREATE TABLE IF NOT EXISTS notify.preferences (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    repo_id TEXT NOT NULL DEFAULT '',
    default_level TEXT NOT NULL DEFAULT 'participating',
    quiet_hours_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    quiet_hours_start_local TEXT NOT NULL DEFAULT '',
    quiet_hours_end_local TEXT NOT NULL DEFAULT '',
    quiet_hours_timezone TEXT NOT NULL DEFAULT 'UTC',
    quiet_hours_allow_security_alerts BOOLEAN NOT NULL DEFAULT TRUE,
    digest_cadence TEXT NOT NULL DEFAULT 'instant',
    channels_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_notify_preferences_tenant_principal_repo
    ON notify.preferences (tenant_id, principal_id, repo_id);

CREATE TABLE IF NOT EXISTS notify.inbox_items (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    repo_id TEXT NOT NULL DEFAULT '',
    event_id TEXT NOT NULL,
    thread_key TEXT NOT NULL,
    trigger_type TEXT NOT NULL,
    title TEXT NOT NULL,
    body_snippet TEXT NOT NULL DEFAULT '',
    deep_link_url TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'unread',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    read_at TIMESTAMPTZ,
    archived_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_notify_inbox_items_tenant_event_principal
    ON notify.inbox_items (tenant_id, event_id, principal_id);

CREATE INDEX IF NOT EXISTS idx_notify_inbox_items_tenant_principal_state
    ON notify.inbox_items (tenant_id, principal_id, state, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_notify_inbox_items_tenant_principal_thread
    ON notify.inbox_items (tenant_id, principal_id, thread_key);

CREATE TABLE IF NOT EXISTS notify.channel_deliveries (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    inbox_item_id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    channel TEXT NOT NULL,
    status TEXT NOT NULL,
    provider_message_id TEXT NOT NULL DEFAULT '',
    attempt_count INTEGER NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    delivered_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, inbox_item_id)
        REFERENCES notify.inbox_items (tenant_id, id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_notify_channel_deliveries_tenant_item_channel
    ON notify.channel_deliveries (tenant_id, inbox_item_id, channel);

CREATE INDEX IF NOT EXISTS idx_notify_channel_deliveries_tenant_principal_status
    ON notify.channel_deliveries (tenant_id, principal_id, status, created_at DESC);
