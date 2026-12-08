package gate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store backed by a Geo-Ready PostgreSQL pgxpool.
// Every query leads with tenant_id and uses composite PK (tenant_id, id).
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore wraps pool in a Geo-Ready PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func nullableText(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func (s *PostgresStore) UpsertBranchPolicy(ctx context.Context, p *BranchPolicy) error {
	requiredChecks := p.RequiredChecks
	if requiredChecks == nil {
		requiredChecks = []RequiredCheck{}
	}
	checksJSON, err := json.Marshal(requiredChecks)
	if err != nil {
		return fmt.Errorf("marshal required_checks: %w", err)
	}
	allowedApps := p.AllowedAppIDs
	if allowedApps == nil {
		allowedApps = []string{}
	}
	appsJSON, err := json.Marshal(allowedApps)
	if err != nil {
		return fmt.Errorf("marshal allowed_app_ids: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO gate.branch_policies (
			tenant_id, id, repo_id, branch_pattern, policy_version,
			require_signed_commits, require_linear_history, required_approvals,
			required_checks_json, allowed_app_ids_json, allow_tree_oid_reuse,
			merge_queue_enabled, default_stack_merge_mode, max_batch_size,
			build_timeout_seconds, max_infra_retries, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8,
			$9::jsonb, $10::jsonb, $11,
			$12, $13, $14,
			$15, $16, $17, $18
		)
		ON CONFLICT (tenant_id, repo_id, branch_pattern) DO UPDATE SET
			policy_version = EXCLUDED.policy_version,
			require_signed_commits = EXCLUDED.require_signed_commits,
			require_linear_history = EXCLUDED.require_linear_history,
			required_approvals = EXCLUDED.required_approvals,
			required_checks_json = EXCLUDED.required_checks_json,
			allowed_app_ids_json = EXCLUDED.allowed_app_ids_json,
			allow_tree_oid_reuse = EXCLUDED.allow_tree_oid_reuse,
			merge_queue_enabled = EXCLUDED.merge_queue_enabled,
			default_stack_merge_mode = EXCLUDED.default_stack_merge_mode,
			max_batch_size = EXCLUDED.max_batch_size,
			build_timeout_seconds = EXCLUDED.build_timeout_seconds,
			max_infra_retries = EXCLUDED.max_infra_retries,
			updated_at = EXCLUDED.updated_at`,
		p.TenantID, p.ID, p.RepoID, p.BranchPattern, p.PolicyVersion,
		p.RequireSignedCommits, p.RequireLinearHistory, p.RequiredApprovals,
		string(checksJSON), string(appsJSON), p.AllowTreeOIDReuse,
		p.MergeQueueEnabled, string(p.DefaultStackMergeMode), p.MaxBatchSize,
		p.TimeoutSeconds, p.MaxInfraRetries, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert branch policy: %w", err)
	}
	return nil
}

const policySelectCols = `
	tenant_id, id, repo_id, branch_pattern, policy_version,
	require_signed_commits, require_linear_history, required_approvals,
	required_checks_json, allowed_app_ids_json, allow_tree_oid_reuse,
	merge_queue_enabled, default_stack_merge_mode, max_batch_size,
	build_timeout_seconds, max_infra_retries, created_at, updated_at`

func scanBranchPolicy(row pgx.Row) (*BranchPolicy, error) {
	var p BranchPolicy
	var checksRaw, appsRaw []byte
	var stackMode string
	err := row.Scan(
		&p.TenantID, &p.ID, &p.RepoID, &p.BranchPattern, &p.PolicyVersion,
		&p.RequireSignedCommits, &p.RequireLinearHistory, &p.RequiredApprovals,
		&checksRaw, &appsRaw, &p.AllowTreeOIDReuse,
		&p.MergeQueueEnabled, &stackMode, &p.MaxBatchSize,
		&p.TimeoutSeconds, &p.MaxInfraRetries, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.DefaultStackMergeMode = StackMergeMode(stackMode)
	if len(checksRaw) > 0 {
		_ = json.Unmarshal(checksRaw, &p.RequiredChecks)
	}
	if len(appsRaw) > 0 {
		_ = json.Unmarshal(appsRaw, &p.AllowedAppIDs)
	}
	return &p, nil
}

func (s *PostgresStore) GetBranchPolicy(ctx context.Context, tenantID, repoID, branchPattern string) (*BranchPolicy, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+policySelectCols+`
		FROM gate.branch_policies
		WHERE tenant_id = $1 AND repo_id = $2 AND branch_pattern = $3`,
		tenantID, repoID, branchPattern,
	)
	return scanBranchPolicy(row)
}

func (s *PostgresStore) ListBranchPolicies(ctx context.Context, tenantID, repoID string) ([]*BranchPolicy, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+policySelectCols+`
		FROM gate.branch_policies
		WHERE tenant_id = $1 AND ($2 = '' OR repo_id = $2)
		ORDER BY repo_id ASC, branch_pattern ASC`,
		tenantID, repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list branch policies: %w", err)
	}
	defer rows.Close()

	out := make([]*BranchPolicy, 0)
	for rows.Next() {
		p, scanErr := scanBranchPolicy(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteBranchPolicy(ctx context.Context, tenantID, repoID, branchPattern string) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM gate.branch_policies
		WHERE tenant_id = $1 AND repo_id = $2 AND branch_pattern = $3`,
		tenantID, repoID, NormalizeBranchName(branchPattern),
	)
	if err != nil {
		return fmt.Errorf("delete branch policy: %w", err)
	}
	return nil
}

func marshalQueueEntryBypassJSON(e *MergeQueueEntry) (bypassRuleJSON, ackRuleJSON, rulesetVersJSON []byte, err error) {
	bypassRuleIDs := e.BypassRuleIDs
	if bypassRuleIDs == nil {
		bypassRuleIDs = []string{}
	}
	bypassRuleJSON, err = json.Marshal(bypassRuleIDs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal bypass_rule_ids: %w", err)
	}
	ackRuleIDs := e.AcknowledgedRuleIDs
	if ackRuleIDs == nil {
		ackRuleIDs = []string{}
	}
	ackRuleJSON, err = json.Marshal(ackRuleIDs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal acknowledged_rule_ids: %w", err)
	}
	rsVers := e.BypassRulesetVersions
	if rsVers == nil {
		rsVers = []RulesetVersionSnapshot{}
	}
	rulesetVersJSON, err = json.Marshal(rsVers)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal bypass_ruleset_versions: %w", err)
	}
	return bypassRuleJSON, ackRuleJSON, rulesetVersJSON, nil
}

func (s *PostgresStore) CreateQueueEntry(ctx context.Context, e *MergeQueueEntry) error {
	stackItems := e.StackItems
	if stackItems == nil {
		stackItems = []StackItem{}
	}
	stackJSON, err := json.Marshal(stackItems)
	if err != nil {
		return fmt.Errorf("marshal stack_items: %w", err)
	}
	bypassRuleJSON, ackRuleJSON, rulesetVersJSON, err := marshalQueueEntryBypassJSON(e)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO gate.merge_queue_entries (
			tenant_id, id, repo_id, target_branch, pull_request_id,
			stack_id, stack_merge_mode, stack_items_json, head_commit_oid, tree_oid,
			speculative_batch_id, policy_version, priority, position, state,
			infra_retry_count, eviction_reason, enqueued_by,
			bypass_rule_ids_json, bypass_all_failing, acknowledged_rule_ids_json,
			bypass_reason, bypass_evaluated_policy_digest, bypass_ruleset_versions_json,
			enqueued_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8::jsonb, $9, $10,
			$11, $12, $13, $14, $15,
			$16, $17, $18,
			$19::jsonb, $20, $21::jsonb,
			$22, $23, $24::jsonb,
			$25, $26
		)`,
		e.TenantID, e.ID, e.RepoID, e.TargetBranch, e.PullRequestID,
		e.StackID, string(e.StackMergeMode), string(stackJSON), e.HeadCommitOID, e.TreeOID,
		nullableText(e.SpeculativeBatchID), e.PolicyVersion, string(e.Priority), e.Position, string(e.State),
		e.InfraRetryCount, e.EvictionReason, e.EnqueuedBy,
		string(bypassRuleJSON), e.BypassAllFailing, string(ackRuleJSON),
		e.BypassReason, e.BypassEvaluatedPolicyDigest, string(rulesetVersJSON),
		e.EnqueuedAt, e.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create merge queue entry: %w", err)
	}
	return nil
}

func (s *PostgresStore) UpdateQueueEntry(ctx context.Context, e *MergeQueueEntry) error {
	stackItems := e.StackItems
	if stackItems == nil {
		stackItems = []StackItem{}
	}
	stackJSON, err := json.Marshal(stackItems)
	if err != nil {
		return fmt.Errorf("marshal stack_items: %w", err)
	}
	bypassRuleJSON, ackRuleJSON, rulesetVersJSON, err := marshalQueueEntryBypassJSON(e)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE gate.merge_queue_entries SET
			speculative_batch_id = $3,
			position = $4,
			state = $5,
			infra_retry_count = $6,
			eviction_reason = $7,
			stack_items_json = $8::jsonb,
			bypass_rule_ids_json = $9::jsonb,
			bypass_all_failing = $10,
			acknowledged_rule_ids_json = $11::jsonb,
			bypass_reason = $12,
			bypass_evaluated_policy_digest = $13,
			bypass_ruleset_versions_json = $14::jsonb,
			updated_at = $15
		WHERE tenant_id = $1 AND id = $2`,
		e.TenantID, e.ID, nullableText(e.SpeculativeBatchID),
		e.Position, string(e.State), e.InfraRetryCount, e.EvictionReason,
		string(stackJSON),
		string(bypassRuleJSON), e.BypassAllFailing, string(ackRuleJSON),
		e.BypassReason, e.BypassEvaluatedPolicyDigest, string(rulesetVersJSON),
		e.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update merge queue entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const entrySelectCols = `
	tenant_id, id, repo_id, target_branch, pull_request_id,
	stack_id, stack_merge_mode, stack_items_json, head_commit_oid, tree_oid,
	COALESCE(speculative_batch_id, ''), policy_version, priority, position, state,
	infra_retry_count, eviction_reason, enqueued_by,
	bypass_rule_ids_json, bypass_all_failing, acknowledged_rule_ids_json,
	bypass_reason, bypass_evaluated_policy_digest, bypass_ruleset_versions_json,
	enqueued_at, updated_at`

func scanQueueEntry(row pgx.Row) (*MergeQueueEntry, error) {
	var e MergeQueueEntry
	var stackMode, priority, state string
	var stackRaw, bypassRulesRaw, ackRulesRaw, rulesetVersRaw []byte
	err := row.Scan(
		&e.TenantID, &e.ID, &e.RepoID, &e.TargetBranch, &e.PullRequestID,
		&e.StackID, &stackMode, &stackRaw, &e.HeadCommitOID, &e.TreeOID,
		&e.SpeculativeBatchID, &e.PolicyVersion, &priority, &e.Position, &state,
		&e.InfraRetryCount, &e.EvictionReason, &e.EnqueuedBy,
		&bypassRulesRaw, &e.BypassAllFailing, &ackRulesRaw,
		&e.BypassReason, &e.BypassEvaluatedPolicyDigest, &rulesetVersRaw,
		&e.EnqueuedAt, &e.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	e.StackMergeMode = StackMergeMode(stackMode)
	e.Priority = QueuePriority(priority)
	e.State = EntryState(state)
	if len(stackRaw) > 0 {
		_ = json.Unmarshal(stackRaw, &e.StackItems)
	}
	if len(bypassRulesRaw) > 0 {
		_ = json.Unmarshal(bypassRulesRaw, &e.BypassRuleIDs)
	}
	if len(ackRulesRaw) > 0 {
		_ = json.Unmarshal(ackRulesRaw, &e.AcknowledgedRuleIDs)
	}
	if len(rulesetVersRaw) > 0 {
		_ = json.Unmarshal(rulesetVersRaw, &e.BypassRulesetVersions)
	}
	return &e, nil
}

func (s *PostgresStore) GetQueueEntry(ctx context.Context, tenantID, entryID string) (*MergeQueueEntry, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+entrySelectCols+`
		FROM gate.merge_queue_entries
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, entryID,
	)
	return scanQueueEntry(row)
}

func (s *PostgresStore) ListActiveQueueEntries(ctx context.Context, tenantID, repoID, targetBranch string) ([]*MergeQueueEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+entrySelectCols+`
		FROM gate.merge_queue_entries
		WHERE tenant_id = $1 AND repo_id = $2 AND target_branch = $3
		  AND state IN ('QUEUED', 'TESTING')
		ORDER BY position ASC, enqueued_at ASC`,
		tenantID, repoID, targetBranch,
	)
	if err != nil {
		return nil, fmt.Errorf("list active queue entries: %w", err)
	}
	defer rows.Close()

	var out []*MergeQueueEntry
	for rows.Next() {
		e, scanErr := scanQueueEntry(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateSpeculativeBatch(ctx context.Context, b *SpeculativeBatch) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO gate.speculative_batches (
			tenant_id, id, repo_id, target_branch, policy_version,
			base_commit_oid, speculative_ref, speculative_commit_oid, speculative_tree_oid,
			batch_run_id, state, temporal_workflow_id, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12, $13, $14
		)`,
		b.TenantID, b.ID, b.RepoID, b.TargetBranch, b.PolicyVersion,
		b.BaseCommitOID, b.SpeculativeRef, b.SpeculativeCommitOID, b.SpeculativeTreeOID,
		b.BatchRunID, string(b.State), b.TemporalWorkflowID, b.CreatedAt, b.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create speculative batch: %w", err)
	}
	return nil
}

func (s *PostgresStore) UpdateSpeculativeBatch(ctx context.Context, b *SpeculativeBatch) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE gate.speculative_batches SET
			speculative_commit_oid = $3,
			speculative_tree_oid = $4,
			batch_run_id = $5,
			state = $6,
			updated_at = $7
		WHERE tenant_id = $1 AND id = $2`,
		b.TenantID, b.ID, b.SpeculativeCommitOID, b.SpeculativeTreeOID,
		b.BatchRunID, string(b.State), b.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update speculative batch: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const batchSelectCols = `
	tenant_id, id, repo_id, target_branch, policy_version,
	base_commit_oid, speculative_ref, speculative_commit_oid, speculative_tree_oid,
	batch_run_id, state, temporal_workflow_id, created_at, updated_at`

func scanSpeculativeBatch(row pgx.Row) (*SpeculativeBatch, error) {
	var b SpeculativeBatch
	var state string
	err := row.Scan(
		&b.TenantID, &b.ID, &b.RepoID, &b.TargetBranch, &b.PolicyVersion,
		&b.BaseCommitOID, &b.SpeculativeRef, &b.SpeculativeCommitOID, &b.SpeculativeTreeOID,
		&b.BatchRunID, &state, &b.TemporalWorkflowID, &b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	b.State = BatchState(state)
	return &b, nil
}

func (s *PostgresStore) GetSpeculativeBatch(ctx context.Context, tenantID, batchID string) (*SpeculativeBatch, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+batchSelectCols+`
		FROM gate.speculative_batches
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, batchID,
	)
	return scanSpeculativeBatch(row)
}

func (s *PostgresStore) ListActiveBatches(ctx context.Context, tenantID, repoID, targetBranch string) ([]*SpeculativeBatch, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+batchSelectCols+`
		FROM gate.speculative_batches
		WHERE tenant_id = $1 AND repo_id = $2 AND target_branch = $3 AND state = 'BUILDING'
		ORDER BY created_at ASC`,
		tenantID, repoID, targetBranch,
	)
	if err != nil {
		return nil, fmt.Errorf("list active batches: %w", err)
	}
	defer rows.Close()

	var out []*SpeculativeBatch
	for rows.Next() {
		b, scanErr := scanSpeculativeBatch(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertGateVerdict(ctx context.Context, v *GateVerdict) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO gate.gate_verdicts (
			tenant_id, id, repo_id, queue_entry_id, batch_run_id,
			commit_oid, tree_oid, policy_version, app_id, source,
			runner_pool, check_name, conclusion, reused_from_tree_oid, received_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15
		)
		ON CONFLICT (tenant_id, repo_id, queue_entry_id, commit_oid, tree_oid, policy_version, app_id, check_name)
		DO UPDATE SET
			batch_run_id = EXCLUDED.batch_run_id,
			source = EXCLUDED.source,
			runner_pool = EXCLUDED.runner_pool,
			conclusion = EXCLUDED.conclusion,
			reused_from_tree_oid = EXCLUDED.reused_from_tree_oid,
			received_at = EXCLUDED.received_at`,
		v.TenantID, v.ID, v.RepoID, v.QueueEntryID, v.BatchRunID,
		v.CommitOID, v.TreeOID, v.PolicyVersion, v.AppID, v.Source,
		v.RunnerPool, v.CheckName, string(v.Conclusion), v.ReusedFromTreeOID, v.ReceivedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert gate verdict: %w", err)
	}
	return nil
}

const verdictSelectCols = `
	tenant_id, id, repo_id, queue_entry_id, batch_run_id,
	commit_oid, tree_oid, policy_version, app_id, source,
	runner_pool, check_name, conclusion, reused_from_tree_oid, received_at`

func scanVerdict(row pgx.Row) (*GateVerdict, error) {
	var v GateVerdict
	var conclusion string
	err := row.Scan(
		&v.TenantID, &v.ID, &v.RepoID, &v.QueueEntryID, &v.BatchRunID,
		&v.CommitOID, &v.TreeOID, &v.PolicyVersion, &v.AppID, &v.Source,
		&v.RunnerPool, &v.CheckName, &conclusion, &v.ReusedFromTreeOID, &v.ReceivedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	v.Conclusion = VerdictConclusion(conclusion)
	return &v, nil
}

func (s *PostgresStore) ListVerdictsForEntry(ctx context.Context, tenantID, entryID string) ([]*GateVerdict, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+verdictSelectCols+`
		FROM gate.gate_verdicts
		WHERE tenant_id = $1 AND queue_entry_id = $2
		ORDER BY received_at ASC`,
		tenantID, entryID,
	)
	if err != nil {
		return nil, fmt.Errorf("list verdicts for entry: %w", err)
	}
	defer rows.Close()

	var out []*GateVerdict
	for rows.Next() {
		v, scanErr := scanVerdict(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListVerdictsForBatch(ctx context.Context, tenantID, batchRunID string) ([]*GateVerdict, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+verdictSelectCols+`
		FROM gate.gate_verdicts
		WHERE tenant_id = $1 AND batch_run_id = $2
		ORDER BY received_at ASC`,
		tenantID, batchRunID,
	)
	if err != nil {
		return nil, fmt.Errorf("list verdicts for batch: %w", err)
	}
	defer rows.Close()

	var out []*GateVerdict
	for rows.Next() {
		v, scanErr := scanVerdict(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *PostgresStore) FindReusableTreeOIDVerdict(ctx context.Context, key TreeOIDCacheKey) (*GateVerdict, error) {
	if !IsTrustedRunnerPool(key.RunnerPool) {
		return nil, ErrNotFound
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+verdictSelectCols+`
		FROM gate.gate_verdicts
		WHERE tenant_id = $1
		  AND repo_id = $2
		  AND tree_oid = $3
		  AND check_name = $4
		  AND app_id = $5
		  AND runner_pool = $6
		  AND policy_version = $7
		  AND conclusion = 'PASSED'
		ORDER BY received_at DESC
		LIMIT 1`,
		key.TenantID, key.RepoID, key.TreeOID, key.CheckName,
		key.AppID, key.RunnerPool, key.PolicyVersion,
	)
	return scanVerdict(row)
}
