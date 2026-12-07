package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// RuleResult classifies the evaluation outcome of a single rule.
type RuleResult string

const (
	RuleResultPass     RuleResult = "PASS"
	RuleResultFail     RuleResult = "FAIL"
	RuleResultBypassed RuleResult = "BYPASSED"
	RuleResultExempt   RuleResult = "EXEMPT"
)

// EnforcedResult summarizes the outcome of all active rulesets on a target.
type EnforcedResult string

const (
	EnforcedResultPassed   EnforcedResult = "PASSED"
	EnforcedResultFailed   EnforcedResult = "FAILED"
	EnforcedResultBypassed EnforcedResult = "BYPASSED"
	EnforcedResultExempt   EnforcedResult = "EXEMPT"
)

// ShadowResult summarizes the outcome of all evaluate-mode rulesets on a target.
type ShadowResult string

const (
	ShadowResultNone           ShadowResult = "NONE"
	ShadowResultEvaluatePassed ShadowResult = "EVALUATE_PASSED"
	ShadowResultEvaluateFailed ShadowResult = "EVALUATE_FAILED"
)

// PrincipalFact carries server-resolved principal attributes from stravin-auth.
// Never populated from untrusted client request fields.
type PrincipalFact struct {
	PrincipalID     string            `json:"principal_id"`
	ActorKind       string            `json:"actor_kind"` // human | agent | app | service
	OnBehalfOf      string            `json:"on_behalf_of,omitempty"`
	RepoRole        string            `json:"repo_role"` // read | write | maintainer | admin | owner
	TeamIDs         []string          `json:"team_ids,omitempty"`
	OrgRoles        map[string]string `json:"org_roles,omitempty"`
	OrgAncestorIDs  []string          `json:"org_ancestor_ids,omitempty"`
	AuditViewScopes []string          `json:"audit_view_scopes,omitempty"`
}

// ApprovalFact captures an active (non-dismissed) approval record with logical staleness metadata.
type ApprovalFact struct {
	ReviewID        string    `json:"review_id,omitempty"`
	ActorID         string    `json:"actor_id"`
	ActorKind       string    `json:"actor_kind,omitempty"`
	CommitOID       string    `json:"commit_oid"`
	TreeOID         string    `json:"tree_oid,omitempty"`
	SubmittedAt     time.Time `json:"submitted_at,omitempty"`
	CodeownerGroups []string  `json:"codeowner_groups,omitempty"`
}

// ChangesRequestedFact captures an active (non-dismissed) CHANGES_REQUESTED review record.
type ChangesRequestedFact struct {
	ReviewID    string    `json:"review_id,omitempty"`
	ActorID     string    `json:"actor_id"`
	ActorKind   string    `json:"actor_kind,omitempty"`
	CommitOID   string    `json:"commit_oid,omitempty"`
	TreeOID     string    `json:"tree_oid,omitempty"`
	SubmittedAt time.Time `json:"submitted_at,omitempty"`
}

// CodeownersGroupFact represents one matched CODEOWNERS owner group on a PR diff.
type CodeownersGroupFact struct {
	GroupID              string   `json:"group_id"`
	Pattern              string   `json:"pattern,omitempty"`
	Owners               []string `json:"owners,omitempty"`
	EligiblePrincipalIDs []string `json:"eligible_principal_ids,omitempty"`
	SamplePaths          []string `json:"sample_paths,omitempty"`
	MatchedPathCount     int      `json:"matched_path_count,omitempty"`
	IsCodeownersFile     bool     `json:"is_codeowners_file,omitempty"`
}

// CodeownersEvaluationFact carries target-branch CODEOWNERS match data for a PR.
type CodeownersEvaluationFact struct {
	Groups                []CodeownersGroupFact `json:"groups,omitempty"`
	UnownedPaths          []string              `json:"unowned_paths,omitempty"`
	ParseError            string                `json:"parse_error,omitempty"`
	DiffTooLarge          bool                  `json:"diff_too_large,omitempty"`
	CodeownersFileChanged bool                  `json:"codeowners_file_changed,omitempty"`
	CodeownersFileOwners  []string              `json:"codeowners_file_owners,omitempty"`
}

// CommitCheckFact represents the latest check conclusion with workflow provenance from stravin-run.
type CommitCheckFact struct {
	CheckName          string `json:"check_name"`
	RunID              string `json:"run_id,omitempty"`
	AppID              string `json:"app_id"`
	RunnerPool         string `json:"runner_pool,omitempty"`
	RunnerPoolClass    string `json:"runner_pool_class,omitempty"`
	WorkflowPath       string `json:"workflow_path,omitempty"`
	WorkflowSource     string `json:"workflow_source,omitempty"` // target_branch | pinned_sha | pr_head
	WorkflowSourceOID  string `json:"workflow_source_oid,omitempty"`
	CheckBindingDigest string `json:"check_binding_digest,omitempty"`
	Conclusion         string `json:"conclusion"`
	ReusedFromTreeOID  bool   `json:"reused_from_tree_oid,omitempty"`
}

// PRFileFact describes an effective new or modified object introduced by a PR for Push content evaluation.
type PRFileFact struct {
	Path       string `json:"path"`
	OldPath    string `json:"old_path,omitempty"`
	ChangeKind string `json:"change_kind,omitempty"` // add | modify | rename | delete
	BlobOID    string `json:"blob_oid,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
}

// PRCommitFact describes one commit in a PR's effective commit range for A4 metadata and signature evaluation.
type PRCommitFact struct {
	OID               string   `json:"oid"`
	ParentOIDs        []string `json:"parent_oids,omitempty"`
	Message           string   `json:"message"`
	AuthorEmail       string   `json:"author_email,omitempty"`
	CommitterEmail    string   `json:"committer_email,omitempty"`
	SignatureVerified bool     `json:"signature_verified,omitempty"`
	SignatureStatus   string   `json:"signature_status,omitempty"`
}

// PRContentFacts carries the PR's effective new objects and commits evaluated by Gate without the push time budget.
type PRContentFacts struct {
	Files   []PRFileFact   `json:"files,omitempty"`
	Commits []PRCommitFact `json:"commits,omitempty"`
}

// PREvaluationFacts carries authoritative live facts for evaluating one PR against rulesets.
type PREvaluationFacts struct {
	PullRequestID            string                    `json:"pr_id"`
	PRNumber                 int64                     `json:"pr_number,omitempty"`
	RepoID                   string                    `json:"repo_id"`
	TargetRef                string                    `json:"target_ref"`
	BaseCommitOID            string                    `json:"base_commit_oid"`
	HeadCommitOID            string                    `json:"head_commit_oid"`
	HeadTreeOID              string                    `json:"head_tree_oid,omitempty"`
	IsDraft                  bool                      `json:"is_draft"`
	AuthorID                 string                    `json:"author_id"`
	InitiatorID              string                    `json:"initiator_id,omitempty"`
	LastPusherID             string                    `json:"last_pusher_id,omitempty"`
	CommitAuthorIDs          []string                  `json:"commit_author_ids,omitempty"`
	ReviewStateRev           int64                     `json:"review_state_rev,omitempty"`
	UnresolvedThreadCount    int                       `json:"unresolved_thread_count"`
	Approvals                []ApprovalFact            `json:"approvals,omitempty"`
	ChangesRequested         []ChangesRequestedFact    `json:"changes_requested,omitempty"`
	Codeowners               *CodeownersEvaluationFact `json:"codeowners,omitempty"`
	SignatureVerified        bool                      `json:"signature_verified,omitempty"`
	IsLinearHistory          bool                      `json:"is_linear_history,omitempty"`
	Content                  *PRContentFacts           `json:"content,omitempty"`
	ContentUnavailable       bool                      `json:"content_unavailable,omitempty"`
	ContentUnavailableReason string                    `json:"content_unavailable_reason,omitempty"`
}

// RulesetEvalRequest supplies all live inputs to EvaluateRulesets.
type RulesetEvalRequest struct {
	TenantID                   string
	RepoID                     string
	TargetRef                  string
	ExpectedBaseOID            string
	HeadOID                    string
	MergeMethod                string
	IsQueueLand                bool
	SkipStatusChecksForEnqueue bool
	Rulesets                   []*Ruleset
	PR                         PREvaluationFacts
	Checks                     []CommitCheckFact
	Principals                 map[string]PrincipalFact
}

// RuleUnmetRequirement describes a single unmet condition inside a rule evaluation.
type RuleUnmetRequirement struct {
	Code   string `json:"code"`
	Needed int    `json:"needed,omitempty"`
	Detail string `json:"detail"`
}

// IgnoredApproval records why an approval did not count for a rule.
type IgnoredApproval struct {
	ActorID string `json:"actor_id"`
	Reason  string `json:"reason"`
}

// QualifyingApprover records an approver that satisfied a rule along with their live role and kind.
type QualifyingApprover struct {
	ActorID          string `json:"actor_id"`
	ActorKind        string `json:"actor_kind"`
	RoleAtEvaluation string `json:"role_at_evaluation"`
}

// ViewerBypassAuthority describes how the current viewer could bypass a rule (computed in RAM, never cached).
type ViewerBypassAuthority struct {
	ActorType  string `json:"actor_type"`
	ActorRef   string `json:"actor_ref"`
	BypassMode string `json:"bypass_mode"`
}

// EvaluatedRuleResult is the per-rule evaluation result (review-gate.md §4.3).
type EvaluatedRuleResult struct {
	RuleID                string                 `json:"rule_id"`
	RuleType              RuleType               `json:"rule_type"`
	Result                RuleResult             `json:"result"`
	Approvers             []QualifyingApprover   `json:"approvers,omitempty"`
	UnmetRequirements     []RuleUnmetRequirement `json:"unmet_requirements,omitempty"`
	IgnoredApprovals      []IgnoredApproval      `json:"ignored_approvals,omitempty"`
	ViewerCanBypass       bool                   `json:"viewer_can_bypass"`
	ViewerBypassAuthority *ViewerBypassAuthority `json:"viewer_bypass_authority,omitempty"`
	NotBypassableReason   *string                `json:"not_bypassable_reason"`
	BypassActorID         string                 `json:"bypass_actor_id,omitempty"`
	BypassActorType       string                 `json:"bypass_actor_type,omitempty"`
	BypassMode            string                 `json:"bypass_mode,omitempty"`
	BypassReason          string                 `json:"bypass_reason,omitempty"`
}

// EvaluatedRulesetResult groups rule results under their owning ruleset.
type EvaluatedRulesetResult struct {
	RulesetID     string                `json:"ruleset_id"`
	Name          string                `json:"name"`
	ScopeType     RulesetScopeType      `json:"scope_type"`
	ScopeID       string                `json:"scope_id"`
	ScopePath     string                `json:"scope_path,omitempty"`
	Category      RulesetCategory       `json:"category"`
	Enforcement   RulesetEnforcement    `json:"enforcement"`
	PolicyVersion int64                 `json:"policy_version"`
	Rules         []EvaluatedRuleResult `json:"rules"`
}

// CollapsedRequirement is the collapsed "By requirement" merge-box summary (review-gate.md §4.3).
type CollapsedRequirement struct {
	Requirement string     `json:"requirement"`
	Result      RuleResult `json:"result"`
	Sources     []string   `json:"sources"`
}

// RulesetEvaluationOutcome is the viewer-independent evaluation result cached in Valkey (ADR-0007 §4.7).
type RulesetEvaluationOutcome struct {
	EvaluatedPolicyDigest string                   `json:"evaluated_policy_digest"`
	BaseOID               string                   `json:"base_oid"`
	HeadOID               string                   `json:"head_oid"`
	Mergeable             bool                     `json:"mergeable"`
	Eligible              bool                     `json:"eligible"`
	EnforcedResult        EnforcedResult           `json:"enforced_result"`
	ShadowResult          ShadowResult             `json:"shadow_result"`
	FailingRuleIDs        []string                 `json:"failing_rule_ids,omitempty"`
	Rulesets              []EvaluatedRulesetResult `json:"rulesets"`
	Requirements          []CollapsedRequirement   `json:"requirements"`
	UnmetRequirements     []UnmetRequirement       `json:"unmet_requirements,omitempty"`
	PRAuthorID            string                   `json:"pr_author_id,omitempty"`
	PRInitiatorID         string                   `json:"pr_initiator_id,omitempty"`
	LastPusherID          string                   `json:"last_pusher_id,omitempty"`
}

// snapshotRulesetVersions returns the canonical sorted (ruleset_id, policy_version) slice for all
// non-disabled rulesets, matching the rulesets array hashed by ComputeEvaluatedPolicyDigest.
func snapshotRulesetVersions(rulesets []*Ruleset) []RulesetVersionSnapshot {
	out := make([]RulesetVersionSnapshot, 0, len(rulesets))
	for _, rs := range rulesets {
		if rs == nil || rs.Enforcement == EnforcementDisabled {
			continue
		}
		out = append(out, RulesetVersionSnapshot{
			RulesetID:     rs.ID,
			PolicyVersion: rs.PolicyVersion,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RulesetID != out[j].RulesetID {
			return out[i].RulesetID < out[j].RulesetID
		}
		return out[i].PolicyVersion < out[j].PolicyVersion
	})
	return out
}

func rulesetVersionSnapshotsEqual(a, b []RulesetVersionSnapshot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].RulesetID != b[i].RulesetID || a[i].PolicyVersion != b[i].PolicyVersion {
			return false
		}
	}
	return true
}

// ComputeEvaluatedPolicyDigest computes ADR-0007 §7.3:
// SHA-256(JCS({"base_oid", "failing_rule_ids", "head_oid", "rulesets": sorted [(ruleset_id, policy_version)]}))
// formatted as "epd_<hex>".
func ComputeEvaluatedPolicyDigest(rulesets []*Ruleset, baseOID, headOID string, failingRuleIDs []string) string {
	type rsVer struct {
		PolicyVersion int64  `json:"policy_version"`
		RulesetID     string `json:"ruleset_id"`
	}
	rsList := make([]rsVer, 0, len(rulesets))
	for _, rs := range rulesets {
		if rs == nil || rs.Enforcement == EnforcementDisabled {
			continue
		}
		rsList = append(rsList, rsVer{
			PolicyVersion: rs.PolicyVersion,
			RulesetID:     rs.ID,
		})
	}
	sort.Slice(rsList, func(i, j int) bool {
		if rsList[i].RulesetID != rsList[j].RulesetID {
			return rsList[i].RulesetID < rsList[j].RulesetID
		}
		return rsList[i].PolicyVersion < rsList[j].PolicyVersion
	})

	failing := dedupeTrimStrings(failingRuleIDs)
	if failing == nil {
		failing = []string{}
	}
	sort.Strings(failing)

	payload := struct {
		BaseOID        string   `json:"base_oid"`
		FailingRuleIDs []string `json:"failing_rule_ids"`
		HeadOID        string   `json:"head_oid"`
		Rulesets       []rsVer  `json:"rulesets"`
	}{
		BaseOID:        strings.TrimSpace(baseOID),
		FailingRuleIDs: failing,
		HeadOID:        strings.TrimSpace(headOID),
		Rulesets:       rsList,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return "epd_" + hex.EncodeToString(sum[:])
}

// EvaluateRulesets evaluates all matching active and evaluate-mode rulesets against live facts.
// Produces a viewer-independent RulesetEvaluationOutcome suitable for Valkey caching and DecideAndLand.
func EvaluateRulesets(req RulesetEvalRequest) *RulesetEvaluationOutcome {
	activeOrShadow := make([]*Ruleset, 0, len(req.Rulesets))
	for _, rs := range req.Rulesets {
		if rs == nil || rs.Enforcement == EnforcementDisabled {
			continue
		}
		activeOrShadow = append(activeOrShadow, rs)
	}

	allowedMethods, hasMergeMethodRule := composeActiveMergeMethods(activeOrShadow)

	// Pass 1: evaluate all code_owners_review rules first so consumed CODEOWNERS approvers
	// are known before evaluating pull_request_approvals with distinct_from_codeowners.
	codeownersResults := make(map[string]EvaluatedRuleResult)
	consumedCodeowners := make(map[string]struct{})
	for _, rs := range activeOrShadow {
		for _, rule := range rs.Rules {
			if rule.RuleType != RuleCodeOwnersReview {
				continue
			}
			res, consumed := evaluateCodeOwnersRule(rule, req.PR, req.Principals)
			codeownersResults[rule.ID] = res
			if rs.Enforcement == EnforcementActive {
				for id := range consumed {
					consumedCodeowners[id] = struct{}{}
				}
			}
		}
	}

	outcome := &RulesetEvaluationOutcome{
		BaseOID:        strings.TrimSpace(req.ExpectedBaseOID),
		HeadOID:        strings.TrimSpace(req.HeadOID),
		EnforcedResult: EnforcedResultPassed,
		ShadowResult:   ShadowResultNone,
		Rulesets:       make([]EvaluatedRulesetResult, 0, len(activeOrShadow)),
		Requirements:   make([]CollapsedRequirement, 0),
		PRAuthorID:     strings.TrimSpace(req.PR.AuthorID),
		PRInitiatorID:  strings.TrimSpace(req.PR.InitiatorID),
		LastPusherID:   strings.TrimSpace(req.PR.LastPusherID),
	}
	if outcome.BaseOID == "" {
		outcome.BaseOID = strings.TrimSpace(req.PR.BaseCommitOID)
	}
	if outcome.HeadOID == "" {
		outcome.HeadOID = strings.TrimSpace(req.PR.HeadCommitOID)
	}

	hasShadow := false
	shadowFailed := false
	var failingRuleIDs []string
	var flatUnmet []UnmetRequirement
	reqMap := make(map[string]*CollapsedRequirement)

	if req.PR.IsDraft && hasActiveRuleset(activeOrShadow) {
		outcome.EnforcedResult = EnforcedResultFailed
		flatUnmet = append(flatUnmet, UnmetRequirement{
			Code:    "PR_DRAFT",
			Message: "draft pull request cannot be merged",
		})
	}

	for _, rs := range activeOrShadow {
		if rs.Enforcement == EnforcementEvaluate {
			hasShadow = true
		}
		rsOut := EvaluatedRulesetResult{
			RulesetID:     rs.ID,
			Name:          rs.Name,
			ScopeType:     rs.ScopeType,
			ScopeID:       rs.ScopeID,
			ScopePath:     rs.ScopePath,
			Category:      rs.TargetCategory,
			Enforcement:   rs.Enforcement,
			PolicyVersion: rs.PolicyVersion,
			Rules:         make([]EvaluatedRuleResult, 0, len(rs.Rules)),
		}

		for _, rule := range rs.Rules {
			var rr EvaluatedRuleResult
			switch rule.RuleType {
			case RuleCodeOwnersReview:
				rr = codeownersResults[rule.ID]
			case RulePullRequestApprovals:
				rr = evaluatePRApprovalsRule(rule, req.PR, req.Principals, consumedCodeowners)
			case RuleRequiredStatusChecks:
				if req.SkipStatusChecksForEnqueue {
					rr = EvaluatedRuleResult{
						RuleID:   rule.ID,
						RuleType: rule.RuleType,
						Result:   RuleResultPass,
					}
				} else {
					rr = evaluateRequiredStatusChecksRule(rule, req.PR, outcome.BaseOID, req.Checks)
				}
			case RuleRequireConversationResolved:
				rr = evaluateConversationResolutionRule(rule, req.PR)
			case RuleAllowedMergeMethods:
				rr = evaluateAllowedMergeMethodsRule(rule, req.MergeMethod, allowedMethods, hasMergeMethodRule)
			case RuleMergeQueue:
				rr = evaluateMergeQueueRule(rule, req.IsQueueLand)
			case RuleRequiredLinearHistory:
				rr = evaluateLinearHistoryRule(rule, req.PR, req.MergeMethod)
			case RuleRequiredSignatures:
				rr = evaluateSignaturesRule(rule, req.PR)
			case RuleRequiredSignoff:
				rr = evaluateSignoffRule(rule, req.PR)
			case RuleCommitMessagePattern, RuleCommitAuthorEmailPattern, RuleCommitterEmailPattern:
				rr = evaluateCommitPatternRule(rule, req.PR)
			case RuleFilePathRestriction:
				rr = evaluateFilePathRestrictionRule(rule, req.PR)
			case RuleMaxFilePathLength:
				rr = evaluateMaxFilePathLengthRule(rule, req.PR)
			case RuleFileExtensionRestriction:
				rr = evaluateFileExtensionRestrictionRule(rule, req.PR)
			case RuleMaxFileSize:
				rr = evaluateMaxFileSizeRule(rule, req.PR)
			default:
				rr = EvaluatedRuleResult{
					RuleID:   rule.ID,
					RuleType: rule.RuleType,
					Result:   RuleResultPass,
				}
			}

			rsOut.Rules = append(rsOut.Rules, rr)

			if rs.Enforcement == EnforcementActive {
				reqKey := requirementKeyForRule(rule)
				cr, ok := reqMap[reqKey]
				if !ok {
					cr = &CollapsedRequirement{
						Requirement: reqKey,
						Result:      RuleResultPass,
					}
					reqMap[reqKey] = cr
				}
				cr.Sources = append(cr.Sources, rule.ID)
				if rr.Result == RuleResultFail {
					cr.Result = RuleResultFail
					outcome.EnforcedResult = EnforcedResultFailed
					failingRuleIDs = append(failingRuleIDs, rule.ID)
					for _, u := range rr.UnmetRequirements {
						flatUnmet = append(flatUnmet, UnmetRequirement{
							Code:    u.Code,
							Message: u.Detail,
						})
					}
				}
			} else if rs.Enforcement == EnforcementEvaluate && rr.Result == RuleResultFail {
				shadowFailed = true
			}
		}

		outcome.Rulesets = append(outcome.Rulesets, rsOut)
	}

	if hasShadow {
		if shadowFailed {
			outcome.ShadowResult = ShadowResultEvaluateFailed
		} else {
			outcome.ShadowResult = ShadowResultEvaluatePassed
		}
	}

	sort.Strings(failingRuleIDs)
	outcome.FailingRuleIDs = failingRuleIDs
	outcome.UnmetRequirements = flatUnmet
	outcome.Mergeable = outcome.EnforcedResult == EnforcedResultPassed
	outcome.Eligible = outcome.Mergeable
	outcome.EvaluatedPolicyDigest = ComputeEvaluatedPolicyDigest(activeOrShadow, outcome.BaseOID, outcome.HeadOID, failingRuleIDs)

	reqKeys := make([]string, 0, len(reqMap))
	for k := range reqMap {
		reqKeys = append(reqKeys, k)
	}
	sort.Strings(reqKeys)
	for _, k := range reqKeys {
		cr := reqMap[k]
		sort.Strings(cr.Sources)
		outcome.Requirements = append(outcome.Requirements, *cr)
	}
	return outcome
}

// ApplyViewerBypassOverlay computes per-viewer bypass metadata in RAM without mutating the cached outcome.
// Phase 2.3 ships with no bypass execution yet, so all failing active rules report viewer_can_bypass = false.
func ApplyViewerBypassOverlay(cached *RulesetEvaluationOutcome, _ *PrincipalFact) *RulesetEvaluationOutcome {
	if cached == nil {
		return nil
	}
	cp := *cached
	cp.FailingRuleIDs = append([]string(nil), cached.FailingRuleIDs...)
	cp.Requirements = append([]CollapsedRequirement(nil), cached.Requirements...)
	cp.UnmetRequirements = append([]UnmetRequirement(nil), cached.UnmetRequirements...)
	cp.Rulesets = make([]EvaluatedRulesetResult, len(cached.Rulesets))
	reason := "BYPASS_NOT_ENABLED"
	for i, rs := range cached.Rulesets {
		rsCopy := rs
		rsCopy.Rules = make([]EvaluatedRuleResult, len(rs.Rules))
		for j, r := range rs.Rules {
			rCopy := r
			rCopy.ViewerCanBypass = false
			rCopy.ViewerBypassAuthority = nil
			if rCopy.Result == RuleResultFail && rs.Enforcement == EnforcementActive {
				msg := reason
				rCopy.NotBypassableReason = &msg
			} else {
				rCopy.NotBypassableReason = nil
			}
			rsCopy.Rules[j] = rCopy
		}
		cp.Rulesets[i] = rsCopy
	}
	return &cp
}

func hasActiveRuleset(rulesets []*Ruleset) bool {
	for _, rs := range rulesets {
		if rs != nil && rs.Enforcement == EnforcementActive {
			return true
		}
	}
	return false
}

func composeActiveMergeMethods(rulesets []*Ruleset) ([]string, bool) {
	allowed := append([]string(nil), AllMergeMethods...)
	hasRule := false
	linearHistory := false

	for _, rs := range rulesets {
		if rs == nil || rs.Enforcement != EnforcementActive {
			continue
		}
		for _, rule := range rs.Rules {
			switch rule.RuleType {
			case RuleAllowedMergeMethods:
				var p AllowedMergeMethodsParams
				if err := json.Unmarshal(rule.Params, &p); err == nil && len(p.Methods) > 0 {
					hasRule = true
					allowed = intersectStringSlices(allowed, p.Methods)
				}
			case RuleRequiredLinearHistory:
				linearHistory = true
			}
		}
	}
	if linearHistory {
		filtered := make([]string, 0, len(allowed))
		for _, m := range allowed {
			if m != "merge" {
				filtered = append(filtered, m)
			}
		}
		allowed = filtered
	}
	return allowed, hasRule
}

func intersectStringSlices(a, b []string) []string {
	set := make(map[string]struct{}, len(b))
	for _, v := range b {
		set[strings.ToLower(strings.TrimSpace(v))] = struct{}{}
	}
	out := make([]string, 0, len(a))
	for _, v := range a {
		if _, ok := set[strings.ToLower(strings.TrimSpace(v))]; ok {
			out = append(out, v)
		}
	}
	return out
}

func evaluateCodeOwnersRule(
	rule RulesetRule,
	pr PREvaluationFacts,
	principals map[string]PrincipalFact,
) (EvaluatedRuleResult, map[string]struct{}) {
	var p CodeOwnersReviewParams
	_ = json.Unmarshal(rule.Params, &p)
	if p.MinApprovalsPerOwnerGroup <= 0 {
		p.MinApprovalsPerOwnerGroup = 1
	}
	minRole := normalizeRoleDefault(p.MinRole, "write")
	allowedKinds := normalizeKindsDefault(p.EligiblePrincipalKinds)
	failOnParseErr := p.FailOnParseError == nil || *p.FailOnParseError
	protectFile := p.ProtectCodeownersFile == nil || *p.ProtectCodeownersFile

	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	consumed := make(map[string]struct{})

	co := pr.Codeowners
	if co == nil {
		return out, consumed
	}
	if co.DiffTooLarge {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CODEOWNERS_DIFF_TOO_LARGE",
			Detail: "PR diff exceeds 100,000 changed paths ceiling for CODEOWNERS evaluation",
		})
		return out, consumed
	}
	if co.ParseError != "" && failOnParseErr {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CODEOWNERS_PARSE_ERROR",
			Detail: fmt.Sprintf("target-branch CODEOWNERS parse error: %s", co.ParseError),
		})
		return out, consumed
	}
	if p.RequireOwnerForAllPaths && len(co.UnownedPaths) > 0 {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CODEOWNERS_UNOWNED_PATH",
			Needed: len(co.UnownedPaths),
			Detail: fmt.Sprintf("%d changed path(s) have no matching CODEOWNERS entry", len(co.UnownedPaths)),
		})
	}

	validApprovers := make(map[string]QualifyingApprover)
	for _, a := range pr.Approvals {
		actorID := strings.TrimSpace(a.ActorID)
		if actorID == "" {
			continue
		}
		if reason := checkUniversalSoD(actorID, pr); reason != "" {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: reason})
			continue
		}
		pf := resolvePrincipalFact(actorID, a.ActorKind, principals)
		if !slices.Contains(allowedKinds, pf.ActorKind) {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "PRINCIPAL_KIND_EXCLUDED"})
			continue
		}
		if !roleMeetsMinimum(pf.RepoRole, minRole) {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "INSUFFICIENT_ROLE"})
			continue
		}
		validApprovers[actorID] = QualifyingApprover{
			ActorID:          actorID,
			ActorKind:        pf.ActorKind,
			RoleAtEvaluation: pf.RepoRole,
		}
	}

	approverSet := make(map[string]QualifyingApprover)
	for _, g := range co.Groups {
		if g.IsCodeownersFile && !protectFile {
			continue
		}
		eligibleMembers := make(map[string]struct{})
		for _, memberID := range g.EligiblePrincipalIDs {
			memberID = strings.TrimSpace(memberID)
			if memberID == "" {
				continue
			}
			pf := resolvePrincipalFact(memberID, "", principals)
			if !slices.Contains(allowedKinds, pf.ActorKind) {
				continue
			}
			if !roleMeetsMinimum(pf.RepoRole, minRole) {
				continue
			}
			eligibleMembers[memberID] = struct{}{}
		}
		if len(eligibleMembers) == 0 {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "CODEOWNERS_GROUP_UNSATISFIABLE",
				Needed: p.MinApprovalsPerOwnerGroup,
				Detail: fmt.Sprintf("CODEOWNERS group %q has zero eligible members meeting role %s", g.GroupID, minRole),
			})
			continue
		}

		groupApprovals := 0
		for memberID := range eligibleMembers {
			if qa, ok := validApprovers[memberID]; ok {
				groupApprovals++
				consumed[memberID] = struct{}{}
				approverSet[memberID] = qa
			}
		}
		if groupApprovals < p.MinApprovalsPerOwnerGroup {
			out.Result = RuleResultFail
			needed := p.MinApprovalsPerOwnerGroup - groupApprovals
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "CODEOWNERS_APPROVAL_REQUIRED",
				Needed: needed,
				Detail: fmt.Sprintf("CODEOWNERS group %q requires %d more approval(s)", g.GroupID, needed),
			})
		}
	}

	if protectFile && co.CodeownersFileChanged && len(co.CodeownersFileOwners) > 0 {
		approved := false
		for _, ownerID := range co.CodeownersFileOwners {
			if qa, ok := validApprovers[strings.TrimSpace(ownerID)]; ok {
				approved = true
				consumed[qa.ActorID] = struct{}{}
				approverSet[qa.ActorID] = qa
			}
		}
		if !approved {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "CODEOWNERS_FILE_PROTECTED",
				Needed: 1,
				Detail: "modifying CODEOWNERS requires approval from target-branch CODEOWNERS owners or repo admins",
			})
		}
	}

	out.Approvers = sortedQualifyingApprovers(approverSet)
	return out, consumed
}

func evaluatePRApprovalsRule(
	rule RulesetRule,
	pr PREvaluationFacts,
	principals map[string]PrincipalFact,
	consumedCodeowners map[string]struct{},
) EvaluatedRuleResult {
	var p PullRequestApprovalsParams
	_ = json.Unmarshal(rule.Params, &p)
	minRole := normalizeRoleDefault(p.MinRole, "write")
	allowedKinds := normalizeKindsDefault(p.EligiblePrincipalKinds)
	blockOnCR := p.BlockOnChangesRequested == nil || *p.BlockOnChangesRequested

	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}

	commitAuthors := make(map[string]struct{}, len(pr.CommitAuthorIDs))
	for _, ca := range pr.CommitAuthorIDs {
		if t := strings.TrimSpace(ca); t != "" {
			commitAuthors[t] = struct{}{}
		}
	}

	if blockOnCR {
		var blockingCR []string
		for _, cr := range pr.ChangesRequested {
			actorID := strings.TrimSpace(cr.ActorID)
			if actorID == "" {
				continue
			}
			pf := resolvePrincipalFact(actorID, cr.ActorKind, principals)
			if !slices.Contains(allowedKinds, pf.ActorKind) {
				continue
			}
			if !roleMeetsMinimum(pf.RepoRole, minRole) {
				continue
			}
			if len(p.AllowedTeamIDs) > 0 && !hasAnyTeam(pf.TeamIDs, p.AllowedTeamIDs) {
				continue
			}
			blockingCR = append(blockingCR, actorID)
		}
		if len(blockingCR) > 0 {
			sort.Strings(blockingCR)
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "CHANGES_REQUESTED",
				Needed: len(blockingCR),
				Detail: fmt.Sprintf("changes requested by %s", strings.Join(blockingCR, ", ")),
			})
		}
	}

	qualifying := make(map[string]QualifyingApprover)
	for _, a := range pr.Approvals {
		actorID := strings.TrimSpace(a.ActorID)
		if actorID == "" {
			continue
		}
		if reason := checkUniversalSoD(actorID, pr); reason != "" {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: reason})
			continue
		}
		pf := resolvePrincipalFact(actorID, a.ActorKind, principals)
		if !slices.Contains(allowedKinds, pf.ActorKind) {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "PRINCIPAL_KIND_EXCLUDED"})
			continue
		}
		if !roleMeetsMinimum(pf.RepoRole, minRole) {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "INSUFFICIENT_ROLE"})
			continue
		}
		if len(p.AllowedTeamIDs) > 0 && !hasAnyTeam(pf.TeamIDs, p.AllowedTeamIDs) {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "TEAM_NOT_ALLOWED"})
			continue
		}
		// Precedence (ADR-0007 §2.1 A2): require_last_push_approval applies even when
		// preserve_approvals_on_identical_tree keeps the approval alive.
		if p.RequireLastPushApproval && pr.LastPusherID != "" && actorID == strings.TrimSpace(pr.LastPusherID) {
			out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "LAST_PUSHER_EXCLUDED"})
			continue
		}
		if p.DismissStaleReviewsOnPush && pr.HeadCommitOID != "" && a.CommitOID != pr.HeadCommitOID {
			identicalTree := p.PreserveApprovalsOnIdenticalTr &&
				pr.HeadTreeOID != "" &&
				a.TreeOID != "" &&
				a.TreeOID == pr.HeadTreeOID
			if !identicalTree {
				out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "STALE_APPROVAL"})
				continue
			}
		}
		if p.ExcludeCommitAuthors {
			if _, isCommitAuthor := commitAuthors[actorID]; isCommitAuthor {
				out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "COMMIT_AUTHOR_EXCLUDED"})
				continue
			}
		}
		if p.DistinctFromCodeowners {
			if _, usedByCO := consumedCodeowners[actorID]; usedByCO {
				out.IgnoredApprovals = append(out.IgnoredApprovals, IgnoredApproval{ActorID: actorID, Reason: "CONSUMED_BY_CODEOWNERS"})
				continue
			}
		}

		qualifying[actorID] = QualifyingApprover{
			ActorID:          actorID,
			ActorKind:        pf.ActorKind,
			RoleAtEvaluation: pf.RepoRole,
		}
	}

	out.Approvers = sortedQualifyingApprovers(qualifying)
	if len(qualifying) < p.MinApprovals {
		out.Result = RuleResultFail
		needed := p.MinApprovals - len(qualifying)
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "APPROVALS_SHORT",
			Needed: needed,
			Detail: fmt.Sprintf("%d more %s+ approval(s) required (got %d/%d)", needed, minRole, len(qualifying), p.MinApprovals),
		})
	}
	return out
}

func evaluateRequiredStatusChecksRule(
	rule RulesetRule,
	pr PREvaluationFacts,
	expectedBaseOID string,
	checks []CommitCheckFact,
) EvaluatedRuleResult {
	var p RequiredStatusChecksParams
	_ = json.Unmarshal(rule.Params, &p)

	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}

	if p.RequireBranchUpToDate && expectedBaseOID != "" && pr.BaseCommitOID != "" && pr.BaseCommitOID != expectedBaseOID {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "BRANCH_OUT_OF_DATE",
			Detail: fmt.Sprintf("PR base %s is behind target %s", pr.BaseCommitOID, expectedBaseOID),
		})
	}

	for _, binding := range p.Checks {
		allowSkipped := binding.AllowSkipped == nil || *binding.AllowSkipped
		allowNeutral := binding.AllowNeutral == nil || *binding.AllowNeutral

		var matchedCheck *CommitCheckFact
		sawUntrusted := false
		for i := range checks {
			c := &checks[i]
			if c.CheckName != binding.CheckName {
				continue
			}
			if checkMatchesProvenance(binding, *c) {
				matchedCheck = c
				break
			}
			sawUntrusted = true
		}

		if matchedCheck == nil {
			out.Result = RuleResultFail
			if sawUntrusted {
				out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
					Code:   "CHECK_UNTRUSTED",
					Detail: fmt.Sprintf("required check %q only has untrusted or mismatched provenance runs", binding.CheckName),
				})
			} else {
				out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
					Code:   "CHECK_PENDING",
					Detail: fmt.Sprintf("required check %q has not completed", binding.CheckName),
				})
			}
			continue
		}

		conclusion := strings.ToUpper(strings.TrimSpace(matchedCheck.Conclusion))
		switch conclusion {
		case "SUCCESS", "PASSED":
			// PASS
		case "SKIPPED":
			if !allowSkipped {
				out.Result = RuleResultFail
				out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
					Code:   "CHECK_SKIPPED_DISALLOWED",
					Detail: fmt.Sprintf("required check %q finished SKIPPED (allow_skipped=false)", binding.CheckName),
				})
			}
		case "NEUTRAL":
			if !allowNeutral {
				out.Result = RuleResultFail
				out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
					Code:   "CHECK_NEUTRAL_DISALLOWED",
					Detail: fmt.Sprintf("required check %q finished NEUTRAL (allow_neutral=false)", binding.CheckName),
				})
			}
		case "QUEUED", "IN_PROGRESS", "INFRA_ERROR":
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "CHECK_PENDING",
				Detail: fmt.Sprintf("required check %q is %s", binding.CheckName, conclusion),
			})
		default:
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "CHECK_FAILED",
				Detail: fmt.Sprintf("required check %q failed with %s", binding.CheckName, conclusion),
			})
		}
	}

	return out
}

func checkMatchesProvenance(binding RequiredStatusCheckBinding, c CommitCheckFact) bool {
	wantApp := strings.TrimSpace(binding.AppID)
	if wantApp == "" {
		wantApp = RunSourceID
	}
	if strings.TrimSpace(c.AppID) != wantApp {
		return false
	}
	wfSource := strings.ToLower(strings.TrimSpace(c.WorkflowSource))
	if wfSource == "pr_head" {
		return false
	}
	if wantSrc := strings.ToLower(strings.TrimSpace(binding.WorkflowSource)); wantSrc != "" && wfSource != wantSrc {
		return false
	}
	if wantPath := strings.TrimSpace(binding.WorkflowPath); wantPath != "" && strings.TrimSpace(c.WorkflowPath) != wantPath {
		return false
	}
	pool := strings.ToLower(strings.TrimSpace(c.RunnerPool))
	poolClass := strings.ToLower(strings.TrimSpace(c.RunnerPoolClass))
	if pool == UntrustedPRPool || poolClass == "untrusted" || poolClass == UntrustedPRPool {
		return false
	}
	if pool != "" && !IsTrustedRunnerPool(pool) {
		return false
	}
	wantPool := strings.ToLower(strings.TrimSpace(binding.RunnerPoolClass))
	switch wantPool {
	case "", "trusted":
		if pool == "" && poolClass == "" {
			return false
		}
		if poolClass != "" && poolClass != "trusted" && poolClass != "protected" && poolClass != "gate" {
			return false
		}
	case "protected":
		if pool != "protected" && poolClass != "protected" {
			return false
		}
	case "gate":
		if pool != "gate" && poolClass != "gate" {
			return false
		}
	default:
		return false
	}
	return true
}

func evaluateConversationResolutionRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.UnresolvedThreadCount > 0 {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "UNRESOLVED_CONVERSATIONS",
			Needed: pr.UnresolvedThreadCount,
			Detail: fmt.Sprintf("%d unresolved review thread(s) remain", pr.UnresolvedThreadCount),
		})
	}
	return out
}

func evaluateAllowedMergeMethodsRule(rule RulesetRule, method string, composedAllowed []string, hasRule bool) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if !hasRule {
		return out
	}
	if len(composedAllowed) == 0 {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "MERGE_METHOD_CONFLICT",
			Detail: "composed allowed_merge_methods intersection is empty",
		})
		return out
	}
	norm := strings.ToLower(strings.TrimSpace(method))
	if norm != "" && !slices.Contains(composedAllowed, norm) {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "MERGE_METHOD_DISALLOWED",
			Detail: fmt.Sprintf("merge method %q is not in allowed methods [%s]", norm, strings.Join(composedAllowed, ", ")),
		})
	}
	return out
}

func evaluateMergeQueueRule(rule RulesetRule, isQueueLand bool) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if !isQueueLand {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "MERGE_QUEUE_REQUIRED",
			Detail: "direct merge is blocked while merge_queue rule is active; enqueue PR via merge queue",
		})
	}
	return out
}

func evaluateLinearHistoryRule(rule RulesetRule, pr PREvaluationFacts, mergeMethod string) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	method := strings.ToLower(strings.TrimSpace(mergeMethod))
	if method == "merge" {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "LINEAR_HISTORY_REQUIRED",
			Detail: "merge method creates a merge commit; branch requires linear commit history (use squash, rebase, or fast_forward)",
		})
		return out
	}
	if method == "squash" {
		return out
	}
	if pr.ContentUnavailable {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "LINEAR_HISTORY_REQUIRED",
			Detail: contentUnavailableDetail("required_linear_history", pr.ContentUnavailableReason),
		})
		return out
	}
	if pr.Content != nil && len(pr.Content.Commits) > 0 {
		for _, c := range pr.Content.Commits {
			if len(c.ParentOIDs) > 1 {
				out.Result = RuleResultFail
				out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
					Code:   "LINEAR_HISTORY_REQUIRED",
					Detail: fmt.Sprintf("commit %s is a merge commit; branch requires linear commit history", c.OID),
				})
				return out
			}
		}
		return out
	}
	switch method {
	case "rebase", "fast_forward":
		return out
	}
	if !pr.IsLinearHistory {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "LINEAR_HISTORY_REQUIRED",
			Detail: "branch requires linear commit history (use squash, rebase, or fast_forward)",
		})
	}
	return out
}

func evaluateSignaturesRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.ContentUnavailable {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "SIGNED_COMMITS_REQUIRED",
			Detail: contentUnavailableDetail("required_signatures", pr.ContentUnavailableReason),
		})
		return out
	}
	if pr.Content != nil && len(pr.Content.Commits) > 0 {
		for _, c := range pr.Content.Commits {
			if !c.SignatureVerified && !strings.EqualFold(strings.TrimSpace(c.SignatureStatus), "VERIFIED") {
				status := strings.TrimSpace(c.SignatureStatus)
				if status == "" {
					status = "UNVERIFIED"
				}
				out.Result = RuleResultFail
				out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
					Code:   "SIGNED_COMMITS_REQUIRED",
					Detail: fmt.Sprintf("commit %s signature status is %s (VERIFIED required)", c.OID, status),
				})
			}
		}
		return out
	}
	if !pr.SignatureVerified {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "SIGNED_COMMITS_REQUIRED",
			Detail: "branch requires verified commit signatures",
		})
	}
	return out
}

func evaluateSignoffRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.ContentUnavailable || pr.Content == nil {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CONTENT_EVALUATION_UNAVAILABLE",
			Detail: contentUnavailableDetail("required_signoff", pr.ContentUnavailableReason),
		})
		return out
	}
	for _, c := range pr.Content.Commits {
		if !hasSignedOffByTrailer(c.Message) {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "COMMIT_SIGNOFF_REQUIRED",
				Detail: fmt.Sprintf("commit %s is missing a Signed-off-by: trailer", c.OID),
			})
		}
	}
	return out
}

func evaluateCommitPatternRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.ContentUnavailable || pr.Content == nil {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CONTENT_EVALUATION_UNAVAILABLE",
			Detail: contentUnavailableDetail(string(rule.RuleType), pr.ContentUnavailableReason),
		})
		return out
	}
	var p MetadataPatternRuleParams
	if err := json.Unmarshal(rule.Params, &p); err != nil || strings.TrimSpace(p.Pattern) == "" {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "INVALID_RULE_PARAMS",
			Detail: fmt.Sprintf("%s has invalid pattern configuration", rule.RuleType),
		})
		return out
	}
	var re *regexp.Regexp
	op := strings.ToLower(strings.TrimSpace(p.Operator))
	if op == "" || op == "regex" {
		compiled, err := regexp.Compile(p.Pattern)
		if err != nil {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "INVALID_RULE_PARAMS",
				Detail: fmt.Sprintf("%s invalid regex %q: %v", rule.RuleType, p.Pattern, err),
			})
			return out
		}
		re = compiled
	}
	for _, c := range pr.Content.Commits {
		var value, code, detail string
		switch rule.RuleType {
		case RuleCommitMessagePattern:
			value = c.Message
			code = "COMMIT_MESSAGE_PATTERN_VIOLATION"
			detail = fmt.Sprintf("commit %s message violates pattern %q", c.OID, p.Pattern)
		case RuleCommitAuthorEmailPattern:
			value = c.AuthorEmail
			code = "COMMIT_AUTHOR_EMAIL_PATTERN_VIOLATION"
			detail = fmt.Sprintf("commit %s author email %q violates pattern %q", c.OID, c.AuthorEmail, p.Pattern)
		case RuleCommitterEmailPattern:
			value = c.CommitterEmail
			code = "COMMITTER_EMAIL_PATTERN_VIOLATION"
			detail = fmt.Sprintf("commit %s committer email %q violates pattern %q", c.OID, c.CommitterEmail, p.Pattern)
		}
		if !matchMetadataPattern(p, re, value) {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   code,
				Detail: detail,
			})
		}
	}
	return out
}

func evaluateFilePathRestrictionRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.ContentUnavailable || pr.Content == nil {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CONTENT_EVALUATION_UNAVAILABLE",
			Detail: contentUnavailableDetail("file_path_restriction", pr.ContentUnavailableReason),
		})
		return out
	}
	var p FilePathRestrictionParams
	if err := json.Unmarshal(rule.Params, &p); err != nil {
		return out
	}
	for _, f := range pr.Content.Files {
		if strings.EqualFold(strings.TrimSpace(f.ChangeKind), "delete") {
			continue
		}
		path := strings.TrimPrefix(strings.TrimSpace(f.Path), "/")
		if path == "" {
			continue
		}
		if matchesAnyWildmatch(p.Patterns, path) && !matchesAnyWildmatch(p.Exceptions, path) {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "FILE_PATH_RESTRICTED",
				Detail: fmt.Sprintf("file path %q is restricted by push ruleset", path),
			})
		}
	}
	return out
}

func evaluateMaxFilePathLengthRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.ContentUnavailable || pr.Content == nil {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CONTENT_EVALUATION_UNAVAILABLE",
			Detail: contentUnavailableDetail("max_file_path_length", pr.ContentUnavailableReason),
		})
		return out
	}
	var p MaxFilePathLengthParams
	if err := json.Unmarshal(rule.Params, &p); err != nil || p.MaxPathLength <= 0 {
		return out
	}
	for _, f := range pr.Content.Files {
		if strings.EqualFold(strings.TrimSpace(f.ChangeKind), "delete") {
			continue
		}
		path := strings.TrimPrefix(strings.TrimSpace(f.Path), "/")
		if n := utf8.RuneCountInString(path); n > p.MaxPathLength {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "MAX_FILE_PATH_LENGTH_EXCEEDED",
				Detail: fmt.Sprintf("path %q length %d exceeds limit of %d characters", path, n, p.MaxPathLength),
			})
		}
	}
	return out
}

func evaluateFileExtensionRestrictionRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.ContentUnavailable || pr.Content == nil {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CONTENT_EVALUATION_UNAVAILABLE",
			Detail: contentUnavailableDetail("file_extension_restriction", pr.ContentUnavailableReason),
		})
		return out
	}
	var p FileExtensionRestrictionParams
	if err := json.Unmarshal(rule.Params, &p); err != nil || len(p.Extensions) == 0 {
		return out
	}
	extSet := make(map[string]struct{}, len(p.Extensions))
	for _, raw := range p.Extensions {
		if norm := normalizePushFileExtension(raw); norm != "" {
			extSet[norm] = struct{}{}
		}
	}
	for _, f := range pr.Content.Files {
		if strings.EqualFold(strings.TrimSpace(f.ChangeKind), "delete") {
			continue
		}
		path := strings.TrimPrefix(strings.TrimSpace(f.Path), "/")
		ext := extractLowerFileExt(path)
		if ext == "" {
			continue
		}
		if _, restricted := extSet[ext]; restricted && !matchesAnyWildmatch(p.Exceptions, path) {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "FILE_EXTENSION_RESTRICTED",
				Detail: fmt.Sprintf("file %q has restricted extension %q", path, ext),
			})
		}
	}
	return out
}

func evaluateMaxFileSizeRule(rule RulesetRule, pr PREvaluationFacts) EvaluatedRuleResult {
	out := EvaluatedRuleResult{
		RuleID:   rule.ID,
		RuleType: rule.RuleType,
		Result:   RuleResultPass,
	}
	if pr.ContentUnavailable || pr.Content == nil {
		out.Result = RuleResultFail
		out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
			Code:   "CONTENT_EVALUATION_UNAVAILABLE",
			Detail: contentUnavailableDetail("max_file_size", pr.ContentUnavailableReason),
		})
		return out
	}
	var p MaxFileSizeParams
	if err := json.Unmarshal(rule.Params, &p); err != nil || p.MaxFileSizeBytes <= 0 {
		return out
	}
	for _, f := range pr.Content.Files {
		if strings.EqualFold(strings.TrimSpace(f.ChangeKind), "delete") {
			continue
		}
		path := strings.TrimPrefix(strings.TrimSpace(f.Path), "/")
		if f.SizeBytes > p.MaxFileSizeBytes {
			out.Result = RuleResultFail
			out.UnmetRequirements = append(out.UnmetRequirements, RuleUnmetRequirement{
				Code:   "MAX_FILE_SIZE_EXCEEDED",
				Detail: fmt.Sprintf("file %q size %d bytes exceeds limit of %d bytes", path, f.SizeBytes, p.MaxFileSizeBytes),
			})
		}
	}
	return out
}

func contentUnavailableDetail(ruleName, reason string) string {
	if strings.TrimSpace(reason) != "" {
		return fmt.Sprintf("%s could not be evaluated (fail closed): %s", ruleName, strings.TrimSpace(reason))
	}
	return fmt.Sprintf("%s could not be evaluated: PR content/commits unavailable (fail closed)", ruleName)
}

func hasSignedOffByTrailer(msg string) bool {
	for _, line := range strings.Split(msg, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Signed-off-by:") {
			return true
		}
	}
	return false
}

func matchMetadataPattern(p MetadataPatternRuleParams, re *regexp.Regexp, value string) bool {
	var matched bool
	switch strings.ToLower(strings.TrimSpace(p.Operator)) {
	case "starts_with":
		matched = strings.HasPrefix(value, p.Pattern)
	case "ends_with":
		matched = strings.HasSuffix(value, p.Pattern)
	case "contains":
		matched = strings.Contains(value, p.Pattern)
	default: // "regex"
		if re != nil {
			matched = re.MatchString(value)
		} else {
			matched = true
		}
	}
	if p.Negate {
		return !matched
	}
	return matched
}

func matchesAnyWildmatch(patterns []string, path string) bool {
	for _, pat := range patterns {
		p := strings.TrimPrefix(strings.TrimSpace(pat), "/")
		if p != "" && Wildmatch(p, path) {
			return true
		}
	}
	return false
}

func extractLowerFileExt(path string) string {
	base := path
	if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
		base = base[slash+1:]
	}
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot == len(base)-1 {
		return ""
	}
	return strings.ToLower(base[dot:])
}

func checkUniversalSoD(actorID string, pr PREvaluationFacts) string {
	if pr.AuthorID != "" && actorID == strings.TrimSpace(pr.AuthorID) {
		return "PR_AUTHOR"
	}
	if pr.InitiatorID != "" && actorID == strings.TrimSpace(pr.InitiatorID) {
		return "PR_INITIATOR"
	}
	return ""
}

func resolvePrincipalFact(actorID, fallbackKind string, principals map[string]PrincipalFact) PrincipalFact {
	if pf, ok := principals[actorID]; ok {
		if strings.TrimSpace(pf.ActorKind) == "" {
			pf.ActorKind = normalizeKindDefault(fallbackKind)
		} else {
			pf.ActorKind = strings.ToLower(strings.TrimSpace(pf.ActorKind))
		}
		pf.RepoRole = strings.ToLower(strings.TrimSpace(pf.RepoRole))
		return pf
	}
	return PrincipalFact{
		PrincipalID: actorID,
		ActorKind:   normalizeKindDefault(fallbackKind),
		RepoRole:    "read",
	}
}

func normalizeKindDefault(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return "human"
	}
	return k
}

func normalizeRoleDefault(role, fallback string) string {
	r := strings.ToLower(strings.TrimSpace(role))
	if r == "" {
		return fallback
	}
	return r
}

func normalizeKindsDefault(kinds []string) []string {
	if len(kinds) == 0 {
		return []string{"human"}
	}
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		if norm := strings.ToLower(strings.TrimSpace(k)); norm != "" {
			out = append(out, norm)
		}
	}
	if len(out) == 0 {
		return []string{"human"}
	}
	return out
}

func roleMeetsMinimum(actual, minimum string) bool {
	ranks := map[string]int{
		"read":       1,
		"write":      2,
		"maintainer": 3,
		"admin":      4,
		"owner":      5,
	}
	got := ranks[strings.ToLower(strings.TrimSpace(actual))]
	want := ranks[strings.ToLower(strings.TrimSpace(minimum))]
	return want > 0 && got >= want
}

func hasAnyTeam(memberTeams, allowedTeams []string) bool {
	if len(memberTeams) == 0 || len(allowedTeams) == 0 {
		return false
	}
	allowed := make(map[string]struct{}, len(allowedTeams))
	for _, t := range allowedTeams {
		allowed[strings.TrimSpace(t)] = struct{}{}
	}
	for _, t := range memberTeams {
		if _, ok := allowed[strings.TrimSpace(t)]; ok {
			return true
		}
	}
	return false
}

func sortedQualifyingApprovers(m map[string]QualifyingApprover) []QualifyingApprover {
	if len(m) == 0 {
		return nil
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]QualifyingApprover, 0, len(ids))
	for _, id := range ids {
		out = append(out, m[id])
	}
	return out
}

func requirementKeyForRule(rule RulesetRule) string {
	switch rule.RuleType {
	case RulePullRequestApprovals:
		var p PullRequestApprovalsParams
		_ = json.Unmarshal(rule.Params, &p)
		return "approvals:" + normalizeRoleDefault(p.MinRole, "write")
	case RuleCodeOwnersReview:
		return "approvals:codeowners"
	case RuleRequiredStatusChecks:
		return "checks:required"
	case RuleRequireConversationResolved:
		return "conversations:resolved"
	case RuleAllowedMergeMethods:
		return "merge_methods:allowed"
	case RuleMergeQueue:
		return "merge_queue:required"
	default:
		return string(rule.RuleType)
	}
}
