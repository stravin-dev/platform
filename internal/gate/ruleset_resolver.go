package gate

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// OrgAncestor represents one organization in a repository's hierarchy chain (depth 0 = root org).
type OrgAncestor struct {
	OrgID   string `json:"org_id"`
	OrgPath string `json:"org_path"`
	Depth   int    `json:"depth"`
}

// RepoMetadata carries the repository topology and governed custom properties needed for
// hierarchical ruleset resolution and materialized matching (ADR-0007 §1.2-§1.4).
type RepoMetadata struct {
	TenantID      string            `json:"tenant_id"`
	RepoID        string            `json:"repo_id"`
	FullPath      string            `json:"full_path"`
	DefaultBranch string            `json:"default_branch"`
	OrgID         string            `json:"org_id"`
	OrgPath       string            `json:"org_path"`
	OrgAncestors  []OrgAncestor     `json:"org_ancestors"` // ordered root -> parent -> direct org
	CustomProps   map[string]string `json:"custom_properties,omitempty"`
	ForkOfRepoID  string            `json:"fork_of_repo_id,omitempty"` // informational only; forks NEVER inherit upstream rulesets
}

// RepoDirectory supplies repository ancestry, paths, default branches, and custom properties.
type RepoDirectory interface {
	GetRepoMetadata(ctx context.Context, tenantID, repoID string) (*RepoMetadata, error)
	ListReposInOrgSubtree(ctx context.Context, tenantID, orgID string) ([]RepoMetadata, error)
	GetOrgAncestors(ctx context.Context, tenantID, orgID string) ([]OrgAncestor, error)
	GetOrgAncestorsByPath(ctx context.Context, tenantID, orgPath string) ([]OrgAncestor, error)
}

// ScopeAuthorizer verifies server-side RBAC roles for org and repo scopes (never trusting client claims).
type ScopeAuthorizer interface {
	CheckOrgRole(ctx context.Context, tenantID, principalID, orgID, minRole string) (bool, error)
	CheckRepoRole(ctx context.Context, tenantID, principalID, repoID, minRole string) (bool, error)
}

// RBACScopeAuthorizer adapts a pkg/rbac.Checker to ScopeAuthorizer.
type RBACScopeAuthorizer struct {
	checker rbac.Checker
}

// NewRBACScopeAuthorizer wraps checker as a ScopeAuthorizer.
func NewRBACScopeAuthorizer(checker rbac.Checker) *RBACScopeAuthorizer {
	if checker == nil {
		return nil
	}
	return &RBACScopeAuthorizer{checker: checker}
}

func (a *RBACScopeAuthorizer) CheckOrgRole(ctx context.Context, tenantID, principalID, orgID, minRole string) (bool, error) {
	if a == nil || a.checker == nil {
		return false, nil
	}
	return a.checker.CheckPermission(ctx, tenantID, principalID, strings.TrimSpace(orgID), minRole)
}

func (a *RBACScopeAuthorizer) CheckRepoRole(ctx context.Context, tenantID, principalID, repoID, minRole string) (bool, error) {
	if a == nil || a.checker == nil {
		return false, nil
	}
	return a.checker.CheckPermission(ctx, tenantID, principalID, strings.TrimSpace(repoID), minRole)
}

// MemoryRepoDirectory is a thread-safe, tenant-isolated RepoDirectory for unit tests and local dev.
type MemoryRepoDirectory struct {
	mu    sync.RWMutex
	repos map[string]RepoMetadata  // key: tenant|repoID
	orgs  map[string][]OrgAncestor // key: tenant|orgID -> [root, ..., orgID]
}

// NewMemoryRepoDirectory initializes an empty MemoryRepoDirectory.
func NewMemoryRepoDirectory() *MemoryRepoDirectory {
	return &MemoryRepoDirectory{
		repos: make(map[string]RepoMetadata),
		orgs:  make(map[string][]OrgAncestor),
	}
}

// UpsertOrgAncestors registers an org's full ancestor chain [root, ..., self].
func (d *MemoryRepoDirectory) UpsertOrgAncestors(tenantID, orgID string, ancestors []OrgAncestor) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := append([]OrgAncestor(nil), ancestors...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].Depth < cp[j].Depth })
	d.orgs[entityKey(tenantID, orgID)] = cp
}

// UpsertRepo registers or updates repository metadata.
func (d *MemoryRepoDirectory) UpsertRepo(meta RepoMetadata) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := cloneRepoMetadata(meta)
	d.repos[entityKey(meta.TenantID, meta.RepoID)] = cp
	for i := range cp.OrgAncestors {
		anc := cp.OrgAncestors[i]
		chain := append([]OrgAncestor(nil), cp.OrgAncestors[:i+1]...)
		d.orgs[entityKey(meta.TenantID, anc.OrgID)] = chain
	}
}

func cloneRepoMetadata(m RepoMetadata) RepoMetadata {
	cp := m
	if m.OrgAncestors != nil {
		cp.OrgAncestors = append([]OrgAncestor(nil), m.OrgAncestors...)
	}
	if m.CustomProps != nil {
		cp.CustomProps = make(map[string]string, len(m.CustomProps))
		for k, v := range m.CustomProps {
			cp.CustomProps[k] = v
		}
	}
	return cp
}

func (d *MemoryRepoDirectory) GetRepoMetadata(_ context.Context, tenantID, repoID string) (*RepoMetadata, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	m, ok := d.repos[entityKey(tenantID, repoID)]
	if !ok {
		return nil, ErrNotFound
	}
	cp := cloneRepoMetadata(m)
	return &cp, nil
}

func (d *MemoryRepoDirectory) ListReposInOrgSubtree(_ context.Context, tenantID, orgID string) ([]RepoMetadata, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var out []RepoMetadata
	for _, m := range d.repos {
		if !tenant.Match(tenantID, m.TenantID) {
			continue
		}
		if repoBelongsToOrg(m, orgID) {
			out = append(out, cloneRepoMetadata(m))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RepoID < out[j].RepoID })
	return out, nil
}

func (d *MemoryRepoDirectory) GetOrgAncestors(_ context.Context, tenantID, orgID string) ([]OrgAncestor, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	chain, ok := d.orgs[entityKey(tenantID, orgID)]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]OrgAncestor(nil), chain...), nil
}

func (d *MemoryRepoDirectory) GetOrgAncestorsByPath(_ context.Context, tenantID, orgPath string) ([]OrgAncestor, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	want := strings.Trim(strings.TrimSpace(orgPath), "/")
	if want == "" {
		return nil, ErrNotFound
	}
	for _, chain := range d.orgs {
		if len(chain) == 0 {
			continue
		}
		last := chain[len(chain)-1]
		if strings.Trim(last.OrgPath, "/") == want {
			// Verify tenant by looking up key.
			if _, ok := d.orgs[entityKey(tenantID, last.OrgID)]; ok {
				return append([]OrgAncestor(nil), chain...), nil
			}
		}
	}
	return nil, ErrNotFound
}

func repoBelongsToOrg(repo RepoMetadata, orgID string) bool {
	if repo.OrgID == orgID {
		return true
	}
	for _, anc := range repo.OrgAncestors {
		if anc.OrgID == orgID {
			return true
		}
	}
	return false
}

// MatchesRepoSelector evaluates whether an org-scoped ruleset targets repo (ADR-0007 §1.1, §1.3, §1.4, §2.3).
// owningOrgPath is the ruleset's owning org full path (e.g., "acme" or "acme/eng").
// Fork repositories are evaluated strictly on their own repo/org identity and NEVER inherit
// target org path globs or upstream repo selectors.
func MatchesRepoSelector(sel RepoSelector, repo RepoMetadata, owningOrgID, owningOrgPath string) bool {
	// Org rulesets are strictly bounded to repositories inside owningOrgID and its descendant sub-orgs.
	if owningOrgID != "" && !repoBelongsToOrg(repo, owningOrgID) {
		return false
	}

	relPath, hasRel := RelativeRepoPath(owningOrgPath, repo.FullPath)
	// When only owningOrgPath is provided (no owningOrgID), enforce path containment so forks
	// in other orgs or personal namespaces cannot match via match_all or properties.
	if owningOrgID == "" && strings.Trim(strings.TrimSpace(owningOrgPath), "/") != "" && !hasRel {
		return false
	}

	// Explicit exclusions always win.
	for _, exID := range sel.ExcludedRepoIDs {
		if exID == repo.RepoID {
			return false
		}
	}

	if len(sel.ExcludePaths) > 0 && hasRel {
		for _, pat := range sel.ExcludePaths {
			if Wildmatch(pat, relPath) {
				return false
			}
		}
	}

	// Inclusion criteria: repo must satisfy match_all OR repo_ids OR include_paths OR properties.
	// When properties are combined with match_all / include_paths / repo_ids, property filters act as
	// an additional narrowing predicate if other target selectors are also set; if only properties are set,
	// matching all property filters includes the repo.
	hasTargetSelector := sel.MatchAll || len(sel.RepoIDs) > 0 || len(sel.IncludePaths) > 0
	includedByTarget := sel.MatchAll
	if !includedByTarget && len(sel.RepoIDs) > 0 {
		for _, id := range sel.RepoIDs {
			if id == repo.RepoID {
				includedByTarget = true
				break
			}
		}
	}
	if !includedByTarget && len(sel.IncludePaths) > 0 && hasRel {
		for _, pat := range sel.IncludePaths {
			if Wildmatch(pat, relPath) {
				includedByTarget = true
				break
			}
		}
	}

	if hasTargetSelector && !includedByTarget {
		return false
	}
	if len(sel.Properties) > 0 {
		return matchesPropertyFilters(sel.Properties, repo.CustomProps)
	}
	return includedByTarget
}

func matchesPropertyFilters(filters []PropertyFilter, props map[string]string) bool {
	for _, f := range filters {
		val, has := props[f.Name]
		matched := false
		if has {
			for _, allowed := range f.Values {
				if val == allowed {
					matched = true
					break
				}
			}
		}
		if f.Negate {
			if matched {
				return false
			}
		} else {
			if !matched {
				return false
			}
		}
	}
	return true
}

// PolicyMutationKind classifies policy-relevant mutations guarded by POST /v1/rulesets/impact (ADR-0007 §1.3).
type PolicyMutationKind string

const (
	PolicyMutationRepoRename          PolicyMutationKind = "repo_renamed"
	PolicyMutationRepoMove            PolicyMutationKind = "repo_moved"
	PolicyMutationOrgMove             PolicyMutationKind = "org_moved"
	PolicyMutationDefaultBranchChange PolicyMutationKind = "default_branch_changed"
	PolicyMutationPropertyChange      PolicyMutationKind = "property_change"
)

// RulesetImpactRequest matches stravin-review's HTTPRulesetImpactClient contract (ADR-0007 §1.3).
type RulesetImpactRequest struct {
	TenantID         string             `json:"tenant_id"`
	RepoID           string             `json:"repo_id,omitempty"`
	OrgPath          string             `json:"org_path,omitempty"`
	MutationKind     PolicyMutationKind `json:"mutation_kind"`
	ActorID          string             `json:"actor_id"`
	OldFullName      string             `json:"old_full_name,omitempty"`
	NewFullName      string             `json:"new_full_name,omitempty"`
	OldOrgPath       string             `json:"old_org_path,omitempty"`
	NewOrgPath       string             `json:"new_org_path,omitempty"`
	OldDefaultBranch string             `json:"old_default_branch,omitempty"`
	NewDefaultBranch string             `json:"new_default_branch,omitempty"`
	BeforeProperties map[string]string  `json:"before_properties,omitempty"`
	AfterProperties  map[string]string  `json:"after_properties,omitempty"`
}

// DroppedRuleset identifies an active or evaluate ruleset that would stop applying after a mutation.
type DroppedRuleset struct {
	RulesetID   string `json:"ruleset_id"`
	Name        string `json:"name,omitempty"`
	ScopeType   string `json:"scope_type"`
	ScopeID     string `json:"scope_id"`
	ScopePath   string `json:"scope_path,omitempty"`
	Enforcement string `json:"enforcement,omitempty"`
}

// RulesetImpactResponse is returned by POST /v1/rulesets/impact (ADR-0007 §1.3, §7.1).
type RulesetImpactResponse struct {
	Allowed          bool             `json:"allowed"`
	Code             string           `json:"code,omitempty"`
	Reason           string           `json:"reason,omitempty"`
	BeforeRulesetIDs []string         `json:"before_ruleset_ids,omitempty"`
	AfterRulesetIDs  []string         `json:"after_ruleset_ids,omitempty"`
	AddedRulesetIDs  []string         `json:"added_ruleset_ids,omitempty"`
	DroppedRulesets  []DroppedRuleset `json:"dropped_rulesets,omitempty"`
	RequiredScopes   []string         `json:"required_scopes,omitempty"`
}

// PolicyScopeRequiredError is returned when a mutation drops an ancestor ruleset without caller admin authority.
type PolicyScopeRequiredError struct {
	Response *RulesetImpactResponse
}

func (e *PolicyScopeRequiredError) Error() string {
	if e != nil && e.Response != nil && e.Response.Reason != "" {
		return fmt.Sprintf("POLICY_SCOPE_REQUIRED: %s", e.Response.Reason)
	}
	return ErrPolicyScopeRequired.Error()
}

func (e *PolicyScopeRequiredError) Unwrap() error {
	return ErrPolicyScopeRequired
}
