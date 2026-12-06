package gate

import (
	"context"
	"encoding/json"
	"sort"

	"stravin.dev/platform/pkg/tenant"
)

func cloneRuleset(rs *Ruleset) *Ruleset {
	if rs == nil {
		return nil
	}
	cp := *rs
	if rs.RepoSelector.RepoIDs != nil {
		cp.RepoSelector.RepoIDs = append([]string(nil), rs.RepoSelector.RepoIDs...)
	}
	if rs.RepoSelector.ExcludedRepoIDs != nil {
		cp.RepoSelector.ExcludedRepoIDs = append([]string(nil), rs.RepoSelector.ExcludedRepoIDs...)
	}
	if rs.RepoSelector.IncludePaths != nil {
		cp.RepoSelector.IncludePaths = append([]string(nil), rs.RepoSelector.IncludePaths...)
	}
	if rs.RepoSelector.ExcludePaths != nil {
		cp.RepoSelector.ExcludePaths = append([]string(nil), rs.RepoSelector.ExcludePaths...)
	}
	if rs.RepoSelector.Properties != nil {
		cp.RepoSelector.Properties = make([]PropertyFilter, len(rs.RepoSelector.Properties))
		for i, p := range rs.RepoSelector.Properties {
			cp.RepoSelector.Properties[i] = PropertyFilter{
				Name:   p.Name,
				Values: append([]string(nil), p.Values...),
				Negate: p.Negate,
			}
		}
	}
	if rs.RefSelector.Include != nil {
		cp.RefSelector.Include = append([]string(nil), rs.RefSelector.Include...)
	}
	if rs.RefSelector.Exclude != nil {
		cp.RefSelector.Exclude = append([]string(nil), rs.RefSelector.Exclude...)
	}
	if rs.DefaultBypassActors != nil {
		cp.DefaultBypassActors = cloneBypassActors(rs.DefaultBypassActors)
	}
	if rs.RequireBypassReason != nil {
		v := *rs.RequireBypassReason
		cp.RequireBypassReason = &v
	}
	if rs.Rules != nil {
		cp.Rules = make([]RulesetRule, len(rs.Rules))
		for i, r := range rs.Rules {
			rc := r
			if r.Params != nil {
				rc.Params = append(json.RawMessage(nil), r.Params...)
			}
			if r.BypassActors != nil {
				rc.BypassActors = cloneBypassActors(r.BypassActors)
			}
			if r.BypassDisallowedForAuthor != nil {
				v := *r.BypassDisallowedForAuthor
				rc.BypassDisallowedForAuthor = &v
			}
			cp.Rules[i] = rc
		}
	} else {
		cp.Rules = []RulesetRule{}
	}
	return &cp
}

func (s *MemoryStore) CreateRuleset(_ context.Context, rs *Ruleset) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.rulesets {
		if tenant.Match(rs.TenantID, existing.TenantID) &&
			existing.ScopeType == rs.ScopeType &&
			existing.ScopeID == rs.ScopeID &&
			existing.Name == rs.Name {
			return ErrDuplicateRulesetName
		}
	}
	s.rulesets[entityKey(rs.TenantID, rs.ID)] = cloneRuleset(rs)
	return nil
}

func (s *MemoryStore) UpdateRuleset(_ context.Context, rs *Ruleset, expectedVersion int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := entityKey(rs.TenantID, rs.ID)
	existing, ok := s.rulesets[key]
	if !ok {
		return ErrNotFound
	}
	if existing.ScopeType != rs.ScopeType || existing.ScopeID != rs.ScopeID {
		return ErrNotFound
	}
	if existing.PolicyVersion != expectedVersion {
		return ErrPreconditionFailed
	}
	for _, other := range s.rulesets {
		if other.ID == rs.ID {
			continue
		}
		if tenant.Match(rs.TenantID, other.TenantID) &&
			other.ScopeType == rs.ScopeType &&
			other.ScopeID == rs.ScopeID &&
			other.Name == rs.Name {
			return ErrDuplicateRulesetName
		}
	}
	rs.PolicyVersion = existing.PolicyVersion + 1
	s.rulesets[key] = cloneRuleset(rs)
	return nil
}

func (s *MemoryStore) DeleteRuleset(_ context.Context, tenantID string, scopeType RulesetScopeType, scopeID, rulesetID string, expectedVersion int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := entityKey(tenantID, rulesetID)
	existing, ok := s.rulesets[key]
	if !ok || existing.ScopeType != scopeType || existing.ScopeID != scopeID {
		return ErrNotFound
	}
	if existing.PolicyVersion != expectedVersion {
		return ErrPreconditionFailed
	}
	delete(s.rulesets, key)
	// Cascade delete materialized matches referencing this ruleset (mirrors ON DELETE CASCADE).
	for repoKey, list := range s.matchedRulesets {
		filtered := list[:0]
		changed := false
		for _, m := range list {
			if tenant.Match(tenantID, m.TenantID) && m.RulesetID == rulesetID {
				changed = true
				continue
			}
			filtered = append(filtered, m)
		}
		if changed {
			if len(filtered) == 0 {
				delete(s.matchedRulesets, repoKey)
			} else {
				ver := ComputeRulesetSetVersion(filtered)
				for i := range filtered {
					filtered[i].RulesetSetVersion = ver
				}
				s.matchedRulesets[repoKey] = append([]RepoMatchedRuleset(nil), filtered...)
			}
		}
	}
	return nil
}

func (s *MemoryStore) GetRuleset(_ context.Context, tenantID, rulesetID string) (*Ruleset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rs, ok := s.rulesets[entityKey(tenantID, rulesetID)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneRuleset(rs), nil
}

func (s *MemoryStore) GetRulesetsByIDs(_ context.Context, tenantID string, rulesetIDs []string) ([]*Ruleset, error) {
	ids := dedupeTrimStrings(rulesetIDs)
	if len(ids) == 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Ruleset, 0, len(ids))
	for _, id := range ids {
		if rs, ok := s.rulesets[entityKey(tenantID, id)]; ok {
			out = append(out, cloneRuleset(rs))
		}
	}
	sortRulesetsDeterministic(out)
	return out, nil
}

func (s *MemoryStore) GetRulesetBySourceBranchPolicy(_ context.Context, tenantID, branchPolicyID string) (*Ruleset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rs := range s.rulesets {
		if tenant.Match(tenantID, rs.TenantID) && rs.SourceBranchPolicyID == branchPolicyID && branchPolicyID != "" {
			return cloneRuleset(rs), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) ListRulesetsByScope(_ context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) ([]*Ruleset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Ruleset
	for _, rs := range s.rulesets {
		if tenant.Match(tenantID, rs.TenantID) && rs.ScopeType == scopeType && rs.ScopeID == scopeID {
			out = append(out, cloneRuleset(rs))
		}
	}
	sortRulesetsDeterministic(out)
	return out, nil
}

func (s *MemoryStore) ListRulesetsByScopes(_ context.Context, tenantID string, scopes []RulesetScopeRef) ([]*Ruleset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(scopes) == 0 {
		return nil, nil
	}
	wanted := make(map[RulesetScopeRef]struct{}, len(scopes))
	for _, sc := range scopes {
		wanted[sc] = struct{}{}
	}
	var out []*Ruleset
	for _, rs := range s.rulesets {
		if !tenant.Match(tenantID, rs.TenantID) {
			continue
		}
		if _, ok := wanted[RulesetScopeRef{ScopeType: rs.ScopeType, ScopeID: rs.ScopeID}]; ok {
			out = append(out, cloneRuleset(rs))
		}
	}
	sortRulesetsDeterministic(out)
	return out, nil
}

func sortRulesetsDeterministic(list []*Ruleset) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].ScopeType != list[j].ScopeType {
			return list[i].ScopeType < list[j].ScopeType
		}
		if list[i].ScopeID != list[j].ScopeID {
			return list[i].ScopeID < list[j].ScopeID
		}
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ID < list[j].ID
	})
}

func (s *MemoryStore) ReplaceRepoMatchedRulesets(ctx context.Context, tenantID, repoID string, matches []RepoMatchedRuleset) error {
	return s.ReplaceReposMatchedRulesets(ctx, tenantID, map[string][]RepoMatchedRuleset{repoID: matches})
}

func (s *MemoryStore) ReplaceReposMatchedRulesets(_ context.Context, tenantID string, matchesByRepo map[string][]RepoMatchedRuleset) error {
	if len(matchesByRepo) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for repoID, matches := range matchesByRepo {
		key := entityKey(tenantID, repoID)
		if len(matches) == 0 {
			delete(s.matchedRulesets, key)
			continue
		}
		cp := append([]RepoMatchedRuleset(nil), matches...)
		sort.Slice(cp, func(i, j int) bool {
			if cp[i].ScopeDepth != cp[j].ScopeDepth {
				return cp[i].ScopeDepth < cp[j].ScopeDepth
			}
			return cp[i].RulesetID < cp[j].RulesetID
		})
		s.matchedRulesets[key] = cp
	}
	return nil
}

func (s *MemoryStore) ListRepoMatchedRulesets(_ context.Context, tenantID, repoID string) ([]RepoMatchedRuleset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.matchedRulesets[entityKey(tenantID, repoID)]
	if len(list) == 0 {
		return nil, nil
	}
	return append([]RepoMatchedRuleset(nil), list...), nil
}

func (s *MemoryStore) ListReposMatchedByRuleset(_ context.Context, tenantID, rulesetID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := make(map[string]struct{})
	var out []string
	for _, list := range s.matchedRulesets {
		for _, m := range list {
			if tenant.Match(tenantID, m.TenantID) && m.RulesetID == rulesetID {
				if _, dup := seen[m.RepoID]; !dup {
					seen[m.RepoID] = struct{}{}
					out = append(out, m.RepoID)
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func (s *MemoryStore) UpsertMergeDecision(_ context.Context, decision *MergeDecision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *decision
	s.mergeDecisions[entityKey(decision.TenantID, decision.ID)] = &cp
	return nil
}

func (s *MemoryStore) GetMergeDecision(_ context.Context, tenantID, decisionID string) (*MergeDecision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.mergeDecisions[entityKey(tenantID, decisionID)]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *d
	return &cp, nil
}

func (s *MemoryStore) MigrateBranchPolicies(_ context.Context, tenantID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	migrated := 0
	for _, bp := range s.policies {
		if !tenant.Match(tenantID, bp.TenantID) {
			continue
		}
		rs := BranchPolicyToRuleset(bp)
		key := entityKey(rs.TenantID, rs.ID)
		if _, exists := s.rulesets[key]; exists {
			continue
		}
		s.rulesets[key] = cloneRuleset(rs)
		repoKey := entityKey(bp.TenantID, bp.RepoID)
		existing := s.matchedRulesets[repoKey]
		existing = append(existing, RepoMatchedRuleset{
			ID:             "rmr_bp_" + bp.ID,
			TenantID:       bp.TenantID,
			RepoID:         bp.RepoID,
			RulesetID:      rs.ID,
			ScopeType:      rs.ScopeType,
			ScopeID:        rs.ScopeID,
			ScopeDepth:     1000,
			TargetCategory: rs.TargetCategory,
			Enforcement:    rs.Enforcement,
			PolicyVersion:  rs.PolicyVersion,
			UpdatedAt:      rs.UpdatedAt,
		})
		ver := ComputeRulesetSetVersion(existing)
		for i := range existing {
			existing[i].RulesetSetVersion = ver
		}
		s.matchedRulesets[repoKey] = existing
		migrated++
	}
	return migrated, nil
}
