package review_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

func TestCatalogListRepositories_InternalTokenEnforcement(t *testing.T) {
	svc := review.NewService(review.NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "default")

	if _, err := svc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "hello",
		Name:       "bar",
		Visibility: review.RepoVisibilityPublic,
	}); err != nil {
		t.Fatalf("upsert public repo: %v", err)
	}
	if _, err := svc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "hello",
		Name:       "secret",
		Visibility: review.RepoVisibilityPrivate,
	}); err != nil {
		t.Fatalf("upsert private repo: %v", err)
	}

	h := review.NewHandler(svc, review.WithInternalToken("shared-internal-secret"))

	// Missing token -> 401 Unauthorized.
	reqUnauth := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos", nil)
	reqUnauth.Header.Set(tenant.HeaderName, "default")
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d: %s", recUnauth.Code, recUnauth.Body.String())
	}

	// Wrong token -> 401 Unauthorized.
	reqWrong := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos", nil)
	reqWrong.Header.Set(tenant.HeaderName, "default")
	reqWrong.Header.Set("X-Stravin-Internal-Token", "wrong-token")
	recWrong := httptest.NewRecorder()
	h.ServeHTTP(recWrong, reqWrong)
	if recWrong.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d: %s", recWrong.Code, recWrong.Body.String())
	}

	// Valid internal token -> 200 OK with both public and private repos.
	reqOK := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos?limit=10&offset=0", nil)
	reqOK.Header.Set(tenant.HeaderName, "default")
	reqOK.Header.Set("X-Stravin-Internal-Token", "shared-internal-secret")
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %d: %s", recOK.Code, recOK.Body.String())
	}
	var payload struct {
		Repositories []*review.Repository `json:"repositories"`
	}
	if err := json.NewDecoder(recOK.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Repositories) != 2 {
		t.Fatalf("expected 2 repositories (public + private), got %d", len(payload.Repositories))
	}
}
