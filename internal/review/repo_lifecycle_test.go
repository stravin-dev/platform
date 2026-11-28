package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

func TestRepoLifecycle_CreatePersonalAndMultiMemberOrgAndRBAC(t *testing.T) {
	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("acme", "alice", true, map[string]string{
		"usr_alice": "owner",
	})
	authz.SetOrg("acme", "stravin-dev", false, map[string]string{
		"usr_alice": "owner",
		"usr_bob":   "maintainer",
		"usr_carol": "write",
		"usr_dave":  "read",
	})

	svc := NewService(store, WithOrgAuthorizer(authz))
	handler := NewHandler(svc)

	// 1. Personal-org owner creates repo -> 201 Created, owner_type = "user", clone_urls populated.
	body := `{"name":"dotfiles","description":"My configs","visibility":"public","license_spdx":"MIT","init_readme":true}`
	req := httptest.NewRequest(http.MethodPost, "/v1/orgs/alice/repos", strings.NewReader(body))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for personal org repo create, got %d: %s", rec.Code, rec.Body.String())
	}
	var created CreateRepositoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created repo: %v", err)
	}
	if created.OwnerType != RepoOwnerTypeUser || created.OwnerSlug != "alice" || created.Name != "dotfiles" {
		t.Fatalf("unexpected personal repo metadata: %+v", created.Repository)
	}
	if created.DefaultBranch != "main" || created.LicenseSPDX != "MIT" {
		t.Fatalf("unexpected defaults/license: %+v", created.Repository)
	}
	if created.CloneURLs.HTTPS != "https://stravin.local/alice/dotfiles.git" || created.CloneURLs.SSH != "git@stravin.local:alice/dotfiles.git" {
		t.Fatalf("unexpected clone_urls: %+v", created.CloneURLs)
	}

	// 2. Non-owner trying to create in Alice's personal org -> 403 Forbidden.
	req = httptest.NewRequest(http.MethodPost, "/v1/orgs/alice/repos", strings.NewReader(`{"name":"stolen"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_bob")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner in personal org, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Multi-member org maintainer creates repo -> 201 Created, owner_type = "org".
	req = httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(`{"name":"core_v2.0","visibility":"private","default_branch":"develop"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_bob")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for org maintainer repo create, got %d: %s", rec.Code, rec.Body.String())
	}
	var orgRepo CreateRepositoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &orgRepo); err != nil {
		t.Fatalf("unmarshal org repo: %v", err)
	}
	if orgRepo.OwnerType != RepoOwnerTypeOrg || orgRepo.OwnerSlug != "stravin-dev" || orgRepo.DefaultBranch != "develop" {
		t.Fatalf("unexpected org repo metadata: %+v", orgRepo.Repository)
	}

	// 4. Duplicate repo (tenant_id, owner_slug, name) -> 409 Conflict.
	req = httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(`{"name":"core_v2.0"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate repo, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Write/Read/Non-member roles in multi-member org -> 403 Forbidden.
	for _, actor := range []string{"usr_carol", "usr_dave", "usr_outsider"} {
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(`{"name":"nope"}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", actor)
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for actor %s, got %d: %s", actor, rec.Code, rec.Body.String())
		}
	}

	// 6. Invalid repo names and oversized description -> 400 Bad Request.
	invalidPayloads := []string{
		`{"name":""}`,
		`{"name":".hidden"}`,
		`{"name":"foo..bar"}`,
		`{"name":"` + strings.Repeat("a", 101) + `"}`,
		`{"name":"good","visibility":"secret"}`,
		`{"name":"good","description":"` + strings.Repeat("x", 501) + `"}`,
	}
	for _, p := range invalidPayloads {
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(p))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for payload %s, got %d: %s", p, rec.Code, rec.Body.String())
		}
	}

	// 7. Delete single repo: maintainer denied (403), owner succeeds (204), second delete -> 404.
	req = httptest.NewRequest(http.MethodDelete, "/v1/orgs/stravin-dev/repos/core_v2.0", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_bob")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for maintainer delete, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/v1/orgs/stravin-dev/repos/core_v2.0", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for owner delete, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/v1/orgs/stravin-dev/repos/core_v2.0", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rec.Code)
	}
}

func TestAuthOrgDeletedConsumer_CascadeDeletesOnlyTargetOrgAndTenant(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	consumer := NewAuthOrgConsumer(svc, nil)

	ctxAcme := tenant.WithTenant(context.Background(), "acme")
	ctxOther := tenant.WithTenant(context.Background(), "other")

	// Seed 2 repos in acme/doomed-org, 1 repo in acme/keep-org, and 1 repo in other/doomed-org.
	for _, in := range []UpsertRepositoryInput{
		{OwnerType: RepoOwnerTypeOrg, OwnerSlug: "doomed-org", Name: "alpha", Visibility: RepoVisibilityPublic},
		{OwnerType: RepoOwnerTypeOrg, OwnerSlug: "doomed-org", Name: "beta", Visibility: RepoVisibilityPrivate},
		{OwnerType: RepoOwnerTypeOrg, OwnerSlug: "keep-org", Name: "gamma", Visibility: RepoVisibilityPublic},
	} {
		if _, err := svc.UpsertRepository(ctxAcme, in); err != nil {
			t.Fatalf("seed acme repo: %v", err)
		}
	}
	if _, err := svc.UpsertRepository(ctxOther, UpsertRepositoryInput{
		OwnerType:  RepoOwnerTypeOrg,
		OwnerSlug:  "doomed-org",
		Name:       "other-tenant-repo",
		Visibility: RepoVisibilityPublic,
	}); err != nil {
		t.Fatalf("seed other tenant repo: %v", err)
	}

	payload, _ := json.Marshal(OrgDeletedPayload{
		TenantID:  "acme",
		OrgID:     "org_123",
		OrgSlug:   "doomed-org",
		DeletedBy: "usr_alice",
	})
	envBytes, _ := json.Marshal(events.Envelope{
		EventID:    "evt_1",
		EventType:  EventAuthOrgDeleted,
		TenantID:   "acme",
		ActorID:    "usr_alice",
		OccurredAt: time.Now().UTC(),
		Payload:    payload,
	})

	// Cross-tenant subject spoofing must be rejected with ErrTenantMismatch.
	if err := consumer.HandleMessage(context.Background(), "stravin.auth.evil.org.deleted", envBytes); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch on spoofed subject, got %v", err)
	}

	// Legitimate event deletes all acme/doomed-org repos and touches NOTHING else.
	if err := consumer.HandleMessage(context.Background(), "stravin.auth.acme.org.deleted", envBytes); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	doomedRepos, err := svc.ListRepositories(ctxAcme, ListReposFilter{OwnerSlug: "doomed-org"})
	if err != nil {
		t.Fatalf("ListRepositories doomed-org: %v", err)
	}
	if len(doomedRepos) != 0 {
		t.Fatalf("expected 0 repos in acme/doomed-org after cascade, got %d", len(doomedRepos))
	}

	keepRepos, err := svc.ListRepositories(ctxAcme, ListReposFilter{OwnerSlug: "keep-org"})
	if err != nil || len(keepRepos) != 1 || keepRepos[0].Name != "gamma" {
		t.Fatalf("expected acme/keep-org untouched, got %v (err=%v)", keepRepos, err)
	}

	otherTenantRepos, err := svc.ListRepositories(ctxOther, ListReposFilter{OwnerSlug: "doomed-org"})
	if err != nil || len(otherTenantRepos) != 1 || otherTenantRepos[0].Name != "other-tenant-repo" {
		t.Fatalf("expected other/doomed-org untouched, got %v (err=%v)", otherTenantRepos, err)
	}

	// Synchronous HTTP cascade endpoint also works cleanly.
	if _, err := svc.UpsertRepository(ctxAcme, UpsertRepositoryInput{
		OwnerType: RepoOwnerTypeOrg, OwnerSlug: "sync-org", Name: "repo1", Visibility: RepoVisibilityPublic,
	}); err != nil {
		t.Fatalf("seed sync-org: %v", err)
	}
	handler := NewHandler(svc)
	req := httptest.NewRequest(http.MethodDelete, "/v1/orgs/sync-org/repos", bytes.NewReader(nil))
	req.Header.Set(tenant.HeaderName, "acme")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on sync cascade, got %d: %s", rec.Code, rec.Body.String())
	}
	var cascadeResp struct {
		DeletedCount int `json:"deleted_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cascadeResp); err != nil || cascadeResp.DeletedCount != 1 {
		t.Fatalf("expected deleted_count=1, got %s (err=%v)", rec.Body.String(), err)
	}
}
