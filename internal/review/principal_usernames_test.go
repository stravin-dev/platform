package review_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

func TestHTTPPrincipalUsernameResolutionAndNoEmailLeak(t *testing.T) {
	const (
		tenantID   = "t_review_usernames"
		authorID   = "usr_01a2234b-9101-7634-83f7-392bd3c0018d"
		reviewerID = "usr_01a2234b-9101-7634-83f7-392bd3c00999"
		secretMail = "private-secret@example.com"
	)

	var lookups atomic.Int64
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(tenant.HeaderName) != tenantID {
			http.Error(w, "missing tenant", http.StatusBadRequest)
			return
		}
		lookups.Add(1)
		switch r.URL.Path {
		case "/v1/auth/principals/" + authorID:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           authorID,
				"username":     "test",
				"display_name": "Test User",
				"email":        secretMail,
			})
		case "/v1/auth/principals/" + reviewerID:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           reviewerID,
				"username":     "reviewer1",
				"display_name": "Reviewer One",
				"email":        "reviewer-" + secretMail,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer authSrv.Close()

	store := review.NewMemoryStore()
	svc := review.NewService(
		store,
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{
			BaseURL: authSrv.URL,
			Client:  authSrv.Client(),
		}),
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)

	_, err := svc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "hello",
		Name:       "bar",
		Visibility: review.RepoVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	// Seed legacy rows directly in store (as existing Postgres rows without username).
	pr1, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       "hello/bar",
		Title:        "Legacy PR 1",
		AuthorID:     authorID,
		SourceBranch: "feat/one",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR 1: %v", err)
	}
	if pr1.AuthorUsername != "test" {
		t.Fatalf("OpenPR AuthorUsername = %q, want %q", pr1.AuthorUsername, "test")
	}

	_, err = svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       "hello/bar",
		Title:        "Legacy PR 2",
		AuthorID:     authorID,
		SourceBranch: "feat/two",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR 2: %v", err)
	}
	_, err = svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       "hello/bar",
		Title:        "Non-usr PR",
		AuthorID:     "legacy-plain-name",
		SourceBranch: "feat/three",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR 3: %v", err)
	}

	if _, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr1.ID,
		ReviewerID:    reviewerID,
		Decision:      review.ReviewDecisionApproved,
		Summary:       "LGTM",
	}); err != nil {
		t.Fatalf("SubmitReview: %v", err)
	}
	if _, err := svc.CreateInlineComment(ctx, review.CreateInlineCommentInput{
		PullRequestID: pr1.ID,
		AuthorID:      authorID,
		FilePath:      "main.go",
		LineNumber:    10,
		Body:          "Looks clean",
	}); err != nil {
		t.Fatalf("CreateInlineComment: %v", err)
	}

	// Reset counter to verify cache & deduplication on fresh service with same store.
	lookups.Store(0)
	freshSvc := review.NewService(
		store,
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{
			BaseURL: authSrv.URL,
			Client:  authSrv.Client(),
		}),
	)
	handler := review.NewHandler(freshSvc)

	doGet := func(path string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(tenant.HeaderName, tenantID)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200; body=%s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if strings.Contains(body, secretMail) || strings.Contains(body, `"email"`) {
			t.Fatalf("GET %s leaked email field in response: %s", path, body)
		}
		return body
	}

	// 1. ListPullRequests: 2 PRs share authorID, 1 has non-usr_ authorID -> exactly 1 stravin-auth lookup.
	listBody := doGet("/v1/repos/hello%2Fbar/pulls")
	var listResp struct {
		PullRequests []review.PullRequest `json:"pull_requests"`
	}
	if err := json.Unmarshal([]byte(listBody), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listResp.PullRequests) != 3 {
		t.Fatalf("len(pull_requests) = %d, want 3", len(listResp.PullRequests))
	}
	if got := lookups.Load(); got != 1 {
		t.Fatalf("stravin-auth lookups for ListPRs = %d, want 1 (deduplicated)", got)
	}
	for _, pr := range listResp.PullRequests {
		if pr.AuthorID == authorID && pr.AuthorUsername != "test" {
			t.Fatalf("PR %s AuthorUsername = %q, want %q", pr.ID, pr.AuthorUsername, "test")
		}
		if pr.AuthorID == "legacy-plain-name" && pr.AuthorUsername != "" {
			t.Fatalf("non-usr PR AuthorUsername = %q, want empty", pr.AuthorUsername)
		}
	}

	// 2. GetPullRequest (uses cached username -> 0 additional lookups).
	getBody := doGet("/v1/repos/hello%2Fbar/pulls/" + pr1.ID)
	var getResp struct {
		PullRequest  review.PullRequest   `json:"pull_request"`
		StackMembers []review.PullRequest `json:"stack_members"`
	}
	if err := json.Unmarshal([]byte(getBody), &getResp); err != nil {
		t.Fatalf("unmarshal get: %v", err)
	}
	if getResp.PullRequest.AuthorUsername != "test" {
		t.Fatalf("GetPR AuthorUsername = %q, want %q", getResp.PullRequest.AuthorUsername, "test")
	}
	if len(getResp.StackMembers) == 0 || getResp.StackMembers[0].AuthorUsername != "test" {
		t.Fatalf("GetPR stack_members[0].AuthorUsername = %+v, want %q", getResp.StackMembers, "test")
	}
	if got := lookups.Load(); got != 1 {
		t.Fatalf("stravin-auth lookups after cached GetPR = %d, want 1", got)
	}

	// 3. ListReviews (1 lookup for reviewerID).
	revBody := doGet("/v1/repos/hello%2Fbar/pulls/" + pr1.ID + "/reviews")
	var revResp struct {
		Reviews []review.Review `json:"reviews"`
	}
	if err := json.Unmarshal([]byte(revBody), &revResp); err != nil {
		t.Fatalf("unmarshal reviews: %v", err)
	}
	if len(revResp.Reviews) != 1 || revResp.Reviews[0].ReviewerUsername != "reviewer1" {
		t.Fatalf("ListReviews = %+v, want reviewer_username=reviewer1", revResp.Reviews)
	}

	// 4. ListInlineComments (cached authorID -> 0 additional lookups).
	cmtBody := doGet("/v1/repos/hello%2Fbar/pulls/" + pr1.ID + "/comments")
	var cmtResp struct {
		Comments []review.InlineComment `json:"comments"`
	}
	if err := json.Unmarshal([]byte(cmtBody), &cmtResp); err != nil {
		t.Fatalf("unmarshal comments: %v", err)
	}
	if len(cmtResp.Comments) != 1 || cmtResp.Comments[0].AuthorUsername != "test" {
		t.Fatalf("ListInlineComments = %+v, want author_username=test", cmtResp.Comments)
	}

	// 5. ListRecentPullRequests (dashboard feed).
	recentBody := doGet("/v1/catalog/pulls/recent?public_only=true")
	var recentResp struct {
		PullRequests []review.RecentPullRequest `json:"pull_requests"`
	}
	if err := json.Unmarshal([]byte(recentBody), &recentResp); err != nil {
		t.Fatalf("unmarshal recent: %v", err)
	}
	foundResolved := false
	for _, pr := range recentResp.PullRequests {
		if pr.ID == pr1.ID {
			if pr.AuthorUsername != "test" {
				t.Fatalf("RecentPR AuthorUsername = %q, want %q", pr.AuthorUsername, "test")
			}
			foundResolved = true
		}
	}
	if !foundResolved {
		t.Fatalf("expected PR %s in recent pull requests", pr1.ID)
	}
}

func TestPrincipalUsernameResolutionFailsOpenAndRecovers(t *testing.T) {
	const (
		tenantID = "t_failopen"
		authorID = "usr_01a2234b-9101-7634-83f7-392bd3c0018d"
	)

	var healthy atomic.Bool
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       authorID,
			"username": "recovered-user",
		})
	}))
	defer authSrv.Close()

	svc := review.NewService(
		review.NewMemoryStore(),
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{
			BaseURL: authSrv.URL,
			Client:  authSrv.Client(),
		}),
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)

	pr, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       "hello/bar",
		Title:        "Outage PR",
		AuthorID:     authorID,
		SourceBranch: "feat/outage",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR during auth outage should fail open, got err: %v", err)
	}
	if pr.AuthorUsername != "" {
		t.Fatalf("AuthorUsername during outage = %q, want empty", pr.AuthorUsername)
	}

	// Once stravin-auth recovers, subsequent read resolves the username (failures are not cached).
	healthy.Store(true)
	got, err := svc.GetPR(ctx, pr.ID)
	if err != nil {
		t.Fatalf("GetPR after recovery: %v", err)
	}
	if got.AuthorUsername != "recovered-user" {
		t.Fatalf("AuthorUsername after recovery = %q, want %q", got.AuthorUsername, "recovered-user")
	}
}

func TestPrincipalUsernameResolutionConcurrentRace(t *testing.T) {
	const tenantID = "t_race"
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/auth/principals/")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       id,
			"username": "user-" + strings.TrimPrefix(id, "usr_"),
		})
	}))
	defer authSrv.Close()

	svc := review.NewService(
		review.NewMemoryStore(),
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{
			BaseURL: authSrv.URL,
			Client:  authSrv.Client(),
		}),
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)

	for i := 0; i < 5; i++ {
		if _, err := svc.OpenPR(ctx, review.OpenPRInput{
			RepoID:       "hello/bar",
			Title:        fmt.Sprintf("PR %d", i),
			AuthorID:     fmt.Sprintf("usr_%d", i),
			SourceBranch: fmt.Sprintf("feat/%d", i),
			TargetBranch: "main",
		}); err != nil {
			t.Fatalf("OpenPR %d: %v", i, err)
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				prs, err := svc.ListPRs(ctx, review.ListPRFilter{RepoID: "hello/bar"})
				if err != nil {
					t.Errorf("ListPRs: %v", err)
					return
				}
				for _, pr := range prs {
					want := "user-" + strings.TrimPrefix(pr.AuthorID, "usr_")
					if pr.AuthorUsername != want {
						t.Errorf("AuthorUsername = %q, want %q", pr.AuthorUsername, want)
					}
				}
			}
		}()
	}
	wg.Wait()
}
