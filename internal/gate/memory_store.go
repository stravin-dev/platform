package gate

import (
	"context"
	"sort"
	"sync"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

// MemoryStore is a thread-safe, tenant-isolated in-memory Store for unit tests and local dev.
type MemoryStore struct {
	mu                        sync.RWMutex
	auditMu                   sync.RWMutex                        // isolates immutable audit chains from operational merge_decisions locks
	policies                  map[string]*BranchPolicy            // key: tenant|repo|pattern
	entries                   map[string]*MergeQueueEntry         // key: tenant|entryID
	batches                   map[string]*SpeculativeBatch        // key: tenant|batchID
	verdicts                  map[string]*GateVerdict             // key: tenant|repo|entry|commit|tree|policy|app|check
	rulesets                  map[string]*Ruleset                 // key: tenant|rulesetID
	matchedRulesets           map[string][]RepoMatchedRuleset     // key: tenant|repoID
	mergeDecisions            map[string]*MergeDecision           // key: tenant|decisionID
	mergeDecisionAuditChained map[string]time.Time                // key: tenant|decisionID
	auditChainHeads           map[string]*AuditChainHead          // key: tenant|chainID
	ruleEvaluations           map[string][]*RuleEvaluationRecord  // key: tenant|chainID
	evalDecisionIDs           map[string]struct{}                 // key: tenant|decisionID
	rulesetAuditLogs          map[string][]*RulesetAuditLogRecord // key: tenant|chainID
	configDedupIDs            map[string]struct{}                 // key: tenant|dedupID
	auditRetention            map[string]*AuditRetentionPolicy    // key: tenant|scopeType|scopeID
}

// NewMemoryStore initializes an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		policies:                  make(map[string]*BranchPolicy),
		entries:                   make(map[string]*MergeQueueEntry),
		batches:                   make(map[string]*SpeculativeBatch),
		verdicts:                  make(map[string]*GateVerdict),
		rulesets:                  make(map[string]*Ruleset),
		matchedRulesets:           make(map[string][]RepoMatchedRuleset),
		mergeDecisions:            make(map[string]*MergeDecision),
		mergeDecisionAuditChained: make(map[string]time.Time),
		auditChainHeads:           make(map[string]*AuditChainHead),
		ruleEvaluations:           make(map[string][]*RuleEvaluationRecord),
		evalDecisionIDs:           make(map[string]struct{}),
		rulesetAuditLogs:          make(map[string][]*RulesetAuditLogRecord),
		configDedupIDs:            make(map[string]struct{}),
		auditRetention:            make(map[string]*AuditRetentionPolicy),
	}
}

func policyKey(tenantID, repoID, pattern string) string {
	return tenantID + "\x00" + repoID + "\x00" + pattern
}

func entityKey(tenantID, id string) string {
	return tenantID + "\x00" + id
}

func verdictBindingKey(v *GateVerdict) string {
	return v.TenantID + "\x00" + v.RepoID + "\x00" + v.QueueEntryID + "\x00" +
		v.CommitOID + "\x00" + v.TreeOID + "\x00" + v.PolicyVersion + "\x00" +
		v.AppID + "\x00" + v.CheckName
}

func clonePolicy(p *BranchPolicy) *BranchPolicy {
	if p == nil {
		return nil
	}
	cp := *p
	if p.RequiredChecks != nil {
		cp.RequiredChecks = append([]RequiredCheck(nil), p.RequiredChecks...)
	}
	if p.AllowedAppIDs != nil {
		cp.AllowedAppIDs = append([]string(nil), p.AllowedAppIDs...)
	}
	return &cp
}

func cloneEntry(e *MergeQueueEntry) *MergeQueueEntry {
	if e == nil {
		return nil
	}
	cp := *e
	if e.BypassRuleIDs != nil {
		cp.BypassRuleIDs = append([]string(nil), e.BypassRuleIDs...)
	}
	if e.AcknowledgedRuleIDs != nil {
		cp.AcknowledgedRuleIDs = append([]string(nil), e.AcknowledgedRuleIDs...)
	}
	if e.BypassRulesetVersions != nil {
		cp.BypassRulesetVersions = append([]RulesetVersionSnapshot(nil), e.BypassRulesetVersions...)
	}
	if e.StackItems != nil {
		cp.StackItems = make([]StackItem, len(e.StackItems))
		for i, item := range e.StackItems {
			itemCopy := item
			if item.Eligibility.Approvals != nil {
				itemCopy.Eligibility.Approvals = append([]ApprovalRecord(nil), item.Eligibility.Approvals...)
			}
			if item.Eligibility.ChangesRequestedBy != nil {
				itemCopy.Eligibility.ChangesRequestedBy = append([]string(nil), item.Eligibility.ChangesRequestedBy...)
			}
			cp.StackItems[i] = itemCopy
		}
	}
	return &cp
}

func cloneBatch(b *SpeculativeBatch) *SpeculativeBatch {
	if b == nil {
		return nil
	}
	cp := *b
	if b.QueueEntryIDs != nil {
		cp.QueueEntryIDs = append([]string(nil), b.QueueEntryIDs...)
	}
	if b.ReusedChecks != nil {
		cp.ReusedChecks = append([]string(nil), b.ReusedChecks...)
	}
	if b.ScheduledChecks != nil {
		cp.ScheduledChecks = append([]string(nil), b.ScheduledChecks...)
	}
	return &cp
}

func cloneVerdict(v *GateVerdict) *GateVerdict {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func (s *MemoryStore) UpsertBranchPolicy(_ context.Context, policy *BranchPolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies[policyKey(policy.TenantID, policy.RepoID, policy.BranchPattern)] = clonePolicy(policy)
	return nil
}

func (s *MemoryStore) GetBranchPolicy(_ context.Context, tenantID, repoID, branchPattern string) (*BranchPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.policies[policyKey(tenantID, repoID, branchPattern)]
	if !ok {
		return nil, ErrNotFound
	}
	return clonePolicy(p), nil
}

func (s *MemoryStore) ListBranchPolicies(_ context.Context, tenantID, repoID string) ([]*BranchPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*BranchPolicy
	for _, p := range s.policies {
		if tenant.Match(tenantID, p.TenantID) && (repoID == "" || p.RepoID == repoID) {
			out = append(out, clonePolicy(p))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RepoID != out[j].RepoID {
			return out[i].RepoID < out[j].RepoID
		}
		return out[i].BranchPattern < out[j].BranchPattern
	})
	return out, nil
}

func (s *MemoryStore) DeleteBranchPolicy(_ context.Context, tenantID, repoID, branchPattern string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.policies, policyKey(tenantID, repoID, NormalizeBranchName(branchPattern)))
	return nil
}

func (s *MemoryStore) CreateQueueEntry(_ context.Context, entry *MergeQueueEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[entityKey(entry.TenantID, entry.ID)] = cloneEntry(entry)
	return nil
}

func (s *MemoryStore) UpdateQueueEntry(_ context.Context, entry *MergeQueueEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := entityKey(entry.TenantID, entry.ID)
	if _, ok := s.entries[key]; !ok {
		return ErrNotFound
	}
	s.entries[key] = cloneEntry(entry)
	return nil
}

func (s *MemoryStore) GetQueueEntry(_ context.Context, tenantID, entryID string) (*MergeQueueEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[entityKey(tenantID, entryID)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneEntry(e), nil
}

func (s *MemoryStore) ListActiveQueueEntries(_ context.Context, tenantID, repoID, targetBranch string) ([]*MergeQueueEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*MergeQueueEntry
	for _, e := range s.entries {
		if !tenant.Match(tenantID, e.TenantID) {
			continue
		}
		if e.RepoID != repoID || e.TargetBranch != targetBranch {
			continue
		}
		if e.State == EntryStateQueued || e.State == EntryStateTesting {
			out = append(out, cloneEntry(e))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Position != out[j].Position {
			return out[i].Position < out[j].Position
		}
		return out[i].EnqueuedAt.Before(out[j].EnqueuedAt)
	})
	return out, nil
}

func (s *MemoryStore) CreateSpeculativeBatch(_ context.Context, batch *SpeculativeBatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches[entityKey(batch.TenantID, batch.ID)] = cloneBatch(batch)
	return nil
}

func (s *MemoryStore) UpdateSpeculativeBatch(_ context.Context, batch *SpeculativeBatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := entityKey(batch.TenantID, batch.ID)
	if _, ok := s.batches[key]; !ok {
		return ErrNotFound
	}
	s.batches[key] = cloneBatch(batch)
	return nil
}

func (s *MemoryStore) GetSpeculativeBatch(_ context.Context, tenantID, batchID string) (*SpeculativeBatch, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.batches[entityKey(tenantID, batchID)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneBatch(b), nil
}

func (s *MemoryStore) ListActiveBatches(_ context.Context, tenantID, repoID, targetBranch string) ([]*SpeculativeBatch, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*SpeculativeBatch
	for _, b := range s.batches {
		if !tenant.Match(tenantID, b.TenantID) {
			continue
		}
		if b.RepoID != repoID || b.TargetBranch != targetBranch {
			continue
		}
		if b.State == BatchStateBuilding {
			out = append(out, cloneBatch(b))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (s *MemoryStore) UpsertGateVerdict(_ context.Context, verdict *GateVerdict) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verdicts[verdictBindingKey(verdict)] = cloneVerdict(verdict)
	return nil
}

func (s *MemoryStore) ListVerdictsForEntry(_ context.Context, tenantID, entryID string) ([]*GateVerdict, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*GateVerdict
	for _, v := range s.verdicts {
		if tenant.Match(tenantID, v.TenantID) && v.QueueEntryID == entryID {
			out = append(out, cloneVerdict(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ReceivedAt.Before(out[j].ReceivedAt)
	})
	return out, nil
}

func (s *MemoryStore) ListVerdictsForBatch(_ context.Context, tenantID, batchRunID string) ([]*GateVerdict, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*GateVerdict
	for _, v := range s.verdicts {
		if tenant.Match(tenantID, v.TenantID) && v.BatchRunID == batchRunID {
			out = append(out, cloneVerdict(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ReceivedAt.Before(out[j].ReceivedAt)
	})
	return out, nil
}

func (s *MemoryStore) FindReusableTreeOIDVerdict(_ context.Context, key TreeOIDCacheKey) (*GateVerdict, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best *GateVerdict
	for _, v := range s.verdicts {
		if !tenant.Match(key.TenantID, v.TenantID) {
			continue
		}
		if v.RepoID != key.RepoID ||
			v.TreeOID != key.TreeOID ||
			v.CheckName != key.CheckName ||
			v.AppID != key.AppID ||
			v.RunnerPool != key.RunnerPool ||
			v.PolicyVersion != key.PolicyVersion {
			continue
		}
		if v.Conclusion != VerdictPassed || !IsTrustedRunnerPool(v.RunnerPool) {
			continue
		}
		if best == nil || v.ReceivedAt.After(best.ReceivedAt) {
			best = v
		}
	}
	if best == nil {
		return nil, ErrNotFound
	}
	return cloneVerdict(best), nil
}
