package gate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const rulesetSelectCols = `
	tenant_id, id, scope_type, scope_id, scope_path, name,
	target_category, enforcement, policy_version,
	repo_selector_json, ref_selector_json, source_branch_policy_id,
	created_by, updated_by, created_at, updated_at`

func mapRulesetPGError(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if pgErr.ConstraintName == "idx_rulesets_tenant_scope_name" {
			return ErrDuplicateRulesetName
		}
	}
	return err
}

func scanRuleset(row pgx.Row) (*Ruleset, error) {
	var rs Ruleset
	var scopeType, category, enforcement string
	var repoSelRaw, refSelRaw []byte
	var sourceBPID sql.NullString
	err := row.Scan(
		&rs.TenantID, &rs.ID, &scopeType, &rs.ScopeID, &rs.ScopePath, &rs.Name,
		&category, &enforcement, &rs.PolicyVersion,
		&repoSelRaw, &refSelRaw, &sourceBPID,
		&rs.CreatedBy, &rs.UpdatedBy, &rs.CreatedAt, &rs.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	rs.ScopeType = RulesetScopeType(scopeType)
	rs.TargetCategory = RulesetCategory(category)
	rs.Enforcement = RulesetEnforcement(enforcement)
	if sourceBPID.Valid {
		rs.SourceBranchPolicyID = sourceBPID.String
	}
	if len(repoSelRaw) > 0 {
		_ = json.Unmarshal(repoSelRaw, &rs.RepoSelector)
	}
	if len(refSelRaw) > 0 {
		_ = json.Unmarshal(refSelRaw, &rs.RefSelector)
	}
	rs.Rules = []RulesetRule{}
	return &rs, nil
}

// buildRulesBatchParams extracts parallel column arrays for batched UNNEST inserts into gate.ruleset_rules.
func buildRulesBatchParams(rs *Ruleset) (ids, ruleTypes, paramsJSON []string, createdAts, updatedAts []time.Time) {
	n := len(rs.Rules)
	ids = make([]string, n)
	ruleTypes = make([]string, n)
	paramsJSON = make([]string, n)
	createdAts = make([]time.Time, n)
	updatedAts = make([]time.Time, n)
	for i, r := range rs.Rules {
		ids[i] = r.ID
		ruleTypes[i] = string(r.RuleType)
		if len(r.Params) == 0 {
			paramsJSON[i] = "{}"
		} else {
			paramsJSON[i] = string(r.Params)
		}
		ca := r.CreatedAt
		if ca.IsZero() {
			ca = rs.CreatedAt
		}
		ua := r.UpdatedAt
		if ua.IsZero() {
			ua = rs.UpdatedAt
		}
		createdAts[i] = ca
		updatedAts[i] = ua
	}
	return ids, ruleTypes, paramsJSON, createdAts, updatedAts
}

// buildMatchedRulesetsBatchParams extracts parallel column arrays for batched UNNEST inserts into gate.repo_matched_rulesets.
func buildMatchedRulesetsBatchParams(matches []RepoMatchedRuleset) (
	ids, rulesetIDs, scopeTypes, scopeIDs []string,
	scopeDepths []int32,
	categories, enforcements []string,
	policyVersions []int64,
	setVersions []string,
	updatedAts []time.Time,
) {
	n := len(matches)
	ids = make([]string, n)
	rulesetIDs = make([]string, n)
	scopeTypes = make([]string, n)
	scopeIDs = make([]string, n)
	scopeDepths = make([]int32, n)
	categories = make([]string, n)
	enforcements = make([]string, n)
	policyVersions = make([]int64, n)
	setVersions = make([]string, n)
	updatedAts = make([]time.Time, n)
	for i, m := range matches {
		ids[i] = m.ID
		rulesetIDs[i] = m.RulesetID
		scopeTypes[i] = string(m.ScopeType)
		scopeIDs[i] = m.ScopeID
		scopeDepths[i] = int32(m.ScopeDepth)
		categories[i] = string(m.TargetCategory)
		enforcements[i] = string(m.Enforcement)
		policyVersions[i] = m.PolicyVersion
		setVersions[i] = m.RulesetSetVersion
		updatedAts[i] = m.UpdatedAt
	}
	return ids, rulesetIDs, scopeTypes, scopeIDs, scopeDepths, categories, enforcements, policyVersions, setVersions, updatedAts
}

func (s *PostgresStore) CreateRuleset(ctx context.Context, rs *Ruleset) error {
	repoSelJSON, err := json.Marshal(rs.RepoSelector)
	if err != nil {
		return fmt.Errorf("marshal repo_selector: %w", err)
	}
	refSelJSON, err := json.Marshal(rs.RefSelector)
	if err != nil {
		return fmt.Errorf("marshal ref_selector: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin create ruleset tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		INSERT INTO gate.rulesets (
			tenant_id, id, scope_type, scope_id, scope_path, name,
			target_category, enforcement, policy_version,
			repo_selector_json, ref_selector_json, source_branch_policy_id,
			created_by, updated_by, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9,
			$10::jsonb, $11::jsonb, $12,
			$13, $14, $15, $16
		)`,
		rs.TenantID, rs.ID, string(rs.ScopeType), rs.ScopeID, rs.ScopePath, rs.Name,
		string(rs.TargetCategory), string(rs.Enforcement), rs.PolicyVersion,
		string(repoSelJSON), string(refSelJSON), nullableText(rs.SourceBranchPolicyID),
		rs.CreatedBy, rs.UpdatedBy, rs.CreatedAt, rs.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert ruleset: %w", mapRulesetPGError(err))
	}

	if len(rs.Rules) > 0 {
		ids, ruleTypes, paramsJSON, createdAts, updatedAts := buildRulesBatchParams(rs)
		_, err = tx.Exec(ctx, `
			INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
			SELECT $1, u.id, $2, u.rule_type, u.params_json::jsonb, u.created_at, u.updated_at
			FROM UNNEST($3::text[], $4::text[], $5::text[], $6::timestamptz[], $7::timestamptz[])
				AS u(id, rule_type, params_json, created_at, updated_at)`,
			rs.TenantID, rs.ID, ids, ruleTypes, paramsJSON, createdAts, updatedAts,
		)
		if err != nil {
			return fmt.Errorf("batch insert ruleset rules: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit create ruleset: %w", err)
	}
	return nil
}

func (s *PostgresStore) UpdateRuleset(ctx context.Context, rs *Ruleset, expectedVersion int64) error {
	repoSelJSON, err := json.Marshal(rs.RepoSelector)
	if err != nil {
		return fmt.Errorf("marshal repo_selector: %w", err)
	}
	refSelJSON, err := json.Marshal(rs.RefSelector)
	if err != nil {
		return fmt.Errorf("marshal ref_selector: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin update ruleset tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var newVersion int64
	err = tx.QueryRow(ctx, `
		UPDATE gate.rulesets
		SET name = $5,
		    scope_path = $6,
		    enforcement = $7,
		    repo_selector_json = $8::jsonb,
		    ref_selector_json = $9::jsonb,
		    updated_by = $10,
		    updated_at = $11,
		    policy_version = policy_version + 1
		WHERE tenant_id = $1
		  AND scope_type = $2
		  AND scope_id = $3
		  AND id = $4
		  AND policy_version = $12
		RETURNING policy_version`,
		rs.TenantID, string(rs.ScopeType), rs.ScopeID, rs.ID,
		rs.Name, rs.ScopePath, string(rs.Enforcement),
		string(repoSelJSON), string(refSelJSON),
		rs.UpdatedBy, rs.UpdatedAt, expectedVersion,
	).Scan(&newVersion)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			var currentVer int64
			checkErr := tx.QueryRow(ctx, `
				SELECT policy_version FROM gate.rulesets
				WHERE tenant_id = $1 AND scope_type = $2 AND scope_id = $3 AND id = $4`,
				rs.TenantID, string(rs.ScopeType), rs.ScopeID, rs.ID,
			).Scan(&currentVer)
			if errors.Is(checkErr, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if checkErr != nil {
				return fmt.Errorf("check ruleset version: %w", checkErr)
			}
			return ErrPreconditionFailed
		}
		return fmt.Errorf("update ruleset: %w", mapRulesetPGError(err))
	}
	rs.PolicyVersion = newVersion

	if _, err := tx.Exec(ctx, `
		DELETE FROM gate.ruleset_rules
		WHERE tenant_id = $1 AND ruleset_id = $2`,
		rs.TenantID, rs.ID,
	); err != nil {
		return fmt.Errorf("delete old ruleset rules: %w", err)
	}

	if len(rs.Rules) > 0 {
		ids, ruleTypes, paramsJSON, createdAts, updatedAts := buildRulesBatchParams(rs)
		_, err = tx.Exec(ctx, `
			INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
			SELECT $1, u.id, $2, u.rule_type, u.params_json::jsonb, u.created_at, u.updated_at
			FROM UNNEST($3::text[], $4::text[], $5::text[], $6::timestamptz[], $7::timestamptz[])
				AS u(id, rule_type, params_json, created_at, updated_at)`,
			rs.TenantID, rs.ID, ids, ruleTypes, paramsJSON, createdAts, updatedAts,
		)
		if err != nil {
			return fmt.Errorf("batch insert updated ruleset rules: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit update ruleset: %w", err)
	}
	return nil
}

func (s *PostgresStore) DeleteRuleset(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID, rulesetID string, expectedVersion int64) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM gate.rulesets
		WHERE tenant_id = $1
		  AND scope_type = $2
		  AND scope_id = $3
		  AND id = $4
		  AND policy_version = $5`,
		tenantID, string(scopeType), scopeID, rulesetID, expectedVersion,
	)
	if err != nil {
		return fmt.Errorf("delete ruleset: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var currentVer int64
	checkErr := s.pool.QueryRow(ctx, `
		SELECT policy_version FROM gate.rulesets
		WHERE tenant_id = $1 AND scope_type = $2 AND scope_id = $3 AND id = $4`,
		tenantID, string(scopeType), scopeID, rulesetID,
	).Scan(&currentVer)
	if errors.Is(checkErr, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if checkErr != nil {
		return fmt.Errorf("check ruleset on delete: %w", checkErr)
	}
	return ErrPreconditionFailed
}

func (s *PostgresStore) GetRuleset(ctx context.Context, tenantID, rulesetID string) (*Ruleset, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+rulesetSelectCols+`
		FROM gate.rulesets
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, rulesetID,
	)
	rs, err := scanRuleset(row)
	if err != nil {
		return nil, err
	}
	if err := s.hydrateRulesBatch(ctx, tenantID, []*Ruleset{rs}); err != nil {
		return nil, err
	}
	return rs, nil
}

func (s *PostgresStore) GetRulesetBySourceBranchPolicy(ctx context.Context, tenantID, branchPolicyID string) (*Ruleset, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+rulesetSelectCols+`
		FROM gate.rulesets
		WHERE tenant_id = $1 AND source_branch_policy_id = $2`,
		tenantID, branchPolicyID,
	)
	rs, err := scanRuleset(row)
	if err != nil {
		return nil, err
	}
	if err := s.hydrateRulesBatch(ctx, tenantID, []*Ruleset{rs}); err != nil {
		return nil, err
	}
	return rs, nil
}

func (s *PostgresStore) ListRulesetsByScope(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) ([]*Ruleset, error) {
	return s.ListRulesetsByScopes(ctx, tenantID, []RulesetScopeRef{{ScopeType: scopeType, ScopeID: scopeID}})
}

func (s *PostgresStore) ListRulesetsByScopes(ctx context.Context, tenantID string, scopes []RulesetScopeRef) ([]*Ruleset, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	scopeTypes := make([]string, len(scopes))
	scopeIDs := make([]string, len(scopes))
	for i, sc := range scopes {
		scopeTypes[i] = string(sc.ScopeType)
		scopeIDs[i] = sc.ScopeID
	}

	rows, err := s.pool.Query(ctx, `
		SELECT `+rulesetSelectCols+`
		FROM gate.rulesets r
		JOIN UNNEST($2::text[], $3::text[]) AS sc(scope_type, scope_id)
		  ON r.scope_type = sc.scope_type AND r.scope_id = sc.scope_id
		WHERE r.tenant_id = $1
		ORDER BY r.scope_type ASC, r.scope_id ASC, r.name ASC, r.id ASC`,
		tenantID, scopeTypes, scopeIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list rulesets by scopes: %w", err)
	}
	defer rows.Close()

	var out []*Ruleset
	for rows.Next() {
		rs, scanErr := scanRuleset(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rs)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.hydrateRulesBatch(ctx, tenantID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// hydrateRulesBatch loads rules for all provided rulesets in a single batched SQL query (zero N+1).
func (s *PostgresStore) hydrateRulesBatch(ctx context.Context, tenantID string, rulesets []*Ruleset) error {
	if len(rulesets) == 0 {
		return nil
	}
	byID := make(map[string]*Ruleset, len(rulesets))
	ids := make([]string, 0, len(rulesets))
	for _, rs := range rulesets {
		byID[rs.ID] = rs
		ids = append(ids, rs.ID)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at
		FROM gate.ruleset_rules
		WHERE tenant_id = $1 AND ruleset_id = ANY($2)
		ORDER BY ruleset_id ASC, created_at ASC, id ASC`,
		tenantID, ids,
	)
	if err != nil {
		return fmt.Errorf("batch load ruleset rules: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var r RulesetRule
		var ruleType string
		var paramsRaw []byte
		if err := rows.Scan(&r.TenantID, &r.ID, &r.RulesetID, &ruleType, &paramsRaw, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return err
		}
		r.RuleType = RuleType(ruleType)
		r.Params = json.RawMessage(paramsRaw)
		if parent, ok := byID[r.RulesetID]; ok {
			parent.Rules = append(parent.Rules, r)
		}
	}
	return rows.Err()
}

func (s *PostgresStore) ReplaceRepoMatchedRulesets(ctx context.Context, tenantID, repoID string, matches []RepoMatchedRuleset) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin replace repo_matched_rulesets tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		DELETE FROM gate.repo_matched_rulesets
		WHERE tenant_id = $1 AND repo_id = $2`,
		tenantID, repoID,
	); err != nil {
		return fmt.Errorf("delete old repo_matched_rulesets: %w", err)
	}

	if len(matches) > 0 {
		ids, rulesetIDs, scopeTypes, scopeIDs, scopeDepths, categories, enforcements, policyVersions, setVersions, updatedAts :=
			buildMatchedRulesetsBatchParams(matches)
		_, err = tx.Exec(ctx, `
			INSERT INTO gate.repo_matched_rulesets (
				tenant_id, id, repo_id, ruleset_id, scope_type, scope_id,
				scope_depth, target_category, enforcement, policy_version,
				ruleset_set_version, updated_at
			)
			SELECT $1, u.id, $2, u.ruleset_id, u.scope_type, u.scope_id,
			       u.scope_depth, u.target_category, u.enforcement, u.policy_version,
			       u.ruleset_set_version, u.updated_at
			FROM UNNEST(
				$3::text[], $4::text[], $5::text[], $6::text[],
				$7::integer[], $8::text[], $9::text[], $10::bigint[],
				$11::text[], $12::timestamptz[]
			) AS u(
				id, ruleset_id, scope_type, scope_id,
				scope_depth, target_category, enforcement, policy_version,
				ruleset_set_version, updated_at
			)`,
			tenantID, repoID,
			ids, rulesetIDs, scopeTypes, scopeIDs,
			scopeDepths, categories, enforcements, policyVersions,
			setVersions, updatedAts,
		)
		if err != nil {
			return fmt.Errorf("batch insert repo_matched_rulesets: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit replace repo_matched_rulesets: %w", err)
	}
	return nil
}

func (s *PostgresStore) ListRepoMatchedRulesets(ctx context.Context, tenantID, repoID string) ([]RepoMatchedRuleset, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tenant_id, id, repo_id, ruleset_id, scope_type, scope_id,
		       scope_depth, target_category, enforcement, policy_version,
		       ruleset_set_version, updated_at
		FROM gate.repo_matched_rulesets
		WHERE tenant_id = $1 AND repo_id = $2
		ORDER BY scope_depth ASC, ruleset_id ASC`,
		tenantID, repoID,
	)
	if err != nil {
		return nil, fmt.Errorf("list repo_matched_rulesets: %w", err)
	}
	defer rows.Close()

	var out []RepoMatchedRuleset
	for rows.Next() {
		var m RepoMatchedRuleset
		var scopeType, category, enforcement string
		if err := rows.Scan(
			&m.TenantID, &m.ID, &m.RepoID, &m.RulesetID, &scopeType, &m.ScopeID,
			&m.ScopeDepth, &category, &enforcement, &m.PolicyVersion,
			&m.RulesetSetVersion, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		m.ScopeType = RulesetScopeType(scopeType)
		m.TargetCategory = RulesetCategory(category)
		m.Enforcement = RulesetEnforcement(enforcement)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListReposMatchedByRuleset(ctx context.Context, tenantID, rulesetID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT repo_id
		FROM gate.repo_matched_rulesets
		WHERE tenant_id = $1 AND ruleset_id = $2
		ORDER BY repo_id ASC`,
		tenantID, rulesetID,
	)
	if err != nil {
		return nil, fmt.Errorf("list repos matched by ruleset: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var repoID string
		if err := rows.Scan(&repoID); err != nil {
			return nil, err
		}
		out = append(out, repoID)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertMergeDecision(ctx context.Context, d *MergeDecision) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO gate.merge_decisions (
			tenant_id, id, repo_id, pr_id, queue_entry_id, target_ref,
			expected_base_oid, evaluated_head_oid, result_oid, merged_commit_oid,
			evaluated_policy_digest, enforced_result, shadow_result, status,
			actor_id, abort_reason, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13, $14,
			$15, $16, $17, $18
		)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			result_oid = EXCLUDED.result_oid,
			merged_commit_oid = EXCLUDED.merged_commit_oid,
			enforced_result = EXCLUDED.enforced_result,
			shadow_result = EXCLUDED.shadow_result,
			status = EXCLUDED.status,
			abort_reason = EXCLUDED.abort_reason,
			updated_at = EXCLUDED.updated_at`,
		d.TenantID, d.ID, d.RepoID, d.PRID, d.QueueEntryID, d.TargetRef,
		d.ExpectedBaseOID, d.EvaluatedHeadOID, d.ResultOID, d.MergedCommitOID,
		d.EvaluatedPolicyDigest, d.EnforcedResult, d.ShadowResult, string(d.Status),
		d.ActorID, d.AbortReason, d.CreatedAt, d.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert merge decision: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetMergeDecision(ctx context.Context, tenantID, decisionID string) (*MergeDecision, error) {
	var d MergeDecision
	var status string
	err := s.pool.QueryRow(ctx, `
		SELECT tenant_id, id, repo_id, pr_id, queue_entry_id, target_ref,
		       expected_base_oid, evaluated_head_oid, result_oid, merged_commit_oid,
		       evaluated_policy_digest, enforced_result, shadow_result, status,
		       actor_id, abort_reason, created_at, updated_at
		FROM gate.merge_decisions
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, decisionID,
	).Scan(
		&d.TenantID, &d.ID, &d.RepoID, &d.PRID, &d.QueueEntryID, &d.TargetRef,
		&d.ExpectedBaseOID, &d.EvaluatedHeadOID, &d.ResultOID, &d.MergedCommitOID,
		&d.EvaluatedPolicyDigest, &d.EnforcedResult, &d.ShadowResult, &status,
		&d.ActorID, &d.AbortReason, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get merge decision: %w", err)
	}
	d.Status = MergeDecisionStatus(status)
	return &d, nil
}

func (s *PostgresStore) MigrateBranchPolicies(ctx context.Context, tenantID string) (int, error) {
	policies, err := s.ListBranchPolicies(ctx, tenantID, "")
	if err != nil {
		return 0, fmt.Errorf("list branch policies for migration: %w", err)
	}
	migrated := 0
	for _, bp := range policies {
		if _, err := s.GetRulesetBySourceBranchPolicy(ctx, tenantID, bp.ID); err == nil {
			continue
		} else if !errors.Is(err, ErrNotFound) {
			return migrated, err
		}
		rs := BranchPolicyToRuleset(bp)
		if err := s.CreateRuleset(ctx, rs); err != nil {
			if errors.Is(err, ErrDuplicateRulesetName) {
				continue
			}
			return migrated, err
		}
		existing, _ := s.ListRepoMatchedRulesets(ctx, tenantID, bp.RepoID)
		existing = append(existing, RepoMatchedRuleset{
			ID:             "rmr_bp_" + bp.ID,
			TenantID:       bp.TenantID,
			RepoID:         bp.RepoID,
			RulesetID:      rs.ID,
			ScopeType:      rs.ScopeType,
			ScopeID:        rs.ScopeID,
			ScopeDepth:     1000,
			TargetCategory: rs.TargetCategory,
			Enforcement:    rs.Enforcement,
			PolicyVersion:  rs.PolicyVersion,
			UpdatedAt:      rs.UpdatedAt,
		})
		ver := ComputeRulesetSetVersion(existing)
		for i := range existing {
			existing[i].RulesetSetVersion = ver
		}
		if err := s.ReplaceRepoMatchedRulesets(ctx, tenantID, bp.RepoID, existing); err != nil {
			return migrated, err
		}
		migrated++
	}
	return migrated, nil
}
