package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestPublicDirectoryHTTP(t *testing.T) {
	t.Parallel()

	svc, err := NewService(ServiceConfig{
		Store: NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("new auth service: %v", err)
	}
	handler := NewHTTPHandler(svc, false)
	const tid = "t_pubdir"
	ctx := tenant.WithTenant(context.Background(), tid)

	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice-secret@example.com",
		Password: "super-secure-password-123",
	})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	if _, err := svc.UpdateUserProfile(ctx, "alice", alice.ID, UpdateUserProfileRequest{
		DisplayName: ptrString("Alice Engineer"),
		Bio:         ptrString("Distributed systems"),
	}); err != nil {
		t.Fatalf("update alice profile: %v", err)
	}

	// Create a real non-personal organization (personal org is created automatically by CreatePrincipal).
	if _, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "stravin-oss",
		DisplayName: "Stravin OSS",
		Description: "Open source tools",
	}); err != nil {
		t.Fatalf("create org: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/auth/public/directory?limit=30", nil)
	req.Header.Set(tenant.HeaderName, tid)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	rawBody := rec.Body.String()
	if strings.Contains(rawBody, "alice-secret@example.com") || strings.Contains(rawBody, "password") {
		t.Fatalf("public directory leaked private field: %s", rawBody)
	}

	var dir PublicDirectoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &dir); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(dir.Organizations) != 1 || dir.Organizations[0].Slug != "stravin-oss" {
		t.Fatalf("expected only non-personal org stravin-oss, got %+v", dir.Organizations)
	}
	if len(dir.Users) != 1 || dir.Users[0].Username != "alice" || dir.Users[0].DisplayName != "Alice Engineer" {
		t.Fatalf("expected user alice, got %+v", dir.Users)
	}
}

func ptrString(s string) *string { return &s }
