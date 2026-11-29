package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

func TestPublicCatalogAndRecentPullsHTTP(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	svc := NewService(store, nil, nil)
	svc.now = func() time.Time { return now }
	handler := NewHandler(svc)

	const tid = "t_dash"
	ctx := tenant.WithTenant(context.Background(), tid)

	pubOld, err := svc.UpsertRepository(ctx, UpsertRepositoryInput{
		OwnerType:   RepoOwnerTypeOrg,
		OwnerSlug:   "acme",
		Name:        "alpha",
		Description: "Alpha public library",
		Visibility:  RepoVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("upsert pubOld: %v", err)
	}

	now = now.Add(5 * time.Minute)
	privRepo, err := svc.UpsertRepository(ctx, UpsertRepositoryInput{
		OwnerType:   RepoOwnerTypeOrg,
		OwnerSlug:   "acme",
		Name:        "secret-vault",
		Description: "Private secrets",
		Visibility:  RepoVisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("upsert privRepo: %v", err)
	}

	now = now.Add(5 * time.Minute)
	pubNew, err := svc.UpsertRepository(ctx, UpsertRepositoryInput{
		OwnerType:   RepoOwnerTypeUser,
		OwnerSlug:   "alice",
		Name:        "zebra-tools",
		Description: "Zebra CLI utilities",
		Visibility:  RepoVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("upsert pubNew: %v", err)
	}

	// Open PRs on both public and private repos, plus a closed PR on a public repo.
	now = now.Add(1 * time.Minute)
	pubPR, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       pubOld.FullName,
		Title:        "Add public docs",
		AuthorID:     "u_alice",
		SourceBranch: "feat/docs",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open pubPR: %v", err)
	}

	now = now.Add(1 * time.Minute)
	privPR, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       privRepo.FullName,
		Title:        "Secret payroll fix",
		AuthorID:     "u_alice",
		SourceBranch: "fix/payroll",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open privPR: %v", err)
	}

	now = now.Add(1 * time.Minute)
	closedPR, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       pubNew.ID,
		Title:        "Closed public PR",
		AuthorID:     "u_alice",
		SourceBranch: "chore/old",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open closedPR: %v", err)
	}
	if _, err := svc.ClosePR(ctx, closedPR.ID, "u_alice"); err != nil {
		t.Fatalf("close PR: %v", err)
	}

	t.Run("GET /v1/catalog/repos/public filters out private repos and sorts by updated_at DESC", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/public?limit=50", nil)
		req.Header.Set(tenant.HeaderName, tid)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out struct {
			Repositories []*Repository `json:"repositories"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Repositories) != 2 {
			t.Fatalf("expected 2 public repos, got %d", len(out.Repositories))
		}
		if out.Repositories[0].FullName != "alice/zebra-tools" || out.Repositories[1].FullName != "acme/alpha" {
			t.Fatalf("unexpected order: %s, %s", out.Repositories[0].FullName, out.Repositories[1].FullName)
		}
		for _, r := range out.Repositories {
			if r.Visibility != RepoVisibilityPublic {
				t.Fatalf("leaked non-public repo: %s", r.FullName)
			}
		}

		// Filter with ?q=
		reqQ := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/public?q=zebra&limit=1", nil)
		reqQ.Header.Set(tenant.HeaderName, tid)
		recQ := httptest.NewRecorder()
		handler.ServeHTTP(recQ, reqQ)
		if recQ.Code != http.StatusOK {
			t.Fatalf("q status=%d", recQ.Code)
		}
		var outQ struct {
			Repositories []*Repository `json:"repositories"`
		}
		if err := json.Unmarshal(recQ.Body.Bytes(), &outQ); err != nil {
			t.Fatalf("unmarshal q: %v", err)
		}
		if len(outQ.Repositories) != 1 || outQ.Repositories[0].Name != "zebra-tools" {
			t.Fatalf("expected zebra-tools, got %+v", outQ.Repositories)
		}
	})

	t.Run("GET /v1/catalog/pulls/recent is fail-closed public-only for anonymous callers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/catalog/pulls/recent?limit=20", nil)
		req.Header.Set(tenant.HeaderName, tid)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out struct {
			PullRequests []*RecentPullRequest `json:"pull_requests"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.PullRequests) != 1 {
			t.Fatalf("expected 1 open public PR, got %d: %s", len(out.PullRequests), rec.Body.String())
		}
		got := out.PullRequests[0]
		if got.ID != pubPR.ID || got.RepoFullName != "acme/alpha" || got.OwnerSlug != "acme" || got.RepoName != "alpha" {
			t.Fatalf("unexpected PR: %+v", got)
		}
	})

	t.Run("GET /v1/catalog/pulls/recent returns accessible private PRs for authenticated callers with repo_ids", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/catalog/pulls/recent?limit=20&repo_ids="+privRepo.ID+","+pubOld.FullName, nil)
		req.Header.Set(tenant.HeaderName, tid)
		req.Header.Set("X-Stravin-Actor-ID", "u_alice")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out struct {
			PullRequests []*RecentPullRequest `json:"pull_requests"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.PullRequests) != 2 {
			t.Fatalf("expected 2 open PRs, got %d", len(out.PullRequests))
		}
		if out.PullRequests[0].ID != privPR.ID || out.PullRequests[1].ID != pubPR.ID {
			t.Fatalf("expected privPR then pubPR by updated_at DESC, got %s then %s", out.PullRequests[0].ID, out.PullRequests[1].ID)
		}
	})
}
