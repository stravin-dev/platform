package web_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/tenant"
)

func TestBFF_RepoDeployKeysAndCollaboratorsRBAC(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{bff: bff, authSvc: authSvc}

	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "alice", "alice-pass-123")
	writerCookies, writerCSRF, writerID := env.createUserAndLogin(t, "acme", "bob", "bob-pass-123")
	_, _, carolID := env.createUserAndLogin(t, "acme", "carol", "carol-pass-123")

	if _, err := authSvc.CreateOrganization(ctx, adminID, auth.CreateOrganizationRequest{Slug: "acme", DisplayName: "Acme"}); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.CreateOrgTeam(ctx, adminID, "acme", auth.CreateOrgTeamRequest{Slug: "platform-eng", Name: "Platform Eng"}); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.UpsertOrgMembership(ctx, adminID, "acme", "carol", auth.RoleRead, auth.MembershipVisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	if err := authSvc.AddOrgTeamMember(ctx, adminID, "acme", "platform-eng", "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, writerID, "acme/platform", auth.RoleWrite); err != nil {
		t.Fatal(err)
	}

	sendAs := func(cookies []*http.Cookie, csrf, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	repoEsc := url.PathEscape("acme/platform")
	dkPath := "/api/v1/repos/" + repoEsc + "/deploy-keys"
	collabPath := "/api/v1/repos/" + repoEsc + "/collaborators"

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	validKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	wantFP := ssh.FingerprintSHA256(sshPub)

	// 1. Unauthenticated -> 401
	if rec := sendAs(nil, "", http.MethodGet, dkPath, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon GET deploy-keys: got %d, want 401", rec.Code)
	}
	if rec := sendAs(nil, "", http.MethodGet, collabPath, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon GET collaborators: got %d, want 401", rec.Code)
	}

	// 2. Non-admin writer -> 403
	if rec := sendAs(writerCookies, writerCSRF, http.MethodGet, dkPath, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("writer GET deploy-keys: got %d, want 403", rec.Code)
	}
	if rec := sendAs(writerCookies, writerCSRF, http.MethodPost, dkPath, `{"title":"CI","public_key_material":"`+validKey+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("writer POST deploy-keys: got %d, want 403", rec.Code)
	}
	if rec := sendAs(writerCookies, writerCSRF, http.MethodGet, collabPath, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("writer GET collaborators: got %d, want 403", rec.Code)
	}
	if rec := sendAs(writerCookies, writerCSRF, http.MethodPut, collabPath, `{"kind":"user","handle":"carol","role":"admin"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("writer PUT collaborators: got %d, want 403", rec.Code)
	}

	// 3. Admin creates deploy key (rejects invalid key, accepts valid key with real SHA256 fingerprint)
	if rec := sendAs(adminCookies, adminCSRF, http.MethodPost, dkPath, `{"title":"Bad","public_key_material":"not-a-key"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid deploy key: got %d (%s), want 400", rec.Code, rec.Body.String())
	}
	createRec := sendAs(adminCookies, adminCSRF, http.MethodPost, dkPath, `{"title":"CI Runner","public_key_material":"`+validKey+`","read_only":false}`)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create deploy key: got %d (%s), want 201", createRec.Code, createRec.Body.String())
	}
	var dk auth.DeployKey
	if err := json.Unmarshal(createRec.Body.Bytes(), &dk); err != nil {
		t.Fatal(err)
	}
	if dk.Fingerprint != wantFP || dk.ReadOnly {
		t.Fatalf("unexpected deploy key: %+v (want fp %s)", dk, wantFP)
	}
	if delRec := sendAs(adminCookies, adminCSRF, http.MethodDelete, dkPath+"/"+dk.ID, ""); delRec.Code != http.StatusNoContent {
		t.Fatalf("delete deploy key: got %d (%s), want 204", delRec.Code, delRec.Body.String())
	}

	// 4. Admin adds team collaborator via BFF and verifies real RBAC effect on carol
	teamRec := sendAs(adminCookies, adminCSRF, http.MethodPut, collabPath, `{"kind":"team","handle":"platform-eng","role":"maintainer"}`)
	if teamRec.Code != http.StatusOK {
		t.Fatalf("upsert team collaborator: got %d (%s), want 200", teamRec.Code, teamRec.Body.String())
	}
	allowed, _, err := authSvc.CheckPermission(ctx, carolID, "acme/platform", auth.RoleMaintainer)
	if err != nil || !allowed {
		t.Fatalf("carol expected maintainer via BFF team binding, got allowed=%v err=%v", allowed, err)
	}
	if delRec := sendAs(adminCookies, adminCSRF, http.MethodDelete, collabPath+"/team/platform-eng", ""); delRec.Code != http.StatusNoContent {
		t.Fatalf("delete team collaborator: got %d (%s), want 204", delRec.Code, delRec.Body.String())
	}
	allowed, eff, _ := authSvc.CheckPermission(ctx, carolID, "acme/platform", auth.RoleWrite)
	if allowed || eff != auth.RoleRead {
		t.Fatalf("carol should fall back to org read role after BFF team binding delete, got allowed=%v eff=%q", allowed, eff)
	}
}
