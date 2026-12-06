package web_test

import (
	"context"
	"encoding/json"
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

func TestGatePolicyEvaluateAndMergeProxy_RBACAndWireContract(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())

	reviewSvc := review.NewService(review.NewMemoryStore())
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

	reviewClient := gate.NewHTTPReviewClient(reviewSrv.URL)
	gateSvc := gate.NewService(
		gate.NewMemoryStore(),
		gate.WithReviewClient(reviewClient),
		gate.WithEligibilityProvider(reviewClient),
		gate.WithLiveEligibilityProvider(reviewClient),
	)
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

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
	readerCookies, readerCSRF, readerID := env.createUserAndLogin(t, "acme", "reader", "reader-strong-pass")
	writerCookies, writerCSRF, writerID := env.createUserAndLogin(t, "acme", "writer", "writer-strong-pass")
	maintCookies, maintCSRF, maintID := env.createUserAndLogin(t, "acme", "maint", "maint-strong-pass")
	outsiderCookies, outsiderCSRF, _ := env.createUserAndLogin(t, "acme", "outsider", "outsider-strong-pass")

	repoID := "acme/widgets"
	if _, err := authSvc.SetRoleBinding(ctx, readerID, repoID, auth.RoleRead); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, writerID, repoID, auth.RoleWrite); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, maintID, repoID, auth.RoleMaintainer); err != nil {
		t.Fatal(err)
	}

	pr, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "Add checklist UI",
		AuthorID:      writerID,
		SourceBranch:  "feat/checklist",
		TargetBranch:  "main",
		BaseCommitOID: "1111111111111111111111111111111111111111",
		HeadCommitOID: "2222222222222222222222222222222222222222",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create an active ruleset requiring 1 approval so evaluate returns 422 with structured outcome.
	if _, err := gateSvc.CreateRuleset(ctx, gate.CreateRulesetInput{
		ScopeType:      gate.RulesetScopeRepo,
		ScopeID:        repoID,
		Name:           "Main Protection",
		TargetCategory: gate.RulesetCategoryBranch,
		Enforcement:    gate.EnforcementActive,
		RefSelector:    gate.RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []gate.RulesetRule{
			{
				ID:       "rule_approvals_1",
				RuleType: gate.RulePullRequestApprovals,
				Params:   json.RawMessage(`{"min_approvals":1,"min_role":"write"}`),
			},
		},
		ActorID: maintID,
	}); err != nil {
		t.Fatal(err)
	}

	send := func(cookies []*http.Cookie, csrf, path, body string, extraHeaders map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	evalBody := `{"repo_id":"acme/widgets","pr_id":"` + pr.ID + `","target_ref":"refs/heads/main","base_oid":"1111111111111111111111111111111111111111","head_oid":"2222222222222222222222222222222222222222","review_state_rev":1}`
	mergeBody := `{"repo_id":"acme/widgets","pr_id":"` + pr.ID + `","target_ref":"refs/heads/main","head_oid":"2222222222222222222222222222222222222222","merge_method":"squash"}`

	// 1. Unauthenticated requests are rejected with 401 (with valid CSRF cookie/header so auth check runs).
	unauthEvalReq := httptest.NewRequest(http.MethodPost, "/api/v1/gate/policies/evaluate", strings.NewReader(evalBody))
	unauthEvalReq.Header.Set("Origin", "http://localhost:8080")
	unauthEvalReq.Header.Set("Content-Type", "application/json")
	unauthEvalReq.Header.Set(web.CSRFHeaderName, "tok")
	unauthEvalReq.AddCookie(&http.Cookie{Name: web.CSRFCookieName, Value: "tok"})
	unauthEvalRec := httptest.NewRecorder()
	bff.ServeHTTP(unauthEvalRec, unauthEvalReq)
	if unauthEvalRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated evaluate status = %d, want 401", unauthEvalRec.Code)
	}

	// 2. Outsider (no repo role) is rejected with 403 on both evaluate and merges.
	if rec := send(outsiderCookies, outsiderCSRF, "/api/v1/gate/policies/evaluate", evalBody, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider evaluate status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}
	if rec := send(outsiderCookies, outsiderCSRF, "/api/v1/gate/merges", mergeBody, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider merge status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// 3. RoleRead caller can evaluate policies (returns 422 with structured RulesetEvaluationOutcome),
	//    but is rejected with 403 on /api/v1/gate/merges.
	evalRec := send(readerCookies, readerCSRF, "/api/v1/gate/policies/evaluate", evalBody, nil)
	if evalRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reader evaluate status = %d body=%s, want 422", evalRec.Code, evalRec.Body.String())
	}
	var outcome gate.RulesetEvaluationOutcome
	if err := json.Unmarshal(evalRec.Body.Bytes(), &outcome); err != nil {
		t.Fatalf("decode evaluation outcome: %v (body=%s)", err, evalRec.Body.String())
	}
	if outcome.Mergeable {
		t.Fatalf("expected mergeable=false when approval missing")
	}
	if !strings.HasPrefix(outcome.EvaluatedPolicyDigest, "epd_") {
		t.Fatalf("expected epd_ digest, got %q", outcome.EvaluatedPolicyDigest)
	}
	if len(outcome.Rulesets) != 1 || outcome.Rulesets[0].Name != "Main Protection" {
		t.Fatalf("unexpected rulesets in outcome: %+v", outcome.Rulesets)
	}
	if rec := send(readerCookies, readerCSRF, "/api/v1/gate/merges", mergeBody, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("reader merge status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// 4. RoleWrite caller is rejected with 403 on /api/v1/gate/merges.
	if rec := send(writerCookies, writerCSRF, "/api/v1/gate/merges", mergeBody, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("writer merge status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// 5. RoleMaintainer passes BFF RBAC on /api/v1/gate/merges and receives Gate's 422 policy block
	//    (not BFF 403), proving server-side forwarding + Idempotency-Key passthrough.
	maintRec := send(maintCookies, maintCSRF, "/api/v1/gate/merges", mergeBody, map[string]string{
		"Idempotency-Key": "idem-merge-1",
	})
	if maintRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("maintainer merge before approval status = %d body=%s, want 422 from Gate", maintRec.Code, maintRec.Body.String())
	}
}

func TestGatePolicyEvaluateProxy_GateUnavailableReturns502(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	// GateUpstreamURL intentionally empty -> simulates unreachable/unconfigured Gate.
	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	readerCookies, readerCSRF, readerID := env.createUserAndLogin(t, "acme", "reader2", "reader2-strong-pass")
	if _, err := authSvc.SetRoleBinding(ctx, readerID, "acme/widgets", auth.RoleRead); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/gate/policies/evaluate", strings.NewReader(`{"repo_id":"acme/widgets","pr_id":"pr_1","target_ref":"refs/heads/main","base_oid":"aaa","head_oid":"bbb","review_state_rev":1}`))
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(web.CSRFHeaderName, readerCSRF)
	for _, c := range readerCookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("evaluate with unavailable Gate status = %d body=%s, want 502", rec.Code, rec.Body.String())
	}
}
