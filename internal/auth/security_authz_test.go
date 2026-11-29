package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

func TestSecurity_PublicSignupForcesEmailVerifiedFalse(t *testing.T) {
	svc, err := NewService(ServiceConfig{
		Store:  NewMemoryStore(),
		Hasher: fastHasher(),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)

	rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/principals", "acme", map[string]any{
		"username":       "attacker",
		"email":          "attacker@acme.dev",
		"email_verified": true,
		"password":       "strong-passphrase-123",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("signup status = %d: %s", rec.Code, rec.Body.String())
	}
	var p Principal
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.EmailVerified {
		t.Fatalf("public signup must force EmailVerified=false, got true")
	}
}

func TestSecurity_UnprivilegedUserBlockedFromAdminAndIDOREndpoints(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	jwksMgr, err := NewJWKSManager("https://auth.stravin.internal", 3, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ServiceConfig{
		Store:       NewMemoryStore(),
		Hasher:      fastHasher(),
		WebAuthn:    NewWebAuthnVerifier(WebAuthnConfig{RPID: "stravin.local", RPOrigin: "https://stravin.local"}),
		JWKS:        jwksMgr,
		Revocations: NewMemoryRevocationStore(func() time.Time { return now }),
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	ctx := tenant.WithTenant(context.Background(), "acme")

	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice", Email: "alice@acme.dev", EmailVerified: true, Password: "alice-password-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "bob", Email: "bob@acme.dev", EmailVerified: true, Password: "bob-password-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceLogin, err := svc.LoginWithPassword(ctx, "alice", "alice-password-123", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	bobLogin, err := svc.LoginWithPassword(ctx, "bob", "bob-password-123", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	aliceTok := aliceLogin.SessionSecret
	bobTok := bobLogin.SessionSecret
	adminTok := createTestTenantAdminToken(t, svc, "acme")

	// Seed Alice's own PAT, SSH key, GPG key, and passkey challenge.
	alicePAT, err := svc.CreatePAT(ctx, alice.ID, "alice-pat", []string{ScopeGitRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	aliceSSH, err := svc.RegisterSSHKey(ctx, alice.ID, "alice-laptop", generateTestSSHEd25519(t), true)
	if err != nil {
		t.Fatal(err)
	}
	aliceGPG, err := svc.RegisterGPGKey(ctx, alice.ID, buildTestArmoredGPGKey(t, "Alice <alice@acme.dev>", 0x33))
	if err != nil {
		t.Fatal(err)
	}
	aliceChallenge, err := svc.BeginPasskeyRegistration(ctx, alice.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Admin-seeded SSO provider & SCIM token.
	scimTok, err := svc.CreateSCIMToken(ctx, "idp_1", "scim-1")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unprivileged user (bob) blocked with 403 on all admin & cross-user IDOR endpoints.
	pkPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, regCD := buildClientDataJSON(t, "webauthn.create", aliceChallenge.Challenge, "https://stravin.local")
	attObj := buildAttestationObject("stravin.local", []byte("bob-hijack-cred"), encodeCOSEEd25519(pkPub), 1)

	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"sts exchange without repo RBAC", http.MethodPost, "/v1/auth/sts/exchange", map[string]any{
			"principal_id": bob.ID, "repo_id": "acme/secret", "scopes": []string{ScopeGitWrite},
		}},
		{"sts exchange targeting another user", http.MethodPost, "/v1/auth/sts/exchange", map[string]any{
			"principal_id": alice.ID, "repo_id": "acme/secret", "scopes": []string{ScopeGitRead},
		}},
		{"rbac bind grant", http.MethodPut, "/v1/auth/rbac/bindings", map[string]any{
			"principal_id": bob.ID, "repo_id": "*", "role": "admin",
		}},
		{"rbac bind delete", http.MethodDelete, "/v1/auth/rbac/bindings", map[string]any{
			"principal_id": alice.ID, "repo_id": "acme/secret",
		}},
		{"create PAT for another user", http.MethodPost, "/v1/auth/pats", map[string]any{
			"principal_id": alice.ID, "name": "evil", "scopes": []string{ScopeAdmin},
		}},
		{"list PATs for another user", http.MethodGet, "/v1/auth/pats?principal_id=" + alice.ID, nil},
		{"revoke another user PAT", http.MethodDelete, "/v1/auth/pats/" + alicePAT.Token.ID, nil},
		{"create SSH key for another user", http.MethodPost, "/v1/auth/ssh-keys", map[string]any{
			"principal_id": alice.ID, "title": "evil", "public_key_material": generateTestSSHEd25519(t),
		}},
		{"list SSH keys for another user", http.MethodGet, "/v1/auth/ssh-keys?principal_id=" + alice.ID, nil},
		{"delete another user SSH key", http.MethodDelete, "/v1/auth/ssh-keys/" + aliceSSH.ID, nil},
		{"create GPG key for another user", http.MethodPost, "/v1/auth/gpg-keys", map[string]any{
			"principal_id": alice.ID, "armored_key": buildTestArmoredGPGKey(t, "Bob <bob@acme.dev>", 0x44),
		}},
		{"list GPG keys for another user", http.MethodGet, "/v1/auth/gpg-keys?principal_id=" + alice.ID, nil},
		{"delete another user GPG key", http.MethodDelete, "/v1/auth/gpg-keys/" + aliceGPG.ID, nil},
		{"passkey register begin for another user", http.MethodPost, "/v1/auth/passkeys/register/begin", map[string]any{
			"principal_id": alice.ID,
		}},
		{"passkey register finish for another user challenge", http.MethodPost, "/v1/auth/passkeys/register/finish", map[string]any{
			"challenge": aliceChallenge.Challenge, "client_data_json": regCD, "attestation_object": attObj, "name": "hijack",
		}},
		{"upsert SSO provider", http.MethodPut, "/v1/auth/sso/providers", map[string]any{
			"id": "idp_evil", "protocol": "oidc", "issuer_url": "https://evil.example", "client_id": "x", "client_secret": "y",
		}},
		{"delete SSO provider", http.MethodDelete, "/v1/auth/sso/providers/idp_1", nil},
		{"create SCIM token", http.MethodPost, "/v1/auth/scim/tokens", map[string]any{
			"idp_id": "idp_1", "name": "evil-scim",
		}},
		{"revoke SCIM token", http.MethodDelete, "/v1/auth/scim/tokens/" + scimTok.Token.ID, nil},
		{"rotate JWKS", http.MethodPost, "/v1/auth/jwks/rotate", nil},
		{"revoke another principal", http.MethodPost, "/v1/auth/principals/" + alice.ID + "/revoke", map[string]any{
			"deactivate": true,
		}},
		{"revoke JTI", http.MethodPost, "/v1/auth/tokens/revoke", map[string]any{
			"jti": "jti_123", "principal_id": alice.ID,
		}},
	}

	for _, tc := range cases {
		t.Run("unprivileged_"+tc.name, func(t *testing.T) {
			rec := doAuthJSONReq(t, handler, tc.method, tc.path, "acme", bobTok, tc.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s: got %d (%s), want 403", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}

	// 2. Unauthenticated caller gets 401 on protected management endpoints.
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/jwks/rotate", "acme", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth jwks rotate: got %d, want 401", rec.Code)
	}
	if rec := doJSONReq(t, handler, http.MethodPut, "/v1/auth/rbac/bindings", "acme", map[string]any{
		"principal_id": bob.ID, "repo_id": "*", "role": "admin",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth rbac bind: got %d, want 401", rec.Code)
	}

	// 3. Alice can manage her own credentials and tenant admin can manage RBAC/JWKS.
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/auth/pats?principal_id="+alice.ID, "acme", aliceTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("alice list own PATs: got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/auth/rbac/bindings", "acme", adminTok, map[string]any{
		"principal_id": alice.ID, "repo_id": "acme/secret", "role": "read",
	}); rec.Code != http.StatusOK {
		t.Fatalf("admin bind alice read: got %d: %s", rec.Code, rec.Body.String())
	}
	// Alice has read on acme/secret: git:read STS succeeds, git:write STS is 403.
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/sts/exchange", "acme", aliceTok, map[string]any{
		"principal_id": alice.ID, "repo_id": "acme/secret", "scopes": []string{ScopeGitRead},
	}); rec.Code != http.StatusOK {
		t.Fatalf("alice sts git:read: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/sts/exchange", "acme", aliceTok, map[string]any{
		"principal_id": alice.ID, "repo_id": "acme/secret", "scopes": []string{ScopeGitWrite},
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("alice sts git:write without write role: got %d, want 403", rec.Code)
	}
}
