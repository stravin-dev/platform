package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestRBACScopeAuthorizer_CheckOrgRoleAndRepoRole_HTTPPayload(t *testing.T) {
	t.Parallel()

	type capturedReq struct {
		Method      string
		Path        string
		TenantID    string
		PrincipalID string `json:"principal_id"`
		RepoID      string `json:"repo_id"`
		MinimumRole string `json:"minimum_role"`
	}

	var got []capturedReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body capturedReq
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode rbac check body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body.Method = r.Method
		body.Path = r.URL.Path
		body.TenantID = r.Header.Get(tenant.HeaderName)
		got = append(got, body)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"allowed": true})
	}))
	defer srv.Close()

	auth := NewRBACScopeAuthorizer(rbac.NewHTTPChecker(srv.URL, srv.Client()))

	allowed, err := auth.CheckOrgRole(context.Background(), "acme", "usr_org_admin", " org_eng ", rbac.RoleAdmin)
	if err != nil || !allowed {
		t.Fatalf("CheckOrgRole = (%v, %v), want (true, nil)", allowed, err)
	}

	allowed, err = auth.CheckRepoRole(context.Background(), "acme", "usr_repo_admin", " repo_pay ", rbac.RoleAdmin)
	if err != nil || !allowed {
		t.Fatalf("CheckRepoRole = (%v, %v), want (true, nil)", allowed, err)
	}

	if len(got) != 2 {
		t.Fatalf("captured %d HTTP requests, want 2", len(got))
	}

	orgReq := got[0]
	if orgReq.Method != http.MethodPost || orgReq.Path != "/v1/auth/rbac/check" {
		t.Fatalf("org check request = %s %s, want POST /v1/auth/rbac/check", orgReq.Method, orgReq.Path)
	}
	if orgReq.TenantID != "acme" || orgReq.PrincipalID != "usr_org_admin" || orgReq.MinimumRole != rbac.RoleAdmin {
		t.Fatalf("unexpected org check payload: %+v", orgReq)
	}
	if orgReq.RepoID != "org_eng" {
		t.Fatalf("CheckOrgRole sent repo_id = %q, want bare org ID %q (no org: prefix)", orgReq.RepoID, "org_eng")
	}

	repoReq := got[1]
	if repoReq.RepoID != "repo_pay" || repoReq.PrincipalID != "usr_repo_admin" || repoReq.MinimumRole != rbac.RoleAdmin {
		t.Fatalf("unexpected repo check payload: %+v", repoReq)
	}

	// Nil authorizer fails closed.
	var nilAuth *RBACScopeAuthorizer
	if ok, nilErr := nilAuth.CheckOrgRole(context.Background(), "acme", "usr", "org_eng", rbac.RoleAdmin); nilErr != nil || ok {
		t.Fatalf("nil CheckOrgRole = (%v, %v), want (false, nil)", ok, nilErr)
	}
	if ok, nilErr := nilAuth.CheckRepoRole(context.Background(), "acme", "usr", "repo_pay", rbac.RoleAdmin); nilErr != nil || ok {
		t.Fatalf("nil CheckRepoRole = (%v, %v), want (false, nil)", ok, nilErr)
	}
}

type countingRulesetStore struct {
	*MemoryStore
	listScopesCalls atomic.Int64
	replaceCalls    atomic.Int64
}

func (c *countingRulesetStore) resetCounts() {
	c.listScopesCalls.Store(0)
	c.replaceCalls.Store(0)
}

func (c *countingRulesetStore) ListRulesetsByScopes(ctx context.Context, tenantID string, scopes []RulesetScopeRef) ([]*Ruleset, error) {
	c.listScopesCalls.Add(1)
	return c.MemoryStore.ListRulesetsByScopes(ctx, tenantID, scopes)
}

func (c *countingRulesetStore) ReplaceRepoMatchedRulesets(ctx context.Context, tenantID, repoID string, matches []RepoMatchedRuleset) error {
	c.replaceCalls.Add(1)
	return c.MemoryStore.ReplaceRepoMatchedRulesets(ctx, tenantID, repoID, matches)
}

func (c *countingRulesetStore) ReplaceReposMatchedRulesets(ctx context.Context, tenantID string, matchesByRepo map[string][]RepoMatchedRuleset) error {
	c.replaceCalls.Add(1)
	return c.MemoryStore.ReplaceReposMatchedRulesets(ctx, tenantID, matchesByRepo)
}

func TestRulesetService_OrgSubtreeOperations_BatchedQueries(t *testing.T) {
	t.Parallel()

	store := &countingRulesetStore{MemoryStore: NewMemoryStore()}
	dir := NewMemoryRepoDirectory()

	rootAncs := []OrgAncestor{{OrgID: "org_root", OrgPath: "acme", Depth: 0}}
	engAncs := []OrgAncestor{
		{OrgID: "org_root", OrgPath: "acme", Depth: 0},
		{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
	}
	platAncs := []OrgAncestor{
		{OrgID: "org_root", OrgPath: "acme", Depth: 0},
		{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		{OrgID: "org_plat", OrgPath: "acme/eng/platform", Depth: 2},
	}
	otherAncs := []OrgAncestor{
		{OrgID: "org_root", OrgPath: "acme", Depth: 0},
		{OrgID: "org_other", OrgPath: "acme/other", Depth: 1},
	}
	dir.UpsertOrgAncestors("acme", "org_root", rootAncs)
	dir.UpsertOrgAncestors("acme", "org_eng", engAncs)
	dir.UpsertOrgAncestors("acme", "org_plat", platAncs)
	dir.UpsertOrgAncestors("acme", "org_other", otherAncs)

	const numEngRepos = 12
	for i := 0; i < numEngRepos; i++ {
		ancs := engAncs
		orgID := "org_eng"
		orgPath := "acme/eng"
		if i%2 == 1 {
			ancs = platAncs
			orgID = "org_plat"
			orgPath = "acme/eng/platform"
		}
		dir.UpsertRepo(RepoMetadata{
			TenantID:      "acme",
			RepoID:        fmt.Sprintf("repo_eng_%02d", i),
			FullPath:      fmt.Sprintf("%s/svc-%02d", orgPath, i),
			DefaultBranch: "main",
			OrgID:         orgID,
			OrgPath:       orgPath,
			OrgAncestors:  ancs,
		})
	}
	dir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_other_00",
		FullPath:      "acme/other/billing",
		DefaultBranch: "main",
		OrgID:         "org_other",
		OrgPath:       "acme/other",
		OrgAncestors:  otherAncs,
	})

	svc := NewService(store, WithRepoDirectory(dir))
	ctx := tenant.WithTenant(context.Background(), "acme")

	// Seed a root org ruleset and a repo-level ruleset so composition and matching have real layered data.
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_root",
		Name:           "Root Baseline",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules:          []RulesetRule{{RuleType: RuleDeletion}},
		ActorID:        "usr_admin",
	}); err != nil {
		t.Fatalf("seed root ruleset: %v", err)
	}

	// 1. CreateRuleset on org_eng (12 repos in subtree) -> O(1) store queries.
	store.resetCounts()
	created, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_eng",
		Name:           "Eng Baseline",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules:          []RulesetRule{{RuleType: RuleNonFastForward}},
		ActorID:        "usr_admin",
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}
	if got := store.listScopesCalls.Load(); got > 2 {
		t.Fatalf("CreateRuleset issued %d ListRulesetsByScopes calls for %d repos, want <= 2", got, numEngRepos)
	}
	if got := store.replaceCalls.Load(); got > 1 {
		t.Fatalf("CreateRuleset issued %d replace match calls for %d repos, want <= 1", got, numEngRepos)
	}

	// Verify materialized matches were written for all 12 eng repos.
	for i := 0; i < numEngRepos; i++ {
		repoID := fmt.Sprintf("repo_eng_%02d", i)
		matches, mErr := store.ListRepoMatchedRulesets(ctx, "acme", repoID)
		if mErr != nil || len(matches) != 2 {
			t.Fatalf("ListRepoMatchedRulesets(%s) = (%d, %v), want (2, nil)", repoID, len(matches), mErr)
		}
	}

	// 2. UpdateRuleset on org_eng -> O(1) store queries.
	store.resetCounts()
	newName := "Eng Baseline v2"
	updated, err := svc.UpdateRuleset(ctx, UpdateRulesetInput{
		ScopeType:       RulesetScopeOrg,
		ScopeID:         "org_eng",
		RulesetID:       created.Ruleset.ID,
		ExpectedVersion: created.Ruleset.PolicyVersion,
		Name:            &newName,
		ActorID:         "usr_admin",
	})
	if err != nil {
		t.Fatalf("UpdateRuleset: %v", err)
	}
	if got := store.listScopesCalls.Load(); got > 2 {
		t.Fatalf("UpdateRuleset issued %d ListRulesetsByScopes calls for %d repos, want <= 2", got, numEngRepos)
	}
	if got := store.replaceCalls.Load(); got > 1 {
		t.Fatalf("UpdateRuleset issued %d replace match calls for %d repos, want <= 1", got, numEngRepos)
	}

	// 3. CheckRulesetImpact (org_moved across 12 repos) -> O(1) store queries.
	store.resetCounts()
	impact, err := svc.CheckRulesetImpact(ctx, RulesetImpactRequest{
		TenantID:     "acme",
		MutationKind: PolicyMutationOrgMove,
		ActorID:      "usr_admin",
		OldOrgPath:   "acme/eng",
		NewOrgPath:   "acme/other/eng",
	})
	if err != nil || !impact.Allowed {
		t.Fatalf("CheckRulesetImpact(org_moved) = (%+v, %v)", impact, err)
	}
	if got := store.listScopesCalls.Load(); got > 1 {
		t.Fatalf("CheckRulesetImpact(org_moved) issued %d ListRulesetsByScopes calls for %d repos, want <= 1", got, numEngRepos)
	}

	// 4. RecomputeOnPolicyMutation (org_moved across 12 repos) -> O(1) store queries.
	store.resetCounts()
	if err := svc.RecomputeOnPolicyMutation(ctx, RulesetImpactRequest{
		TenantID:     "acme",
		MutationKind: PolicyMutationOrgMove,
		NewOrgPath:   "acme/eng",
	}); err != nil {
		t.Fatalf("RecomputeOnPolicyMutation(org_moved): %v", err)
	}
	if got := store.listScopesCalls.Load(); got > 1 {
		t.Fatalf("RecomputeOnPolicyMutation(org_moved) issued %d ListRulesetsByScopes calls for %d repos, want <= 1", got, numEngRepos)
	}
	if got := store.replaceCalls.Load(); got > 1 {
		t.Fatalf("RecomputeOnPolicyMutation(org_moved) issued %d replace match calls for %d repos, want <= 1", got, numEngRepos)
	}

	// 5. DeleteRuleset on org_eng (12 previously matched repos) -> O(1) store queries.
	store.resetCounts()
	if err := svc.DeleteRuleset(ctx, RulesetScopeOrg, "org_eng", updated.Ruleset.ID, updated.Ruleset.PolicyVersion); err != nil {
		t.Fatalf("DeleteRuleset: %v", err)
	}
	if got := store.listScopesCalls.Load(); got > 1 {
		t.Fatalf("DeleteRuleset issued %d ListRulesetsByScopes calls for %d repos, want <= 1", got, numEngRepos)
	}
	if got := store.replaceCalls.Load(); got > 1 {
		t.Fatalf("DeleteRuleset issued %d replace match calls for %d repos, want <= 1", got, numEngRepos)
	}
	for i := 0; i < numEngRepos; i++ {
		repoID := fmt.Sprintf("repo_eng_%02d", i)
		matches, mErr := store.ListRepoMatchedRulesets(ctx, "acme", repoID)
		if mErr != nil || len(matches) != 1 {
			t.Fatalf("post-delete ListRepoMatchedRulesets(%s) = (%d, %v), want (1, nil)", repoID, len(matches), mErr)
		}
	}
}
