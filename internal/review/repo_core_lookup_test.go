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

func TestGetRepositoryByCoreKeys_ServiceAndHTTP(t *testing.T) {
	store := review.NewMemoryStore()
	svc := review.NewService(store)
	ctx := tenant.WithTenant(context.Background(), "default")

	created := &review.Repository{
		ID:            "repo_01immutable",
		TenantID:      "default",
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "acme",
		Name:          "demo",
		FullName:      "acme/demo",
		CoreTenantID:  "default",
		CoreRepoID:    "repo_01immutable",
		Visibility:    review.RepoVisibilityPrivate,
		DefaultBranch: "main",
	}
	if err := store.UpsertRepository(ctx, created); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	// Lookup by immutable Core keys.
	got, err := svc.GetRepositoryByCoreKeys(ctx, "default", "repo_01immutable")
	if err != nil {
		t.Fatalf("GetRepositoryByCoreKeys(immutable): %v", err)
	}
	if got.FullName != "acme/demo" || got.ID != created.ID {
		t.Fatalf("got %+v, want acme/demo (%s)", got, created.ID)
	}

	// Lookup by legacy (owner_slug, name) fallback.
	gotLegacy, err := svc.GetRepositoryByCoreKeys(ctx, "acme", "demo")
	if err != nil {
		t.Fatalf("GetRepositoryByCoreKeys(legacy): %v", err)
	}
	if gotLegacy.FullName != "acme/demo" {
		t.Fatalf("legacy lookup got %q, want acme/demo", gotLegacy.FullName)
	}

	// HTTP endpoint GET /v1/catalog/repos/by-core.
	h := review.NewHandler(svc)
	req := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/by-core?core_tenant_id=default&core_repo_id=repo_01immutable", nil)
	req.Header.Set(tenant.HeaderName, "default")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/catalog/repos/by-core: status %d: %s", rec.Code, rec.Body.String())
	}
	var dto review.Repository
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if dto.FullName != "acme/demo" || dto.CoreRepoID != "repo_01immutable" {
		t.Fatalf("unexpected dto: %+v", dto)
	}
}
