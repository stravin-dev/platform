// Package run implements the stravin-run control plane: Temporal DAG orchestration,
// Phase 1 pull job-lease protocol, live ANSI SSE log streaming, Artifacts & Cache wire API,
// regional placement guardrails, and STRAVIN_RUN JetStream event emission.
package run

import (
	"errors"
	"strings"
	"time"

	"stravin.dev/platform/pkg/workflow"
)

// RunStatus represents the lifecycle state of a workflow run.
type RunStatus string

const (
	RunStatusQueued     RunStatus = "QUEUED"
	RunStatusInProgress RunStatus = "IN_PROGRESS"
	RunStatusCompleted  RunStatus = "COMPLETED"
	RunStatusCancelled  RunStatus = "CANCELLED"
)

// JobStatus represents the lifecycle state of a workflow job.
type JobStatus string

const (
	JobStatusQueued     JobStatus = "QUEUED"
	JobStatusLeased     JobStatus = "LEASED"
	JobStatusInProgress JobStatus = "IN_PROGRESS"
	JobStatusCompleted  JobStatus = "COMPLETED"
	JobStatusCancelled  JobStatus = "CANCELLED"
)

// Conclusion represents the terminal verdict of a run or job.
type Conclusion string

const (
	ConclusionNone               Conclusion = ""
	ConclusionSuccess            Conclusion = "SUCCESS"
	ConclusionNeutral            Conclusion = "NEUTRAL"
	ConclusionFailure            Conclusion = "FAILURE"
	ConclusionCancelled          Conclusion = "CANCELLED"
	ConclusionTimedOut           Conclusion = "TIMED_OUT"
	ConclusionSkipped            Conclusion = "SKIPPED"
	ConclusionActionRequired     Conclusion = "ACTION_REQUIRED"
	ConclusionStale              Conclusion = "STALE"
	ConclusionInfraError         Conclusion = "INFRA_ERROR"
	ConclusionExternalInfraError Conclusion = "EXTERNAL_INFRA_ERROR"
	ConclusionQueued             Conclusion = "QUEUED"
	ConclusionInProgress         Conclusion = "IN_PROGRESS"
	ConclusionPending            Conclusion = "PENDING"
)

// LeaseState tracks the lifecycle of a 6-tuple runner lease.
type LeaseState string

const (
	LeaseStateActive    LeaseState = "ACTIVE"
	LeaseStateCompleted LeaseState = "COMPLETED"
	LeaseStateCancelled LeaseState = "CANCELLED"
	LeaseStateExpired   LeaseState = "EXPIRED"
)

// ArtifactStatus tracks the lifecycle of a workflow artifact.
type ArtifactStatus string

const (
	ArtifactStatusPending ArtifactStatus = "PENDING"
	ArtifactStatusReady   ArtifactStatus = "READY"
	ArtifactStatusExpired ArtifactStatus = "EXPIRED"
)

// CacheStatus tracks the lifecycle of a cache entry.
type CacheStatus string

const (
	CacheStatusPending   CacheStatus = "PENDING"
	CacheStatusCommitted CacheStatus = "COMMITTED"
	CacheStatusExpired   CacheStatus = "EXPIRED"
)

// CacheHitTier reports whether a cache lookup matched exact, restore-key, or missed.
type CacheHitTier string

const (
	CacheHitExact   CacheHitTier = "exact"
	CacheHitRestore CacheHitTier = "restore"
	CacheHitMiss    CacheHitTier = "miss"
)

// Canonical runner pools and isolation helpers (ADR-0002 / run-artifacts-cache.md).
const (
	PoolDefault     = "hosted-default"
	PoolUntrustedPR = "untrusted-pr"
	PoolProtected   = "protected"
	PoolGate        = "gate"

	DefaultAppID         = "stravin-run"
	DefaultPolicyVersion = "v1"
	DefaultHomeRegion    = "us-west-2"
	DefaultArchiveFormat = "tar.zst"
	DefaultPartSizeBytes = 32 * 1024 * 1024 // 32 MiB
	MaxMultipartParts    = 10000
	DefaultRetentionDays = 90
	MaxRetentionDays     = 400
	DefaultCacheQuota    = 10 * 1024 * 1024 * 1024 // 10 GiB
	MaxSingleCacheBytes  = 5 * 1024 * 1024 * 1024  // 5 GiB
	MaxRuntimeTokenTTL   = 300 * time.Second       // <= 300s per run-artifacts-cache.md
	MaxGitTokenTTL       = 120 * time.Second       // <= 120s per ADR-0002
	MaxDownloadURLTTL    = 120 * time.Second       // <= 120s per run-artifacts-cache.md
	MaxUploadURLTTL      = 900 * time.Second       // <= 900s per run-artifacts-cache.md
)

// IsProtectedPool reports whether pool is a privileged merge-queue or protected pool.
func IsProtectedPool(pool string) bool {
	p := strings.ToLower(strings.TrimSpace(pool))
	return p == PoolGate || p == PoolProtected || strings.HasPrefix(p, "gate-") || strings.HasPrefix(p, "protected-")
}

// IsUntrustedPool reports whether pool executes untrusted pull request workloads.
func IsUntrustedPool(pool string) bool {
	p := strings.ToLower(strings.TrimSpace(pool))
	return p == PoolUntrustedPR || strings.HasPrefix(p, "untrusted-")
}

// IsPRRefScope reports whether a ref scope belongs to an unmerged pull request.
func IsPRRefScope(refScope string) bool {
	return strings.HasPrefix(strings.TrimSpace(refScope), "refs/pull/")
}

// Domain sentinel errors mapped to canonical HTTP error envelopes.
var (
	ErrInvalidArgument          = errors.New("invalid argument")
	ErrNotFound                 = errors.New("not found")
	ErrConflict                 = errors.New("conflict")
	ErrUnauthenticated          = errors.New("unauthenticated")
	ErrPermissionDenied         = errors.New("permission denied")
	ErrTenantMismatch           = errors.New("tenant mismatch")
	ErrPayloadTooLarge          = errors.New("payload too large")
	ErrArtifactAlreadyExists    = errors.New("artifact already exists")
	ErrCacheAlreadyExists       = errors.New("cache entry already exists")
	ErrCacheReservationInFlight = errors.New("cache reservation already in flight")
	ErrPoolIsolationViolation   = errors.New("runner pool isolation violation")
	ErrResidencyViolation       = errors.New("tenant data residency violation")
	ErrLeaseMismatch            = errors.New("6-tuple lease binding mismatch")
)

// WorkflowRun represents a single execution of a compiled WorkflowIR.
type WorkflowRun struct {
	ID                 string               `json:"id"`
	TenantID           string               `json:"tenant_id"`
	RepoID             string               `json:"repo_id"`
	CoreTenantID       string               `json:"core_tenant_id,omitempty"`
	CoreRepoID         string               `json:"core_repo_id,omitempty"`
	WorkflowPath       string               `json:"workflow_path"`
	WorkflowName       string               `json:"workflow_name"`
	WorkflowSource     WorkflowSourceKind   `json:"workflow_source,omitempty"`
	WorkflowSourceOID  string               `json:"workflow_source_oid,omitempty"`
	TriggerEvent       string               `json:"trigger_event"`
	RefName            string               `json:"ref_name"`
	BaseRefName        string               `json:"base_ref_name,omitempty"`
	DefaultRefName     string               `json:"default_ref_name,omitempty"`
	CommitOID          string               `json:"commit_oid"`
	TreeOID            string               `json:"tree_oid"`
	AppID              string               `json:"app_id,omitempty"`
	PolicyVersion      string               `json:"policy_version,omitempty"`
	IsForkPR           bool                 `json:"is_fork_pr,omitempty"`
	ApprovedBy         string               `json:"approved_by,omitempty"`
	ApprovedAt         *time.Time           `json:"approved_at,omitempty"`
	Status             RunStatus            `json:"status"`
	Conclusion         Conclusion           `json:"conclusion"`
	TemporalWorkflowID string               `json:"temporal_workflow_id"`
	TemporalRunID      string               `json:"temporal_run_id"`
	ActorID            string               `json:"actor_id"`
	RunNumber          int                  `json:"run_number,omitempty"`
	CommitTitle        string               `json:"commit_title,omitempty"`
	ActorName          string               `json:"actor_name,omitempty"`
	Spec               *workflow.WorkflowIR `json:"spec,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
	StartedAt          *time.Time           `json:"started_at,omitempty"`
	CompletedAt        *time.Time           `json:"completed_at,omitempty"`
	UpdatedAt          time.Time            `json:"updated_at"`
}

// WorkflowJob represents an executable job node (including expanded matrix shards) in a WorkflowRun.
type WorkflowJob struct {
	ID           string            `json:"id"`
	TenantID     string            `json:"tenant_id"`
	RunID        string            `json:"run_id"`
	RepoID       string            `json:"repo_id"`
	JobKey       string            `json:"job_key"`
	Name         string            `json:"name"`
	RunnerPool   string            `json:"runner_pool"`
	Region       string            `json:"region,omitempty"`
	Labels       []string          `json:"labels"`
	Needs        []string          `json:"needs"`
	Matrix       map[string]string `json:"matrix,omitempty"`
	Status       JobStatus         `json:"status"`
	Conclusion   Conclusion        `json:"conclusion"`
	Attempt      int               `json:"attempt"`
	LogObjectKey string            `json:"log_object_key,omitempty"`
	Spec         *workflow.JobIR   `json:"spec,omitempty"`
	Outputs      map[string]string `json:"outputs,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	StartedAt    *time.Time        `json:"started_at,omitempty"`
	CompletedAt  *time.Time        `json:"completed_at,omitempty"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// LeaseTuple is the mandatory 6-tuple binding every Phase 1 job lease (ADR-0002).
type LeaseTuple struct {
	TenantID         string `json:"tenant_id"`
	RepoID           string `json:"repo_id"`
	RunnerPool       string `json:"runner_pool"`
	JobID            string `json:"job_id"`
	AttemptID        string `json:"attempt_id"`
	RunnerInstanceID string `json:"runner_instance_id"`
}

// RunnerLease represents an active or historical job lease held by a hosted or external runner.
type RunnerLease struct {
	LeaseID                 string     `json:"lease_id"`
	TenantID                string     `json:"tenant_id"`
	RepoID                  string     `json:"repo_id"`
	RunID                   string     `json:"run_id"`
	JobID                   string     `json:"job_id"`
	AttemptID               string     `json:"attempt_id"`
	RunnerPool              string     `json:"runner_pool"`
	RunnerInstanceID        string     `json:"runner_instance_id"`
	TokenJTI                string     `json:"token_jti"`
	State                   LeaseState `json:"state"`
	CancelRequested         bool       `json:"cancel_requested"`
	EndpointOverrideAllowed bool       `json:"endpoint_override_allowed"`
	LogStreamURL            string     `json:"log_stream_url"`
	RuntimeToken            string     `json:"runtime_token,omitempty"`
	GitReadToken            string     `json:"git_read_token,omitempty"`
	HeartbeatAt             time.Time  `json:"heartbeat_at"`
	ExpiresAt               time.Time  `json:"expires_at"`
	CreatedAt               time.Time  `json:"created_at"`
}

// Tuple returns the 6-tuple binding of this lease.
func (l RunnerLease) Tuple() LeaseTuple {
	return LeaseTuple{
		TenantID:         l.TenantID,
		RepoID:           l.RepoID,
		RunnerPool:       l.RunnerPool,
		JobID:            l.JobID,
		AttemptID:        l.AttemptID,
		RunnerInstanceID: l.RunnerInstanceID,
	}
}

// LogChunk is a single ordered ANSI log frame streamed by a runner.
type LogChunk struct {
	Sequence  int64     `json:"sequence"`
	StepID    string    `json:"step_id"`
	Data      string    `json:"data"`
	Timestamp time.Time `json:"timestamp"`
}

// PresignedPart describes a single multipart upload target URL.
type PresignedPart struct {
	PartNumber int       `json:"part_number"`
	UploadURL  string    `json:"upload_url"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// PartETag pairs a multipart part number with its server-returned ETag.
type PartETag struct {
	PartNumber int    `json:"part_number"`
	ETag       string `json:"etag"`
}

// ArtifactManifestEntry records per-file integrity metadata inside an artifact archive.
type ArtifactManifestEntry struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	Mode      string `json:"mode"`
}

// Artifact represents a workflow artifact metadata row in run.artifacts.
type Artifact struct {
	ID                string                  `json:"artifact_id"`
	TenantID          string                  `json:"tenant_id"`
	RepoID            string                  `json:"repo_id"`
	RunID             string                  `json:"run_id"`
	JobID             string                  `json:"job_id"`
	Name              string                  `json:"name"`
	ArchiveFormat     string                  `json:"archive_format"`
	Status            ArtifactStatus          `json:"status"`
	UploadID          string                  `json:"upload_id,omitempty"`
	S3Key             string                  `json:"s3_key,omitempty"`
	ArchiveSHA256     string                  `json:"archive_sha256"`
	TotalBytes        int64                   `json:"total_bytes"`
	UncompressedBytes int64                   `json:"uncompressed_bytes,omitempty"`
	FileCount         int                     `json:"file_count"`
	Manifest          []ArtifactManifestEntry `json:"sha256_manifest,omitempty"`
	ExpiresAt         time.Time               `json:"expires_at"`
	CreatedAt         time.Time               `json:"created_at"`
	UpdatedAt         time.Time               `json:"updated_at"`
}

// CacheEntry represents a content-addressed build cache entry in run.cache_entries.
type CacheEntry struct {
	ID             string      `json:"cache_id"`
	TenantID       string      `json:"tenant_id"`
	RepoID         string      `json:"repo_id"`
	RefScope       string      `json:"ref_scope"`
	RunnerPool     string      `json:"runner_pool"`
	PrimaryKey     string      `json:"primary_key"`
	Version        string      `json:"version"`
	ArchiveFormat  string      `json:"archive_format"`
	Status         CacheStatus `json:"status"`
	UploadID       string      `json:"upload_id,omitempty"`
	S3Key          string      `json:"s3_key,omitempty"`
	ArchiveSHA256  string      `json:"archive_sha256"`
	TotalBytes     int64       `json:"total_bytes"`
	LastAccessedAt time.Time   `json:"last_accessed_at"`
	CommittedAt    *time.Time  `json:"committed_at,omitempty"`
	CreatedAt      time.Time   `json:"created_at"`
}

// CheckVerdict records a partitioned check conclusion with trusted workflow provenance
// used for check_binding_digest tree_oid reuse and Gate evaluation (ADR-0002 / ADR-0007).
type CheckVerdict struct {
	ID                 string             `json:"id"`
	TenantID           string             `json:"tenant_id"`
	RepoID             string             `json:"repo_id"`
	RunID              string             `json:"run_id"`
	BatchRunID         string             `json:"batch_run_id,omitempty"`
	QueueEntryID       string             `json:"queue_entry_id,omitempty"`
	CommitOID          string             `json:"commit_oid"`
	TreeOID            string             `json:"tree_oid"`
	CheckName          string             `json:"check_name"`
	AppID              string             `json:"app_id"`
	RunnerPool         string             `json:"runner_pool"`
	RunnerPoolClass    RunnerPoolClass    `json:"runner_pool_class"`
	WorkflowPath       string             `json:"workflow_path"`
	WorkflowSource     WorkflowSourceKind `json:"workflow_source"`
	WorkflowSourceOID  string             `json:"workflow_source_oid"`
	TriggerEvent       string             `json:"trigger_event,omitempty"`
	CheckBindingDigest string             `json:"check_binding_digest"`
	PolicyVersion      string             `json:"policy_version"`
	Conclusion         Conclusion         `json:"conclusion"`
	ReusedFromTreeOID  bool               `json:"reused_from_tree_oid"`
	CreatedAt          time.Time          `json:"created_at"`
}

// TreeOIDReuseKey partitions tree_oid verdict reuse (ADR-0002 invariant 3 / ADR-0007 §7.3).
// When CheckBindingDigest is populated, matching binds on (check_binding_digest, workflow_source_oid)
// rather than global policy_version so unrelated ruleset edits do not invalidate reusable verdicts.
type TreeOIDReuseKey struct {
	TenantID           string `json:"tenant_id"`
	RepoID             string `json:"repo_id"`
	TreeOID            string `json:"tree_oid"`
	CheckName          string `json:"check_name"`
	AppID              string `json:"app_id"`
	RunnerPool         string `json:"runner_pool"`
	CheckBindingDigest string `json:"check_binding_digest,omitempty"`
	WorkflowSourceOID  string `json:"workflow_source_oid,omitempty"`
	PolicyVersion      string `json:"policy_version,omitempty"`
}

// TenantPlacementPolicy governs regional runner placement and endpoint override rules (ADR-0005).
type TenantPlacementPolicy struct {
	HomeRegion              string   `json:"home_region"`
	HomeRegionOnly          bool     `json:"home_region_only"`
	AllowCacheURLOverride   bool     `json:"allow_cache_url_override"`
	AllowRuntimeURLOverride bool     `json:"allow_runtime_url_override"`
	AllowedRegions          []string `json:"allowed_regions,omitempty"`
}

// PlacementDecision is the resolved region and override permission for a scheduled job.
type PlacementDecision struct {
	Region                  string `json:"region"`
	EndpointOverrideAllowed bool   `json:"endpoint_override_allowed"`
}
