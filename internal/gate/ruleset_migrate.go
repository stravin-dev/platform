package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

// LegacyTagRule represents a legacy repository tag protection rule stored outside stravin-gate
// (for example in repository settings.tag_rules). It accepts both snake_case and camelCase JSON fields.
type LegacyTagRule struct {
	ID                  string `json:"id,omitempty"`
	Pattern             string `json:"pattern"`
	DisallowDeletion    bool   `json:"disallow_deletion"`
	DisallowForceUpdate bool   `json:"disallow_force_update"`
}

// UnmarshalJSON accepts both snake_case (disallow_deletion, disallow_force_update) and
// legacy UI camelCase (disallowDeletion, disallowForceUpdate) keys.
func (r *LegacyTagRule) UnmarshalJSON(data []byte) error {
	type wireTagRule struct {
		ID                       string `json:"id"`
		Pattern                  string `json:"pattern"`
		DisallowDeletion         *bool  `json:"disallow_deletion"`
		DisallowDeletionCamel    *bool  `json:"disallowDeletion"`
		DisallowForceUpdate      *bool  `json:"disallow_force_update"`
		DisallowForceUpdateCamel *bool  `json:"disallowForceUpdate"`
	}
	var w wireTagRule
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	r.ID = strings.TrimSpace(w.ID)
	r.Pattern = strings.TrimSpace(w.Pattern)
	switch {
	case w.DisallowDeletion != nil:
		r.DisallowDeletion = *w.DisallowDeletion
	case w.DisallowDeletionCamel != nil:
		r.DisallowDeletion = *w.DisallowDeletionCamel
	}
	switch {
	case w.DisallowForceUpdate != nil:
		r.DisallowForceUpdate = *w.DisallowForceUpdate
	case w.DisallowForceUpdateCamel != nil:
		r.DisallowForceUpdate = *w.DisallowForceUpdateCamel
	}
	return nil
}

// LegacyTagRuleStore provides optional read/clear access to legacy repository tag rules.
type LegacyTagRuleStore interface {
	ListLegacyTagRules(ctx context.Context, tenantID, repoID string) ([]LegacyTagRule, error)
	ClearLegacyTagRules(ctx context.Context, tenantID, repoID string) error
}

// WithLegacyTagRuleStore wires an optional LegacyTagRuleStore into Service.
func WithLegacyTagRuleStore(store LegacyTagRuleStore) ServiceOption {
	return func(s *Service) { s.legacyTagRules = store }
}

// MemoryLegacyTagRuleStore is a thread-safe in-memory LegacyTagRuleStore for tests and local dev.
type MemoryLegacyTagRuleStore struct {
	mu    sync.RWMutex
	rules map[string][]LegacyTagRule // key: tenant|repo
}

// NewMemoryLegacyTagRuleStore creates an empty MemoryLegacyTagRuleStore.
func NewMemoryLegacyTagRuleStore() *MemoryLegacyTagRuleStore {
	return &MemoryLegacyTagRuleStore{
		rules: make(map[string][]LegacyTagRule),
	}
}

// Seed registers legacy tag rules for (tenantID, repoID).
func (m *MemoryLegacyTagRuleStore) Seed(tenantID, repoID string, rules []LegacyTagRule) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules[entityKey(tenantID, repoID)] = append([]LegacyTagRule(nil), rules...)
}

func (m *MemoryLegacyTagRuleStore) ListLegacyTagRules(_ context.Context, tenantID, repoID string) ([]LegacyTagRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]LegacyTagRule(nil), m.rules[entityKey(tenantID, repoID)]...), nil
}

func (m *MemoryLegacyTagRuleStore) ClearLegacyTagRules(_ context.Context, tenantID, repoID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rules, entityKey(tenantID, repoID))
	return nil
}

// MigrateLegacyRulesetsInput carries optional legacy tag rules for POST /v1/repos/{repo_id}/rulesets/migrate-legacy.
type MigrateLegacyRulesetsInput struct {
	RepoID   string          `json:"-"`
	ActorID  string          `json:"-"`
	TagRules []LegacyTagRule `json:"tag_rules,omitempty"`
}

// MigrateLegacyRulesetsResult summarizes an idempotent legacy branch policy / tag rule migration.
type MigrateLegacyRulesetsResult struct {
	RepoID          string     `json:"repo_id"`
	Created         int        `json:"created"`
	AlreadyMigrated int        `json:"already_migrated"`
	ClearedPolicies int        `json:"cleared_policies"`
	ClearedTagRules int        `json:"cleared_tag_rules"`
	Rulesets        []*Ruleset `json:"rulesets"`
}

// TagRuleToRuleset converts a legacy repository tag rule into an active repo-scoped Tag ruleset
// with a deterministic ID derived from (repoID, normalized ref pattern) for strict idempotency.
func TagRuleToRuleset(tenantID, repoID, actorID string, tr LegacyTagRule, now time.Time) (*Ruleset, error) {
	refPat, err := NormalizeRefPattern(RulesetCategoryTag, tr.Pattern)
	if err != nil {
		return nil, err
	}
	cleanPattern := strings.TrimPrefix(refPat, "refs/tags/")
	digest := sha256.Sum256([]byte(repoID + "\x00" + refPat))
	shortHex := hex.EncodeToString(digest[:6])
	rsID := "rs_tag_" + shortHex

	actor := strings.TrimSpace(actorID)
	if actor == "" {
		actor = "system:migration"
	}

	rules := make([]RulesetRule, 0, 2)
	if tr.DisallowDeletion || !tr.DisallowForceUpdate {
		rules = append(rules, RulesetRule{
			ID:        "rr_tag_" + shortHex + "_deletion",
			TenantID:  tenantID,
			RulesetID: rsID,
			RuleType:  RuleDeletion,
			Params:    json.RawMessage(`{}`),
			CreatedAt: now,
			UpdatedAt: now,
		})
	}
	if tr.DisallowForceUpdate {
		rules = append(rules, RulesetRule{
			ID:        "rr_tag_" + shortHex + "_update",
			TenantID:  tenantID,
			RulesetID: rsID,
			RuleType:  RuleUpdate,
			Params:    json.RawMessage(`{}`),
			CreatedAt: now,
			UpdatedAt: now,
		})
	}

	rs := &Ruleset{
		ID:             rsID,
		TenantID:       tenantID,
		ScopeType:      RulesetScopeRepo,
		ScopeID:        repoID,
		Name:           "Tag rule: " + cleanPattern,
		TargetCategory: RulesetCategoryTag,
		Enforcement:    EnforcementActive,
		PolicyVersion:  1,
		RefSelector:    RefSelector{Include: []string{refPat}},
		Rules:          rules,
		CreatedBy:      actor,
		UpdatedBy:      actor,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := NormalizeAndValidateRuleset(rs); err != nil {
		return nil, err
	}
	return rs, nil
}

// MigrateLegacyRulesets idempotently converts all legacy BranchPolicy and TagRule entries for a
// repository into active repo-scoped Branch and Tag rulesets and clears migrated legacy records.
func (s *Service) MigrateLegacyRulesets(ctx context.Context, in MigrateLegacyRulesetsInput) (*MigrateLegacyRulesetsResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID := strings.TrimSpace(in.RepoID)
	if repoID == "" {
		return nil, fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	actor := strings.TrimSpace(in.ActorID)
	if actor == "" {
		actor = "system:migration"
	}
	now := s.now()

	existingList, err := s.store.ListRulesetsByScope(ctx, tenantID, RulesetScopeRepo, repoID)
	if err != nil {
		return nil, err
	}
	existingByID := make(map[string]*Ruleset, len(existingList))
	existingBySourceBP := make(map[string]*Ruleset, len(existingList))
	existingByName := make(map[string]*Ruleset, len(existingList))
	for _, rs := range existingList {
		existingByID[rs.ID] = rs
		if rs.SourceBranchPolicyID != "" {
			existingBySourceBP[rs.SourceBranchPolicyID] = rs
		}
		existingByName[strings.ToLower(strings.TrimSpace(rs.Name))] = rs
	}

	res := &MigrateLegacyRulesetsResult{
		RepoID:   repoID,
		Rulesets: make([]*Ruleset, 0),
	}
	seenResultIDs := make(map[string]struct{})
	addResult := func(rs *Ruleset) {
		if rs == nil {
			return
		}
		if _, dup := seenResultIDs[rs.ID]; dup {
			return
		}
		seenResultIDs[rs.ID] = struct{}{}
		res.Rulesets = append(res.Rulesets, rs)
	}

	// 1. Migrate legacy BranchPolicy records from gate.Store and clear them after conversion.
	policies, err := s.store.ListBranchPolicies(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}
	for _, bp := range policies {
		candidate := BranchPolicyToRuleset(bp)
		if candidate == nil {
			continue
		}
		existing := existingBySourceBP[bp.ID]
		if existing == nil {
			existing = existingByID[candidate.ID]
		}
		if existing == nil {
			existing = existingByName[strings.ToLower(strings.TrimSpace(candidate.Name))]
		}
		if existing != nil {
			res.AlreadyMigrated++
			addResult(existing)
		} else {
			candidate.CreatedBy = actor
			candidate.UpdatedBy = actor
			if candidate.CreatedAt.IsZero() {
				candidate.CreatedAt = now
			}
			candidate.UpdatedAt = now
			if err := NormalizeAndValidateRuleset(candidate); err != nil {
				return nil, err
			}
			if err := s.store.CreateRuleset(ctx, candidate); err != nil {
				if errors.Is(err, ErrDuplicateRulesetName) {
					if dup := existingByName[strings.ToLower(strings.TrimSpace(candidate.Name))]; dup != nil {
						res.AlreadyMigrated++
						addResult(dup)
					} else {
						return nil, err
					}
				} else {
					return nil, err
				}
			} else {
				existingByID[candidate.ID] = candidate
				if candidate.SourceBranchPolicyID != "" {
					existingBySourceBP[candidate.SourceBranchPolicyID] = candidate
				}
				existingByName[strings.ToLower(strings.TrimSpace(candidate.Name))] = candidate
				res.Created++
				addResult(candidate)
			}
		}
		if err := s.store.DeleteBranchPolicy(ctx, tenantID, repoID, bp.BranchPattern); err != nil {
			return nil, err
		}
		res.ClearedPolicies++
	}

	// 2. Collect legacy TagRule records from optional store + request body, deduped by ref pattern.
	var storeTagRules []LegacyTagRule
	if s.legacyTagRules != nil {
		storeTagRules, err = s.legacyTagRules.ListLegacyTagRules(ctx, tenantID, repoID)
		if err != nil {
			return nil, err
		}
	}
	mergedTagRules := mergeLegacyTagRules(storeTagRules, in.TagRules)
	for _, tr := range mergedTagRules {
		candidate, err := TagRuleToRuleset(tenantID, repoID, actor, tr, now)
		if err != nil {
			return nil, err
		}
		existing := existingByID[candidate.ID]
		if existing == nil {
			existing = existingByName[strings.ToLower(strings.TrimSpace(candidate.Name))]
		}
		if existing != nil {
			res.AlreadyMigrated++
			addResult(existing)
			continue
		}
		if err := s.store.CreateRuleset(ctx, candidate); err != nil {
			if errors.Is(err, ErrDuplicateRulesetName) {
				if dup := existingByName[strings.ToLower(strings.TrimSpace(candidate.Name))]; dup != nil {
					res.AlreadyMigrated++
					addResult(dup)
					continue
				}
			}
			return nil, err
		}
		existingByID[candidate.ID] = candidate
		existingByName[strings.ToLower(strings.TrimSpace(candidate.Name))] = candidate
		res.Created++
		addResult(candidate)
	}
	if s.legacyTagRules != nil && len(storeTagRules) > 0 {
		if err := s.legacyTagRules.ClearLegacyTagRules(ctx, tenantID, repoID); err != nil {
			return nil, err
		}
		res.ClearedTagRules = len(storeTagRules)
	}

	// 3. Report previously migrated legacy rulesets whose legacy source records were already cleared.
	for _, rs := range existingList {
		if !isLegacyMigratedRuleset(rs) {
			continue
		}
		if _, seen := seenResultIDs[rs.ID]; seen {
			continue
		}
		res.AlreadyMigrated++
		addResult(rs)
	}

	// 4. Refresh materialized repo matches and publish if new rulesets were created.
	if res.Created > 0 {
		meta, _ := s.resolveRepoMetadata(ctx, tenantID, repoID)
		if _, err := s.RecomputeRepoMatches(ctx, tenantID, meta); err != nil {
			return nil, err
		}
		if s.policyPublisher != nil {
			_, _ = s.policyPublisher.PublishScope(ctx, tenantID, RulesetScopeRepo, repoID)
		}
	}

	sort.Slice(res.Rulesets, func(i, j int) bool {
		if res.Rulesets[i].TargetCategory != res.Rulesets[j].TargetCategory {
			return res.Rulesets[i].TargetCategory < res.Rulesets[j].TargetCategory
		}
		if res.Rulesets[i].Name != res.Rulesets[j].Name {
			return res.Rulesets[i].Name < res.Rulesets[j].Name
		}
		return res.Rulesets[i].ID < res.Rulesets[j].ID
	})
	return res, nil
}

func isLegacyMigratedRuleset(rs *Ruleset) bool {
	if rs == nil {
		return false
	}
	return rs.SourceBranchPolicyID != "" ||
		strings.HasPrefix(rs.ID, "rs_bp_") ||
		strings.HasPrefix(rs.ID, "rs_tag_")
}

func mergeLegacyTagRules(groups ...[]LegacyTagRule) []LegacyTagRule {
	byPattern := make(map[string]LegacyTagRule)
	order := make([]string, 0)
	for _, g := range groups {
		for _, tr := range g {
			pat := strings.TrimSpace(tr.Pattern)
			if pat == "" {
				continue
			}
			norm, err := NormalizeRefPattern(RulesetCategoryTag, pat)
			if err != nil {
				norm = pat
			}
			if cur, exists := byPattern[norm]; exists {
				cur.DisallowDeletion = cur.DisallowDeletion || tr.DisallowDeletion
				cur.DisallowForceUpdate = cur.DisallowForceUpdate || tr.DisallowForceUpdate
				byPattern[norm] = cur
				continue
			}
			tr.Pattern = pat
			byPattern[norm] = tr
			order = append(order, norm)
		}
	}
	out := make([]LegacyTagRule, 0, len(order))
	for _, key := range order {
		out = append(out, byPattern[key])
	}
	return out
}
