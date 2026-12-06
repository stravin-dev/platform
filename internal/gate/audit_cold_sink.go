package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ColdAuditEntry captures one routine pass routed to the cold Parquet audit sink.
type ColdAuditEntry struct {
	ObjectKey string
	Record    *RuleEvaluationRecord
}

// MemoryColdAuditSink is an in-memory ColdAuditSink for tests and local development.
type MemoryColdAuditSink struct {
	mu      sync.RWMutex
	entries []ColdAuditEntry
	err     error
}

// NewMemoryColdAuditSink initializes an empty MemoryColdAuditSink.
func NewMemoryColdAuditSink() *MemoryColdAuditSink {
	return &MemoryColdAuditSink{}
}

// SetError injects a write error for failure-path testing.
func (s *MemoryColdAuditSink) SetError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// WriteRoutinePass records the routine pass under its date-partitioned Parquet key.
func (s *MemoryColdAuditSink) WriteRoutinePass(_ context.Context, record *RuleEvaluationRecord) error {
	if record == nil {
		return fmt.Errorf("%w: nil record", ErrInvalidArgument)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	key := ColdAuditObjectKey(record.TenantID, record.OccurredAt, record.ID)
	s.entries = append(s.entries, ColdAuditEntry{
		ObjectKey: key,
		Record:    cloneRuleEvaluation(record),
	})
	return nil
}

// Entries returns a copy of all cold-routed audit entries.
func (s *MemoryColdAuditSink) Entries() []ColdAuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ColdAuditEntry, len(s.entries))
	for i, e := range s.entries {
		out[i] = ColdAuditEntry{
			ObjectKey: e.ObjectKey,
			Record:    cloneRuleEvaluation(e.Record),
		}
	}
	return out
}

// IsRoutineUnprotectedPass returns true iff the Core hook verdict is an accepted write
// to an unprotected ref with no non-routine outcomes (ADR-0007 §4.1 persistence tiers).
func IsRoutineUnprotectedPass(v HookVerdictRecord) bool {
	if v.ProtectedRef {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(v.Decision), "ALLOW") {
		return false
	}
	if len(v.DeferredRuleIDs) > 0 {
		return false
	}
	for _, o := range v.RuleOutcomes {
		res := strings.ToUpper(strings.TrimSpace(o.Result))
		switch res {
		case "PASS", "PASSED", "EVALUATE_PASSED", "":
			continue
		default:
			// FAIL, BYPASSED, EXEMPT, DEFERRED, EVALUATE_FAILED are non-routine.
			return false
		}
	}
	return true
}

// HookVerdictToRuleEvaluation normalizes a Core HookVerdictRecord into a RuleEvaluationRecord.
func HookVerdictToRuleEvaluation(v HookVerdictRecord, eventID string) (*RuleEvaluationRecord, error) {
	tenantID := strings.TrimSpace(v.TenantID)
	repoID := strings.TrimSpace(v.RepoID)
	if tenantID == "" || repoID == "" {
		return nil, fmt.Errorf("%w: hook verdict requires tenant_id and repo_id", ErrInvalidArgument)
	}
	if strings.TrimSpace(eventID) == "" {
		return nil, fmt.Errorf("%w: event_id is required", ErrInvalidArgument)
	}
	occurredAt := v.OccurredAt.UTC().Truncate(time.Microsecond)
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC().Truncate(time.Microsecond)
	}

	targetRef := ""
	baseOID := ""
	headOID := ""
	if len(v.Updates) > 0 {
		targetRef = v.Updates[0].RefName
		baseOID = v.Updates[0].OldOID
		headOID = v.Updates[0].NewOID
	}

	category := RulesetCategoryBranch
	if strings.HasPrefix(targetRef, "refs/tags/") {
		category = RulesetCategoryTag
	}

	eventKind := classifyHookVerdictEventKind(v, targetRef)
	enforced, shadow, bypassUsed, exemptUsed := classifyHookVerdictResults(v)

	decisionID := strings.TrimSpace(v.DecisionID)
	if decisionID == "" {
		decisionID = strings.TrimSpace(v.VerdictID)
	}
	if decisionID == "" {
		decisionID = eventID
	}

	resultsPayload := NormalizedRulesetResults{
		Rulesets:        v.Rulesets,
		RuleOutcomes:    v.RuleOutcomes,
		BundleSHA256:    v.BundleSHA256,
		DeferredRuleIDs: v.DeferredRuleIDs,
		CoalescedCount:  v.CoalescedCount,
	}
	if resultsPayload.Rulesets == nil {
		resultsPayload.Rulesets = []AuditRulesetRef{}
	}
	if resultsPayload.RuleOutcomes == nil {
		resultsPayload.RuleOutcomes = []AuditRuleOutcome{}
	}
	rawResults, err := CanonicalizeValue(resultsPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal hook verdict ruleset_results_json: %w", err)
	}

	mergedOID := ""
	if strings.EqualFold(strings.TrimSpace(v.Decision), "ALLOW") {
		mergedOID = headOID
	}

	return &RuleEvaluationRecord{
		TenantID:           tenantID,
		ID:                 eventID,
		OrgID:              strings.TrimSpace(v.OrgID),
		RepoID:             repoID,
		TargetCategory:     category,
		TargetRef:          targetRef,
		EventKind:          eventKind,
		DecisionID:         decisionID,
		Source:             AuditSourceCore,
		BaseCommitOID:      baseOID,
		HeadCommitOID:      headOID,
		MergedCommitOID:    mergedOID,
		ActorID:            strings.TrimSpace(v.ActorID),
		ActorKind:          NormalizeActorKind(v.ActorKind),
		LastPusherID:       strings.TrimSpace(v.ActorID),
		EnforcedResult:     enforced,
		ShadowResult:       shadow,
		BypassUsed:         bypassUsed,
		ExemptUsed:         exemptUsed,
		RulesetResultsJSON: json.RawMessage(rawResults),
		ChainPartition:     ChainPartitionForEventID(eventID),
		TraceID:            strings.TrimSpace(v.TraceID),
		OccurredAt:         occurredAt,
	}, nil
}

func classifyHookVerdictEventKind(v HookVerdictRecord, targetRef string) AuditEventKind {
	if strings.EqualFold(strings.TrimSpace(v.Decision), "REJECT") {
		return AuditEventPushRejected
	}
	switch strings.ToLower(strings.TrimSpace(v.Operation)) {
	case "delete_ref":
		return AuditEventRefDelete
	case "web_commit":
		return AuditEventWebCommit
	default:
		if strings.HasPrefix(targetRef, "refs/tags/") {
			return AuditEventTagPush
		}
		return AuditEventDirectPush
	}
}

func classifyHookVerdictResults(v HookVerdictRecord) (AuditEnforcedResult, ShadowResult, bool, bool) {
	var enforced AuditEnforcedResult
	shadow := ShadowResultNone
	var bypassUsed, exemptUsed, hasFail, hasDeferred bool

	if strings.EqualFold(strings.TrimSpace(v.Decision), "REJECT") {
		hasFail = true
	}
	if len(v.DeferredRuleIDs) > 0 {
		hasDeferred = true
	}

	for _, o := range v.RuleOutcomes {
		switch strings.ToUpper(strings.TrimSpace(o.Result)) {
		case "FAIL", "FAILED":
			hasFail = true
		case "BYPASSED":
			bypassUsed = true
		case "EXEMPT":
			exemptUsed = true
		case "DEFERRED":
			hasDeferred = true
		case "EVALUATE_FAILED":
			shadow = ShadowResultEvaluateFailed
		case "EVALUATE_PASSED":
			if shadow == ShadowResultNone {
				shadow = ShadowResultEvaluatePassed
			}
		}
	}

	switch {
	case hasFail:
		enforced = AuditEnforcedFailed
	case hasDeferred:
		enforced = AuditEnforcedDeferred
	case bypassUsed:
		enforced = AuditEnforcedBypassed
	case exemptUsed:
		enforced = AuditEnforcedExempt
	default:
		enforced = AuditEnforcedPassed
	}
	return enforced, shadow, bypassUsed, exemptUsed
}

// MergeDecisionToRuleEvaluation converts a LANDED MergeDecision and optional evaluation outcome
// into a normalized RuleEvaluationRecord for gate.rule_evaluations.
func MergeDecisionToRuleEvaluation(decision *MergeDecision, outcome *RulesetEvaluationOutcome, eventID string) (*RuleEvaluationRecord, error) {
	if decision == nil || decision.Status != MergeDecisionLanded {
		return nil, fmt.Errorf("%w: only LANDED merge decisions produce terminal audit rows", ErrInvalidArgument)
	}
	if strings.TrimSpace(eventID) == "" {
		return nil, fmt.Errorf("%w: event_id is required", ErrInvalidArgument)
	}

	eventKind := AuditEventPRMerge
	if strings.TrimSpace(decision.QueueEntryID) != "" {
		eventKind = AuditEventQueueLand
	}
	enforced := AuditEnforcedResult(strings.ToUpper(strings.TrimSpace(decision.EnforcedResult)))
	if enforced == "" {
		enforced = AuditEnforcedPassed
	}
	shadow := ShadowResult(strings.ToUpper(strings.TrimSpace(decision.ShadowResult)))
	if shadow == "" {
		shadow = ShadowResultNone
	}

	results := NormalizedRulesetResults{
		Rulesets:     []AuditRulesetRef{},
		RuleOutcomes: []AuditRuleOutcome{},
	}
	var outcomeBypassUsed, outcomeExemptUsed bool
	if outcome != nil {
		for _, rs := range outcome.Rulesets {
			results.Rulesets = append(results.Rulesets, AuditRulesetRef{
				RulesetID:     rs.RulesetID,
				PolicyVersion: rs.PolicyVersion,
				Enforcement:   rs.Enforcement,
			})
			for _, r := range rs.Rules {
				unmet := make([]string, 0, len(r.UnmetRequirements))
				for _, u := range r.UnmetRequirements {
					unmet = append(unmet, u.Code+": "+u.Detail)
				}
				approvers := make([]AuditApprover, 0, len(r.Approvers))
				for _, a := range r.Approvers {
					approvers = append(approvers, AuditApprover{
						ActorID:          a.ActorID,
						ActorKind:        NormalizeActorKind(a.ActorKind),
						RoleAtEvaluation: a.RoleAtEvaluation,
					})
				}
				if r.Result == RuleResultBypassed {
					outcomeBypassUsed = true
				}
				if r.Result == RuleResultExempt {
					outcomeExemptUsed = true
				}
				results.RuleOutcomes = append(results.RuleOutcomes, AuditRuleOutcome{
					RuleID:            r.RuleID,
					RulesetID:         rs.RulesetID,
					RuleType:          string(r.RuleType),
					Result:            string(r.Result),
					Approvers:         approvers,
					UnmetRequirements: unmet,
					BypassActorID:     r.BypassActorID,
					BypassActorType:   r.BypassActorType,
					BypassMode:        r.BypassMode,
					BypassReason:      r.BypassReason,
				})
			}
		}
	}

	rawResults, err := CanonicalizeValue(results)
	if err != nil {
		return nil, fmt.Errorf("marshal merge decision ruleset_results_json: %w", err)
	}

	occurredAt := decision.UpdatedAt.UTC().Truncate(time.Microsecond)
	if occurredAt.IsZero() {
		occurredAt = decision.CreatedAt.UTC().Truncate(time.Microsecond)
	}
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC().Truncate(time.Microsecond)
	}

	bypassUsed := decision.BypassUsed || outcomeBypassUsed || enforced == AuditEnforcedBypassed
	exemptUsed := decision.ExemptUsed || outcomeExemptUsed || enforced == AuditEnforcedExempt

	return &RuleEvaluationRecord{
		TenantID:              decision.TenantID,
		ID:                    eventID,
		OrgID:                 decision.OrgID,
		RepoID:                decision.RepoID,
		TargetCategory:        RulesetCategoryBranch,
		TargetRef:             decision.TargetRef,
		EventKind:             eventKind,
		DecisionID:            decision.ID,
		Source:                AuditSourceGate,
		PullRequestID:         decision.PRID,
		BaseCommitOID:         decision.ExpectedBaseOID,
		HeadCommitOID:         decision.EvaluatedHeadOID,
		MergedCommitOID:       decision.MergedCommitOID,
		ActorID:               decision.ActorID,
		ActorKind:             NormalizeActorKind(decision.ActorKind),
		PRAuthorID:            decision.PRAuthorID,
		PRInitiatorID:         decision.PRInitiatorID,
		LastPusherID:          decision.LastPusherID,
		EnforcedResult:        enforced,
		ShadowResult:          shadow,
		BypassUsed:            bypassUsed,
		ExemptUsed:            exemptUsed,
		EvaluatedPolicyDigest: decision.EvaluatedPolicyDigest,
		RulesetResultsJSON:    json.RawMessage(rawResults),
		ChainPartition:        ChainPartitionForEventID(eventID),
		OccurredAt:            occurredAt,
	}, nil
}
