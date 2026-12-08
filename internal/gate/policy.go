package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
)

// SetBranchPolicyInput configures branch protection and merge queue rules for a branch pattern.
type SetBranchPolicyInput struct {
	RepoID                string          `json:"repo_id"`
	BranchPattern         string          `json:"branch_pattern"`
	RequireSignedCommits  bool            `json:"require_signed_commits"`
	RequireLinearHistory  bool            `json:"require_linear_history"`
	RequiredApprovals     int             `json:"required_approvals"`
	RequiredChecks        []RequiredCheck `json:"required_checks"`
	AllowedAppIDs         []string        `json:"allowed_app_ids"`
	AllowTreeOIDReuse     *bool           `json:"allow_tree_oid_reuse,omitempty"`
	MergeQueueEnabled     *bool           `json:"merge_queue_enabled,omitempty"`
	DefaultStackMergeMode StackMergeMode  `json:"default_stack_merge_mode,omitempty"`
	MaxBatchSize          int             `json:"max_batch_size,omitempty"`
	TimeoutSeconds        int             `json:"timeout_seconds,omitempty"`
	MaxInfraRetries       int             `json:"max_infra_retries,omitempty"`
	DisallowDeletion      bool            `json:"disallow_deletion,omitempty"`
	DisallowForcePush     bool            `json:"disallow_force_push,omitempty"`
	RequireCodeowners     bool            `json:"require_codeowners,omitempty"`
}

// EvaluatePolicyInput carries the PR eligibility snapshot and optional check verdicts for evaluation.
type EvaluatePolicyInput struct {
	RepoID        string              `json:"repo_id"`
	TargetBranch  string              `json:"target_branch"`
	CommitOID     string              `json:"commit_oid"`
	TreeOID       string              `json:"tree_oid"`
	Eligibility   EligibilitySnapshot `json:"eligibility"`
	Verdicts      []*GateVerdict      `json:"verdicts,omitempty"`
	RequireChecks bool                `json:"require_checks,omitempty"`
}

// NormalizeBranchName strips an optional refs/heads/ prefix for consistent pattern matching.
func NormalizeBranchName(branch string) string {
	b := strings.TrimSpace(branch)
	return strings.TrimPrefix(b, "refs/heads/")
}

// MatchBranchPattern checks whether targetBranch matches pattern (exact or path.Match glob).
func MatchBranchPattern(pattern, targetBranch string) bool {
	p := NormalizeBranchName(pattern)
	b := NormalizeBranchName(targetBranch)
	if p == "" || b == "" {
		return false
	}
	if p == b {
		return true
	}
	matched, err := path.Match(p, b)
	return err == nil && matched
}

// SelectMatchingPolicy picks the most specific matching policy (exact match beats wildcard).
func SelectMatchingPolicy(policies []*BranchPolicy, targetBranch string) *BranchPolicy {
	normTarget := NormalizeBranchName(targetBranch)
	var wildcardMatch *BranchPolicy
	for _, p := range policies {
		normPat := NormalizeBranchName(p.BranchPattern)
		if normPat == normTarget {
			return p
		}
		if MatchBranchPattern(normPat, normTarget) {
			if wildcardMatch == nil || len(normPat) > len(NormalizeBranchName(wildcardMatch.BranchPattern)) {
				wildcardMatch = p
			}
		}
	}
	return wildcardMatch
}

// NormalizeAndValidatePolicy fills defaults and validates a BranchPolicy before persistence.
func NormalizeAndValidatePolicy(p *BranchPolicy) error {
	p.RepoID = strings.TrimSpace(p.RepoID)
	p.BranchPattern = NormalizeBranchName(p.BranchPattern)
	if p.RepoID == "" || p.BranchPattern == "" {
		return fmt.Errorf("%w: repo_id and branch_pattern are required", ErrInvalidArgument)
	}
	if p.RequiredApprovals < 0 {
		return fmt.Errorf("%w: required_approvals must be >= 0", ErrInvalidArgument)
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
		return fmt.Errorf("%w: unsupported default_stack_merge_mode %q", ErrInvalidArgument, p.DefaultStackMergeMode)
	}

	allowedSet := make(map[string]struct{})
	for _, id := range p.AllowedAppIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			allowedSet[id] = struct{}{}
		}
	}
	if len(allowedSet) == 0 {
		allowedSet[RunSourceID] = struct{}{}
	}

	seenChecks := make(map[string]struct{}, len(p.RequiredChecks))
	normalizedChecks := make([]RequiredCheck, 0, len(p.RequiredChecks))
	for _, rc := range p.RequiredChecks {
		name := strings.TrimSpace(rc.CheckName)
		if name == "" {
			return fmt.Errorf("%w: required check name cannot be empty", ErrInvalidArgument)
		}
		appID := strings.TrimSpace(rc.AppID)
		if appID == "" {
			appID = RunSourceID
		}
		key := name + "\x00" + appID
		if _, dup := seenChecks[key]; dup {
			continue
		}
		seenChecks[key] = struct{}{}
		allowedSet[appID] = struct{}{}
		normalizedChecks = append(normalizedChecks, RequiredCheck{
			CheckName: name,
			AppID:     appID,
		})
	}
	sort.Slice(normalizedChecks, func(i, j int) bool {
		if normalizedChecks[i].CheckName != normalizedChecks[j].CheckName {
			return normalizedChecks[i].CheckName < normalizedChecks[j].CheckName
		}
		return normalizedChecks[i].AppID < normalizedChecks[j].AppID
	})
	p.RequiredChecks = normalizedChecks

	allowed := make([]string, 0, len(allowedSet))
	for id := range allowedSet {
		allowed = append(allowed, id)
	}
	sort.Strings(allowed)
	p.AllowedAppIDs = allowed

	p.PolicyVersion = ComputePolicyVersion(p)
	return nil
}

// ComputePolicyVersion computes a deterministic SHA-256 policy_version digest over the rule set.
func ComputePolicyVersion(p *BranchPolicy) string {
	type canonicalPolicy struct {
		RepoID                string          `json:"repo_id"`
		BranchPattern         string          `json:"branch_pattern"`
		RequireSignedCommits  bool            `json:"require_signed_commits"`
		RequireLinearHistory  bool            `json:"require_linear_history"`
		RequiredApprovals     int             `json:"required_approvals"`
		RequiredChecks        []RequiredCheck `json:"required_checks"`
		AllowedAppIDs         []string        `json:"allowed_app_ids"`
		AllowTreeOIDReuse     bool            `json:"allow_tree_oid_reuse"`
		MergeQueueEnabled     bool            `json:"merge_queue_enabled"`
		DefaultStackMergeMode StackMergeMode  `json:"default_stack_merge_mode"`
		MaxBatchSize          int             `json:"max_batch_size"`
		TimeoutSeconds        int             `json:"timeout_seconds"`
		MaxInfraRetries       int             `json:"max_infra_retries"`
	}
	raw, _ := json.Marshal(canonicalPolicy{
		RepoID:                p.RepoID,
		BranchPattern:         p.BranchPattern,
		RequireSignedCommits:  p.RequireSignedCommits,
		RequireLinearHistory:  p.RequireLinearHistory,
		RequiredApprovals:     p.RequiredApprovals,
		RequiredChecks:        p.RequiredChecks,
		AllowedAppIDs:         p.AllowedAppIDs,
		AllowTreeOIDReuse:     p.AllowTreeOIDReuse,
		MergeQueueEnabled:     p.MergeQueueEnabled,
		DefaultStackMergeMode: p.DefaultStackMergeMode,
		MaxBatchSize:          p.MaxBatchSize,
		TimeoutSeconds:        p.TimeoutSeconds,
		MaxInfraRetries:       p.MaxInfraRetries,
	})
	sum := sha256.Sum256(raw)
	return "pol_" + hex.EncodeToString(sum[:12])
}

// PolicyEvaluator evaluates PR eligibility snapshots and 6-tuple verdicts against a BranchPolicy.
type PolicyEvaluator struct{}

// Evaluate checks all policy requirements and returns structured unmet requirements if any fail.
func (PolicyEvaluator) Evaluate(
	policy *BranchPolicy,
	tenantID string,
	commitOID string,
	treeOID string,
	elig EligibilitySnapshot,
	verdicts []*GateVerdict,
	requireChecks bool,
) PolicyEvaluationResult {
	res := PolicyEvaluationResult{
		PolicyVersion: policy.PolicyVersion,
	}

	if elig.IsDraft {
		res.UnmetRequirements = append(res.UnmetRequirements, UnmetRequirement{
			Code:    "PR_IS_DRAFT",
			Message: "draft pull requests cannot enter the merge queue",
		})
	}
	if elig.UnresolvedThreadCount > 0 {
		res.UnmetRequirements = append(res.UnmetRequirements, UnmetRequirement{
			Code:    "UNRESOLVED_THREADS",
			Message: fmt.Sprintf("%d unresolved review thread(s) remain", elig.UnresolvedThreadCount),
		})
	}
	if len(elig.ChangesRequestedBy) > 0 {
		res.UnmetRequirements = append(res.UnmetRequirements, UnmetRequirement{
			Code:    "CHANGES_REQUESTED",
			Message: fmt.Sprintf("changes requested by %s", strings.Join(elig.ChangesRequestedBy, ", ")),
		})
	}

	validApprovers := make(map[string]struct{})
	for _, a := range elig.Approvals {
		if a.ActorID == "" {
			continue
		}
		if commitOID != "" && a.CommitOID != "" && a.CommitOID != commitOID {
			continue
		}
		validApprovers[a.ActorID] = struct{}{}
	}
	if len(validApprovers) < policy.RequiredApprovals {
		res.UnmetRequirements = append(res.UnmetRequirements, UnmetRequirement{
			Code:    "INSUFFICIENT_APPROVALS",
			Message: fmt.Sprintf("requires %d approval(s), got %d", policy.RequiredApprovals, len(validApprovers)),
		})
	}

	if policy.RequireSignedCommits && !elig.SignatureVerified {
		res.UnmetRequirements = append(res.UnmetRequirements, UnmetRequirement{
			Code:    "UNSIGNED_COMMIT",
			Message: "verified GPG/SSH commit signature is required",
		})
	}

	if policy.RequireLinearHistory && !elig.IsLinearHistory {
		res.UnmetRequirements = append(res.UnmetRequirements, UnmetRequirement{
			Code:    "NON_LINEAR_HISTORY",
			Message: "linear commit history is required",
		})
	}

	if requireChecks && len(policy.RequiredChecks) > 0 {
		binding := VerdictBinding{
			TenantID:      tenantID,
			RepoID:        policy.RepoID,
			TreeOID:       treeOID,
			CommitOID:     commitOID,
			PolicyVersion: policy.PolicyVersion,
		}
		passed := make(map[string]bool, len(policy.RequiredChecks))
		for _, v := range verdicts {
			if v == nil || v.Conclusion != VerdictPassed {
				continue
			}
			if err := ValidateVerdictBinding(policy, binding, v); err != nil {
				continue
			}
			passed[v.CheckName+"\x00"+v.AppID] = true
		}
		for _, rc := range policy.RequiredChecks {
			if !passed[rc.CheckName+"\x00"+rc.AppID] {
				res.UnmetRequirements = append(res.UnmetRequirements, UnmetRequirement{
					Code:      "MISSING_REQUIRED_CHECK",
					Message:   fmt.Sprintf("required check %q (app_id=%q) has not passed", rc.CheckName, rc.AppID),
					CheckName: rc.CheckName,
					AppID:     rc.AppID,
				})
			}
		}
	}

	res.Eligible = len(res.UnmetRequirements) == 0
	return res
}
