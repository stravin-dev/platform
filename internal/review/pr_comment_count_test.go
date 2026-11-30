package review

import (
	"context"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestListPRsIncludesCommentCount(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	ctx := tenant.WithTenant(context.Background(), "tenant-a")

	pr1, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "acme/widgets",
		Title:         "First PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/one",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR pr1: %v", err)
	}
	pr2, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "acme/widgets",
		Title:         "Second PR",
		AuthorID:      "usr_bob",
		SourceBranch:  "feat/two",
		TargetBranch:  "main",
		HeadCommitOID: "2222222222222222222222222222222222222222",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR pr2: %v", err)
	}

	// Add 2 inline comments and 1 review with summary + 1 review with empty summary on pr1.
	if _, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr1.ID,
		AuthorID:      "usr_bob",
		FilePath:      "main.go",
		LineNumber:    10,
		Body:          "Looks good",
	}); err != nil {
		t.Fatalf("CreateInlineComment 1: %v", err)
	}
	if _, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr1.ID,
		AuthorID:      "usr_alice",
		FilePath:      "main.go",
		LineNumber:    12,
		Body:          "Thanks!",
	}); err != nil {
		t.Fatalf("CreateInlineComment 2: %v", err)
	}
	if _, err := svc.SubmitReview(ctx, SubmitReviewInput{
		PullRequestID: pr1.ID,
		ReviewerID:    "usr_bob",
		Decision:      ReviewDecisionApproved,
		Summary:       "Ship it",
	}); err != nil {
		t.Fatalf("SubmitReview with summary: %v", err)
	}
	if _, err := svc.SubmitReview(ctx, SubmitReviewInput{
		PullRequestID: pr1.ID,
		ReviewerID:    "usr_carol",
		Decision:      ReviewDecisionApproved,
		Summary:       "   ",
	}); err != nil {
		t.Fatalf("SubmitReview empty summary: %v", err)
	}

	prs, err := svc.ListPRs(ctx, ListPRFilter{RepoID: "acme/widgets"})
	if err != nil {
		t.Fatalf("ListPRs: %v", err)
	}
	if len(prs) != 2 {
		t.Fatalf("expected 2 PRs, got %d", len(prs))
	}

	countsByID := make(map[string]int, len(prs))
	for _, pr := range prs {
		countsByID[pr.ID] = pr.CommentCount
	}
	if got := countsByID[pr1.ID]; got != 3 {
		t.Fatalf("expected pr1 CommentCount=3 (2 inline + 1 review summary), got %d", got)
	}
	if got := countsByID[pr2.ID]; got != 0 {
		t.Fatalf("expected pr2 CommentCount=0, got %d", got)
	}
}
