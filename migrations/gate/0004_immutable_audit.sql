-- Geo-Ready PostgreSQL schema for stravin-gate immutable audit & Rule Insights (ADR-0007 §4 / platform#437):
-- Adds:
--   1. gate.rule_evaluations (monthly range-partitioned by occurred_at, 16 chains/repo via fnv64a(id) % 16)
--   2. gate.ruleset_audit_log (monthly range-partitioned by occurred_at, chained per scope)
--   3. gate.audit_chain_heads (fenced single-writer appender lease, hash_alg, incremental verifier cursor)
--   4. gate.audit_retention_policies (1-10y retention, default 7y, audit_all_passed_pushes, legal hold, tombstoning)
--   5. gate.merge_decisions.audit_chained_at column + partial index for LANDED crash reconciliation
-- Guardrails: composite PKs leading with (tenant_id, id), leading tenant_id on all secondary indexes,
-- unbounded TEXT / JSONB / BIGINT / SMALLINT / INTEGER / BOOLEAN / TIMESTAMPTZ, zero VARCHAR(N),
-- no SERIAL/BIGSERIAL, no advisory locks or LISTEN/NOTIFY.

CREATE TABLE IF NOT EXISTS gate.rule_evaluations (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    org_id TEXT NOT NULL DEFAULT '',
    repo_id TEXT NOT NULL,
    target_category TEXT NOT NULL CHECK (target_category IN ('branch', 'tag', 'push')),
    target_ref TEXT NOT NULL,
    event_kind TEXT NOT NULL CHECK (event_kind IN (
        'pr_merge',
        'queue_land',
        'direct_push',
        'tag_push',
        'ref_delete',
        'web_commit',
        'push_rejected'
    )),
    decision_id TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('gate', 'core')),
    pull_request_id TEXT NOT NULL DEFAULT '',
    pr_number BIGINT NOT NULL DEFAULT 0,
    base_commit_oid TEXT NOT NULL DEFAULT '',
    head_commit_oid TEXT NOT NULL DEFAULT '',
    merged_commit_oid TEXT NOT NULL DEFAULT '',
    actor_id TEXT NOT NULL DEFAULT '',
    actor_kind TEXT NOT NULL DEFAULT 'human' CHECK (actor_kind IN ('human', 'agent', 'app', 'service')),
    pr_author_id TEXT NOT NULL DEFAULT '',
    pr_initiator_id TEXT NOT NULL DEFAULT '',
    last_pusher_id TEXT NOT NULL DEFAULT '',
    enforced_result TEXT NOT NULL CHECK (enforced_result IN ('PASSED', 'FAILED', 'BYPASSED', 'EXEMPT', 'DEFERRED')),
    shadow_result TEXT NOT NULL DEFAULT 'NONE' CHECK (shadow_result IN ('NONE', 'EVALUATE_PASSED', 'EVALUATE_FAILED')),
    bypass_used BOOLEAN NOT NULL DEFAULT FALSE,
    exempt_used BOOLEAN NOT NULL DEFAULT FALSE,
    evaluated_policy_digest TEXT NOT NULL DEFAULT '',
    ruleset_results_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    chain_partition SMALLINT NOT NULL CHECK (chain_partition >= 0 AND chain_partition < 16),
    chain_seq BIGINT NOT NULL CHECK (chain_seq >= 1),
    prev_event_hash TEXT NOT NULL,
    event_hash TEXT NOT NULL,
    trace_id TEXT NOT NULL DEFAULT '',
    occurred_at TIMESTAMPTZ NOT NULL,
    tombstoned_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id, occurred_at)
) PARTITION BY RANGE (occurred_at);

CREATE TABLE IF NOT EXISTS gate.rule_evaluations_default
    PARTITION OF gate.rule_evaluations DEFAULT;

-- ADR-0007 §4.1 Index 1: repository timeline queries
CREATE INDEX IF NOT EXISTS idx_rule_evaluations_tenant_repo_occurred
    ON gate.rule_evaluations (tenant_id, repo_id, occurred_at DESC);

-- ADR-0007 §4.1 Index 2: organization timeline queries
CREATE INDEX IF NOT EXISTS idx_rule_evaluations_tenant_org_occurred
    ON gate.rule_evaluations (tenant_id, org_id, occurred_at DESC);

-- ADR-0007 §4.1 Index 3: partial index for bypass compliance views
CREATE INDEX IF NOT EXISTS idx_rule_evaluations_tenant_bypass
    ON gate.rule_evaluations (tenant_id, repo_id, occurred_at DESC)
    WHERE bypass_used = TRUE;

-- ADR-0007 §4.1 Index 4: chain verifier scan order
CREATE INDEX IF NOT EXISTS idx_rule_evaluations_tenant_chain
    ON gate.rule_evaluations (tenant_id, repo_id, chain_partition, chain_seq);

-- Pre-hash deduplication lookup for idempotent appender retries
CREATE INDEX IF NOT EXISTS idx_rule_evaluations_tenant_decision
    ON gate.rule_evaluations (tenant_id, decision_id);

CREATE TABLE IF NOT EXISTS gate.ruleset_audit_log (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN (
        'CREATE',
        'UPDATE',
        'DELETE',
        'ENFORCEMENT_CHANGE',
        'BYPASS_LIST_CHANGE',
        'PROPERTY_CHANGE',
        'PROPERTY_SCHEMA_CHANGE',
        'REPO_RENAMED',
        'REPO_MOVED',
        'ORG_MOVED',
        'DEFAULT_BRANCH_CHANGED',
        'AUDIT_POLICY_CHANGE'
    )),
    actor_id TEXT NOT NULL DEFAULT '',
    actor_kind TEXT NOT NULL DEFAULT 'human' CHECK (actor_kind IN ('human', 'agent', 'app', 'service')),
    scope_type TEXT NOT NULL CHECK (scope_type IN ('org', 'repo')),
    scope_id TEXT NOT NULL,
    ruleset_id TEXT NOT NULL DEFAULT '',
    before_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    after_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    policy_version BIGINT NOT NULL DEFAULT 0 CHECK (policy_version >= 0),
    bundle_sha256 TEXT NOT NULL DEFAULT '',
    dedup_id TEXT NOT NULL DEFAULT '',
    chain_seq BIGINT NOT NULL CHECK (chain_seq >= 1),
    prev_event_hash TEXT NOT NULL,
    event_hash TEXT NOT NULL,
    trace_id TEXT NOT NULL DEFAULT '',
    occurred_at TIMESTAMPTZ NOT NULL,
    tombstoned_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id, occurred_at)
) PARTITION BY RANGE (occurred_at);

CREATE TABLE IF NOT EXISTS gate.ruleset_audit_log_default
    PARTITION OF gate.ruleset_audit_log DEFAULT;

CREATE INDEX IF NOT EXISTS idx_ruleset_audit_log_tenant_scope_occurred
    ON gate.ruleset_audit_log (tenant_id, scope_type, scope_id, occurred_at DESC);

CREATE INDEX IF NOT EXISTS idx_ruleset_audit_log_tenant_chain
    ON gate.ruleset_audit_log (tenant_id, scope_type, scope_id, chain_seq);

CREATE INDEX IF NOT EXISTS idx_ruleset_audit_log_tenant_ruleset
    ON gate.ruleset_audit_log (tenant_id, ruleset_id, policy_version);

CREATE INDEX IF NOT EXISTS idx_ruleset_audit_log_tenant_dedup
    ON gate.ruleset_audit_log (tenant_id, dedup_id)
    WHERE dedup_id <> '';

CREATE TABLE IF NOT EXISTS gate.audit_chain_heads (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    table_name TEXT NOT NULL CHECK (table_name IN ('rule_evaluations', 'ruleset_audit_log')),
    scope_type TEXT NOT NULL CHECK (scope_type IN ('org', 'repo')),
    scope_id TEXT NOT NULL,
    chain_partition SMALLINT NOT NULL DEFAULT 0 CHECK (chain_partition >= 0 AND chain_partition < 16),
    hash_alg TEXT NOT NULL DEFAULT 'sha256',
    head_seq BIGINT NOT NULL DEFAULT 0 CHECK (head_seq >= 0),
    head_hash TEXT NOT NULL,
    lease_owner TEXT NOT NULL DEFAULT '',
    lease_token BIGINT NOT NULL DEFAULT 0 CHECK (lease_token >= 0),
    lease_expires_at TIMESTAMPTZ,
    last_verified_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_verified_seq >= 0),
    last_verified_hash TEXT NOT NULL DEFAULT '',
    last_verified_at TIMESTAMPTZ,
    last_checkpoint_id TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_audit_chain_heads_tenant_scope
    ON gate.audit_chain_heads (tenant_id, table_name, scope_type, scope_id, chain_partition);

CREATE TABLE IF NOT EXISTS gate.audit_retention_policies (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('org', 'repo')),
    scope_id TEXT NOT NULL,
    retention_years INTEGER NOT NULL DEFAULT 7 CHECK (retention_years >= 1 AND retention_years <= 10),
    audit_all_passed_pushes BOOLEAN NOT NULL DEFAULT FALSE,
    legal_hold BOOLEAN NOT NULL DEFAULT FALSE,
    legal_hold_reason TEXT NOT NULL DEFAULT '',
    legal_hold_by TEXT NOT NULL DEFAULT '',
    legal_hold_at TIMESTAMPTZ,
    tombstoned BOOLEAN NOT NULL DEFAULT FALSE,
    tombstoned_at TIMESTAMPTZ,
    updated_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_audit_retention_policies_tenant_scope
    ON gate.audit_retention_policies (tenant_id, scope_type, scope_id);

-- Support deterministic crash reconciliation of LANDED merge decisions into gate.rule_evaluations.
ALTER TABLE gate.merge_decisions
    ADD COLUMN IF NOT EXISTS audit_chained_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_merge_decisions_tenant_landed_unchained
    ON gate.merge_decisions (tenant_id, created_at)
    WHERE status = 'LANDED' AND audit_chained_at IS NULL;
