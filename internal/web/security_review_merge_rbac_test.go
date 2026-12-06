package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestSecurity_PRMergeRequiresMaintainerAndBranchPolicy(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())

	gateSvc := gate.NewService(gate.NewMemoryStore())
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	reviewSvc := review.NewService(
		review.NewMemoryStore(),
		review.WithGatePolicyClient(review.NewHTTPGatePolicyClient(gateSrv.URL, gateSrv.Client())),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

	reviewClient := gate.NewHTTPReviewClient(reviewSrv.URL)
	gateSvc = gate.NewService(
		gate.NewMemoryStore(),
		gate.WithReviewClient(reviewClient),
		gate.WithEligibilityProvider(reviewClient),
		gate.WithLiveEligibilityProvider(reviewClient),
	)
	gateSrv.Config.Handler = gate.NewHandler(gateSvc, gate.WithRBACChecker(checker))

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		GateUpstreamURL:   gateSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	maintCookies, maintCSRF, maintID := env.createUserAndLogin(t, "acme", "maint", "maint-strong-pass")
	writerCookies, writerCSRF, writerID := env.createUserAndLogin(t, "acme", "writer", "writer-strong-pass")

	if _, err := authSvc.SetRoleBinding(ctx, maintID, "protected-repo", auth.RoleMaintainer); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, writerID, "protected-repo", auth.RoleWrite); err != nil {
		t.Fatal(err)
	}

	pr, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       "protected-repo",
		Title:        "Protected change",
		AuthorID:     writerID,
		SourceBranch: "feat/p",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}

	sendAs := func(cookies []*http.Cookie, csrf, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(web.CSRFHeaderName, csrf)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	mergePath := "/api/v1/review/repos/protected-repo/pulls/" + pr.ID + "/merge"

	// 1. RoleWrite caller MUST be rejected with 403 Forbidden at BFF.
	if rec := sendAs(writerCookies, writerCSRF, http.MethodPost, mergePath, `{}`); rec.Code != http.StatusForbidden {
		t.Fatalf("RoleWrite merge status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// 2. Branch policy with MergeQueueEnabled=true blocks direct merge even for RoleMaintainer (422).
	mqTrue := true
	if _, err := gateSvc.SetBranchPolicy(ctx, gate.SetBranchPolicyInput{
		RepoID:            "protected-repo",
		BranchPattern:     "main",
		MergeQueueEnabled: &mqTrue,
	}); err != nil {
		t.Fatal(err)
	}
	if rec := sendAs(maintCookies, maintCSRF, http.MethodPost, mergePath, `{}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("merge with MergeQueueEnabled status = %d body=%s, want 422", rec.Code, rec.Body.String())
	}

	// 3. Branch policy with MergeQueueEnabled=false and RequiredApprovals=1 blocks until approved, then allows.
	mqFalse := false
	if _, err := gateSvc.SetBranchPolicy(ctx, gate.SetBranchPolicyInput{
		RepoID:            "protected-repo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		MergeQueueEnabled: &mqFalse,
	}); err != nil {
		t.Fatal(err)
	}
	if rec := sendAs(maintCookies, maintCSRF, http.MethodPost, mergePath, `{}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("merge without approval status = %d body=%s, want 422", rec.Code, rec.Body.String())
	}

	if _, err := reviewSvc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr.ID,
		ReviewerID:    maintID,
		Decision:      review.ReviewDecisionApproved,
	}); err != nil {
		t.Fatal(err)
	}
	if rec := sendAs(maintCookies, maintCSRF, http.MethodPost, mergePath, `{}`); rec.Code != http.StatusOK {
		t.Fatalf("merge after approval status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
}
