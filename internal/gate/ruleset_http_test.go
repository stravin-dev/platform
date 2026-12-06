package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type mapScopeAuthorizer struct {
	orgRoles  map[string]string // key: tenant|principal|orgID -> role
	repoRoles map[string]string // key: tenant|principal|repoID -> role
}

func (m *mapScopeAuthorizer) CheckOrgRole(_ context.Context, tenantID, principalID, orgID, minRole string) (bool, error) {
	role := m.orgRoles[tenantID+"|"+principalID+"|"+orgID]
	return roleRankAtLeast(role, minRole), nil
}

func (m *mapScopeAuthorizer) CheckRepoRole(_ context.Context, tenantID, principalID, repoID, minRole string) (bool, error) {
	role := m.repoRoles[tenantID+"|"+principalID+"|"+repoID]
	return roleRankAtLeast(role, minRole), nil
}

func roleRankAtLeast(actual, minimum string) bool {
	ranks := map[string]int{
		rbac.RoleRead:       1,
		rbac.RoleWrite:      2,
		rbac.RoleMaintainer: 3,
		rbac.RoleAdmin:      4,
		rbac.RoleOwner:      5,
	}
	return ranks[actual] >= ranks[minimum] && ranks[minimum] > 0
}

func doRulesetReq(t *testing.T, h http.Handler, method, path, tenantID, actorID, ifMatch string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if tenantID != "" {
		req.Header.Set(tenant.HeaderName, tenantID)
	}
	if actorID != "" {
		req.Header.Set(rbac.ActorHeaderName, actorID)
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func setupRulesetTestEnv() (*MemoryStore, *MemoryRepoDirectory, *mapScopeAuthorizer, *Service, http.Handler) {
	store := NewMemoryStore()
	dir := NewMemoryRepoDirectory()
	auth := &mapScopeAuthorizer{
		orgRoles: map[string]string{
			"acme|usr_root_admin|org_root": rbac.RoleAdmin,
			"acme|usr_root_admin|org_eng":  rbac.RoleAdmin,
			"acme|usr_eng_admin|org_eng":   rbac.RoleAdmin,
			"acme|usr_eng_admin|org_root":  rbac.RoleRead,
			"acme|usr_reader|org_root":     rbac.RoleRead,
			"acme|usr_reader|org_eng":      rbac.RoleRead,
		},
		repoRoles: map[string]string{
			"acme|usr_root_admin|repo_pay": rbac.RoleAdmin,
			"acme|usr_eng_admin|repo_pay":  rbac.RoleAdmin,
			"acme|usr_repo_admin|repo_pay": rbac.RoleAdmin,
			"acme|usr_reader|repo_pay":     rbac.RoleRead,
			"other|usr_other|repo_pay":     rbac.RoleAdmin,
		},
	}

	ancs := []OrgAncestor{
		{OrgID: "org_root", OrgPath: "acme", Depth: 0},
		{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
	}
	dir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_pay",
		FullPath:      "acme/eng/payments",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors:  ancs,
		CustomProps:   map[string]string{"tier": "tier-1", "pci": "true"},
	})

	svc := NewService(store, WithRepoDirectory(dir), WithScopeAuthorizer(auth))
	handler := NewHandler(svc, WithScopeAuthorizerHandler(auth))
	return store, dir, auth, svc, handler
}

func TestRulesetsHTTP_CRUD_IfMatch_Effective_And_Conflicts(t *testing.T) {
	t.Parallel()

	store, _, _, _, h := setupRulesetTestEnv()

	// 1. Root org admin creates a root org ruleset targeting tier-1 repos on ~DEFAULT_BRANCH.
	rec := doRulesetReq(t, h, http.MethodPost, "/v1/orgs/org_root/rulesets", "acme", "usr_root_admin", "", map[string]any{
		"name":            "Root Tier-1 Baseline",
		"target_category": "branch",
		"enforcement":     "active",
		"repo_selector": map[string]any{
			"properties": []map[string]any{
				{"name": "tier", "values": []string{"tier-1"}},
			},
		},
		"ref_selector": map[string]any{"include": []string{"~DEFAULT_BRANCH"}},
		"rules": []map[string]any{
			{"rule_type": "pull_request_approvals", "params": map[string]any{"min_approvals": 1}},
			{"rule_type": "allowed_merge_methods", "params": map[string]any{"methods": []string{"squash", "rebase"}}},
			{"rule_type": "merge_queue", "params": map[string]any{"max_batch_size": 4}},
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create root ruleset status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("ETag") != `"1"` {
		t.Fatalf("ETag = %q, want %q", rec.Header().Get("ETag"), `"1"`)
	}
	var rootCreated RulesetMutationResult
	if err := json.Unmarshal(rec.Body.Bytes(), &rootCreated); err != nil {
		t.Fatalf("decode root created: %v", err)
	}

	// Verify materialized gate.repo_matched_rulesets was populated for repo_pay.
	matched, err := store.ListRepoMatchedRulesets(context.Background(), "acme", "repo_pay")
	if err != nil || len(matched) != 1 || matched[0].RulesetID != rootCreated.Ruleset.ID || matched[0].RulesetSetVersion == "" {
		t.Fatalf("expected 1 materialized match with ruleset_set_version, got %+v (err=%v)", matched, err)
	}

	// 2. Child repo attempting to define merge_queue -> 422 MERGE_QUEUE_OWNED_BY_ANCESTOR.
	rec = doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets", "acme", "usr_repo_admin", "", map[string]any{
		"name":         "Repo Conflicting MQ",
		"ref_selector": map[string]any{"include": []string{"main"}},
		"rules": []map[string]any{
			{"rule_type": "merge_queue", "params": map[string]any{"max_batch_size": 2}},
		},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("child merge_queue status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	var errResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if errResp["code"] != "MERGE_QUEUE_OWNED_BY_ANCESTOR" {
		t.Fatalf("code = %v, want MERGE_QUEUE_OWNED_BY_ANCESTOR", errResp["code"])
	}

	// 3. Child repo attempting empty allowed_merge_methods intersection -> 422 RULESET_CONFLICT.
	rec = doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets", "acme", "usr_repo_admin", "", map[string]any{
		"name":         "Repo Conflicting Merge Methods",
		"ref_selector": map[string]any{"include": []string{"main"}},
		"rules": []map[string]any{
			{"rule_type": "allowed_merge_methods", "params": map[string]any{"methods": []string{"fast_forward"}}},
		},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("child empty merge methods status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	errResp = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if errResp["code"] != "RULESET_CONFLICT" {
		t.Fatalf("code = %v, want RULESET_CONFLICT", errResp["code"])
	}

	// 4. Child repo creates valid tightening ruleset (squash only + 2 maintainer approvals).
	rec = doRulesetReq(t, h, http.MethodPost, "/v1/repos/repo_pay/rulesets", "acme", "usr_repo_admin", "", map[string]any{
		"name":         "Repo Strict Main",
		"ref_selector": map[string]any{"include": []string{"main"}},
		"rules": []map[string]any{
			{"rule_type": "pull_request_approvals", "params": map[string]any{"min_approvals": 2, "min_role": "maintainer"}},
			{"rule_type": "allowed_merge_methods", "params": map[string]any{"methods": []string{"squash"}}},
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create valid repo ruleset status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var repoCreated RulesetMutationResult
	_ = json.Unmarshal(rec.Body.Bytes(), &repoCreated)

	// 5. GET /v1/repos/repo_pay/rulesets/effective?ref=refs/heads/main merges both layers.
	rec = doRulesetReq(t, h, http.MethodGet, "/v1/repos/repo_pay/rulesets/effective?ref=refs/heads/main", "acme", "usr_reader", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("effective status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var eff EffectiveRulesResult
	_ = json.Unmarshal(rec.Body.Bytes(), &eff)
	if len(eff.MatchedRulesets) != 2 || len(eff.ApprovalRules) != 2 || len(eff.AllowedMergeMethods) != 1 || eff.AllowedMergeMethods[0] != "squash" {
		t.Fatalf("unexpected effective rules: %+v", eff)
	}
	if eff.MergeQueue == nil || eff.MergeQueue.Owner.RulesetID != rootCreated.Ruleset.ID {
		t.Fatalf("expected root org merge_queue owner, got %+v", eff.MergeQueue)
	}

	// 6. PATCH without If-Match or with stale If-Match -> 412 Precondition Failed.
	patchPath := "/v1/orgs/org_root/rulesets/" + rootCreated.Ruleset.ID
	if rec := doRulesetReq(t, h, http.MethodPatch, patchPath, "acme", "usr_root_admin", "", map[string]any{"name": "Renamed"}); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("PATCH without If-Match status = %d, want 412", rec.Code)
	}
	if rec := doRulesetReq(t, h, http.MethodPatch, patchPath, "acme", "usr_root_admin", "99", map[string]any{"name": "Renamed"}); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("PATCH with stale If-Match status = %d, want 412", rec.Code)
	}

	// 7. Parent PATCH changing allowed_merge_methods to ["rebase"] (empty intersection with child ["squash"])
	// SUCCEEDS with warning naming affected descendant!
	rec = doRulesetReq(t, h, http.MethodPatch, patchPath, "acme", "usr_root_admin", `"1"`, map[string]any{
		"rules": []map[string]any{
			{"rule_type": "pull_request_approvals", "params": map[string]any{"min_approvals": 1}},
			{"rule_type": "allowed_merge_methods", "params": map[string]any{"methods": []string{"rebase"}}},
			{"rule_type": "merge_queue", "params": map[string]any{"max_batch_size": 4}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("parent PATCH status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("ETag") != `"2"` {
		t.Fatalf("updated ETag = %q, want %q", rec.Header().Get("ETag"), `"2"`)
	}
	var parentUpdated RulesetMutationResult
	_ = json.Unmarshal(rec.Body.Bytes(), &parentUpdated)
	if len(parentUpdated.Warnings) == 0 || parentUpdated.Warnings[0].Code != "DESCENDANT_MERGE_METHOD_CONFLICT" {
		t.Fatalf("expected DESCENDANT_MERGE_METHOD_CONFLICT warning, got %+v", parentUpdated.Warnings)
	}

	// 8. DELETE with stale If-Match -> 412; with current If-Match -> 204.
	if rec := doRulesetReq(t, h, http.MethodDelete, patchPath, "acme", "usr_root_admin", "1", nil); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("DELETE stale If-Match status = %d, want 412", rec.Code)
	}
	if rec := doRulesetReq(t, h, http.MethodDelete, patchPath, "acme", "usr_root_admin", "2", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE valid If-Match status = %d, want 204", rec.Code)
	}
}

func TestRulesetsHTTP_ImpactCheck_PropertyRenameAndDefaultBranch(t *testing.T) {
	t.Parallel()

	_, _, _, _, h := setupRulesetTestEnv()

	// Root org ruleset targeting property tier=tier-1 and ~DEFAULT_BRANCH.
	rec := doRulesetReq(t, h, http.MethodPost, "/v1/orgs/org_root/rulesets", "acme", "usr_root_admin", "", map[string]any{
		"name": "Root Tier-1 Protection",
		"repo_selector": map[string]any{
			"properties": []map[string]any{{"name": "tier", "values": []string{"tier-1"}}},
		},
		"ref_selector": map[string]any{"include": []string{"~DEFAULT_BRANCH"}},
		"rules":        []map[string]any{{"rule_type": "deletion", "params": map[string]any{}}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create root ruleset status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Repo admin (NOT org_root admin) tries to downgrade tier-1 -> tier-3 -> 403 POLICY_SCOPE_REQUIRED.
	impactBody := map[string]any{
		"tenant_id":         "acme",
		"repo_id":           "repo_pay",
		"mutation_kind":     "property_change",
		"actor_id":          "usr_root_admin", // spoofed in body; header usr_repo_admin MUST win!
		"before_properties": map[string]string{"tier": "tier-1"},
		"after_properties":  map[string]string{"tier": "tier-3"},
	}
	rec = doRulesetReq(t, h, http.MethodPost, "/v1/rulesets/impact", "acme", "usr_repo_admin", "", impactBody)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("impact for repo admin status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
	var resp RulesetImpactResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Allowed || resp.Code != "POLICY_SCOPE_REQUIRED" || len(resp.DroppedRulesets) != 1 {
		t.Fatalf("unexpected 403 impact response: %+v", resp)
	}

	// Root org admin performing the exact same mutation -> 200 Allowed: true.
	rec = doRulesetReq(t, h, http.MethodPost, "/v1/rulesets/impact", "acme", "usr_root_admin", "", impactBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("impact for root admin status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	resp = RulesetImpactResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.Allowed || len(resp.DroppedRulesets) != 1 {
		t.Fatalf("unexpected 200 impact response: %+v", resp)
	}

	// Default branch change (main -> trunk) drops ~DEFAULT_BRANCH protection on main -> 403 for repo admin.
	defBody := map[string]any{
		"tenant_id":          "acme",
		"repo_id":            "repo_pay",
		"mutation_kind":      "default_branch_changed",
		"old_default_branch": "main",
		"new_default_branch": "trunk",
	}
	rec = doRulesetReq(t, h, http.MethodPost, "/v1/rulesets/impact", "acme", "usr_repo_admin", "", defBody)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("default branch change impact status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestRulesetsHTTP_NegativeRBACAndCrossTenantIsolation(t *testing.T) {
	t.Parallel()

	_, _, _, _, h := setupRulesetTestEnv()

	// Create a root org ruleset as root admin.
	rec := doRulesetReq(t, h, http.MethodPost, "/v1/orgs/org_root/rulesets", "acme", "usr_root_admin", "", map[string]any{
		"name":          "Root Guard",
		"repo_selector": map[string]any{"match_all": true},
		"ref_selector":  map[string]any{"include": []string{"main"}},
		"rules":         []map[string]any{{"rule_type": "deletion", "params": map[string]any{}}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create root ruleset status = %d", rec.Code)
	}
	var created RulesetMutationResult
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	// 1. Unauthenticated request -> 401.
	if rec := doRulesetReq(t, h, http.MethodGet, "/v1/orgs/org_root/rulesets", "acme", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	// 2. Child-org admin / repo admin cannot create or edit root-org rulesets, even with spoofed X-Role header.
	req := httptest.NewRequest(http.MethodPatch, "/v1/orgs/org_root/rulesets/"+created.Ruleset.ID, bytes.NewBufferString(`{"name":"Hacked"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(rbac.ActorHeaderName, "usr_eng_admin")
	req.Header.Set("X-Role", "owner") // client-supplied role header must NEVER be trusted
	req.Header.Set("If-Match", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("child org admin editing root ruleset status = %d, want 403", w.Code)
	}

	// 3. Cross-tenant GET/DELETE isolation: tenant "other" cannot read or delete tenant "acme" ruleset.
	if rec := doRulesetReq(t, h, http.MethodGet, "/v1/repos/repo_pay/rulesets/"+created.Ruleset.ID, "other", "usr_other", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET status = %d, want 404", rec.Code)
	}

	// 4. Scope URL mismatch: reading an org ruleset through /v1/repos/{repo_id}/rulesets/{id} -> 404.
	if rec := doRulesetReq(t, h, http.MethodGet, "/v1/repos/repo_pay/rulesets/"+created.Ruleset.ID, "acme", "usr_repo_admin", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-scope GET status = %d, want 404", rec.Code)
	}
}

func TestBranchPolicyMigration_IdempotentAndCompatShimParity(t *testing.T) {
	t.Parallel()

	store, _, _, svc, h := setupRulesetTestEnv()
	ctx := tenant.WithTenant(context.Background(), "acme")

	// Seed a legacy branch_policy directly in store (simulating pre-migration row).
	legacy := &BranchPolicy{
		ID:                    "bp_legacy_1",
		TenantID:              "acme",
		RepoID:                "repo_pay",
		BranchPattern:         "main",
		RequireSignedCommits:  true,
		RequireLinearHistory:  true,
		RequiredApprovals:     2,
		RequiredChecks:        []RequiredCheck{{CheckName: "ci-build", AppID: "stravin-run"}},
		AllowTreeOIDReuse:     true,
		MergeQueueEnabled:     true,
		DefaultStackMergeMode: StackMergeModeFullStackAtomic,
		MaxBatchSize:          5,
		TimeoutSeconds:        1800,
		MaxInfraRetries:       2,
	}
	if err := NormalizeAndValidatePolicy(legacy); err != nil {
		t.Fatalf("normalize legacy: %v", err)
	}
	if err := store.UpsertBranchPolicy(ctx, legacy); err != nil {
		t.Fatalf("upsert legacy: %v", err)
	}

	// Run migration twice to verify strict idempotency.
	n1, err := svc.MigrateBranchPolicies(ctx)
	if err != nil || n1 != 1 {
		t.Fatalf("first MigrateBranchPolicies = (%d, %v), want (1, nil)", n1, err)
	}
	n2, err := svc.MigrateBranchPolicies(ctx)
	if err != nil || n2 != 0 {
		t.Fatalf("second MigrateBranchPolicies = (%d, %v), want (0, nil)", n2, err)
	}

	rs, err := store.GetRulesetBySourceBranchPolicy(ctx, "acme", "bp_legacy_1")
	if err != nil {
		t.Fatalf("GetRulesetBySourceBranchPolicy: %v", err)
	}
	if rs.Enforcement != EnforcementActive || len(rs.Rules) != 5 {
		t.Fatalf("migrated ruleset enforcement=%s rules=%d, want active & 5 rules", rs.Enforcement, len(rs.Rules))
	}

	// Verify compatibility shim PUT /v1/repos/{repo_id}/policies/{branch_pattern} and GET parity.
	rec := doRulesetReq(t, h, http.MethodPut, "/v1/repos/repo_pay/policies/release", "acme", "usr_repo_admin", "", map[string]any{
		"required_approvals":     3,
		"require_linear_history": true,
		"merge_queue_enabled":    true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("compat shim PUT status = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = doRulesetReq(t, h, http.MethodGet, "/v1/repos/repo_pay/policies/release", "acme", "usr_reader", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("compat shim GET status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Effective rules for refs/heads/release reflect the synced ruleset!
	rec = doRulesetReq(t, h, http.MethodGet, "/v1/repos/repo_pay/rulesets/effective?ref=refs/heads/release", "acme", "usr_reader", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("effective release status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var eff EffectiveRulesResult
	_ = json.Unmarshal(rec.Body.Bytes(), &eff)
	if len(eff.ApprovalRules) != 1 || eff.ApprovalRules[0].Params.MinApprovals != 3 || !eff.RequiredLinearHistory.Enabled || eff.MergeQueue == nil {
		t.Fatalf("compat shim synced ruleset mismatch in effective view: %+v", eff)
	}
}
