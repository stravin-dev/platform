package gate

import "context"

// Store defines tenant-scoped persistence for stravin-gate entities.
// Every method requires tenantID as its first data key for Geo-Ready Postgres isolation.
type Store interface {
	// Branch policies
	UpsertBranchPolicy(ctx context.Context, policy *BranchPolicy) error
	GetBranchPolicy(ctx context.Context, tenantID, repoID, branchPattern string) (*BranchPolicy, error)
	ListBranchPolicies(ctx context.Context, tenantID, repoID string) ([]*BranchPolicy, error)
	DeleteBranchPolicy(ctx context.Context, tenantID, repoID, branchPattern string) error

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

	// Hierarchical rulesets (ADR-0007 / platform#433)
	CreateRuleset(ctx context.Context, rs *Ruleset) error
	UpdateRuleset(ctx context.Context, rs *Ruleset, expectedVersion int64) error
	DeleteRuleset(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID, rulesetID string, expectedVersion int64) error
	GetRuleset(ctx context.Context, tenantID, rulesetID string) (*Ruleset, error)
	GetRulesetsByIDs(ctx context.Context, tenantID string, rulesetIDs []string) ([]*Ruleset, error)
	GetRulesetBySourceBranchPolicy(ctx context.Context, tenantID, branchPolicyID string) (*Ruleset, error)
	ListRulesetsByScope(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) ([]*Ruleset, error)
	ListRulesetsByScopes(ctx context.Context, tenantID string, scopes []RulesetScopeRef) ([]*Ruleset, error)

	// Materialized repo <-> ruleset matching (gate.repo_matched_rulesets)
	ReplaceRepoMatchedRulesets(ctx context.Context, tenantID, repoID string, matches []RepoMatchedRuleset) error
	ReplaceReposMatchedRulesets(ctx context.Context, tenantID string, matchesByRepo map[string][]RepoMatchedRuleset) error
	ListRepoMatchedRulesets(ctx context.Context, tenantID, repoID string) ([]RepoMatchedRuleset, error)
	ListReposMatchedByRuleset(ctx context.Context, tenantID, rulesetID string) ([]string, error)

	// Operational merge decisions (gate.merge_decisions, non-chained)
	UpsertMergeDecision(ctx context.Context, decision *MergeDecision) error
	GetMergeDecision(ctx context.Context, tenantID, decisionID string) (*MergeDecision, error)

	// Idempotent legacy branch_policies -> repo Branch rulesets migration
	MigrateBranchPolicies(ctx context.Context, tenantID string) (int, error)
}
