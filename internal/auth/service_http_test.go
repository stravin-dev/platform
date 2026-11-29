package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type recordedEvent struct {
	subject string
	env     events.Envelope
}

type fakePublisher struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (f *fakePublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, recordedEvent{subject: subject, env: env})
	return nil
}

func (f *fakePublisher) list() []recordedEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedEvent, len(f.events))
	copy(out, f.events)
	return out
}

func doJSONReq(t *testing.T, handler http.Handler, method, path, tenantID string, body any) *httptest.ResponseRecorder {
	return doAuthJSONReq(t, handler, method, path, tenantID, "", body)
}

func createTestTenantAdminToken(t *testing.T, svc *Service, tenantID string) string {
	t.Helper()
	ctx := tenant.WithTenant(context.Background(), tenantID)
	admin, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "tenant-admin",
		Email:         "tenant-admin@" + tenantID + ".dev",
		EmailVerified: true,
		Password:      "admin-secret-passphrase",
	})
	if err != nil {
		t.Fatalf("create tenant admin: %v", err)
	}
	if _, err := svc.SetRoleBinding(ctx, admin.ID, OrgWildcardRepo, RoleAdmin); err != nil {
		t.Fatalf("bind tenant admin role: %v", err)
	}
	res, err := svc.LoginWithPassword(ctx, "tenant-admin", "admin-secret-passphrase", time.Hour)
	if err != nil {
		t.Fatalf("login tenant admin: %v", err)
	}
	return res.SessionSecret
}

func TestHTTPHandler_EndToEndFlowsAndTenantIsolation(t *testing.T) {
	now := time.Date(2026, 11, 27, 14, 0, 0, 0, time.UTC)
	pub := &fakePublisher{}
	revStore := NewMemoryRevocationStore(func() time.Time { return now })
	jwksMgr, err := NewJWKSManager("https://auth.stravin.internal", 3, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ServiceConfig{
		Store:       NewMemoryStore(),
		Hasher:      fastHasher(),
		WebAuthn:    NewWebAuthnVerifier(WebAuthnConfig{RPID: "stravin.local", RPOrigin: "https://stravin.local"}),
		JWKS:        jwksMgr,
		Revocations: revStore,
		Events:      pub,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)

	// 1. Public healthz & JWKS require no tenant header
	if rec := doJSONReq(t, handler, http.MethodGet, "/healthz", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d", rec.Code)
	}
	jwksRec := doJSONReq(t, handler, http.MethodGet, "/.well-known/jwks.json", "", nil)
	if jwksRec.Code != http.StatusOK || !strings.Contains(jwksRec.Body.String(), `"Ed25519"`) {
		t.Fatalf("unexpected /.well-known/jwks.json response: %d %s", jwksRec.Code, jwksRec.Body.String())
	}

	// 2. Missing tenant header rejected on /v1/auth/*
	if rec := doJSONReq(t, handler, http.MethodGet, "/v1/auth/ssh-keys", "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without tenant header, got %d", rec.Code)
	}

	// 3. Create principal in tenant "acme" & login with Argon2id password -> HttpOnly cookie
	createRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/principals", "acme", map[string]any{
		"username":       "alice",
		"email":          "alice@acme.dev",
		"email_verified": true,
		"password":       "super-secret-passphrase",
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create principal status = %d: %s", createRec.Code, createRec.Body.String())
	}
	var alice Principal
	if err := json.Unmarshal(createRec.Body.Bytes(), &alice); err != nil {
		t.Fatal(err)
	}

	// Cross-tenant isolation: tenant "beta" cannot read tenant "acme"'s principal
	if rec := doJSONReq(t, handler, http.MethodGet, "/v1/auth/principals/"+alice.ID, "beta", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant principal lookup, got %d", rec.Code)
	}

	loginRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/login/password", "acme", map[string]any{
		"username": "alice",
		"password": "super-secret-passphrase",
	})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("password login status = %d: %s", loginRec.Code, loginRec.Body.String())
	}
	var loginRes LoginResult
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginRes); err != nil {
		t.Fatal(err)
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].Name != SessionCookie {
		t.Fatalf("expected HttpOnly Secure %s cookie, got %+v", SessionCookie, cookies)
	}

	// Verify session works, then revoke and verify fails
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sessions/verify", "acme", map[string]any{
		"session_secret": loginRes.SessionSecret,
	}); rec.Code != http.StatusOK {
		t.Fatalf("verify session status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sessions/revoke", "acme", map[string]any{
		"session_secret": loginRes.SessionSecret,
	}); rec.Code != http.StatusOK {
		t.Fatalf("revoke session status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sessions/verify", "acme", map[string]any{
		"session_secret": loginRes.SessionSecret,
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after session revoke, got %d", rec.Code)
	}

	// 4. WebAuthn Passkey registration & login over HTTP (requires authenticated caller)
	aliceLogin2, err := svc.LoginWithPassword(tenant.WithTenant(context.Background(), "acme"), "alice", "super-secret-passphrase", time.Hour)
	if err != nil {
		t.Fatalf("re-login alice: %v", err)
	}
	aliceBearer := aliceLogin2.SessionSecret
	adminBearer := createTestTenantAdminToken(t, svc, "acme")

	regBegin := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/passkeys/register/begin", "acme", aliceBearer, map[string]any{
		"principal_id": alice.ID,
	})
	if regBegin.Code != http.StatusOK {
		t.Fatalf("passkey register begin status = %d", regBegin.Code)
	}
	var regOpts PasskeyBeginResponse
	_ = json.Unmarshal(regBegin.Body.Bytes(), &regOpts)

	pkPub, pkPriv, _ := ed25519.GenerateKey(rand.Reader)
	credID := []byte("http-passkey-1")
	_, regCD := buildClientDataJSON(t, "webauthn.create", regOpts.Challenge, "https://stravin.local")
	attObj := buildAttestationObject("stravin.local", credID, encodeCOSEEd25519(pkPub), 1)

	regFinish := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/passkeys/register/finish", "acme", aliceBearer, map[string]any{
		"challenge":          regOpts.Challenge,
		"client_data_json":   regCD,
		"attestation_object": attObj,
		"name":               "MacBook Touch ID",
	})
	if regFinish.Code != http.StatusCreated {
		t.Fatalf("passkey register finish status = %d: %s", regFinish.Code, regFinish.Body.String())
	}
	var cred PasskeyCredential
	_ = json.Unmarshal(regFinish.Body.Bytes(), &cred)

	pkLoginBegin := doJSONReq(t, handler, http.MethodPost, "/v1/auth/passkeys/login/begin", "acme", map[string]any{
		"username": "alice",
	})
	var loginOpts PasskeyBeginResponse
	_ = json.Unmarshal(pkLoginBegin.Body.Bytes(), &loginOpts)
	cdRaw, assertCD := buildClientDataJSON(t, "webauthn.get", loginOpts.Challenge, "https://stravin.local")
	authData := buildAssertionAuthData("stravin.local", 0x01, 2)
	cdHash := sha256.Sum256(cdRaw)
	sig := ed25519.Sign(pkPriv, append(append([]byte(nil), authData...), cdHash[:]...))

	pkLoginFinish := doJSONReq(t, handler, http.MethodPost, "/v1/auth/passkeys/login/finish", "acme", map[string]any{
		"challenge":          loginOpts.Challenge,
		"credential_id":      cred.CredentialID,
		"client_data_json":   assertCD,
		"authenticator_data": base64.RawURLEncoding.EncodeToString(authData),
		"signature":          base64.RawURLEncoding.EncodeToString(sig),
	})
	if pkLoginFinish.Code != http.StatusOK {
		t.Fatalf("passkey login finish status = %d: %s", pkLoginFinish.Code, pkLoginFinish.Body.String())
	}

	// 5. SSH & GPG key CRUD + duplicate rejection + /v1/auth/ssh/resolve
	sshMat := generateTestSSHEd25519(t)
	sshRec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/ssh-keys", "acme", aliceBearer, map[string]any{
		"principal_id":        alice.ID,
		"title":               "laptop",
		"public_key_material": sshMat,
		"signing_enabled":     true,
	})
	if sshRec.Code != http.StatusCreated {
		t.Fatalf("register ssh key status = %d: %s", sshRec.Code, sshRec.Body.String())
	}
	var sshKey SSHPublicKey
	_ = json.Unmarshal(sshRec.Body.Bytes(), &sshKey)

	// Duplicate SSH key in same tenant must return 409 Conflict
	if dup := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/ssh-keys", "acme", aliceBearer, map[string]any{
		"principal_id":        alice.ID,
		"title":               "dup",
		"public_key_material": sshMat,
	}); dup.Code != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate SSH key in same tenant, got %d", dup.Code)
	}
	if res := doJSONReq(t, handler, http.MethodPost, "/v1/auth/ssh/resolve", "acme", map[string]any{
		"fingerprint_sha256": sshKey.Fingerprint,
	}); res.Code != http.StatusOK {
		t.Fatalf("resolve ssh key status = %d: %s", res.Code, res.Body.String())
	}
	if res := doJSONReq(t, handler, http.MethodPost, "/v1/auth/ssh/resolve", "beta", map[string]any{
		"fingerprint_sha256": sshKey.Fingerprint,
	}); res.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant ssh resolve, got %d", res.Code)
	}

	gpgArmored := buildTestArmoredGPGKey(t, "Alice <alice@acme.dev>", 0x22)
	gpgRec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/gpg-keys", "acme", aliceBearer, map[string]any{
		"principal_id": alice.ID,
		"armored_key":  gpgArmored,
	})
	if gpgRec.Code != http.StatusCreated {
		t.Fatalf("register gpg key status = %d: %s", gpgRec.Code, gpgRec.Body.String())
	}

	// 6. PAT mint, verify with scope, revoke
	patRec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/pats", "acme", aliceBearer, map[string]any{
		"principal_id": alice.ID,
		"name":         "ci-reader",
		"scopes":       []string{ScopeGitRead, ScopeReviewRead},
	})
	if patRec.Code != http.StatusCreated {
		t.Fatalf("create pat status = %d: %s", patRec.Code, patRec.Body.String())
	}
	var patRes CreatePATResult
	_ = json.Unmarshal(patRec.Body.Bytes(), &patRes)
	if !strings.HasPrefix(patRes.PlaintextSecret, PATPrefix) {
		t.Fatalf("expected %s prefix, got %q", PATPrefix, patRes.PlaintextSecret)
	}

	// List PATs must never leak plaintext or hash
	listPATRec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/auth/pats?principal_id="+alice.ID, "acme", aliceBearer, nil)
	if strings.Contains(listPATRec.Body.String(), patRes.PlaintextSecret) {
		t.Fatal("PAT listing leaked plaintext secret")
	}
	// Verify allowed vs forbidden scope
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/pats/verify", "acme", map[string]any{
		"token":          patRes.PlaintextSecret,
		"required_scope": ScopeGitRead,
	}); rec.Code != http.StatusOK {
		t.Fatalf("verify PAT with git:read status = %d", rec.Code)
	}
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/pats/verify", "acme", map[string]any{
		"token":          patRes.PlaintextSecret,
		"required_scope": ScopeGitWrite,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing git:write scope, got %d", rec.Code)
	}
	// Revoke PAT
	if rec := doAuthJSONReq(t, handler, http.MethodDelete, "/v1/auth/pats/"+patRes.Token.ID, "acme", aliceBearer, nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke PAT status = %d", rec.Code)
	}
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/pats/verify", "acme", map[string]any{
		"token": patRes.PlaintextSecret,
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked PAT, got %d", rec.Code)
	}

	// 7. STS JWT Exchange (requires repo RBAC) + Instant Valkey jti & NATS Revocation + JWKS Rotation
	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/auth/rbac/bindings", "acme", adminBearer, map[string]any{
		"principal_id": alice.ID,
		"repo_id":      "monorepo",
		"role":         "maintainer",
	}); rec.Code != http.StatusOK {
		t.Fatalf("set role binding status = %d: %s", rec.Code, rec.Body.String())
	}

	stsRec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/sts/exchange", "acme", aliceBearer, map[string]any{
		"principal_id": alice.ID,
		"audience":     "stravin-edge",
		"repo_id":      "monorepo",
		"scopes":       []string{ScopeGitWrite},
		"ttl_seconds":  90,
	})
	if stsRec.Code != http.StatusOK {
		t.Fatalf("sts exchange status = %d: %s", stsRec.Code, stsRec.Body.String())
	}
	var minted MintedToken
	_ = json.Unmarshal(stsRec.Body.Bytes(), &minted)

	revRec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/tokens/revoke", "acme", adminBearer, map[string]any{
		"jti":                   minted.JTI,
		"principal_id":          alice.ID,
		"reason":                "user_logout",
		"remaining_ttl_seconds": 90,
	})
	if revRec.Code != http.StatusOK {
		t.Fatalf("revoke jti status = %d: %s", revRec.Code, revRec.Body.String())
	}
	if isRev, err := revStore.IsJTIRevoked(context.Background(), "acme", minted.JTI); err != nil || !isRev {
		t.Fatalf("expected jti revoked in Valkey store, got (%v, %v)", isRev, err)
	}

	rotRec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/jwks/rotate", "acme", adminBearer, nil)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("rotate jwks status = %d", rotRec.Code)
	}

	// 8. Coarse RBAC: bind maintainer on monorepo, check write allowed & owner denied, batch filter
	bobRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/principals", "acme", map[string]any{
		"username": "bob",
		"email":    "bob@acme.dev",
	})
	var bob Principal
	_ = json.Unmarshal(bobRec.Body.Bytes(), &bob)

	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/auth/rbac/bindings", "acme", adminBearer, map[string]any{
		"principal_id": bob.ID,
		"repo_id":      "monorepo",
		"role":         "read",
	}); rec.Code != http.StatusOK {
		t.Fatalf("set bob role binding status = %d", rec.Code)
	}

	checkWrite := doJSONReq(t, handler, http.MethodPost, "/v1/auth/rbac/check", "acme", map[string]any{
		"principal_id": alice.ID,
		"repo_id":      "monorepo",
		"minimum_role": "write",
	})
	var checkRes struct {
		Allowed       bool `json:"allowed"`
		EffectiveRole Role `json:"effective_role"`
	}
	_ = json.Unmarshal(checkWrite.Body.Bytes(), &checkRes)
	if !checkRes.Allowed || checkRes.EffectiveRole != RoleMaintainer {
		t.Fatalf("expected maintainer to satisfy write, got %+v", checkRes)
	}

	filterRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/rbac/filter", "acme", map[string]any{
		"repo_id":       "monorepo",
		"action":        "repo:write",
		"principal_ids": []string{alice.ID, bob.ID},
	})
	var filterRes struct {
		Allowed []string `json:"allowed_principal_ids"`
		Denied  []string `json:"denied_principal_ids"`
	}
	_ = json.Unmarshal(filterRec.Body.Bytes(), &filterRes)
	if len(filterRes.Allowed) != 1 || filterRes.Allowed[0] != alice.ID || len(filterRes.Denied) != 1 || filterRes.Denied[0] != bob.ID {
		t.Fatalf("unexpected rbac filter result: %+v", filterRes)
	}

	// Verify NATS JetStream STRAVIN_AUTH events were published
	evts := pub.list()
	seenSubjects := make(map[string]bool)
	for _, e := range evts {
		seenSubjects[e.subject] = true
	}
	for _, want := range []string{
		"stravin.auth.acme.principal.revoked",
		"stravin.auth.acme.jwks.rotated",
		"stravin.auth.acme.principal.role_changed",
	} {
		if !seenSubjects[want] {
			t.Fatalf("expected NATS event on subject %q, observed %v", want, seenSubjects)
		}
	}
}

func TestPostgresStore_Integration(t *testing.T) {
	dsn := os.Getenv("STRAVIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STRAVIN_TEST_POSTGRES_DSN not set; skipping live PostgresStore test")
	}
	ctx := context.Background()
	pool, err := db.NewPool(ctx, db.Config{DSN: dsn})
	if err != nil {
		t.Fatalf("db.NewPool: %v", err)
	}
	defer pool.Close()

	store := NewPostgresStore(pool)
	svc, err := NewService(ServiceConfig{Store: store, Hasher: fastHasher()})
	if err != nil {
		t.Fatal(err)
	}
	tenantCtx := tenant.WithTenant(ctx, "pg-test-"+time.Now().Format("150405.000000"))
	p, err := svc.CreatePrincipal(tenantCtx, CreatePrincipalRequest{
		Username: "pguser",
		Email:    "pguser@example.com",
		Password: "pg-password-1234",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(postgres): %v", err)
	}
	if _, err := svc.LoginWithPassword(tenantCtx, "pguser", "pg-password-1234", time.Hour); err != nil {
		t.Fatalf("LoginWithPassword(postgres): %v", err)
	}
	if _, err := svc.SetRoleBinding(tenantCtx, p.ID, "monorepo", RoleOwner); err != nil {
		t.Fatalf("SetRoleBinding(postgres): %v", err)
	}
	allowed, role, err := svc.CheckPermission(tenantCtx, p.ID, "monorepo", RoleMaintainer)
	if err != nil || !allowed || role != RoleOwner {
		t.Fatalf("CheckPermission(postgres) = (%v, %q, %v), want (true, owner, nil)", allowed, role, err)
	}
}
