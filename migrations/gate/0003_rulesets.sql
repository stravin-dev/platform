-- Geo-Ready PostgreSQL schema extension for stravin-gate rulesets (ADR-0007 / platform#433):
-- Adds gate.rulesets, gate.ruleset_rules, gate.merge_decisions (operational, non-chained),
-- gate.repo_matched_rulesets (materialized matching with ruleset_set_version), and an
-- idempotent auto-migration converting legacy gate.branch_policies into repo-scoped
-- active Branch rulesets.
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes and FKs,
-- unbounded TEXT / JSONB / BIGINT / TIMESTAMPTZ, zero VARCHAR(N), no SERIAL/BIGSERIAL,
-- no advisory locks or LISTEN/NOTIFY.

CREATE TABLE IF NOT EXISTS gate.rulesets (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('org', 'repo')),
    scope_id TEXT NOT NULL,
    scope_path TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    target_category TEXT NOT NULL CHECK (target_category IN ('branch', 'tag', 'push')),
    enforcement TEXT NOT NULL CHECK (enforcement IN ('active', 'evaluate', 'disabled')),
    policy_version BIGINT NOT NULL DEFAULT 1 CHECK (policy_version >= 1),
    repo_selector_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ref_selector_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    source_branch_policy_id TEXT,
    created_by TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_rulesets_tenant_scope
    ON gate.rulesets (tenant_id, scope_type, scope_id);

CREATE UNIQUE INDEX IF NOT EXISTS idx_rulesets_tenant_scope_name
    ON gate.rulesets (tenant_id, scope_type, scope_id, name);

CREATE UNIQUE INDEX IF NOT EXISTS idx_rulesets_tenant_source_branch_policy
    ON gate.rulesets (tenant_id, source_branch_policy_id)
    WHERE source_branch_policy_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS gate.ruleset_rules (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    ruleset_id TEXT NOT NULL,
    rule_type TEXT NOT NULL,
    params_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, ruleset_id)
        REFERENCES gate.rulesets (tenant_id, id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_ruleset_rules_tenant_ruleset
    ON gate.ruleset_rules (tenant_id, ruleset_id);

CREATE TABLE IF NOT EXISTS gate.merge_decisions (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    pr_id TEXT NOT NULL DEFAULT '',
    queue_entry_id TEXT NOT NULL DEFAULT '',
    target_ref TEXT NOT NULL,
    expected_base_oid TEXT NOT NULL,
    evaluated_head_oid TEXT NOT NULL,
    result_oid TEXT NOT NULL DEFAULT '',
    merged_commit_oid TEXT NOT NULL DEFAULT '',
    evaluated_policy_digest TEXT NOT NULL,
    enforced_result TEXT NOT NULL,
    shadow_result TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'LANDED', 'ABORTED')),
    actor_id TEXT NOT NULL DEFAULT '',
    abort_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_merge_decisions_tenant_repo_ref
    ON gate.merge_decisions (tenant_id, repo_id, target_ref, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_merge_decisions_tenant_status
    ON gate.merge_decisions (tenant_id, status, created_at);

CREATE TABLE IF NOT EXISTS gate.repo_matched_rulesets (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    ruleset_id TEXT NOT NULL,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('org', 'repo')),
    scope_id TEXT NOT NULL,
    scope_depth INTEGER NOT NULL DEFAULT 0,
    target_category TEXT NOT NULL CHECK (target_category IN ('branch', 'tag', 'push')),
    enforcement TEXT NOT NULL CHECK (enforcement IN ('active', 'evaluate', 'disabled')),
    policy_version BIGINT NOT NULL CHECK (policy_version >= 1),
    ruleset_set_version TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, ruleset_id)
        REFERENCES gate.rulesets (tenant_id, id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_repo_matched_rulesets_tenant_repo_ruleset
    ON gate.repo_matched_rulesets (tenant_id, repo_id, ruleset_id);

CREATE INDEX IF NOT EXISTS idx_repo_matched_rulesets_tenant_repo
    ON gate.repo_matched_rulesets (tenant_id, repo_id, target_category, enforcement);

CREATE INDEX IF NOT EXISTS idx_repo_matched_rulesets_tenant_ruleset
    ON gate.repo_matched_rulesets (tenant_id, ruleset_id);

-- Idempotent auto-migration from legacy gate.branch_policies into repo-scoped active Branch rulesets.
INSERT INTO gate.rulesets (
    tenant_id, id, scope_type, scope_id, scope_path, name,
    target_category, enforcement, policy_version,
    repo_selector_json, ref_selector_json, source_branch_policy_id,
    created_by, updated_by, created_at, updated_at
)
SELECT
    bp.tenant_id,
    'rs_bp_' || bp.id,
    'repo',
    bp.repo_id,
    '',
    'Branch policy: ' || bp.branch_pattern,
    'branch',
    'active',
    1,
    '{}'::jsonb,
    jsonb_build_object(
        'include', jsonb_build_array(
            CASE
                WHEN bp.branch_pattern LIKE 'refs/heads/%' THEN bp.branch_pattern
                ELSE 'refs/heads/' || bp.branch_pattern
            END
        ),
        'exclude', '[]'::jsonb
    ),
    bp.id,
    'system:migration',
    'system:migration',
    bp.created_at,
    bp.updated_at
FROM gate.branch_policies bp
ON CONFLICT (tenant_id, source_branch_policy_id) WHERE source_branch_policy_id IS NOT NULL DO NOTHING;

INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
SELECT
    bp.tenant_id,
    'rr_bp_' || bp.id || '_approvals',
    rs.id,
    'pull_request_approvals',
    jsonb_build_object(
        'min_approvals', bp.required_approvals,
        'min_role', 'write',
        'eligible_principal_kinds', jsonb_build_array('human'),
        'block_on_changes_requested', true
    ),
    bp.created_at,
    bp.updated_at
FROM gate.branch_policies bp
JOIN gate.rulesets rs
    ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
WHERE bp.required_approvals > 0
ON CONFLICT (tenant_id, id) DO NOTHING;

INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
SELECT
    bp.tenant_id,
    'rr_bp_' || bp.id || '_checks',
    rs.id,
    'required_status_checks',
    jsonb_build_object(
        'require_branch_up_to_date', false,
        'checks', COALESCE((
            SELECT jsonb_agg(
                jsonb_build_object(
                    'check_name', elem->>'check_name',
                    'app_id', COALESCE(NULLIF(elem->>'app_id', ''), 'stravin-run'),
                    'allow_skipped', true,
                    'allow_neutral', true
                )
            )
            FROM jsonb_array_elements(bp.required_checks_json) AS elem
        ), '[]'::jsonb)
    ),
    bp.created_at,
    bp.updated_at
FROM gate.branch_policies bp
JOIN gate.rulesets rs
    ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
WHERE jsonb_array_length(bp.required_checks_json) > 0
ON CONFLICT (tenant_id, id) DO NOTHING;

INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
SELECT
    bp.tenant_id,
    'rr_bp_' || bp.id || '_merge_queue',
    rs.id,
    'merge_queue',
    jsonb_build_object(
        'max_batch_size', bp.max_batch_size,
        'default_stack_merge_mode', bp.default_stack_merge_mode,
        'allow_tree_oid_reuse', bp.allow_tree_oid_reuse,
        'timeout_seconds', bp.build_timeout_seconds,
        'max_infra_retries', bp.max_infra_retries
    ),
    bp.created_at,
    bp.updated_at
FROM gate.branch_policies bp
JOIN gate.rulesets rs
    ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
WHERE bp.merge_queue_enabled = TRUE
ON CONFLICT (tenant_id, id) DO NOTHING;

INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
SELECT
    bp.tenant_id,
    'rr_bp_' || bp.id || '_linear_history',
    rs.id,
    'required_linear_history',
    '{}'::jsonb,
    bp.created_at,
    bp.updated_at
FROM gate.branch_policies bp
JOIN gate.rulesets rs
    ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
WHERE bp.require_linear_history = TRUE
ON CONFLICT (tenant_id, id) DO NOTHING;

INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
SELECT
    bp.tenant_id,
    'rr_bp_' || bp.id || '_signatures',
    rs.id,
    'required_signatures',
    '{}'::jsonb,
    bp.created_at,
    bp.updated_at
FROM gate.branch_policies bp
JOIN gate.rulesets rs
    ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
WHERE bp.require_signed_commits = TRUE
ON CONFLICT (tenant_id, id) DO NOTHING;

INSERT INTO gate.repo_matched_rulesets (
    tenant_id, id, repo_id, ruleset_id, scope_type, scope_id,
    scope_depth, target_category, enforcement, policy_version,
    ruleset_set_version, updated_at
)
SELECT
    rs.tenant_id,
    'rmr_bp_' || bp.id,
    bp.repo_id,
    rs.id,
    rs.scope_type,
    rs.scope_id,
    1000,
    rs.target_category,
    rs.enforcement,
    rs.policy_version,
    '',
    rs.updated_at
FROM gate.branch_policies bp
JOIN gate.rulesets rs
    ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
ON CONFLICT (tenant_id, repo_id, ruleset_id) DO NOTHING;
