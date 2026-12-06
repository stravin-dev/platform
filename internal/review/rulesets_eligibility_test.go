package review_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type stubGatePolicyClient struct {
	policy *review.GateBranchPolicy
	err    error
}

func (s *stubGatePolicyClient) GetBranchPolicy(_ context.Context, _, _, _, _ string) (*review.GateBranchPolicy, error) {
	return s.policy, s.err
}

type dismissalRBACStub struct {
	roles map[string]string // principalID -> role
}

func (s *dismissalRBACStub) CheckPermission(_ context.Context, _, principalID, _, minimumRole string) (bool, error) {
	role, ok := s.roles[principalID]
	if !ok {
		return false, nil
	}
	return roleRankForTest(role) >= roleRankForTest(minimumRole), nil
}

func roleRankForTest(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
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

func doJSONReq(t *testing.T, handler http.Handler, method, path, tenantID string, headers map[string]string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if tenantID != "" {
		req.Header.Set(tenant.HeaderName, tenantID)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestMigration0010_ColumnsAndNoVarchar(t *testing.T) {
	t.Parallel()

	migPath := filepath.Join("..", "..", "migrations", "review", "0010_review_rulesets_eligibility.sql")
	raw, err := os.ReadFile(migPath)
	if err != nil {
		t.Fatalf("read migration 0010: %v", err)
	}
	sqlText := string(raw)

	if violations := db.ValidateMigrationSQL(migPath, sqlText); len(violations) > 0 {
		t.Fatalf("Geo-Ready guardrail violations: %v", violations)
	}
	if strings.Contains(strings.ToUpper(sqlText), "VARCHAR") {
		t.Fatalf("migration must use unbounded TEXT, not VARCHAR")
	}

	requiredCols := []string{
		"commit_oid",
		"tree_oid",
		"actor_kind",
		"dismissed_by",
		"dismissed_at",
		"dismissal_reason",
		"last_pusher_id",
		"initiator_id",
		"review_state_rev",
	}
	for _, col := range requiredCols {
		if !strings.Contains(sqlText, col) {
			t.Errorf("migration missing required column %q", col)
		}
	}
}

func TestSelfApprovalForbidden_AuthorAndInitiator(t *testing.T) {
	t.Parallel()

	store := review.NewMemoryStore()
	svc := review.NewService(store)
	handler := review.NewHandler(svc)
	ctx := tenant.WithTenant(context.Background(), "acme")

	// 1. Human-authored PR: author cannot approve via service or HTTP (422).
	humanPR, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        "repo-sod",
		Title:         "Human PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/human",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR(human): %v", err)
	}
	if humanPR.LastPusherID != "usr_alice" {
		t.Fatalf("expected LastPusherID=usr_alice on open, got %q", humanPR.LastPusherID)
	}

	if _, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: humanPR.ID,
		ReviewerID:    "usr_alice",
		Decision:      review.ReviewDecisionApproved,
	}); !errors.Is(err, review.ErrSelfApprovalForbidden) {
		t.Fatalf("author self-approval err = %v, want ErrSelfApprovalForbidden", err)
	}

	rec := doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-sod/pulls/"+humanPR.ID+"/reviews", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_alice"},
		map[string]any{"reviewer_id": "usr_alice", "decision": "APPROVED"},
	)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("HTTP author self-approval status = %d (%s), want 422", rec.Code, rec.Body.String())
	}

	// Author CAN still comment.
	if _, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: humanPR.ID,
		ReviewerID:    "usr_alice",
		Decision:      review.ReviewDecisionCommented,
		Summary:       "Added context",
	}); err != nil {
		t.Fatalf("author COMMENTED should succeed, got %v", err)
	}

	// 2. Agent-opened PR with human initiator via X-Stravin-On-Behalf-Of header.
	openRec := doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-sod/pulls", "acme",
		map[string]string{
			rbac.ActorHeaderName:     "agt_coder",
			"X-Stravin-On-Behalf-Of": "usr_carol",
		},
		map[string]any{
			"title":           "Agent PR",
			"author_id":       "agt_coder",
			"source_branch":   "feat/agent",
			"target_branch":   "main",
			"head_commit_oid": "2222222222222222222222222222222222222222",
			"base_commit_oid": "0000000000000000000000000000000000000000",
		},
	)
	if openRec.Code != http.StatusCreated {
		t.Fatalf("open agent PR status = %d (%s), want 201", openRec.Code, openRec.Body.String())
	}
	var agentPR review.PullRequest
	if err := json.NewDecoder(openRec.Body).Decode(&agentPR); err != nil {
		t.Fatalf("decode agent PR: %v", err)
	}
	if agentPR.InitiatorID != "usr_carol" {
		t.Fatalf("agentPR.InitiatorID = %q, want usr_carol", agentPR.InitiatorID)
	}

	// Agent author cannot approve.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-sod/pulls/"+agentPR.ID+"/reviews", "acme",
		map[string]string{rbac.ActorHeaderName: "agt_coder", "X-Stravin-Actor-Kind": "agent"},
		map[string]any{"reviewer_id": "agt_coder", "decision": "APPROVED"},
	)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("agent self-approval status = %d (%s), want 422", rec.Code, rec.Body.String())
	}

	// Human initiator cannot approve their own agent's PR!
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-sod/pulls/"+agentPR.ID+"/reviews", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_carol", "X-Stravin-Actor-Kind": "human"},
		map[string]any{"reviewer_id": "usr_carol", "decision": "APPROVED"},
	)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("initiator self-approval status = %d (%s), want 422", rec.Code, rec.Body.String())
	}

	// Unrelated reviewer CAN approve, recording actor_kind, commit_oid, tree_oid.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-sod/pulls/"+agentPR.ID+"/reviews", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_bob", "X-Stravin-Actor-Kind": "human"},
		map[string]any{
			"reviewer_id": "usr_bob",
			"decision":    "APPROVED",
			"tree_oid":    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"summary":     "LGTM",
		},
	)
	if rec.Code != http.StatusCreated {
		t.Fatalf("unrelated reviewer approval status = %d (%s), want 201", rec.Code, rec.Body.String())
	}
	var approved review.Review
	if err := json.NewDecoder(rec.Body).Decode(&approved); err != nil {
		t.Fatalf("decode review: %v", err)
	}
	if approved.ActorKind != review.ActorKindHuman {
		t.Fatalf("ActorKind = %q, want human", approved.ActorKind)
	}
	if approved.CommitOID != "2222222222222222222222222222222222222222" {
		t.Fatalf("CommitOID = %q, want head commit OID", approved.CommitOID)
	}
	if approved.TreeOID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("TreeOID = %q, want tree OID", approved.TreeOID)
	}
}

func TestPushUpdatesLastPusherAndPreservesLogicalStaleness(t *testing.T) {
	t.Parallel()

	store := review.NewMemoryStore()
	svc := review.NewService(store)
	ctx := tenant.WithTenant(context.Background(), "acme")

	head1 := "1111111111111111111111111111111111111111"
	tree1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	head2 := "2222222222222222222222222222222222222222"

	pr, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        "repo-push",
		Title:         "Logical staleness PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/stale",
		TargetBranch:  "main",
		HeadCommitOID: head1,
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	rev, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_bob",
		ActorKind:     review.ActorKindHuman,
		Decision:      review.ReviewDecisionApproved,
		CommitOID:     head1,
		TreeOID:       tree1,
	})
	if err != nil {
		t.Fatalf("SubmitReview: %v", err)
	}

	// Simulate a push to feat/stale by usr_dave.
	if err := svc.HandleCoreRefUpdated(ctx, review.CoreRefUpdatedEnvelope{
		TenantID: "acme",
		RepoID:   "repo-push",
		Data: review.CoreRefUpdateData{
			Ref:     "refs/heads/feat/stale",
			OID:     head2,
			PrevOID: head1,
			ULID:    "01JTESTPUSH000000000000001",
			ActorID: "usr_dave",
		},
	}); err != nil {
		t.Fatalf("HandleCoreRefUpdated: %v", err)
	}

	// Verify PR updated last_pusher_id and head_commit_oid.
	updatedPR, err := svc.GetPR(ctx, pr.ID)
	if err != nil {
		t.Fatalf("GetPR: %v", err)
	}
	if updatedPR.HeadCommitOID != head2 {
		t.Fatalf("HeadCommitOID = %q, want %q", updatedPR.HeadCommitOID, head2)
	}
	if updatedPR.LastPusherID != "usr_dave" {
		t.Fatalf("LastPusherID = %q, want usr_dave", updatedPR.LastPusherID)
	}

	// Verify push did NOT mutate dismissed_* columns on the existing review.
	reviews, err := svc.ListReviews(ctx, pr.ID)
	if err != nil {
		t.Fatalf("ListReviews: %v", err)
	}
	if len(reviews) != 1 || reviews[0].ID != rev.ID {
		t.Fatalf("expected 1 review, got %d", len(reviews))
	}
	if reviews[0].DismissedBy != "" || reviews[0].DismissedAt != nil || reviews[0].DismissalReason != "" {
		t.Fatalf("push must NEVER physically dismiss reviews; got dismissed_by=%q dismissed_at=%v reason=%q",
			reviews[0].DismissedBy, reviews[0].DismissedAt, reviews[0].DismissalReason)
	}

	// Eligibility snapshot exposes head2 alongside approval's original commit_oid=head1 & tree_oid=tree1.
	snap, err := svc.GetPREligibility(ctx, pr.ID, head2)
	if err != nil {
		t.Fatalf("GetPREligibility: %v", err)
	}
	if snap.HeadCommitOID != head2 || snap.LastPusherID != "usr_dave" {
		t.Fatalf("unexpected snapshot head/pusher: %+v", snap)
	}
	if len(snap.Approvals) != 1 {
		t.Fatalf("expected 1 logically-stale approval in snapshot, got %d", len(snap.Approvals))
	}
	if snap.Approvals[0].CommitOID != head1 || snap.Approvals[0].TreeOID != tree1 || snap.Approvals[0].ActorKind != review.ActorKindHuman {
		t.Fatalf("approval staleness fields mismatch: %+v", snap.Approvals[0])
	}
}

func TestManualDismissReview_RestrictReviewDismissals(t *testing.T) {
	t.Parallel()

	gateStub := &stubGatePolicyClient{
		policy: &review.GateBranchPolicy{
			RepoID:            "repo-dismiss",
			BranchPattern:     "main",
			RequiredApprovals: 1,
			RestrictReviewDismissals: &review.ReviewDismissalRestriction{
				AllowedRoles:   []string{rbac.RoleMaintainer},
				AllowedTeamIDs: []string{"team_sec"},
				AllowedUserIDs: []string{"usr_release"},
			},
		},
	}
	rbacStub := &dismissalRBACStub{
		roles: map[string]string{
			"usr_alice":      rbac.RoleWrite,
			"usr_bob":        rbac.RoleWrite,
			"usr_carol":      rbac.RoleWrite,
			"usr_release":    rbac.RoleWrite,
			"usr_team_mem":   rbac.RoleWrite,
			"usr_maintainer": rbac.RoleMaintainer,
		},
	}

	store := review.NewMemoryStore()
	svc := review.NewService(store,
		review.WithGatePolicyClient(gateStub),
		review.WithServiceRBACChecker(rbacStub),
	)
	handler := review.NewHandler(svc, review.WithRBACChecker(rbacStub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	pr, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        "repo-dismiss",
		Title:         "Dismissal test PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/dismiss",
		TargetBranch:  "main",
		HeadCommitOID: "3333333333333333333333333333333333333333",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	rev1, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_bob",
		Decision:      review.ReviewDecisionApproved,
	})
	if err != nil {
		t.Fatalf("SubmitReview rev1: %v", err)
	}
	rev2, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_carol",
		Decision:      review.ReviewDecisionChangesRequested,
	})
	if err != nil {
		t.Fatalf("SubmitReview rev2: %v", err)
	}
	rev3, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_bob",
		Decision:      review.ReviewDecisionCommented,
		Summary:       "nit",
	})
	if err != nil {
		t.Fatalf("SubmitReview rev3: %v", err)
	}

	// 1. Unauthorized write-role user cannot dismiss -> 403.
	rec := doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev1.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_alice"},
		map[string]any{"reason": "trying to bypass"},
	)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized dismissal status = %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// 2. Empty reason rejected -> 400.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev1.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_release"},
		map[string]any{"reason": "   "},
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty reason dismissal status = %d (%s), want 400", rec.Code, rec.Body.String())
	}

	// 3. Comment-only review cannot be dismissed -> 409.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev3.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_release"},
		map[string]any{"reason": "not a verdict"},
	)
	if rec.Code != http.StatusConflict {
		t.Fatalf("comment-only dismissal status = %d (%s), want 409", rec.Code, rec.Body.String())
	}

	// 4. Allowed user_id succeeds -> 200 and records dismissed_by/at/reason.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev1.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_release"},
		map[string]any{"reason": "Superseded by security re-review"},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed user dismissal status = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var dismissed review.Review
	if err := json.NewDecoder(rec.Body).Decode(&dismissed); err != nil {
		t.Fatalf("decode dismissed review: %v", err)
	}
	if dismissed.DismissedBy != "usr_release" || dismissed.DismissedAt == nil || dismissed.DismissalReason != "Superseded by security re-review" {
		t.Fatalf("dismissed metadata incomplete: %+v", dismissed)
	}

	// 5. Re-dismissing same review -> 409.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev1.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_maintainer"},
		map[string]any{"reason": "duplicate"},
	)
	if rec.Code != http.StatusConflict {
		t.Fatalf("already-dismissed status = %d (%s), want 409", rec.Code, rec.Body.String())
	}

	// 6. Allowed team member dismisses CHANGES_REQUESTED -> 200.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev2.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_team_mem"},
		map[string]any{"reason": "Reviewer OOO", "actor_team_ids": []string{"team_sec"}},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed team dismissal status = %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// 7. Allowed role (maintainer via RBAC checker) can dismiss a fresh approval.
	rev4, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    "usr_bob",
		Decision:      review.ReviewDecisionApproved,
	})
	if err != nil {
		t.Fatalf("SubmitReview rev4: %v", err)
	}
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev4.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_maintainer"},
		map[string]any{"reason": "Maintainer dismissal"},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("maintainer dismissal status = %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// Eligibility snapshot has 0 active approvals and 0 active changes_requested.
	snap, err := svc.GetPREligibility(ctx, pr.ID, pr.HeadCommitOID)
	if err != nil {
		t.Fatalf("GetPREligibility: %v", err)
	}
	if len(snap.Approvals) != 0 || len(snap.ChangesRequestedBy) != 0 {
		t.Fatalf("expected 0 active approvals/changes_requested after dismissal, got approvals=%d cr=%d",
			len(snap.Approvals), len(snap.ChangesRequestedBy))
	}
}

func TestReviewStateRevMonotonicAndBatchEligibility(t *testing.T) {
	t.Parallel()

	store := review.NewMemoryStore()
	svc := review.NewService(store)
	handler := review.NewHandler(svc)
	ctx := tenant.WithTenant(context.Background(), "acme")

	// Open bottom PR of a 2-PR FULL_STACK_ATOMIC stack.
	pr1, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:         "repo-stack",
		Title:          "Stack #1",
		AuthorID:       "usr_alice",
		SourceBranch:   "feat/stack-1",
		TargetBranch:   "main",
		HeadCommitOID:  "1111111111111111111111111111111111111111",
		BaseCommitOID:  "0000000000000000000000000000000000000000",
		StackMergeMode: review.StackMergeModeFullStackAtomic,
	})
	if err != nil {
		t.Fatalf("OpenPR pr1: %v", err)
	}
	if pr1.ReviewStateRev != 1 {
		t.Fatalf("initial ReviewStateRev = %d, want 1", pr1.ReviewStateRev)
	}

	checkRevIncreased := func(label string, prev int64) int64 {
		t.Helper()
		snap, sErr := svc.GetPREligibility(ctx, pr1.ID, "")
		if sErr != nil {
			t.Fatalf("%s: GetPREligibility: %v", label, sErr)
		}
		if snap.ReviewStateRev <= prev {
			t.Fatalf("%s: ReviewStateRev did not increment: prev=%d, got=%d", label, prev, snap.ReviewStateRev)
		}
		return snap.ReviewStateRev
	}

	revNum := pr1.ReviewStateRev

	// 1. Submit review -> bumps rev.
	r1, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr1.ID,
		ReviewerID:    "usr_bob",
		Decision:      review.ReviewDecisionApproved,
		TreeOID:       "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	if err != nil {
		t.Fatalf("SubmitReview: %v", err)
	}
	revNum = checkRevIncreased("SubmitReview", revNum)

	// 2. Create inline comment -> bumps rev.
	cmt, err := svc.CreateInlineComment(ctx, review.CreateInlineCommentInput{
		PullRequestID: pr1.ID,
		AuthorID:      "usr_bob",
		FilePath:      "main.go",
		LineNumber:    12,
		Body:          "fix typo",
	})
	if err != nil {
		t.Fatalf("CreateInlineComment: %v", err)
	}
	revNum = checkRevIncreased("CreateInlineComment", revNum)

	// 3. Resolve thread -> bumps rev.
	if _, err := svc.SetThreadResolvedBy(ctx, pr1.ID, cmt.ThreadID, true, "usr_alice"); err != nil {
		t.Fatalf("SetThreadResolvedBy(true): %v", err)
	}
	revNum = checkRevIncreased("ResolveThread", revNum)

	// 4. Unresolve thread -> bumps rev.
	if _, err := svc.SetThreadResolvedBy(ctx, pr1.ID, cmt.ThreadID, false, "usr_bob"); err != nil {
		t.Fatalf("SetThreadResolvedBy(false): %v", err)
	}
	revNum = checkRevIncreased("UnresolveThread", revNum)

	// 5. Dismiss review -> bumps rev.
	if _, err := svc.DismissReview(ctx, review.DismissReviewInput{
		PullRequestID: pr1.ID,
		ReviewID:      r1.ID,
		ActorID:       "usr_bob",
		Reason:        "re-evaluating",
	}); err != nil {
		t.Fatalf("DismissReview: %v", err)
	}
	revNum = checkRevIncreased("DismissReview", revNum)

	// 6. Toggle draft -> bumps rev.
	draftTrue := true
	if _, err := svc.UpdatePR(ctx, pr1.ID, review.UpdatePRInput{Draft: &draftTrue}); err != nil {
		t.Fatalf("UpdatePR(draft=true): %v", err)
	}
	revNum = checkRevIncreased("ToggleDraft", revNum)

	// 7. Push -> bumps rev.
	newHead1 := "1111111111111111111111111111111111111112"
	if err := svc.HandleCoreRefUpdated(ctx, review.CoreRefUpdatedEnvelope{
		TenantID: "acme",
		RepoID:   "repo-stack",
		Data: review.CoreRefUpdateData{
			Ref:     "refs/heads/feat/stack-1",
			OID:     newHead1,
			PrevOID: pr1.HeadCommitOID,
			ULID:    "01JTESTREV0000000000000001",
			ActorID: "usr_alice",
		},
	}); err != nil {
		t.Fatalf("HandleCoreRefUpdated: %v", err)
	}
	revNum = checkRevIncreased("Push", revNum)

	// Re-approve PR1 and resolve thread; open child PR2 stacked on PR1.
	draftFalse := false
	_, _ = svc.UpdatePR(ctx, pr1.ID, review.UpdatePRInput{Draft: &draftFalse})
	_, _ = svc.SetThreadResolvedBy(ctx, pr1.ID, cmt.ThreadID, true, "usr_alice")
	_, _ = svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr1.ID,
		ReviewerID:    "usr_bob",
		ActorKind:     review.ActorKindHuman,
		Decision:      review.ReviewDecisionApproved,
		CommitOID:     newHead1,
		TreeOID:       "cccccccccccccccccccccccccccccccccccccccc",
	})

	pr2, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:         "repo-stack",
		Title:          "Stack #2",
		AuthorID:       "agt_dev",
		InitiatorID:    "usr_carol",
		SourceBranch:   "feat/stack-2",
		TargetBranch:   "feat/stack-1",
		HeadCommitOID:  "2222222222222222222222222222222222222222",
		BaseCommitOID:  newHead1,
		StackMergeMode: review.StackMergeModeFullStackAtomic,
	})
	if err != nil {
		t.Fatalf("OpenPR pr2: %v", err)
	}
	_, _ = svc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr2.ID,
		ReviewerID:    "usr_dave",
		ActorKind:     review.ActorKindHuman,
		Decision:      review.ReviewDecisionApproved,
		CommitOID:     pr2.HeadCommitOID,
		TreeOID:       "dddddddddddddddddddddddddddddddddddddddd",
	})

	// Single GET /v1/prs/{pr_id}/eligibility?head_oid=...
	singleRec := doJSONReq(t, handler, http.MethodGet, "/v1/prs/"+pr1.ID+"/eligibility?head_oid="+newHead1, "acme", nil, nil)
	if singleRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/prs/{pr_id}/eligibility status = %d (%s), want 200", singleRec.Code, singleRec.Body.String())
	}
	var singleSnap review.PREligibilitySnapshot
	if err := json.NewDecoder(singleRec.Body).Decode(&singleSnap); err != nil {
		t.Fatalf("decode single snapshot: %v", err)
	}
	if singleSnap.ReviewStateRev <= revNum || len(singleSnap.Approvals) != 1 || singleSnap.UnresolvedThreadCount != 0 {
		t.Fatalf("unexpected single snapshot: %+v", singleSnap)
	}

	// Single GET with stale head_oid -> 409.
	staleRec := doJSONReq(t, handler, http.MethodGet, "/v1/prs/"+pr1.ID+"/eligibility?head_oid=deadbeef", "acme", nil, nil)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale head_oid status = %d (%s), want 409", staleRec.Code, staleRec.Body.String())
	}

	// Batch POST /v1/prs/eligibility:batch for FULL_STACK_ATOMIC group.
	batchRec := doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme", nil, map[string]any{
		"tenant_id": "acme",
		"repo_id":   "repo-stack",
		"items": []map[string]string{
			{"pr_id": pr1.ID, "head_oid": newHead1},
			{"pr_id": pr2.ID, "head_oid": pr2.HeadCommitOID},
		},
	})
	if batchRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/prs/eligibility:batch status = %d (%s), want 200", batchRec.Code, batchRec.Body.String())
	}
	var batchResp review.BatchEligibilityResponse
	if err := json.NewDecoder(batchRec.Body).Decode(&batchResp); err != nil {
		t.Fatalf("decode batch response: %v", err)
	}
	if len(batchResp.Snapshots) != 2 {
		t.Fatalf("expected 2 batch snapshots, got %d", len(batchResp.Snapshots))
	}
	if batchResp.Snapshots[0].PullRequestID != pr1.ID || batchResp.Snapshots[1].PullRequestID != pr2.ID {
		t.Fatalf("batch order mismatch: %+v", batchResp.Snapshots)
	}
	if batchResp.Snapshots[1].InitiatorID != "usr_carol" || batchResp.Snapshots[1].AuthorID != "agt_dev" {
		t.Fatalf("pr2 SoD fields mismatch: %+v", batchResp.Snapshots[1])
	}

	// Batch validation checks: cross-tenant -> 403, empty -> 400, >50 -> 400.
	crossRec := doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme", nil, map[string]any{
		"tenant_id": "other-tenant",
		"repo_id":   "repo-stack",
		"items":     []map[string]string{{"pr_id": pr1.ID}},
	})
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant batch status = %d (%s), want 403", crossRec.Code, crossRec.Body.String())
	}

	emptyRec := doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme", nil, map[string]any{
		"tenant_id": "acme",
		"repo_id":   "repo-stack",
		"items":     []map[string]string{},
	})
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("empty batch status = %d (%s), want 400", emptyRec.Code, emptyRec.Body.String())
	}

	tooMany := make([]map[string]string, 51)
	for i := range tooMany {
		tooMany[i] = map[string]string{"pr_id": pr1.ID}
	}
	overRec := doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme", nil, map[string]any{
		"tenant_id": "acme",
		"repo_id":   "repo-stack",
		"items":     tooMany,
	})
	if overRec.Code != http.StatusBadRequest {
		t.Fatalf(">50 items batch status = %d (%s), want 400", overRec.Code, overRec.Body.String())
	}
}
