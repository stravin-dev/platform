package gate

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRuleInsightsLimit    = 50
	MaxRuleInsightsLimit        = 200
	MaxRuleInsightsExportLimit  = 10000
	ruleInsightsCursorSeparator = "|"
)

// RuleEvaluationQueryFilter scopes and filters gate.rule_evaluations queries (ADR-0007 §4.1).
type RuleEvaluationQueryFilter struct {
	TenantID          string
	RepoIDs           []string
	OrgIDs            []string
	TargetCategory    RulesetCategory
	TargetRef         string
	EventKind         AuditEventKind
	EnforcedResult    AuditEnforcedResult
	ShadowResult      ShadowResult
	RulesetID         string
	BypassUsed        *bool
	ExemptUsed        *bool
	ActorID           string
	ActorKind         AuditActorKind
	Query             string
	Since             *time.Time
	Until             *time.Time
	Cursor            string
	Limit             int
	IncludeTombstoned bool
}

// RulesetAuditLogQueryFilter scopes and filters gate.ruleset_audit_log config-change queries (ADR-0007 §4.2).
type RulesetAuditLogQueryFilter struct {
	TenantID          string
	ScopeType         RulesetScopeType
	ScopeIDs          []string
	ActorID           string
	RulesetID         string
	Action            AuditConfigAction
	Query             string
	Since             *time.Time
	Until             *time.Time
	Cursor            string
	Limit             int
	IncludeTombstoned bool
}

// AuditQueryStore provides filtered, cursor-paginated read access over immutable audit tables
// and batch snapshot resolution against gate.ruleset_audit_log.after_json.
type AuditQueryStore interface {
	QueryRuleEvaluations(ctx context.Context, filter RuleEvaluationQueryFilter) ([]*RuleEvaluationRecord, string, error)
	QueryRulesetAuditLog(ctx context.Context, filter RulesetAuditLogQueryFilter) ([]*RulesetAuditLogRecord, string, error)
	GetRulesetAuditSnapshots(ctx context.Context, tenantID string, refs []AuditRulesetRef) (map[string]json.RawMessage, error)
}

var (
	_ AuditQueryStore = (*MemoryStore)(nil)
	_ AuditQueryStore = (*PostgresStore)(nil)
)

// RulesetSnapshotKey returns the canonical lookup key for a versioned ruleset audit snapshot.
func RulesetSnapshotKey(rulesetID string, policyVersion int64) string {
	return strings.TrimSpace(rulesetID) + "@" + strconv.FormatInt(policyVersion, 10)
}

func encodeAuditCursor(occurredAt time.Time, id string) string {
	raw := occurredAt.UTC().Format(time.RFC3339Nano) + ruleInsightsCursorSeparator + id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeAuditCursor(cursor string) (time.Time, string, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return time.Time{}, "", nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("%w: invalid cursor", ErrInvalidArgument)
	}
	parts := strings.SplitN(string(decoded), ruleInsightsCursorSeparator, 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return time.Time{}, "", fmt.Errorf("%w: malformed cursor", ErrInvalidArgument)
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", fmt.Errorf("%w: invalid cursor timestamp", ErrInvalidArgument)
	}
	return ts.UTC(), parts[1], nil
}

func normalizeQueryLimit(limit, maxLimit int) int {
	if limit <= 0 {
		return DefaultRuleInsightsLimit
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

// --- MemoryStore AuditQueryStore implementation ---

func (s *MemoryStore) QueryRuleEvaluations(_ context.Context, filter RuleEvaluationQueryFilter) ([]*RuleEvaluationRecord, string, error) {
	if strings.TrimSpace(filter.TenantID) == "" {
		return nil, "", fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	cursorTS, cursorID, err := decodeAuditCursor(filter.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := normalizeQueryLimit(filter.Limit, MaxRuleInsightsExportLimit)

	repoSet := toStringSet(filter.RepoIDs)
	orgSet := toStringSet(filter.OrgIDs)
	queryLower := strings.ToLower(strings.TrimSpace(filter.Query))

	s.auditMu.RLock()
	matched := make([]*RuleEvaluationRecord, 0)
	for _, rows := range s.ruleEvaluations {
		for _, r := range rows {
			if !matchesRuleEvaluationMemory(r, filter, repoSet, orgSet, queryLower) {
				continue
			}
			matched = append(matched, cloneRuleEvaluation(r))
		}
	}
	s.auditMu.RUnlock()

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].OccurredAt.Equal(matched[j].OccurredAt) {
			return matched[i].ID > matched[j].ID
		}
		return matched[i].OccurredAt.After(matched[j].OccurredAt)
	})

	if cursorID != "" {
		filtered := matched[:0]
		for _, r := range matched {
			if r.OccurredAt.Before(cursorTS) || (r.OccurredAt.Equal(cursorTS) && r.ID < cursorID) {
				filtered = append(filtered, r)
			}
		}
		matched = filtered
	}

	var nextCursor string
	if len(matched) > limit {
		matched = matched[:limit]
		last := matched[len(matched)-1]
		nextCursor = encodeAuditCursor(last.OccurredAt, last.ID)
	}
	return matched, nextCursor, nil
}

func matchesRuleEvaluationMemory(
	r *RuleEvaluationRecord,
	f RuleEvaluationQueryFilter,
	repoSet map[string]struct{},
	orgSet map[string]struct{},
	queryLower string,
) bool {
	if r == nil || r.TenantID != f.TenantID {
		return false
	}
	if !f.IncludeTombstoned && r.TombstonedAt != nil {
		return false
	}
	if len(repoSet) > 0 || len(orgSet) > 0 {
		_, inRepo := repoSet[r.RepoID]
		_, inOrg := orgSet[r.OrgID]
		if !inRepo && !inOrg {
			return false
		}
	}
	if f.TargetCategory != "" && r.TargetCategory != f.TargetCategory {
		return false
	}
	if f.TargetRef != "" && !matchesRefFilter(r.TargetRef, f.TargetRef) {
		return false
	}
	if f.EventKind != "" && r.EventKind != f.EventKind {
		return false
	}
	if f.EnforcedResult != "" && r.EnforcedResult != f.EnforcedResult {
		return false
	}
	if f.ShadowResult != "" && r.ShadowResult != f.ShadowResult {
		return false
	}
	if f.BypassUsed != nil && r.BypassUsed != *f.BypassUsed {
		return false
	}
	if f.ExemptUsed != nil && r.ExemptUsed != *f.ExemptUsed {
		return false
	}
	if f.ActorID != "" && r.ActorID != f.ActorID {
		return false
	}
	if f.ActorKind != "" && r.ActorKind != f.ActorKind {
		return false
	}
	if f.Since != nil && r.OccurredAt.Before(f.Since.UTC()) {
		return false
	}
	if f.Until != nil && r.OccurredAt.After(f.Until.UTC()) {
		return false
	}
	if f.RulesetID != "" && !recordReferencesRuleset(r.RulesetResultsJSON, f.RulesetID) {
		return false
	}
	if queryLower != "" && !recordMatchesFreeText(r, queryLower) {
		return false
	}
	return true
}

func matchesRefFilter(actualRef, filterRef string) bool {
	actual := strings.TrimSpace(actualRef)
	want := strings.TrimSpace(filterRef)
	if actual == want {
		return true
	}
	if !strings.HasPrefix(want, "refs/") {
		if actual == "refs/heads/"+want || actual == "refs/tags/"+want {
			return true
		}
	}
	return strings.Contains(strings.ToLower(actual), strings.ToLower(want))
}

func recordReferencesRuleset(raw json.RawMessage, rulesetID string) bool {
	if len(raw) == 0 {
		return false
	}
	var parsed NormalizedRulesetResults
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false
	}
	for _, ref := range parsed.Rulesets {
		if ref.RulesetID == rulesetID {
			return true
		}
	}
	for _, outcome := range parsed.RuleOutcomes {
		if outcome.RulesetID == rulesetID {
			return true
		}
	}
	return false
}

func recordMatchesFreeText(r *RuleEvaluationRecord, queryLower string) bool {
	candidates := []string{
		r.ID,
		r.DecisionID,
		r.RepoID,
		r.OrgID,
		r.TargetRef,
		r.ActorID,
		r.PRAuthorID,
		r.PRInitiatorID,
		r.HeadCommitOID,
		r.MergedCommitOID,
		r.EvaluatedPolicyDigest,
		r.TraceID,
		string(r.RulesetResultsJSON),
	}
	if r.PRNumber > 0 {
		candidates = append(candidates, fmt.Sprintf("#%d", r.PRNumber), strconv.FormatInt(r.PRNumber, 10))
	}
	for _, c := range candidates {
		if c != "" && strings.Contains(strings.ToLower(c), queryLower) {
			return true
		}
	}
	return false
}

func (s *MemoryStore) QueryRulesetAuditLog(_ context.Context, filter RulesetAuditLogQueryFilter) ([]*RulesetAuditLogRecord, string, error) {
	if strings.TrimSpace(filter.TenantID) == "" {
		return nil, "", fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	cursorTS, cursorID, err := decodeAuditCursor(filter.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := normalizeQueryLimit(filter.Limit, MaxRuleInsightsExportLimit)
	scopeSet := toStringSet(filter.ScopeIDs)
	queryLower := strings.ToLower(strings.TrimSpace(filter.Query))

	s.auditMu.RLock()
	matched := make([]*RulesetAuditLogRecord, 0)
	for _, rows := range s.rulesetAuditLogs {
		for _, r := range rows {
			if r == nil || r.TenantID != filter.TenantID {
				continue
			}
			if !filter.IncludeTombstoned && r.TombstonedAt != nil {
				continue
			}
			if filter.ScopeType != "" && r.ScopeType != filter.ScopeType {
				continue
			}
			if len(scopeSet) > 0 {
				if _, ok := scopeSet[r.ScopeID]; !ok {
					continue
				}
			}
			if filter.ActorID != "" && r.ActorID != filter.ActorID {
				continue
			}
			if filter.RulesetID != "" && r.RulesetID != filter.RulesetID {
				continue
			}
			if filter.Action != "" && r.Action != filter.Action {
				continue
			}
			if filter.Since != nil && r.OccurredAt.Before(filter.Since.UTC()) {
				continue
			}
			if filter.Until != nil && r.OccurredAt.After(filter.Until.UTC()) {
				continue
			}
			if queryLower != "" && !configRecordMatchesFreeText(r, queryLower) {
				continue
			}
			matched = append(matched, cloneRulesetAuditLog(r))
		}
	}
	s.auditMu.RUnlock()

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].OccurredAt.Equal(matched[j].OccurredAt) {
			return matched[i].ID > matched[j].ID
		}
		return matched[i].OccurredAt.After(matched[j].OccurredAt)
	})

	if cursorID != "" {
		filtered := matched[:0]
		for _, r := range matched {
			if r.OccurredAt.Before(cursorTS) || (r.OccurredAt.Equal(cursorTS) && r.ID < cursorID) {
				filtered = append(filtered, r)
			}
		}
		matched = filtered
	}

	var nextCursor string
	if len(matched) > limit {
		matched = matched[:limit]
		last := matched[len(matched)-1]
		nextCursor = encodeAuditCursor(last.OccurredAt, last.ID)
	}
	return matched, nextCursor, nil
}

func configRecordMatchesFreeText(r *RulesetAuditLogRecord, queryLower string) bool {
	for _, c := range []string{r.ID, string(r.Action), r.ActorID, r.ScopeID, r.RulesetID, r.TraceID, string(r.AfterJSON)} {
		if c != "" && strings.Contains(strings.ToLower(c), queryLower) {
			return true
		}
	}
	return false
}

func (s *MemoryStore) GetRulesetAuditSnapshots(_ context.Context, tenantID string, refs []AuditRulesetRef) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage)
	if strings.TrimSpace(tenantID) == "" || len(refs) == 0 {
		return out, nil
	}
	wanted := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if strings.TrimSpace(ref.RulesetID) == "" || ref.PolicyVersion <= 0 {
			continue
		}
		wanted[RulesetSnapshotKey(ref.RulesetID, ref.PolicyVersion)] = struct{}{}
	}
	if len(wanted) == 0 {
		return out, nil
	}

	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	for _, rows := range s.rulesetAuditLogs {
		for _, r := range rows {
			if r == nil || r.TenantID != tenantID || len(r.AfterJSON) == 0 {
				continue
			}
			k := RulesetSnapshotKey(r.RulesetID, r.PolicyVersion)
			if _, need := wanted[k]; need {
				out[k] = append(json.RawMessage(nil), r.AfterJSON...)
			}
		}
	}
	return out, nil
}

func toStringSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

// --- PostgresStore AuditQueryStore implementation ---

func (s *PostgresStore) QueryRuleEvaluations(ctx context.Context, filter RuleEvaluationQueryFilter) ([]*RuleEvaluationRecord, string, error) {
	if strings.TrimSpace(filter.TenantID) == "" {
		return nil, "", fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	cursorTS, cursorID, err := decodeAuditCursor(filter.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := normalizeQueryLimit(filter.Limit, MaxRuleInsightsExportLimit)

	var (
		clauses []string
		args    []any
	)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	clauses = append(clauses, "tenant_id = "+addArg(filter.TenantID))
	if !filter.IncludeTombstoned {
		clauses = append(clauses, "tombstoned_at IS NULL")
	}

	switch {
	case len(filter.RepoIDs) > 0 && len(filter.OrgIDs) > 0:
		clauses = append(clauses, fmt.Sprintf("(repo_id = ANY(%s) OR org_id = ANY(%s))", addArg(filter.RepoIDs), addArg(filter.OrgIDs)))
	case len(filter.RepoIDs) > 0:
		clauses = append(clauses, "repo_id = ANY("+addArg(filter.RepoIDs)+")")
	case len(filter.OrgIDs) > 0:
		clauses = append(clauses, "org_id = ANY("+addArg(filter.OrgIDs)+")")
	}

	if filter.TargetCategory != "" {
		clauses = append(clauses, "target_category = "+addArg(string(filter.TargetCategory)))
	}
	if strings.TrimSpace(filter.TargetRef) != "" {
		want := strings.TrimSpace(filter.TargetRef)
		if strings.HasPrefix(want, "refs/") {
			clauses = append(clauses, "target_ref = "+addArg(want))
		} else {
			clauses = append(clauses, fmt.Sprintf("(target_ref = %s OR target_ref = %s OR target_ref = %s OR target_ref ILIKE %s)",
				addArg(want), addArg("refs/heads/"+want), addArg("refs/tags/"+want), addArg("%"+want+"%")))
		}
	}
	if filter.EventKind != "" {
		clauses = append(clauses, "event_kind = "+addArg(string(filter.EventKind)))
	}
	if filter.EnforcedResult != "" {
		clauses = append(clauses, "enforced_result = "+addArg(string(filter.EnforcedResult)))
	}
	if filter.ShadowResult != "" {
		clauses = append(clauses, "shadow_result = "+addArg(string(filter.ShadowResult)))
	}
	if filter.BypassUsed != nil {
		clauses = append(clauses, "bypass_used = "+addArg(*filter.BypassUsed))
	}
	if filter.ExemptUsed != nil {
		clauses = append(clauses, "exempt_used = "+addArg(*filter.ExemptUsed))
	}
	if strings.TrimSpace(filter.ActorID) != "" {
		clauses = append(clauses, "actor_id = "+addArg(strings.TrimSpace(filter.ActorID)))
	}
	if filter.ActorKind != "" {
		clauses = append(clauses, "actor_kind = "+addArg(string(filter.ActorKind)))
	}
	if filter.Since != nil {
		clauses = append(clauses, "occurred_at >= "+addArg(filter.Since.UTC()))
	}
	if filter.Until != nil {
		clauses = append(clauses, "occurred_at <= "+addArg(filter.Until.UTC()))
	}
	if strings.TrimSpace(filter.RulesetID) != "" {
		needle, _ := json.Marshal([]map[string]string{{"ruleset_id": strings.TrimSpace(filter.RulesetID)}})
		clauses = append(clauses, "(ruleset_results_json->'rulesets') @> "+addArg(string(needle))+"::jsonb")
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		pattern := "%" + q + "%"
		p := addArg(pattern)
		clauses = append(clauses, fmt.Sprintf(
			"(decision_id ILIKE %s OR target_ref ILIKE %s OR actor_id ILIKE %s OR evaluated_policy_digest ILIKE %s OR ruleset_results_json::text ILIKE %s)",
			p, p, p, p, p,
		))
	}
	if cursorID != "" {
		clauses = append(clauses, fmt.Sprintf("(occurred_at, id) < (%s, %s)", addArg(cursorTS), addArg(cursorID)))
	}

	limitPlaceholder := addArg(limit + 1)
	query := `
		SELECT
			tenant_id, id, org_id, repo_id, target_category, target_ref, event_kind,
			decision_id, source, pull_request_id, pr_number,
			base_commit_oid, head_commit_oid, merged_commit_oid,
			actor_id, actor_kind, pr_author_id, pr_initiator_id, last_pusher_id,
			enforced_result, shadow_result, bypass_used, exempt_used,
			evaluated_policy_digest, ruleset_results_json,
			chain_partition, chain_seq, prev_event_hash, event_hash,
			trace_id, occurred_at, tombstoned_at
		FROM gate.rule_evaluations
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY occurred_at DESC, id DESC
		LIMIT ` + limitPlaceholder

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	out := make([]*RuleEvaluationRecord, 0, limit)
	for rows.Next() {
		var r RuleEvaluationRecord
		var cat, kind, src, actorKind, enforced, shadow string
		var resultsRaw []byte
		var tomb sql.NullTime
		if err := rows.Scan(
			&r.TenantID, &r.ID, &r.OrgID, &r.RepoID, &cat, &r.TargetRef, &kind,
			&r.DecisionID, &src, &r.PullRequestID, &r.PRNumber,
			&r.BaseCommitOID, &r.HeadCommitOID, &r.MergedCommitOID,
			&r.ActorID, &actorKind, &r.PRAuthorID, &r.PRInitiatorID, &r.LastPusherID,
			&enforced, &shadow, &r.BypassUsed, &r.ExemptUsed,
			&r.EvaluatedPolicyDigest, &resultsRaw,
			&r.ChainPartition, &r.ChainSeq, &r.PrevEventHash, &r.EventHash,
			&r.TraceID, &r.OccurredAt, &tomb,
		); err != nil {
			return nil, "", err
		}
		r.TargetCategory = RulesetCategory(cat)
		r.EventKind = AuditEventKind(kind)
		r.Source = AuditSource(src)
		r.ActorKind = AuditActorKind(actorKind)
		r.EnforcedResult = AuditEnforcedResult(enforced)
		r.ShadowResult = ShadowResult(shadow)
		r.RulesetResultsJSON = json.RawMessage(resultsRaw)
		r.OccurredAt = r.OccurredAt.UTC()
		if tomb.Valid {
			t := tomb.Time.UTC()
			r.TombstonedAt = &t
		}
		out = append(out, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		nextCursor = encodeAuditCursor(last.OccurredAt, last.ID)
	}
	return out, nextCursor, nil
}

func (s *PostgresStore) QueryRulesetAuditLog(ctx context.Context, filter RulesetAuditLogQueryFilter) ([]*RulesetAuditLogRecord, string, error) {
	if strings.TrimSpace(filter.TenantID) == "" {
		return nil, "", fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	cursorTS, cursorID, err := decodeAuditCursor(filter.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := normalizeQueryLimit(filter.Limit, MaxRuleInsightsExportLimit)

	var (
		clauses []string
		args    []any
	)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	clauses = append(clauses, "tenant_id = "+addArg(filter.TenantID))
	if !filter.IncludeTombstoned {
		clauses = append(clauses, "tombstoned_at IS NULL")
	}
	if filter.ScopeType != "" {
		clauses = append(clauses, "scope_type = "+addArg(string(filter.ScopeType)))
	}
	if len(filter.ScopeIDs) > 0 {
		clauses = append(clauses, "scope_id = ANY("+addArg(filter.ScopeIDs)+")")
	}
	if strings.TrimSpace(filter.ActorID) != "" {
		clauses = append(clauses, "actor_id = "+addArg(strings.TrimSpace(filter.ActorID)))
	}
	if strings.TrimSpace(filter.RulesetID) != "" {
		clauses = append(clauses, "ruleset_id = "+addArg(strings.TrimSpace(filter.RulesetID)))
	}
	if filter.Action != "" {
		clauses = append(clauses, "action = "+addArg(string(filter.Action)))
	}
	if filter.Since != nil {
		clauses = append(clauses, "occurred_at >= "+addArg(filter.Since.UTC()))
	}
	if filter.Until != nil {
		clauses = append(clauses, "occurred_at <= "+addArg(filter.Until.UTC()))
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		p := addArg("%" + q + "%")
		clauses = append(clauses, fmt.Sprintf("(action ILIKE %s OR actor_id ILIKE %s OR ruleset_id ILIKE %s OR after_json::text ILIKE %s)", p, p, p, p))
	}
	if cursorID != "" {
		clauses = append(clauses, fmt.Sprintf("(occurred_at, id) < (%s, %s)", addArg(cursorTS), addArg(cursorID)))
	}

	limitPlaceholder := addArg(limit + 1)
	query := `
		SELECT
			tenant_id, id, action, actor_id, actor_kind,
			scope_type, scope_id, ruleset_id,
			before_json, after_json, policy_version, bundle_sha256, dedup_id,
			chain_seq, prev_event_hash, event_hash, trace_id, occurred_at, tombstoned_at
		FROM gate.ruleset_audit_log
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY occurred_at DESC, id DESC
		LIMIT ` + limitPlaceholder

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	out := make([]*RulesetAuditLogRecord, 0, limit)
	for rows.Next() {
		var r RulesetAuditLogRecord
		var action, actorKind, sType string
		var beforeRaw, afterRaw []byte
		var tomb sql.NullTime
		if err := rows.Scan(
			&r.TenantID, &r.ID, &action, &r.ActorID, &actorKind,
			&sType, &r.ScopeID, &r.RulesetID,
			&beforeRaw, &afterRaw, &r.PolicyVersion, &r.BundleSHA256, &r.DedupID,
			&r.ChainSeq, &r.PrevEventHash, &r.EventHash, &r.TraceID, &r.OccurredAt, &tomb,
		); err != nil {
			return nil, "", err
		}
		r.Action = AuditConfigAction(action)
		r.ActorKind = AuditActorKind(actorKind)
		r.ScopeType = RulesetScopeType(sType)
		r.BeforeJSON = json.RawMessage(beforeRaw)
		r.AfterJSON = json.RawMessage(afterRaw)
		r.OccurredAt = r.OccurredAt.UTC()
		if tomb.Valid {
			t := tomb.Time.UTC()
			r.TombstonedAt = &t
		}
		out = append(out, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		nextCursor = encodeAuditCursor(last.OccurredAt, last.ID)
	}
	return out, nextCursor, nil
}

// GetRulesetAuditSnapshots resolves versioned ruleset snapshots from gate.ruleset_audit_log.after_json
// in ONE batched UNNEST SQL query (zero N+1 queries).
func (s *PostgresStore) GetRulesetAuditSnapshots(ctx context.Context, tenantID string, refs []AuditRulesetRef) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage)
	if strings.TrimSpace(tenantID) == "" || len(refs) == 0 {
		return out, nil
	}
	seen := make(map[string]struct{}, len(refs))
	rulesetIDs := make([]string, 0, len(refs))
	versions := make([]int64, 0, len(refs))
	for _, ref := range refs {
		if strings.TrimSpace(ref.RulesetID) == "" || ref.PolicyVersion <= 0 {
			continue
		}
		k := RulesetSnapshotKey(ref.RulesetID, ref.PolicyVersion)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		rulesetIDs = append(rulesetIDs, ref.RulesetID)
		versions = append(versions, ref.PolicyVersion)
	}
	if len(rulesetIDs) == 0 {
		return out, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (l.ruleset_id, l.policy_version)
			l.ruleset_id, l.policy_version, l.after_json
		FROM gate.ruleset_audit_log l
		JOIN UNNEST($2::text[], $3::bigint[]) AS req(ruleset_id, policy_version)
		  ON l.ruleset_id = req.ruleset_id AND l.policy_version = req.policy_version
		WHERE l.tenant_id = $1
		ORDER BY l.ruleset_id, l.policy_version, l.occurred_at DESC`,
		tenantID, rulesetIDs, versions,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var rsID string
		var ver int64
		var raw []byte
		if err := rows.Scan(&rsID, &ver, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			out[RulesetSnapshotKey(rsID, ver)] = json.RawMessage(raw)
		}
	}
	return out, rows.Err()
}
