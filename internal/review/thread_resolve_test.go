package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestResolveAndUnresolveConversations_InlineAndGeneralAndRBAC(t *testing.T) {
	const (
		tenantID = "tenant-resolve"
		repoID   = "acme/widgets"
		authorID = "usr_01a2234b-9101-7634-83f7-392bd3c01001"
		writerID = "usr_01a2234b-9101-7634-83f7-392bd3c01002"
		readerID = "usr_01a2234b-9101-7634-83f7-392bd3c01003"
	)

	store := NewMemoryStore()
	fixedNow := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	svc := NewService(
		store,
		WithPrincipalResolver(&convTestPrincipalResolver{
			usernames: map[string]string{
				authorID: "alice",
				writerID: "bob",
				readerID: "carol",
			},
		}),
	)
	svc.now = func() time.Time { return fixedNow }

	checker := &convTestRBACChecker{
		allowed: map[string]bool{
			writerID + ":" + rbac.RoleWrite: true,
			writerID + ":" + rbac.RoleRead:  true,
			authorID + ":" + rbac.RoleRead:  true,
			readerID + ":" + rbac.RoleRead:  true,
		},
	}
	handler := NewHandler(svc, WithRBACChecker(checker))

	ctx := tenant.WithTenant(context.Background(), tenantID)
	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        repoID,
		Title:         "Resolve conversations test",
		AuthorID:      authorID,
		SourceBranch:  "feat/resolve",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	// Create an inline review thread (with 2 comments) and a general PR conversation comment.
	inlineRoot, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		AuthorID:      writerID,
		FilePath:      "internal/review/http.go",
		LineNumber:    78,
		Body:          "Please enforce PR author RBAC here.",
	})
	if err != nil {
		t.Fatalf("CreateInlineComment root: %v", err)
	}
	if _, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		ThreadID:      inlineRoot.ThreadID,
		AuthorID:      authorID,
		FilePath:      "internal/review/http.go",
		LineNumber:    78,
		Body:          "Done!",
	}); err != nil {
		t.Fatalf("CreateInlineComment reply: %v", err)
	}

	convComment, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		AuthorID:      writerID,
		Body:          "Can we also update the status summary card?",
	})
	if err != nil {
		t.Fatalf("CreateInlineComment conversation: %v", err)
	}
	if convComment.ThreadID == "" {
		t.Fatalf("expected conversation comment to have a thread_id")
	}

	doPost := func(path, actor string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set(tenant.HeaderName, tenantID)
		if actor != "" {
			req.Header.Set(rbac.ActorHeaderName, actor)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	escapedRepo := url.PathEscape(repoID)
	inlineResolveURL := "/v1/repos/" + escapedRepo + "/pulls/" + pr.ID + "/threads/" + inlineRoot.ThreadID + "/resolve"
	inlineUnresolveURL := "/v1/repos/" + escapedRepo + "/pulls/" + pr.ID + "/threads/" + inlineRoot.ThreadID + "/unresolve"
	convResolveURL := "/v1/repos/" + escapedRepo + "/pulls/" + pr.ID + "/threads/" + convComment.ThreadID + "/resolve"
	convUnresolveURL := "/v1/repos/" + escapedRepo + "/pulls/" + pr.ID + "/threads/" + convComment.ThreadID + "/unresolve"

	// 1. Unauthenticated caller -> 401.
	if rec := doPost(inlineResolveURL, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated resolve status = %d, want 401 (body=%s)", rec.Code, rec.Body.String())
	}

	// 2. Read-only non-author caller -> 403.
	if rec := doPost(inlineResolveURL, readerID); rec.Code != http.StatusForbidden {
		t.Fatalf("reader resolve status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	// 3. PR author (without repo write role) can resolve inline thread -> 200 with metadata.
	rec := doPost(inlineResolveURL, authorID)
	if rec.Code != http.StatusOK {
		t.Fatalf("PR author resolve inline status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var res ThreadResolutionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode resolve response: %v", err)
	}
	if !res.Resolved || res.Updated != 2 || res.ResolvedBy != authorID || res.ResolvedByUsername != "alice" || res.ResolvedAt == nil || !res.ResolvedAt.Equal(fixedNow) {
		t.Fatalf("unexpected inline resolve result: %+v", res)
	}

	// 4. Repo writer (non-author) can resolve conversation comment -> 200 with metadata.
	rec = doPost(convResolveURL, writerID)
	if rec.Code != http.StatusOK {
		t.Fatalf("writer resolve conversation status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var convRes ThreadResolutionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &convRes); err != nil {
		t.Fatalf("decode conversation resolve response: %v", err)
	}
	if !convRes.Resolved || convRes.Updated != 1 || convRes.ResolvedBy != writerID || convRes.ResolvedByUsername != "bob" || convRes.ResolvedAt == nil {
		t.Fatalf("unexpected conversation resolve result: %+v", convRes)
	}

	// 5. ListInlineComments returns resolved metadata + enriched resolved_by_username for all comments.
	listed, err := svc.ListInlineComments(ctx, pr.ID)
	if err != nil {
		t.Fatalf("ListInlineComments: %v", err)
	}
	if len(listed) != 3 {
		t.Fatalf("expected 3 comments, got %d", len(listed))
	}
	for _, c := range listed {
		if !c.Resolved || c.ResolvedAt == nil {
			t.Fatalf("expected comment %s to be resolved with timestamp, got %+v", c.ID, c)
		}
		if c.ThreadID == inlineRoot.ThreadID && (c.ResolvedBy != authorID || c.ResolvedByUsername != "alice") {
			t.Fatalf("unexpected inline resolver metadata: %+v", c)
		}
		if c.ThreadID == convComment.ThreadID && (c.ResolvedBy != writerID || c.ResolvedByUsername != "bob") {
			t.Fatalf("unexpected conversation resolver metadata: %+v", c)
		}
	}

	// 6. Unresolve clears resolved_by, resolved_by_username, and resolved_at for both threads.
	if rec := doPost(inlineUnresolveURL, writerID); rec.Code != http.StatusOK {
		t.Fatalf("writer unresolve inline status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := doPost(convUnresolveURL, authorID); rec.Code != http.StatusOK {
		t.Fatalf("PR author unresolve conversation status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	listed, err = svc.ListInlineComments(ctx, pr.ID)
	if err != nil {
		t.Fatalf("ListInlineComments after unresolve: %v", err)
	}
	for _, c := range listed {
		if c.Resolved || c.ResolvedBy != "" || c.ResolvedByUsername != "" || c.ResolvedAt != nil {
			t.Fatalf("expected comment %s to have cleared resolution metadata, got %+v", c.ID, c)
		}
	}

	// 7. Unknown thread returns 404.
	unknownURL := "/v1/repos/" + escapedRepo + "/pulls/" + pr.ID + "/threads/thr_missing/resolve"
	if rec := doPost(unknownURL, writerID); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown thread status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
}
