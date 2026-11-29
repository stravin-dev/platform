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

func TestSecurity_BranchDeleteProxyRBACAndNestedRepoRouting(t *testing.T) {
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

	reviewStore := review.NewMemoryStore()
	memGD := review.NewInMemoryGitDataClient()
	reviewSvc := review.NewService(
		reviewStore,
		review.WithGitDataClient(memGD),
		review.WithGatePolicyClient(review.NewHTTPGatePolicyClient(gateSrv.URL, gateSrv.Client())),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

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
	writerCookies, writerCSRF, writerID := env.createUserAndLogin(t, "acme", "writer", "writer-strong-pass")
	outsiderCookies, outsiderCSRF, _ := env.createUserAndLogin(t, "acme", "outsider", "outsider-strong-pass")

	if _, err := authSvc.SetRoleBinding(ctx, writerID, "hello/bar", auth.RoleWrite); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, writerID, "hello/world/bar", auth.RoleWrite); err != nil {
		t.Fatal(err)
	}

	// Seed top-level and nested catalog repos + in-memory git repos with extra branches via MergeRefs/InitRepo.
	for _, tc := range []struct {
		owner, name, coreRepo string
	}{
		{"hello", "bar", "core_bar"},
		{"hello/world", "bar", "core_nested_bar"},
	} {
		if err := reviewStore.CreateRepository(ctx, &review.Repository{
			ID:            "id_" + tc.coreRepo,
			TenantID:      "acme",
			OwnerType:     review.RepoOwnerTypeOrg,
			OwnerSlug:     tc.owner,
			Name:          tc.name,
			FullName:      tc.owner + "/" + tc.name,
			CoreTenantID:  "acme",
			CoreRepoID:    tc.coreRepo,
			Visibility:    review.RepoVisibilityPrivate,
			DefaultBranch: "main",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := memGD.InitRepo(ctx, &review.InitRepoRequest{
			TenantID:      "acme",
			RepoID:        tc.coreRepo,
			DefaultBranch: "main",
			Files:         []review.InitFile{{Path: "README.md", Content: []byte("hi")}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Seed a protected policy on hello/bar for release/v1.
	if _, err := gateSvc.SetBranchPolicy(ctx, gate.SetBranchPolicyInput{
		RepoID:        "hello/bar",
		BranchPattern: "release/v1",
	}); err != nil {
		t.Fatal(err)
	}

	sendDelete := func(cookies []*http.Cookie, csrf, rawPath string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, rawPath, nil)
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set(web.CSRFHeaderName, csrf)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. Outsider is rejected at BFF with 403 Forbidden.
	if rec := sendDelete(outsiderCookies, outsiderCSRF, "/api/v1/review/repos/hello%2Fbar/branches/feat/foo"); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider delete status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// 2. Default branch deletion is blocked with 409 Conflict through BFF.
	if rec := sendDelete(writerCookies, writerCSRF, "/api/v1/review/repos/hello%2Fbar/branches/main"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "cannot delete default branch") {
		t.Fatalf("default branch delete status = %d body=%s, want 409", rec.Code, rec.Body.String())
	}

	// 3. Protected branch deletion is blocked with 409 Conflict through BFF.
	if rec := sendDelete(writerCookies, writerCSRF, "/api/v1/review/repos/hello%2Fbar/branches/release/v1"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "cannot delete protected branch") {
		t.Fatalf("protected branch delete status = %d body=%s, want 409", rec.Code, rec.Body.String())
	}

	// 4. Non-existent slash branch on top-level and nested repos routes cleanly to stravin-review -> Core (404 from Core, not 403/405).
	if rec := sendDelete(writerCookies, writerCSRF, "/api/v1/review/repos/hello%2Fbar/branches/feat/foo"); rec.Code != http.StatusNotFound {
		t.Fatalf("top-level slash branch delete status = %d body=%s, want 404 (routed to Core)", rec.Code, rec.Body.String())
	}
	if rec := sendDelete(writerCookies, writerCSRF, "/api/v1/review/repos/hello%2Fworld%2Fbar/branches/feat/foo"); rec.Code != http.StatusNotFound {
		t.Fatalf("nested slash branch delete status = %d body=%s, want 404 (routed to Core)", rec.Code, rec.Body.String())
	}
}
