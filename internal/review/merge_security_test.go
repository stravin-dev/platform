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

type spyRBACChecker struct {
	roleByActor   map[string]string
	lastMinRole   string
	lastRepoID    string
	lastPrincipal string
}

var roleRank = map[string]int{
	rbac.RoleRead:       1,
	rbac.RoleWrite:      2,
	rbac.RoleMaintainer: 3,
	rbac.RoleAdmin:      4,
	rbac.RoleOwner:      5,
}

func (c *spyRBACChecker) CheckPermission(_ context.Context, _, principalID, repoID, minimumRole string) (bool, error) {
	c.lastPrincipal = principalID
	c.lastRepoID = repoID
	c.lastMinRole = minimumRole
	held := c.roleByActor[principalID]
	return roleRank[held] >= roleRank[minimumRole] && roleRank[minimumRole] > 0, nil
}

type stubGatePolicyClient struct {
	policy *GateBranchPolicy
	err    error
	calls  int
}

func (s *stubGatePolicyClient) GetBranchPolicy(_ context.Context, _, _, _, _ string) (*GateBranchPolicy, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.policy, nil
}

type stubGateMergeExecutor struct {
	protected bool
	err       error
	onMerge   func(req GateMergeRequest) (*GateMergeResponse, error)
}

func (s *stubGateMergeExecutor) HasActiveProtectedRules(_ context.Context, _, _, _, _ string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return s.protected, nil
}

func (s *stubGateMergeExecutor) ExecuteGateMerge(_ context.Context, _ string, req GateMergeRequest) (*GateMergeResponse, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.onMerge != nil {
		return s.onMerge(req)
	}
	return &GateMergeResponse{DecisionID: "dec_stub", MergedCommitOID: req.HeadOID, EnforcedResult: "PASSED"}, nil
}

type spyMergeRefsGitData struct {
	InMemoryGitDataClient
	mergeRefsCalls int
}

func (g *spyMergeRefsGitData) MergeRefs(_ context.Context, req *MergeRefsRequest) (*MergeRefsResponse, error) {
	g.mergeRefsCalls++
	return &MergeRefsResponse{MergeCommitOID: "cccc3333dddd4444eeee5555ffff666677778888"}, nil
}

func TestMergePR_HTTP_RequiresRoleMaintainer(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	checker := &spyRBACChecker{
		roleByActor: map[string]string{
			"usr_writer":     rbac.RoleWrite,
			"usr_maintainer": rbac.RoleMaintainer,
		},
	}
	h := NewHandler(svc, WithRBACChecker(checker))

	ctx := tenant.WithTenant(context.Background(), "acme")
	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       "acme/core",
		Title:        "Needs maintainer to merge",
		AuthorID:     "usr_writer",
		SourceBranch: "feat/x",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	// RoleWrite must be rejected with 403 Forbidden.
	req := httptest.NewRequest(http.MethodPost, "/v1/repos/acme%2Fcore/pulls/"+pr.ID+"/merge", bytes.NewReader([]byte(`{}`)))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(rbac.ActorHeaderName, "usr_writer")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RoleWrite merge status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}
	if checker.lastMinRole != rbac.RoleMaintainer {
		t.Fatalf("RBAC minimumRole = %q, want %q", checker.lastMinRole, rbac.RoleMaintainer)
	}

	// RoleMaintainer is allowed past RBAC.
	req = httptest.NewRequest(http.MethodPost, "/v1/repos/acme%2Fcore/pulls/"+pr.ID+"/merge", bytes.NewReader([]byte(`{}`)))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(rbac.ActorHeaderName, "usr_maintainer")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RoleMaintainer merge status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
}

func TestMergePR_EnforcesBranchProtectionFailClosed(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	t.Run("rejects direct merge when MergeQueueEnabled is true", func(t *testing.T) {
		store := NewMemoryStore()
		pub := &fakePublisher{}
		gateClient := &stubGatePolicyClient{
			policy: &GateBranchPolicy{
				RepoID:            "acme/core",
				BranchPattern:     "main",
				MergeQueueEnabled: true,
			},
		}
		svc := NewService(store, WithEventPublisher(pub), WithGatePolicyClient(gateClient))
		pr, err := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/core",
			Title:        "Protected PR",
			AuthorID:     "usr_alice",
			SourceBranch: "feat/mq",
			TargetBranch: "main",
		})
		if err != nil {
			t.Fatalf("OpenPR: %v", err)
		}

		_, err = svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"})
		if !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("MergePR error = %v, want ErrPolicyBlocked", err)
		}
		got, _ := svc.GetPR(ctx, pr.ID)
		if got.State != PRStateOpen {
			t.Fatalf("PR state = %s, want OPEN", got.State)
		}
	})

	t.Run("enforces required approvals, changes requested, unresolved threads, and signatures", func(t *testing.T) {
		store := NewMemoryStore()
		gateClient := &stubGatePolicyClient{
			policy: &GateBranchPolicy{
				RepoID:               "acme/core",
				BranchPattern:        "main",
				RequiredApprovals:    2,
				RequireSignedCommits: true,
				MergeQueueEnabled:    false,
			},
		}
		svc := NewService(store, WithGatePolicyClient(gateClient))
		pr, err := svc.OpenPR(ctx, OpenPRInput{
			RepoID:        "acme/core",
			Title:         "Needs reviews and signature",
			AuthorID:      "usr_alice",
			SourceBranch:  "feat/sec",
			TargetBranch:  "main",
			HeadCommitOID: "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
		})
		if err != nil {
			t.Fatalf("OpenPR: %v", err)
		}

		// 0 approvals -> blocked
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"}); !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("expected ErrPolicyBlocked with 0 approvals, got %v", err)
		}

		// 1 approval -> still blocked
		_, _ = svc.SubmitReview(ctx, SubmitReviewInput{PullRequestID: pr.ID, ReviewerID: "usr_rev1", Decision: ReviewDecisionApproved})
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"}); !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("expected ErrPolicyBlocked with 1/2 approvals, got %v", err)
		}

		// 2 approvals, but unsigned commit -> blocked
		_, _ = svc.SubmitReview(ctx, SubmitReviewInput{PullRequestID: pr.ID, ReviewerID: "usr_rev2", Decision: ReviewDecisionApproved})
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"}); !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("expected ErrPolicyBlocked for unsigned commit, got %v", err)
		}

		// Mark commit signature verified
		pr.HeadSignatureStatus = SignatureStatusVerified
		if err := store.UpdatePullRequest(ctx, pr); err != nil {
			t.Fatalf("UpdatePullRequest: %v", err)
		}

		// Add unresolved inline comment thread -> blocked
		c, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
			PullRequestID: pr.ID,
			AuthorID:      "usr_rev1",
			FilePath:      "main.go",
			LineNumber:    10,
			Body:          "fix nil check",
		})
		if err != nil {
			t.Fatalf("CreateInlineComment: %v", err)
		}
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"}); !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("expected ErrPolicyBlocked for unresolved thread, got %v", err)
		}
		_, _ = svc.SetThreadResolved(ctx, pr.ID, c.ThreadID, true)

		// Reviewer 2 requests changes -> blocked
		_, _ = svc.SubmitReview(ctx, SubmitReviewInput{PullRequestID: pr.ID, ReviewerID: "usr_rev2", Decision: ReviewDecisionChangesRequested})
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"}); !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("expected ErrPolicyBlocked for changes requested, got %v", err)
		}

		// Reviewer 2 approves again -> all requirements met -> merge succeeds!
		_, _ = svc.SubmitReview(ctx, SubmitReviewInput{PullRequestID: pr.ID, ReviewerID: "usr_rev2", Decision: ReviewDecisionApproved})
		res, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"})
		if err != nil || len(res.MergedPRs) != 1 || res.MergedPRs[0].State != PRStateMerged {
			t.Fatalf("expected merge success, got res=%+v err=%v", res, err)
		}
	})

	t.Run("routes protected direct merge with required checks to Gate POST /v1/merges instead of hard-blocking or calling MergeRefs", func(t *testing.T) {
		store := NewMemoryStore()
		var gateMergeCalls int
		var lastReq GateMergeRequest
		exec := &stubGateMergeExecutor{
			protected: true,
			onMerge: func(req GateMergeRequest) (*GateMergeResponse, error) {
				gateMergeCalls++
				lastReq = req
				return &GateMergeResponse{
					DecisionID:      "dec_01",
					MergedCommitOID: "9999999999999999999999999999999999999999",
					EnforcedResult:  "PASSED",
				}, nil
			},
		}
		gateClient := &stubGatePolicyClient{
			policy: &GateBranchPolicy{
				RepoID:         "acme/core",
				BranchPattern:  "main",
				RequiredChecks: []GateRequiredCheck{{CheckName: "ci/test", AppID: "stravin-run"}},
			},
		}
		gitSpy := &spyMergeRefsGitData{}
		svc := NewService(store, WithGitDataClient(gitSpy), WithGatePolicyClient(gateClient), WithGateMergeExecutor(exec))
		pr, _ := svc.OpenPR(ctx, OpenPRInput{
			RepoID:        "acme/core",
			Title:         "Needs CI",
			AuthorID:      "usr_alice",
			SourceBranch:  "feat/ci",
			TargetBranch:  "main",
			HeadCommitOID: "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
		})
		res, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint", Method: "squash"})
		if err != nil {
			t.Fatalf("MergePR via Gate failed: %v", err)
		}
		if gateMergeCalls != 1 || lastReq.PullRequestID != pr.ID || lastReq.MergeMethod != "squash" {
			t.Fatalf("unexpected Gate merge call: calls=%d req=%+v", gateMergeCalls, lastReq)
		}
		if gitSpy.mergeRefsCalls != 0 {
			t.Fatalf("Core MergeRefs MUST NOT be called for protected refs, got %d calls", gitSpy.mergeRefsCalls)
		}
		if res.MergeCommitOID != "9999999999999999999999999999999999999999" {
			t.Fatalf("MergeCommitOID = %q, want Gate result OID", res.MergeCommitOID)
		}

		// Unprotected ref still uses Core MergeRefs.
		exec.protected = false
		gateClient.policy = nil
		prUnprot, _ := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/core",
			Title:        "Unprotected feature",
			AuthorID:     "usr_alice",
			SourceBranch: "feat/sub",
			TargetBranch: "feat/base",
		})
		if _, err := svc.MergePR(ctx, prUnprot.ID, MergePRInput{ActorID: "usr_maint"}); err != nil {
			t.Fatalf("unprotected MergePR failed: %v", err)
		}
		if gitSpy.mergeRefsCalls != 1 {
			t.Fatalf("expected 1 Core MergeRefs call for unprotected ref, got %d", gitSpy.mergeRefsCalls)
		}

		// Gate unavailable on protected ref fails closed with ErrGateUnavailable (503).
		exec.protected = true
		exec.err = ErrGateUnavailable
		prDown, _ := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/core",
			Title:        "Gate down protected",
			AuthorID:     "usr_alice",
			SourceBranch: "feat/down2",
			TargetBranch: "main",
		})
		if _, err := svc.MergePR(ctx, prDown.ID, MergePRInput{ActorID: "usr_maint"}); !errors.Is(err, ErrGateUnavailable) {
			t.Fatalf("expected ErrGateUnavailable when Gate is down, got %v", err)
		}
	})

	t.Run("fails closed on gate lookup error", func(t *testing.T) {
		store := NewMemoryStore()
		gateClient := &stubGatePolicyClient{
			err: errors.New("gate unavailable"),
		}
		svc := NewService(store, WithGatePolicyClient(gateClient))
		pr, _ := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/core",
			Title:        "Gate down",
			AuthorID:     "usr_alice",
			SourceBranch: "feat/down",
			TargetBranch: "main",
		})
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_maint"}); !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("expected ErrPolicyBlocked on gate outage, got %v", err)
		}
	})

	t.Run("enforces branch policy across FULL_STACK_ATOMIC members", func(t *testing.T) {
		store := NewMemoryStore()
		gateClient := &stubGatePolicyClient{
			policy: &GateBranchPolicy{
				RepoID:            "acme/core",
				BranchPattern:     "main",
				RequiredApprovals: 1,
			},
		}
		svc := NewService(store, WithGatePolicyClient(gateClient))
		pr1, _ := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/core",
			Title:        "Stack 1",
			AuthorID:     "usr_alice",
			SourceBranch: "feat/s1",
			TargetBranch: "main",
		})
		pr2, _ := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/core",
			Title:        "Stack 2",
			AuthorID:     "usr_alice",
			SourceBranch: "feat/s2",
			TargetBranch: "feat/s1",
		})
		// Approve only pr1, leave pr2 unapproved -> atomic merge must fail closed!
		_, _ = svc.SubmitReview(ctx, SubmitReviewInput{PullRequestID: pr1.ID, ReviewerID: "usr_rev", Decision: ReviewDecisionApproved})
		if _, err := svc.MergePR(ctx, pr2.ID, MergePRInput{MergeMode: StackMergeModeFullStackAtomic, ActorID: "usr_maint"}); !errors.Is(err, ErrPolicyBlocked) {
			t.Fatalf("expected ErrPolicyBlocked for unapproved stack member, got %v", err)
		}
		// Approve pr2 as well -> atomic merge succeeds!
		_, _ = svc.SubmitReview(ctx, SubmitReviewInput{PullRequestID: pr2.ID, ReviewerID: "usr_rev", Decision: ReviewDecisionApproved})
		res, err := svc.MergePR(ctx, pr2.ID, MergePRInput{MergeMode: StackMergeModeFullStackAtomic, ActorID: "usr_maint"})
		if err != nil || len(res.MergedPRs) != 2 {
			t.Fatalf("expected 2 merged stack PRs, got res=%+v err=%v", res, err)
		}
	})
}

func TestHTTPGatePolicyClient(t *testing.T) {
	var gotTenant, gotActor, gotPath string
	statusToReturn := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTenant = r.Header.Get(tenant.HeaderName)
		gotActor = r.Header.Get(rbac.ActorHeaderName)
		gotPath = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusToReturn)
		if statusToReturn == http.StatusOK {
			_ = json.NewEncoder(w).Encode(GateBranchPolicy{
				RepoID:            "acme/core",
				BranchPattern:     "main",
				RequiredApprovals: 1,
				MergeQueueEnabled: true,
			})
		}
	}))
	defer srv.Close()

	client := NewHTTPGatePolicyClient(srv.URL, srv.Client())
	ctx := context.Background()

	pol, err := client.GetBranchPolicy(ctx, "acme", "acme/core", "main", "usr_maint")
	if err != nil || pol == nil || !pol.MergeQueueEnabled || pol.RequiredApprovals != 1 {
		t.Fatalf("GetBranchPolicy(200) = (%+v, %v)", pol, err)
	}
	if gotTenant != "acme" || gotActor != "usr_maint" || gotPath != "/v1/repos/acme%2Fcore/policies/main" {
		t.Fatalf("unexpected request: tenant=%q actor=%q path=%q", gotTenant, gotActor, gotPath)
	}

	statusToReturn = http.StatusNotFound
	pol, err = client.GetBranchPolicy(ctx, "acme", "acme/core", "unprotected", "usr_maint")
	if err != nil || pol != nil {
		t.Fatalf("GetBranchPolicy(404) = (%+v, %v), want (nil, nil)", pol, err)
	}

	statusToReturn = http.StatusInternalServerError
	if _, err := client.GetBranchPolicy(ctx, "acme", "acme/core", "main", "usr_maint"); err == nil {
		t.Fatalf("GetBranchPolicy(500) expected error, got nil")
	}
}
