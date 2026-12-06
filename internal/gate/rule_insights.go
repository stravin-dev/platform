package gate

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// AuditViewAuthorizer checks server-side audit:view authorization for Rule Insights
// (ADR-0007 §4, platform-auth.md §4.10). Granted to scope admin/owner OR teams bound
// with audit:view (independent of Settings write access).
type AuditViewAuthorizer interface {
	CheckAuditView(ctx context.Context, tenantID, principalID string, scopeType RulesetScopeType, scopeID string) (bool, error)
}

// FuncAuditViewAuthorizer adapts a function to AuditViewAuthorizer.
type FuncAuditViewAuthorizer func(ctx context.Context, tenantID, principalID string, scopeType RulesetScopeType, scopeID string) (bool, error)

func (f FuncAuditViewAuthorizer) CheckAuditView(ctx context.Context, tenantID, principalID string, scopeType RulesetScopeType, scopeID string) (bool, error) {
	return f(ctx, tenantID, principalID, scopeType, scopeID)
}

// PrincipalFactAuditAuthorizer authorizes audit:view using stravin-auth's live principal
// resolution (audit_view_scopes + admin/owner roles) and optional ScopeAuthorizer fallback.
// Never trusts client-supplied role headers.
type PrincipalFactAuditAuthorizer struct {
	principals PrincipalFactProvider
	scopeAuth  ScopeAuthorizer
	repoDir    RepoDirectory
}

// NewPrincipalFactAuditAuthorizer builds an AuditViewAuthorizer backed by server-side providers.
func NewPrincipalFactAuditAuthorizer(
	principals PrincipalFactProvider,
	scopeAuth ScopeAuthorizer,
	repoDir RepoDirectory,
) *PrincipalFactAuditAuthorizer {
	return &PrincipalFactAuditAuthorizer{
		principals: principals,
		scopeAuth:  scopeAuth,
		repoDir:    repoDir,
	}
}

func (a *PrincipalFactAuditAuthorizer) CheckAuditView(ctx context.Context, tenantID, principalID string, scopeType RulesetScopeType, scopeID string) (bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	principalID = strings.TrimSpace(principalID)
	scopeID = strings.TrimSpace(scopeID)
	if tenantID == "" || principalID == "" || scopeID == "" {
		return false, nil
	}

	// 1. Check live PrincipalFactProvider (audit_view_scopes covers auditor team bindings
	//    AND admin/owner roles without requiring Settings write access).
	if a.principals != nil {
		allowedScopes := map[string]struct{}{scopeID: {}}
		var (
			facts map[string]PrincipalFact
			err   error
		)
		if scopeType == RulesetScopeOrg {
			if a.repoDir != nil {
				if ancestors, ancErr := a.repoDir.GetOrgAncestors(ctx, tenantID, scopeID); ancErr == nil {
					for _, anc := range ancestors {
						if anc.OrgID != "" {
							allowedScopes[anc.OrgID] = struct{}{}
						}
					}
				}
			}
			if orgProvider, ok := a.principals.(OrgPrincipalFactProvider); ok {
				var orgAncestors []string
				orgAncestors, facts, err = orgProvider.ResolvePrincipalsForOrg(ctx, tenantID, scopeID, []string{principalID})
				if err == nil {
					for _, ancID := range orgAncestors {
						if trimmed := strings.TrimSpace(ancID); trimmed != "" {
							allowedScopes[trimmed] = struct{}{}
						}
					}
				}
			} else {
				probeRepoID := scopeID
				if a.repoDir != nil {
					if repos, repoErr := a.repoDir.ListReposInOrgSubtree(ctx, tenantID, scopeID); repoErr == nil && len(repos) > 0 {
						probeRepoID = repos[0].RepoID
					}
				}
				facts, err = a.principals.ResolvePrincipalsForRepo(ctx, tenantID, probeRepoID, []string{principalID})
			}
		} else {
			if a.repoDir != nil {
				if meta, metaErr := a.repoDir.GetRepoMetadata(ctx, tenantID, scopeID); metaErr == nil && meta != nil {
					if meta.OrgID != "" {
						allowedScopes[meta.OrgID] = struct{}{}
					}
					for _, anc := range meta.OrgAncestors {
						if anc.OrgID != "" {
							allowedScopes[anc.OrgID] = struct{}{}
						}
					}
				}
			}
			facts, err = a.principals.ResolvePrincipalsForRepo(ctx, tenantID, scopeID, []string{principalID})
		}

		if err == nil {
			if fact, ok := facts[principalID]; ok {
				for _, ancID := range fact.OrgAncestorIDs {
					if trimmed := strings.TrimSpace(ancID); trimmed != "" {
						allowedScopes[trimmed] = struct{}{}
					}
				}
				for _, s := range fact.AuditViewScopes {
					if _, match := allowedScopes[strings.TrimSpace(s)]; match {
						return true, nil
					}
				}
				if scopeType == RulesetScopeRepo && roleAtLeastAdmin(fact.RepoRole) {
					return true, nil
				}
				for orgID, role := range fact.OrgRoles {
					if _, match := allowedScopes[orgID]; match && roleAtLeastAdmin(role) {
						return true, nil
					}
				}
			}
		}
	}

	// 2. ScopeAuthorizer fallback: org/repo admin or owner automatically has audit:view.
	if a.scopeAuth != nil {
		if scopeType == RulesetScopeOrg {
			return a.scopeAuth.CheckOrgRole(ctx, tenantID, principalID, scopeID, rbac.RoleAdmin)
		}
		return a.scopeAuth.CheckRepoRole(ctx, tenantID, principalID, scopeID, rbac.RoleAdmin)
	}
	return false, nil
}

func roleAtLeastAdmin(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case rbac.RoleAdmin, rbac.RoleOwner:
		return true
	default:
		return false
	}
}

// EnrichedAuditRulesetRef joins a normalized AuditRulesetRef with its versioned snapshot from gate.ruleset_audit_log.
type EnrichedAuditRulesetRef struct {
	RulesetID     string             `json:"ruleset_id"`
	PolicyVersion int64              `json:"policy_version"`
	Enforcement   RulesetEnforcement `json:"enforcement"`
	Name          string             `json:"name,omitempty"`
	ScopeType     RulesetScopeType   `json:"scope_type,omitempty"`
	ScopeID       string             `json:"scope_id,omitempty"`
	Snapshot      json.RawMessage    `json:"snapshot,omitempty"`
}

// RuleInsightEntry is the enriched API view of a chained gate.rule_evaluations row (ADR-0007 §4.1).
type RuleInsightEntry struct {
	ID                    string                    `json:"id"`
	TenantID              string                    `json:"tenant_id"`
	OrgID                 string                    `json:"org_id"`
	RepoID                string                    `json:"repo_id"`
	TargetCategory        RulesetCategory           `json:"target_category"`
	TargetRef             string                    `json:"target_ref"`
	EventKind             AuditEventKind            `json:"event_kind"`
	DecisionID            string                    `json:"decision_id"`
	Source                AuditSource               `json:"source"`
	PullRequestID         string                    `json:"pull_request_id,omitempty"`
	PRNumber              int64                     `json:"pr_number,omitempty"`
	BaseCommitOID         string                    `json:"base_commit_oid,omitempty"`
	HeadCommitOID         string                    `json:"head_commit_oid,omitempty"`
	MergedCommitOID       string                    `json:"merged_commit_oid,omitempty"`
	ActorID               string                    `json:"actor_id"`
	ActorKind             AuditActorKind            `json:"actor_kind"`
	PRAuthorID            string                    `json:"pr_author_id,omitempty"`
	PRInitiatorID         string                    `json:"pr_initiator_id,omitempty"`
	LastPusherID          string                    `json:"last_pusher_id,omitempty"`
	EnforcedResult        AuditEnforcedResult       `json:"enforced_result"`
	ShadowResult          ShadowResult              `json:"shadow_result"`
	BypassUsed            bool                      `json:"bypass_used"`
	ExemptUsed            bool                      `json:"exempt_used"`
	EvaluatedPolicyDigest string                    `json:"evaluated_policy_digest,omitempty"`
	PolicyDigestShort     string                    `json:"policy_digest_short,omitempty"`
	Rulesets              []EnrichedAuditRulesetRef `json:"rulesets"`
	RuleOutcomes          []AuditRuleOutcome        `json:"rule_outcomes"`
	BundleSHA256          []string                  `json:"bundle_sha256,omitempty"`
	DeferredRuleIDs       []string                  `json:"deferred_rule_ids,omitempty"`
	CoalescedCount        uint32                    `json:"coalesced_count,omitempty"`
	CodeownersFileChanged bool                      `json:"codeowners_file_changed,omitempty"`
	ChainPartition        int16                     `json:"chain_partition"`
	ChainSeq              int64                     `json:"chain_seq"`
	PrevEventHash         string                    `json:"prev_event_hash"`
	EventHash             string                    `json:"event_hash"`
	TraceID               string                    `json:"trace_id,omitempty"`
	OccurredAt            time.Time                 `json:"occurred_at"`
}

// ChainVerificationStatus reports live verifier status for the queried scope (ADR-0007 §4.3, UI §4).
type ChainVerificationStatus struct {
	Status         string     `json:"status"` // verified | failed | unverified
	Verified       bool       `json:"verified"`
	LastVerifiedAt *time.Time `json:"last_verified_at,omitempty"`
	CheckpointID   string     `json:"checkpoint_id,omitempty"`
	MerkleRoot     string     `json:"merkle_root,omitempty"`
	ChainsTotal    int        `json:"chains_total"`
	ChainsVerified int        `json:"chains_verified"`
	FailureReason  string     `json:"failure_reason,omitempty"`
}

// RuleInsightsResponse is the cursor-paginated response for GET /v1/{scope}/rule-insights.
type RuleInsightsResponse struct {
	ScopeType     RulesetScopeType         `json:"scope_type"`
	ScopeID       string                   `json:"scope_id"`
	View          string                   `json:"view"` // evaluations | config_changes
	Entries       []RuleInsightEntry       `json:"entries"`
	ConfigChanges []*RulesetAuditLogRecord `json:"config_changes,omitempty"`
	NextCursor    string                   `json:"next_cursor,omitempty"`
	Verification  ChainVerificationStatus  `json:"verification"`
	GeneratedAt   time.Time                `json:"generated_at"`
}

// RuleInsightsExportEnvelope wraps compliance JSON exports with full-chain verification metadata.
type RuleInsightsExportEnvelope struct {
	ExportedAt       time.Time                `json:"exported_at"`
	TenantID         string                   `json:"tenant_id"`
	ScopeType        RulesetScopeType         `json:"scope_type"`
	ScopeID          string                   `json:"scope_id"`
	Format           string                   `json:"format"`
	TotalEntries     int                      `json:"total_entries"`
	Verification     ChainVerificationStatus  `json:"verification"`
	FullVerification *AuditVerificationReport `json:"full_verification,omitempty"`
	Entries          []RuleInsightEntry       `json:"entries"`
	ConfigChanges    []*RulesetAuditLogRecord `json:"config_changes,omitempty"`
}

// RuleInsightsInput carries parsed filter parameters for QueryRuleInsights and ExportRuleInsights.
type RuleInsightsInput struct {
	ScopeType      RulesetScopeType
	ScopeID        string
	View           string // evaluations (default) | config_changes
	TargetCategory RulesetCategory
	TargetRef      string
	EventKind      AuditEventKind
	EnforcedResult AuditEnforcedResult
	ShadowResult   ShadowResult
	RulesetID      string
	BypassUsed     *bool
	ExemptUsed     *bool
	ActorID        string
	ActorKind      AuditActorKind
	Query          string
	Since          *time.Time
	Until          *time.Time
	Cursor         string
	Limit          int
}

// ShortPolicyDigest formats an evaluated_policy_digest as epd_<first 12 hex chars> per ADR-0007 §7.3.
func ShortPolicyDigest(digest string) string {
	d := strings.TrimSpace(digest)
	if d == "" {
		return ""
	}
	hexPart := strings.TrimPrefix(d, "epd_")
	if len(hexPart) > 12 {
		hexPart = hexPart[:12]
	}
	return "epd_" + hexPart
}

func (s *Service) resolveScopeTargets(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) (repoIDs, orgIDs []string, err error) {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return nil, nil, fmt.Errorf("%w: scope_id is required", ErrInvalidArgument)
	}
	if scopeType == RulesetScopeRepo {
		return []string{scopeID}, nil, nil
	}
	if scopeType != RulesetScopeOrg {
		return nil, nil, fmt.Errorf("%w: unsupported scope_type %q", ErrInvalidArgument, scopeType)
	}

	orgSet := map[string]struct{}{scopeID: {}}
	orgIDs = []string{scopeID}
	if s.repoDir != nil {
		repos, listErr := s.repoDir.ListReposInOrgSubtree(ctx, tenantID, scopeID)
		if listErr != nil {
			return nil, nil, listErr
		}
		for _, r := range repos {
			if r.RepoID != "" {
				repoIDs = append(repoIDs, r.RepoID)
			}
			if r.OrgID != "" {
				if _, seen := orgSet[r.OrgID]; !seen {
					orgSet[r.OrgID] = struct{}{}
					orgIDs = append(orgIDs, r.OrgID)
				}
			}
		}
	}
	return repoIDs, orgIDs, nil
}

// QueryRuleInsights returns filtered, cursor-paginated Rule Insights entries (joined with
// versioned gate.ruleset_audit_log snapshots) plus live chain-integrity verification metadata.
func (s *Service) QueryRuleInsights(ctx context.Context, in RuleInsightsInput) (*RuleInsightsResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	queryStore, ok := s.store.(AuditQueryStore)
	if !ok {
		return nil, fmt.Errorf("%w: store does not support audit queries", ErrInvalidState)
	}
	repoIDs, orgIDs, err := s.resolveScopeTargets(ctx, tenantID, in.ScopeType, in.ScopeID)
	if err != nil {
		return nil, err
	}

	view := strings.ToLower(strings.TrimSpace(in.View))
	if view == "" {
		view = "evaluations"
	}
	if view != "evaluations" && view != "config_changes" {
		return nil, fmt.Errorf("%w: unsupported view %q", ErrInvalidArgument, view)
	}

	limit := normalizeQueryLimit(in.Limit, MaxRuleInsightsLimit)
	verification := s.computeChainVerificationStatus(ctx, tenantID, in.ScopeType, in.ScopeID, repoIDs, orgIDs)

	resp := &RuleInsightsResponse{
		ScopeType:    in.ScopeType,
		ScopeID:      in.ScopeID,
		View:         view,
		Entries:      []RuleInsightEntry{},
		Verification: verification,
		GeneratedAt:  s.now().UTC(),
	}

	if view == "config_changes" {
		scopeIDs := repoIDs
		scopeFilterType := RulesetScopeRepo
		if in.ScopeType == RulesetScopeOrg {
			scopeFilterType = ""
			scopeIDs = append(append([]string(nil), orgIDs...), repoIDs...)
		}
		logs, nextCursor, qErr := queryStore.QueryRulesetAuditLog(ctx, RulesetAuditLogQueryFilter{
			TenantID:  tenantID,
			ScopeType: scopeFilterType,
			ScopeIDs:  scopeIDs,
			ActorID:   in.ActorID,
			RulesetID: in.RulesetID,
			Query:     in.Query,
			Since:     in.Since,
			Until:     in.Until,
			Cursor:    in.Cursor,
			Limit:     limit,
		})
		if qErr != nil {
			return nil, qErr
		}
		if logs == nil {
			logs = []*RulesetAuditLogRecord{}
		}
		resp.ConfigChanges = logs
		resp.NextCursor = nextCursor
		return resp, nil
	}

	records, nextCursor, err := queryStore.QueryRuleEvaluations(ctx, RuleEvaluationQueryFilter{
		TenantID:       tenantID,
		RepoIDs:        repoIDs,
		OrgIDs:         orgIDs,
		TargetCategory: in.TargetCategory,
		TargetRef:      in.TargetRef,
		EventKind:      in.EventKind,
		EnforcedResult: in.EnforcedResult,
		ShadowResult:   in.ShadowResult,
		RulesetID:      in.RulesetID,
		BypassUsed:     in.BypassUsed,
		ExemptUsed:     in.ExemptUsed,
		ActorID:        in.ActorID,
		ActorKind:      in.ActorKind,
		Query:          in.Query,
		Since:          in.Since,
		Until:          in.Until,
		Cursor:         in.Cursor,
		Limit:          limit,
	})
	if err != nil {
		return nil, err
	}

	entries, err := enrichRuleInsightEntries(ctx, queryStore, tenantID, records)
	if err != nil {
		return nil, err
	}
	resp.Entries = entries
	resp.NextCursor = nextCursor
	return resp, nil
}

// ExportRuleInsights produces a compliance export in "json" or "csv" format with full-chain
// verification metadata (running full-genesis verification when AuditVerifier is configured).
func (s *Service) ExportRuleInsights(ctx context.Context, in RuleInsightsInput, format string) ([]byte, string, *ChainVerificationStatus, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "csv" {
		return nil, "", nil, fmt.Errorf("%w: unsupported export format %q (expected csv or json)", ErrInvalidArgument, format)
	}

	queryStore, ok := s.store.(AuditQueryStore)
	if !ok {
		return nil, "", nil, fmt.Errorf("%w: store does not support audit queries", ErrInvalidState)
	}
	repoIDs, orgIDs, err := s.resolveScopeTargets(ctx, tenantID, in.ScopeType, in.ScopeID)
	if err != nil {
		return nil, "", nil, err
	}

	limit := normalizeQueryLimit(in.Limit, MaxRuleInsightsExportLimit)
	if in.Limit <= 0 {
		limit = MaxRuleInsightsExportLimit
	}

	records, _, err := queryStore.QueryRuleEvaluations(ctx, RuleEvaluationQueryFilter{
		TenantID:       tenantID,
		RepoIDs:        repoIDs,
		OrgIDs:         orgIDs,
		TargetCategory: in.TargetCategory,
		TargetRef:      in.TargetRef,
		EventKind:      in.EventKind,
		EnforcedResult: in.EnforcedResult,
		ShadowResult:   in.ShadowResult,
		RulesetID:      in.RulesetID,
		BypassUsed:     in.BypassUsed,
		ExemptUsed:     in.ExemptUsed,
		ActorID:        in.ActorID,
		ActorKind:      in.ActorKind,
		Query:          in.Query,
		Since:          in.Since,
		Until:          in.Until,
		Limit:          limit,
	})
	if err != nil {
		return nil, "", nil, err
	}
	entries, err := enrichRuleInsightEntries(ctx, queryStore, tenantID, records)
	if err != nil {
		return nil, "", nil, err
	}

	verification := s.computeChainVerificationStatus(ctx, tenantID, in.ScopeType, in.ScopeID, repoIDs, orgIDs)
	var fullReport *AuditVerificationReport
	if s.auditVerifier != nil {
		rep, vErr := s.auditVerifier.VerifyTenantFromGenesis(ctx, tenantID)
		if vErr == nil && rep != nil {
			fullReport = rep
			verifiedAt := rep.VerifiedAt.UTC()
			verification.LastVerifiedAt = &verifiedAt
			if rep.CheckpointID != "" {
				verification.CheckpointID = rep.CheckpointID
			}
			if rep.MerkleRoot != "" {
				verification.MerkleRoot = rep.MerkleRoot
			}
			verification.ChainsTotal = rep.ChainsChecked
			if rep.Passed && rep.CheckpointID != "" {
				verification.Status = "verified"
				verification.Verified = true
				verification.ChainsVerified = rep.ChainsChecked
				verification.FailureReason = ""
			} else if !rep.Passed {
				verification.Status = "failed"
				verification.Verified = false
				if len(rep.Failures) > 0 {
					verification.FailureReason = rep.Failures[0].Reason
				}
			}
		}
	}

	if format == "csv" {
		csvBytes, csvErr := encodeRuleInsightsCSV(entries, verification)
		if csvErr != nil {
			return nil, "", nil, csvErr
		}
		return csvBytes, "text/csv; charset=utf-8", &verification, nil
	}

	envelope := RuleInsightsExportEnvelope{
		ExportedAt:       s.now().UTC(),
		TenantID:         tenantID,
		ScopeType:        in.ScopeType,
		ScopeID:          in.ScopeID,
		Format:           "json",
		TotalEntries:     len(entries),
		Verification:     verification,
		FullVerification: fullReport,
		Entries:          entries,
	}
	jsonBytes, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return nil, "", nil, err
	}
	return jsonBytes, "application/json; charset=utf-8", &verification, nil
}

func (s *Service) computeChainVerificationStatus(
	ctx context.Context,
	tenantID string,
	scopeType RulesetScopeType,
	scopeID string,
	repoIDs, orgIDs []string,
) ChainVerificationStatus {
	status := ChainVerificationStatus{
		Status:   "unverified",
		Verified: false,
	}
	auditStore, ok := s.store.(AuditStore)
	if !ok {
		return status
	}

	var heads []*AuditChainHead
	if scopeType == RulesetScopeRepo {
		if h, err := auditStore.ListAuditChainHeads(ctx, tenantID, AuditTableRuleEvaluations, scopeID); err == nil {
			heads = append(heads, h...)
		}
	} else {
		allHeads, err := auditStore.ListAuditChainHeads(ctx, tenantID, "", "")
		if err == nil {
			repoSet := toStringSet(repoIDs)
			orgSet := toStringSet(orgIDs)
			for _, h := range allHeads {
				switch h.TableName {
				case AuditTableRuleEvaluations:
					if len(repoSet) == 0 {
						heads = append(heads, h)
					} else if _, ok := repoSet[h.ScopeID]; ok {
						heads = append(heads, h)
					}
				case AuditTableRulesetAuditLog:
					if _, ok := orgSet[h.ScopeID]; ok {
						heads = append(heads, h)
					}
				}
			}
		}
	}

	status.ChainsTotal = len(heads)
	if len(heads) == 0 {
		return status
	}

	var latestVerifiedAt *time.Time
	var checkpointID string
	for _, h := range heads {
		if h.LastVerifiedAt != nil && h.LastCheckpointID != "" {
			status.ChainsVerified++
			if latestVerifiedAt == nil || h.LastVerifiedAt.After(*latestVerifiedAt) {
				t := h.LastVerifiedAt.UTC()
				latestVerifiedAt = &t
				checkpointID = h.LastCheckpointID
			}
		}
	}
	status.LastVerifiedAt = latestVerifiedAt
	status.CheckpointID = checkpointID
	if status.ChainsVerified == status.ChainsTotal && status.ChainsTotal > 0 {
		status.Status = "verified"
		status.Verified = true
	}
	return status
}

func enrichRuleInsightEntries(
	ctx context.Context,
	store AuditQueryStore,
	tenantID string,
	records []*RuleEvaluationRecord,
) ([]RuleInsightEntry, error) {
	if len(records) == 0 {
		return []RuleInsightEntry{}, nil
	}

	parsedList := make([]NormalizedRulesetResults, len(records))
	allRefs := make([]AuditRulesetRef, 0)
	for i, r := range records {
		if len(r.RulesetResultsJSON) > 0 {
			_ = json.Unmarshal(r.RulesetResultsJSON, &parsedList[i])
			allRefs = append(allRefs, parsedList[i].Rulesets...)
		}
	}

	snapshots, err := store.GetRulesetAuditSnapshots(ctx, tenantID, allRefs)
	if err != nil {
		return nil, err
	}

	entries := make([]RuleInsightEntry, len(records))
	for i, r := range records {
		parsed := parsedList[i]
		enrichedRulesets := make([]EnrichedAuditRulesetRef, 0, len(parsed.Rulesets))
		for _, ref := range parsed.Rulesets {
			item := EnrichedAuditRulesetRef{
				RulesetID:     ref.RulesetID,
				PolicyVersion: ref.PolicyVersion,
				Enforcement:   ref.Enforcement,
			}
			if snap, ok := snapshots[RulesetSnapshotKey(ref.RulesetID, ref.PolicyVersion)]; ok && len(snap) > 0 {
				item.Snapshot = snap
				var meta struct {
					Name      string           `json:"name"`
					ScopeType RulesetScopeType `json:"scope_type"`
					ScopeID   string           `json:"scope_id"`
				}
				if json.Unmarshal(snap, &meta) == nil {
					item.Name = meta.Name
					item.ScopeType = meta.ScopeType
					item.ScopeID = meta.ScopeID
				}
			}
			enrichedRulesets = append(enrichedRulesets, item)
		}
		outcomes := parsed.RuleOutcomes
		if outcomes == nil {
			outcomes = []AuditRuleOutcome{}
		}
		entries[i] = RuleInsightEntry{
			ID:                    r.ID,
			TenantID:              r.TenantID,
			OrgID:                 r.OrgID,
			RepoID:                r.RepoID,
			TargetCategory:        r.TargetCategory,
			TargetRef:             r.TargetRef,
			EventKind:             r.EventKind,
			DecisionID:            r.DecisionID,
			Source:                r.Source,
			PullRequestID:         r.PullRequestID,
			PRNumber:              r.PRNumber,
			BaseCommitOID:         r.BaseCommitOID,
			HeadCommitOID:         r.HeadCommitOID,
			MergedCommitOID:       r.MergedCommitOID,
			ActorID:               r.ActorID,
			ActorKind:             r.ActorKind,
			PRAuthorID:            r.PRAuthorID,
			PRInitiatorID:         r.PRInitiatorID,
			LastPusherID:          r.LastPusherID,
			EnforcedResult:        r.EnforcedResult,
			ShadowResult:          r.ShadowResult,
			BypassUsed:            r.BypassUsed,
			ExemptUsed:            r.ExemptUsed,
			EvaluatedPolicyDigest: r.EvaluatedPolicyDigest,
			PolicyDigestShort:     ShortPolicyDigest(r.EvaluatedPolicyDigest),
			Rulesets:              enrichedRulesets,
			RuleOutcomes:          outcomes,
			BundleSHA256:          parsed.BundleSHA256,
			DeferredRuleIDs:       parsed.DeferredRuleIDs,
			CoalescedCount:        parsed.CoalescedCount,
			CodeownersFileChanged: parsed.CodeownersFileChanged,
			ChainPartition:        r.ChainPartition,
			ChainSeq:              r.ChainSeq,
			PrevEventHash:         r.PrevEventHash,
			EventHash:             r.EventHash,
			TraceID:               r.TraceID,
			OccurredAt:            r.OccurredAt.UTC(),
		}
	}
	return entries, nil
}

func encodeRuleInsightsCSV(entries []RuleInsightEntry, verification ChainVerificationStatus) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	lastVerified := ""
	if verification.LastVerifiedAt != nil {
		lastVerified = verification.LastVerifiedAt.UTC().Format(time.RFC3339)
	}

	header := []string{
		"occurred_at",
		"id",
		"decision_id",
		"org_id",
		"repo_id",
		"target_category",
		"target_ref",
		"event_kind",
		"enforced_result",
		"shadow_result",
		"bypass_used",
		"exempt_used",
		"actor_id",
		"actor_kind",
		"pr_number",
		"head_commit_oid",
		"merged_commit_oid",
		"evaluated_policy_digest",
		"ruleset_ids",
		"bypass_reasons",
		"chain_partition",
		"chain_seq",
		"event_hash",
		"prev_event_hash",
		"trace_id",
		"verification_status",
		"checkpoint_id",
		"last_verified_at",
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	for _, e := range entries {
		rsIDs := make([]string, 0, len(e.Rulesets))
		for _, rs := range e.Rulesets {
			rsIDs = append(rsIDs, fmt.Sprintf("%s@v%d", rs.RulesetID, rs.PolicyVersion))
		}
		reasons := make([]string, 0)
		for _, ro := range e.RuleOutcomes {
			if strings.TrimSpace(ro.BypassReason) != "" {
				reasons = append(reasons, ro.BypassReason)
			}
		}
		row := []string{
			e.OccurredAt.UTC().Format(time.RFC3339),
			sanitizeCSVCell(e.ID),
			sanitizeCSVCell(e.DecisionID),
			sanitizeCSVCell(e.OrgID),
			sanitizeCSVCell(e.RepoID),
			string(e.TargetCategory),
			sanitizeCSVCell(e.TargetRef),
			string(e.EventKind),
			string(e.EnforcedResult),
			string(e.ShadowResult),
			strconv.FormatBool(e.BypassUsed),
			strconv.FormatBool(e.ExemptUsed),
			sanitizeCSVCell(e.ActorID),
			string(e.ActorKind),
			strconv.FormatInt(e.PRNumber, 10),
			e.HeadCommitOID,
			e.MergedCommitOID,
			e.EvaluatedPolicyDigest,
			sanitizeCSVCell(strings.Join(rsIDs, ";")),
			sanitizeCSVCell(strings.Join(reasons, " | ")),
			strconv.Itoa(int(e.ChainPartition)),
			strconv.FormatInt(e.ChainSeq, 10),
			e.EventHash,
			e.PrevEventHash,
			sanitizeCSVCell(e.TraceID),
			verification.Status,
			verification.CheckpointID,
			lastVerified,
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sanitizeCSVCell mitigates spreadsheet formula injection (=, +, -, @, tab, CR) on untrusted strings.
func sanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}
