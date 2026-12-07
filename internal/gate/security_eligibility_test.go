package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type staticRBACChecker struct {
	mu    sync.RWMutex
	roles map[string]string // key: tenant|principal|repo -> role
}

func newStaticRBACChecker() *staticRBACChecker {
	return &staticRBACChecker{roles: make(map[string]string)}
}

func (c *staticRBACChecker) set(tenantID, principalID, repoID, role string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roles[tenantID+"|"+principalID+"|"+repoID] = role
}

func roleRank(role string) int {
	switch role {
	case rbac.RoleRead:
		return 1
	case rbac.RoleWrite:
		return 2
	case rbac.RoleMaintainer:
		return 3
	case rbac.RoleAdmin:
		return 4
	case rbac.RoleOwner:
		return 5
	default:
		return 0
	}
}

func (c *staticRBACChecker) CheckPermission(_ context.Context, tenantID, principalID, repoID, minimumRole string) (bool, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	actual := c.roles[tenantID+"|"+principalID+"|"+repoID]
	if actual == "" {
		actual = c.roles[tenantID+"|"+principalID+"|"+rbac.OrgWildcardRepo]
	}
	return roleRank(actual) >= roleRank(minimumRole) && roleRank(minimumRole) > 0, nil
}

func TestSecurity117_HTTPRejectsSpoofedEligibilityAndEnforcesReviewState(t *testing.T) {
	const (
		tenantID = "acme"
		repoID   = "monorepo"
	)

	// Stand up a real stravin-review HTTP server as the authoritative source of truth.
	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(reviewStore, review.WithGitDataClient(review.NewInMemoryGitDataClient()))
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewSrv.Close()

	ctx := tenant.WithTenant(context.Background(), tenantID)

	// Open a PR in stravin-review that is NOT approved, NOT signed, and IS a draft.
	pr, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "Sneaky unreviewed PR",
		AuthorID:      "usr_writer",
		SourceBranch:  "feat/sneaky",
		TargetBranch:  "main",
		HeadCommitOID: "oid_unreviewed_1",
		BaseCommitOID: "oid_base_0",
		Draft:         true,
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	// Configure stravin-gate with authoritative HTTPReviewClient and strict branch protection
	// (no required_checks so an accepted enqueue would merge immediately).
	core := NewLocalCoreClient()
	core.SetBranchHead(tenantID, repoID, "main", "oid_base_0")
	reviewClient := NewHTTPReviewClient(reviewSrv.URL)
	gateSvc := NewService(
		NewMemoryStore(),
		WithCoreClient(core),
		WithReviewClient(reviewClient),
	)
	if _, err := gateSvc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:               repoID,
		BranchPattern:        "main",
		RequiredApprovals:    1,
		RequireSignedCommits: true,
		RequiredChecks:       nil,
	}); err != nil {
		t.Fatalf("SetBranchPolicy: %v", err)
	}

	checker := newStaticRBACChecker()
	checker.set(tenantID, "usr_writer", repoID, rbac.RoleWrite)
	checker.set(tenantID, "usr_maintainer", repoID, rbac.RoleMaintainer)
	checker.set(tenantID, "usr_admin", repoID, rbac.RoleAdmin)

	handler := NewHandler(gateSvc, WithRBACChecker(checker))

	postEnqueue := func(actorID string, body EnqueuePRInput) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/v1/queues/entries", bytes.NewReader(raw))
		req.Header.Set(tenant.HeaderName, tenantID)
		if actorID != "" {
			req.Header.Set(rbac.ActorHeaderName, actorID)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. RoleWrite caller is rejected with 403 even with fabricated eligibility and normal priority.
	rec := postEnqueue("usr_writer", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: pr.HeadCommitOID,
		Priority:      PriorityNormal,
		Eligibility:   approvedEligibility(pr.HeadCommitOID),
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RoleWrite enqueue: got %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// 2. RoleMaintainer caller attempting priority="emergency" is rejected with 403.
	rec = postEnqueue("usr_maintainer", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: pr.HeadCommitOID,
		Priority:      PriorityEmergency,
		Eligibility:   approvedEligibility(pr.HeadCommitOID),
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RoleMaintainer emergency enqueue: got %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// 3. Even RoleAdmin with fabricated EligibilitySnapshot is rejected (422) because stravin-review says PR is draft/unapproved/unsigned.
	rec = postEnqueue("usr_admin", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: pr.HeadCommitOID,
		Priority:      PriorityEmergency,
		Eligibility: EligibilitySnapshot{
			IsDraft:               false,
			UnresolvedThreadCount: 0,
			Approvals:             []ApprovalRecord{{ActorID: "usr_fake_approver", CommitOID: pr.HeadCommitOID}},
			SignatureVerified:     true,
			IsLinearHistory:       true,
		},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("spoofed eligibility (draft/unapproved/unsigned): got %d (%s), want 422", rec.Code, rec.Body.String())
	}
	// Verify main branch was NOT advanced.
	headOID, _, _ := core.GetBranchHead(ctx, tenantID, repoID, "main")
	if headOID != "oid_base_0" {
		t.Fatalf("main branch advanced despite spoofed eligibility: got %s, want oid_base_0", headOID)
	}

	// 4. Mark PR ready (OPEN), add approval, but leave commit unsigned -> still 422.
	draftFalse := false
	if _, err := reviewSvc.UpdatePR(ctx, pr.ID, review.UpdatePRInput{Draft: &draftFalse}); err != nil {
		t.Fatalf("UpdatePR(Draft=false): %v", err)
	}
	if _, err := reviewSvc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_reviewer_1",
		Decision:      review.ReviewDecisionApproved,
		Summary:       "LGTM",
	}); err != nil {
		t.Fatalf("SubmitReview(APPROVED): %v", err)
	}
	rec = postEnqueue("usr_maintainer", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: pr.HeadCommitOID,
		Eligibility:   approvedEligibility(pr.HeadCommitOID),
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unsigned commit with spoofed signature_verified: got %d (%s), want 422", rec.Code, rec.Body.String())
	}

	// 5. Mark commit signature VERIFIED in stravin-review, but add an unresolved comment thread -> still 422.
	if err := reviewStore.UpsertCommitSignature(ctx, &review.CommitSignature{
		ID:        "sig_1",
		TenantID:  tenantID,
		RepoID:    repoID,
		CommitOID: pr.HeadCommitOID,
		Status:    review.SignatureStatusVerified,
	}); err != nil {
		t.Fatalf("UpsertCommitSignature: %v", err)
	}
	comment, err := reviewSvc.CreateInlineComment(ctx, review.CreateInlineCommentInput{
		PullRequestID: pr.ID,
		AuthorID:      "usr_reviewer_1",
		FilePath:      "main.go",
		LineNumber:    10,
		CommitOID:     pr.HeadCommitOID,
		Body:          "Please fix this",
	})
	if err != nil {
		t.Fatalf("CreateInlineComment: %v", err)
	}
	rec = postEnqueue("usr_maintainer", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: pr.HeadCommitOID,
		Eligibility:   EligibilitySnapshot{UnresolvedThreadCount: 0},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unresolved thread with spoofed count=0: got %d (%s), want 422", rec.Code, rec.Body.String())
	}

	// 6. Resolve thread, then reviewer requests changes (overriding prior approval) -> still 422.
	if _, err := reviewSvc.SetThreadResolved(ctx, pr.ID, comment.ThreadID, true); err != nil {
		t.Fatalf("SetThreadResolved: %v", err)
	}
	if _, err := reviewSvc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_reviewer_1",
		Decision:      review.ReviewDecisionChangesRequested,
		Summary:       "Wait, found a bug",
	}); err != nil {
		t.Fatalf("SubmitReview(CHANGES_REQUESTED): %v", err)
	}
	rec = postEnqueue("usr_maintainer", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: pr.HeadCommitOID,
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("changes_requested overrides approval: got %d (%s), want 422", rec.Code, rec.Body.String())
	}

	// 7. Re-approve, then attempt HeadCommitOID mismatch -> 422.
	if _, err := reviewSvc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_reviewer_1",
		Decision:      review.ReviewDecisionApproved,
		Summary:       "Fixed",
	}); err != nil {
		t.Fatalf("SubmitReview(re-APPROVED): %v", err)
	}
	rec = postEnqueue("usr_maintainer", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: "oid_evil_other_commit",
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("head_commit_oid mismatch: got %d (%s), want 422", rec.Code, rec.Body.String())
	}

	// 8. Authoritative eligible PR with RoleAdmin + priority="emergency" and NO client Eligibility -> 201 Created!
	rec = postEnqueue("usr_admin", EnqueuePRInput{
		RepoID:        repoID,
		TargetBranch:  "main",
		PullRequestID: pr.ID,
		HeadCommitOID: pr.HeadCommitOID,
		Priority:      PriorityEmergency,
		// Client sends empty Eligibility; server fetches authoritative state.
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("authoritative eligible admin emergency enqueue: got %d (%s), want 201", rec.Code, rec.Body.String())
	}
	var entry MergeQueueEntry
	if err := json.NewDecoder(rec.Body).Decode(&entry); err != nil {
		t.Fatalf("decode entry: %v", err)
	}
	if entry.Priority != PriorityEmergency || entry.EnqueuedBy != "usr_admin" {
		t.Fatalf("unexpected entry priority=%q enqueued_by=%q", entry.Priority, entry.EnqueuedBy)
	}
}

func TestSecurity117_HTTPFailsClosedWithoutEligibilityProvider(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	svc := NewService(NewMemoryStore()) // No EligibilityProvider configured.
	if _, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 0,
	}); err != nil {
		t.Fatalf("SetBranchPolicy: %v", err)
	}
	handler := NewHandler(svc)

	raw, _ := json.Marshal(EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_1",
		HeadCommitOID: "oid_1",
		Eligibility:   approvedEligibility("oid_1"),
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/queues/entries", bytes.NewReader(raw))
	req.Header.Set(tenant.HeaderName, "acme")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("HTTP enqueue without eligibility provider: got %d (%s), want 503", rec.Code, rec.Body.String())
	}
}

func TestSecurity117_StackedPRSpoofedEligibilityRejected(t *testing.T) {
	const (
		tenantID = "acme"
		repoID   = "monorepo"
	)
	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(reviewStore)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewSrv.Close()

	ctx := tenant.WithTenant(context.Background(), tenantID)
	pr1, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "Stack bottom",
		AuthorID:      "usr_dev",
		SourceBranch:  "feat/s1",
		TargetBranch:  "main",
		HeadCommitOID: "oid_s1",
		BaseCommitOID: "oid_base",
	})
	if err != nil {
		t.Fatalf("OpenPR pr1: %v", err)
	}
	pr2, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "Stack top (unapproved)",
		AuthorID:      "usr_dev",
		SourceBranch:  "feat/s2",
		TargetBranch:  "feat/s1",
		HeadCommitOID: "oid_s2",
		BaseCommitOID: "oid_s1",
	})
	if err != nil {
		t.Fatalf("OpenPR pr2: %v", err)
	}
	// Approve ONLY pr1, not pr2.
	if _, err := reviewSvc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr1.ID,
		ReviewerID:    "usr_rev",
		Decision:      review.ReviewDecisionApproved,
	}); err != nil {
		t.Fatalf("SubmitReview pr1: %v", err)
	}

	gateSvc := NewService(NewMemoryStore(), WithReviewClient(NewHTTPReviewClient(reviewSrv.URL)))
	if _, err := gateSvc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            repoID,
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "ci", AppID: RunSourceID}},
	}); err != nil {
		t.Fatalf("SetBranchPolicy: %v", err)
	}
	handler := NewHandler(gateSvc)

	raw, _ := json.Marshal(EnqueuePRInput{
		RepoID:         repoID,
		TargetBranch:   "main",
		StackID:        "stk_1",
		StackMergeMode: StackMergeModeFullStackAtomic,
		StackItems: []StackItem{
			{PullRequestID: pr1.ID, BaseRef: "main", HeadRef: "feat/s1", HeadCommitOID: "oid_s1", Eligibility: approvedEligibility("oid_s1")},
			{PullRequestID: pr2.ID, BaseRef: "feat/s1", HeadRef: "feat/s2", HeadCommitOID: "oid_s2", Eligibility: approvedEligibility("oid_s2")},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/queues/entries", bytes.NewReader(raw))
	req.Header.Set(tenant.HeaderName, tenantID)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("stacked PR with unapproved top item: got %d (%s), want 422", rec.Code, rec.Body.String())
	}
}
