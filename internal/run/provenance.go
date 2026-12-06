package run

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// WorkflowSourceKind identifies where a workflow definition was loaded from (ADR-0007 §2.1 A3).
type WorkflowSourceKind string

const (
	// WorkflowSourceTargetBranch indicates the workflow definition was resolved from the protected target branch tip.
	WorkflowSourceTargetBranch WorkflowSourceKind = "target_branch"
	// WorkflowSourcePinnedSHA indicates a reusable/centralized workflow pinned to an immutable commit SHA.
	WorkflowSourcePinnedSHA WorkflowSourceKind = "pinned_sha"
	// WorkflowSourcePRHead indicates the workflow definition was loaded from the PR head (untrusted for required checks).
	WorkflowSourcePRHead WorkflowSourceKind = "pr_head"
)

// RunnerPoolClass classifies the trust boundary of a runner pool (ADR-0002 / ADR-0007 §2.1 A3).
type RunnerPoolClass string

const (
	// RunnerPoolClassTrusted represents protected or gate pools eligible to satisfy required checks.
	RunnerPoolClassTrusted RunnerPoolClass = "trusted"
	// RunnerPoolClassUntrusted represents untrusted-pr pools for fork or PR-head feedback workloads.
	RunnerPoolClassUntrusted RunnerPoolClass = "untrusted"
	// RunnerPoolClassDefault represents standard hosted-default pools (non-protected).
	RunnerPoolClassDefault RunnerPoolClass = "default"
)

// ClassifyRunnerPool maps a concrete runner pool name to its trust class.
func ClassifyRunnerPool(pool string) RunnerPoolClass {
	if IsProtectedPool(pool) {
		return RunnerPoolClassTrusted
	}
	if IsUntrustedPool(pool) {
		return RunnerPoolClassUntrusted
	}
	return RunnerPoolClassDefault
}

// NormalizeWorkflowSource validates and normalizes a WorkflowSourceKind value.
func NormalizeWorkflowSource(src WorkflowSourceKind, triggerEvent string) WorkflowSourceKind {
	switch WorkflowSourceKind(strings.ToLower(strings.TrimSpace(string(src)))) {
	case WorkflowSourceTargetBranch:
		return WorkflowSourceTargetBranch
	case WorkflowSourcePinnedSHA:
		return WorkflowSourcePinnedSHA
	case WorkflowSourcePRHead:
		return WorkflowSourcePRHead
	default:
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(triggerEvent)), "pull_request") {
			return WorkflowSourcePRHead
		}
		return WorkflowSourceTargetBranch
	}
}

// IsTrustedWorkflowSource reports whether src is eligible to satisfy required checks on protected targets.
func IsTrustedWorkflowSource(src WorkflowSourceKind) bool {
	return src == WorkflowSourceTargetBranch || src == WorkflowSourcePinnedSHA
}

// NormalizeConclusion enforces the ADR-0002 Run-only INFRA_ERROR boundary.
// External Checks API callers (app_id != stravin-run) can never self-assert INFRA_ERROR.
func NormalizeConclusion(appID string, conc Conclusion) Conclusion {
	c := Conclusion(strings.ToUpper(strings.TrimSpace(string(conc))))
	if c == ConclusionInfraError && strings.TrimSpace(appID) != DefaultAppID {
		return ConclusionExternalInfraError
	}
	return c
}

// CheckBinding is the canonical provenance tuple hashed into check_binding_digest (ADR-0007 §7.3, run-gate.md §6).
// Field order is strictly alphabetical so encoding/json emits canonical RFC 8785 JCS form.
type CheckBinding struct {
	AppID           string             `json:"app_id"`
	CheckName       string             `json:"check_name"`
	RunnerPoolClass RunnerPoolClass    `json:"runner_pool_class"`
	WorkflowPath    string             `json:"workflow_path"`
	WorkflowSource  WorkflowSourceKind `json:"workflow_source"`
}

// ComputeCheckBindingDigest computes SHA-256 over the canonical provenance binding tuple,
// returning a "cbd_<hex>" identifier used to bind verdicts and tree_oid reuse independently
// of unrelated global ruleset policy_version changes.
func ComputeCheckBindingDigest(b CheckBinding) string {
	norm := CheckBinding{
		AppID:           strings.TrimSpace(b.AppID),
		CheckName:       strings.TrimSpace(b.CheckName),
		RunnerPoolClass: RunnerPoolClass(strings.ToLower(strings.TrimSpace(string(b.RunnerPoolClass)))),
		WorkflowPath:    strings.TrimSpace(b.WorkflowPath),
		WorkflowSource:  WorkflowSourceKind(strings.ToLower(strings.TrimSpace(string(b.WorkflowSource)))),
	}
	if norm.AppID == "" {
		norm.AppID = DefaultAppID
	}
	if norm.RunnerPoolClass == "" {
		norm.RunnerPoolClass = RunnerPoolClassDefault
	}
	raw, _ := json.Marshal(norm)
	sum := sha256.Sum256(raw)
	return "cbd_" + hex.EncodeToString(sum[:])
}

func normalizeVerdictProvenance(v CheckVerdict) CheckVerdict {
	if strings.TrimSpace(v.AppID) == "" {
		v.AppID = DefaultAppID
	}
	if v.RunnerPoolClass == "" {
		v.RunnerPoolClass = ClassifyRunnerPool(v.RunnerPool)
	}
	if v.WorkflowSource == "" {
		v.WorkflowSource = NormalizeWorkflowSource(v.WorkflowSource, v.TriggerEvent)
	}
	if strings.TrimSpace(v.CheckBindingDigest) == "" {
		v.CheckBindingDigest = ComputeCheckBindingDigest(CheckBinding{
			AppID:           v.AppID,
			CheckName:       v.CheckName,
			RunnerPoolClass: v.RunnerPoolClass,
			WorkflowPath:    v.WorkflowPath,
			WorkflowSource:  v.WorkflowSource,
		})
	}
	return v
}

func verdictStatus(c Conclusion) string {
	switch c {
	case ConclusionCancelled:
		return string(RunStatusCancelled)
	case ConclusionQueued:
		return string(JobStatusQueued)
	case ConclusionInProgress, ConclusionPending:
		return string(JobStatusInProgress)
	default:
		return string(RunStatusCompleted)
	}
}

// CommitCheckStatus represents the latest state and trusted provenance of a check on a commit.
type CommitCheckStatus struct {
	CheckName          string             `json:"check_name"`
	Status             string             `json:"status"`
	Conclusion         Conclusion         `json:"conclusion"`
	RunID              string             `json:"run_id,omitempty"`
	JobID              string             `json:"job_id,omitempty"`
	VerdictID          string             `json:"verdict_id,omitempty"`
	AppID              string             `json:"app_id"`
	WorkflowPath       string             `json:"workflow_path"`
	WorkflowSource     WorkflowSourceKind `json:"workflow_source"`
	WorkflowSourceOID  string             `json:"workflow_source_oid"`
	RunnerPool         string             `json:"runner_pool"`
	RunnerPoolClass    RunnerPoolClass    `json:"runner_pool_class"`
	TriggerEvent       string             `json:"trigger_event,omitempty"`
	CheckBindingDigest string             `json:"check_binding_digest"`
	ReusedFromTreeOID  bool               `json:"reused_from_tree_oid"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

// CommitChecksResult is returned by GET /v1/repos/{repo_id}/commits/{commit_oid}/checks.
type CommitChecksResult struct {
	TenantID       string              `json:"tenant_id"`
	RepoID         string              `json:"repo_id"`
	CommitOID      string              `json:"commit_oid"`
	ChecksStateRev int64               `json:"checks_state_rev"`
	Checks         []CommitCheckStatus `json:"checks"`
}

// RequiredCheckRule defines a ruleset's required status check with provenance binding (ADR-0007 §2.1 A3).
type RequiredCheckRule struct {
	CheckName       string             `json:"check_name"`
	AppID           string             `json:"app_id"`
	WorkflowPath    string             `json:"workflow_path"`
	WorkflowSource  WorkflowSourceKind `json:"workflow_source"`
	RunnerPoolClass RunnerPoolClass    `json:"runner_pool_class"`
	AllowSkipped    bool               `json:"allow_skipped"`
	AllowNeutral    bool               `json:"allow_neutral"`
}

// CheckEvaluationCode classifies the evaluation result of a required status check.
type CheckEvaluationCode string

const (
	CheckEvalPassed     CheckEvaluationCode = "CHECK_PASSED"
	CheckEvalFailed     CheckEvaluationCode = "CHECK_FAILED"
	CheckEvalPending    CheckEvaluationCode = "CHECK_PENDING"
	CheckEvalUntrusted  CheckEvaluationCode = "CHECK_UNTRUSTED"
	CheckEvalInfraRetry CheckEvaluationCode = "CHECK_INFRA_RETRY"
)

// CheckEvaluationOutcome is the result of evaluating a RequiredCheckRule against observed commit checks.
type CheckEvaluationOutcome struct {
	CheckName          string              `json:"check_name"`
	Passed             bool                `json:"passed"`
	RetryableInfra     bool                `json:"retryable_infra"`
	Code               CheckEvaluationCode `json:"code"`
	Reason             string              `json:"reason,omitempty"`
	Conclusion         Conclusion          `json:"conclusion,omitempty"`
	CheckBindingDigest string              `json:"check_binding_digest"`
	MatchedVerdictID   string              `json:"matched_verdict_id,omitempty"`
}

// EvaluateRequiredCheck evaluates a required status check binding against observed checks for a commit.
// Enforces anti-spoofing provenance binding (ADR-0007 §2.1 A3), SKIPPED/NEUTRAL configuration,
// Run-only INFRA_ERROR non-blame requeue, and untrusted pool rejection.
func EvaluateRequiredCheck(rule RequiredCheckRule, checks []CommitCheckStatus) CheckEvaluationOutcome {
	appID := strings.TrimSpace(rule.AppID)
	if appID == "" {
		appID = DefaultAppID
	}
	wfSource := rule.WorkflowSource
	if wfSource == "" {
		wfSource = WorkflowSourceTargetBranch
	}
	poolClass := rule.RunnerPoolClass
	if poolClass == "" {
		poolClass = RunnerPoolClassTrusted
	}
	expectedDigest := ComputeCheckBindingDigest(CheckBinding{
		AppID:           appID,
		CheckName:       rule.CheckName,
		RunnerPoolClass: poolClass,
		WorkflowPath:    rule.WorkflowPath,
		WorkflowSource:  wfSource,
	})

	sawCheckName := false
	var matched *CommitCheckStatus
	for i := range checks {
		c := &checks[i]
		if c.CheckName != rule.CheckName {
			continue
		}
		sawCheckName = true
		if !provenanceMatches(rule, appID, wfSource, poolClass, expectedDigest, *c) {
			continue
		}
		if matched == nil || c.UpdatedAt.After(matched.UpdatedAt) {
			matched = c
		}
	}

	if matched == nil {
		if sawCheckName {
			return CheckEvaluationOutcome{
				CheckName:          rule.CheckName,
				Passed:             false,
				Code:               CheckEvalUntrusted,
				Reason:             "observed check run does not match required trusted provenance binding",
				CheckBindingDigest: expectedDigest,
			}
		}
		return CheckEvaluationOutcome{
			CheckName:          rule.CheckName,
			Passed:             false,
			Code:               CheckEvalPending,
			Reason:             "required check has not reported",
			CheckBindingDigest: expectedDigest,
		}
	}

	conc := NormalizeConclusion(matched.AppID, matched.Conclusion)
	out := CheckEvaluationOutcome{
		CheckName:          rule.CheckName,
		Conclusion:         conc,
		CheckBindingDigest: expectedDigest,
		MatchedVerdictID:   matched.VerdictID,
	}

	switch conc {
	case ConclusionSuccess:
		out.Passed = true
		out.Code = CheckEvalPassed
	case ConclusionSkipped:
		if rule.AllowSkipped {
			out.Passed = true
			out.Code = CheckEvalPassed
		} else {
			out.Code = CheckEvalFailed
			out.Reason = "SKIPPED conclusion is not allowed by required check rule"
		}
	case ConclusionNeutral:
		if rule.AllowNeutral {
			out.Passed = true
			out.Code = CheckEvalPassed
		} else {
			out.Code = CheckEvalFailed
			out.Reason = "NEUTRAL conclusion is not allowed by required check rule"
		}
	case ConclusionInfraError:
		// NormalizeConclusion already guarantees INFRA_ERROR is strictly stravin-run only.
		out.Passed = false
		out.RetryableInfra = true
		out.Code = CheckEvalInfraRetry
		out.Reason = "stravin-run INFRA_ERROR triggers non-blame requeue"
	case ConclusionQueued, ConclusionInProgress, ConclusionPending, ConclusionNone:
		out.Passed = false
		out.Code = CheckEvalPending
		out.Reason = "required check is still in progress"
	default:
		// FAILURE, TIMED_OUT, CANCELLED, ACTION_REQUIRED, STALE, EXTERNAL_INFRA_ERROR
		out.Passed = false
		out.Code = CheckEvalFailed
		out.Reason = "check concluded with " + string(conc)
	}
	return out
}

func provenanceMatches(
	rule RequiredCheckRule,
	expectedAppID string,
	expectedSource WorkflowSourceKind,
	expectedPoolClass RunnerPoolClass,
	expectedDigest string,
	observed CommitCheckStatus,
) bool {
	if observed.AppID != expectedAppID {
		return false
	}
	if rule.WorkflowPath != "" && observed.WorkflowPath != rule.WorkflowPath {
		return false
	}
	// PR-head definitions and untrusted pools can NEVER satisfy a trusted required check.
	if observed.WorkflowSource == WorkflowSourcePRHead || !IsTrustedWorkflowSource(observed.WorkflowSource) {
		return false
	}
	if observed.WorkflowSource != expectedSource {
		return false
	}
	if observed.RunnerPoolClass != expectedPoolClass {
		return false
	}
	if expectedPoolClass == RunnerPoolClassTrusted && !IsProtectedPool(observed.RunnerPool) {
		return false
	}
	if observed.CheckBindingDigest != "" && observed.CheckBindingDigest != expectedDigest {
		return false
	}
	return true
}
