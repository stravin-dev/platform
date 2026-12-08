package gate

import (
	"errors"
	"time"
)

const (
	// RunSourceID is the canonical source and app_id for first-party Stravin Run verdicts.
	RunSourceID = "stravin-run"

	// UntrustedPRPool is the runner pool for untrusted pull request checks; never valid for Gate verdicts.
	UntrustedPRPool = "untrusted-pr"

	// DefaultGatePool is the default trusted runner pool for Gate speculative builds.
	DefaultGatePool = "gate"

	// MaxAtomicRefUpdates mirrors Stravin Core's ddb.MaxAtomicPushRefs hard transaction cap.
	MaxAtomicRefUpdates = 45

	// DefaultMaxBatchSize is the default speculative batch concurrency depth.
	DefaultMaxBatchSize = 5

	// DefaultTimeoutSeconds is the default speculative build timeout (30 minutes).
	DefaultTimeoutSeconds = 1800

	// DefaultMaxInfraRetries is the default non-blame front-of-queue retry budget for Run INFRA_ERRORs.
	DefaultMaxInfraRetries = 2

	// FastCancelTimeout enforces Gate's <200ms cancel acknowledgment SLA to stravin-run.
	FastCancelTimeout = 200 * time.Millisecond
)

var (
	ErrNotFound               = errors.New("not found")
	ErrInvalidArgument        = errors.New("invalid argument")
	ErrTenantMismatch         = errors.New("tenant mismatch")
	ErrAlreadyQueued          = errors.New("pull request already queued")
	ErrPolicyIneligible       = errors.New("pull request does not satisfy branch policy")
	ErrVerdictRejected        = errors.New("gate verdict rejected")
	ErrQueuePaused            = errors.New("merge queue is paused")
	ErrMergeConflict          = errors.New("speculative merge conflict")
	ErrRefConflict            = errors.New("atomic ref CAS conflict")
	ErrEpochConflict          = errors.New("core failover epoch conflict")
	ErrInvalidState           = errors.New("invalid state transition")
	ErrAtomicLimitExceed      = errors.New("atomic ref update limit exceeded")
	ErrEligibilityUnavailable = errors.New("authoritative eligibility provider is not configured")
)

// StackMergeMode defines how stacked PRs are validated and landed by Stravin Gate.
type StackMergeMode string

const (
	StackMergeModeFullStackAtomic StackMergeMode = "FULL_STACK_ATOMIC"
	StackMergeModeBottomUpCascade StackMergeMode = "BOTTOM_UP_CASCADE"
)

// QueuePriority defines queue ordering lanes (emergency > high > normal > low).
type QueuePriority string

const (
	PriorityLow       QueuePriority = "low"
	PriorityNormal    QueuePriority = "normal"
	PriorityHigh      QueuePriority = "high"
	PriorityEmergency QueuePriority = "emergency"
)

// Rank returns a higher integer for higher-priority lanes.
func (p QueuePriority) Rank() int {
	switch p {
	case PriorityEmergency:
		return 4
	case PriorityHigh:
		return 3
	case PriorityNormal, "":
		return 2
	case PriorityLow:
		return 1
	default:
		return 0
	}
}

// EntryState is the lifecycle state of a merge queue entry.
type EntryState string

const (
	EntryStateQueued  EntryState = "QUEUED"
	EntryStateTesting EntryState = "TESTING"
	EntryStateMerged  EntryState = "MERGED"
	EntryStateEvicted EntryState = "EVICTED"
)

// BatchState is the lifecycle state of a speculative batch.
type BatchState string

const (
	BatchStateBuilding  BatchState = "BUILDING"
	BatchStatePassed    BatchState = "PASSED"
	BatchStateFailed    BatchState = "FAILED"
	BatchStateCancelled BatchState = "CANCELLED"
)

// VerdictConclusion is the terminal status of a Gate check verdict.
type VerdictConclusion string

const (
	VerdictPassed             VerdictConclusion = "PASSED"
	VerdictFailed             VerdictConclusion = "FAILED"
	VerdictInfraError         VerdictConclusion = "INFRA_ERROR"
	VerdictExternalInfraError VerdictConclusion = "EXTERNAL_INFRA_ERROR"
	VerdictTimedOut           VerdictConclusion = "TIMED_OUT"
	VerdictCancelled          VerdictConclusion = "CANCELLED"
)

// EvictionReason classifies why an entry was removed from the merge queue.
type EvictionReason string

const (
	EvictionMergeConflict       EvictionReason = "MERGE_CONFLICT"
	EvictionRequiredCheckFailed EvictionReason = "REQUIRED_CHECK_FAILED"
	EvictionApprovalRevoked     EvictionReason = "APPROVAL_REVOKED"
	EvictionHeadOIDChanged      EvictionReason = "HEAD_OID_CHANGED"
	EvictionPolicyChanged       EvictionReason = "POLICY_CHANGED"
	EvictionQueueTimeout        EvictionReason = "QUEUE_TIMEOUT"
	EvictionUserDequeued        EvictionReason = "USER_DEQUEUED"
)

// RequiredCheck binds a required CI check name to an explicit trusted app_id (ADR-0002).
type RequiredCheck struct {
	CheckName string `json:"check_name"`
	AppID     string `json:"app_id"`
}

// BranchPolicy defines branch protection and merge queue rules for (tenant_id, repo_id, branch_pattern).
type BranchPolicy struct {
	ID                    string          `json:"id"`
	TenantID              string          `json:"tenant_id"`
	RepoID                string          `json:"repo_id"`
	BranchPattern         string          `json:"branch_pattern"`
	PolicyVersion         string          `json:"policy_version"`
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
	DisallowDeletion      bool            `json:"disallow_deletion,omitempty"`
	DisallowForcePush     bool            `json:"disallow_force_push,omitempty"`
	RequireCodeowners     bool            `json:"require_codeowners,omitempty"`
	CreatedAt             time.Time       `json:"created_at"`
	UpdatedAt             time.Time       `json:"updated_at"`
}

// ApprovalRecord captures a review approval bound to a commit OID.
type ApprovalRecord struct {
	ActorID         string   `json:"actor_id"`
	CommitOID       string   `json:"commit_oid"`
	CodeownerGroups []string `json:"codeowner_groups,omitempty"`
}

// EligibilitySnapshot is the point-in-time review and commit eligibility proof from Stravin Review.
type EligibilitySnapshot struct {
	IsDraft               bool             `json:"is_draft"`
	UnresolvedThreadCount int              `json:"unresolved_thread_count"`
	Approvals             []ApprovalRecord `json:"approvals"`
	ChangesRequestedBy    []string         `json:"changes_requested_by,omitempty"`
	SignatureVerified     bool             `json:"signature_verified"`
	IsLinearHistory       bool             `json:"is_linear_history"`
	EvaluatedAt           time.Time        `json:"evaluated_at,omitempty"`
}

// StackItem represents a single PR in an ordered bottom-to-top stack.
type StackItem struct {
	PullRequestID string              `json:"pull_request_id"`
	PRNumber      int64               `json:"pr_number,omitempty"`
	BaseRef       string              `json:"base_ref"`
	HeadRef       string              `json:"head_ref"`
	HeadCommitOID string              `json:"head_commit_oid"`
	TreeOID       string              `json:"tree_oid,omitempty"`
	CommitMessage string              `json:"commit_message,omitempty"`
	Eligibility   EligibilitySnapshot `json:"eligibility"`
}

// RulesetVersionSnapshot binds a Bypass & Enqueue entry to the exact (ruleset_id, policy_version)
// set validated at enqueue time so queue-land detects policy edits made while waiting in the queue.
type RulesetVersionSnapshot struct {
	RulesetID     string `json:"ruleset_id"`
	PolicyVersion int64  `json:"policy_version"`
}

// MergeQueueEntry represents an enqueued single PR or stacked PR group.
type MergeQueueEntry struct {
	ID                          string                   `json:"id"`
	TenantID                    string                   `json:"tenant_id"`
	RepoID                      string                   `json:"repo_id"`
	TargetBranch                string                   `json:"target_branch"`
	PullRequestID               string                   `json:"pull_request_id"`
	StackID                     string                   `json:"stack_id,omitempty"`
	StackMergeMode              StackMergeMode           `json:"stack_merge_mode"`
	StackItems                  []StackItem              `json:"stack_items,omitempty"`
	HeadCommitOID               string                   `json:"head_commit_oid"`
	TreeOID                     string                   `json:"tree_oid,omitempty"`
	SpeculativeBatchID          string                   `json:"speculative_batch_id,omitempty"`
	PolicyVersion               string                   `json:"policy_version"`
	Priority                    QueuePriority            `json:"priority"`
	Position                    int                      `json:"position"`
	State                       EntryState               `json:"state"`
	InfraRetryCount             int                      `json:"infra_retry_count"`
	EvictionReason              string                   `json:"eviction_reason,omitempty"`
	EnqueuedBy                  string                   `json:"enqueued_by"`
	BypassRuleIDs               []string                 `json:"bypass_rule_ids,omitempty"`
	BypassAllFailing            bool                     `json:"bypass_all_failing,omitempty"`
	AcknowledgedRuleIDs         []string                 `json:"acknowledged_rule_ids,omitempty"`
	BypassReason                string                   `json:"bypass_reason,omitempty"`
	BypassEvaluatedPolicyDigest string                   `json:"bypass_evaluated_policy_digest,omitempty"`
	BypassRulesetVersions       []RulesetVersionSnapshot `json:"bypass_ruleset_versions,omitempty"`
	EnqueuedAt                  time.Time                `json:"enqueued_at"`
	UpdatedAt                   time.Time                `json:"updated_at"`
}

// SpeculativeBatch tracks a speculative merge tree and its stravin-run check execution.
type SpeculativeBatch struct {
	ID                   string     `json:"id"`
	TenantID             string     `json:"tenant_id"`
	RepoID               string     `json:"repo_id"`
	TargetBranch         string     `json:"target_branch"`
	PolicyVersion        string     `json:"policy_version"`
	BaseCommitOID        string     `json:"base_commit_oid"`
	SpeculativeRef       string     `json:"speculative_ref"`
	SpeculativeCommitOID string     `json:"speculative_commit_oid"`
	SpeculativeTreeOID   string     `json:"speculative_tree_oid"`
	BatchRunID           string     `json:"batch_run_id,omitempty"`
	State                BatchState `json:"state"`
	TemporalWorkflowID   string     `json:"temporal_workflow_id,omitempty"`
	QueueEntryIDs        []string   `json:"queue_entry_ids,omitempty"`
	ReusedChecks         []string   `json:"reused_checks,omitempty"`
	ScheduledChecks      []string   `json:"scheduled_checks,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// GateVerdict binds a CI check conclusion to the canonical 6-tuple:
// (tenant_id, repo_id, tree_oid, commit_oid, policy_version, app_id).
type GateVerdict struct {
	ID                string            `json:"id"`
	TenantID          string            `json:"tenant_id"`
	RepoID            string            `json:"repo_id"`
	QueueEntryID      string            `json:"queue_entry_id"`
	BatchRunID        string            `json:"batch_run_id"`
	CommitOID         string            `json:"commit_oid"`
	TreeOID           string            `json:"tree_oid"`
	PolicyVersion     string            `json:"policy_version"`
	AppID             string            `json:"app_id"`
	Source            string            `json:"source"`
	RunnerPool        string            `json:"runner_pool"`
	CheckName         string            `json:"check_name"`
	Conclusion        VerdictConclusion `json:"conclusion"`
	ReusedFromTreeOID bool              `json:"reused_from_tree_oid"`
	ReceivedAt        time.Time         `json:"received_at"`
}

// TreeOIDCacheKey partitions cached passing verdicts to prevent untrusted pool or app poisoning.
type TreeOIDCacheKey struct {
	TenantID      string
	RepoID        string
	TreeOID       string
	CheckName     string
	AppID         string
	RunnerPool    string
	PolicyVersion string
}

// UnmetRequirement describes a single failed branch-policy check.
type UnmetRequirement struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	CheckName string `json:"check_name,omitempty"`
	AppID     string `json:"app_id,omitempty"`
}

// PolicyEvaluationResult is the outcome of evaluating a PR or batch against a BranchPolicy.
type PolicyEvaluationResult struct {
	Eligible          bool               `json:"eligible"`
	PolicyVersion     string             `json:"policy_version"`
	UnmetRequirements []UnmetRequirement `json:"unmet_requirements,omitempty"`
}

// QueueStatus summarizes active entries and speculative batches for a target branch.
type QueueStatus struct {
	RepoID        string              `json:"repo_id"`
	TargetBranch  string              `json:"target_branch"`
	Paused        bool                `json:"paused"`
	PauseReason   string              `json:"pause_reason,omitempty"`
	Entries       []*MergeQueueEntry  `json:"entries"`
	ActiveBatches []*SpeculativeBatch `json:"active_batches"`
}
