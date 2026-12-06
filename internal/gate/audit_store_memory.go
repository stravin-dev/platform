package gate

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

var _ AuditStore = (*MemoryStore)(nil)

func retentionPolicyKey(tenantID string, scopeType RulesetScopeType, scopeID string) string {
	return tenantID + "\x00" + string(scopeType) + "\x00" + scopeID
}

func cloneAuditChainHead(h *AuditChainHead) *AuditChainHead {
	if h == nil {
		return nil
	}
	cp := *h
	if h.LeaseExpiresAt != nil {
		t := *h.LeaseExpiresAt
		cp.LeaseExpiresAt = &t
	}
	if h.LastVerifiedAt != nil {
		t := *h.LastVerifiedAt
		cp.LastVerifiedAt = &t
	}
	return &cp
}

func cloneRuleEvaluation(r *RuleEvaluationRecord) *RuleEvaluationRecord {
	if r == nil {
		return nil
	}
	cp := *r
	if r.RulesetResultsJSON != nil {
		cp.RulesetResultsJSON = append([]byte(nil), r.RulesetResultsJSON...)
	}
	if r.TombstonedAt != nil {
		t := *r.TombstonedAt
		cp.TombstonedAt = &t
	}
	return &cp
}

func cloneRulesetAuditLog(r *RulesetAuditLogRecord) *RulesetAuditLogRecord {
	if r == nil {
		return nil
	}
	cp := *r
	if r.BeforeJSON != nil {
		cp.BeforeJSON = append([]byte(nil), r.BeforeJSON...)
	}
	if r.AfterJSON != nil {
		cp.AfterJSON = append([]byte(nil), r.AfterJSON...)
	}
	if r.TombstonedAt != nil {
		t := *r.TombstonedAt
		cp.TombstonedAt = &t
	}
	return &cp
}

func cloneAuditRetentionPolicy(p *AuditRetentionPolicy) *AuditRetentionPolicy {
	if p == nil {
		return nil
	}
	cp := *p
	if p.LegalHoldAt != nil {
		t := *p.LegalHoldAt
		cp.LegalHoldAt = &t
	}
	if p.TombstonedAt != nil {
		t := *p.TombstonedAt
		cp.TombstonedAt = &t
	}
	return &cp
}

func (s *MemoryStore) AcquireAuditChainLease(_ context.Context, req AcquireChainLeaseRequest) (*AuditChainHead, error) {
	if strings.TrimSpace(req.Chain.TenantID) == "" || strings.TrimSpace(req.Chain.ScopeID) == "" || strings.TrimSpace(req.LeaseOwner) == "" {
		return nil, fmt.Errorf("%w: tenant_id, scope_id, and lease_owner are required", ErrInvalidArgument)
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ttl := req.LeaseTTL
	if ttl <= 0 {
		ttl = 10 * time.Second
	}
	expiresAt := now.Add(ttl)
	chainID := req.Chain.ChainID()
	key := entityKey(req.Chain.TenantID, chainID)

	s.auditMu.Lock()
	defer s.auditMu.Unlock()

	head, ok := s.auditChainHeads[key]
	if !ok {
		head = &AuditChainHead{
			TenantID:       req.Chain.TenantID,
			ID:             chainID,
			TableName:      req.Chain.TableName,
			ScopeType:      req.Chain.ScopeType,
			ScopeID:        req.Chain.ScopeID,
			ChainPartition: req.Chain.ChainPartition,
			HashAlg:        AuditHashAlgSHA256,
			HeadSeq:        0,
			HeadHash:       ComputeGenesisHash(req.Chain.TenantID, chainID),
			LeaseOwner:     req.LeaseOwner,
			LeaseToken:     1,
			LeaseExpiresAt: &expiresAt,
			UpdatedAt:      now,
		}
		s.auditChainHeads[key] = head
		return cloneAuditChainHead(head), nil
	}

	// Allow renewal by same owner or takeover if previous lease expired.
	if head.LeaseOwner != req.LeaseOwner && head.LeaseExpiresAt != nil && head.LeaseExpiresAt.After(now) {
		return nil, fmt.Errorf("%w: chain %s leased by %s until %s", ErrAuditLeaseConflict, chainID, head.LeaseOwner, head.LeaseExpiresAt.Format(time.RFC3339))
	}
	if head.LeaseOwner != req.LeaseOwner || head.LeaseToken == 0 {
		head.LeaseToken++
	}
	head.LeaseOwner = req.LeaseOwner
	head.LeaseExpiresAt = &expiresAt
	head.UpdatedAt = now
	return cloneAuditChainHead(head), nil
}

func (s *MemoryStore) CommitRuleEvaluationBatch(
	_ context.Context,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RuleEvaluationRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error),
) (*AuditBatchCommitResult, error) {
	chainID := chain.ChainID()
	key := entityKey(chain.TenantID, chainID)

	s.auditMu.Lock()
	defer s.auditMu.Unlock()

	head, ok := s.auditChainHeads[key]
	if !ok {
		return nil, fmt.Errorf("%w: chain head %s not initialized", ErrAuditLeaseConflict, chainID)
	}
	if head.LeaseOwner != leaseOwner || head.LeaseToken != leaseToken {
		return nil, fmt.Errorf("%w: lease mismatch for chain %s", ErrAuditLeaseConflict, chainID)
	}

	// Pre-hash deduplication against already-committed decision_ids AND within-batch duplicates.
	seenBatch := make(map[string]struct{}, len(candidates))
	newCandidates := make([]*RuleEvaluationRecord, 0, len(candidates))
	deduped := 0
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if c.DecisionID != "" {
			if _, dup := seenBatch[c.DecisionID]; dup {
				deduped++
				continue
			}
			if _, exists := s.evalDecisionIDs[entityKey(chain.TenantID, c.DecisionID)]; exists {
				deduped++
				continue
			}
			seenBatch[c.DecisionID] = struct{}{}
		}
		newCandidates = append(newCandidates, c)
	}

	if len(newCandidates) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	linked, err := linkFn(cloneAuditChainHead(head), newCandidates)
	if err != nil {
		return nil, err
	}
	if len(linked) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	for _, row := range linked {
		s.ruleEvaluations[key] = append(s.ruleEvaluations[key], cloneRuleEvaluation(row))
		if row.DecisionID != "" {
			s.evalDecisionIDs[entityKey(chain.TenantID, row.DecisionID)] = struct{}{}
		}
	}
	last := linked[len(linked)-1]
	head.HeadSeq = last.ChainSeq
	head.HeadHash = last.EventHash
	head.UpdatedAt = time.Now().UTC()

	return &AuditBatchCommitResult{
		Inserted:    len(linked),
		Deduped:     deduped,
		NewHeadSeq:  head.HeadSeq,
		NewHeadHash: head.HeadHash,
	}, nil
}

func (s *MemoryStore) CommitRulesetAuditLogBatch(
	_ context.Context,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RulesetAuditLogRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RulesetAuditLogRecord) ([]*RulesetAuditLogRecord, error),
) (*AuditBatchCommitResult, error) {
	chainID := chain.ChainID()
	key := entityKey(chain.TenantID, chainID)

	s.auditMu.Lock()
	defer s.auditMu.Unlock()

	head, ok := s.auditChainHeads[key]
	if !ok {
		return nil, fmt.Errorf("%w: chain head %s not initialized", ErrAuditLeaseConflict, chainID)
	}
	if head.LeaseOwner != leaseOwner || head.LeaseToken != leaseToken {
		return nil, fmt.Errorf("%w: lease mismatch for chain %s", ErrAuditLeaseConflict, chainID)
	}

	seenBatch := make(map[string]struct{}, len(candidates))
	newCandidates := make([]*RulesetAuditLogRecord, 0, len(candidates))
	deduped := 0
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if c.DedupID != "" {
			if _, dup := seenBatch[c.DedupID]; dup {
				deduped++
				continue
			}
			if _, exists := s.configDedupIDs[entityKey(chain.TenantID, c.DedupID)]; exists {
				deduped++
				continue
			}
			seenBatch[c.DedupID] = struct{}{}
		}
		newCandidates = append(newCandidates, c)
	}

	if len(newCandidates) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	linked, err := linkFn(cloneAuditChainHead(head), newCandidates)
	if err != nil {
		return nil, err
	}
	if len(linked) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	for _, row := range linked {
		s.rulesetAuditLogs[key] = append(s.rulesetAuditLogs[key], cloneRulesetAuditLog(row))
		if row.DedupID != "" {
			s.configDedupIDs[entityKey(chain.TenantID, row.DedupID)] = struct{}{}
		}
	}
	last := linked[len(linked)-1]
	head.HeadSeq = last.ChainSeq
	head.HeadHash = last.EventHash
	head.UpdatedAt = time.Now().UTC()

	return &AuditBatchCommitResult{
		Inserted:    len(linked),
		Deduped:     deduped,
		NewHeadSeq:  head.HeadSeq,
		NewHeadHash: head.HeadHash,
	}, nil
}

func (s *MemoryStore) GetAuditChainHead(_ context.Context, tenantID, chainID string) (*AuditChainHead, error) {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	head, ok := s.auditChainHeads[entityKey(tenantID, chainID)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneAuditChainHead(head), nil
}

func (s *MemoryStore) ListAuditTenants(_ context.Context) ([]string, error) {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, h := range s.auditChainHeads {
		if h.TenantID == "" {
			continue
		}
		if _, ok := seen[h.TenantID]; ok {
			continue
		}
		seen[h.TenantID] = struct{}{}
		out = append(out, h.TenantID)
	}
	sort.Strings(out)
	return out, nil
}

func (s *MemoryStore) ListAuditChainHeads(_ context.Context, tenantID string, tableName AuditTableName, scopeID string) ([]*AuditChainHead, error) {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	var out []*AuditChainHead
	for _, h := range s.auditChainHeads {
		if h.TenantID != tenantID {
			continue
		}
		if tableName != "" && h.TableName != tableName {
			continue
		}
		if scopeID != "" && h.ScopeID != scopeID {
			continue
		}
		out = append(out, cloneAuditChainHead(h))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *MemoryStore) ListRuleEvaluationsByChain(_ context.Context, tenantID, repoID string, chainPartition int16, afterSeq int64, limit int) ([]*RuleEvaluationRecord, error) {
	return s.ListRuleEvaluationsInRange(context.Background(), tenantID, repoID, chainPartition, afterSeq, 0, limit)
}

func (s *MemoryStore) ListRuleEvaluationsInRange(_ context.Context, tenantID, repoID string, chainPartition int16, afterSeq, upToSeq int64, limit int) ([]*RuleEvaluationRecord, error) {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	rows := s.ruleEvaluations[entityKey(tenantID, EvalChainID(repoID, chainPartition))]
	var out []*RuleEvaluationRecord
	for _, r := range rows {
		if r.ChainSeq <= afterSeq {
			continue
		}
		if upToSeq > 0 && r.ChainSeq > upToSeq {
			break
		}
		out = append(out, cloneRuleEvaluation(r))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *MemoryStore) ListRulesetAuditLogByScope(_ context.Context, tenantID string, scopeType RulesetScopeType, scopeID string, afterSeq int64, limit int) ([]*RulesetAuditLogRecord, error) {
	return s.ListRulesetAuditLogInRange(context.Background(), tenantID, scopeType, scopeID, afterSeq, 0, limit)
}

func (s *MemoryStore) ListRulesetAuditLogInRange(_ context.Context, tenantID string, scopeType RulesetScopeType, scopeID string, afterSeq, upToSeq int64, limit int) ([]*RulesetAuditLogRecord, error) {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	rows := s.rulesetAuditLogs[entityKey(tenantID, ConfigChainID(scopeType, scopeID))]
	var out []*RulesetAuditLogRecord
	for _, r := range rows {
		if r.ChainSeq <= afterSeq {
			continue
		}
		if upToSeq > 0 && r.ChainSeq > upToSeq {
			break
		}
		out = append(out, cloneRulesetAuditLog(r))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *MemoryStore) UpdateAuditChainHeadsVerification(_ context.Context, tenantID string, updates []AuditChainVerificationUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	for _, u := range updates {
		head, ok := s.auditChainHeads[entityKey(tenantID, u.ChainID)]
		if !ok {
			continue
		}
		if u.LastVerifiedSeq < head.LastVerifiedSeq {
			continue
		}
		verifiedAt := u.LastVerifiedAt.UTC()
		if verifiedAt.IsZero() {
			verifiedAt = time.Now().UTC()
		}
		head.LastVerifiedSeq = u.LastVerifiedSeq
		head.LastVerifiedHash = u.LastVerifiedHash
		head.LastVerifiedAt = &verifiedAt
		head.LastCheckpointID = u.LastCheckpointID
		head.UpdatedAt = verifiedAt
	}
	return nil
}

func (s *MemoryStore) UpsertAuditRetentionPolicy(_ context.Context, policy *AuditRetentionPolicy) error {
	if policy == nil || policy.TenantID == "" || policy.ScopeID == "" {
		return fmt.Errorf("%w: tenant_id and scope_id are required", ErrInvalidArgument)
	}
	cp := cloneAuditRetentionPolicy(policy)
	if cp.RetentionYears == 0 {
		cp.RetentionYears = DefaultAuditRetentionYears
	}
	if cp.RetentionYears < MinAuditRetentionYears || cp.RetentionYears > MaxAuditRetentionYears {
		return fmt.Errorf("%w: retention_years must be between %d and %d", ErrInvalidArgument, MinAuditRetentionYears, MaxAuditRetentionYears)
	}
	if cp.ID == "" {
		cp.ID = fmt.Sprintf("%s:%s", cp.ScopeType, cp.ScopeID)
	}
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	s.auditRetention[retentionPolicyKey(cp.TenantID, cp.ScopeType, cp.ScopeID)] = cp
	return nil
}

func (s *MemoryStore) GetAuditRetentionPolicy(_ context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) (*AuditRetentionPolicy, error) {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	p, ok := s.auditRetention[retentionPolicyKey(tenantID, scopeType, scopeID)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneAuditRetentionPolicy(p), nil
}

func (s *MemoryStore) ListUnchainedLandedDecisions(_ context.Context, tenantID string, limit int) ([]*MergeDecision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*MergeDecision
	for _, d := range s.mergeDecisions {
		if d.TenantID != tenantID || d.Status != MergeDecisionLanded {
			continue
		}
		if _, chained := s.mergeDecisionAuditChained[entityKey(tenantID, d.ID)]; chained {
			continue
		}
		cp := *d
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *MemoryStore) MarkMergeDecisionsAuditChained(_ context.Context, tenantID string, decisionIDs []string, chainedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range decisionIDs {
		if id == "" {
			continue
		}
		s.mergeDecisionAuditChained[entityKey(tenantID, id)] = chainedAt.UTC()
	}
	return nil
}
