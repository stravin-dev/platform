package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func seedTagDeleteRepo(t *testing.T, store *MemoryStore, gd *InMemoryGitDataClient, tenantID, ownerSlug, name, coreTenant, coreRepo string, tags ...string) {
	t.Helper()
	seedBranchDeleteRepo(t, store, gd, tenantID, ownerSlug, name, coreTenant, coreRepo, "v1.0.0")
	gd.mu.Lock()
	defer gd.mu.Unlock()
	repo := gd.repos[coreTenant+"/"+coreRepo]
	for _, tag := range tags {
		repo.refs = append(repo.refs, RefEntry{
			Name:      "refs/tags/" + tag,
			ShortName: tag,
			TargetOID: shortHexHash("tag", tag),
			Kind:      "tag",
		})
	}
}

func TestHTTPDeleteTag_TopLevelNestedSlashInvalidAndRBAC(t *testing.T) {
	store := NewMemoryStore()
	memGD := NewInMemoryGitDataClient()
	spyGD := &spyDeleteGitDataClient{InMemoryGitDataClient: memGD}
	checker := &mapRBACChecker{
		allowed: map[string]bool{
			"writer|hello/bar|" + rbac.RoleWrite:       true,
			"writer|hello/world/bar|" + rbac.RoleWrite: true,
		},
	}

	seedTagDeleteRepo(t, store, memGD, "default", "hello", "bar", "root_t", "core_bar", "v1.0.0", "release/v1.0.0")
	seedTagDeleteRepo(t, store, memGD, "default", "hello/world", "bar", "root_t", "core_nested_bar", "release/v1.0.0")

	svc := NewService(store, WithGitDataClient(spyGD))
	handler := NewHandler(svc, WithRBACChecker(checker))

	sendDelete := func(rawTarget, actor string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, rawTarget, nil)
		req.Header.Set(tenant.HeaderName, "default")
		req.Header.Set(rbac.ActorHeaderName, actor)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Top-level repo (hello%2Fbar) + tag v1.0.0 deletes refs/tags/v1.0.0 without touching branch v1.0.0.
	rec := sendDelete("/v1/repos/hello%2Fbar/tags/v1.0.0", "writer")
	if rec.Code != http.StatusOK {
		t.Fatalf("top-level tag delete status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var delResp DeleteRefResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &delResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !delResp.Deleted || delResp.RefName != "refs/tags/v1.0.0" {
		t.Fatalf("unexpected delete response: %+v", delResp)
	}
	if len(spyGD.calls) != 1 || spyGD.calls[0].TenantID != "root_t" || spyGD.calls[0].RepoID != "core_bar" || spyGD.calls[0].RefName != "refs/tags/v1.0.0" {
		t.Fatalf("unexpected DeleteRef call: %+v", spyGD.calls)
	}
	// Verify branch refs/heads/v1.0.0 still exists.
	listed, err := memGD.ListRefs(tenant.WithTenant(context.Background(), "root_t"), &ListRefsRequest{TenantID: "root_t", RepoID: "core_bar"})
	if err != nil {
		t.Fatalf("ListRefs: %v", err)
	}
	foundBranch := false
	for _, r := range listed.Refs {
		if r.Name == "refs/heads/v1.0.0" {
			foundBranch = true
		}
		if r.Name == "refs/tags/v1.0.0" {
			t.Fatalf("tag refs/tags/v1.0.0 should have been deleted")
		}
	}
	if !foundBranch {
		t.Fatalf("expected branch refs/heads/v1.0.0 to remain untouched")
	}

	// 2. Top-level repo + slashed tag (release/v1.0.0) succeeds.
	rec = sendDelete("/v1/repos/hello%2Fbar/tags/release/v1.0.0", "writer")
	if rec.Code != http.StatusOK {
		t.Fatalf("slashed tag delete status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if len(spyGD.calls) != 2 || spyGD.calls[1].RefName != "refs/tags/release/v1.0.0" {
		t.Fatalf("unexpected slashed DeleteRef call: %+v", spyGD.calls)
	}

	// 3. Nested org repo (hello%2Fworld%2Fbar) + slashed tag (release/v1.0.0) resolves catalog CoreKeys().
	rec = sendDelete("/v1/repos/hello%2Fworld%2Fbar/tags/release/v1.0.0", "writer")
	if rec.Code != http.StatusOK {
		t.Fatalf("nested tag delete status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if len(spyGD.calls) != 3 || spyGD.calls[2].TenantID != "root_t" || spyGD.calls[2].RepoID != "core_nested_bar" || spyGD.calls[2].RefName != "refs/tags/release/v1.0.0" {
		t.Fatalf("unexpected nested DeleteRef call: %+v", spyGD.calls)
	}

	// 4. Invalid tags are rejected with 400 Bad Request without calling Core.
	beforeCalls := len(spyGD.calls)
	for _, invalid := range []string{"bad..tag", "refs/heads/main", "bad~1", "bad.lock"} {
		rec = sendDelete("/v1/repos/hello%2Fbar/tags/"+invalid, "writer")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid tag %q status = %d body=%s, want 400", invalid, rec.Code, rec.Body.String())
		}
	}
	if len(spyGD.calls) != beforeCalls {
		t.Fatalf("Core DeleteRef should not be called for invalid tags")
	}

	// 5. Unauthorized caller (outsider without RoleWrite) is rejected with 403 Forbidden.
	rec = sendDelete("/v1/repos/hello%2Fbar/tags/v1.0.0", "outsider")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider tag delete status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}
}
