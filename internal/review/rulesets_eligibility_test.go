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

type actorTeamStub struct {
	teams map[string][]string // principalID -> teamIDs
	err   error
}

func (s *actorTeamStub) ListActorTeamIDs(_ context.Context, _, actorID, _ string) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.teams[actorID], nil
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
	teamStub := &actorTeamStub{
		teams: map[string][]string{
			"usr_team_mem": {"team_sec"},
		},
	}

	store := review.NewMemoryStore()
	svc := review.NewService(store,
		review.WithGatePolicyClient(gateStub),
		review.WithServiceRBACChecker(rbacStub),
		review.WithActorTeamResolver(teamStub),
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

	// 1b. Security: write-role user spoofing actor_role in JSON body MUST be rejected -> 403.
	for _, spoofRole := range []string{"admin", "owner", "maintainer"} {
		rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev1.ID+"/dismiss", "acme",
			map[string]string{rbac.ActorHeaderName: "usr_alice"},
			map[string]any{"reason": "spoofing role", "actor_role": spoofRole},
		)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("spoofed actor_role=%q status = %d (%s), want 403", spoofRole, rec.Code, rec.Body.String())
		}
	}

	// 1c. Security: write-role user spoofing actor_team_ids in JSON body MUST be rejected -> 403.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev1.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_alice"},
		map[string]any{"reason": "spoofing team", "actor_team_ids": []string{"team_sec"}},
	)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("spoofed actor_team_ids status = %d (%s), want 403", rec.Code, rec.Body.String())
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

	// 6. Allowed team member (verified server-side via ActorTeamResolver, NOT request body) dismisses CHANGES_REQUESTED -> 200.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/repos/repo-dismiss/pulls/"+pr.ID+"/reviews/"+rev2.ID+"/dismiss", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_team_mem"},
		map[string]any{"reason": "Reviewer OOO"},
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

type repoScopedRBACStub struct {
	grants map[string]map[string]string // principalID -> repoID -> role
}

func (s *repoScopedRBACStub) CheckPermission(_ context.Context, _, principalID, repoID, minimumRole string) (bool, error) {
	repos, ok := s.grants[principalID]
	if !ok {
		return false, nil
	}
	role, ok := repos[repoID]
	if !ok {
		return false, nil
	}
	return roleRankForTest(role) >= roleRankForTest(minimumRole), nil
}

func TestBatchPREligibility_RBACAndEdgeCases(t *testing.T) {
	t.Parallel()

	rbacStub := &repoScopedRBACStub{
		grants: map[string]map[string]string{
			"usr_reader_a": {"repo-a": rbac.RoleRead},
			"usr_both":     {"repo-a": rbac.RoleRead, "repo-b": rbac.RoleRead},
		},
	}

	store := review.NewMemoryStore()
	svc := review.NewService(store, review.WithServiceRBACChecker(rbacStub))
	handler := review.NewHandler(svc, review.WithRBACChecker(rbacStub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	prA, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        "repo-a",
		Title:         "Private repo A PR",
		AuthorID:      "usr_author",
		SourceBranch:  "feat/a",
		TargetBranch:  "main",
		HeadCommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR prA: %v", err)
	}
	prB, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        "repo-b",
		Title:         "Private repo B PR",
		AuthorID:      "usr_author",
		SourceBranch:  "feat/b",
		TargetBranch:  "main",
		HeadCommitOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR prB: %v", err)
	}

	// 1. Omitting repo_id without authentication MUST fail closed -> 401.
	rec := doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme", nil, map[string]any{
		"items": []map[string]string{{"pr_id": prA.ID}},
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated batch without repo_id status = %d (%s), want 401", rec.Code, rec.Body.String())
	}

	// 2. Omitting repo_id as unauthorized user MUST fail closed -> 403.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_outsider"},
		map[string]any{"items": []map[string]string{{"pr_id": prA.ID}}},
	)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized batch without repo_id status = %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// 3. Omitting repo_id with partial access (repo-a ok, repo-b denied) MUST fail closed -> 403.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_reader_a"},
		map[string]any{"items": []map[string]string{{"pr_id": prA.ID}, {"pr_id": prB.ID}}},
	)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("partial-access batch without repo_id status = %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// 4. Authorized caller with empty repo_id across both repos succeeds -> 200 in input order.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_both"},
		map[string]any{"items": []map[string]string{{"pr_id": prB.ID}, {"pr_id": prA.ID}}},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized multi-repo batch status = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var resp review.BatchEligibilityResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode batch response: %v", err)
	}
	if len(resp.Snapshots) != 2 || resp.Snapshots[0].PullRequestID != prB.ID || resp.Snapshots[1].PullRequestID != prA.ID {
		t.Fatalf("unexpected batch snapshots order: %+v", resp.Snapshots)
	}

	// 5. Missing PR ID in batch -> 404.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_both"},
		map[string]any{
			"repo_id": "repo-a",
			"items":   []map[string]string{{"pr_id": prA.ID}, {"pr_id": "pr_missing"}},
		},
	)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing PR in batch status = %d (%s), want 404", rec.Code, rec.Body.String())
	}

	// 6. Repo mismatch when repo_id is specified -> 404.
	rec = doJSONReq(t, handler, http.MethodPost, "/v1/prs/eligibility:batch", "acme",
		map[string]string{rbac.ActorHeaderName: "usr_both"},
		map[string]any{
			"repo_id": "repo-a",
			"items":   []map[string]string{{"pr_id": prB.ID}},
		},
	)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("repo mismatch in batch status = %d (%s), want 404", rec.Code, rec.Body.String())
	}
}

type countingStore struct {
	review.Store
	getPRCalls        int
	getPRsBatchCalls  int
	listRevCalls      int
	listRevBatchCalls int
	listCmtCalls      int
	listCmtBatchCalls int
	getSigCalls       int
	getSigsBatchCalls int
}

func (c *countingStore) GetPullRequest(ctx context.Context, tenantID, prID string) (*review.PullRequest, error) {
	c.getPRCalls++
	return c.Store.GetPullRequest(ctx, tenantID, prID)
}

func (c *countingStore) GetPullRequestsByIDs(ctx context.Context, tenantID string, prIDs []string) ([]*review.PullRequest, error) {
	c.getPRsBatchCalls++
	return c.Store.GetPullRequestsByIDs(ctx, tenantID, prIDs)
}

func (c *countingStore) ListReviews(ctx context.Context, tenantID, prID string) ([]*review.Review, error) {
	c.listRevCalls++
	return c.Store.ListReviews(ctx, tenantID, prID)
}

func (c *countingStore) ListReviewsByPRIDs(ctx context.Context, tenantID string, prIDs []string) (map[string][]*review.Review, error) {
	c.listRevBatchCalls++
	return c.Store.ListReviewsByPRIDs(ctx, tenantID, prIDs)
}

func (c *countingStore) ListInlineComments(ctx context.Context, tenantID, prID string) ([]*review.InlineComment, error) {
	c.listCmtCalls++
	return c.Store.ListInlineComments(ctx, tenantID, prID)
}

func (c *countingStore) ListInlineCommentsByPRIDs(ctx context.Context, tenantID string, prIDs []string) (map[string][]*review.InlineComment, error) {
	c.listCmtBatchCalls++
	return c.Store.ListInlineCommentsByPRIDs(ctx, tenantID, prIDs)
}

func (c *countingStore) GetCommitSignature(ctx context.Context, tenantID, repoID, commitOID string) (*review.CommitSignature, error) {
	c.getSigCalls++
	return c.Store.GetCommitSignature(ctx, tenantID, repoID, commitOID)
}

func (c *countingStore) GetCommitSignaturesByCommits(ctx context.Context, tenantID string, keys []review.CommitSignatureKey) (map[review.CommitSignatureKey]*review.CommitSignature, error) {
	c.getSigsBatchCalls++
	return c.Store.GetCommitSignaturesByCommits(ctx, tenantID, keys)
}

func TestGetPREligibilityBatch_ConstantStoreRoundTrips(t *testing.T) {
	t.Parallel()

	base := review.NewMemoryStore()
	spy := &countingStore{Store: base}
	svc := review.NewService(spy)
	ctx := tenant.WithTenant(context.Background(), "acme")

	const batchN = 10
	items := make([]review.BatchEligibilityItem, 0, batchN+1)
	prIDs := make([]string, 0, batchN)
	for i := range batchN {
		headOID := strings.Repeat(string(rune('a'+i)), 40)
		pr, err := svc.OpenPR(ctx, review.OpenPRInput{
			RepoID:        "repo-batch",
			Title:         "Batch PR",
			AuthorID:      "usr_author",
			SourceBranch:  "feat/batch-" + string(rune('a'+i)),
			TargetBranch:  "main",
			HeadCommitOID: headOID,
			BaseCommitOID: "0000000000000000000000000000000000000000",
		})
		if err != nil {
			t.Fatalf("OpenPR %d: %v", i, err)
		}
		if _, err := svc.SubmitReview(ctx, review.SubmitReviewInput{
			PullRequestID: pr.ID,
			ReviewerID:    "usr_reviewer",
			Decision:      review.ReviewDecisionApproved,
			CommitOID:     headOID,
		}); err != nil {
			t.Fatalf("SubmitReview %d: %v", i, err)
		}
		if i%2 == 0 {
			if err := base.UpsertCommitSignature(ctx, &review.CommitSignature{
				TenantID:  "acme",
				ID:        "sig_" + pr.ID,
				RepoID:    "repo-batch",
				CommitOID: headOID,
				Status:    review.SignatureStatusVerified,
			}); err != nil {
				t.Fatalf("UpsertCommitSignature %d: %v", i, err)
			}
		}
		prIDs = append(prIDs, pr.ID)
		items = append(items, review.BatchEligibilityItem{PullRequestID: pr.ID, HeadOID: headOID})
	}
	// Include a duplicate item to verify input ordering and deduplication.
	items = append(items, items[0])

	// Reset counters after setup.
	spy.getPRCalls, spy.getPRsBatchCalls = 0, 0
	spy.listRevCalls, spy.listRevBatchCalls = 0, 0
	spy.listCmtCalls, spy.listCmtBatchCalls = 0, 0
	spy.getSigCalls, spy.getSigsBatchCalls = 0, 0

	resp, err := svc.GetPREligibilityBatch(ctx, review.BatchEligibilityRequest{
		TenantID: "acme",
		RepoID:   "repo-batch",
		Items:    items,
	})
	if err != nil {
		t.Fatalf("GetPREligibilityBatch: %v", err)
	}
	if len(resp.Snapshots) != len(items) {
		t.Fatalf("snapshots len = %d, want %d", len(resp.Snapshots), len(items))
	}
	for i, id := range prIDs {
		snap := resp.Snapshots[i]
		if snap.PullRequestID != id {
			t.Fatalf("snapshot[%d].PullRequestID = %s, want %s", i, snap.PullRequestID, id)
		}
		if len(snap.Approvals) != 1 {
			t.Fatalf("snapshot[%d].Approvals = %d, want 1", i, len(snap.Approvals))
		}
		wantSig := i%2 == 0
		if snap.SignatureVerified != wantSig {
			t.Fatalf("snapshot[%d].SignatureVerified = %v, want %v", i, snap.SignatureVerified, wantSig)
		}
	}
	if resp.Snapshots[batchN].PullRequestID != prIDs[0] {
		t.Fatalf("duplicate trailing item mismatch: got %s, want %s", resp.Snapshots[batchN].PullRequestID, prIDs[0])
	}

	// Verify O(1) batched queries (zero per-PR N+1 calls).
	if spy.getPRCalls != 0 || spy.listRevCalls != 0 || spy.listCmtCalls != 0 || spy.getSigCalls != 0 {
		t.Fatalf("N+1 per-PR calls detected: getPR=%d listRev=%d listCmt=%d getSig=%d",
			spy.getPRCalls, spy.listRevCalls, spy.listCmtCalls, spy.getSigCalls)
	}
	if spy.getPRsBatchCalls != 1 || spy.listRevBatchCalls != 1 || spy.listCmtBatchCalls != 1 || spy.getSigsBatchCalls != 1 {
		t.Fatalf("expected 1 batched call each, got prs=%d rev=%d cmt=%d sig=%d",
			spy.getPRsBatchCalls, spy.listRevBatchCalls, spy.listCmtBatchCalls, spy.getSigsBatchCalls)
	}
}

func TestHTTPActorTeamResolver(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/rbac/provenance" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get(tenant.HeaderName) != "acme" || r.Header.Get(rbac.ActorHeaderName) != "usr_team_mem" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("principal_id") != "usr_team_mem" || r.URL.Query().Get("target") != "repo-dismiss" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"entries":[{"source":"direct_repo","role":"write"},{"source":"team_overlay","team_id":"team_sec"},{"source":"team_overlay","team_id":"team_sec"},{"source":"team_overlay","team_id":"team_ops"}]}`))
	}))
	defer srv.Close()

	resolver := review.NewHTTPActorTeamResolver(srv.URL, srv.Client())
	teams, err := resolver.ListActorTeamIDs(context.Background(), "acme", "usr_team_mem", "repo-dismiss")
	if err != nil {
		t.Fatalf("ListActorTeamIDs: %v", err)
	}
	if len(teams) != 2 || teams[0] != "team_sec" || teams[1] != "team_ops" {
		t.Fatalf("teams = %v, want [team_sec team_ops]", teams)
	}

	// Non-200 fails closed with error.
	if _, err := resolver.ListActorTeamIDs(context.Background(), "acme", "usr_other", "repo-dismiss"); err == nil {
		t.Fatalf("expected error on 401 provenance response")
	}
}

func TestUpdatePullRequest_PreservesConcurrentReviewStateRev(t *testing.T) {
	t.Parallel()

	store := review.NewMemoryStore()
	svc := review.NewService(store)
	ctx := tenant.WithTenant(context.Background(), "acme")

	pr, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        "repo-rev",
		Title:         "Initial",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/rev",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	// Simulate a stale PR copy while a concurrent IncrementReviewStateRev advances the stored rev.
	staleCopy := *pr
	rev2, err := store.IncrementReviewStateRev(ctx, "acme", pr.ID)
	if err != nil || rev2 != 2 {
		t.Fatalf("IncrementReviewStateRev = (%d, %v), want (2, nil)", rev2, err)
	}
	staleCopy.Title = "Updated Title"
	if err := store.UpdatePullRequest(ctx, &staleCopy); err != nil {
		t.Fatalf("UpdatePullRequest: %v", err)
	}
	got, err := store.GetPullRequest(ctx, "acme", pr.ID)
	if err != nil {
		t.Fatalf("GetPullRequest: %v", err)
	}
	if got.ReviewStateRev != 2 {
		t.Fatalf("UpdatePullRequest clobbered ReviewStateRev: got %d, want 2", got.ReviewStateRev)
	}

	// ClosePR and ReopenPR must each atomically advance ReviewStateRev.
	closed, err := svc.ClosePR(ctx, pr.ID, "usr_alice")
	if err != nil {
		t.Fatalf("ClosePR: %v", err)
	}
	if closed.ReviewStateRev != 3 {
		t.Fatalf("ClosePR ReviewStateRev = %d, want 3", closed.ReviewStateRev)
	}
	reopened, err := svc.ReopenPR(ctx, pr.ID, "usr_alice")
	if err != nil {
		t.Fatalf("ReopenPR: %v", err)
	}
	if reopened.ReviewStateRev != 4 {
		t.Fatalf("ReopenPR ReviewStateRev = %d, want 4", reopened.ReviewStateRev)
	}
}
