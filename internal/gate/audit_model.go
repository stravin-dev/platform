package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// AuditChainCount is the fixed number of hash chains per repository for gate.rule_evaluations (ADR-0007 §4.3).
	AuditChainCount = 16

	// AuditGenesisPrefix is the domain separator for chain genesis hashes (ADR-0007 §4.3).
	AuditGenesisPrefix = "stravin-audit-v1"

	// AuditHashAlgSHA256 is the default hash algorithm recorded on gate.audit_chain_heads.
	AuditHashAlgSHA256 = "sha256"

	// DefaultAuditRetentionYears is the default 7-year compliance retention window (ADR-0007 §4.5).
	DefaultAuditRetentionYears = 7
	MinAuditRetentionYears     = 1
	MaxAuditRetentionYears     = 10
)

var (
	// ErrAuditLeaseConflict indicates a fenced lease or head_seq mismatch on gate.audit_chain_heads.
	ErrAuditLeaseConflict = errors.New("audit chain lease or head_seq conflict")
	// ErrAuditChainIntegrity indicates a broken hash-chain link or sequence gap during verification.
	ErrAuditChainIntegrity = errors.New("audit hash chain integrity violation")
)

// AuditTableName identifies which chained audit table a head row tracks.
type AuditTableName string

const (
	AuditTableRuleEvaluations AuditTableName = "rule_evaluations"
	AuditTableRulesetAuditLog AuditTableName = "ruleset_audit_log"
)

// AuditEventKind identifies the terminal decision category recorded in gate.rule_evaluations (ADR-0007 §4.1).
type AuditEventKind string

const (
	AuditEventPRMerge      AuditEventKind = "pr_merge"
	AuditEventQueueLand    AuditEventKind = "queue_land"
	AuditEventDirectPush   AuditEventKind = "direct_push"
	AuditEventTagPush      AuditEventKind = "tag_push"
	AuditEventRefDelete    AuditEventKind = "ref_delete"
	AuditEventWebCommit    AuditEventKind = "web_commit"
	AuditEventPushRejected AuditEventKind = "push_rejected"
)

// AuditSource identifies the producer of a terminal decision row.
type AuditSource string

const (
	AuditSourceGate AuditSource = "gate"
	AuditSourceCore AuditSource = "core"
)

// AuditActorKind identifies the principal category recorded on audit rows (ADR-0007 §4.1).
type AuditActorKind string

const (
	AuditActorHuman   AuditActorKind = "human"
	AuditActorAgent   AuditActorKind = "agent"
	AuditActorApp     AuditActorKind = "app"
	AuditActorService AuditActorKind = "service"
)

// AuditEnforcedResult is the enforced outcome of active rulesets on a terminal event.
type AuditEnforcedResult string

const (
	AuditEnforcedPassed   AuditEnforcedResult = "PASSED"
	AuditEnforcedFailed   AuditEnforcedResult = "FAILED"
	AuditEnforcedBypassed AuditEnforcedResult = "BYPASSED"
	AuditEnforcedExempt   AuditEnforcedResult = "EXEMPT"
	AuditEnforcedDeferred AuditEnforcedResult = "DEFERRED"
)

// AuditConfigAction identifies a policy-relevant configuration mutation in gate.ruleset_audit_log (ADR-0007 §4.2).
type AuditConfigAction string

const (
	AuditActionCreate               AuditConfigAction = "CREATE"
	AuditActionUpdate               AuditConfigAction = "UPDATE"
	AuditActionDelete               AuditConfigAction = "DELETE"
	AuditActionEnforcementChange    AuditConfigAction = "ENFORCEMENT_CHANGE"
	AuditActionBypassListChange     AuditConfigAction = "BYPASS_LIST_CHANGE"
	AuditActionPropertyChange       AuditConfigAction = "PROPERTY_CHANGE"
	AuditActionPropertySchemaChange AuditConfigAction = "PROPERTY_SCHEMA_CHANGE"
	AuditActionRepoRenamed          AuditConfigAction = "REPO_RENAMED"
	AuditActionRepoMoved            AuditConfigAction = "REPO_MOVED"
	AuditActionOrgMoved             AuditConfigAction = "ORG_MOVED"
	AuditActionDefaultBranchChanged AuditConfigAction = "DEFAULT_BRANCH_CHANGED"
	AuditActionAuditPolicyChange    AuditConfigAction = "AUDIT_POLICY_CHANGE"
)

// AuditRulesetRef is the normalized ruleset reference stored in ruleset_results_json (ADR-0007 §4.1).
// Full definitions at that version live in gate.ruleset_audit_log.after_json.
type AuditRulesetRef struct {
	RulesetID     string             `json:"ruleset_id"`
	PolicyVersion int64              `json:"policy_version"`
	Enforcement   RulesetEnforcement `json:"enforcement"`
}

// AuditApprover records an eligible approver's live role and kind at evaluation time.
type AuditApprover struct {
	ActorID          string         `json:"actor_id"`
	ActorKind        AuditActorKind `json:"actor_kind"`
	RoleAtEvaluation string         `json:"role_at_evaluation"`
}

// AuditCheckOutcome records a required status check outcome with provenance.
type AuditCheckOutcome struct {
	CheckName       string `json:"check_name"`
	AppID           string `json:"app_id,omitempty"`
	Conclusion      string `json:"conclusion"`
	WorkflowPath    string `json:"workflow_path,omitempty"`
	WorkflowSource  string `json:"workflow_source,omitempty"`
	RunnerPoolClass string `json:"runner_pool_class,omitempty"`
}

// AuditRuleOutcome records per-rule evaluation and bypass attribution inside ruleset_results_json.
type AuditRuleOutcome struct {
	RuleID            string              `json:"rule_id"`
	RulesetID         string              `json:"ruleset_id,omitempty"`
	RuleType          string              `json:"rule_type,omitempty"`
	Result            string              `json:"result"`
	Approvers         []AuditApprover     `json:"approvers,omitempty"`
	Checks            []AuditCheckOutcome `json:"checks,omitempty"`
	UnmetRequirements []string            `json:"unmet_requirements,omitempty"`
	BypassActorID     string              `json:"bypass_actor_id,omitempty"`
	BypassActorType   string              `json:"bypass_actor_type,omitempty"`
	BypassMode        string              `json:"bypass_mode,omitempty"`
	BypassReason      string              `json:"bypass_reason,omitempty"`
}

// NormalizedRulesetResults is the structured JSONB payload stored in gate.rule_evaluations.ruleset_results_json.
type NormalizedRulesetResults struct {
	Rulesets              []AuditRulesetRef  `json:"rulesets"`
	RuleOutcomes          []AuditRuleOutcome `json:"rule_outcomes"`
	BundleSHA256          []string           `json:"bundle_sha256,omitempty"`
	DeferredRuleIDs       []string           `json:"deferred_rule_ids,omitempty"`
	CoalescedCount        uint32             `json:"coalesced_count,omitempty"`
	CodeownersFileChanged bool               `json:"codeowners_file_changed,omitempty"`
}

// RuleEvaluationRecord mirrors a row in gate.rule_evaluations (ADR-0007 §4.1).
type RuleEvaluationRecord struct {
	TenantID              string              `json:"tenant_id"`
	ID                    string              `json:"id"`
	OrgID                 string              `json:"org_id"`
	RepoID                string              `json:"repo_id"`
	TargetCategory        RulesetCategory     `json:"target_category"`
	TargetRef             string              `json:"target_ref"`
	EventKind             AuditEventKind      `json:"event_kind"`
	DecisionID            string              `json:"decision_id"`
	Source                AuditSource         `json:"source"`
	PullRequestID         string              `json:"pull_request_id"`
	PRNumber              int64               `json:"pr_number"`
	BaseCommitOID         string              `json:"base_commit_oid"`
	HeadCommitOID         string              `json:"head_commit_oid"`
	MergedCommitOID       string              `json:"merged_commit_oid"`
	ActorID               string              `json:"actor_id"`
	ActorKind             AuditActorKind      `json:"actor_kind"`
	PRAuthorID            string              `json:"pr_author_id"`
	PRInitiatorID         string              `json:"pr_initiator_id"`
	LastPusherID          string              `json:"last_pusher_id"`
	EnforcedResult        AuditEnforcedResult `json:"enforced_result"`
	ShadowResult          ShadowResult        `json:"shadow_result"`
	BypassUsed            bool                `json:"bypass_used"`
	ExemptUsed            bool                `json:"exempt_used"`
	EvaluatedPolicyDigest string              `json:"evaluated_policy_digest"`
	RulesetResultsJSON    json.RawMessage     `json:"ruleset_results_json"`
	ChainPartition        int16               `json:"chain_partition"`
	ChainSeq              int64               `json:"chain_seq"`
	PrevEventHash         string              `json:"prev_event_hash"`
	EventHash             string              `json:"event_hash"`
	TraceID               string              `json:"trace_id"`
	OccurredAt            time.Time           `json:"occurred_at"`
	TombstonedAt          *time.Time          `json:"tombstoned_at,omitempty"`
}

// RulesetAuditLogRecord mirrors a row in gate.ruleset_audit_log (ADR-0007 §4.2).
type RulesetAuditLogRecord struct {
	TenantID      string            `json:"tenant_id"`
	ID            string            `json:"id"`
	Action        AuditConfigAction `json:"action"`
	ActorID       string            `json:"actor_id"`
	ActorKind     AuditActorKind    `json:"actor_kind"`
	ScopeType     RulesetScopeType  `json:"scope_type"`
	ScopeID       string            `json:"scope_id"`
	RulesetID     string            `json:"ruleset_id"`
	BeforeJSON    json.RawMessage   `json:"before_json"`
	AfterJSON     json.RawMessage   `json:"after_json"`
	PolicyVersion int64             `json:"policy_version"`
	BundleSHA256  string            `json:"bundle_sha256"`
	DedupID       string            `json:"dedup_id"`
	ChainSeq      int64             `json:"chain_seq"`
	PrevEventHash string            `json:"prev_event_hash"`
	EventHash     string            `json:"event_hash"`
	TraceID       string            `json:"trace_id"`
	OccurredAt    time.Time         `json:"occurred_at"`
	TombstonedAt  *time.Time        `json:"tombstoned_at,omitempty"`
}

// AuditChainKey uniquely addresses one hash chain inside gate.audit_chain_heads.
type AuditChainKey struct {
	TenantID       string
	TableName      AuditTableName
	ScopeType      RulesetScopeType
	ScopeID        string
	ChainPartition int16
}

// ChainID returns the canonical chain identifier used as gate.audit_chain_heads.id
// and as the genesis hash domain input.
func (k AuditChainKey) ChainID() string {
	if k.TableName == AuditTableRulesetAuditLog {
		return ConfigChainID(k.ScopeType, k.ScopeID)
	}
	return EvalChainID(k.ScopeID, k.ChainPartition)
}

// AuditChainHead mirrors a row in gate.audit_chain_heads (ADR-0007 §4.3).
type AuditChainHead struct {
	TenantID         string           `json:"tenant_id"`
	ID               string           `json:"id"`
	TableName        AuditTableName   `json:"table_name"`
	ScopeType        RulesetScopeType `json:"scope_type"`
	ScopeID          string           `json:"scope_id"`
	ChainPartition   int16            `json:"chain_partition"`
	HashAlg          string           `json:"hash_alg"`
	HeadSeq          int64            `json:"head_seq"`
	HeadHash         string           `json:"head_hash"`
	LeaseOwner       string           `json:"lease_owner"`
	LeaseToken       int64            `json:"lease_token"`
	LeaseExpiresAt   *time.Time       `json:"lease_expires_at,omitempty"`
	LastVerifiedSeq  int64            `json:"last_verified_seq"`
	LastVerifiedHash string           `json:"last_verified_hash"`
	LastVerifiedAt   *time.Time       `json:"last_verified_at,omitempty"`
	LastCheckpointID string           `json:"last_checkpoint_id"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

// AuditRetentionPolicy mirrors a row in gate.audit_retention_policies (ADR-0007 §4.1, §4.5).
type AuditRetentionPolicy struct {
	TenantID             string           `json:"tenant_id"`
	ID                   string           `json:"id"`
	ScopeType            RulesetScopeType `json:"scope_type"`
	ScopeID              string           `json:"scope_id"`
	RetentionYears       int              `json:"retention_years"`
	AuditAllPassedPushes bool             `json:"audit_all_passed_pushes"`
	LegalHold            bool             `json:"legal_hold"`
	LegalHoldReason      string           `json:"legal_hold_reason,omitempty"`
	LegalHoldBy          string           `json:"legal_hold_by,omitempty"`
	LegalHoldAt          *time.Time       `json:"legal_hold_at,omitempty"`
	Tombstoned           bool             `json:"tombstoned"`
	TombstonedAt         *time.Time       `json:"tombstoned_at,omitempty"`
	UpdatedBy            string           `json:"updated_by,omitempty"`
	CreatedAt            time.Time        `json:"created_at"`
	UpdatedAt            time.Time        `json:"updated_at"`
}

// AcquireChainLeaseRequest requests acquisition or renewal of a single-writer appender lease.
type AcquireChainLeaseRequest struct {
	Chain      AuditChainKey
	LeaseOwner string
	LeaseTTL   time.Duration
	Now        time.Time
}

// AuditBatchCommitResult summarizes one atomic batch commit.
type AuditBatchCommitResult struct {
	Inserted    int
	Deduped     int
	NewHeadSeq  int64
	NewHeadHash string
}

// HookVerdictRecord matches the Core -> Gate hook.verdict contract (core-gate.md §4.4, §5.2).
type HookVerdictRecord struct {
	TenantID        string             `json:"tenant_id"`
	OrgID           string             `json:"org_id,omitempty"`
	RepoID          string             `json:"repo_id"`
	VerdictID       string             `json:"verdict_id"`
	Operation       string             `json:"operation"` // receive_pack | web_commit | delete_ref | merge_refs | atomic_ref_cas
	Decision        string             `json:"decision"`  // ALLOW | REJECT
	Updates         []RefTransition    `json:"updates"`
	ActorID         string             `json:"actor_id"`
	ActorKind       string             `json:"actor_kind"`
	Rulesets        []AuditRulesetRef  `json:"rulesets,omitempty"`
	RuleOutcomes    []AuditRuleOutcome `json:"rule_outcomes,omitempty"`
	BundleSHA256    []string           `json:"bundle_sha256,omitempty"`
	PushOptions     []string           `json:"push_options,omitempty"`
	DecisionID      string             `json:"decision_id,omitempty"`
	DeferredRuleIDs []string           `json:"deferred_rule_ids,omitempty"`
	CoalescedCount  uint32             `json:"coalesced_count,omitempty"`
	ProtectedRef    bool               `json:"protected_ref"`
	TraceID         string             `json:"trace_id,omitempty"`
	OccurredAt      time.Time          `json:"occurred_at,omitempty"`
}

// CoreRefUpdatedEvent matches Core -> Gate ref.updated carrying decision_id for crash reconciliation.
type CoreRefUpdatedEvent struct {
	TenantID   string    `json:"tenant_id"`
	RepoID     string    `json:"repo_id"`
	Ref        string    `json:"ref"`
	OID        string    `json:"oid"`
	PrevOID    string    `json:"prev_oid"`
	Epoch      uint64    `json:"epoch"`
	DecisionID string    `json:"decision_id,omitempty"`
	OccurredAt time.Time `json:"occurred_at,omitempty"`
}

// ConfigAuditSink receives policy-relevant configuration mutations asynchronously (never locks chain heads on CRUD path).
type ConfigAuditSink interface {
	RecordConfigMutation(ctx context.Context, record *RulesetAuditLogRecord)
}

// ColdAuditSink stores routine unprotected-ref passes outside the chained Postgres table
// (date-partitioned Parquet in the tenant audit bucket, ADR-0007 §4.1).
type ColdAuditSink interface {
	WriteRoutinePass(ctx context.Context, record *RuleEvaluationRecord) error
}

// AuditChainVerificationUpdate advances a single chain head's incremental verifier cursor (ADR-0007 §4.3).
type AuditChainVerificationUpdate struct {
	ChainID          string
	LastVerifiedSeq  int64
	LastVerifiedHash string
	LastVerifiedAt   time.Time
	LastCheckpointID string
}

// AuditStore defines tenant-scoped persistence for immutable audit chains, heads, and retention policies.
type AuditStore interface {
	AcquireAuditChainLease(ctx context.Context, req AcquireChainLeaseRequest) (*AuditChainHead, error)

	CommitRuleEvaluationBatch(
		ctx context.Context,
		chain AuditChainKey,
		leaseOwner string,
		leaseToken int64,
		candidates []*RuleEvaluationRecord,
		linkFn func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error),
	) (*AuditBatchCommitResult, error)

	CommitRulesetAuditLogBatch(
		ctx context.Context,
		chain AuditChainKey,
		leaseOwner string,
		leaseToken int64,
		candidates []*RulesetAuditLogRecord,
		linkFn func(head *AuditChainHead, newCandidates []*RulesetAuditLogRecord) ([]*RulesetAuditLogRecord, error),
	) (*AuditBatchCommitResult, error)

	GetAuditChainHead(ctx context.Context, tenantID, chainID string) (*AuditChainHead, error)
	ListAuditTenants(ctx context.Context) ([]string, error)
	ListAuditChainHeads(ctx context.Context, tenantID string, tableName AuditTableName, scopeID string) ([]*AuditChainHead, error)
	ListRuleEvaluationsByChain(ctx context.Context, tenantID, repoID string, chainPartition int16, afterSeq int64, limit int) ([]*RuleEvaluationRecord, error)
	ListRuleEvaluationsInRange(ctx context.Context, tenantID, repoID string, chainPartition int16, afterSeq, upToSeq int64, limit int) ([]*RuleEvaluationRecord, error)
	ListRulesetAuditLogByScope(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string, afterSeq int64, limit int) ([]*RulesetAuditLogRecord, error)
	ListRulesetAuditLogInRange(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string, afterSeq, upToSeq int64, limit int) ([]*RulesetAuditLogRecord, error)
	UpdateAuditChainHeadsVerification(ctx context.Context, tenantID string, updates []AuditChainVerificationUpdate) error

	UpsertAuditRetentionPolicy(ctx context.Context, policy *AuditRetentionPolicy) error
	GetAuditRetentionPolicy(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) (*AuditRetentionPolicy, error)

	ListUnchainedLandedDecisions(ctx context.Context, tenantID string, limit int) ([]*MergeDecision, error)
	MarkMergeDecisionsAuditChained(ctx context.Context, tenantID string, decisionIDs []string, chainedAt time.Time) error
}

// NormalizeActorKind returns a valid AuditActorKind, defaulting to human.
func NormalizeActorKind(raw string) AuditActorKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(AuditActorAgent):
		return AuditActorAgent
	case string(AuditActorApp):
		return AuditActorApp
	case string(AuditActorService):
		return AuditActorService
	default:
		return AuditActorHuman
	}
}

// MonthlyPartitionDDL returns idempotent DDL creating a monthly range partition for
// gate.rule_evaluations or gate.ruleset_audit_log covering the UTC month of monthStart.
func MonthlyPartitionDDL(table AuditTableName, monthStart time.Time) (string, error) {
	if table != AuditTableRuleEvaluations && table != AuditTableRulesetAuditLog {
		return "", fmt.Errorf("%w: unsupported audit table %q", ErrInvalidArgument, table)
	}
	start := time.Date(monthStart.UTC().Year(), monthStart.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	partName := fmt.Sprintf("gate.%s_y%04dm%02d", table, start.Year(), int(start.Month()))
	return fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s PARTITION OF gate.%s FOR VALUES FROM ('%s') TO ('%s');",
		partName,
		table,
		start.Format(time.RFC3339),
		end.Format(time.RFC3339),
	), nil
}

// ColdAuditObjectKey returns the canonical date-partitioned Parquet object key for routine passes (ADR-0007 §4.1).
func ColdAuditObjectKey(tenantID string, occurredAt time.Time, objectID string) string {
	ts := occurredAt.UTC()
	return fmt.Sprintf("audit/cold/tenant=%s/dt=%s/%s.parquet", tenantID, ts.Format("2006-01-02"), objectID)
}
