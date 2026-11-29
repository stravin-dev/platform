package review_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

func doReviewJSON(
	t *testing.T,
	h http.Handler,
	method, path, tenantID string,
	body any,
) *httptest.ResponseRecorder {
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
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPRLookupByNumberAndUUIDAcrossStatesAndIsolation(t *testing.T) {
	store := review.NewMemoryStore()
	gitData := review.NewInMemoryGitDataClient()
	svc := review.NewService(store, review.WithGitDataClient(gitData))
	handler := review.NewHandler(svc)

	const (
		tenantA = "acme"
		tenantB = "other"
		repoA   = "acme/repo-a"
		repoB   = "acme/repo-b"
	)

	ctxA := tenant.WithTenant(context.Background(), tenantA)
	ctxB := tenant.WithTenant(context.Background(), tenantB)

	// Open 4 PRs in repoA covering OPEN, DRAFT, CLOSED, MERGED states.
	prOpen, err := svc.OpenPR(ctxA, review.OpenPRInput{
		RepoID:       repoA,
		Title:        "PR 1 Open",
		AuthorID:     "alice",
		SourceBranch: "feat/open",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open pr 1: %v", err)
	}
	prDraft, err := svc.OpenPR(ctxA, review.OpenPRInput{
		RepoID:       repoA,
		Title:        "PR 2 Draft",
		AuthorID:     "alice",
		SourceBranch: "feat/draft",
		TargetBranch: "main",
		Draft:        true,
	})
	if err != nil {
		t.Fatalf("open pr 2: %v", err)
	}
	prClosed, err := svc.OpenPR(ctxA, review.OpenPRInput{
		RepoID:       repoA,
		Title:        "PR 3 Closed",
		AuthorID:     "alice",
		SourceBranch: "feat/closed",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open pr 3: %v", err)
	}
	if _, err := svc.ClosePR(ctxA, prClosed.ID, "alice"); err != nil {
		t.Fatalf("close pr 3: %v", err)
	}
	prMerged, err := svc.OpenPR(ctxA, review.OpenPRInput{
		RepoID:       repoA,
		Title:        "PR 4 Merged",
		AuthorID:     "alice",
		SourceBranch: "feat/merged",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open pr 4: %v", err)
	}
	if _, err := svc.MergePR(ctxA, prMerged.ID, review.MergePRInput{ActorID: "alice"}); err != nil {
		t.Fatalf("merge pr 4: %v", err)
	}

	// Open PR #1 in repoB (same tenant, different repo) and PR #1 in tenantB (different tenant, same repo).
	prRepoB, err := svc.OpenPR(ctxA, review.OpenPRInput{
		RepoID:       repoB,
		Title:        "Repo B PR 1",
		AuthorID:     "bob",
		SourceBranch: "feat/b",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open repoB pr 1: %v", err)
	}
	prTenantB, err := svc.OpenPR(ctxB, review.OpenPRInput{
		RepoID:       repoA,
		Title:        "Tenant B PR 1",
		AuthorID:     "carol",
		SourceBranch: "feat/tb",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("open tenantB pr 1: %v", err)
	}

	escA := url.PathEscape(repoA)
	escB := url.PathEscape(repoB)

	// 1. Numeric lookup works across OPEN, DRAFT, CLOSED, MERGED states.
	cases := []struct {
		name   string
		repo   string
		ref    string
		wantID string
		wantSt review.PRState
	}{
		{"open by number", escA, "1", prOpen.ID, review.PRStateOpen},
		{"draft by number", escA, "2", prDraft.ID, review.PRStateDraft},
		{"closed by number", escA, "3", prClosed.ID, review.PRStateClosed},
		{"merged by number", escA, "4", prMerged.ID, review.PRStateMerged},
		{"open by uuid", escA, prOpen.ID, prOpen.ID, review.PRStateOpen},
		{"merged by uuid", escA, prMerged.ID, prMerged.ID, review.PRStateMerged},
		{"repoB #1 scoped to repoB", escB, "1", prRepoB.ID, review.PRStateOpen},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReviewJSON(t, handler, http.MethodGet, "/v1/repos/"+tc.repo+"/pulls/"+tc.ref, tenantA, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200; body=%s", tc.ref, rec.Code, rec.Body.String())
			}
			var resp struct {
				PullRequest review.PullRequest `json:"pull_request"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.PullRequest.ID != tc.wantID {
				t.Errorf("got PR ID %q, want %q", resp.PullRequest.ID, tc.wantID)
			}
			if resp.PullRequest.State != tc.wantSt {
				t.Errorf("got state %q, want %q", resp.PullRequest.State, tc.wantSt)
			}
		})
	}

	// 2. Cross-repo and cross-tenant isolation: UUID from repoB or tenantB must NOT resolve under repoA/tenantA.
	t.Run("cross-repo and cross-tenant isolation", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			method string
			path   string
			tid    string
		}{
			{"GET repoB UUID via repoA", http.MethodGet, "/v1/repos/" + escA + "/pulls/" + prRepoB.ID, tenantA},
			{"GET repoB UUID diff via repoA", http.MethodGet, "/v1/repos/" + escA + "/pulls/" + prRepoB.ID + "/diff", tenantA},
			{"POST merge repoB UUID via repoA", http.MethodPost, "/v1/repos/" + escA + "/pulls/" + prRepoB.ID + "/merge", tenantA},
			{"GET tenantB UUID via tenantA", http.MethodGet, "/v1/repos/" + escA + "/pulls/" + prTenantB.ID, tenantA},
			{"GET non-existent number 999", http.MethodGet, "/v1/repos/" + escA + "/pulls/999", tenantA},
			{"GET zero number 0", http.MethodGet, "/v1/repos/" + escA + "/pulls/0", tenantA},
			{"GET negative number -1", http.MethodGet, "/v1/repos/" + escA + "/pulls/-1", tenantA},
		} {
			rec := doReviewJSON(t, handler, tc.method, tc.path, tc.tid, nil)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s: status = %d, want 404; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		}
	})

	// 3. Sub-routes work with numeric PR number (/stack, /reviews, /comments, /threads, PATCH, /close, /reopen, /merge).
	t.Run("sub-routes with numeric PR number", func(t *testing.T) {
		base := "/v1/repos/" + escA + "/pulls/1"

		if rec := doReviewJSON(t, handler, http.MethodGet, base+"/stack", tenantA, nil); rec.Code != http.StatusOK {
			t.Fatalf("GET stack status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// Submit + list review by PR number.
		rec := doReviewJSON(t, handler, http.MethodPost, base+"/reviews", tenantA, map[string]any{
			"reviewer_id": "bob",
			"decision":    "APPROVED",
			"summary":     "LGTM via #1",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST review status = %d, want 201; body=%s", rec.Code, rec.Body.String())
		}
		rec = doReviewJSON(t, handler, http.MethodGet, base+"/reviews", tenantA, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET reviews status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var revList struct {
			Reviews []review.Review `json:"reviews"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &revList); err != nil || len(revList.Reviews) != 1 {
			t.Fatalf("expected 1 review, got %d (err=%v)", len(revList.Reviews), err)
		}

		// Create + list inline comment + resolve/unresolve thread by PR number.
		rec = doReviewJSON(t, handler, http.MethodPost, base+"/comments", tenantA, map[string]any{
			"author_id":   "bob",
			"file_path":   "main.go",
			"line_number": 10,
			"body":        "Nice change",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST comment status = %d, want 201; body=%s", rec.Code, rec.Body.String())
		}
		var createdComment review.InlineComment
		if err := json.Unmarshal(rec.Body.Bytes(), &createdComment); err != nil || createdComment.ThreadID == "" {
			t.Fatalf("unmarshal comment: err=%v thread=%q", err, createdComment.ThreadID)
		}
		if rec := doReviewJSON(t, handler, http.MethodGet, base+"/comments", tenantA, nil); rec.Code != http.StatusOK {
			t.Fatalf("GET comments status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doReviewJSON(t, handler, http.MethodPost, base+"/threads/"+createdComment.ThreadID+"/resolve", tenantA, nil); rec.Code != http.StatusOK {
			t.Fatalf("POST resolve thread status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doReviewJSON(t, handler, http.MethodPost, base+"/threads/"+createdComment.ThreadID+"/unresolve", tenantA, nil); rec.Code != http.StatusOK {
			t.Fatalf("POST unresolve thread status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// PATCH title, close, reopen, merge via PR number.
		newTitle := "PR 1 Updated"
		if rec := doReviewJSON(t, handler, http.MethodPatch, base, tenantA, map[string]any{"title": newTitle}); rec.Code != http.StatusOK {
			t.Fatalf("PATCH pr status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doReviewJSON(t, handler, http.MethodPost, base+"/close", tenantA, nil); rec.Code != http.StatusOK {
			t.Fatalf("POST close status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doReviewJSON(t, handler, http.MethodPost, base+"/reopen", tenantA, nil); rec.Code != http.StatusOK {
			t.Fatalf("POST reopen status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doReviewJSON(t, handler, http.MethodPost, base+"/merge", tenantA, map[string]any{"actor_id": "alice"}); rec.Code != http.StatusOK {
			t.Fatalf("POST merge status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})
}
