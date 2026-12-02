package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type convTestPrincipalResolver struct {
	usernames map[string]string
}

func (s *convTestPrincipalResolver) ResolvePrincipal(_ context.Context, _, principalID, _ string) (PrincipalIdentity, error) {
	if u, ok := s.usernames[principalID]; ok {
		return PrincipalIdentity{Username: u}, nil
	}
	return PrincipalIdentity{}, ErrNotFound
}

type convTestRBACChecker struct {
	allowed map[string]bool
}

func (s *convTestRBACChecker) CheckPermission(_ context.Context, _, principalID, _, minimumRole string) (bool, error) {
	return s.allowed[principalID+":"+minimumRole], nil
}

func TestConversationCommentsLifecycleAndCommentCount(t *testing.T) {
	const (
		tenantID = "tenant-conv"
		aliceID  = "usr_01a2234b-9101-7634-83f7-392bd3c00101"
		bobID    = "usr_01a2234b-9101-7634-83f7-392bd3c00202"
	)

	store := NewMemoryStore()
	svc := NewService(
		store,
		WithPrincipalResolver(&convTestPrincipalResolver{
			usernames: map[string]string{
				aliceID: "alice",
				bobID:   "bob",
			},
		}),
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "acme/widgets",
		Title:         "Add conversation comments",
		AuthorID:      aliceID,
		SourceBranch:  "feat/conv",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	// Blank body must be rejected.
	if _, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		AuthorID:      bobID,
		Body:          "   \n\t ",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for blank body, got %v", err)
	}

	// General conversation comment (no file_path, no line_number).
	conv, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		AuthorID:      bobID,
		Body:          "Looks **clean** overall!",
	})
	if err != nil {
		t.Fatalf("CreateInlineComment conversation: %v", err)
	}
	if !conv.IsConversation() {
		t.Fatalf("expected IsConversation()=true, got false (file_path=%q)", conv.FilePath)
	}
	if conv.FilePath != "" || conv.LineNumber != 0 || conv.CommitOID != "" || conv.Outdated {
		t.Fatalf("unexpected conversation comment fields: %+v", conv)
	}
	if conv.AuthorUsername != "bob" {
		t.Fatalf("AuthorUsername = %q, want %q", conv.AuthorUsername, "bob")
	}

	// Inline comment on the same PR remains anchored and distinct.
	inline, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		AuthorID:      aliceID,
		FilePath:      "internal/review/service.go",
		LineNumber:    42,
		Body:          "Nit: simplify this check.",
	})
	if err != nil {
		t.Fatalf("CreateInlineComment inline: %v", err)
	}
	if inline.IsConversation() {
		t.Fatalf("expected inline comment IsConversation()=false")
	}

	// Pushing a new commit marks the inline comment outdated, but never the conversation comment.
	updatedCount, err := store.MarkCommentsOutdated(ctx, tenantID, pr.ID, "2222222222222222222222222222222222222222")
	if err != nil {
		t.Fatalf("MarkCommentsOutdated: %v", err)
	}
	if updatedCount != 1 {
		t.Fatalf("expected 1 inline comment marked outdated, got %d", updatedCount)
	}

	listed, err := svc.ListInlineComments(ctx, pr.ID)
	if err != nil {
		t.Fatalf("ListInlineComments: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 comments, got %d", len(listed))
	}
	for _, c := range listed {
		if c.ID == conv.ID {
			if c.Outdated {
				t.Fatalf("conversation comment must not be marked outdated")
			}
			if c.AuthorUsername != "bob" {
				t.Fatalf("listed conversation comment AuthorUsername = %q, want bob", c.AuthorUsername)
			}
		}
		if c.ID == inline.ID && !c.Outdated {
			t.Fatalf("expected inline comment to be marked outdated")
		}
	}

	// Both ListPRs and ListRecentPullRequests count conversation + inline comments.
	prs, err := svc.ListPRs(ctx, ListPRFilter{RepoID: "acme/widgets"})
	if err != nil {
		t.Fatalf("ListPRs: %v", err)
	}
	if len(prs) != 1 || prs[0].CommentCount != 2 {
		t.Fatalf("ListPRs CommentCount = %d, want 2", prs[0].CommentCount)
	}
	recent, err := svc.ListRecentPullRequests(ctx, ListRecentPRsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListRecentPullRequests: %v", err)
	}
	if len(recent) != 1 || recent[0].CommentCount != 2 {
		t.Fatalf("ListRecentPullRequests CommentCount = %d, want 2", recent[0].CommentCount)
	}
}

func TestHTTPConversationCommentsRBACAndValidation(t *testing.T) {
	const (
		tenantID = "tenant-http-conv"
		readerID = "usr_01a2234b-9101-7634-83f7-392bd3c00301"
		writerID = "usr_01a2234b-9101-7634-83f7-392bd3c00302"
	)

	store := NewMemoryStore()
	svc := NewService(
		store,
		WithPrincipalResolver(&convTestPrincipalResolver{
			usernames: map[string]string{
				readerID: "reader",
				writerID: "writer",
			},
		}),
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "acme/widgets",
		Title:         "HTTP conversation comments",
		AuthorID:      writerID,
		SourceBranch:  "feat/http-conv",
		TargetBranch:  "main",
		HeadCommitOID: "3333333333333333333333333333333333333333",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	checker := &convTestRBACChecker{
		allowed: map[string]bool{
			readerID + ":" + rbac.RoleRead:  true,
			writerID + ":" + rbac.RoleRead:  true,
			writerID + ":" + rbac.RoleWrite: true,
		},
	}
	handler := NewHandler(svc, WithRBACChecker(checker))

	send := func(method, actorID string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode body: %v", err)
			}
		}
		req := httptest.NewRequest(method, "/v1/repos/acme%2Fwidgets/pulls/"+pr.ID+"/comments", &buf)
		req.Header.Set(tenant.HeaderName, tenantID)
		if actorID != "" {
			req.Header.Set("X-Stravin-Actor-ID", actorID)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Reader cannot POST (403).
	if rec := send(http.MethodPost, readerID, map[string]any{"body": "Hello"}); rec.Code != http.StatusForbidden {
		t.Fatalf("reader POST status = %d, want 403", rec.Code)
	}

	// Writer sending blank body gets 400.
	if rec := send(http.MethodPost, writerID, map[string]any{"body": "   "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank body POST status = %d, want 400", rec.Code)
	}

	// Writer posting a conversation comment (omitting author_id & file_path) gets 201 and resolves author.
	postRec := send(http.MethodPost, writerID, map[string]any{"body": "Ship it **now**!"})
	if postRec.Code != http.StatusCreated {
		t.Fatalf("writer POST status = %d, want 201 (body=%s)", postRec.Code, postRec.Body.String())
	}
	var created InlineComment
	if err := json.Unmarshal(postRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created comment: %v", err)
	}
	if created.AuthorID != writerID || created.AuthorUsername != "writer" {
		t.Fatalf("unexpected author metadata: id=%q username=%q", created.AuthorID, created.AuthorUsername)
	}
	if created.FilePath != "" || created.LineNumber != 0 {
		t.Fatalf("expected empty file_path and 0 line_number, got %q:%d", created.FilePath, created.LineNumber)
	}

	// Reader can GET comments (200) and receives the conversation comment.
	getRec := send(http.MethodGet, readerID, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("reader GET status = %d, want 200", getRec.Code)
	}
	var listResp struct {
		Comments []*InlineComment `json:"comments"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list comments: %v", err)
	}
	if len(listResp.Comments) != 1 || listResp.Comments[0].Body != "Ship it **now**!" {
		t.Fatalf("unexpected listed comments: %+v", listResp.Comments)
	}
}
