package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	// ErrPreconditionFailed indicates an If-Match optimistic concurrency version mismatch (HTTP 412).
	ErrPreconditionFailed = errors.New("precondition failed")
	// ErrRulesetConflict indicates a save-time ruleset composition conflict (HTTP 422 RULESET_CONFLICT).
	ErrRulesetConflict = errors.New("ruleset composition conflict")
	// ErrMergeQueueOwnedByAncestor indicates a lower scope attempted to define merge_queue when an ancestor owns it (HTTP 422 MERGE_QUEUE_OWNED_BY_ANCESTOR).
	ErrMergeQueueOwnedByAncestor = errors.New("merge_queue is owned by an ancestor ruleset")
	// ErrUnsupportedRuleType indicates a schema-reserved or unknown rule type (HTTP 422).
	ErrUnsupportedRuleType = errors.New("unsupported rule type")
	// ErrPolicyScopeRequired indicates a policy-relevant mutation drops an ancestor ruleset without caller admin authority (HTTP 403 POLICY_SCOPE_REQUIRED).
	ErrPolicyScopeRequired = errors.New("policy scope admin authority required")
	// ErrDuplicateRulesetName indicates a ruleset with the same name already exists in the scope (HTTP 409).
	ErrDuplicateRulesetName = errors.New("ruleset name already exists in scope")
)

// RulesetScopeType identifies whether a ruleset is attached to an organization or repository.
type RulesetScopeType string

const (
	RulesetScopeOrg  RulesetScopeType = "org"
	RulesetScopeRepo RulesetScopeType = "repo"
)

// RulesetCategory identifies the enforcement surface of a ruleset.
type RulesetCategory string

const (
	RulesetCategoryBranch RulesetCategory = "branch"
	RulesetCategoryTag    RulesetCategory = "tag"
	RulesetCategoryPush   RulesetCategory = "push"
)

// RulesetEnforcement controls whether a ruleset blocks, shadow-evaluates, or is drafted/disabled.
type RulesetEnforcement string

const (
	EnforcementActive   RulesetEnforcement = "active"
	EnforcementEvaluate RulesetEnforcement = "evaluate"
	EnforcementDisabled RulesetEnforcement = "disabled"
)

// RuleType identifies a built-in rule inside a ruleset (ADR-0007 §2).
type RuleType string

const (
	// MVP Branch Ruleset rules (P2.1) & Branch A1 ref lifecycle rules (ADR-0007 §2.1).
	RuleCreation                    RuleType = "creation"
	RuleUpdate                      RuleType = "update"
	RulePullRequestApprovals        RuleType = "pull_request_approvals"
	RuleCodeOwnersReview            RuleType = "code_owners_review"
	RuleRequiredStatusChecks        RuleType = "required_status_checks"
	RuleRequireConversationResolved RuleType = "require_conversation_resolution"
	RuleAllowedMergeMethods         RuleType = "allowed_merge_methods"
	RuleMergeQueue                  RuleType = "merge_queue"
	RuleDeletion                    RuleType = "deletion"
	RuleNonFastForward              RuleType = "non_fast_forward"

	// Branch A4 & Tag B commit history, integrity, and metadata rules (ADR-0007 §2.1 A4, §2.2).
	RuleRequiredLinearHistory    RuleType = "required_linear_history"
	RuleRequiredSignatures       RuleType = "required_signatures"
	RuleRequiredSignoff          RuleType = "required_signoff"
	RuleCommitMessagePattern     RuleType = "commit_message_pattern"
	RuleCommitAuthorEmailPattern RuleType = "commit_author_email_pattern"
	RuleCommitterEmailPattern    RuleType = "committer_email_pattern"
	RuleBranchNamePattern        RuleType = "branch_name_pattern"
	RuleTagNamePattern           RuleType = "tag_name_pattern"

	// Push C content rules (ADR-0007 §2.3).
	RuleFilePathRestriction      RuleType = "file_path_restriction"
	RuleMaxFilePathLength        RuleType = "max_file_path_length"
	RuleFileExtensionRestriction RuleType = "file_extension_restriction"
	RuleMaxFileSize              RuleType = "max_file_size"

	// Schema-reserved rules (rejected as active until owning services exist; ADR-0007 §2.1 A3).
	RuleRequiredDeployments RuleType = "required_deployments"
	RuleCodeScanning        RuleType = "code_scanning"
)

// AllMergeMethods is the canonical allowlist of supported PR merge methods.
var AllMergeMethods = []string{"merge", "squash", "rebase", "fast_forward"}

// RulesetScopeRef identifies a single scope for batched ruleset queries.
type RulesetScopeRef struct {
	ScopeType RulesetScopeType
	ScopeID   string
}

// PropertyFilter matches repositories by governed custom property values.
type PropertyFilter struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
	Negate bool     `json:"negate,omitempty"`
}

// RepoSelector targets repositories for org-scoped rulesets (ADR-0007 §1.1, §1.4).
type RepoSelector struct {
	MatchAll        bool             `json:"match_all,omitempty"`
	RepoIDs         []string         `json:"repo_ids,omitempty"`
	ExcludedRepoIDs []string         `json:"excluded_repo_ids,omitempty"`
	IncludePaths    []string         `json:"include_paths,omitempty"`
	ExcludePaths    []string         `json:"exclude_paths,omitempty"`
	Properties      []PropertyFilter `json:"properties,omitempty"`
}

// RefSelector targets branches or tags using wildmatch patterns or special selectors (~DEFAULT_BRANCH, ~ALL).
type RefSelector struct {
	Include []string `json:"include"`
	Exclude []string `json:"exclude,omitempty"`
}

// RulesetRule is a single typed rule inside a Ruleset.
type RulesetRule struct {
	ID                        string          `json:"id"`
	TenantID                  string          `json:"tenant_id,omitempty"`
	RulesetID                 string          `json:"ruleset_id,omitempty"`
	RuleType                  RuleType        `json:"rule_type"`
	Params                    json.RawMessage `json:"params"`
	BypassPolicy              BypassPolicy    `json:"bypass_policy,omitempty"`
	BypassActors              []BypassActor   `json:"bypass_actors,omitempty"`
	BypassDisallowedForAuthor *bool           `json:"bypass_disallowed_for_author,omitempty"`
	CreatedAt                 time.Time       `json:"created_at,omitempty"`
	UpdatedAt                 time.Time       `json:"updated_at,omitempty"`
}

// Ruleset defines a hierarchical, composable governance ruleset stored in gate.rulesets.
type Ruleset struct {
	ID                   string             `json:"id"`
	TenantID             string             `json:"tenant_id"`
	ScopeType            RulesetScopeType   `json:"scope_type"`
	ScopeID              string             `json:"scope_id"`
	ScopePath            string             `json:"scope_path,omitempty"`
	Name                 string             `json:"name"`
	TargetCategory       RulesetCategory    `json:"target_category"`
	Enforcement          RulesetEnforcement `json:"enforcement"`
	PolicyVersion        int64              `json:"policy_version"`
	RepoSelector         RepoSelector       `json:"repo_selector,omitempty"`
	RefSelector          RefSelector        `json:"ref_selector,omitempty"`
	DefaultBypassActors  []BypassActor      `json:"default_bypass_actors,omitempty"`
	RequireBypassReason  *bool              `json:"require_bypass_reason,omitempty"`
	Rules                []RulesetRule      `json:"rules"`
	SourceBranchPolicyID string             `json:"source_branch_policy_id,omitempty"`
	CreatedBy            string             `json:"created_by,omitempty"`
	UpdatedBy            string             `json:"updated_by,omitempty"`
	CreatedAt            time.Time          `json:"created_at"`
	UpdatedAt            time.Time          `json:"updated_at"`
}

// RepoMatchedRuleset is a materialized matching row in gate.repo_matched_rulesets (ADR-0007 §1.2).
type RepoMatchedRuleset struct {
	ID                string             `json:"id"`
	TenantID          string             `json:"tenant_id"`
	RepoID            string             `json:"repo_id"`
	RulesetID         string             `json:"ruleset_id"`
	ScopeType         RulesetScopeType   `json:"scope_type"`
	ScopeID           string             `json:"scope_id"`
	ScopeDepth        int                `json:"scope_depth"`
	TargetCategory    RulesetCategory    `json:"target_category"`
	Enforcement       RulesetEnforcement `json:"enforcement"`
	PolicyVersion     int64              `json:"policy_version"`
	RulesetSetVersion string             `json:"ruleset_set_version"`
	UpdatedAt         time.Time          `json:"updated_at"`
}

// MergeDecisionStatus represents the operational lifecycle of a Gate merge decision.
type MergeDecisionStatus string

const (
	MergeDecisionPending MergeDecisionStatus = "PENDING"
	MergeDecisionLanded  MergeDecisionStatus = "LANDED"
	MergeDecisionAborted MergeDecisionStatus = "ABORTED"
)

// MergeDecision is an operational, non-chained merge execution row in gate.merge_decisions (ADR-0007 §0.2).
type MergeDecision struct {
	ID                    string              `json:"id"`
	TenantID              string              `json:"tenant_id"`
	RepoID                string              `json:"repo_id"`
	PRID                  string              `json:"pr_id,omitempty"`
	QueueEntryID          string              `json:"queue_entry_id,omitempty"`
	TargetRef             string              `json:"target_ref"`
	ExpectedBaseOID       string              `json:"expected_base_oid"`
	EvaluatedHeadOID      string              `json:"evaluated_head_oid"`
	ResultOID             string              `json:"result_oid,omitempty"`
	MergedCommitOID       string              `json:"merged_commit_oid,omitempty"`
	EvaluatedPolicyDigest string              `json:"evaluated_policy_digest"`
	EnforcedResult        string              `json:"enforced_result"`
	ShadowResult          string              `json:"shadow_result,omitempty"`
	Status                MergeDecisionStatus `json:"status"`
	ActorID               string              `json:"actor_id,omitempty"`
	ActorKind             string              `json:"actor_kind,omitempty"`
	OrgID                 string              `json:"org_id,omitempty"`
	PRAuthorID            string              `json:"pr_author_id,omitempty"`
	PRInitiatorID         string              `json:"pr_initiator_id,omitempty"`
	LastPusherID          string              `json:"last_pusher_id,omitempty"`
	BypassUsed            bool                `json:"bypass_used,omitempty"`
	ExemptUsed            bool                `json:"exempt_used,omitempty"`
	AbortReason           string              `json:"abort_reason,omitempty"`
	CreatedAt             time.Time           `json:"created_at"`
	UpdatedAt             time.Time           `json:"updated_at"`
}

// ReviewDismissalRestrictions restricts who may manually dismiss reviews.
type ReviewDismissalRestrictions struct {
	AllowedRoles   []string `json:"allowed_roles,omitempty"`
	AllowedTeamIDs []string `json:"allowed_team_ids,omitempty"`
	AllowedUserIDs []string `json:"allowed_user_ids,omitempty"`
}

// PullRequestApprovalsParams configures a pull_request_approvals rule (ADR-0007 §2.1 A2).
type PullRequestApprovalsParams struct {
	MinApprovals                   int                          `json:"min_approvals"`
	MinRole                        string                       `json:"min_role,omitempty"`
	AllowedTeamIDs                 []string                     `json:"allowed_team_ids,omitempty"`
	EligiblePrincipalKinds         []string                     `json:"eligible_principal_kinds,omitempty"`
	DismissStaleReviewsOnPush      bool                         `json:"dismiss_stale_reviews_on_push,omitempty"`
	PreserveApprovalsOnIdenticalTr bool                         `json:"preserve_approvals_on_identical_tree,omitempty"`
	RequireLastPushApproval        bool                         `json:"require_last_push_approval,omitempty"`
	ExcludeCommitAuthors           bool                         `json:"exclude_commit_authors,omitempty"`
	BlockOnChangesRequested        *bool                        `json:"block_on_changes_requested,omitempty"`
	RestrictReviewDismissals       *ReviewDismissalRestrictions `json:"restrict_review_dismissals,omitempty"`
	DistinctFromCodeowners         bool                         `json:"distinct_from_codeowners,omitempty"`
}

// CodeOwnersReviewParams configures a code_owners_review rule (ADR-0007 §2.1 A2).
type CodeOwnersReviewParams struct {
	MinApprovalsPerOwnerGroup int      `json:"min_approvals_per_owner_group,omitempty"`
	MinRole                   string   `json:"min_role,omitempty"`
	EligiblePrincipalKinds    []string `json:"eligible_principal_kinds,omitempty"`
	RequireOwnerForAllPaths   bool     `json:"require_owner_for_all_paths,omitempty"`
	ProtectCodeownersFile     *bool    `json:"protect_codeowners_file,omitempty"`
	FailOnParseError          *bool    `json:"fail_on_parse_error,omitempty"`
}

// RequiredStatusCheckBinding binds a required check name to trusted workflow provenance (ADR-0007 §2.1 A3).
type RequiredStatusCheckBinding struct {
	CheckName       string `json:"check_name"`
	AppID           string `json:"app_id,omitempty"`
	WorkflowPath    string `json:"workflow_path,omitempty"`
	WorkflowSource  string `json:"workflow_source,omitempty"`
	RunnerPoolClass string `json:"runner_pool_class,omitempty"`
	AllowSkipped    *bool  `json:"allow_skipped,omitempty"`
	AllowNeutral    *bool  `json:"allow_neutral,omitempty"`
}

// RequiredStatusChecksParams configures a required_status_checks rule.
type RequiredStatusChecksParams struct {
	RequireBranchUpToDate bool                         `json:"require_branch_up_to_date,omitempty"`
	Checks                []RequiredStatusCheckBinding `json:"checks"`
}

// AllowedMergeMethodsParams configures an allowed_merge_methods rule.
type AllowedMergeMethodsParams struct {
	Methods []string `json:"methods"`
}

// MergeQueueRuleParams configures the singleton merge_queue rule (ADR-0007 §2.1 A3).
type MergeQueueRuleParams struct {
	MaxBatchSize          int            `json:"max_batch_size,omitempty"`
	DefaultStackMergeMode StackMergeMode `json:"default_stack_merge_mode,omitempty"`
	AllowTreeOIDReuse     *bool          `json:"allow_tree_oid_reuse,omitempty"`
	TimeoutSeconds        int            `json:"timeout_seconds,omitempty"`
	MaxInfraRetries       int            `json:"max_infra_retries,omitempty"`
}

// UpdateRuleParams configures an update ref lifecycle rule (ADR-0007 §2.1 A1, §2.2).
type UpdateRuleParams struct {
	UpdateAllowsFetchAndMerge bool `json:"update_allows_fetch_and_merge,omitempty"`
}

// MetadataPatternRuleParams configures A4 metadata and ref-name pattern rules
// (commit_message_pattern, commit_author_email_pattern, committer_email_pattern,
// branch_name_pattern, tag_name_pattern) matching Core PolicyData RuleParams 1:1.
type MetadataPatternRuleParams struct {
	Pattern  string `json:"pattern"`
	Operator string `json:"operator,omitempty"` // "regex" (default) | "starts_with" | "ends_with" | "contains"
	Negate   bool   `json:"negate,omitempty"`
}

// FilePathRestrictionParams configures a Push file_path_restriction rule (ADR-0007 §2.3).
type FilePathRestrictionParams struct {
	Patterns   []string `json:"patterns"`
	Exceptions []string `json:"exceptions,omitempty"`
}

// MaxFilePathLengthParams configures a Push max_file_path_length rule (ADR-0007 §2.3).
type MaxFilePathLengthParams struct {
	MaxPathLength int `json:"max_path_length"`
}

// FileExtensionRestrictionParams configures a Push file_extension_restriction rule (ADR-0007 §2.3).
type FileExtensionRestrictionParams struct {
	Extensions []string `json:"extensions"`
	Exceptions []string `json:"exceptions,omitempty"`
}

// MaxFileSizeParams configures a Push max_file_size rule (ADR-0007 §2.3).
type MaxFileSizeParams struct {
	MaxFileSizeBytes int64 `json:"max_file_size_bytes"`
}

// RulesetConflictError carries structured HTTP 422 composition conflict details.
type RulesetConflictError struct {
	Code                  string   `json:"code"`
	Message               string   `json:"message"`
	ConflictingRulesetIDs []string `json:"conflicting_ruleset_ids,omitempty"`
	Err                   error    `json:"-"`
}

func (e *RulesetConflictError) Error() string {
	if e == nil {
		return ErrRulesetConflict.Error()
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *RulesetConflictError) Unwrap() error {
	if e != nil && e.Err != nil {
		return e.Err
	}
	return ErrRulesetConflict
}

// RulesetWarning describes a non-blocking warning produced on ruleset save or effective-rules resolution
// (e.g., MERGE_METHOD_CONFLICT, CODEOWNERS_GROUP_UNSATISFIABLE, or conflicting check bindings).
type RulesetWarning struct {
	Code                  string   `json:"code"`
	Message               string   `json:"message"`
	AffectedRulesetIDs    []string `json:"affected_ruleset_ids,omitempty"`
	AffectedRepoIDs       []string `json:"affected_repo_ids,omitempty"`
	ConflictingCheckNames []string `json:"conflicting_check_names,omitempty"`
	UnsatisfiableGroups   []string `json:"unsatisfiable_groups,omitempty"`
}

// ShadowImpactDecision identifies a recent terminal decision that an evaluate-mode ruleset would have blocked.
type ShadowImpactDecision struct {
	EvaluationID     string         `json:"evaluation_id"`
	DecisionID       string         `json:"decision_id"`
	RepoID           string         `json:"repo_id"`
	TargetRef        string         `json:"target_ref"`
	EventKind        AuditEventKind `json:"event_kind"`
	PullRequestID    string         `json:"pull_request_id,omitempty"`
	PRNumber         int64          `json:"pr_number,omitempty"`
	HeadCommitOID    string         `json:"head_commit_oid,omitempty"`
	ActorID          string         `json:"actor_id,omitempty"`
	FailingRuleTypes []string       `json:"failing_rule_types,omitempty"`
	OccurredAt       time.Time      `json:"occurred_at"`
}

// ShadowImpactResult is returned by GET /v1/{scope}/rulesets/{ruleset_id}/shadow-impact?last=50 (ADR-0007 §7.1).
type ShadowImpactResult struct {
	RulesetID        string                 `json:"ruleset_id"`
	RulesetName      string                 `json:"ruleset_name"`
	ScopeType        RulesetScopeType       `json:"scope_type"`
	ScopeID          string                 `json:"scope_id"`
	Enforcement      RulesetEnforcement     `json:"enforcement"`
	WindowSize       int                    `json:"window_size"`
	TotalEvaluated   int                    `json:"total_evaluated"`
	WouldHaveBlocked int                    `json:"would_have_blocked"`
	BlockedDecisions []ShadowImpactDecision `json:"blocked_decisions"`
}

// CodeOwnersHealthChecker optionally checks whether a repository's CODEOWNERS file has unsatisfiable
// owner groups for a given ref and effective code_owners_review rules.
type CodeOwnersHealthChecker interface {
	FindUnsatisfiableCodeOwnersGroups(ctx context.Context, tenantID, repoID, targetRef string, rules []EffectiveCodeOwnersRule) ([]string, error)
}

// ComputeRulesetSetVersion computes SHA-256(JCS(sorted [(ruleset_id, policy_version)])) per ADR-0007 §7.3.
func ComputeRulesetSetVersion(matches []RepoMatchedRuleset) string {
	type entry struct {
		PolicyVersion int64  `json:"policy_version"`
		RulesetID     string `json:"ruleset_id"`
	}
	entries := make([]entry, 0, len(matches))
	for _, m := range matches {
		if m.Enforcement == EnforcementDisabled {
			continue
		}
		entries = append(entries, entry{
			PolicyVersion: m.PolicyVersion,
			RulesetID:     m.RulesetID,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].RulesetID != entries[j].RulesetID {
			return entries[i].RulesetID < entries[j].RulesetID
		}
		return entries[i].PolicyVersion < entries[j].PolicyVersion
	})
	raw, _ := json.Marshal(entries)
	sum := sha256.Sum256(raw)
	return "rsv_" + hex.EncodeToString(sum[:16])
}

// NormalizeAndValidateRuleset validates and canonicalizes a Ruleset prior to save-time composition checks.
func NormalizeAndValidateRuleset(rs *Ruleset) error {
	if rs == nil {
		return fmt.Errorf("%w: ruleset is required", ErrInvalidArgument)
	}
	rs.TenantID = strings.TrimSpace(rs.TenantID)
	rs.ScopeID = strings.TrimSpace(rs.ScopeID)
	rs.ScopePath = strings.Trim(strings.TrimSpace(rs.ScopePath), "/")
	rs.Name = strings.TrimSpace(rs.Name)
	if rs.TenantID == "" || rs.ScopeID == "" || rs.Name == "" {
		return fmt.Errorf("%w: tenant_id, scope_id, and name are required", ErrInvalidArgument)
	}
	switch rs.ScopeType {
	case RulesetScopeOrg, RulesetScopeRepo:
	default:
		return fmt.Errorf("%w: invalid scope_type %q", ErrInvalidArgument, rs.ScopeType)
	}
	if rs.TargetCategory == "" {
		rs.TargetCategory = RulesetCategoryBranch
	}
	switch rs.TargetCategory {
	case RulesetCategoryBranch, RulesetCategoryTag, RulesetCategoryPush:
	default:
		return fmt.Errorf("%w: invalid target_category %q", ErrInvalidArgument, rs.TargetCategory)
	}
	if rs.Enforcement == "" {
		rs.Enforcement = EnforcementActive
	}
	switch rs.Enforcement {
	case EnforcementActive, EnforcementEvaluate, EnforcementDisabled:
	default:
		return fmt.Errorf("%w: invalid enforcement %q", ErrInvalidArgument, rs.Enforcement)
	}

	if err := normalizeRepoSelector(rs.ScopeType, &rs.RepoSelector); err != nil {
		return err
	}
	if err := normalizeRefSelector(rs.TargetCategory, &rs.RefSelector); err != nil {
		return err
	}
	if rs.RequireBypassReason == nil {
		t := true
		rs.RequireBypassReason = &t
	}
	normDefaultBypass, err := NormalizeAndValidateBypassActors(rs.ScopeType, rs.DefaultBypassActors)
	if err != nil {
		return err
	}
	rs.DefaultBypassActors = normDefaultBypass
	if err := normalizeRulesetRules(rs); err != nil {
		return err
	}
	if rs.PolicyVersion < 1 {
		rs.PolicyVersion = 1
	}
	return nil
}

func normalizeRepoSelector(scopeType RulesetScopeType, sel *RepoSelector) error {
	if scopeType == RulesetScopeRepo {
		*sel = RepoSelector{}
		return nil
	}
	sel.RepoIDs = dedupeTrimStrings(sel.RepoIDs)
	sel.ExcludedRepoIDs = dedupeTrimStrings(sel.ExcludedRepoIDs)

	normIncludes := make([]string, 0, len(sel.IncludePaths))
	for _, raw := range sel.IncludePaths {
		p := strings.Trim(strings.TrimSpace(raw), "/")
		if p == SelectorAll {
			sel.MatchAll = true
			continue
		}
		if err := ValidateWildmatchPattern(p); err != nil {
			return fmt.Errorf("invalid repo include_paths pattern %q: %w", raw, err)
		}
		normIncludes = append(normIncludes, p)
	}
	sel.IncludePaths = dedupeTrimStrings(normIncludes)

	normExcludes := make([]string, 0, len(sel.ExcludePaths))
	for _, raw := range sel.ExcludePaths {
		p := strings.Trim(strings.TrimSpace(raw), "/")
		if err := ValidateWildmatchPattern(p); err != nil {
			return fmt.Errorf("invalid repo exclude_paths pattern %q: %w", raw, err)
		}
		normExcludes = append(normExcludes, p)
	}
	sel.ExcludePaths = dedupeTrimStrings(normExcludes)

	for i := range sel.Properties {
		sel.Properties[i].Name = strings.ToLower(strings.TrimSpace(sel.Properties[i].Name))
		if sel.Properties[i].Name == "" {
			return fmt.Errorf("%w: repo_selector property name cannot be empty", ErrInvalidArgument)
		}
		sel.Properties[i].Values = dedupeTrimStrings(sel.Properties[i].Values)
		if len(sel.Properties[i].Values) == 0 {
			return fmt.Errorf("%w: repo_selector property %q requires at least one value", ErrInvalidArgument, sel.Properties[i].Name)
		}
	}

	if !sel.MatchAll && len(sel.RepoIDs) == 0 && len(sel.IncludePaths) == 0 && len(sel.Properties) == 0 {
		return fmt.Errorf("%w: org ruleset requires repo_selector (match_all, repo_ids, include_paths, or properties)", ErrInvalidArgument)
	}
	return nil
}

func normalizeRefSelector(category RulesetCategory, sel *RefSelector) error {
	if category == RulesetCategoryPush {
		if len(sel.Include) > 0 || len(sel.Exclude) > 0 {
			return fmt.Errorf("%w: push rulesets do not accept ref_selector patterns", ErrInvalidArgument)
		}
		return nil
	}
	if len(sel.Include) == 0 {
		return fmt.Errorf("%w: ref_selector.include requires at least one pattern", ErrInvalidArgument)
	}
	normInc := make([]string, 0, len(sel.Include))
	for _, raw := range sel.Include {
		p, err := NormalizeRefPattern(category, raw)
		if err != nil {
			return err
		}
		normInc = append(normInc, p)
	}
	sel.Include = dedupeTrimStrings(normInc)

	normExc := make([]string, 0, len(sel.Exclude))
	for _, raw := range sel.Exclude {
		p, err := NormalizeRefPattern(category, raw)
		if err != nil {
			return err
		}
		normExc = append(normExc, p)
	}
	sel.Exclude = dedupeTrimStrings(normExc)
	return nil
}

func normalizeRulesetRules(rs *Ruleset) error {
	mergeQueueCount := 0
	for i := range rs.Rules {
		r := &rs.Rules[i]
		r.RuleType = RuleType(strings.TrimSpace(string(r.RuleType)))
		if r.RuleType == "" {
			return fmt.Errorf("%w: rule_type is required", ErrInvalidArgument)
		}
		// Extract any legacy inline bypass fields from Params before rule-specific param normalization.
		inlinePol, inlineActors, inlineDefaults, inlineReqReason, inlineDisallowAuth := extractInlineRuleBypassMeta(r.Params)
		if r.BypassPolicy == "" && inlinePol != "" {
			r.BypassPolicy = inlinePol
		}
		if len(r.BypassActors) == 0 && len(inlineActors) > 0 {
			r.BypassActors = inlineActors
		}
		if r.BypassDisallowedForAuthor == nil && inlineDisallowAuth != nil {
			v := *inlineDisallowAuth
			r.BypassDisallowedForAuthor = &v
		}
		if len(rs.DefaultBypassActors) == 0 && len(inlineDefaults) > 0 {
			normDefaults, err := NormalizeAndValidateBypassActors(rs.ScopeType, inlineDefaults)
			if err != nil {
				return err
			}
			rs.DefaultBypassActors = normDefaults
		}
		if inlineReqReason != nil && rs.RequireBypassReason == nil {
			v := *inlineReqReason
			rs.RequireBypassReason = &v
		}
		normPol, err := NormalizeBypassPolicy(r.BypassPolicy)
		if err != nil {
			return err
		}
		r.BypassPolicy = normPol
		normActors, err := NormalizeAndValidateBypassActors(rs.ScopeType, r.BypassActors)
		if err != nil {
			return err
		}
		r.BypassActors = normActors
		if r.BypassDisallowedForAuthor == nil && (r.RuleType == RulePullRequestApprovals || r.RuleType == RuleCodeOwnersReview) {
			t := true
			r.BypassDisallowedForAuthor = &t
		}
		switch r.RuleType {
		case RuleRequiredDeployments, RuleCodeScanning:
			if rs.Enforcement == EnforcementActive {
				return &RulesetConflictError{
					Code:    "RULESET_UNSUPPORTED_RULE",
					Message: fmt.Sprintf("rule type %q is schema-reserved and cannot be enabled as active", r.RuleType),
					Err:     ErrUnsupportedRuleType,
				}
			}
			if len(r.Params) == 0 {
				r.Params = json.RawMessage(`{}`)
			}
		case RulePullRequestApprovals:
			if rs.TargetCategory != RulesetCategoryBranch {
				return fmt.Errorf("%w: %s is only valid in branch rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizePullRequestApprovalsParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleCodeOwnersReview:
			if rs.TargetCategory != RulesetCategoryBranch {
				return fmt.Errorf("%w: %s is only valid in branch rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeCodeOwnersParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleRequiredStatusChecks:
			if rs.TargetCategory != RulesetCategoryBranch {
				return fmt.Errorf("%w: %s is only valid in branch rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeRequiredStatusChecksParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleAllowedMergeMethods:
			if rs.TargetCategory != RulesetCategoryBranch {
				return fmt.Errorf("%w: %s is only valid in branch rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeAllowedMergeMethodsParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleMergeQueue:
			if rs.TargetCategory != RulesetCategoryBranch {
				return fmt.Errorf("%w: %s is only valid in branch rulesets", ErrInvalidArgument, r.RuleType)
			}
			mergeQueueCount++
			if mergeQueueCount > 1 {
				return &RulesetConflictError{
					Code:    "RULESET_CONFLICT",
					Message: "duplicate merge_queue rule in the same ruleset",
					Err:     ErrRulesetConflict,
				}
			}
			norm, err := normalizeMergeQueueParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleCreation, RuleDeletion:
			if rs.TargetCategory != RulesetCategoryBranch && rs.TargetCategory != RulesetCategoryTag {
				return fmt.Errorf("%w: %s is only valid in branch or tag rulesets", ErrInvalidArgument, r.RuleType)
			}
			if len(r.Params) == 0 {
				r.Params = json.RawMessage(`{}`)
			}
		case RuleUpdate:
			if rs.TargetCategory != RulesetCategoryBranch && rs.TargetCategory != RulesetCategoryTag {
				return fmt.Errorf("%w: %s is only valid in branch or tag rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeUpdateRuleParams(rs.TargetCategory, r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleRequiredSignatures:
			if rs.TargetCategory != RulesetCategoryBranch && rs.TargetCategory != RulesetCategoryTag {
				return fmt.Errorf("%w: %s is only valid in branch or tag rulesets", ErrInvalidArgument, r.RuleType)
			}
			if len(r.Params) == 0 {
				r.Params = json.RawMessage(`{}`)
			}
		case RuleRequireConversationResolved, RuleNonFastForward,
			RuleRequiredLinearHistory, RuleRequiredSignoff:
			if rs.TargetCategory != RulesetCategoryBranch {
				return fmt.Errorf("%w: %s is only valid in branch rulesets", ErrInvalidArgument, r.RuleType)
			}
			if len(r.Params) == 0 {
				r.Params = json.RawMessage(`{}`)
			}
		case RuleCommitMessagePattern, RuleCommitAuthorEmailPattern,
			RuleCommitterEmailPattern, RuleBranchNamePattern:
			if rs.TargetCategory != RulesetCategoryBranch {
				return fmt.Errorf("%w: %s is only valid in branch rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeMetadataPatternParams(r.RuleType, r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleTagNamePattern:
			if rs.TargetCategory != RulesetCategoryTag {
				return fmt.Errorf("%w: %s is only valid in tag rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeMetadataPatternParams(r.RuleType, r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleFilePathRestriction:
			if rs.TargetCategory != RulesetCategoryPush {
				return fmt.Errorf("%w: %s is only valid in push rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeFilePathRestrictionParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleMaxFilePathLength:
			if rs.TargetCategory != RulesetCategoryPush {
				return fmt.Errorf("%w: %s is only valid in push rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeMaxFilePathLengthParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleFileExtensionRestriction:
			if rs.TargetCategory != RulesetCategoryPush {
				return fmt.Errorf("%w: %s is only valid in push rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeFileExtensionRestrictionParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		case RuleMaxFileSize:
			if rs.TargetCategory != RulesetCategoryPush {
				return fmt.Errorf("%w: %s is only valid in push rulesets", ErrInvalidArgument, r.RuleType)
			}
			norm, err := normalizeMaxFileSizeParams(r.Params)
			if err != nil {
				return err
			}
			r.Params = norm
		default:
			return fmt.Errorf("%w: unsupported rule_type %q", ErrUnsupportedRuleType, r.RuleType)
		}
	}
	return nil
}

func normalizePullRequestApprovalsParams(raw json.RawMessage) (json.RawMessage, error) {
	var p PullRequestApprovalsParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid pull_request_approvals params: %w", ErrInvalidArgument, err)
		}
	}
	if p.MinApprovals < 0 {
		return nil, fmt.Errorf("%w: min_approvals must be >= 0", ErrInvalidArgument)
	}
	role, err := normalizeApprovalMinRole(p.MinRole)
	if err != nil {
		return nil, err
	}
	p.MinRole = role
	kinds, err := normalizeEligiblePrincipalKinds(p.EligiblePrincipalKinds)
	if err != nil {
		return nil, err
	}
	p.EligiblePrincipalKinds = kinds
	p.AllowedTeamIDs = dedupeTrimStrings(p.AllowedTeamIDs)
	if p.BlockOnChangesRequested == nil {
		t := true
		p.BlockOnChangesRequested = &t
	}
	return json.Marshal(p)
}

func normalizeCodeOwnersParams(raw json.RawMessage) (json.RawMessage, error) {
	var p CodeOwnersReviewParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid code_owners_review params: %w", ErrInvalidArgument, err)
		}
	}
	if p.MinApprovalsPerOwnerGroup == 0 {
		p.MinApprovalsPerOwnerGroup = 1
	}
	if p.MinApprovalsPerOwnerGroup < 1 {
		return nil, fmt.Errorf("%w: min_approvals_per_owner_group must be >= 1", ErrInvalidArgument)
	}
	role, err := normalizeApprovalMinRole(p.MinRole)
	if err != nil {
		return nil, err
	}
	p.MinRole = role
	kinds, err := normalizeEligiblePrincipalKinds(p.EligiblePrincipalKinds)
	if err != nil {
		return nil, err
	}
	p.EligiblePrincipalKinds = kinds
	if p.ProtectCodeownersFile == nil {
		t := true
		p.ProtectCodeownersFile = &t
	}
	if p.FailOnParseError == nil {
		t := true
		p.FailOnParseError = &t
	}
	return json.Marshal(p)
}

func normalizeRequiredStatusChecksParams(raw json.RawMessage) (json.RawMessage, error) {
	var p RequiredStatusChecksParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid required_status_checks params: %w", ErrInvalidArgument, err)
		}
	}
	for i := range p.Checks {
		c := &p.Checks[i]
		c.CheckName = strings.TrimSpace(c.CheckName)
		if c.CheckName == "" {
			return nil, fmt.Errorf("%w: required status check_name cannot be empty", ErrInvalidArgument)
		}
		c.AppID = strings.TrimSpace(c.AppID)
		if c.AppID == "" {
			c.AppID = RunSourceID
		}
		c.WorkflowPath = strings.TrimSpace(c.WorkflowPath)
		c.WorkflowSource = strings.TrimSpace(c.WorkflowSource)
		if c.WorkflowSource != "" && c.WorkflowSource != "target_branch" && c.WorkflowSource != "pinned_sha" {
			return nil, fmt.Errorf("%w: invalid workflow_source %q", ErrInvalidArgument, c.WorkflowSource)
		}
		c.RunnerPoolClass = strings.TrimSpace(c.RunnerPoolClass)
		if c.RunnerPoolClass != "" && c.RunnerPoolClass != "trusted" && c.RunnerPoolClass != "protected" && c.RunnerPoolClass != "gate" {
			return nil, fmt.Errorf("%w: invalid runner_pool_class %q", ErrInvalidArgument, c.RunnerPoolClass)
		}
		if c.AllowSkipped == nil {
			t := true
			c.AllowSkipped = &t
		}
		if c.AllowNeutral == nil {
			t := true
			c.AllowNeutral = &t
		}
	}
	return json.Marshal(p)
}

func normalizeAllowedMergeMethodsParams(raw json.RawMessage) (json.RawMessage, error) {
	var p AllowedMergeMethodsParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid allowed_merge_methods params: %w", ErrInvalidArgument, err)
		}
	}
	valid := map[string]bool{"merge": true, "squash": true, "rebase": true, "fast_forward": true}
	seen := make(map[string]struct{}, len(p.Methods))
	out := make([]string, 0, len(p.Methods))
	for _, m := range p.Methods {
		norm := strings.ToLower(strings.TrimSpace(m))
		if !valid[norm] {
			return nil, fmt.Errorf("%w: invalid merge method %q", ErrInvalidArgument, m)
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: allowed_merge_methods requires at least one method", ErrInvalidArgument)
	}
	sort.Strings(out)
	p.Methods = out
	return json.Marshal(p)
}

func normalizeMergeQueueParams(raw json.RawMessage) (json.RawMessage, error) {
	var p MergeQueueRuleParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid merge_queue params: %w", ErrInvalidArgument, err)
		}
	}
	if p.MaxBatchSize <= 0 {
		p.MaxBatchSize = DefaultMaxBatchSize
	}
	if p.TimeoutSeconds <= 0 {
		p.TimeoutSeconds = DefaultTimeoutSeconds
	}
	if p.MaxInfraRetries <= 0 {
		p.MaxInfraRetries = DefaultMaxInfraRetries
	}
	switch p.DefaultStackMergeMode {
	case "", StackMergeModeFullStackAtomic:
		p.DefaultStackMergeMode = StackMergeModeFullStackAtomic
	case StackMergeModeBottomUpCascade:
	default:
		return nil, fmt.Errorf("%w: unsupported default_stack_merge_mode %q", ErrInvalidArgument, p.DefaultStackMergeMode)
	}
	if p.AllowTreeOIDReuse == nil {
		t := true
		p.AllowTreeOIDReuse = &t
	}
	return json.Marshal(p)
}

func normalizeUpdateRuleParams(category RulesetCategory, raw json.RawMessage) (json.RawMessage, error) {
	var p UpdateRuleParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid update params: %w", ErrInvalidArgument, err)
		}
	}
	if category == RulesetCategoryTag {
		p.UpdateAllowsFetchAndMerge = false
	}
	return json.Marshal(p)
}

func normalizeMetadataPatternParams(rt RuleType, raw json.RawMessage) (json.RawMessage, error) {
	var p MetadataPatternRuleParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid %s params: %w", ErrInvalidArgument, rt, err)
		}
	}
	p.Pattern = strings.TrimSpace(p.Pattern)
	if p.Pattern == "" {
		return nil, fmt.Errorf("%w: %s requires a non-empty pattern", ErrInvalidArgument, rt)
	}
	op := strings.ToLower(strings.TrimSpace(p.Operator))
	switch op {
	case "", "regex":
		op = "regex"
		if _, err := regexp.Compile(p.Pattern); err != nil {
			return nil, fmt.Errorf("%w: %s invalid regex %q: %w", ErrInvalidArgument, rt, p.Pattern, err)
		}
	case "starts_with", "ends_with", "contains":
	default:
		return nil, fmt.Errorf("%w: %s invalid operator %q", ErrInvalidArgument, rt, p.Operator)
	}
	p.Operator = op
	return json.Marshal(p)
}

func normalizeFilePathRestrictionParams(raw json.RawMessage) (json.RawMessage, error) {
	var p FilePathRestrictionParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid file_path_restriction params: %w", ErrInvalidArgument, err)
		}
	}
	patterns, err := normalizePushPathPatterns(p.Patterns)
	if err != nil {
		return nil, fmt.Errorf("invalid file_path_restriction patterns: %w", err)
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("%w: file_path_restriction requires at least one pattern", ErrInvalidArgument)
	}
	exceptions, err := normalizePushPathPatterns(p.Exceptions)
	if err != nil {
		return nil, fmt.Errorf("invalid file_path_restriction exceptions: %w", err)
	}
	p.Patterns = patterns
	p.Exceptions = exceptions
	return json.Marshal(p)
}

func normalizeMaxFilePathLengthParams(raw json.RawMessage) (json.RawMessage, error) {
	var p MaxFilePathLengthParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid max_file_path_length params: %w", ErrInvalidArgument, err)
		}
	}
	if p.MaxPathLength <= 0 {
		return nil, fmt.Errorf("%w: max_path_length must be > 0", ErrInvalidArgument)
	}
	return json.Marshal(p)
}

func normalizeFileExtensionRestrictionParams(raw json.RawMessage) (json.RawMessage, error) {
	var p FileExtensionRestrictionParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid file_extension_restriction params: %w", ErrInvalidArgument, err)
		}
	}
	seen := make(map[string]struct{}, len(p.Extensions))
	exts := make([]string, 0, len(p.Extensions))
	for _, rawExt := range p.Extensions {
		ext := normalizePushFileExtension(rawExt)
		if ext == "" {
			continue
		}
		if _, dup := seen[ext]; dup {
			continue
		}
		seen[ext] = struct{}{}
		exts = append(exts, ext)
	}
	if len(exts) == 0 {
		return nil, fmt.Errorf("%w: file_extension_restriction requires at least one extension", ErrInvalidArgument)
	}
	sort.Strings(exts)
	exceptions, err := normalizePushPathPatterns(p.Exceptions)
	if err != nil {
		return nil, fmt.Errorf("invalid file_extension_restriction exceptions: %w", err)
	}
	p.Extensions = exts
	p.Exceptions = exceptions
	return json.Marshal(p)
}

func normalizeMaxFileSizeParams(raw json.RawMessage) (json.RawMessage, error) {
	var p MaxFileSizeParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid max_file_size params: %w", ErrInvalidArgument, err)
		}
	}
	if p.MaxFileSizeBytes <= 0 {
		return nil, fmt.Errorf("%w: max_file_size_bytes must be > 0", ErrInvalidArgument)
	}
	return json.Marshal(p)
}

func normalizePushPathPatterns(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := strings.TrimPrefix(strings.TrimSpace(raw), "/")
		if p == "" {
			continue
		}
		if err := ValidateWildmatchPattern(p); err != nil {
			return nil, err
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func normalizePushFileExtension(raw string) string {
	ext := strings.ToLower(strings.TrimSpace(raw))
	ext = strings.TrimPrefix(ext, "*")
	if ext == "" || ext == "." {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

func normalizeApprovalMinRole(raw string) (string, error) {
	r := strings.ToLower(strings.TrimSpace(raw))
	if r == "" {
		return "write", nil
	}
	switch r {
	case "write", "maintainer", "admin", "owner":
		return r, nil
	default:
		return "", fmt.Errorf("%w: invalid min_role %q", ErrInvalidArgument, raw)
	}
}

func normalizeEligiblePrincipalKinds(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{"human"}, nil
	}
	valid := map[string]bool{"human": true, "agent": true, "app": true}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, k := range raw {
		norm := strings.ToLower(strings.TrimSpace(k))
		if !valid[norm] {
			return nil, fmt.Errorf("%w: invalid eligible_principal_kind %q", ErrInvalidArgument, k)
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out, nil
}

func dedupeTrimStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		t := strings.TrimSpace(v)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

// BranchPolicyToRuleset converts a legacy gate.branch_policies row into its equivalent
// repo-scoped active Branch ruleset (ADR-0007 §6).
func BranchPolicyToRuleset(bp *BranchPolicy) *Ruleset {
	if bp == nil {
		return nil
	}
	refPat := bp.BranchPattern
	if !strings.HasPrefix(refPat, "refs/heads/") {
		refPat = "refs/heads/" + strings.TrimPrefix(strings.TrimSpace(refPat), "/")
	}
	rsID := "rs_bp_" + bp.ID
	rules := make([]RulesetRule, 0, 5)
	boolTrue := true

	if bp.RequiredApprovals > 0 {
		params, _ := json.Marshal(PullRequestApprovalsParams{
			MinApprovals:            bp.RequiredApprovals,
			MinRole:                 "write",
			EligiblePrincipalKinds:  []string{"human"},
			BlockOnChangesRequested: &boolTrue,
		})
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_approvals",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RulePullRequestApprovals,
			Params:    params,
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}
	if len(bp.RequiredChecks) > 0 {
		checks := make([]RequiredStatusCheckBinding, 0, len(bp.RequiredChecks))
		for _, rc := range bp.RequiredChecks {
			appID := strings.TrimSpace(rc.AppID)
			if appID == "" {
				appID = RunSourceID
			}
			checks = append(checks, RequiredStatusCheckBinding{
				CheckName:    rc.CheckName,
				AppID:        appID,
				AllowSkipped: &boolTrue,
				AllowNeutral: &boolTrue,
			})
		}
		params, _ := json.Marshal(RequiredStatusChecksParams{
			RequireBranchUpToDate: false,
			Checks:                checks,
		})
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_checks",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RuleRequiredStatusChecks,
			Params:    params,
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}
	if bp.MergeQueueEnabled {
		reuse := bp.AllowTreeOIDReuse
		params, _ := json.Marshal(MergeQueueRuleParams{
			MaxBatchSize:          bp.MaxBatchSize,
			DefaultStackMergeMode: bp.DefaultStackMergeMode,
			AllowTreeOIDReuse:     &reuse,
			TimeoutSeconds:        bp.TimeoutSeconds,
			MaxInfraRetries:       bp.MaxInfraRetries,
		})
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_merge_queue",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RuleMergeQueue,
			Params:    params,
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}
	if bp.RequireLinearHistory {
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_linear_history",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RuleRequiredLinearHistory,
			Params:    json.RawMessage(`{}`),
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}
	if bp.RequireSignedCommits {
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_signatures",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RuleRequiredSignatures,
			Params:    json.RawMessage(`{}`),
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}
	if bp.DisallowDeletion {
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_deletion",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RuleDeletion,
			Params:    json.RawMessage(`{}`),
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}
	if bp.DisallowForcePush {
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_non_fast_forward",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RuleNonFastForward,
			Params:    json.RawMessage(`{}`),
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}
	if bp.RequireCodeowners {
		params, _ := json.Marshal(CodeOwnersReviewParams{
			MinApprovalsPerOwnerGroup: 1,
			MinRole:                   "write",
			EligiblePrincipalKinds:    []string{"human"},
			ProtectCodeownersFile:     &boolTrue,
			FailOnParseError:          &boolTrue,
		})
		rules = append(rules, RulesetRule{
			ID:        "rr_bp_" + bp.ID + "_codeowners",
			TenantID:  bp.TenantID,
			RulesetID: rsID,
			RuleType:  RuleCodeOwnersReview,
			Params:    params,
			CreatedAt: bp.CreatedAt,
			UpdatedAt: bp.UpdatedAt,
		})
	}

	return &Ruleset{
		ID:                   rsID,
		TenantID:             bp.TenantID,
		ScopeType:            RulesetScopeRepo,
		ScopeID:              bp.RepoID,
		Name:                 "Branch policy: " + bp.BranchPattern,
		TargetCategory:       RulesetCategoryBranch,
		Enforcement:          EnforcementActive,
		PolicyVersion:        1,
		RefSelector:          RefSelector{Include: []string{refPat}},
		Rules:                rules,
		SourceBranchPolicyID: bp.ID,
		CreatedBy:            "system:migration",
		UpdatedBy:            "system:migration",
		CreatedAt:            bp.CreatedAt,
		UpdatedAt:            bp.UpdatedAt,
	}
}
