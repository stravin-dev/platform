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

func TestSecurity_PublicSignupForcesActorKindHuman(t *testing.T) {
	t.Parallel()

	svc, err := NewService(ServiceConfig{
		Store:  NewMemoryStore(),
		Hasher: fastHasher(),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)

	for i, requestedKind := range []string{"service", "app", "agent", "SERVICE"} {
		t.Run(requestedKind, func(t *testing.T) {
			uname := "attacker_" + string(rune('a'+i))
			rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/principals", "acme", map[string]any{
				"username":   uname,
				"email":      uname + "@acme.dev",
				"actor_kind": requestedKind,
				"password":   "strong-passphrase-123",
			})
			if rec.Code != http.StatusCreated {
				t.Fatalf("signup status = %d: %s", rec.Code, rec.Body.String())
			}
			var p Principal
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
			if p.ActorKind != ActorKindHuman {
				t.Fatalf("public signup with actor_kind=%q must force human, got %q", requestedKind, p.ActorKind)
			}
			if len(p.ID) < 4 || p.ID[:4] != "usr_" {
				t.Fatalf("public signup with actor_kind=%q must mint usr_ ID, got %q", requestedKind, p.ID)
			}
		})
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
		{"list SCIM tokens", http.MethodGet, "/v1/auth/scim/tokens", nil},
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
	if rec := doJSONReq(t, handler, http.MethodGet, "/v1/auth/scim/tokens", "acme", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth list scim tokens: got %d, want 401", rec.Code)
	}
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

func TestSecurity_TeamRoleBindingBlocksWildcardAndCrossOrgEscalation(t *testing.T) {
	store := NewMemoryStore()
	svc, err := NewService(ServiceConfig{
		Store:  store,
		Hasher: fastHasher(),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	ctx := tenant.WithTenant(context.Background(), "acme")

	victimOwner, _ := createUserAndSession(t, svc, "acme", "victimowner")
	attacker, attackerTok := createUserAndSession(t, svc, "acme", "attacker")
	corpOwner, corpOwnerTok := createUserAndSession(t, svc, "acme", "corpowner")
	engAdmin, engAdminTok := createUserAndSession(t, svc, "acme", "engadmin")
	secAdmin, secAdminTok := createUserAndSession(t, svc, "acme", "secadmin")

	// Victim creates a private org hierarchy.
	victimOrg, err := svc.CreateOrganization(ctx, victimOwner.ID, CreateOrganizationRequest{
		Slug: "victim-org", DisplayName: "Victim Org",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateOrganization(ctx, victimOwner.ID, CreateOrganizationRequest{
		Slug: "secret", ParentID: victimOrg.ID, DisplayName: "Victim Secret",
	}); err != nil {
		t.Fatal(err)
	}

	// Attacker creates their own org and team and adds themselves.
	attackerOrg, err := svc.CreateOrganization(ctx, attacker.ID, CreateOrganizationRequest{
		Slug: "attacker-org", DisplayName: "Attacker Org",
	})
	if err != nil {
		t.Fatal(err)
	}
	attackerTeam, err := svc.CreateOrgTeam(ctx, attacker.ID, attackerOrg.FullPath, CreateOrgTeamRequest{
		Slug: "pwn", Name: "Pwn Team",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AddOrgTeamMember(ctx, attacker.ID, attackerOrg.FullPath, "pwn", "attacker"); err != nil {
		t.Fatal(err)
	}

	// 1. Wildcard "*" repo and org targets must be rejected.
	for _, targetType := range []string{"repo", "org"} {
		rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/attacker-org/teams/pwn/bindings", "acme", attackerTok, map[string]any{
			"target_type": targetType,
			"target_id":   OrgWildcardRepo,
			"role":        "owner",
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("wildcard team binding (%s): got %d (%s), want 400", targetType, rec.Code, rec.Body.String())
		}
	}
	if allowed, role, err := svc.CheckPermission(ctx, attacker.ID, OrgWildcardRepo, RoleRead); err != nil || allowed || role != RoleNone {
		t.Fatalf("attacker escalated to wildcard: (%v, %q, %v)", allowed, role, err)
	}

	// 2. Cross-org targets (by ID, slug, and repo path) must be rejected with 403.
	crossOrgCases := []struct {
		name       string
		targetType string
		targetID   string
	}{
		{"victim org by ID", "org", victimOrg.ID},
		{"victim org by slug", "org", "victim-org"},
		{"victim sub-org by path", "org", "victim-org/secret"},
		{"victim root repo", "repo", "victim-org/secret-repo"},
		{"victim sub-org repo", "repo", "victim-org/secret/ledger"},
	}
	for _, tc := range crossOrgCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/attacker-org/teams/pwn/bindings", "acme", attackerTok, map[string]any{
				"target_type": tc.targetType,
				"target_id":   tc.targetID,
				"role":        "owner",
			})
			if rec.Code != http.StatusForbidden {
				t.Fatalf("cross-org binding %s: got %d (%s), want 403", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
	if allowed, _, err := svc.CheckPermission(ctx, attacker.ID, victimOrg.ID, RoleRead); err != nil || allowed {
		t.Fatalf("attacker gained access to victim org: (%v, %v)", allowed, err)
	}
	if allowed, _, err := svc.CheckPermission(ctx, attacker.ID, "victim-org/secret-repo", RoleRead); err != nil || allowed {
		t.Fatalf("attacker gained access to victim repo: (%v, %v)", allowed, err)
	}

	// 3. Sibling org binding and role elevation above caller's role must be rejected.
	corp, err := svc.CreateOrganization(ctx, corpOwner.ID, CreateOrganizationRequest{Slug: "corp", DisplayName: "Corp"})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := svc.CreateOrganization(ctx, corpOwner.ID, CreateOrganizationRequest{Slug: "eng", ParentID: corp.ID})
	if err != nil {
		t.Fatal(err)
	}
	payments, err := svc.CreateOrganization(ctx, corpOwner.ID, CreateOrganizationRequest{Slug: "payments", ParentID: eng.ID})
	if err != nil {
		t.Fatal(err)
	}
	security, err := svc.CreateOrganization(ctx, corpOwner.ID, CreateOrganizationRequest{Slug: "security", ParentID: corp.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, corpOwner.ID, eng.FullPath, "engadmin", RoleAdmin, MembershipVisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, corpOwner.ID, security.FullPath, "secadmin", RoleAdmin, MembershipVisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	engTeam, err := svc.CreateOrgTeam(ctx, engAdmin.ID, eng.FullPath, CreateOrgTeamRequest{Slug: "eng-devs", Name: "Eng Devs"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AddOrgTeamMember(ctx, engAdmin.ID, eng.FullPath, "eng-devs", "engadmin"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateOrgTeam(ctx, secAdmin.ID, security.FullPath, CreateOrgTeamRequest{Slug: "sec-team", Name: "Sec Team"}); err != nil {
		t.Fatal(err)
	}

	// Sibling sub-org binding rejected even for corpOwner (security team cannot bind to sibling eng).
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/corp%2Fsecurity/teams/sec-team/bindings", "acme", secAdminTok, map[string]any{
		"target_type": "org", "target_id": eng.ID, "role": "read",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("secAdmin sibling binding: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/corp%2Fsecurity/teams/sec-team/bindings", "acme", corpOwnerTok, map[string]any{
		"target_type": "org", "target_id": eng.ID, "role": "read",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("corpOwner sibling binding from sub-org team: got %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// RoleAdmin cannot grant RoleOwner on descendant org/repo.
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/corp%2Feng/teams/eng-devs/bindings", "acme", engAdminTok, map[string]any{
		"target_type": "org", "target_id": payments.ID, "role": "owner",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("engAdmin granting owner role: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	// RoleAdmin CAN grant RoleAdmin on descendant org and repo.
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/corp%2Feng/teams/eng-devs/bindings", "acme", engAdminTok, map[string]any{
		"target_type": "org", "target_id": payments.ID, "role": "admin",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("engAdmin granting admin on descendant org: got %d (%s), want 201", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/corp%2Feng/teams/eng-devs/bindings", "acme", engAdminTok, map[string]any{
		"target_type": "repo", "target_id": "corp/eng/payments/ledger", "role": "write",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("engAdmin granting write on descendant repo: got %d (%s), want 201", rec.Code, rec.Body.String())
	}

	// 4. Defense in depth: even if rogue bindings exist in the store, evaluation must ignore them.
	rogueBindings := []TeamRoleBinding{
		{ID: "trb_rogue_wild", TenantID: "acme", TeamID: attackerTeam.ID, TargetType: TeamTargetTypeRepo, TargetID: OrgWildcardRepo, Role: RoleOwner},
		{ID: "trb_rogue_org", TenantID: "acme", TeamID: attackerTeam.ID, TargetType: TeamTargetTypeOrg, TargetID: victimOrg.ID, Role: RoleOwner},
		{ID: "trb_rogue_repo", TenantID: "acme", TeamID: attackerTeam.ID, TargetType: TeamTargetTypeRepo, TargetID: "victim-org/secret-repo", Role: RoleOwner},
		{ID: "trb_rogue_up", TenantID: "acme", TeamID: engTeam.ID, TargetType: TeamTargetTypeOrg, TargetID: corp.ID, Role: RoleOwner},
	}
	for _, rb := range rogueBindings {
		if err := store.UpsertTeamRoleBinding(ctx, rb); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []string{OrgWildcardRepo, victimOrg.ID, "victim-org/secret-repo"} {
		if role, err := store.GetEffectiveRole(ctx, "acme", attacker.ID, target); err != nil || role != RoleNone {
			t.Fatalf("defense-in-depth GetEffectiveRole(attacker, %q) = (%q, %v), want none", target, role, err)
		}
		batch, err := store.GetEffectiveRolesBatch(ctx, "acme", []string{attacker.ID}, target)
		if err != nil || batch[attacker.ID] != RoleNone {
			t.Fatalf("defense-in-depth GetEffectiveRolesBatch(attacker, %q) = (%q, %v), want none", target, batch[attacker.ID], err)
		}
		prov, err := store.GetPermissionProvenance(ctx, "acme", attacker.ID, target)
		if err != nil || prov.EffectiveRole != RoleNone || len(prov.Entries) != 0 {
			t.Fatalf("defense-in-depth GetPermissionProvenance(attacker, %q) = (%+v, %v), want none", target, prov, err)
		}
	}
	// Upward rogue binding from corp/eng team to parent corp must not grant access on corp or corp/security.
	if role, err := store.GetEffectiveRole(ctx, "acme", engAdmin.ID, corp.ID); err != nil || role != RoleNone {
		t.Fatalf("defense-in-depth upward binding granted %q on parent corp, want none", role)
	}
	if role, err := store.GetEffectiveRole(ctx, "acme", engAdmin.ID, "corp/security/vault"); err != nil || role != RoleNone {
		t.Fatalf("defense-in-depth upward binding granted %q on sibling repo, want none", role)
	}
}

func TestSecurity_PermissionProvenanceRequiresAuthAndAuthorization(t *testing.T) {
	svc, err := NewService(ServiceConfig{
		Store:  NewMemoryStore(),
		Hasher: fastHasher(),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	ctx := tenant.WithTenant(context.Background(), "acme")

	owner, ownerTok := createUserAndSession(t, svc, "acme", "privowner")
	member, memberTok := createUserAndSession(t, svc, "acme", "privmember")
	outsider, outsiderTok := createUserAndSession(t, svc, "acme", "privoutsider")
	tenantAdminTok := createTestTenantAdminToken(t, svc, "acme")

	org, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "private-org", DisplayName: "Private Org"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, org.FullPath, "privmember", RoleRead, MembershipVisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateOrgTeam(ctx, owner.ID, org.FullPath, CreateOrgTeamRequest{Slug: "sec-team", Name: "Secret Security Team"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddOrgTeamMember(ctx, owner.ID, org.FullPath, "sec-team", "privmember"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddTeamRoleBinding(ctx, owner.ID, org.FullPath, "sec-team", CreateTeamRoleBindingRequest{
		TargetType: TeamTargetTypeRepo, TargetID: "private-org/secret-repo", Role: RoleRead,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Unauthenticated requests must be rejected with 401 on both provenance routes.
	for _, route := range []string{"/v1/rbac/provenance", "/v1/auth/rbac/provenance"} {
		rec := doJSONReq(t, handler, http.MethodGet, route+"?principal_id="+member.ID+"&target=private-org/secret-repo", "acme", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s: got %d (%s), want 401", route, rec.Code, rec.Body.String())
		}
	}

	// 2. Outsider cannot query another principal or themselves on targets they cannot read.
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+member.ID+"&target=private-org/secret-repo", "acme", outsiderTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider querying member provenance: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+outsider.ID+"&target=private-org/secret-repo", "acme", outsiderTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider querying self on unreadable target: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+owner.ID+"&target=*", "acme", outsiderTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider querying wildcard target: got %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// 3. Member with RoleRead can query their own provenance, NOT another principal's.
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+owner.ID+"&target=private-org/secret-repo", "acme", memberTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("read member querying owner provenance: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+member.ID+"&target=private-org/secret-repo", "acme", memberTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("read member querying own provenance: got %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// 4. Org owner/admin can query another principal's provenance on their target.
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+member.ID+"&target=private-org/secret-repo", "acme", ownerTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("org owner querying member provenance: got %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// 5. Tenant admin can query wildcard provenance; org owner cannot query wildcard.
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+owner.ID+"&target=*", "acme", ownerTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("org owner querying wildcard provenance: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/rbac/provenance?principal_id="+owner.ID+"&target=*", "acme", tenantAdminTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("tenant admin querying wildcard provenance: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
}

func TestSecurity_OrgCreateAndUpdateRejectSelfAssertedDomainVerified(t *testing.T) {
	svc, err := NewService(ServiceConfig{
		Store:  NewMemoryStore(),
		Hasher: fastHasher(),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	ctx := tenant.WithTenant(context.Background(), "acme")

	owner, ownerTok := createUserAndSession(t, svc, "acme", "domowner")

	// 1. POST /v1/orgs with domain_verified=true must force DomainVerified=false.
	rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", ownerTok, map[string]any{
		"slug":            "spoof-org",
		"display_name":    "Spoof Org",
		"verified_domain": "stravin.dev",
		"domain_verified": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org = %d: %s", rec.Code, rec.Body.String())
	}
	var created OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.DomainVerified {
		t.Fatalf("POST /v1/orgs must force domain_verified=false, got true")
	}

	// 2. PATCH /v1/orgs/{org} with domain_verified=true must not set DomainVerified=true.
	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/spoof-org", "acme", ownerTok, map[string]any{
		"domain_verified": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch org = %d: %s", rec.Code, rec.Body.String())
	}
	var patched OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.DomainVerified {
		t.Fatalf("PATCH /v1/orgs/{org} must not allow setting domain_verified=true")
	}

	// 3. Server-verified org retains DomainVerified=true on unrelated PATCH, but resets to false if verified_domain changes.
	verifiedOrg, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{
		Slug:           "legit-org",
		DisplayName:    "Legit Org",
		VerifiedDomain: "legit.dev",
		DomainVerified: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !verifiedOrg.DomainVerified {
		t.Fatalf("expected server-side verified org to have DomainVerified=true")
	}

	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/legit-org", "acme", ownerTok, map[string]any{
		"description": "Updated description",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch legit org description = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if !patched.DomainVerified {
		t.Fatalf("unrelated PATCH should preserve server-verified DomainVerified=true")
	}

	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/legit-org", "acme", ownerTok, map[string]any{
		"verified_domain": "other.dev",
		"domain_verified": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch legit org domain = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.VerifiedDomain != "other.dev" || patched.DomainVerified {
		t.Fatalf("changing verified_domain must reset domain_verified=false, got %+v", patched)
	}
}
