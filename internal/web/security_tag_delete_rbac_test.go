package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestSecurity_TagDeleteProxyRBACAndNestedRepoRouting(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())

	reviewStore := review.NewMemoryStore()
	memGD := review.NewInMemoryGitDataClient()
	reviewSvc := review.NewService(
		reviewStore,
		review.WithGitDataClient(memGD),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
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
	if rec := sendDelete(outsiderCookies, outsiderCSRF, "/api/v1/review/repos/hello%2Fbar/tags/release/v1.0.0"); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider tag delete status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// 2. Invalid tag is rejected with 400 Bad Request through BFF.
	if rec := sendDelete(writerCookies, writerCSRF, "/api/v1/review/repos/hello%2Fbar/tags/bad..tag"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid tag delete status = %d body=%s, want 400", rec.Code, rec.Body.String())
	}

	// 3. Non-existent slashed tag on top-level and nested repos routes cleanly to stravin-review -> Core (404 from Core, not 403/405).
	if rec := sendDelete(writerCookies, writerCSRF, "/api/v1/review/repos/hello%2Fbar/tags/release/v1.0.0"); rec.Code != http.StatusNotFound {
		t.Fatalf("top-level slashed tag delete status = %d body=%s, want 404 (routed to Core)", rec.Code, rec.Body.String())
	}
	if rec := sendDelete(writerCookies, writerCSRF, "/api/v1/review/repos/hello%2Fworld%2Fbar/tags/release/v1.0.0"); rec.Code != http.StatusNotFound {
		t.Fatalf("nested slashed tag delete status = %d body=%s, want 404 (routed to Core)", rec.Code, rec.Body.String())
	}
}
