package gate

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Priority constants carried in STRAVIN_GATE audit and governance event payloads.
const (
	EventPriorityHigh   = "high"
	EventPriorityNormal = "normal"
)

// DowngradeReason identifies why a ruleset or policy mutation triggered ruleset.enforcement_downgraded (ADR-0007 §4.2).
type DowngradeReason string

const (
	DowngradeEnforcementWeakened    DowngradeReason = "enforcement_weakened"
	DowngradeRulesetDeleted         DowngradeReason = "ruleset_deleted"
	DowngradeBypassListGrown        DowngradeReason = "bypass_list_grown"
	DowngradeExemptAdded            DowngradeReason = "exempt_added"
	DowngradeProtectCodeownersOff   DowngradeReason = "protect_codeowners_file_disabled"
	DowngradeRulesetDroppedByMutate DowngradeReason = "ruleset_dropped_by_mutation"
)

// RuleEvaluatedEventPayload is the STRAVIN_GATE payload for gate.rule.evaluated (opt-in webhook delivery).
type RuleEvaluatedEventPayload struct {
	Priority              string              `json:"priority"`
	EvaluationID          string              `json:"evaluation_id"`
	DecisionID            string              `json:"decision_id"`
	OrgID                 string              `json:"org_id,omitempty"`
	RepoID                string              `json:"repo_id"`
	TargetCategory        RulesetCategory     `json:"target_category"`
	TargetRef             string              `json:"target_ref"`
	EventKind             AuditEventKind      `json:"event_kind"`
	Source                AuditSource         `json:"source"`
	PullRequestID         string              `json:"pull_request_id,omitempty"`
	PRNumber              int64               `json:"pr_number,omitempty"`
	ActorID               string              `json:"actor_id"`
	ActorKind             AuditActorKind      `json:"actor_kind"`
	EnforcedResult        AuditEnforcedResult `json:"enforced_result"`
	ShadowResult          ShadowResult        `json:"shadow_result"`
	BypassUsed            bool                `json:"bypass_used"`
	ExemptUsed            bool                `json:"exempt_used"`
	EvaluatedPolicyDigest string              `json:"evaluated_policy_digest,omitempty"`
	ChainPartition        int16               `json:"chain_partition"`
	ChainSeq              int64               `json:"chain_seq"`
	EventHash             string              `json:"event_hash"`
	OccurredAt            time.Time           `json:"occurred_at"`
}

// BypassRuleSummary captures one bypassed or exempted rule in a high-priority governance alert.
type BypassRuleSummary struct {
	RulesetID       string `json:"ruleset_id,omitempty"`
	RuleID          string `json:"rule_id"`
	RuleType        string `json:"rule_type,omitempty"`
	BypassActorID   string `json:"bypass_actor_id,omitempty"`
	BypassActorType string `json:"bypass_actor_type,omitempty"`
	BypassMode      string `json:"bypass_mode,omitempty"`
	BypassReason    string `json:"bypass_reason,omitempty"`
}

// RuleBypassedEventPayload is the high-priority STRAVIN_GATE payload for gate.rule.bypassed (ADR-0007 §4.6).
type RuleBypassedEventPayload struct {
	Priority              string              `json:"priority"`
	Title                 string              `json:"title"`
	BodySnippet           string              `json:"body_snippet"`
	ThreadKey             string              `json:"thread_key"`
	EvaluationID          string              `json:"evaluation_id"`
	DecisionID            string              `json:"decision_id"`
	OrgID                 string              `json:"org_id,omitempty"`
	RepoID                string              `json:"repo_id"`
	TargetRef             string              `json:"target_ref"`
	EventKind             AuditEventKind      `json:"event_kind"`
	PullRequestID         string              `json:"pull_request_id,omitempty"`
	PRNumber              int64               `json:"pr_number,omitempty"`
	ActorID               string              `json:"actor_id"`
	ActorKind             AuditActorKind      `json:"actor_kind"`
	EvaluatedPolicyDigest string              `json:"evaluated_policy_digest,omitempty"`
	BypassedRules         []BypassRuleSummary `json:"bypassed_rules"`
	ChainPartition        int16               `json:"chain_partition"`
	ChainSeq              int64               `json:"chain_seq"`
	EventHash             string              `json:"event_hash"`
	CandidatePrincipals   []string            `json:"candidate_principals,omitempty"`
	OccurredAt            time.Time           `json:"occurred_at"`
}

// RuleExemptedEventPayload is the normal-priority STRAVIN_GATE payload for gate.rule.exempted (ADR-0007 §3.2, §4.6).
type RuleExemptedEventPayload struct {
	Priority            string              `json:"priority"`
	Title               string              `json:"title"`
	BodySnippet         string              `json:"body_snippet"`
	ThreadKey           string              `json:"thread_key"`
	EvaluationID        string              `json:"evaluation_id"`
	DecisionID          string              `json:"decision_id"`
	OrgID               string              `json:"org_id,omitempty"`
	RepoID              string              `json:"repo_id"`
	TargetRef           string              `json:"target_ref"`
	EventKind           AuditEventKind      `json:"event_kind"`
	ActorID             string              `json:"actor_id"`
	ActorKind           AuditActorKind      `json:"actor_kind"`
	ExemptedRules       []BypassRuleSummary `json:"exempted_rules"`
	ChainPartition      int16               `json:"chain_partition"`
	ChainSeq            int64               `json:"chain_seq"`
	EventHash           string              `json:"event_hash"`
	CandidatePrincipals []string            `json:"candidate_principals,omitempty"`
	OccurredAt          time.Time           `json:"occurred_at"`
}

// RulesetEnforcementDowngradedPayload is the high-priority STRAVIN_GATE payload for gate.ruleset.enforcement_downgraded.
type RulesetEnforcementDowngradedPayload struct {
	Priority            string             `json:"priority"`
	Title               string             `json:"title"`
	BodySnippet         string             `json:"body_snippet"`
	ThreadKey           string             `json:"thread_key"`
	ScopeType           RulesetScopeType   `json:"scope_type"`
	ScopeID             string             `json:"scope_id"`
	RulesetID           string             `json:"ruleset_id,omitempty"`
	RulesetName         string             `json:"ruleset_name,omitempty"`
	PolicyVersion       int64              `json:"policy_version,omitempty"`
	PreviousEnforcement RulesetEnforcement `json:"previous_enforcement,omitempty"`
	NewEnforcement      RulesetEnforcement `json:"new_enforcement,omitempty"`
	Reasons             []DowngradeReason  `json:"reasons"`
	DroppedRulesetIDs   []string           `json:"dropped_ruleset_ids,omitempty"`
	MutationAction      AuditConfigAction  `json:"mutation_action"`
	ActorID             string             `json:"actor_id"`
	ActorKind           AuditActorKind     `json:"actor_kind"`
	CandidatePrincipals []string           `json:"candidate_principals,omitempty"`
	OccurredAt          time.Time          `json:"occurred_at"`
}

// AuditCheckpointEventPayload is the STRAVIN_GATE payload for gate.audit.checkpoint (ADR-0007 §4.3, §4.6).
type AuditCheckpointEventPayload struct {
	Priority         string                 `json:"priority"`
	Title            string                 `json:"title"`
	BodySnippet      string                 `json:"body_snippet"`
	ThreadKey        string                 `json:"thread_key"`
	CheckpointID     string                 `json:"checkpoint_id"`
	PrevCheckpointID string                 `json:"prev_checkpoint_id,omitempty"`
	HashAlg          string                 `json:"hash_alg"`
	SigAlg           string                 `json:"sig_alg"`
	KMSKeyID         string                 `json:"kms_key_id"`
	MerkleRoot       string                 `json:"merkle_root"`
	SignatureB64     string                 `json:"signature_b64"`
	ObjectKey        string                 `json:"object_key"`
	ChainCount       int                    `json:"chain_count"`
	Chains           []CheckpointChainEntry `json:"chains"`
	RetainUntil      *time.Time             `json:"retain_until,omitempty"`
	CreatedAt        time.Time              `json:"created_at"`
}

// AuditVerificationFailedPayload is the high-priority STRAVIN_GATE payload for gate.audit.verification_failed.
type AuditVerificationFailedPayload struct {
	Priority            string                     `json:"priority"`
	Title               string                     `json:"title"`
	BodySnippet         string                     `json:"body_snippet"`
	ThreadKey           string                     `json:"thread_key"`
	CheckpointID        string                     `json:"checkpoint_id,omitempty"`
	MerkleRoot          string                     `json:"merkle_root,omitempty"`
	Mode                string                     `json:"mode"` // incremental | genesis
	FailureCount        int                        `json:"failure_count"`
	Failures            []AuditVerificationFailure `json:"failures"`
	CandidatePrincipals []string                   `json:"candidate_principals,omitempty"`
	VerifiedAt          time.Time                  `json:"verified_at"`
}

type bypassActorEntry struct {
	ActorType  string `json:"actor_type"`
	ActorRef   string `json:"actor_ref"`
	BypassMode string `json:"bypass_mode"`
}

// DetectRulesetDowngrade inspects before and after ruleset snapshots and returns all
// ADR-0007 §4.2 enforcement downgrade reasons (empty if none).
func DetectRulesetDowngrade(before, after *Ruleset) []DowngradeReason {
	if before == nil {
		// Newly created rulesets with an exempt actor still record an exempt addition.
		if after != nil && countExemptActors(after) > 0 {
			return []DowngradeReason{DowngradeExemptAdded}
		}
		return nil
	}
	if after == nil {
		return []DowngradeReason{DowngradeRulesetDeleted}
	}

	var reasons []DowngradeReason
	if before.Enforcement == EnforcementActive && (after.Enforcement == EnforcementEvaluate || after.Enforcement == EnforcementDisabled) {
		reasons = append(reasons, DowngradeEnforcementWeakened)
	}
	if isProtectCodeownersTurnedOff(before, after) {
		reasons = append(reasons, DowngradeProtectCodeownersOff)
	}
	beforeBypass, beforeExempt := extractRulesetBypassSets(before)
	afterBypass, afterExempt := extractRulesetBypassSets(after)
	if hasSetGrowth(beforeBypass, afterBypass) {
		reasons = append(reasons, DowngradeBypassListGrown)
	}
	if hasSetGrowth(beforeExempt, afterExempt) {
		reasons = append(reasons, DowngradeExemptAdded)
	}
	return reasons
}

func isProtectCodeownersTurnedOff(before, after *Ruleset) bool {
	beforeProtected := false
	for _, r := range before.Rules {
		if r.RuleType != RuleCodeOwnersReview {
			continue
		}
		if codeownersProtectEnabled(r.Params) {
			beforeProtected = true
			break
		}
	}
	if !beforeProtected {
		return false
	}
	for _, r := range after.Rules {
		if r.RuleType != RuleCodeOwnersReview {
			continue
		}
		if !codeownersProtectEnabled(r.Params) {
			return true
		}
	}
	return false
}

func codeownersProtectEnabled(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var p CodeOwnersReviewParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return true
	}
	if p.ProtectCodeownersFile == nil {
		return true
	}
	return *p.ProtectCodeownersFile
}

func countExemptActors(rs *Ruleset) int {
	_, exempt := extractRulesetBypassSets(rs)
	return len(exempt)
}

func extractRulesetBypassSets(rs *Ruleset) (all map[string]struct{}, exempt map[string]struct{}) {
	all = make(map[string]struct{})
	exempt = make(map[string]struct{})
	if rs == nil {
		return all, exempt
	}
	addModelActors := func(list []BypassActor) {
		for _, a := range list {
			mode := strings.ToLower(strings.TrimSpace(string(a.BypassMode)))
			key := strings.ToLower(strings.TrimSpace(string(a.ActorType))) + ":" + strings.TrimSpace(a.ActorRef) + ":" + mode
			if key == "::" {
				continue
			}
			all[key] = struct{}{}
			if mode == "exempt" {
				exempt[key] = struct{}{}
			}
		}
	}
	addModelActors(rs.DefaultBypassActors)
	for _, r := range rs.Rules {
		addModelActors(r.BypassActors)
		if len(r.Params) == 0 {
			continue
		}
		var doc struct {
			BypassActors        []bypassActorEntry `json:"bypass_actors"`
			DefaultBypassActors []bypassActorEntry `json:"default_bypass_actors"`
		}
		if err := json.Unmarshal(r.Params, &doc); err != nil {
			continue
		}
		addActors := func(list []bypassActorEntry) {
			for _, a := range list {
				mode := strings.ToLower(strings.TrimSpace(a.BypassMode))
				key := strings.ToLower(strings.TrimSpace(a.ActorType)) + ":" + strings.TrimSpace(a.ActorRef) + ":" + mode
				if key == "::" {
					continue
				}
				all[key] = struct{}{}
				if mode == "exempt" {
					exempt[key] = struct{}{}
				}
			}
		}
		addActors(doc.BypassActors)
		addActors(doc.DefaultBypassActors)
	}
	return all, exempt
}

func hasSetGrowth(before, after map[string]struct{}) bool {
	for k := range after {
		if _, existed := before[k]; !existed {
			return true
		}
	}
	return false
}

func extractBypassAndExemptSummaries(rec *RuleEvaluationRecord) (bypassed []BypassRuleSummary, exempted []BypassRuleSummary) {
	if rec == nil || len(rec.RulesetResultsJSON) == 0 {
		return nil, nil
	}
	var results NormalizedRulesetResults
	if err := json.Unmarshal(rec.RulesetResultsJSON, &results); err != nil {
		return nil, nil
	}
	for _, o := range results.RuleOutcomes {
		res := strings.ToUpper(strings.TrimSpace(o.Result))
		summary := BypassRuleSummary{
			RulesetID:       o.RulesetID,
			RuleID:          o.RuleID,
			RuleType:        o.RuleType,
			BypassActorID:   o.BypassActorID,
			BypassActorType: o.BypassActorType,
			BypassMode:      o.BypassMode,
			BypassReason:    o.BypassReason,
		}
		switch res {
		case "BYPASSED":
			bypassed = append(bypassed, summary)
		case "EXEMPT":
			exempted = append(exempted, summary)
		}
	}
	return bypassed, exempted
}

func buildRuleEvaluatedPayload(rec *RuleEvaluationRecord) RuleEvaluatedEventPayload {
	return RuleEvaluatedEventPayload{
		Priority:              EventPriorityNormal,
		EvaluationID:          rec.ID,
		DecisionID:            rec.DecisionID,
		OrgID:                 rec.OrgID,
		RepoID:                rec.RepoID,
		TargetCategory:        rec.TargetCategory,
		TargetRef:             rec.TargetRef,
		EventKind:             rec.EventKind,
		Source:                rec.Source,
		PullRequestID:         rec.PullRequestID,
		PRNumber:              rec.PRNumber,
		ActorID:               rec.ActorID,
		ActorKind:             rec.ActorKind,
		EnforcedResult:        rec.EnforcedResult,
		ShadowResult:          rec.ShadowResult,
		BypassUsed:            rec.BypassUsed,
		ExemptUsed:            rec.ExemptUsed,
		EvaluatedPolicyDigest: rec.EvaluatedPolicyDigest,
		ChainPartition:        rec.ChainPartition,
		ChainSeq:              rec.ChainSeq,
		EventHash:             rec.EventHash,
		OccurredAt:            rec.OccurredAt,
	}
}

func buildRuleBypassedPayload(rec *RuleEvaluationRecord, bypassed []BypassRuleSummary, owners []string) RuleBypassedEventPayload {
	return RuleBypassedEventPayload{
		Priority:              EventPriorityHigh,
		Title:                 fmt.Sprintf("Ruleset bypassed on %s (%s)", rec.RepoID, rec.TargetRef),
		BodySnippet:           fmt.Sprintf("Actor %s (%s) bypassed %d rule(s) on %s via %s.", rec.ActorID, rec.ActorKind, len(bypassed), rec.TargetRef, rec.EventKind),
		ThreadKey:             fmt.Sprintf("%s:%s:alert:bypass:%s", rec.TenantID, rec.RepoID, rec.DecisionID),
		EvaluationID:          rec.ID,
		DecisionID:            rec.DecisionID,
		OrgID:                 rec.OrgID,
		RepoID:                rec.RepoID,
		TargetRef:             rec.TargetRef,
		EventKind:             rec.EventKind,
		PullRequestID:         rec.PullRequestID,
		PRNumber:              rec.PRNumber,
		ActorID:               rec.ActorID,
		ActorKind:             rec.ActorKind,
		EvaluatedPolicyDigest: rec.EvaluatedPolicyDigest,
		BypassedRules:         bypassed,
		ChainPartition:        rec.ChainPartition,
		ChainSeq:              rec.ChainSeq,
		EventHash:             rec.EventHash,
		CandidatePrincipals:   owners,
		OccurredAt:            rec.OccurredAt,
	}
}

func buildRuleExemptedPayload(rec *RuleEvaluationRecord, exempted []BypassRuleSummary, owners []string) RuleExemptedEventPayload {
	return RuleExemptedEventPayload{
		Priority:            EventPriorityNormal,
		Title:               fmt.Sprintf("Ruleset exemption used on %s (%s)", rec.RepoID, rec.TargetRef),
		BodySnippet:         fmt.Sprintf("Actor %s (%s) used %d exemption(s) on %s via %s.", rec.ActorID, rec.ActorKind, len(exempted), rec.TargetRef, rec.EventKind),
		ThreadKey:           fmt.Sprintf("%s:%s:alert:exempt:%s", rec.TenantID, rec.RepoID, rec.DecisionID),
		EvaluationID:        rec.ID,
		DecisionID:          rec.DecisionID,
		OrgID:               rec.OrgID,
		RepoID:              rec.RepoID,
		TargetRef:           rec.TargetRef,
		EventKind:           rec.EventKind,
		ActorID:             rec.ActorID,
		ActorKind:           rec.ActorKind,
		ExemptedRules:       exempted,
		ChainPartition:      rec.ChainPartition,
		ChainSeq:            rec.ChainSeq,
		EventHash:           rec.EventHash,
		CandidatePrincipals: owners,
		OccurredAt:          rec.OccurredAt,
	}
}

func formatDowngradeReasons(reasons []DowngradeReason) string {
	parts := make([]string, len(reasons))
	for i, r := range reasons {
		parts[i] = string(r)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}
