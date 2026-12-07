package gate

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// RuleProvenance identifies the ruleset and rule that contributed an effective requirement.
type RuleProvenance struct {
	RulesetID     string             `json:"ruleset_id"`
	RulesetName   string             `json:"ruleset_name"`
	ScopeType     RulesetScopeType   `json:"scope_type"`
	ScopeID       string             `json:"scope_id"`
	ScopePath     string             `json:"scope_path,omitempty"`
	ScopeDepth    int                `json:"scope_depth"`
	Enforcement   RulesetEnforcement `json:"enforcement"`
	PolicyVersion int64              `json:"policy_version"`
	RuleID        string             `json:"rule_id"`
	RuleType      RuleType           `json:"rule_type"`
}

// EffectiveApprovalRule is an independent pull_request_approvals requirement with provenance.
type EffectiveApprovalRule struct {
	Provenance RuleProvenance             `json:"provenance"`
	Params     PullRequestApprovalsParams `json:"params"`
}

// EffectiveCodeOwnersRule is an independent code_owners_review requirement with provenance.
type EffectiveCodeOwnersRule struct {
	Provenance RuleProvenance         `json:"provenance"`
	Params     CodeOwnersReviewParams `json:"params"`
}

// EffectiveStatusCheck is a composed required status check entry (union of bindings, AND of allow_skipped/allow_neutral).
type EffectiveStatusCheck struct {
	CheckName    string                       `json:"check_name"`
	AllowSkipped bool                         `json:"allow_skipped"`
	AllowNeutral bool                         `json:"allow_neutral"`
	Bindings     []RequiredStatusCheckBinding `json:"bindings"`
	Sources      []RuleProvenance             `json:"sources"`
}

// EffectiveMergeQueue is the singleton merge_queue configuration owned by the highest-precedence scope.
type EffectiveMergeQueue struct {
	Owner  RuleProvenance       `json:"owner"`
	Params MergeQueueRuleParams `json:"params"`
}

// EffectiveBooleanRule records an OR-composed boolean requirement and all rules contributing it.
type EffectiveBooleanRule struct {
	Enabled bool             `json:"enabled"`
	Sources []RuleProvenance `json:"sources,omitempty"`
}

// EffectiveMetadataPatternRule records an AND-composed metadata or ref-name pattern rule (ADR-0007 §1.5).
type EffectiveMetadataPatternRule struct {
	Provenance RuleProvenance            `json:"provenance"`
	Params     MetadataPatternRuleParams `json:"params"`
}

// EffectiveFilePathRule records a file_path_restriction rule with its ruleset-scoped exceptions.
type EffectiveFilePathRule struct {
	Provenance RuleProvenance            `json:"provenance"`
	Params     FilePathRestrictionParams `json:"params"`
}

// EffectiveFileExtensionRule records a file_extension_restriction rule with its ruleset-scoped exceptions.
type EffectiveFileExtensionRule struct {
	Provenance RuleProvenance                 `json:"provenance"`
	Params     FileExtensionRestrictionParams `json:"params"`
}

// EffectivePushRules holds composed Push content rules per ADR-0007 §1.5:
//   - max_file_size / max_file_path_length: MINIMUM across active rulesets
//   - restricted paths and extensions: UNION across active rulesets (exceptions scoped to declaring ruleset)
type EffectivePushRules struct {
	MaxFileSizeBytes         *int64                       `json:"max_file_size_bytes,omitempty"`
	MaxFileSizeSources       []RuleProvenance             `json:"max_file_size_sources,omitempty"`
	MaxFilePathLength        *int                         `json:"max_file_path_length,omitempty"`
	MaxFilePathLengthSources []RuleProvenance             `json:"max_file_path_length_sources,omitempty"`
	RestrictedFilePaths      []string                     `json:"restricted_file_paths,omitempty"`
	FilePathRules            []EffectiveFilePathRule      `json:"file_path_rules,omitempty"`
	RestrictedFileExtensions []string                     `json:"restricted_file_extensions,omitempty"`
	FileExtensionRules       []EffectiveFileExtensionRule `json:"file_extension_rules,omitempty"`
}

// EffectiveRulesetSummary summarizes each matched ruleset contributing to the effective policy.
type EffectiveRulesetSummary struct {
	RulesetID      string             `json:"ruleset_id"`
	Name           string             `json:"name"`
	ScopeType      RulesetScopeType   `json:"scope_type"`
	ScopeID        string             `json:"scope_id"`
	ScopePath      string             `json:"scope_path,omitempty"`
	ScopeDepth     int                `json:"scope_depth"`
	TargetCategory RulesetCategory    `json:"target_category"`
	Enforcement    RulesetEnforcement `json:"enforcement"`
	PolicyVersion  int64              `json:"policy_version"`
}

// EffectiveRulesResult is returned by GET /v1/repos/{repo_id}/rulesets/effective (ADR-0007 §1.5, §7.1).
type EffectiveRulesResult struct {
	RepoID                        string                         `json:"repo_id"`
	TargetRef                     string                         `json:"target_ref"`
	RulesetSetVersion             string                         `json:"ruleset_set_version"`
	MatchedRulesets               []EffectiveRulesetSummary      `json:"matched_rulesets"`
	ApprovalRules                 []EffectiveApprovalRule        `json:"approval_rules"`
	CodeOwnersRules               []EffectiveCodeOwnersRule      `json:"code_owners_rules"`
	RequiredStatusChecks          []EffectiveStatusCheck         `json:"required_status_checks"`
	RequireBranchUpToDate         EffectiveBooleanRule           `json:"require_branch_up_to_date"`
	RequireConversationResolution EffectiveBooleanRule           `json:"require_conversation_resolution"`
	AllowedMergeMethods           []string                       `json:"allowed_merge_methods"`
	AllowedMergeMethodsSources    []RuleProvenance               `json:"allowed_merge_methods_sources,omitempty"`
	MergeMethodConflict           bool                           `json:"merge_method_conflict,omitempty"`
	MergeMethodConflictCode       string                         `json:"merge_method_conflict_code,omitempty"`
	MergeQueue                    *EffectiveMergeQueue           `json:"merge_queue,omitempty"`
	CreationBlocked               EffectiveBooleanRule           `json:"creation_blocked"`
	UpdateBlocked                 EffectiveBooleanRule           `json:"update_blocked"`
	DeletionBlocked               EffectiveBooleanRule           `json:"deletion_blocked"`
	NonFastForwardBlocked         EffectiveBooleanRule           `json:"non_fast_forward_blocked"`
	RequiredLinearHistory         EffectiveBooleanRule           `json:"required_linear_history"`
	RequiredSignatures            EffectiveBooleanRule           `json:"required_signatures"`
	RequiredSignoff               EffectiveBooleanRule           `json:"required_signoff"`
	MetadataPatterns              []EffectiveMetadataPatternRule `json:"metadata_patterns,omitempty"`
	PushRules                     EffectivePushRules             `json:"push_rules,omitempty"`
	Warnings                      []RulesetWarning               `json:"warnings,omitempty"`
}

// ScopedRuleset pairs a Ruleset with its resolved hierarchy depth (0 = root org, higher = deeper sub-org, repo = max).
type ScopedRuleset struct {
	Ruleset    *Ruleset
	ScopeDepth int
}

// ComposeEffectiveRules composes a layered slice of matching rulesets (ordered root -> parent -> direct org -> repo)
// according to ADR-0007 §1.5.
func ComposeEffectiveRules(repoID, targetRef, rulesetSetVersion string, layered []ScopedRuleset) *EffectiveRulesResult {
	ordered := append([]ScopedRuleset(nil), layered...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].ScopeDepth != ordered[j].ScopeDepth {
			return ordered[i].ScopeDepth < ordered[j].ScopeDepth
		}
		if ordered[i].Ruleset.ScopeType != ordered[j].Ruleset.ScopeType {
			return ordered[i].Ruleset.ScopeType == RulesetScopeOrg
		}
		return ordered[i].Ruleset.ID < ordered[j].Ruleset.ID
	})

	out := &EffectiveRulesResult{
		RepoID:               repoID,
		TargetRef:            targetRef,
		RulesetSetVersion:    rulesetSetVersion,
		MatchedRulesets:      make([]EffectiveRulesetSummary, 0, len(ordered)),
		ApprovalRules:        []EffectiveApprovalRule{},
		CodeOwnersRules:      []EffectiveCodeOwnersRule{},
		RequiredStatusChecks: []EffectiveStatusCheck{},
	}

	allowedMethods := make(map[string]bool, len(AllMergeMethods))
	for _, m := range AllMergeMethods {
		allowedMethods[m] = true
	}

	type checkAgg struct {
		allowSkipped bool
		allowNeutral bool
		bindings     []RequiredStatusCheckBinding
		sources      []RuleProvenance
	}
	checksByName := make(map[string]*checkAgg)
	restrictedPaths := make(map[string]struct{})
	restrictedExts := make(map[string]struct{})

	for _, item := range ordered {
		rs := item.Ruleset
		if rs == nil || rs.Enforcement == EnforcementDisabled {
			continue
		}
		out.MatchedRulesets = append(out.MatchedRulesets, EffectiveRulesetSummary{
			RulesetID:      rs.ID,
			Name:           rs.Name,
			ScopeType:      rs.ScopeType,
			ScopeID:        rs.ScopeID,
			ScopePath:      rs.ScopePath,
			ScopeDepth:     item.ScopeDepth,
			TargetCategory: rs.TargetCategory,
			Enforcement:    rs.Enforcement,
			PolicyVersion:  rs.PolicyVersion,
		})

		isActive := rs.Enforcement == EnforcementActive
		for _, r := range rs.Rules {
			prov := RuleProvenance{
				RulesetID:     rs.ID,
				RulesetName:   rs.Name,
				ScopeType:     rs.ScopeType,
				ScopeID:       rs.ScopeID,
				ScopePath:     rs.ScopePath,
				ScopeDepth:    item.ScopeDepth,
				Enforcement:   rs.Enforcement,
				PolicyVersion: rs.PolicyVersion,
				RuleID:        r.ID,
				RuleType:      r.RuleType,
			}

			switch r.RuleType {
			case RulePullRequestApprovals:
				var p PullRequestApprovalsParams
				if err := json.Unmarshal(r.Params, &p); err == nil {
					out.ApprovalRules = append(out.ApprovalRules, EffectiveApprovalRule{
						Provenance: prov,
						Params:     p,
					})
				}
			case RuleCodeOwnersReview:
				var p CodeOwnersReviewParams
				if err := json.Unmarshal(r.Params, &p); err == nil {
					out.CodeOwnersRules = append(out.CodeOwnersRules, EffectiveCodeOwnersRule{
						Provenance: prov,
						Params:     p,
					})
				}
			case RuleRequiredStatusChecks:
				if !isActive {
					continue
				}
				var p RequiredStatusChecksParams
				if err := json.Unmarshal(r.Params, &p); err == nil {
					if p.RequireBranchUpToDate {
						out.RequireBranchUpToDate.Enabled = true
						out.RequireBranchUpToDate.Sources = append(out.RequireBranchUpToDate.Sources, prov)
					}
					for _, b := range p.Checks {
						allowSkip := b.AllowSkipped == nil || *b.AllowSkipped
						allowNeut := b.AllowNeutral == nil || *b.AllowNeutral
						agg, exists := checksByName[b.CheckName]
						if !exists {
							agg = &checkAgg{
								allowSkipped: allowSkip,
								allowNeutral: allowNeut,
							}
							checksByName[b.CheckName] = agg
						} else {
							agg.allowSkipped = agg.allowSkipped && allowSkip
							agg.allowNeutral = agg.allowNeutral && allowNeut
						}
						agg.bindings = append(agg.bindings, b)
						agg.sources = append(agg.sources, prov)
					}
				}
			case RuleRequireConversationResolved:
				if isActive {
					out.RequireConversationResolution.Enabled = true
					out.RequireConversationResolution.Sources = append(out.RequireConversationResolution.Sources, prov)
				}
			case RuleAllowedMergeMethods:
				if !isActive {
					continue
				}
				var p AllowedMergeMethodsParams
				if err := json.Unmarshal(r.Params, &p); err == nil {
					ruleSet := make(map[string]bool, len(p.Methods))
					for _, m := range p.Methods {
						ruleSet[m] = true
					}
					for m := range allowedMethods {
						if !ruleSet[m] {
							delete(allowedMethods, m)
						}
					}
					out.AllowedMergeMethodsSources = append(out.AllowedMergeMethodsSources, prov)
				}
			case RuleRequiredLinearHistory:
				if !isActive {
					continue
				}
				out.RequiredLinearHistory.Enabled = true
				out.RequiredLinearHistory.Sources = append(out.RequiredLinearHistory.Sources, prov)
				// ADR-0007 §1.5: required_linear_history removes "merge" from allowed_merge_methods.
				delete(allowedMethods, "merge")
				out.AllowedMergeMethodsSources = append(out.AllowedMergeMethodsSources, prov)
			case RuleMergeQueue:
				if !isActive {
					continue
				}
				// Singleton: owned by the highest (closest-to-root) scope.
				if out.MergeQueue == nil {
					var p MergeQueueRuleParams
					if err := json.Unmarshal(r.Params, &p); err == nil {
						out.MergeQueue = &EffectiveMergeQueue{
							Owner:  prov,
							Params: p,
						}
					}
				}
			case RuleCreation:
				if isActive {
					out.CreationBlocked.Enabled = true
					out.CreationBlocked.Sources = append(out.CreationBlocked.Sources, prov)
				}
			case RuleUpdate:
				if isActive {
					out.UpdateBlocked.Enabled = true
					out.UpdateBlocked.Sources = append(out.UpdateBlocked.Sources, prov)
				}
			case RuleDeletion:
				if isActive {
					out.DeletionBlocked.Enabled = true
					out.DeletionBlocked.Sources = append(out.DeletionBlocked.Sources, prov)
				}
			case RuleNonFastForward:
				if isActive {
					out.NonFastForwardBlocked.Enabled = true
					out.NonFastForwardBlocked.Sources = append(out.NonFastForwardBlocked.Sources, prov)
				}
			case RuleRequiredSignatures:
				if isActive {
					out.RequiredSignatures.Enabled = true
					out.RequiredSignatures.Sources = append(out.RequiredSignatures.Sources, prov)
				}
			case RuleRequiredSignoff:
				if isActive {
					out.RequiredSignoff.Enabled = true
					out.RequiredSignoff.Sources = append(out.RequiredSignoff.Sources, prov)
				}
			case RuleCommitMessagePattern, RuleCommitAuthorEmailPattern,
				RuleCommitterEmailPattern, RuleBranchNamePattern, RuleTagNamePattern:
				if !isActive {
					continue
				}
				var p MetadataPatternRuleParams
				if err := json.Unmarshal(r.Params, &p); err == nil && p.Pattern != "" {
					out.MetadataPatterns = append(out.MetadataPatterns, EffectiveMetadataPatternRule{
						Provenance: prov,
						Params:     p,
					})
				}
			case RuleFilePathRestriction:
				if !isActive {
					continue
				}
				var p FilePathRestrictionParams
				if err := json.Unmarshal(r.Params, &p); err == nil && len(p.Patterns) > 0 {
					out.PushRules.FilePathRules = append(out.PushRules.FilePathRules, EffectiveFilePathRule{
						Provenance: prov,
						Params:     p,
					})
					for _, pat := range p.Patterns {
						restrictedPaths[pat] = struct{}{}
					}
				}
			case RuleMaxFilePathLength:
				if !isActive {
					continue
				}
				var p MaxFilePathLengthParams
				if err := json.Unmarshal(r.Params, &p); err == nil && p.MaxPathLength > 0 {
					if out.PushRules.MaxFilePathLength == nil || p.MaxPathLength < *out.PushRules.MaxFilePathLength {
						v := p.MaxPathLength
						out.PushRules.MaxFilePathLength = &v
					}
					out.PushRules.MaxFilePathLengthSources = append(out.PushRules.MaxFilePathLengthSources, prov)
				}
			case RuleFileExtensionRestriction:
				if !isActive {
					continue
				}
				var p FileExtensionRestrictionParams
				if err := json.Unmarshal(r.Params, &p); err == nil && len(p.Extensions) > 0 {
					out.PushRules.FileExtensionRules = append(out.PushRules.FileExtensionRules, EffectiveFileExtensionRule{
						Provenance: prov,
						Params:     p,
					})
					for _, ext := range p.Extensions {
						if norm := normalizePushFileExtension(ext); norm != "" {
							restrictedExts[norm] = struct{}{}
						}
					}
				}
			case RuleMaxFileSize:
				if !isActive {
					continue
				}
				var p MaxFileSizeParams
				if err := json.Unmarshal(r.Params, &p); err == nil && p.MaxFileSizeBytes > 0 {
					if out.PushRules.MaxFileSizeBytes == nil || p.MaxFileSizeBytes < *out.PushRules.MaxFileSizeBytes {
						v := p.MaxFileSizeBytes
						out.PushRules.MaxFileSizeBytes = &v
					}
					out.PushRules.MaxFileSizeSources = append(out.PushRules.MaxFileSizeSources, prov)
				}
			}
		}
	}

	// Finalize sorted allowed_merge_methods and conflict flag.
	methods := make([]string, 0, len(allowedMethods))
	for _, m := range AllMergeMethods {
		if allowedMethods[m] {
			methods = append(methods, m)
		}
	}
	out.AllowedMergeMethods = methods
	if len(methods) == 0 {
		out.MergeMethodConflict = true
		out.MergeMethodConflictCode = "MERGE_METHOD_CONFLICT"
		seen := make(map[string]struct{}, len(out.AllowedMergeMethodsSources))
		affected := make([]string, 0, len(out.AllowedMergeMethodsSources))
		for _, src := range out.AllowedMergeMethodsSources {
			if src.RulesetID == "" {
				continue
			}
			if _, ok := seen[src.RulesetID]; !ok {
				seen[src.RulesetID] = struct{}{}
				affected = append(affected, src.RulesetID)
			}
		}
		out.Warnings = append(out.Warnings, RulesetWarning{
			Code:               "MERGE_METHOD_CONFLICT",
			Message:            "No allowed merge methods remain after intersecting active rulesets.",
			AffectedRulesetIDs: affected,
		})
	}

	// Finalize sorted required_status_checks and detect conflicting provenance bindings.
	checkNames := make([]string, 0, len(checksByName))
	for name := range checksByName {
		checkNames = append(checkNames, name)
	}
	sort.Strings(checkNames)
	var conflictingChecks []string
	for _, name := range checkNames {
		agg := checksByName[name]
		out.RequiredStatusChecks = append(out.RequiredStatusChecks, EffectiveStatusCheck{
			CheckName:    name,
			AllowSkipped: agg.allowSkipped,
			AllowNeutral: agg.allowNeutral,
			Bindings:     agg.bindings,
			Sources:      agg.sources,
		})
		if hasConflictingCheckBindings(agg.bindings) {
			conflictingChecks = append(conflictingChecks, name)
		}
	}
	if len(conflictingChecks) > 0 {
		out.Warnings = append(out.Warnings, RulesetWarning{
			Code:                  "CONFLICTING_CHECK_BINDINGS",
			Message:               fmt.Sprintf("required_status_checks have multiple distinct provenance bindings for: %s", strings.Join(conflictingChecks, ", ")),
			ConflictingCheckNames: conflictingChecks,
		})
	}

	if len(restrictedPaths) > 0 {
		paths := make([]string, 0, len(restrictedPaths))
		for p := range restrictedPaths {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		out.PushRules.RestrictedFilePaths = paths
	}
	if len(restrictedExts) > 0 {
		exts := make([]string, 0, len(restrictedExts))
		for e := range restrictedExts {
			exts = append(exts, e)
		}
		sort.Strings(exts)
		out.PushRules.RestrictedFileExtensions = exts
	}

	return out
}

func hasConflictingCheckBindings(bindings []RequiredStatusCheckBinding) bool {
	if len(bindings) <= 1 {
		return false
	}
	first := bindingProvenanceKey(bindings[0])
	for _, b := range bindings[1:] {
		if bindingProvenanceKey(b) != first {
			return true
		}
	}
	return false
}

func bindingProvenanceKey(b RequiredStatusCheckBinding) string {
	return b.AppID + "\x00" + b.WorkflowPath + "\x00" + b.WorkflowSource + "\x00" + b.RunnerPoolClass
}

// RefSelectorsOverlap reports whether two Branch/Tag RefSelectors could match at least one common ref.
func RefSelectorsOverlap(category RulesetCategory, a, b RefSelector, defaultBranch string) bool {
	if category == RulesetCategoryPush {
		return true
	}
	if len(a.Include) == 0 || len(b.Include) == 0 {
		return false
	}
	// Check sample refs derived from both selectors plus defaultBranch.
	candidates := make([]string, 0, len(a.Include)+len(b.Include)+2)
	if defaultBranch != "" {
		candidates = append(candidates, NormalizeTargetRef(category, defaultBranch))
	} else if category == RulesetCategoryBranch {
		candidates = append(candidates, "refs/heads/main")
	}
	for _, p := range a.Include {
		candidates = append(candidates, sampleRefForPattern(category, p, defaultBranch))
	}
	for _, p := range b.Include {
		candidates = append(candidates, sampleRefForPattern(category, p, defaultBranch))
	}
	for _, ref := range candidates {
		if ref == "" {
			continue
		}
		if MatchesRefSelector(category, a, ref, defaultBranch) && MatchesRefSelector(category, b, ref, defaultBranch) {
			return true
		}
	}
	return false
}

func sampleRefForPattern(category RulesetCategory, pattern, defaultBranch string) string {
	if pattern == SelectorDefaultBranch {
		if defaultBranch != "" {
			return NormalizeTargetRef(category, defaultBranch)
		}
		return "refs/heads/main"
	}
	if pattern == SelectorAll {
		if category == RulesetCategoryTag {
			return "refs/tags/v1.0.0"
		}
		if defaultBranch != "" {
			return NormalizeTargetRef(category, defaultBranch)
		}
		return "refs/heads/main"
	}
	// Instantiate wildcards to a concrete representative ref name.
	sample := strings.ReplaceAll(pattern, "**", "sample")
	sample = strings.ReplaceAll(sample, "*", "sample")
	sample = strings.ReplaceAll(sample, "?", "x")
	return sample
}

// MatchesRefSelector evaluates whether targetRef matches sel (include minus exclude) per ADR-0007 §1.4.
func MatchesRefSelector(category RulesetCategory, sel RefSelector, targetRef, defaultBranch string) bool {
	if category == RulesetCategoryPush {
		return true
	}
	normTarget := NormalizeTargetRef(category, targetRef)
	if normTarget == "" {
		return false
	}
	normDefault := NormalizeTargetRef(category, defaultBranch)

	included := false
	for _, pat := range sel.Include {
		if matchSingleRefPattern(pat, normTarget, normDefault) {
			included = true
			break
		}
	}
	if !included {
		return false
	}
	for _, pat := range sel.Exclude {
		if matchSingleRefPattern(pat, normTarget, normDefault) {
			return false
		}
	}
	return true
}

func matchSingleRefPattern(pattern, normTarget, normDefault string) bool {
	switch pattern {
	case SelectorAll:
		return true
	case SelectorDefaultBranch:
		return normDefault != "" && normTarget == normDefault
	default:
		return Wildmatch(pattern, normTarget)
	}
}

// ValidateSaveTimeComposition enforces ADR-0007 §1.5 save-time validation for a candidate ruleset
// against existing layered rulesets for an affected repository (or scope).
//
// candidateDepth < otherDepth means candidate is an ancestor (parent); candidateDepth > otherDepth means candidate is a child.
func ValidateSaveTimeComposition(
	candidate ScopedRuleset,
	existing []ScopedRuleset,
	repoID string,
	defaultBranch string,
) ([]RulesetWarning, error) {
	if candidate.Ruleset == nil || candidate.Ruleset.Enforcement != EnforcementActive {
		return nil, nil
	}
	cand := candidate.Ruleset
	candHasMQ := rulesetHasRuleType(cand, RuleMergeQueue)

	var warnings []RulesetWarning
	var conflictingMQ []string

	// Build active overlapping layers per hierarchy relationship.
	ancestorsAndSame := make([]ScopedRuleset, 0, len(existing)+1)
	ancestorsAndSame = append(ancestorsAndSame, candidate)
	var descendants []ScopedRuleset

	for _, ex := range existing {
		if ex.Ruleset == nil || ex.Ruleset.ID == cand.ID || ex.Ruleset.Enforcement != EnforcementActive {
			continue
		}
		if ex.Ruleset.TargetCategory != cand.TargetCategory {
			continue
		}
		if !RefSelectorsOverlap(cand.TargetCategory, cand.RefSelector, ex.Ruleset.RefSelector, defaultBranch) {
			continue
		}

		// Check merge_queue singleton invariant (ADR-0007 §1.5).
		if candHasMQ && rulesetHasRuleType(ex.Ruleset, RuleMergeQueue) {
			switch {
			case ex.ScopeDepth < candidate.ScopeDepth:
				conflictingMQ = append(conflictingMQ, ex.Ruleset.ID)
			case ex.ScopeDepth == candidate.ScopeDepth:
				return nil, &RulesetConflictError{
					Code:                  "RULESET_CONFLICT",
					Message:               fmt.Sprintf("merge_queue is already defined by ruleset %q at this scope", ex.Ruleset.Name),
					ConflictingRulesetIDs: []string{ex.Ruleset.ID},
					Err:                   ErrRulesetConflict,
				}
			default:
				// Parent defining merge_queue when a descendant already has one: warn descendant.
				warnings = append(warnings, RulesetWarning{
					Code:               "DESCENDANT_MERGE_QUEUE_OVERRIDDEN",
					Message:            fmt.Sprintf("parent merge_queue takes precedence over descendant ruleset %q", ex.Ruleset.Name),
					AffectedRulesetIDs: []string{ex.Ruleset.ID},
					AffectedRepoIDs:    nonEmptySlice(repoID),
				})
			}
		}

		if ex.ScopeDepth <= candidate.ScopeDepth {
			ancestorsAndSame = append(ancestorsAndSame, ex)
		} else {
			descendants = append(descendants, ex)
		}
	}

	if len(conflictingMQ) > 0 {
		sort.Strings(conflictingMQ)
		return nil, &RulesetConflictError{
			Code:                  "MERGE_QUEUE_OWNED_BY_ANCESTOR",
			Message:               "merge_queue is owned by an ancestor ruleset and cannot be redefined at a lower scope",
			ConflictingRulesetIDs: conflictingMQ,
			Err:                   ErrMergeQueueOwnedByAncestor,
		}
	}

	// Check allowed_merge_methods intersection against ancestors + same-scope rulesets.
	// Child (or same-scope) save producing an empty intersection is rejected with 422 RULESET_CONFLICT.
	selfComposed := ComposeEffectiveRules(repoID, sampleRefForPattern(cand.TargetCategory, firstInclude(cand.RefSelector), defaultBranch), "", ancestorsAndSame)
	if selfComposed.MergeMethodConflict {
		ids := conflictingRulesetIDs(selfComposed.AllowedMergeMethodsSources, cand.ID)
		return nil, &RulesetConflictError{
			Code:                  "RULESET_CONFLICT",
			Message:               "allowed_merge_methods intersection with active rulesets is empty",
			ConflictingRulesetIDs: ids,
			Err:                   ErrRulesetConflict,
		}
	}
	warnings = append(warnings, selfComposed.Warnings...)

	// Parent save producing empty intersection with a descendant SUCCEEDS (parents are never blocked by descendants),
	// returning warnings naming affected descendants (ADR-0007 §1.5).
	for _, desc := range descendants {
		combined := append(append([]ScopedRuleset(nil), ancestorsAndSame...), desc)
		eff := ComposeEffectiveRules(repoID, sampleRefForPattern(desc.Ruleset.TargetCategory, firstInclude(desc.Ruleset.RefSelector), defaultBranch), "", combined)
		if eff.MergeMethodConflict {
			warnings = append(warnings, RulesetWarning{
				Code:               "DESCENDANT_MERGE_METHOD_CONFLICT",
				Message:            fmt.Sprintf("parent save causes empty allowed_merge_methods intersection for descendant ruleset %q", desc.Ruleset.Name),
				AffectedRulesetIDs: []string{desc.Ruleset.ID},
				AffectedRepoIDs:    nonEmptySlice(repoID),
			})
		}
	}

	return warnings, nil
}

func rulesetHasRuleType(rs *Ruleset, rt RuleType) bool {
	for _, r := range rs.Rules {
		if r.RuleType == rt {
			return true
		}
	}
	return false
}

func firstInclude(sel RefSelector) string {
	if len(sel.Include) == 0 {
		return ""
	}
	return sel.Include[0]
}

func nonEmptySlice(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{s}
}

func conflictingRulesetIDs(sources []RuleProvenance, excludeID string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(sources))
	for _, s := range sources {
		if s.RulesetID == "" || s.RulesetID == excludeID {
			continue
		}
		if _, dup := seen[s.RulesetID]; dup {
			continue
		}
		seen[s.RulesetID] = struct{}{}
		out = append(out, s.RulesetID)
	}
	sort.Strings(out)
	return out
}
