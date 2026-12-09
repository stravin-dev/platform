package run

import (
	"context"
	"time"
)

// ListRunsFilter filters workflow runs for a tenant/repo.
type ListRunsFilter struct {
	RepoID string
	Status RunStatus
	Limit  int
	Offset int
}

// Store defines the Geo-Ready persistence contract for stravin-run.
// Every method enforces leading tenant_id isolation.
type Store interface {
	// Workflow runs
	CreateRun(ctx context.Context, run WorkflowRun) (WorkflowRun, error)
	GetRun(ctx context.Context, tenantID, runID string) (WorkflowRun, error)
	ListRuns(ctx context.Context, tenantID string, filter ListRunsFilter) ([]WorkflowRun, error)
	UpdateRunStatus(ctx context.Context, tenantID, runID string, status RunStatus, conclusion Conclusion, temporalWorkflowID, temporalRunID string) (WorkflowRun, error)

	// Workflow jobs
	CreateJobs(ctx context.Context, jobs []WorkflowJob) error
	GetJob(ctx context.Context, tenantID, jobID string) (WorkflowJob, error)
	ListJobsByRun(ctx context.Context, tenantID, runID string) ([]WorkflowJob, error)
	UpdateJob(ctx context.Context, job WorkflowJob) error
	SetJobLogObjectKey(ctx context.Context, tenantID, jobID, objectKey string) error
	FindQueuedJobForPool(ctx context.Context, tenantID, runnerPool string, labels []string) (WorkflowJob, error)

	// Runner leases (6-tuple bound)
	CreateLease(ctx context.Context, lease RunnerLease) error
	GetLease(ctx context.Context, tenantID, leaseID string) (RunnerLease, error)
	UpdateLease(ctx context.Context, lease RunnerLease) error
	ListActiveLeasesByRun(ctx context.Context, tenantID, runID string) ([]RunnerLease, error)

	// Verdicts, commit check queries & partitioned tree_oid reuse
	RecordVerdict(ctx context.Context, verdict CheckVerdict) error
	FindReusableVerdict(ctx context.Context, key TreeOIDReuseKey) (CheckVerdict, bool, error)
	ListVerdictsByRun(ctx context.Context, tenantID, runID string) ([]CheckVerdict, error)
	ListCommitChecks(ctx context.Context, tenantID, repoID, commitOID string) (CommitChecksResult, error)
	BumpCommitChecksStateRev(ctx context.Context, tenantID, repoID, commitOID string) (int64, error)

	// Artifacts
	CreateArtifact(ctx context.Context, art Artifact, overwrite bool) error
	GetArtifact(ctx context.Context, tenantID, artifactID string) (Artifact, error)
	FinalizeArtifact(ctx context.Context, tenantID, artifactID, uploadID, archiveSHA256 string, totalBytes, uncompressedBytes int64, fileCount int, manifest []ArtifactManifestEntry) (Artifact, error)
	ListArtifacts(ctx context.Context, tenantID, runID, nameFilter string) ([]Artifact, error)

	// Cache entries (branch/scope isolated + LRU quota)
	LookupCacheExact(ctx context.Context, tenantID, repoID, refScope, version, primaryKey string) (CacheEntry, bool, error)
	LookupCachePrefix(ctx context.Context, tenantID, repoID, refScope, version, keyPrefix string) (CacheEntry, bool, error)
	TouchCacheAccessed(ctx context.Context, tenantID, cacheID string, at time.Time) error
	ReserveCache(ctx context.Context, entry CacheEntry) error
	GetCacheEntry(ctx context.Context, tenantID, cacheID string) (CacheEntry, error)
	CommitCache(ctx context.Context, tenantID, cacheID, uploadID, archiveSHA256 string, totalBytes int64) (CacheEntry, error)
	EvictCacheLRU(ctx context.Context, tenantID, repoID string, quotaBytes int64) ([]CacheEntry, error)

	// Content-addressed (CAS) build cache (branch/scope isolated + batched lookup + async LRU)
	FindPresentCASBlobs(ctx context.Context, tenantID, repoID string, refScopes, digests []string) ([]CASBlob, error)
	LookupCASBlob(ctx context.Context, tenantID, repoID string, refScopes []string, digest string, excludeUntrusted bool) (CASBlob, bool, error)
	TouchCASBlobAccessed(ctx context.Context, tenantID, blobID string, at time.Time) error
	ReserveCASBlob(ctx context.Context, blob CASBlob) (CASBlob, bool, error)
	CommitCASBlob(ctx context.Context, tenantID, repoID, refScope, digest string, sizeBytes int64) (CASBlob, error)
	EvictCASBlobsLRU(ctx context.Context, tenantID, repoID string, quotaBytes int64) ([]CASBlob, error)

	// Content-addressed action-result cache
	LookupCASActionResult(ctx context.Context, tenantID, repoID string, refScopes []string, actionDigest string, excludeUntrusted bool) (CASActionResult, bool, error)
	TouchCASActionAccessed(ctx context.Context, tenantID, actionID string, at time.Time) error
	PutCASActionResult(ctx context.Context, result CASActionResult) (CASActionResult, error)

	// Encrypted organization & repository workflow secrets
	UpsertSecret(ctx context.Context, secret StoredSecret) (SecretMetadata, error)
	ListSecrets(ctx context.Context, tenantID string, scope SecretScope, scopeID string) ([]SecretMetadata, error)
	GetSecret(ctx context.Context, tenantID string, scope SecretScope, scopeID, name string) (StoredSecret, error)
	DeleteSecret(ctx context.Context, tenantID string, scope SecretScope, scopeID, name string) error
}
