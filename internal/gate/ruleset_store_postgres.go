package gate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// pgTxRunner is the minimal pgx.Tx query/exec surface used by batched store operations.
type pgTxRunner interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

const rulesetSelectCols = `
	tenant_id, id, scope_type, scope_id, scope_path, name,
	target_category, enforcement, policy_version,
	repo_selector_json, ref_selector_json, default_bypass_actors_json,
	require_bypass_reason, source_branch_policy_id,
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
	var repoSelRaw, refSelRaw, defaultBypassRaw []byte
	var reqBypassReason bool
	var sourceBPID sql.NullString
	err := row.Scan(
		&rs.TenantID, &rs.ID, &scopeType, &rs.ScopeID, &rs.ScopePath, &rs.Name,
		&category, &enforcement, &rs.PolicyVersion,
		&repoSelRaw, &refSelRaw, &defaultBypassRaw,
		&reqBypassReason, &sourceBPID,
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
	rs.RequireBypassReason = &reqBypassReason
	if sourceBPID.Valid {
		rs.SourceBranchPolicyID = sourceBPID.String
	}
	if len(repoSelRaw) > 0 {
		_ = json.Unmarshal(repoSelRaw, &rs.RepoSelector)
	}
	if len(refSelRaw) > 0 {
		_ = json.Unmarshal(refSelRaw, &rs.RefSelector)
	}
	if len(defaultBypassRaw) > 0 {
		_ = json.Unmarshal(defaultBypassRaw, &rs.DefaultBypassActors)
	}
	rs.Rules = []RulesetRule{}
	return &rs, nil
}

// buildRulesBatchParams extracts parallel column arrays for batched UNNEST inserts into gate.ruleset_rules.
func buildRulesBatchParams(rs *Ruleset) (ids, ruleTypes, paramsJSON, bypassPolicies, bypassActorsJSON []string, disallowAuthors []*bool, createdAts, updatedAts []time.Time) {
	n := len(rs.Rules)
	ids = make([]string, n)
	ruleTypes = make([]string, n)
	paramsJSON = make([]string, n)
	bypassPolicies = make([]string, n)
	bypassActorsJSON = make([]string, n)
	disallowAuthors = make([]*bool, n)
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
		bp := r.BypassPolicy
		if bp == "" {
			bp = BypassPolicyInherit
		}
		bypassPolicies[i] = string(bp)
		if len(r.BypassActors) == 0 {
			bypassActorsJSON[i] = "[]"
		} else if raw, err := json.Marshal(r.BypassActors); err == nil {
			bypassActorsJSON[i] = string(raw)
		} else {
			bypassActorsJSON[i] = "[]"
		}
		disallowAuthors[i] = r.BypassDisallowedForAuthor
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
	return ids, ruleTypes, paramsJSON, bypassPolicies, bypassActorsJSON, disallowAuthors, createdAts, updatedAts
}

// buildMatchedRulesetsBatchParams extracts parallel column arrays for batched UNNEST inserts into gate.repo_matched_rulesets.
func buildMatchedRulesetsBatchParams(matches []RepoMatchedRuleset) (
	ids, repoIDs, rulesetIDs, scopeTypes, scopeIDs []string,
	scopeDepths []int32,
	categories, enforcements []string,
	policyVersions []int64,
	setVersions []string,
	updatedAts []time.Time,
) {
	n := len(matches)
	ids = make([]string, n)
	repoIDs = make([]string, n)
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
		repoIDs[i] = m.RepoID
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
	return ids, repoIDs, rulesetIDs, scopeTypes, scopeIDs, scopeDepths, categories, enforcements, policyVersions, setVersions, updatedAts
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

	defaultBypassJSON := []byte("[]")
	if len(rs.DefaultBypassActors) > 0 {
		if raw, mErr := json.Marshal(rs.DefaultBypassActors); mErr == nil {
			defaultBypassJSON = raw
		}
	}
	reqBypassReason := EffectiveRequireBypassReason(rs)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin create ruleset tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		INSERT INTO gate.rulesets (
			tenant_id, id, scope_type, scope_id, scope_path, name,
			target_category, enforcement, policy_version,
			repo_selector_json, ref_selector_json, default_bypass_actors_json,
			require_bypass_reason, source_branch_policy_id,
			created_by, updated_by, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9,
			$10::jsonb, $11::jsonb, $12::jsonb,
			$13, $14,
			$15, $16, $17, $18
		)`,
		rs.TenantID, rs.ID, string(rs.ScopeType), rs.ScopeID, rs.ScopePath, rs.Name,
		string(rs.TargetCategory), string(rs.Enforcement), rs.PolicyVersion,
		string(repoSelJSON), string(refSelJSON), string(defaultBypassJSON),
		reqBypassReason, nullableText(rs.SourceBranchPolicyID),
		rs.CreatedBy, rs.UpdatedBy, rs.CreatedAt, rs.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert ruleset: %w", mapRulesetPGError(err))
	}

	if len(rs.Rules) > 0 {
		ids, ruleTypes, paramsJSON, bypassPolicies, bypassActorsJSON, disallowAuthors, createdAts, updatedAts := buildRulesBatchParams(rs)
		_, err = tx.Exec(ctx, `
			INSERT INTO gate.ruleset_rules (
				tenant_id, id, ruleset_id, rule_type, params_json,
				bypass_policy, bypass_actors_json, bypass_disallowed_for_author,
				created_at, updated_at
			)
			SELECT $1, u.id, $2, u.rule_type, u.params_json::jsonb,
			       u.bypass_policy, u.bypass_actors_json::jsonb, u.bypass_disallowed_for_author,
			       u.created_at, u.updated_at
			FROM UNNEST($3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::boolean[], $9::timestamptz[], $10::timestamptz[])
				AS u(id, rule_type, params_json, bypass_policy, bypass_actors_json, bypass_disallowed_for_author, created_at, updated_at)`,
			rs.TenantID, rs.ID, ids, ruleTypes, paramsJSON, bypassPolicies, bypassActorsJSON, disallowAuthors, createdAts, updatedAts,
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

	defaultBypassJSON := []byte("[]")
	if len(rs.DefaultBypassActors) > 0 {
		if raw, mErr := json.Marshal(rs.DefaultBypassActors); mErr == nil {
			defaultBypassJSON = raw
		}
	}
	reqBypassReason := EffectiveRequireBypassReason(rs)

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
		    default_bypass_actors_json = $10::jsonb,
		    require_bypass_reason = $11,
		    updated_by = $12,
		    updated_at = $13,
		    policy_version = policy_version + 1
		WHERE tenant_id = $1
		  AND scope_type = $2
		  AND scope_id = $3
		  AND id = $4
		  AND policy_version = $14
		RETURNING policy_version`,
		rs.TenantID, string(rs.ScopeType), rs.ScopeID, rs.ID,
		rs.Name, rs.ScopePath, string(rs.Enforcement),
		string(repoSelJSON), string(refSelJSON),
		string(defaultBypassJSON), reqBypassReason,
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
		ids, ruleTypes, paramsJSON, bypassPolicies, bypassActorsJSON, disallowAuthors, createdAts, updatedAts := buildRulesBatchParams(rs)
		_, err = tx.Exec(ctx, `
			INSERT INTO gate.ruleset_rules (
				tenant_id, id, ruleset_id, rule_type, params_json,
				bypass_policy, bypass_actors_json, bypass_disallowed_for_author,
				created_at, updated_at
			)
			SELECT $1, u.id, $2, u.rule_type, u.params_json::jsonb,
			       u.bypass_policy, u.bypass_actors_json::jsonb, u.bypass_disallowed_for_author,
			       u.created_at, u.updated_at
			FROM UNNEST($3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::boolean[], $9::timestamptz[], $10::timestamptz[])
				AS u(id, rule_type, params_json, bypass_policy, bypass_actors_json, bypass_disallowed_for_author, created_at, updated_at)`,
			rs.TenantID, rs.ID, ids, ruleTypes, paramsJSON, bypassPolicies, bypassActorsJSON, disallowAuthors, createdAts, updatedAts,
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

func (s *PostgresStore) GetRulesetsByIDs(ctx context.Context, tenantID string, rulesetIDs []string) ([]*Ruleset, error) {
	ids := dedupeTrimStrings(rulesetIDs)
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+rulesetSelectCols+`
		FROM gate.rulesets
		WHERE tenant_id = $1 AND id = ANY($2)
		ORDER BY scope_type ASC, scope_id ASC, name ASC, id ASC`,
		tenantID, ids,
	)
	if err != nil {
		return nil, fmt.Errorf("batch get rulesets by ids: %w", err)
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
		SELECT tenant_id, id, ruleset_id, rule_type, params_json,
		       bypass_policy, bypass_actors_json, bypass_disallowed_for_author,
		       created_at, updated_at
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
		var ruleType, bypassPolicy string
		var paramsRaw, bypassActorsRaw []byte
		var disallowAuthor sql.NullBool
		if err := rows.Scan(
			&r.TenantID, &r.ID, &r.RulesetID, &ruleType, &paramsRaw,
			&bypassPolicy, &bypassActorsRaw, &disallowAuthor,
			&r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return err
		}
		r.RuleType = RuleType(ruleType)
		r.Params = json.RawMessage(paramsRaw)
		r.BypassPolicy = BypassPolicy(bypassPolicy)
		if len(bypassActorsRaw) > 0 {
			_ = json.Unmarshal(bypassActorsRaw, &r.BypassActors)
		}
		if disallowAuthor.Valid {
			v := disallowAuthor.Bool
			r.BypassDisallowedForAuthor = &v
		}
		if parent, ok := byID[r.RulesetID]; ok {
			parent.Rules = append(parent.Rules, r)
		}
	}
	return rows.Err()
}

func (s *PostgresStore) ReplaceRepoMatchedRulesets(ctx context.Context, tenantID, repoID string, matches []RepoMatchedRuleset) error {
	return s.ReplaceReposMatchedRulesets(ctx, tenantID, map[string][]RepoMatchedRuleset{repoID: matches})
}

func (s *PostgresStore) ReplaceReposMatchedRulesets(ctx context.Context, tenantID string, matchesByRepo map[string][]RepoMatchedRuleset) error {
	if len(matchesByRepo) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin replace repo_matched_rulesets tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := replaceReposMatchedRulesetsTx(ctx, tx, tenantID, matchesByRepo); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit replace repo_matched_rulesets: %w", err)
	}
	return nil
}

func replaceReposMatchedRulesetsTx(ctx context.Context, tx pgTxRunner, tenantID string, matchesByRepo map[string][]RepoMatchedRuleset) error {
	if len(matchesByRepo) == 0 {
		return nil
	}
	repoIDs := make([]string, 0, len(matchesByRepo))
	totalMatches := 0
	for repoID, list := range matchesByRepo {
		repoIDs = append(repoIDs, repoID)
		totalMatches += len(list)
	}
	sort.Strings(repoIDs)

	if _, err := tx.Exec(ctx, `
		DELETE FROM gate.repo_matched_rulesets
		WHERE tenant_id = $1 AND repo_id = ANY($2)`,
		tenantID, repoIDs,
	); err != nil {
		return fmt.Errorf("delete old repo_matched_rulesets: %w", err)
	}

	if totalMatches == 0 {
		return nil
	}
	allMatches := make([]RepoMatchedRuleset, 0, totalMatches)
	for _, repoID := range repoIDs {
		for _, m := range matchesByRepo[repoID] {
			if m.RepoID == "" {
				m.RepoID = repoID
			}
			allMatches = append(allMatches, m)
		}
	}

	ids, mRepoIDs, rulesetIDs, scopeTypes, scopeIDs, scopeDepths, categories, enforcements, policyVersions, setVersions, updatedAts :=
		buildMatchedRulesetsBatchParams(allMatches)
	_, err := tx.Exec(ctx, `
		INSERT INTO gate.repo_matched_rulesets (
			tenant_id, id, repo_id, ruleset_id, scope_type, scope_id,
			scope_depth, target_category, enforcement, policy_version,
			ruleset_set_version, updated_at
		)
		SELECT $1, u.id, u.repo_id, u.ruleset_id, u.scope_type, u.scope_id,
		       u.scope_depth, u.target_category, u.enforcement, u.policy_version,
		       u.ruleset_set_version, u.updated_at
		FROM UNNEST(
			$2::text[], $3::text[], $4::text[], $5::text[], $6::text[],
			$7::integer[], $8::text[], $9::text[], $10::bigint[],
			$11::text[], $12::timestamptz[]
		) AS u(
			id, repo_id, ruleset_id, scope_type, scope_id,
			scope_depth, target_category, enforcement, policy_version,
			ruleset_set_version, updated_at
		)`,
		tenantID,
		ids, mRepoIDs, rulesetIDs, scopeTypes, scopeIDs,
		scopeDepths, categories, enforcements, policyVersions,
		setVersions, updatedAts,
	)
	if err != nil {
		return fmt.Errorf("batch insert repo_matched_rulesets: %w", err)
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
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin migrate branch policies tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	migrated, err := migrateBranchPoliciesTx(ctx, tx, tenantID)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit migrate branch policies: %w", err)
	}
	return migrated, nil
}

// migrateBranchPoliciesTx performs an idempotent, O(1)-statement set-based migration of all
// legacy gate.branch_policies rows for tenantID into gate.rulesets, gate.ruleset_rules,
// and gate.repo_matched_rulesets with recomputed ruleset_set_version digests.
func migrateBranchPoliciesTx(ctx context.Context, tx pgTxRunner, tenantID string) (int, error) {
	rows, err := tx.Query(ctx, `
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
						ELSE 'refs/heads/' || LTRIM(BTRIM(bp.branch_pattern), '/')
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
		WHERE bp.tenant_id = $1
		ON CONFLICT DO NOTHING
		RETURNING id, scope_id`,
		tenantID,
	)
	if err != nil {
		return 0, fmt.Errorf("batch insert migrated rulesets: %w", err)
	}
	var insertedRulesetIDs []string
	affectedRepoSet := make(map[string]struct{})
	for rows.Next() {
		var rsID, repoID string
		if scanErr := rows.Scan(&rsID, &repoID); scanErr != nil {
			rows.Close()
			return 0, fmt.Errorf("scan migrated ruleset id: %w", scanErr)
		}
		insertedRulesetIDs = append(insertedRulesetIDs, rsID)
		affectedRepoSet[repoID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("iterate migrated ruleset ids: %w", err)
	}
	rows.Close()

	if len(insertedRulesetIDs) == 0 {
		return 0, nil
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO gate.ruleset_rules (tenant_id, id, ruleset_id, rule_type, params_json, created_at, updated_at)
		SELECT bp.tenant_id, 'rr_bp_' || bp.id || '_approvals', rs.id, 'pull_request_approvals',
			jsonb_build_object(
				'min_approvals', bp.required_approvals,
				'min_role', 'write',
				'eligible_principal_kinds', jsonb_build_array('human'),
				'block_on_changes_requested', true
			),
			bp.created_at, bp.updated_at
		FROM gate.branch_policies bp
		JOIN gate.rulesets rs
			ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
		WHERE bp.tenant_id = $1 AND rs.id = ANY($2) AND bp.required_approvals > 0
		UNION ALL
		SELECT bp.tenant_id, 'rr_bp_' || bp.id || '_checks', rs.id, 'required_status_checks',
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
			bp.created_at, bp.updated_at
		FROM gate.branch_policies bp
		JOIN gate.rulesets rs
			ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
		WHERE bp.tenant_id = $1 AND rs.id = ANY($2) AND jsonb_array_length(bp.required_checks_json) > 0
		UNION ALL
		SELECT bp.tenant_id, 'rr_bp_' || bp.id || '_merge_queue', rs.id, 'merge_queue',
			jsonb_build_object(
				'max_batch_size', bp.max_batch_size,
				'default_stack_merge_mode', bp.default_stack_merge_mode,
				'allow_tree_oid_reuse', bp.allow_tree_oid_reuse,
				'timeout_seconds', bp.build_timeout_seconds,
				'max_infra_retries', bp.max_infra_retries
			),
			bp.created_at, bp.updated_at
		FROM gate.branch_policies bp
		JOIN gate.rulesets rs
			ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
		WHERE bp.tenant_id = $1 AND rs.id = ANY($2) AND bp.merge_queue_enabled = TRUE
		UNION ALL
		SELECT bp.tenant_id, 'rr_bp_' || bp.id || '_linear_history', rs.id, 'required_linear_history',
			'{}'::jsonb,
			bp.created_at, bp.updated_at
		FROM gate.branch_policies bp
		JOIN gate.rulesets rs
			ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
		WHERE bp.tenant_id = $1 AND rs.id = ANY($2) AND bp.require_linear_history = TRUE
		UNION ALL
		SELECT bp.tenant_id, 'rr_bp_' || bp.id || '_signatures', rs.id, 'required_signatures',
			'{}'::jsonb,
			bp.created_at, bp.updated_at
		FROM gate.branch_policies bp
		JOIN gate.rulesets rs
			ON rs.tenant_id = bp.tenant_id AND rs.source_branch_policy_id = bp.id
		WHERE bp.tenant_id = $1 AND rs.id = ANY($2) AND bp.require_signed_commits = TRUE
		ON CONFLICT (tenant_id, id) DO NOTHING`,
		tenantID, insertedRulesetIDs,
	); err != nil {
		return 0, fmt.Errorf("batch insert migrated ruleset rules: %w", err)
	}

	if _, err := tx.Exec(ctx, `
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
		WHERE bp.tenant_id = $1 AND rs.id = ANY($2)
		ON CONFLICT (tenant_id, repo_id, ruleset_id) DO NOTHING`,
		tenantID, insertedRulesetIDs,
	); err != nil {
		return 0, fmt.Errorf("batch insert migrated repo_matched_rulesets: %w", err)
	}

	affectedRepoIDs := make([]string, 0, len(affectedRepoSet))
	for repoID := range affectedRepoSet {
		affectedRepoIDs = append(affectedRepoIDs, repoID)
	}
	sort.Strings(affectedRepoIDs)

	matchRows, err := tx.Query(ctx, `
		SELECT repo_id, ruleset_id, enforcement, policy_version
		FROM gate.repo_matched_rulesets
		WHERE tenant_id = $1 AND repo_id = ANY($2)
		ORDER BY repo_id ASC, scope_depth ASC, ruleset_id ASC`,
		tenantID, affectedRepoIDs,
	)
	if err != nil {
		return 0, fmt.Errorf("batch load migrated repo_matched_rulesets: %w", err)
	}
	byRepo := make(map[string][]RepoMatchedRuleset, len(affectedRepoIDs))
	for matchRows.Next() {
		var repoID, rulesetID, enforcement string
		var policyVersion int64
		if scanErr := matchRows.Scan(&repoID, &rulesetID, &enforcement, &policyVersion); scanErr != nil {
			matchRows.Close()
			return 0, fmt.Errorf("scan migrated repo_matched_ruleset: %w", scanErr)
		}
		byRepo[repoID] = append(byRepo[repoID], RepoMatchedRuleset{
			RepoID:        repoID,
			RulesetID:     rulesetID,
			Enforcement:   RulesetEnforcement(enforcement),
			PolicyVersion: policyVersion,
		})
	}
	if err := matchRows.Err(); err != nil {
		matchRows.Close()
		return 0, fmt.Errorf("iterate migrated repo_matched_rulesets: %w", err)
	}
	matchRows.Close()

	setVersions := make([]string, len(affectedRepoIDs))
	for i, repoID := range affectedRepoIDs {
		setVersions[i] = ComputeRulesetSetVersion(byRepo[repoID])
	}
	if _, err := tx.Exec(ctx, `
		UPDATE gate.repo_matched_rulesets AS m
		SET ruleset_set_version = u.ruleset_set_version
		FROM UNNEST($2::text[], $3::text[]) AS u(repo_id, ruleset_set_version)
		WHERE m.tenant_id = $1 AND m.repo_id = u.repo_id`,
		tenantID, affectedRepoIDs, setVersions,
	); err != nil {
		return 0, fmt.Errorf("batch update migrated ruleset_set_version: %w", err)
	}
	return len(insertedRulesetIDs), nil
}
