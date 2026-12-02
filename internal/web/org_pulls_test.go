package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/tenant"
)

func TestOrgPullRequestsRecursiveAndFailClosedRBAC(t *testing.T) {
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
		Email:    "alice@stravin.dev",
		Password: "alice-password-1234",
	})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	aliceLogin, err := authSvc.LoginWithPassword(ctx, "alice", "alice-password-1234", time.Hour)
	if err != nil {
		t.Fatalf("login alice: %v", err)
	}

	bob, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "bob",
		Email:    "bob@stravin.dev",
		Password: "bob-password-1234",
	})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	bobLogin, err := authSvc.LoginWithPassword(ctx, "bob", "bob-password-1234", time.Hour)
	if err != nil {
		t.Fatalf("login bob: %v", err)
	}
	_ = bob

	// Create 3-level nested org hierarchy: acme -> acme/eng -> acme/eng/core
	// plus an unrelated sibling org: acme-other (must NOT match prefix acme/)
	acmeOrg, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("create acme org: %v", err)
	}
	engOrg, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "eng",
		ParentPath:  acmeOrg.FullPath,
		DisplayName: "Acme Engineering",
	})
	if err != nil {
		t.Fatalf("create acme/eng org: %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "core",
		ParentPath:  engOrg.FullPath,
		DisplayName: "Acme Core",
	}); err != nil {
		t.Fatalf("create acme/eng/core org: %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "acme-other",
		DisplayName: "Other Corp",
	}); err != nil {
		t.Fatalf("create acme-other org: %v", err)
	}

	// Wire real stravin-review service
	reviewSvc := review.NewService(review.NewMemoryStore())
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewSrv.Close()

	mustUpsertRepo := func(owner, name string, vis review.RepoVisibility) *review.Repository {
		t.Helper()
		repo, upsertErr := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
			OwnerType:     review.RepoOwnerTypeOrg,
			OwnerSlug:     owner,
			Name:          name,
			Visibility:    vis,
			DefaultBranch: "main",
		})
		if upsertErr != nil {
			t.Fatalf("upsert repo %s/%s: %v", owner, name, upsertErr)
		}
		return repo
	}

	rootPub := mustUpsertRepo("acme", "docs", review.RepoVisibilityPublic)
	childPriv := mustUpsertRepo("acme/eng", "secret-api", review.RepoVisibilityPrivate)
	grandchildPub := mustUpsertRepo("acme/eng/core", "runtime", review.RepoVisibilityPublic)
	unrelatedPub := mustUpsertRepo("acme-other", "noise", review.RepoVisibilityPublic)

	mustOpenPR := func(repo *review.Repository, title, branch string) *review.PullRequest {
		t.Helper()
		pr, openErr := reviewSvc.OpenPR(ctx, review.OpenPRInput{
			RepoID:       repo.FullName,
			Title:        title,
			Description:  "desc for " + title,
			AuthorID:     alice.ID,
			SourceBranch: branch,
			TargetBranch: "main",
		})
		if openErr != nil {
			t.Fatalf("open PR %q: %v", title, openErr)
		}
		return pr
	}

	openRootPR := mustOpenPR(rootPub, "feat(docs): public guide", "feat/guide")
	rootLabels := []review.RepoLabel{
		{Name: "documentation", Color: "#0075ca", Description: "Docs updates"},
		{Name: "enhancement", Color: "#a2eeef"},
	}
	if _, err := reviewSvc.UpdatePR(ctx, openRootPR.ID, review.UpdatePRInput{
		ActorID: alice.ID,
		Labels:  &rootLabels,
	}); err != nil {
		t.Fatalf("update openRootPR labels: %v", err)
	}
	closedRootPR := mustOpenPR(rootPub, "chore(docs): old draft", "chore/old")
	if _, err := reviewSvc.ClosePR(ctx, closedRootPR.ID, alice.ID); err != nil {
		t.Fatalf("close PR: %v", err)
	}
	privChildPR := mustOpenPR(childPriv, "feat(api): secret endpoint", "feat/secret")
	mergedGrandchildPR := mustOpenPR(grandchildPub, "fix(runtime): memory leak", "fix/mem")
	if _, err := reviewSvc.MergePR(ctx, mergedGrandchildPR.ID, review.MergePRInput{ActorID: alice.ID}); err != nil {
		t.Fatalf("merge PR: %v", err)
	}
	_ = mustOpenPR(unrelatedPub, "feat(noise): should not appear", "feat/noise")

	h, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		DefaultTenantID:   tid,
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	doOrgPulls := func(orgPath, sessionCookie string) (int, web.OrgPullRequestsResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/"+orgPath+"/pulls", nil)
		if sessionCookie != "" {
			req.AddCookie(&http.Cookie{Name: web.SessionCookieName, Value: sessionCookie})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var payload web.OrgPullRequestsResponse
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode response: %v (body=%s)", err, rec.Body.String())
			}
		}
		return rec.Code, payload
	}

	t.Run("anonymous caller sees only public PRs across root and recursive sub-orgs (all states)", func(t *testing.T) {
		status, resp := doOrgPulls("acme", "")
		if status != http.StatusOK {
			t.Fatalf("expected 200, got %d", status)
		}
		gotTitles := make(map[string]bool)
		for _, pr := range resp.PullRequests {
			gotTitles[pr.Title] = true
			if pr.RepoFullName == "" || pr.OwnerSlug == "" || pr.RepoName == "" {
				t.Fatalf("expected full repo coordinates on PR %q, got full=%q owner=%q repo=%q",
					pr.Title, pr.RepoFullName, pr.OwnerSlug, pr.RepoName)
			}
		}
		if !gotTitles[openRootPR.Title] || !gotTitles[closedRootPR.Title] || !gotTitles[mergedGrandchildPR.Title] {
			t.Fatalf("expected open, closed, and merged public PRs across recursive sub-orgs; got %+v", gotTitles)
		}
		if gotTitles[privChildPR.Title] {
			t.Fatalf("RBAC LEAK: anonymous caller saw private sub-org PR %q", privChildPR.Title)
		}
		if len(resp.PullRequests) != 3 {
			t.Fatalf("expected 3 public PRs (excluding acme-other and private repo), got %d", len(resp.PullRequests))
		}
		var foundLabeled bool
		for _, pr := range resp.PullRequests {
			if pr.ID == openRootPR.ID {
				foundLabeled = true
				if len(pr.Labels) != 2 || pr.Labels[0].Name != "documentation" || pr.Labels[0].Color != "#0075ca" {
					t.Fatalf("expected org PR %q to preserve labels, got %+v", pr.Title, pr.Labels)
				}
			}
		}
		if !foundLabeled {
			t.Fatalf("openRootPR not returned in org pulls response")
		}
	})

	t.Run("unauthorized authenticated user cannot see private sub-org PRs", func(t *testing.T) {
		status, resp := doOrgPulls("acme", bobLogin.SessionSecret)
		if status != http.StatusOK {
			t.Fatalf("expected 200, got %d", status)
		}
		for _, pr := range resp.PullRequests {
			if pr.Title == privChildPR.Title {
				t.Fatalf("RBAC LEAK: unauthorized user bob saw private PR %q", pr.Title)
			}
		}
		if len(resp.PullRequests) != 3 {
			t.Fatalf("expected 3 public PRs for bob, got %d", len(resp.PullRequests))
		}
	})

	t.Run("authorized org owner sees both private and public PRs across recursive sub-orgs", func(t *testing.T) {
		status, resp := doOrgPulls("acme", aliceLogin.SessionSecret)
		if status != http.StatusOK {
			t.Fatalf("expected 200, got %d", status)
		}
		if len(resp.PullRequests) != 4 {
			t.Fatalf("expected 4 PRs (3 public + 1 private) for alice, got %d", len(resp.PullRequests))
		}
		if len(resp.Organizations) != 3 {
			t.Fatalf("expected 3 distinct organizations, got %v", resp.Organizations)
		}
		if len(resp.Repositories) != 3 {
			t.Fatalf("expected 3 distinct repositories, got %v", resp.Repositories)
		}
	})

	t.Run("nested URL-encoded sub-org path (acme%2Feng) scopes to eng and its grandchildren", func(t *testing.T) {
		status, resp := doOrgPulls("acme%2Feng", aliceLogin.SessionSecret)
		if status != http.StatusOK {
			t.Fatalf("expected 200, got %d", status)
		}
		if len(resp.PullRequests) != 2 {
			t.Fatalf("expected 2 PRs under acme/eng subtree, got %d", len(resp.PullRequests))
		}
		for _, pr := range resp.PullRequests {
			if pr.OwnerSlug != "acme/eng" && pr.OwnerSlug != "acme/eng/core" {
				t.Fatalf("unexpected PR owner %q outside acme/eng subtree", pr.OwnerSlug)
			}
		}
	})
}
