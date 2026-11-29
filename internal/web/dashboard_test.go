package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/tenant"
)

func TestDashboardAndAnonymousPublicRepoAccess(t *testing.T) {
	t.Parallel()

	const tid = "default"
	ctx := tenant.WithTenant(context.Background(), tid)

	// Wire real stravin-auth service
	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store: auth.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authSrv.Close()

	alice, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice.private@stravin.dev",
		Password: "alice-password-1234",
	})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	loginRes, err := authSvc.LoginWithPassword(ctx, "alice", "alice-password-1234", time.Hour)
	if err != nil {
		t.Fatalf("login alice: %v", err)
	}

	acmeOrg, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
		Description: "Public engineering org",
	})
	if err != nil {
		t.Fatalf("create acme org: %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "platform",
		ParentPath:  acmeOrg.FullPath,
		DisplayName: "Acme Platform",
	}); err != nil {
		t.Fatalf("create nested org: %v", err)
	}

	// Wire real stravin-review service with stubCoreGitData so code browser endpoints work end-to-end.
	gitData := &stubCoreGitData{
		refs: &review.ListRefsResponse{
			DefaultBranch: "main",
			HeadOID:       "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			BranchCount:   1,
			Refs:          []review.RefEntry{{Name: "refs/heads/main", ShortName: "main", Kind: "branch", TargetOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", IsDefault: true}},
		},
		log: &review.GetCommitLogResponse{
			TotalCommits: 1,
			Commits: []review.CommitEntry{
				{
					OID:           "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					ShortOID:      "aaaaaaa",
					AuthorName:    "Alice",
					AuthorEmail:   "alice@example.com",
					AuthorTime:    time.Now().UTC().Format(time.RFC3339),
					CommitterName: "Alice",
					CommitterTime: time.Now().UTC().Format(time.RFC3339),
					Subject:       "Initial commit",
				},
			},
		},
		trees: map[string]*review.ListTreeResponse{
			"": {
				Entries: []review.TreeEntry{
					{Name: "README.md", Path: "README.md", Mode: "100644", Type: "blob", OID: "1111111111111111111111111111111111111111", SizeBytes: 12},
				},
			},
		},
		blobs: map[string][]byte{
			"1111111111111111111111111111111111111111": []byte("# Public SDK"),
		},
	}
	reviewSvc := review.NewService(review.NewMemoryStore(), review.WithGitDataClient(gitData))
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewSrv.Close()

	pubRepo, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "acme",
		Name:          "public-sdk",
		Description:   "Public SDK",
		Visibility:    review.RepoVisibilityPublic,
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("upsert pubRepo: %v", err)
	}
	privRepo, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "acme",
		Name:          "private-core",
		Description:   "Top secret core",
		Visibility:    review.RepoVisibilityPrivate,
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("upsert privRepo: %v", err)
	}
	personalPrivRepo, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:     review.RepoOwnerTypeUser,
		OwnerSlug:     "alice",
		Name:          "notes",
		Description:   "Alice private notes",
		Visibility:    review.RepoVisibilityPrivate,
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("upsert personalPrivRepo: %v", err)
	}
	// Grant Alice read access to her private repos via RBAC.
	if _, err := authSvc.SetRoleBinding(ctx, alice.ID, privRepo.FullName, auth.RoleAdmin); err != nil {
		t.Fatalf("bind privRepo: %v", err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, alice.ID, personalPrivRepo.FullName, auth.RoleOwner); err != nil {
		t.Fatalf("bind personalPrivRepo: %v", err)
	}

	// Open PRs on public-sdk and private-core
	if _, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       pubRepo.FullName,
		Title:        "Public SDK v2",
		AuthorID:     alice.ID,
		SourceBranch: "feat/v2",
		TargetBranch: "main",
	}); err != nil {
		t.Fatalf("open public PR: %v", err)
	}
	if _, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       privRepo.FullName,
		Title:        "Confidential roadmap",
		AuthorID:     alice.ID,
		SourceBranch: "feat/secret",
		TargetBranch: "main",
	}); err != nil {
		t.Fatalf("open private PR: %v", err)
	}

	bff, err := web.NewHandler(web.Config{
		DefaultTenantID:   tid,
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
	})
	if err != nil {
		t.Fatalf("new web handler: %v", err)
	}

	t.Run("Anonymous GET /api/v1/dashboard returns strictly public data with zero private leaks", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil)
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		raw := rec.Body.String()
		for _, forbidden := range []string{"private-core", "Confidential roadmap", "alice.private@stravin.dev", "Alice private notes"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("anonymous dashboard leaked %q in body: %s", forbidden, raw)
			}
		}

		var dash web.DashboardResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if dash.Authenticated {
			t.Fatalf("expected authenticated=false")
		}
		if len(dash.Repositories) != 1 || dash.Repositories[0].FullName != "acme/public-sdk" {
			t.Fatalf("expected only acme/public-sdk, got %+v", dash.Repositories)
		}
		if len(dash.PullRequests) != 1 || dash.PullRequests[0].Title != "Public SDK v2" {
			t.Fatalf("expected only Public SDK v2 PR, got %+v", dash.PullRequests)
		}
		if len(dash.Organizations) != 0 {
			t.Fatalf("expected empty caller organizations for visitor, got %+v", dash.Organizations)
		}
		if len(dash.PublicOrganizations) == 0 || len(dash.PublicUsers) != 1 {
			t.Fatalf("expected public orgs and users, got orgs=%d users=%d", len(dash.PublicOrganizations), len(dash.PublicUsers))
		}
	})

	t.Run("Authenticated GET /api/v1/dashboard aggregates personal + org repos and PRs", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil)
		req.AddCookie(&http.Cookie{Name: web.SessionCookieName, Value: loginRes.SessionSecret})
		req.AddCookie(&http.Cookie{Name: web.TenantCookieName, Value: tid})
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var dash web.DashboardResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !dash.Authenticated {
			t.Fatalf("expected authenticated=true")
		}
		if len(dash.Repositories) != 3 {
			t.Fatalf("expected 3 accessible repos (public-sdk, private-core, alice/notes), got %d", len(dash.Repositories))
		}
		if len(dash.PullRequests) != 2 {
			t.Fatalf("expected 2 open PRs across accessible repos, got %d", len(dash.PullRequests))
		}
		if len(dash.Organizations) != 2 {
			t.Fatalf("expected 2 orgs (acme + acme/platform), got %d", len(dash.Organizations))
		}
		if len(dash.PublicRepositories) != 1 {
			t.Fatalf("expected 1 public discovery repo, got %d", len(dash.PublicRepositories))
		}
	})

	t.Run("Anonymous public repo access works across overview, refs, tree, blob, readme, commits, and pulls while private stays fail-closed", func(t *testing.T) {
		publicEndpoints := []string{
			"/api/v1/repos/acme/public-sdk/overview",
			"/api/v1/repos/acme/public-sdk/refs",
			"/api/v1/repos/acme/public-sdk/tree?ref=main",
			"/api/v1/repos/acme/public-sdk/blob?ref=main&path=README.md",
			"/api/v1/repos/acme/public-sdk/readme?ref=main",
			"/api/v1/repos/acme/public-sdk/commits?ref=main",
			"/api/v1/review/v1/repos/public-sdk/pulls",
		}
		for _, ep := range publicEndpoints {
			req := httptest.NewRequest(http.MethodGet, ep, nil)
			rec := httptest.NewRecorder()
			bff.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("anonymous GET %s: status=%d body=%s", ep, rec.Code, rec.Body.String())
			}
		}

		// Private repo overview -> 404 (fail-closed)
		reqPrivOverview := httptest.NewRequest(http.MethodGet, "/api/v1/repos/acme/private-core/overview", nil)
		recPrivOverview := httptest.NewRecorder()
		bff.ServeHTTP(recPrivOverview, reqPrivOverview)
		if recPrivOverview.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for anonymous private overview, got %d", recPrivOverview.Code)
		}

		// Private repo pulls -> 401 (fail-closed)
		reqPrivPulls := httptest.NewRequest(http.MethodGet, "/api/v1/review/v1/repos/private-core/pulls", nil)
		recPrivPulls := httptest.NewRecorder()
		bff.ServeHTTP(recPrivPulls, reqPrivPulls)
		if recPrivPulls.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for anonymous private pulls, got %d", recPrivPulls.Code)
		}
	})
}
