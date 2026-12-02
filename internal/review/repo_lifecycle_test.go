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

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

type failingInitGitData struct {
	*InMemoryGitDataClient
	initErr error
}

func (f *failingInitGitData) InitRepo(ctx context.Context, req *InitRepoRequest) (*InitRepoResponse, error) {
	if f.initErr != nil {
		return nil, f.initErr
	}
	return f.InMemoryGitDataClient.InitRepo(ctx, req)
}

func TestRepoLifecycle_InitReadmeAndLicensePopulatesOverviewAndReadme(t *testing.T) {
	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("default", "benwart", true, map[string]string{
		"usr_benwart": "owner",
	})
	gitData := NewInMemoryGitDataClient()
	svc := NewService(store, WithOrgAuthorizer(authz), WithGitDataClient(gitData))
	ctx := tenant.WithTenant(context.Background(), "default")

	created, err := svc.CreateRepository(ctx, "benwart", "usr_benwart", "", CreateRepositoryInput{
		Name:        "my-repo",
		Description: "Fast Git engine",
		Visibility:  RepoVisibilityPublic,
		LicenseSPDX: "Apache-2.0",
		InitReadme:  true,
	})
	if err != nil {
		t.Fatalf("CreateRepository() error: %v", err)
	}
	if created.FullName != "benwart/my-repo" {
		t.Fatalf("expected full_name benwart/my-repo, got %q", created.FullName)
	}

	overview, err := svc.GetRepoOverview(ctx, "benwart", "my-repo", "")
	if err != nil {
		t.Fatalf("GetRepoOverview() error: %v", err)
	}
	if overview.DefaultBranch != "main" || overview.TotalCommits != 1 || overview.LatestCommit == nil {
		t.Fatalf("expected initialized repo with 1 commit on main, got branch=%q commits=%d latest=%+v",
			overview.DefaultBranch, overview.TotalCommits, overview.LatestCommit)
	}
	if !overview.Readme.Present || overview.Readme.Path != "README.md" {
		t.Fatalf("expected README.md hint present, got %+v", overview.Readme)
	}
	if len(overview.Entries) != 2 {
		t.Fatalf("expected 2 root entries (LICENSE and README.md), got %+v", overview.Entries)
	}

	readme, err := svc.GetRepoReadme(ctx, "benwart", "my-repo", "")
	if err != nil {
		t.Fatalf("GetRepoReadme() error: %v", err)
	}
	if !strings.Contains(readme.RawMarkdown, "# my-repo") || !strings.Contains(readme.RawMarkdown, "Fast Git engine") {
		t.Fatalf("unexpected README markdown: %q", readme.RawMarkdown)
	}
	if !strings.Contains(readme.SanitizedHTML, "<h1>my-repo</h1>") {
		t.Fatalf("unexpected README HTML: %q", readme.SanitizedHTML)
	}

	// Verify InitRepo failure returns an error and rolls back the catalog record.
	failGitData := &failingInitGitData{
		InMemoryGitDataClient: NewInMemoryGitDataClient(),
		initErr:               errors.New("core unavailable"),
	}
	failSvc := NewService(store, WithOrgAuthorizer(authz), WithGitDataClient(failGitData))
	if _, err := failSvc.CreateRepository(ctx, "benwart", "usr_benwart", "", CreateRepositoryInput{
		Name:       "broken-init",
		InitReadme: true,
	}); err == nil {
		t.Fatalf("expected CreateRepository to fail when InitRepo fails")
	}
	if _, err := failSvc.GetRepository(ctx, "benwart", "broken-init"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected rolled-back repo not found, got %v", err)
	}

	// Verify codes.AlreadyExists from Core InitRepo is treated idempotently.
	alreadyGitData := &failingInitGitData{
		InMemoryGitDataClient: NewInMemoryGitDataClient(),
		initErr:               status.Error(codes.AlreadyExists, "already initialized"),
	}
	alreadySvc := NewService(store, WithOrgAuthorizer(authz), WithGitDataClient(alreadyGitData))
	if _, err := alreadySvc.CreateRepository(ctx, "benwart", "usr_benwart", "", CreateRepositoryInput{
		Name:       "already-in-core",
		InitReadme: true,
	}); err != nil {
		t.Fatalf("expected CreateRepository to ignore AlreadyExists from InitRepo, got %v", err)
	}
}

type capturingInitGitData struct {
	*InMemoryGitDataClient
	lastInit *InitRepoRequest
}

func (c *capturingInitGitData) InitRepo(ctx context.Context, req *InitRepoRequest) (*InitRepoResponse, error) {
	cp := *req
	c.lastInit = &cp
	return c.InMemoryGitDataClient.InitRepo(ctx, req)
}

func TestRepoLifecycle_InitRepoAuthorIdentity(t *testing.T) {
	t.Run("BFF headers populate username and email for personal and org repos", func(t *testing.T) {
		store := NewMemoryStore()
		authz := NewInMemoryOrgAuthorizer()
		authz.SetOrg("acme", "alice", true, map[string]string{"usr_01a2234b-9101-7634-83f7-392bd3c0018d": "owner"})
		authz.SetOrg("acme", "stravin-dev", false, map[string]string{"usr_01a2234b-9101-7634-83f7-392bd3c0018d": "owner"})

		gitData := &capturingInitGitData{InMemoryGitDataClient: NewInMemoryGitDataClient()}
		svc := NewService(store, WithOrgAuthorizer(authz), WithGitDataClient(gitData))
		handler := NewHandler(svc)

		// Personal org repo with X-Stravin-Username and X-Stravin-Email
		req := httptest.NewRequest(http.MethodPost, "/v1/orgs/alice/repos", strings.NewReader(`{"name":"notes","init_readme":true}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_01a2234b-9101-7634-83f7-392bd3c0018d")
		req.Header.Set("X-Stravin-Username", "alice")
		req.Header.Set("X-Stravin-Email", "alice@acme.test")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("personal repo: expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if gitData.lastInit == nil || gitData.lastInit.AuthorName != "alice" || gitData.lastInit.AuthorEmail != "alice@acme.test" {
			t.Fatalf("personal repo InitRepo author mismatch: got %+v", gitData.lastInit)
		}

		// Non-personal org repo with X-Stravin-Username and X-Stravin-Email
		gitData.lastInit = nil
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(`{"name":"core","init_readme":true}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_01a2234b-9101-7634-83f7-392bd3c0018d")
		req.Header.Set("X-Stravin-Username", "alice")
		req.Header.Set("X-Stravin-Email", "alice@acme.test")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("org repo: expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if gitData.lastInit == nil || gitData.lastInit.AuthorName != "alice" || gitData.lastInit.AuthorEmail != "alice@acme.test" {
			t.Fatalf("org repo InitRepo author mismatch: got %+v", gitData.lastInit)
		}

		// Non-personal org repo with username only -> noreply email using username (never usr_<uuid>)
		gitData.lastInit = nil
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(`{"name":"docs","init_readme":true}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_01a2234b-9101-7634-83f7-392bd3c0018d")
		req.Header.Set("X-Stravin-Username", "alice")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("org repo username-only: expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if gitData.lastInit == nil || gitData.lastInit.AuthorName != "alice" || gitData.lastInit.AuthorEmail != "alice@users.noreply.stravin.local" {
			t.Fatalf("org repo username-only InitRepo author mismatch: got %+v", gitData.lastInit)
		}
	})

	t.Run("direct API call resolves display name and email from stravin-auth", func(t *testing.T) {
		const principalID = "usr_01a2234b-9101-7634-83f7-392bd3c0018d"
		authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/orgs/stravin-dev":
				writeJSON(w, http.StatusOK, map[string]any{
					"id":          "org_stravin",
					"slug":        "stravin-dev",
					"is_personal": false,
				})
			case "/v1/orgs/stravin-dev/members":
				writeJSON(w, http.StatusOK, map[string]any{
					"members": []map[string]any{
						{
							"principal_id": principalID,
							"username":     "benwart",
							"display_name": "Ben Wart",
							"role":         "owner",
						},
					},
				})
			case "/v1/auth/principals/" + principalID:
				writeJSON(w, http.StatusOK, map[string]any{
					"id":       principalID,
					"username": "benwart",
					"email":    "ben@stravin.dev",
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer authSrv.Close()

		store := NewMemoryStore()
		gitData := &capturingInitGitData{InMemoryGitDataClient: NewInMemoryGitDataClient()}
		svc := NewService(
			store,
			WithOrgAuthorizer(&HTTPOrgAuthorizer{BaseURL: authSrv.URL, Client: authSrv.Client()}),
			WithGitDataClient(gitData),
		)
		handler := NewHandler(svc)

		// Direct API call without X-Stravin-Username or X-Stravin-Email headers.
		req := httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(`{"name":"platform","init_readme":true}`))
		req.Header.Set(tenant.HeaderName, "default")
		req.Header.Set("X-Stravin-Actor-ID", principalID)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("direct API org repo: expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if gitData.lastInit == nil || gitData.lastInit.AuthorName != "Ben Wart" || gitData.lastInit.AuthorEmail != "ben@stravin.dev" {
			t.Fatalf("direct API InitRepo author mismatch: got %+v", gitData.lastInit)
		}
	})

	t.Run("fallback avoids raw principal ID and ignores JSON body spoofing", func(t *testing.T) {
		store := NewMemoryStore()
		authz := NewInMemoryOrgAuthorizer()
		authz.SetOrg("acme", "stravin-dev", false, map[string]string{"usr_01a2234b-9101-7634-83f7-392bd3c0018d": "owner"})
		authz.SetOrg("acme", "alice", true, map[string]string{"usr_01a2234b-9101-7634-83f7-392bd3c0018d": "owner"})

		gitData := &capturingInitGitData{InMemoryGitDataClient: NewInMemoryGitDataClient()}
		svc := NewService(store, WithOrgAuthorizer(authz), WithGitDataClient(gitData))
		handler := NewHandler(svc)

		// No identity headers + spoofed JSON fields -> non-personal org falls back to "Stravin" (never usr_<uuid>).
		body := `{"name":"fallback-org","init_readme":true,"caller_username":"spoof","caller_email":"spoof@evil.test"}`
		req := httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(body))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_01a2234b-9101-7634-83f7-392bd3c0018d")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("fallback org repo: expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if gitData.lastInit == nil || gitData.lastInit.AuthorName != "Stravin" || gitData.lastInit.AuthorEmail != "stravin@users.noreply.stravin.local" {
			t.Fatalf("expected Stravin fallback without usr_ ID, got %+v", gitData.lastInit)
		}

		// Personal org without headers falls back to orgSlug.
		gitData.lastInit = nil
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/alice/repos", strings.NewReader(`{"name":"fallback-personal","init_readme":true}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_01a2234b-9101-7634-83f7-392bd3c0018d")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("fallback personal repo: expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if gitData.lastInit == nil || gitData.lastInit.AuthorName != "alice" || gitData.lastInit.AuthorEmail != "alice@users.noreply.stravin.local" {
			t.Fatalf("expected personal orgSlug fallback, got %+v", gitData.lastInit)
		}
	})
}

func TestCreateRepository_SubOrgCollisionAndFailClosed(t *testing.T) {
	t.Run("in-memory authorizer blocks repo colliding with sibling sub-org", func(t *testing.T) {
		store := NewMemoryStore()
		authz := NewInMemoryOrgAuthorizer()
		authz.SetOrg("acme", "acme", false, map[string]string{"usr_alice": "owner"})
		authz.SetOrg("acme", "acme/eng", false, map[string]string{"usr_alice": "owner"})

		svc := NewService(store, WithOrgAuthorizer(authz))
		handler := NewHandler(svc)

		req := httptest.NewRequest(http.MethodPost, "/v1/orgs/acme/repos", strings.NewReader(`{"name":"eng"}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 Conflict when sibling sub-org exists, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "sub-organization") {
			t.Fatalf("expected clear collision error message, got %s", rec.Body.String())
		}

		// Non-colliding sibling repo succeeds.
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/acme/repos", strings.NewReader(`{"name":"api"}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 Created for non-colliding repo, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("HTTPOrgAuthorizer rejects collision and fails closed on auth 5xx", func(t *testing.T) {
		resolveStatus := http.StatusOK
		authServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/orgs/acme":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"org_acme","slug":"acme","is_personal":false}`))
			case "/v1/orgs/acme/members":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"members":[{"principal_id":"usr_alice","username":"alice","role":"owner"}]}`))
			case "/v1/orgs/resolve":
				w.WriteHeader(resolveStatus)
				if resolveStatus == http.StatusOK {
					_, _ = w.Write([]byte(`{"canonical_path":"acme/eng","redirect":false}`))
				}
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer authServer.Close()

		store := NewMemoryStore()
		svc := NewService(store, WithOrgAuthorizer(&HTTPOrgAuthorizer{
			BaseURL: authServer.URL,
			Client:  authServer.Client(),
		}))
		handler := NewHandler(svc)

		// 1. Sub-org (or redirect alias) exists -> 409 Conflict.
		req := httptest.NewRequest(http.MethodPost, "/v1/orgs/acme/repos", strings.NewReader(`{"name":"eng"}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 Conflict from HTTPOrgAuthorizer, got %d: %s", rec.Code, rec.Body.String())
		}

		// 2. stravin-auth returns 503 -> fail closed (must NOT create repo).
		resolveStatus = http.StatusServiceUnavailable
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/acme/repos", strings.NewReader(`{"name":"eng"}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusCreated || rec.Code == http.StatusOK {
			t.Fatalf("expected fail-closed error on auth 503, got %d: %s", rec.Code, rec.Body.String())
		}
		if _, err := store.GetRepositoryByOwnerName(context.Background(), "acme", "acme", "eng"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected repo not to be created on auth 503, err=%v", err)
		}

		// 3. stravin-auth returns 404 -> creation succeeds.
		resolveStatus = http.StatusNotFound
		req = httptest.NewRequest(http.MethodPost, "/v1/orgs/acme/repos", strings.NewReader(`{"name":"eng"}`))
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 Created when resolve returns 404, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestRepoLifecycle_UpdateDescriptionAndVisibility(t *testing.T) {
	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("acme", "alice", true, map[string]string{
		"usr_alice": "owner",
	})
	authz.SetOrg("acme", "stravin-dev", false, map[string]string{
		"usr_alice": "owner",
		"usr_bob":   "maintainer",
	})
	svc := NewService(store, WithOrgAuthorizer(authz))
	handler := NewHandler(svc)

	// Create org and personal repositories with initial descriptions.
	req := httptest.NewRequest(http.MethodPost, "/v1/orgs/stravin-dev/repos", strings.NewReader(`{"name":"platform","description":"Initial platform desc","visibility":"private"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org repo = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/orgs/alice/repos", strings.NewReader(`{"name":"notes","description":"Personal notes","visibility":"public"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create personal repo = %d: %s", rec.Code, rec.Body.String())
	}

	// Maintainer cannot PATCH org repo (403).
	req = httptest.NewRequest(http.MethodPatch, "/v1/orgs/stravin-dev/repos/platform", strings.NewReader(`{"description":"Blocked"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_bob")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("maintainer PATCH = %d, want 403", rec.Code)
	}

	// Oversized description -> 400.
	req = httptest.NewRequest(http.MethodPatch, "/v1/orgs/stravin-dev/repos/platform", strings.NewReader(`{"description":"`+strings.Repeat("x", 501)+`"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized description PATCH = %d, want 400", rec.Code)
	}

	// Owner updates description (trimmed) and visibility.
	req = httptest.NewRequest(http.MethodPatch, "/v1/orgs/stravin-dev/repos/platform", strings.NewReader(`{"description":"  Updated platform desc  ","visibility":"public"}`))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	var updated Repository
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal PATCH response: %v", err)
	}
	if updated.Description != "Updated platform desc" || updated.Visibility != RepoVisibilityPublic {
		t.Fatalf("unexpected PATCH response: %+v", updated)
	}

	// GET org repos and user repos both include description.
	req = httptest.NewRequest(http.MethodGet, "/v1/orgs/stravin-dev/repos", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET org repos = %d: %s", rec.Code, rec.Body.String())
	}
	var orgList struct {
		Repositories []Repository `json:"repositories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &orgList); err != nil {
		t.Fatalf("unmarshal org repos: %v", err)
	}
	if len(orgList.Repositories) != 1 || orgList.Repositories[0].Description != "Updated platform desc" {
		t.Fatalf("org repos missing updated description: %+v", orgList.Repositories)
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/users/alice/repos", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET user repos = %d: %s", rec.Code, rec.Body.String())
	}
	var userList struct {
		Repositories []Repository `json:"repositories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &userList); err != nil {
		t.Fatalf("unmarshal user repos: %v", err)
	}
	if len(userList.Repositories) != 1 || userList.Repositories[0].Description != "Personal notes" {
		t.Fatalf("user repos missing description: %+v", userList.Repositories)
	}
}

func TestUpdateRepository_RoundTripPersistenceAndSubOrg(t *testing.T) {
	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("acme", "acme", false, map[string]string{
		"usr_owner": "owner",
		"usr_read":  "read",
	})
	authz.SetOrg("acme", "acme/eng", false, map[string]string{
		"usr_owner": "owner",
	})

	svc := NewService(store, WithOrgAuthorizer(authz))
	handler := NewHandler(svc)

	// 1. Create a nested sub-org repository
	createReq := httptest.NewRequest(http.MethodPost, "/v1/orgs/acme%2Feng/repos", strings.NewReader(`{"name":"payments","description":"initial","visibility":"private"}`))
	createReq.Header.Set(tenant.HeaderName, "acme")
	createReq.Header.Set("X-Stravin-Actor-ID", "usr_owner")
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create sub-org repo: got %d (%s)", createRec.Code, createRec.Body.String())
	}

	// 2. PATCH description, visibility (internal), default_branch, and settings (section 1)
	patchReq := httptest.NewRequest(http.MethodPatch, "/v1/orgs/acme%2Feng/repos/payments", strings.NewReader(`{
		"description":"Persisted sub-org description",
		"visibility":"internal",
		"default_branch":"refs/heads/trunk",
		"settings":{"is_template":true,"features":{"issues":false,"pullRequests":true,"actions":true,"mergeQueue":true}}
	}`))
	patchReq.Header.Set(tenant.HeaderName, "acme")
	patchReq.Header.Set("X-Stravin-Actor-ID", "usr_owner")
	patchRec := httptest.NewRecorder()
	handler.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch repo: got %d (%s)", patchRec.Code, patchRec.Body.String())
	}

	// 3. Second PATCH merges additional settings without clobbering existing keys
	patch2Req := httptest.NewRequest(http.MethodPatch, "/v1/orgs/acme%2Feng/repos/payments", strings.NewReader(`{
		"settings":{"archived":true,"actions":{"policy":"local_only","workflowPermissions":"read-write","retentionDays":30}}
	}`))
	patch2Req.Header.Set(tenant.HeaderName, "acme")
	patch2Req.Header.Set("X-Stravin-Actor-ID", "usr_owner")
	patch2Rec := httptest.NewRecorder()
	handler.ServeHTTP(patch2Rec, patch2Req)
	if patch2Rec.Code != http.StatusOK {
		t.Fatalf("patch repo #2: got %d (%s)", patch2Rec.Code, patch2Rec.Body.String())
	}

	// 4. Reload via GET catalog overview and assert all persisted fields
	getReq := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/acme%2Feng/payments/overview", nil)
	getReq.Header.Set(tenant.HeaderName, "acme")
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get overview: got %d (%s)", getRec.Code, getRec.Body.String())
	}
	var overview RepoOverviewResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if overview.Repository == nil {
		t.Fatalf("expected repository in overview")
	}
	if overview.Repository.Description != "Persisted sub-org description" {
		t.Fatalf("description = %q, want %q", overview.Repository.Description, "Persisted sub-org description")
	}
	if overview.Repository.Visibility != RepoVisibilityInternal {
		t.Fatalf("visibility = %q, want internal", overview.Repository.Visibility)
	}
	if overview.Repository.DefaultBranch != "trunk" {
		t.Fatalf("default_branch = %q, want trunk", overview.Repository.DefaultBranch)
	}
	if overview.Repository.Settings["is_template"] != true {
		t.Fatalf("expected settings.is_template=true to survive second patch, got %#v", overview.Repository.Settings)
	}
	if overview.Repository.Settings["archived"] != true {
		t.Fatalf("expected settings.archived=true, got %#v", overview.Repository.Settings)
	}

	// 5. Rename repository and verify reload at new name
	renameReq := httptest.NewRequest(http.MethodPatch, "/v1/orgs/acme%2Feng/repos/payments", strings.NewReader(`{"name":"payments-v2"}`))
	renameReq.Header.Set(tenant.HeaderName, "acme")
	renameReq.Header.Set("X-Stravin-Actor-ID", "usr_owner")
	renameRec := httptest.NewRecorder()
	handler.ServeHTTP(renameRec, renameReq)
	if renameRec.Code != http.StatusOK {
		t.Fatalf("rename repo: got %d (%s)", renameRec.Code, renameRec.Body.String())
	}
	reloaded, err := store.GetRepositoryByOwnerName(context.Background(), "acme", "acme/eng", "payments-v2")
	if err != nil {
		t.Fatalf("reload renamed repo: %v", err)
	}
	if reloaded.FullName != "acme/eng/payments-v2" || reloaded.Description != "Persisted sub-org description" {
		t.Fatalf("unexpected renamed repo: %+v", reloaded)
	}

	// 6. Unauthorized caller -> 403
	unauthReq := httptest.NewRequest(http.MethodPatch, "/v1/orgs/acme%2Feng/repos/payments-v2", strings.NewReader(`{"description":"blocked"}`))
	unauthReq.Header.Set(tenant.HeaderName, "acme")
	unauthReq.Header.Set("X-Stravin-Actor-ID", "usr_read")
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin caller, got %d", unauthRec.Code)
	}
}
