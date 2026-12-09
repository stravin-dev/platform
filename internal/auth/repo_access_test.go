package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"stravin.dev/platform/pkg/tenant"
)

func generateTestEd25519AuthorizedKey(t *testing.T) (authorizedLine string, fingerprint string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))), ssh.FingerprintSHA256(sshPub)
}

func generateWeakRSA1024AuthorizedKey(t *testing.T) string {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate rsa 1024 key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

func TestRepoDeployKeys_HTTPValidationRBACAndCRUD(t *testing.T) {
	t.Parallel()

	svc, err := NewService(ServiceConfig{Store: NewMemoryStore()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHTTPHandler(svc, false)
	ctx := tenant.WithTenant(context.Background(), "acme")

	adminP, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "alice", Email: "alice@acme.dev", Password: "password-alice-123"})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	writerP, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "bob", Email: "bob@acme.dev", Password: "password-bob-123"})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	if _, err := svc.SetRoleBinding(ctx, adminP.ID, "acme/platform", RoleAdmin); err != nil {
		t.Fatalf("bind alice admin: %v", err)
	}
	if _, err := svc.SetRoleBinding(ctx, writerP.ID, "acme/platform", RoleWrite); err != nil {
		t.Fatalf("bind bob write: %v", err)
	}

	adminLogin, err := svc.LoginWithPassword(ctx, "alice", "password-alice-123", 0)
	if err != nil {
		t.Fatalf("login alice: %v", err)
	}
	writerLogin, err := svc.LoginWithPassword(ctx, "bob", "password-bob-123", 0)
	if err != nil {
		t.Fatalf("login bob: %v", err)
	}

	repoEsc := url.PathEscape("acme/platform")
	basePath := "/v1/repos/" + repoEsc + "/deploy-keys"

	validKey, wantFP := generateTestEd25519AuthorizedKey(t)
	weakRSA := generateWeakRSA1024AuthorizedKey(t)

	// 1. Unauthenticated requests -> 401
	if rec := doJSONReq(t, handler, http.MethodGet, basePath, "acme", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon GET deploy-keys: got %d, want 401", rec.Code)
	}
	if rec := doJSONReq(t, handler, http.MethodPost, basePath, "acme", map[string]any{
		"title": "CI", "public_key_material": validKey,
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon POST deploy-keys: got %d, want 401", rec.Code)
	}

	// 2. Non-admin (write role) -> 403
	if rec := doAuthJSONReq(t, handler, http.MethodGet, basePath, "acme", writerLogin.SessionSecret, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("writer GET deploy-keys: got %d, want 403", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, basePath, "acme", writerLogin.SessionSecret, map[string]any{
		"title": "CI", "public_key_material": validKey,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("writer POST deploy-keys: got %d, want 403", rec.Code)
	}

	// 3. Invalid key material, weak RSA key, and missing title -> 400
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"non-ssh garbage", map[string]any{"title": "Bad", "public_key_material": "not-a-key"}},
		{"weak rsa 1024", map[string]any{"title": "Weak", "public_key_material": weakRSA}},
		{"missing title", map[string]any{"title": "   ", "public_key_material": validKey}},
	} {
		rec := doAuthJSONReq(t, handler, http.MethodPost, basePath, "acme", adminLogin.SessionSecret, tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d (%s), want 400", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 4. Valid key -> 201 Created with real SHA-256 fingerprint and read_only=false
	rec := doAuthJSONReq(t, handler, http.MethodPost, basePath, "acme", adminLogin.SessionSecret, map[string]any{
		"title":               "Production Deploy Runner",
		"public_key_material": validKey + " runner@prod",
		"read_only":           false,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create deploy key: got %d (%s), want 201", rec.Code, rec.Body.String())
	}
	var created DeployKey
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode deploy key: %v", err)
	}
	if created.Fingerprint != wantFP {
		t.Fatalf("fingerprint = %q, want %q", created.Fingerprint, wantFP)
	}
	if created.Algorithm != ssh.KeyAlgoED25519 {
		t.Fatalf("algorithm = %q, want %q", created.Algorithm, ssh.KeyAlgoED25519)
	}
	if created.ReadOnly {
		t.Fatalf("expected read_only=false, got true")
	}
	if created.PublicKeyMaterial != validKey {
		t.Fatalf("normalized key = %q, want %q", created.PublicKeyMaterial, validKey)
	}

	// 5. Duplicate key on same repo -> 409 Conflict
	if dup := doAuthJSONReq(t, handler, http.MethodPost, basePath, "acme", adminLogin.SessionSecret, map[string]any{
		"title":               "Duplicate",
		"public_key_material": validKey,
	}); dup.Code != http.StatusConflict {
		t.Fatalf("duplicate deploy key: got %d (%s), want 409", dup.Code, dup.Body.String())
	}

	// 6. List returns the registered key
	listRec := doAuthJSONReq(t, handler, http.MethodGet, basePath, "acme", adminLogin.SessionSecret, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list deploy keys: got %d (%s), want 200", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		DeployKeys []DeployKey `json:"deploy_keys"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.DeployKeys) != 1 || listResp.DeployKeys[0].ID != created.ID {
		t.Fatalf("unexpected deploy keys list: %+v", listResp.DeployKeys)
	}

	// 7. Non-admin delete -> 403; admin delete -> 204; subsequent delete -> 404
	if delRec := doAuthJSONReq(t, handler, http.MethodDelete, basePath+"/"+created.ID, "acme", writerLogin.SessionSecret, nil); delRec.Code != http.StatusForbidden {
		t.Fatalf("writer DELETE deploy key: got %d, want 403", delRec.Code)
	}
	if delRec := doAuthJSONReq(t, handler, http.MethodDelete, basePath+"/"+created.ID, "acme", adminLogin.SessionSecret, nil); delRec.Code != http.StatusNoContent {
		t.Fatalf("admin DELETE deploy key: got %d (%s), want 204", delRec.Code, delRec.Body.String())
	}
	if delRec := doAuthJSONReq(t, handler, http.MethodDelete, basePath+"/"+created.ID, "acme", adminLogin.SessionSecret, nil); delRec.Code != http.StatusNotFound {
		t.Fatalf("second DELETE deploy key: got %d, want 404", delRec.Code)
	}
}

func TestRepoCollaborators_HTTPUserTeamRBACAndDeduplication(t *testing.T) {
	t.Parallel()

	svc, err := NewService(ServiceConfig{Store: NewMemoryStore()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHTTPHandler(svc, false)
	ctx := tenant.WithTenant(context.Background(), "acme")

	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "alice", Email: "alice@acme.dev", Password: "password-alice-123"})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "bob", Email: "bob@acme.dev", Password: "password-bob-123"})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	carol, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "carol", Email: "carol@acme.dev", Password: "password-carol-123"})
	if err != nil {
		t.Fatalf("create carol: %v", err)
	}
	outsider, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "outsider", Email: "out@other.dev", Password: "password-out-123"})
	if err != nil {
		t.Fatalf("create outsider: %v", err)
	}

	if _, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "acme", DisplayName: "Acme"}); err != nil {
		t.Fatalf("create org acme: %v", err)
	}
	if _, err := svc.CreateOrgTeam(ctx, alice.ID, "acme", CreateOrgTeamRequest{Slug: "platform-eng", Name: "Platform Engineering"}); err != nil {
		t.Fatalf("create team: %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, alice.ID, "acme", "carol", RoleRead, MembershipVisibilityPrivate); err != nil {
		t.Fatalf("add carol to org: %v", err)
	}
	if err := svc.AddOrgTeamMember(ctx, alice.ID, "acme", "platform-eng", "carol"); err != nil {
		t.Fatalf("add carol to team: %v", err)
	}
	if _, err := svc.CreateOrganization(ctx, outsider.ID, CreateOrganizationRequest{Slug: "other", DisplayName: "Other"}); err != nil {
		t.Fatalf("create other org: %v", err)
	}
	if _, err := svc.CreateOrgTeam(ctx, outsider.ID, "other", CreateOrgTeamRequest{Slug: "rival", Name: "Rival"}); err != nil {
		t.Fatalf("create rival team: %v", err)
	}

	// Give bob write access initially (not admin) so we can verify 403 on collaborator management.
	if _, err := svc.SetRoleBinding(ctx, bob.ID, "acme/platform", RoleWrite); err != nil {
		t.Fatalf("bind bob write: %v", err)
	}

	aliceLogin, err := svc.LoginWithPassword(ctx, "alice", "password-alice-123", 0)
	if err != nil {
		t.Fatalf("login alice: %v", err)
	}
	bobLogin, err := svc.LoginWithPassword(ctx, "bob", "password-bob-123", 0)
	if err != nil {
		t.Fatalf("login bob: %v", err)
	}

	repoID := "acme/platform"
	basePath := "/v1/repos/" + url.PathEscape(repoID) + "/collaborators"

	// 1. Anonymous -> 401; non-admin (bob) -> 403
	if rec := doJSONReq(t, handler, http.MethodGet, basePath, "acme", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon GET collaborators: got %d, want 401", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodGet, basePath, "acme", bobLogin.SessionSecret, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("writer GET collaborators: got %d, want 403", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPut, basePath, "acme", bobLogin.SessionSecret, map[string]any{
		"kind": "user", "handle": "carol", "role": "admin",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("writer PUT collaborators: got %d, want 403", rec.Code)
	}

	// 2. Upsert bob from write -> admin (deduplicates, updates effective RBAC role)
	upRec := doAuthJSONReq(t, handler, http.MethodPut, basePath, "acme", aliceLogin.SessionSecret, map[string]any{
		"kind": "user", "handle": "bob", "role": "admin",
	})
	if upRec.Code != http.StatusOK {
		t.Fatalf("upsert bob admin: got %d (%s), want 200", upRec.Code, upRec.Body.String())
	}
	allowed, eff, err := svc.CheckPermission(ctx, bob.ID, repoID, RoleAdmin)
	if err != nil || !allowed || eff != RoleAdmin {
		t.Fatalf("CheckPermission(bob, admin) = (%v, %q, %v), want (true, admin, nil)", allowed, eff, err)
	}

	// 3. Repo admin bob cannot escalate himself or anyone to owner (403)
	if escRec := doAuthJSONReq(t, handler, http.MethodPut, basePath, "acme", bobLogin.SessionSecret, map[string]any{
		"kind": "user", "handle": "bob", "role": "owner",
	}); escRec.Code != http.StatusForbidden {
		t.Fatalf("admin escalate to owner: got %d (%s), want 403", escRec.Code, escRec.Body.String())
	}

	// 4. Add team binding for platform-eng -> maintainer; carol inherits maintainer on repo
	teamRec := doAuthJSONReq(t, handler, http.MethodPut, basePath, "acme", aliceLogin.SessionSecret, map[string]any{
		"kind": "team", "handle": "platform-eng", "role": "maintainer",
	})
	if teamRec.Code != http.StatusOK {
		t.Fatalf("upsert team binding: got %d (%s), want 200", teamRec.Code, teamRec.Body.String())
	}
	allowed, eff, err = svc.CheckPermission(ctx, carol.ID, repoID, RoleMaintainer)
	if err != nil || !allowed || eff != RoleMaintainer {
		t.Fatalf("CheckPermission(carol via team, maintainer) = (%v, %q, %v), want (true, maintainer, nil)", allowed, eff, err)
	}

	// 5. Update same team binding to write -> deduplicated, carol now has write (not maintainer)
	teamRec2 := doAuthJSONReq(t, handler, http.MethodPut, basePath, "acme", aliceLogin.SessionSecret, map[string]any{
		"kind": "team", "handle": "platform-eng", "role": "write",
	})
	if teamRec2.Code != http.StatusOK {
		t.Fatalf("update team binding: got %d (%s), want 200", teamRec2.Code, teamRec2.Body.String())
	}
	allowed, eff, err = svc.CheckPermission(ctx, carol.ID, repoID, RoleMaintainer)
	if err != nil || allowed || eff != RoleWrite {
		t.Fatalf("CheckPermission(carol after downgrade) = (%v, %q, %v), want (false, write, nil)", allowed, eff, err)
	}

	// 6. Cross-org team binding rejected -> 403
	if crossRec := doAuthJSONReq(t, handler, http.MethodPut, basePath, "acme", aliceLogin.SessionSecret, map[string]any{
		"kind": "team", "handle": "@other/rival", "role": "read",
	}); crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-org team binding: got %d (%s), want 403", crossRec.Code, crossRec.Body.String())
	}

	// 7. List collaborators shows exactly 1 user (bob) + 1 team (platform-eng), no duplicates
	listRec := doAuthJSONReq(t, handler, http.MethodGet, basePath, "acme", aliceLogin.SessionSecret, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list collaborators: got %d (%s), want 200", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Collaborators []RepoCollaboratorBinding `json:"collaborators"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode collaborators: %v", err)
	}
	if len(listResp.Collaborators) != 2 {
		t.Fatalf("expected 2 deduplicated collaborators, got %d: %+v", len(listResp.Collaborators), listResp.Collaborators)
	}

	// 8. Delete user & team bindings -> 204 and RBAC revoked
	if delUser := doAuthJSONReq(t, handler, http.MethodDelete, basePath+"/user/bob", "acme", aliceLogin.SessionSecret, nil); delUser.Code != http.StatusNoContent {
		t.Fatalf("delete bob binding: got %d (%s), want 204", delUser.Code, delUser.Body.String())
	}
	if allowed, _, _ := svc.CheckPermission(ctx, bob.ID, repoID, RoleRead); allowed {
		t.Fatalf("bob should have no access after delete")
	}

	if delTeam := doAuthJSONReq(t, handler, http.MethodDelete, basePath+"/team/platform-eng", "acme", aliceLogin.SessionSecret, nil); delTeam.Code != http.StatusNoContent {
		t.Fatalf("delete team binding: got %d (%s), want 204", delTeam.Code, delTeam.Body.String())
	}
	if allowed, eff, _ := svc.CheckPermission(ctx, carol.ID, repoID, RoleWrite); allowed || eff != RoleRead {
		t.Fatalf("carol should fall back to org read role after team binding delete, got allowed=%v eff=%q", allowed, eff)
	}
}
