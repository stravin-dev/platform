package gate

import "context"

// Store defines tenant-scoped persistence for stravin-gate entities.
// Every method requires tenantID as its first data key for Geo-Ready Postgres isolation.
type Store interface {
	// Branch policies
	UpsertBranchPolicy(ctx context.Context, policy *BranchPolicy) error
	GetBranchPolicy(ctx context.Context, tenantID, repoID, branchPattern string) (*BranchPolicy, error)
	ListBranchPolicies(ctx context.Context, tenantID, repoID string) ([]*BranchPolicy, error)

	// Merge queue entries
	CreateQueueEntry(ctx context.Context, entry *MergeQueueEntry) error
	UpdateQueueEntry(ctx context.Context, entry *MergeQueueEntry) error
	GetQueueEntry(ctx context.Context, tenantID, entryID string) (*MergeQueueEntry, error)
	ListActiveQueueEntries(ctx context.Context, tenantID, repoID, targetBranch string) ([]*MergeQueueEntry, error)

	// Speculative batches
	CreateSpeculativeBatch(ctx context.Context, batch *SpeculativeBatch) error
	UpdateSpeculativeBatch(ctx context.Context, batch *SpeculativeBatch) error
	GetSpeculativeBatch(ctx context.Context, tenantID, batchID string) (*SpeculativeBatch, error)
	ListActiveBatches(ctx context.Context, tenantID, repoID, targetBranch string) ([]*SpeculativeBatch, error)

	// Verdicts & partitioned tree_oid verdict cache
	UpsertGateVerdict(ctx context.Context, verdict *GateVerdict) error
	ListVerdictsForEntry(ctx context.Context, tenantID, entryID string) ([]*GateVerdict, error)
	ListVerdictsForBatch(ctx context.Context, tenantID, batchRunID string) ([]*GateVerdict, error)
	FindReusableTreeOIDVerdict(ctx context.Context, key TreeOIDCacheKey) (*GateVerdict, error)
}
