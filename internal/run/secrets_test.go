package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type stubRBACChecker struct {
	allow map[string]bool // key: tenant|principal|target|role
}

func (s *stubRBACChecker) CheckPermission(_ context.Context, tenantID, principalID, repoID, minimumRole string) (bool, error) {
	if s == nil {
		return true, nil
	}
	return s.allow[tenantID+"|"+principalID+"|"+repoID+"|"+minimumRole], nil
}

func TestSecretCipherRoundTripAndAADBinding(t *testing.T) {
	c, err := NewAESGCMSecretCipher([]byte("test-master-key-for-stravin-run"), WithSecretKeyID("kms-key-1"))
	if err != nil {
		t.Fatalf("NewAESGCMSecretCipher: %v", err)
	}

	aad := SecretAAD("acme", SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN")
	plaintext := []byte("super-secret-value-12345")

	ct, err := c.Encrypt(plaintext, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Contains(ct, plaintext) {
		t.Fatalf("ciphertext unexpectedly contains plaintext")
	}

	got, err := c.Decrypt(ct, aad)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("Decrypt = %q, want %q", got, plaintext)
	}

	// Tampered AAD (wrong tenant, scope, scopeID, or name) must fail authentication.
	badAADs := [][]byte{
		SecretAAD("other-tenant", SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN"),
		SecretAAD("acme", SecretScopeRepo, "stravin-dev", "DEPLOY_TOKEN"),
		SecretAAD("acme", SecretScopeOrg, "other-org", "DEPLOY_TOKEN"),
		SecretAAD("acme", SecretScopeOrg, "stravin-dev", "OTHER_TOKEN"),
	}
	for i, badAAD := range badAADs {
		if _, err := c.Decrypt(ct, badAAD); err == nil {
			t.Fatalf("case %d: Decrypt with mismatched AAD succeeded unexpectedly", i)
		}
	}
}

func TestServiceSecretsCRUDTenantIsolationAndValidation(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)

	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")

	// Create org secret
	meta, err := svc.UpsertSecret(ctxA, SecretScopeOrg, "stravin-dev", "deploy_token", "org-secret-v1")
	if err != nil {
		t.Fatalf("UpsertSecret org: %v", err)
	}
	if meta.Name != "DEPLOY_TOKEN" || meta.Scope != SecretScopeOrg || meta.ScopeID != "stravin-dev" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}

	// Verify encrypted at rest and decryptable internally
	stored, err := store.GetSecret(ctxA, "tenant-a", SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN")
	if err != nil {
		t.Fatalf("store.GetSecret: %v", err)
	}
	if bytes.Contains(stored.Ciphertext, []byte("org-secret-v1")) {
		t.Fatalf("stored ciphertext contains plaintext")
	}
	resolved, err := svc.ResolveSecretValue(ctxA, SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN")
	if err != nil || resolved != "org-secret-v1" {
		t.Fatalf("ResolveSecretValue = (%q, %v), want (%q, nil)", resolved, err, "org-secret-v1")
	}

	// Update existing secret preserves ID and CreatedAt, updates ciphertext
	updated, err := svc.UpsertSecret(ctxA, SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN", "org-secret-v2")
	if err != nil {
		t.Fatalf("UpsertSecret update: %v", err)
	}
	if updated.ID != meta.ID || !updated.CreatedAt.Equal(meta.CreatedAt) {
		t.Fatalf("upsert should preserve ID and CreatedAt: got %+v vs %+v", updated, meta)
	}
	resolved, err = svc.ResolveSecretValue(ctxA, SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN")
	if err != nil || resolved != "org-secret-v2" {
		t.Fatalf("ResolveSecretValue after update = (%q, %v), want (%q, nil)", resolved, err, "org-secret-v2")
	}

	// Tenant isolation: tenant B cannot list, resolve, or delete tenant A's secret
	listB, err := svc.ListSecrets(ctxB, SecretScopeOrg, "stravin-dev")
	if err != nil {
		t.Fatalf("ListSecrets tenant B: %v", err)
	}
	if len(listB) != 0 {
		t.Fatalf("tenant B saw %d secrets from tenant A", len(listB))
	}
	if _, err := svc.ResolveSecretValue(ctxB, SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant B ResolveSecretValue err = %v, want ErrNotFound", err)
	}
	if err := svc.DeleteSecret(ctxB, SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant B DeleteSecret err = %v, want ErrNotFound", err)
	}

	// Validation errors
	if _, err := svc.UpsertSecret(ctxA, SecretScopeRepo, "stravin-dev/platform", "VALID_NAME", "   "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty value err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.UpsertSecret(ctxA, SecretScopeRepo, "stravin-dev/platform", "123BAD", "val"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid name err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.UpsertSecret(ctxA, SecretScopeRepo, "stravin-dev/platform", "BIG", strings.Repeat("x", MaxSecretValueBytes+1)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized value err = %v, want ErrPayloadTooLarge", err)
	}

	// Delete succeeds for tenant A
	if err := svc.DeleteSecret(ctxA, SecretScopeOrg, "stravin-dev", "DEPLOY_TOKEN"); err != nil {
		t.Fatalf("DeleteSecret: %v", err)
	}
	listA, err := svc.ListSecrets(ctxA, SecretScopeOrg, "stravin-dev")
	if err != nil || len(listA) != 0 {
		t.Fatalf("ListSecrets after delete = (%v, %v), want empty", listA, err)
	}
}

func TestHTTPSecretsEndpointsWriteOnlyAndRBAC(t *testing.T) {
	svc := NewService(NewMemoryStore())
	checker := &stubRBACChecker{
		allow: map[string]bool{
			"acme|admin-user|stravin-dev|admin":          true,
			"acme|admin-user|stravin-dev/platform|admin": true,
		},
	}
	handler := NewHandler(svc, WithRBACChecker(checker))

	doReq := func(method, path, actor, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(tenant.HeaderName, "acme")
		if actor != "" {
			req.Header.Set(rbac.ActorHeaderName, actor)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Non-admin is forbidden for both org and repo secrets
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/orgs/stravin-dev/secrets", ""},
		{http.MethodPut, "/v1/orgs/stravin-dev/secrets/DEPLOY_TOKEN", `{"value":"secret"}`},
		{http.MethodDelete, "/v1/orgs/stravin-dev/secrets/DEPLOY_TOKEN", ""},
		{http.MethodGet, "/v1/repos/" + url.PathEscape("stravin-dev/platform") + "/secrets", ""},
		{http.MethodPut, "/v1/repos/" + url.PathEscape("stravin-dev/platform") + "/secrets/API_KEY", `{"value":"secret"}`},
		{http.MethodDelete, "/v1/repos/" + url.PathEscape("stravin-dev/platform") + "/secrets/API_KEY", ""},
	} {
		rec := doReq(tc.method, tc.path, "member-user", tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s as non-admin: status = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Admin rejects empty secret value
	rec := doReq(http.MethodPut, "/v1/orgs/stravin-dev/secrets/DEPLOY_TOKEN", "admin-user", `{"value":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT empty value status = %d, want 400", rec.Code)
	}

	// Admin upserts org secret; response must NOT contain plaintext or ciphertext
	const orgPlaintext = "org-ultra-secret-value"
	rec = doReq(http.MethodPut, "/v1/orgs/stravin-dev/secrets/deploy_token", "admin-user", `{"value":"`+orgPlaintext+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT org secret status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), orgPlaintext) || strings.Contains(rec.Body.String(), "ciphertext") {
		t.Fatalf("PUT org secret leaked value/ciphertext: %s", rec.Body.String())
	}

	// GET org secrets returns metadata only (no plaintext or ciphertext)
	rec = doReq(http.MethodGet, "/v1/orgs/stravin-dev/secrets", "admin-user", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET org secrets status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), orgPlaintext) || strings.Contains(rec.Body.String(), "ciphertext") {
		t.Fatalf("GET org secrets leaked value/ciphertext: %s", rec.Body.String())
	}
	var listResp struct {
		Secrets []SecretMetadata `json:"secrets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode GET org secrets: %v", err)
	}
	if len(listResp.Secrets) != 1 || listResp.Secrets[0].Name != "DEPLOY_TOKEN" {
		t.Fatalf("unexpected org secrets list: %+v", listResp.Secrets)
	}

	// Repo secrets CRUD (URL-encoded repo_id)
	repoPath := "/v1/repos/" + url.PathEscape("stravin-dev/platform") + "/secrets"
	const repoPlaintext = "repo-ultra-secret-value"
	rec = doReq(http.MethodPut, repoPath+"/API_KEY", "admin-user", `{"value":"`+repoPlaintext+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT repo secret status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, repoPath, "admin-user", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET repo secrets status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), repoPlaintext) || strings.Contains(rec.Body.String(), "ciphertext") {
		t.Fatalf("GET repo secrets leaked value/ciphertext: %s", rec.Body.String())
	}

	// Delete both secrets
	rec = doReq(http.MethodDelete, "/v1/orgs/stravin-dev/secrets/DEPLOY_TOKEN", "admin-user", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE org secret status = %d, want 204", rec.Code)
	}
	rec = doReq(http.MethodDelete, repoPath+"/API_KEY", "admin-user", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE repo secret status = %d, want 204", rec.Code)
	}
}
