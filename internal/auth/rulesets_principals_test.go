package auth

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type capturedAuthEvent struct {
	subject string
	env     events.Envelope
}

type recordingEventPublisher struct {
	mu     sync.Mutex
	events []capturedAuthEvent
}

func (p *recordingEventPublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, capturedAuthEvent{subject: subject, env: env})
	return nil
}

func (p *recordingEventPublisher) list() []capturedAuthEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]capturedAuthEvent, len(p.events))
	copy(out, p.events)
	return out
}

func roleForOrgScope(orgRoles []OrgScopeRole, orgID string) Role {
	for _, r := range orgRoles {
		if r.OrgID == orgID {
			return r.Role
		}
	}
	return RoleNone
}

func TestResolvePrincipalsForRepo_PerScopeOrgRolesNoChildEscalation(t *testing.T) {
	t.Parallel()

	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rootOwner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "rootowner",
		Email:         "rootowner@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(rootowner): %v", err)
	}
	childOwner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "childowner",
		Email:         "childowner@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(childowner): %v", err)
	}
	grandchildOwner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "grandchildowner",
		Email:         "grandchildowner@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(grandchildowner): %v", err)
	}
	repoOnlyAdmin, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "repoadmin",
		Email:         "repoadmin@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(repoadmin): %v", err)
	}
	inactiveUser, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "inactive",
		Email:         "inactive@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(inactive): %v", err)
	}

	// Build 3-level hierarchy: acme (root) -> acme/eng -> acme/eng/payments
	rootOrg, err := svc.CreateOrganization(ctx, rootOwner.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme): %v", err)
	}
	engOrg, err := svc.CreateOrganization(ctx, rootOwner.ID, CreateOrganizationRequest{
		ParentPath:  "acme",
		Slug:        "eng",
		DisplayName: "Engineering",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/eng): %v", err)
	}
	payOrg, err := svc.CreateOrganization(ctx, rootOwner.ID, CreateOrganizationRequest{
		ParentPath:  "acme/eng",
		Slug:        "payments",
		DisplayName: "Payments",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/eng/payments): %v", err)
	}

	repoID := "acme/eng/payments/ledger"

	// childOwner: read on root acme, owner on acme/eng, PLUS direct repo admin & repo-team owner on ledger.
	if _, err := svc.UpsertOrgMembership(ctx, rootOwner.ID, "acme", childOwner.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMember(root, read): %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, rootOwner.ID, "acme/eng", childOwner.Username, RoleOwner, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMember(eng, owner): %v", err)
	}
	if _, err := svc.SetRoleBinding(ctx, childOwner.ID, repoID, RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding(childOwner, admin): %v", err)
	}
	payTeam, err := svc.CreateOrgTeam(ctx, rootOwner.ID, "acme/eng/payments", CreateOrgTeamRequest{
		Slug: "ledger-ops",
		Name: "Ledger Ops",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam: %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, rootOwner.ID, "acme/eng/payments", payTeam.Slug, childOwner.Username, "member"); err != nil {
		t.Fatalf("AddOrgTeamMember(childOwner): %v", err)
	}
	if _, err := svc.AddTeamRoleBinding(ctx, rootOwner.ID, "acme/eng/payments", payTeam.Slug, CreateTeamRoleBindingRequest{
		TargetType: TeamTargetTypeRepo,
		TargetID:   repoID,
		Role:       RoleOwner,
	}); err != nil {
		t.Fatalf("AddTeamRoleBinding(repo, owner): %v", err)
	}

	// grandchildOwner: owner ONLY on acme/eng/payments (no membership on acme or acme/eng).
	if _, err := svc.UpsertOrgMembership(ctx, rootOwner.ID, "acme/eng/payments", grandchildOwner.Username, RoleOwner, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMember(payments, owner): %v", err)
	}

	// repoOnlyAdmin: direct repo admin (no org memberships at all -> zero org_roles).
	if _, err := svc.SetRoleBinding(ctx, repoOnlyAdmin.ID, repoID, RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding(repoOnlyAdmin, admin): %v", err)
	}

	// Deactivate inactiveUser after giving them root ownership to prove inactive fails closed.
	if _, err := svc.UpsertOrgMembership(ctx, rootOwner.ID, "acme", inactiveUser.Username, RoleOwner, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMember(inactive): %v", err)
	}
	if _, err := svc.RevokePrincipal(ctx, inactiveUser.ID, "deactivated", true, nil); err != nil {
		t.Fatalf("RevokePrincipal(inactive): %v", err)
	}

	res, err := svc.ResolvePrincipalsForRepo(ctx, repoID, []string{
		childOwner.ID,
		grandchildOwner.ID,
		repoOnlyAdmin.ID,
		inactiveUser.ID,
	})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForRepo: %v", err)
	}

	// Ancestor chain must be ordered root -> child -> direct org.
	wantAncestors := []string{rootOrg.ID, engOrg.ID, payOrg.ID}
	if len(res.OrgAncestorIDs) != len(wantAncestors) {
		t.Fatalf("org_ancestor_ids = %v, want %v", res.OrgAncestorIDs, wantAncestors)
	}
	for i := range wantAncestors {
		if res.OrgAncestorIDs[i] != wantAncestors[i] {
			t.Fatalf("org_ancestor_ids[%d] = %q, want %q", i, res.OrgAncestorIDs[i], wantAncestors[i])
		}
	}

	byID := make(map[string]ResolvedPrincipalForRepo, len(res.Principals))
	for _, rp := range res.Principals {
		byID[rp.PrincipalID] = rp
	}

	// 1. childOwner: MUST stay "read" on root org (NOT owner/admin), "owner" on eng and payments.
	co := byID[childOwner.ID]
	if co.ActorKind != ActorKindHuman {
		t.Fatalf("childOwner actor_kind = %q, want human", co.ActorKind)
	}
	if co.RepoRole != RoleOwner {
		t.Fatalf("childOwner repo_role = %q, want owner", co.RepoRole)
	}
	if got := roleForOrgScope(co.OrgRoles, rootOrg.ID); got != RoleRead {
		t.Fatalf("SECURITY VIOLATION: child-org owner got role %q on parent org %s, want read", got, rootOrg.ID)
	}
	if got := roleForOrgScope(co.OrgRoles, engOrg.ID); got != RoleOwner {
		t.Fatalf("childOwner role on engOrg = %q, want owner", got)
	}
	if got := roleForOrgScope(co.OrgRoles, payOrg.ID); got != RoleOwner {
		t.Fatalf("childOwner role on payOrg = %q, want owner (inherited from eng)", got)
	}

	// 2. grandchildOwner: MUST have RoleNone on both acme and acme/eng, owner ONLY on acme/eng/payments.
	goRes := byID[grandchildOwner.ID]
	if got := roleForOrgScope(goRes.OrgRoles, rootOrg.ID); got != RoleNone {
		t.Fatalf("SECURITY VIOLATION: grandchild-org owner got role %q on root org, want none", got)
	}
	if got := roleForOrgScope(goRes.OrgRoles, engOrg.ID); got != RoleNone {
		t.Fatalf("SECURITY VIOLATION: grandchild-org owner got role %q on parent org, want none", got)
	}
	if got := roleForOrgScope(goRes.OrgRoles, payOrg.ID); got != RoleOwner {
		t.Fatalf("grandchildOwner role on payOrg = %q, want owner", got)
	}

	// 3. repoOnlyAdmin: repo_role = admin (from direct repo binding), ZERO org_roles elevation.
	ra := byID[repoOnlyAdmin.ID]
	if ra.RepoRole != RoleAdmin {
		t.Fatalf("repoOnlyAdmin repo_role = %q, want admin", ra.RepoRole)
	}
	if len(ra.OrgRoles) != 0 {
		t.Fatalf("SECURITY VIOLATION: repo-only admin got org_roles %+v, want empty", ra.OrgRoles)
	}

	// 4. inactiveUser: zero privileges.
	in := byID[inactiveUser.ID]
	if in.RepoRole != RoleNone || len(in.OrgRoles) != 0 || len(in.TeamIDs) != 0 {
		t.Fatalf("inactive principal must resolve to zero privileges, got %+v", in)
	}
}

func TestResolvePrincipalsForRepo_AncestorTeamsOnlyAndCap128(t *testing.T) {
	t.Parallel()

	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	owner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "owner", Email: "owner@acme.dev", EmailVerified: true})
	if err != nil {
		t.Fatalf("CreatePrincipal(owner): %v", err)
	}
	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "alice", Email: "alice@acme.dev", EmailVerified: true})
	if err != nil {
		t.Fatalf("CreatePrincipal(alice): %v", err)
	}

	if _, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "acme", DisplayName: "Acme"}); err != nil {
		t.Fatalf("CreateOrganization(acme): %v", err)
	}
	if _, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{ParentPath: "acme", Slug: "eng", DisplayName: "Eng"}); err != nil {
		t.Fatalf("CreateOrganization(acme/eng): %v", err)
	}
	if _, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{ParentPath: "acme", Slug: "sales", DisplayName: "Sales"}); err != nil {
		t.Fatalf("CreateOrganization(acme/sales): %v", err)
	}
	if _, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "other", DisplayName: "Other"}); err != nil {
		t.Fatalf("CreateOrganization(other): %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, "acme", alice.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(acme): %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, "acme/eng", alice.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(acme/eng): %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, "acme/sales", alice.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(acme/sales): %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, "other", alice.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(other): %v", err)
	}

	// Add alice to sibling org team (acme/sales) and unrelated org team (other) — must NEVER appear.
	salesTeam, err := svc.CreateOrgTeam(ctx, owner.ID, "acme/sales", CreateOrgTeamRequest{Slug: "sales-team", Name: "Sales Team"})
	if err != nil {
		t.Fatalf("CreateOrgTeam(sales): %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, owner.ID, "acme/sales", salesTeam.Slug, alice.Username, "member"); err != nil {
		t.Fatalf("AddOrgTeamMember(sales): %v", err)
	}
	otherTeam, err := svc.CreateOrgTeam(ctx, owner.ID, "other", CreateOrgTeamRequest{Slug: "other-team", Name: "Other Team"})
	if err != nil {
		t.Fatalf("CreateOrgTeam(other): %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, owner.ID, "other", otherTeam.Slug, alice.Username, "member"); err != nil {
		t.Fatalf("AddOrgTeamMember(other): %v", err)
	}

	// Add alice to 1 ancestor team -> not truncated, sibling/other excluded.
	t0, err := svc.CreateOrgTeam(ctx, owner.ID, "acme", CreateOrgTeamRequest{Slug: "anc-team-0", Name: "Anc Team 0"})
	if err != nil {
		t.Fatalf("CreateOrgTeam(anc-team-0): %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, owner.ID, "acme", t0.Slug, alice.Username, "member"); err != nil {
		t.Fatalf("AddOrgTeamMember(anc-team-0): %v", err)
	}

	res1, err := svc.ResolvePrincipalsForRepo(ctx, "acme/eng/core", []string{alice.ID})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForRepo(1 team): %v", err)
	}
	if res1.Principals[0].TeamIDsTruncated {
		t.Fatalf("expected team_ids_truncated=false for 1 ancestor team")
	}
	if len(res1.Principals[0].TeamIDs) != 1 || res1.Principals[0].TeamIDs[0] != t0.ID {
		t.Fatalf("team_ids = %v, want [%s] (sibling/unrelated teams must be excluded)", res1.Principals[0].TeamIDs, t0.ID)
	}

	// Add 129 more ancestor teams (total 130 > 128) across acme and acme/eng.
	for i := 1; i < 130; i++ {
		orgPath := "acme"
		if i%2 == 0 {
			orgPath = "acme/eng"
		}
		slug := fmt.Sprintf("anc-team-%03d", i)
		tm, err := svc.CreateOrgTeam(ctx, owner.ID, orgPath, CreateOrgTeamRequest{Slug: slug, Name: slug})
		if err != nil {
			t.Fatalf("CreateOrgTeam(%s): %v", slug, err)
		}
		if err := svc.UpsertOrgTeamMember(ctx, owner.ID, orgPath, tm.Slug, alice.Username, "member"); err != nil {
			t.Fatalf("AddOrgTeamMember(%s): %v", slug, err)
		}
	}

	res130, err := svc.ResolvePrincipalsForRepo(ctx, "acme/eng/core", []string{alice.ID})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForRepo(130 teams): %v", err)
	}
	rp := res130.Principals[0]
	if len(rp.TeamIDs) != MaxClaimTeamIDs {
		t.Fatalf("len(team_ids) = %d, want %d", len(rp.TeamIDs), MaxClaimTeamIDs)
	}
	if !rp.TeamIDsTruncated {
		t.Fatalf("expected team_ids_truncated=true when ancestor teams exceed 128")
	}
	for _, tid := range rp.TeamIDs {
		if tid == salesTeam.ID || tid == otherTeam.ID {
			t.Fatalf("non-ancestor team %s leaked into team_ids", tid)
		}
	}
}

func TestExpandTeamMembers_ByIDAndSlugAndActiveOnly(t *testing.T) {
	t.Parallel()

	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	owner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "owner", Email: "owner@acme.dev", EmailVerified: true})
	if err != nil {
		t.Fatalf("CreatePrincipal(owner): %v", err)
	}
	agent, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "ci-agent",
		Email:         "ci-agent@acme.dev",
		EmailVerified: true,
		ActorKind:     ActorKindAgent,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(agent): %v", err)
	}
	if !strings.HasPrefix(agent.ID, "agt_") {
		t.Fatalf("agent principal ID = %q, want agt_ prefix", agent.ID)
	}
	deactivated, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "gone", Email: "gone@acme.dev", EmailVerified: true})
	if err != nil {
		t.Fatalf("CreatePrincipal(gone): %v", err)
	}

	if _, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "acme", DisplayName: "Acme"}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	team, err := svc.CreateOrgTeam(ctx, owner.ID, "acme", CreateOrgTeamRequest{Slug: "reviewers", Name: "Reviewers"})
	if err != nil {
		t.Fatalf("CreateOrgTeam: %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, "acme", agent.Username, RoleWrite, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(agent): %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, "acme", deactivated.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(deactivated): %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, owner.ID, "acme", "reviewers", owner.Username, "maintainer"); err != nil {
		t.Fatalf("AddOrgTeamMember(owner): %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, owner.ID, "acme", "reviewers", agent.Username, "member"); err != nil {
		t.Fatalf("AddOrgTeamMember(agent): %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, owner.ID, "acme", "reviewers", deactivated.Username, "member"); err != nil {
		t.Fatalf("AddOrgTeamMember(deactivated): %v", err)
	}
	if _, err := svc.RevokePrincipal(ctx, deactivated.ID, "offboarded", true, nil); err != nil {
		t.Fatalf("RevokePrincipal(deactivated): %v", err)
	}

	// Pass both team ID and @acme/reviewers slug to verify both work and deduplicate.
	res, err := svc.ExpandTeamMembers(ctx, []string{team.ID, "@acme/reviewers"})
	if err != nil {
		t.Fatalf("ExpandTeamMembers: %v", err)
	}
	if len(res.Teams) != 1 {
		t.Fatalf("len(teams) = %d, want 1 (deduplicated)", len(res.Teams))
	}
	if len(res.Teams[0].Members) != 2 {
		t.Fatalf("len(members) = %d, want 2 active members (deactivated excluded)", len(res.Teams[0].Members))
	}
	kinds := make(map[string]ActorKind)
	for _, m := range res.Teams[0].Members {
		kinds[m.PrincipalID] = m.ActorKind
	}
	if kinds[owner.ID] != ActorKindHuman || kinds[agent.ID] != ActorKindAgent {
		t.Fatalf("unexpected member actor_kinds: %+v", kinds)
	}
}

func TestSigningKeysResolveAndRevocationEvents(t *testing.T) {
	t.Parallel()

	ctx := tenant.WithTenant(context.Background(), "acme")
	pub := &recordingEventPublisher{}
	svc, err := NewService(ServiceConfig{Hasher: fastHasher(), Events: pub})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "alice",
		Email:         "alice@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}

	gpgArmored := buildTestArmoredGPGKey(t, "Alice <alice@acme.dev>", 0x42)
	gpgKey, err := svc.RegisterGPGKey(ctx, alice.ID, gpgArmored)
	if err != nil {
		t.Fatalf("RegisterGPGKey: %v", err)
	}
	sshSignKey, err := svc.RegisterSSHKey(ctx, alice.ID, "signing-key", generateTestSSHEd25519(t), true)
	if err != nil {
		t.Fatalf("RegisterSSHKey(signing): %v", err)
	}
	sshAuthOnlyKey, err := svc.RegisterSSHKey(ctx, alice.ID, "auth-only-key", generateTestSSHEd25519(t), false)
	if err != nil {
		t.Fatalf("RegisterSSHKey(auth-only): %v", err)
	}

	// Resolve by email returns GPG key + signing-enabled SSH key, NOT auth-only SSH key.
	byEmail, err := svc.ResolveSigningKeys(ctx, ResolveSigningKeysRequest{Email: "alice@acme.dev"})
	if err != nil {
		t.Fatalf("ResolveSigningKeys(email): %v", err)
	}
	if len(byEmail.Keys) != 2 {
		t.Fatalf("len(keys) by email = %d, want 2 (1 gpg + 1 signing ssh), got %+v", len(byEmail.Keys), byEmail.Keys)
	}
	for _, k := range byEmail.Keys {
		if k.ID == sshAuthOnlyKey.ID {
			t.Fatalf("non-signing SSH key %s must not be returned by ResolveSigningKeys", sshAuthOnlyKey.ID)
		}
	}

	// Resolve by GPG long key_id.
	byGPGID, err := svc.ResolveSigningKeys(ctx, ResolveSigningKeysRequest{Fingerprint: gpgKey.KeyID})
	if err != nil {
		t.Fatalf("ResolveSigningKeys(gpg key_id): %v", err)
	}
	if len(byGPGID.Keys) != 1 || byGPGID.Keys[0].ID != gpgKey.ID || byGPGID.Keys[0].Kind != "gpg" {
		t.Fatalf("ResolveSigningKeys(gpg key_id) = %+v, want %s", byGPGID.Keys, gpgKey.ID)
	}

	// Resolve by SSH SHA256 fingerprint.
	bySSHFP, err := svc.ResolveSigningKeys(ctx, ResolveSigningKeysRequest{Fingerprint: sshSignKey.Fingerprint})
	if err != nil {
		t.Fatalf("ResolveSigningKeys(ssh fp): %v", err)
	}
	if len(bySSHFP.Keys) != 1 || bySSHFP.Keys[0].ID != sshSignKey.ID || bySSHFP.Keys[0].Kind != "ssh" {
		t.Fatalf("ResolveSigningKeys(ssh fp) = %+v, want %s", bySSHFP.Keys, sshSignKey.ID)
	}

	// Delete GPG key -> emits gpg_key.revoked.
	if err := svc.DeleteGPGKey(ctx, gpgKey.ID); err != nil {
		t.Fatalf("DeleteGPGKey: %v", err)
	}
	// Delete signing-enabled SSH key -> emits ssh_signing_key.revoked.
	if err := svc.DeleteSSHKey(ctx, sshSignKey.ID); err != nil {
		t.Fatalf("DeleteSSHKey(signing): %v", err)
	}
	// Delete auth-only SSH key -> emits NO ssh_signing_key.revoked.
	if err := svc.DeleteSSHKey(ctx, sshAuthOnlyKey.ID); err != nil {
		t.Fatalf("DeleteSSHKey(auth-only): %v", err)
	}

	var gpgRevokedCount, sshSigningRevokedCount int
	for _, ev := range pub.list() {
		switch {
		case ev.subject == "stravin.auth.acme.gpg_key.revoked" && ev.env.EventType == "auth.gpg_key.revoked":
			if !strings.Contains(string(ev.env.Payload), gpgKey.Fingerprint) {
				t.Fatalf("gpg_key.revoked payload missing fingerprint: %s", string(ev.env.Payload))
			}
			gpgRevokedCount++
		case ev.subject == "stravin.auth.acme.ssh_signing_key.revoked" && ev.env.EventType == "auth.ssh_signing_key.revoked":
			if !strings.Contains(string(ev.env.Payload), sshSignKey.Fingerprint) {
				t.Fatalf("ssh_signing_key.revoked payload missing fingerprint: %s", string(ev.env.Payload))
			}
			sshSigningRevokedCount++
		}
	}
	if gpgRevokedCount != 1 {
		t.Fatalf("gpg_key.revoked count = %d, want 1", gpgRevokedCount)
	}
	if sshSigningRevokedCount != 1 {
		t.Fatalf("ssh_signing_key.revoked count = %d, want 1", sshSigningRevokedCount)
	}
}

func TestAgentTokenOnBehalfOfAndScopedCoreClaimsTTL(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{
		Hasher: fastHasher(),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	human, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "alice",
		Email:         "alice@acme.dev",
		EmailVerified: true,
		ActorKind:     ActorKindHuman,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(human): %v", err)
	}
	agent, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "coder-agent",
		Email:         "coder-agent@acme.dev",
		EmailVerified: true,
		ActorKind:     ActorKindAgent,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(agent): %v", err)
	}

	rootOrg, err := svc.CreateOrganization(ctx, human.ID, CreateOrganizationRequest{Slug: "acme", DisplayName: "Acme"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, human.ID, "acme", agent.Username, RoleWrite, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMember(agent): %v", err)
	}
	repoID := "acme/monorepo"

	// Non-agent principal cannot mint a token with on_behalf_of.
	if _, err := svc.ExchangeToken(ctx, ExchangeTokenRequest{
		PrincipalID: human.ID,
		Audience:    "stravin-core",
		RepoID:      repoID,
		Scopes:      []string{"git:write"},
		OnBehalfOf:  human.ID,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when non-agent sets on_behalf_of, got %v", err)
	}

	// Agent cannot set on_behalf_of to another agent.
	if _, err := svc.ExchangeToken(ctx, ExchangeTokenRequest{
		PrincipalID: agent.ID,
		Audience:    "stravin-core",
		RepoID:      repoID,
		Scopes:      []string{"git:write"},
		OnBehalfOf:  agent.ID,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when agent sets on_behalf_of to non-human, got %v", err)
	}

	// Agent minting scoped Core token with include_claims=true and requested TTL=300s MUST cap TTL to <= 60s.
	minted, err := svc.ExchangeToken(ctx, ExchangeTokenRequest{
		PrincipalID:   agent.ID,
		Audience:      "stravin-core",
		RepoID:        repoID,
		Scopes:        []string{"git:write"},
		OnBehalfOf:    human.ID,
		IncludeClaims: true,
		TTLSeconds:    300,
	})
	if err != nil {
		t.Fatalf("ExchangeToken(agent, include_claims): %v", err)
	}
	if minted.ExpiresIn != 60 {
		t.Fatalf("scoped Core claims token ExpiresIn = %d, want 60 (capped at <= 60s)", minted.ExpiresIn)
	}

	claims, err := svc.JWKS().VerifyToken(minted.AccessToken, "stravin-core")
	if err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if claims.Exp-claims.Iat > 60 {
		t.Fatalf("JWT exp-iat = %d, want <= 60", claims.Exp-claims.Iat)
	}
	if claims.ActorKind != ActorKindAgent {
		t.Fatalf("claims.ActorKind = %q, want agent", claims.ActorKind)
	}
	if claims.OnBehalfOf != human.ID {
		t.Fatalf("claims.OnBehalfOf = %q, want %q", claims.OnBehalfOf, human.ID)
	}
	if claims.RepoRole != RoleWrite {
		t.Fatalf("claims.RepoRole = %q, want write", claims.RepoRole)
	}
	if got := roleForOrgScope(claims.OrgRoles, rootOrg.ID); got != RoleWrite {
		t.Fatalf("claims.OrgRoles[%s] = %q, want write", rootOrg.ID, got)
	}
	if claims.ClaimsEpoch < 1 {
		t.Fatalf("claims.ClaimsEpoch = %d, want >= 1 (incremented on UpsertOrgMember)", claims.ClaimsEpoch)
	}
}

func TestClaimsEpoch_O1InvalidationAndValkeyRESP2(t *testing.T) {
	t.Parallel()

	if got := ValkeyClaimsEpochKey("acme", "usr_1"); got != "auth:claims_epoch:acme:usr_1" {
		t.Fatalf("ValkeyClaimsEpochKey = %q", got)
	}
	if got := ValkeyClaimsCacheKey("acme", "usr_1", 7, "acme/repo"); got != "auth:claims:acme:usr_1:7:acme/repo" {
		t.Fatalf("ValkeyClaimsCacheKey = %q", got)
	}

	// Start a minimal mock RESP2 server to verify ValkeyRevocationStore INCR/GET wire protocol.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var mu sync.Mutex
	kv := make(map[string]int64)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					header, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if !strings.HasPrefix(header, "*") {
						return
					}
					argc, _ := strconv.Atoi(strings.TrimSpace(header[1:]))
					args := make([]string, 0, argc)
					for range argc {
						lenLine, err := br.ReadString('\n')
						if err != nil {
							return
						}
						n, _ := strconv.Atoi(strings.TrimSpace(lenLine[1:]))
						buf := make([]byte, n+2)
						if _, err := br.Read(buf); err != nil {
							return
						}
						args = append(args, string(buf[:n]))
					}
					if len(args) < 2 {
						return
					}
					switch strings.ToUpper(args[0]) {
					case "INCR":
						mu.Lock()
						kv[args[1]]++
						val := kv[args[1]]
						mu.Unlock()
						_, _ = fmt.Fprintf(c, ":%d\r\n", val)
					case "GET":
						mu.Lock()
						val, ok := kv[args[1]]
						mu.Unlock()
						if !ok {
							_, _ = c.Write([]byte("$-1\r\n"))
						} else {
							s := strconv.FormatInt(val, 10)
							_, _ = fmt.Fprintf(c, "$%d\r\n%s\r\n", len(s), s)
						}
					default:
						_, _ = c.Write([]byte("+OK\r\n"))
					}
				}
			}(conn)
		}
	}()

	revStore, err := NewValkeyRevocationStore(ValkeyRevocationConfig{Addr: ln.Addr().String()})
	if err != nil {
		t.Fatalf("NewValkeyRevocationStore: %v", err)
	}
	defer func() { _ = revStore.Close() }()

	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{Hasher: fastHasher(), Revocations: revStore})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "alice", Email: "alice@acme.dev", EmailVerified: true})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}

	// Starts at 0.
	ep0, err := svc.GetClaimsEpoch(ctx, alice.ID)
	if err != nil || ep0 != 0 {
		t.Fatalf("initial claims_epoch = (%d, %v), want (0, nil)", ep0, err)
	}

	// Role binding mutation increments claims_epoch in O(1).
	if _, err := svc.SetRoleBinding(ctx, alice.ID, "acme/repo", RoleWrite); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}
	ep1, err := svc.GetClaimsEpoch(ctx, alice.ID)
	if err != nil || ep1 != 1 {
		t.Fatalf("claims_epoch after SetRoleBinding = (%d, %v), want (1, nil)", ep1, err)
	}

	// Principal revocation increments claims_epoch again.
	if _, err := svc.RevokePrincipal(ctx, alice.ID, "compromised", false, nil); err != nil {
		t.Fatalf("RevokePrincipal: %v", err)
	}
	ep2, err := svc.GetClaimsEpoch(ctx, alice.ID)
	if err != nil || ep2 != 2 {
		t.Fatalf("claims_epoch after RevokePrincipal = (%d, %v), want (2, nil)", ep2, err)
	}

	// ResolvePrincipalsForRepo reports the live claims_epoch.
	resolved, err := svc.ResolvePrincipalsForRepo(ctx, "acme/repo", []string{alice.ID})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForRepo: %v", err)
	}
	if resolved.Principals[0].ClaimsEpoch != 2 {
		t.Fatalf("resolved claims_epoch = %d, want 2", resolved.Principals[0].ClaimsEpoch)
	}
}

func TestRulesetsAuthFoundations_HTTPEndpoints(t *testing.T) {
	t.Parallel()

	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHTTPHandler(svc, false)

	owner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "owner", Email: "owner@acme.dev", EmailVerified: true})
	if err != nil {
		t.Fatalf("CreatePrincipal(owner): %v", err)
	}
	if _, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "acme", DisplayName: "Acme"}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	team, err := svc.CreateOrgTeam(ctx, owner.ID, "acme", CreateOrgTeamRequest{Slug: "core", Name: "Core"})
	if err != nil {
		t.Fatalf("CreateOrgTeam: %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctx, owner.ID, "acme", "core", owner.Username, "maintainer"); err != nil {
		t.Fatalf("AddOrgTeamMember: %v", err)
	}
	sshKey, err := svc.RegisterSSHKey(ctx, owner.ID, "signing", generateTestSSHEd25519(t), true)
	if err != nil {
		t.Fatalf("RegisterSSHKey: %v", err)
	}

	doPost := func(path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(tenant.HeaderName, "acme")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. POST /v1/auth/principals/resolve-for-repo
	rec := doPost("/v1/auth/principals/resolve-for-repo", map[string]any{
		"repo_id":       "acme/monorepo",
		"principal_ids": []string{owner.ID},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/auth/principals/resolve-for-repo status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resolveResp ResolvePrincipalsForRepoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resolveResp); err != nil {
		t.Fatalf("decode resolve response: %v", err)
	}
	if len(resolveResp.Principals) != 1 || resolveResp.Principals[0].RepoRole != RoleOwner {
		t.Fatalf("unexpected resolve response: %+v", resolveResp)
	}

	// 2. POST /v1/auth/teams/expand-members
	rec = doPost("/v1/auth/teams/expand-members", map[string]any{
		"team_ids": []string{team.ID},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/auth/teams/expand-members status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var expandResp ExpandTeamMembersResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &expandResp); err != nil {
		t.Fatalf("decode expand response: %v", err)
	}
	if len(expandResp.Teams) != 1 || len(expandResp.Teams[0].Members) != 1 {
		t.Fatalf("unexpected expand response: %+v", expandResp)
	}

	// 3. POST /v1/auth/signing-keys/resolve
	rec = doPost("/v1/auth/signing-keys/resolve", map[string]any{
		"fingerprint": sshKey.Fingerprint,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/auth/signing-keys/resolve status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var keysResp ResolveSigningKeysResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &keysResp); err != nil {
		t.Fatalf("decode signing keys response: %v", err)
	}
	if len(keysResp.Keys) != 1 || keysResp.Keys[0].ID != sshKey.ID {
		t.Fatalf("unexpected signing keys response: %+v", keysResp)
	}
}

func TestRulesetsAuthFoundations_CrossTenantIsolation(t *testing.T) {
	t.Parallel()

	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")

	svc, err := NewService(ServiceConfig{Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Provision tenant A: human owner, org, team, repo role binding, GPG+SSH signing keys, claims_epoch > 0.
	aliceA, err := svc.CreatePrincipal(ctxA, CreatePrincipalRequest{
		Username:      "alice",
		Email:         "alice@tenant-a.dev",
		EmailVerified: true,
		ActorKind:     ActorKindHuman,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(aliceA): %v", err)
	}
	if _, err := svc.CreateOrganization(ctxA, aliceA.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme A",
	}); err != nil {
		t.Fatalf("CreateOrganization(tenant-a): %v", err)
	}
	teamA, err := svc.CreateOrgTeam(ctxA, aliceA.ID, "acme", CreateOrgTeamRequest{
		Slug: "reviewers",
		Name: "Reviewers A",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(tenant-a): %v", err)
	}
	if err := svc.UpsertOrgTeamMember(ctxA, aliceA.ID, "acme", "reviewers", aliceA.Username, "maintainer"); err != nil {
		t.Fatalf("UpsertOrgTeamMember(tenant-a): %v", err)
	}
	if _, err := svc.SetRoleBinding(ctxA, aliceA.ID, "acme/repo", RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding(tenant-a): %v", err)
	}
	gpgKeyA, err := svc.RegisterGPGKey(ctxA, aliceA.ID, buildTestArmoredGPGKey(t, "Alice A <alice@tenant-a.dev>", 0x77))
	if err != nil {
		t.Fatalf("RegisterGPGKey(tenant-a): %v", err)
	}
	sshKeyA, err := svc.RegisterSSHKey(ctxA, aliceA.ID, "signing-a", generateTestSSHEd25519(t), true)
	if err != nil {
		t.Fatalf("RegisterSSHKey(tenant-a): %v", err)
	}

	// Provision tenant B: agent principal.
	agentB, err := svc.CreatePrincipal(ctxB, CreatePrincipalRequest{
		Username:      "bot-b",
		Email:         "bot@tenant-b.dev",
		EmailVerified: true,
		ActorKind:     ActorKindAgent,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(agentB): %v", err)
	}

	// 1. ResolvePrincipalsForRepo: tenant B cannot resolve tenant A's orgs, principals, roles, teams, or claims_epoch.
	resB, err := svc.ResolvePrincipalsForRepo(ctxB, "acme/repo", []string{aliceA.ID})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForRepo(tenant-b): %v", err)
	}
	if len(resB.OrgAncestorIDs) != 0 {
		t.Fatalf("tenant-b resolved tenant-a org ancestors: %v", resB.OrgAncestorIDs)
	}
	if len(resB.Principals) != 1 {
		t.Fatalf("len(resB.Principals) = %d, want 1", len(resB.Principals))
	}
	gotAFromB := resB.Principals[0]
	if gotAFromB.RepoRole != RoleNone || len(gotAFromB.OrgRoles) != 0 || len(gotAFromB.TeamIDs) != 0 || len(gotAFromB.AuditViewScopes) != 0 || gotAFromB.ClaimsEpoch != 0 {
		t.Fatalf("tenant-b leaked tenant-a principal state: %+v", gotAFromB)
	}

	// 2. ExpandTeamMembers: tenant B cannot expand tenant A's team by ID or @org/team-slug.
	expB, err := svc.ExpandTeamMembers(ctxB, []string{teamA.ID, "@acme/reviewers"})
	if err != nil {
		t.Fatalf("ExpandTeamMembers(tenant-b): %v", err)
	}
	if len(expB.Teams) != 0 {
		t.Fatalf("tenant-b expanded tenant-a teams: %+v", expB.Teams)
	}

	// 3. ResolveSigningKeys: tenant B cannot resolve tenant A's GPG or SSH signing keys.
	for _, tc := range []struct {
		name string
		req  ResolveSigningKeysRequest
	}{
		{"gpg fingerprint", ResolveSigningKeysRequest{Fingerprint: gpgKeyA.Fingerprint}},
		{"gpg key_id", ResolveSigningKeysRequest{Fingerprint: gpgKeyA.KeyID}},
		{"ssh fingerprint", ResolveSigningKeysRequest{Fingerprint: sshKeyA.Fingerprint}},
		{"email", ResolveSigningKeysRequest{Email: "alice@tenant-a.dev"}},
		{"principal_id", ResolveSigningKeysRequest{PrincipalID: aliceA.ID}},
	} {
		keysB, err := svc.ResolveSigningKeys(ctxB, tc.req)
		if err != nil {
			t.Fatalf("ResolveSigningKeys(tenant-b, %s): %v", tc.name, err)
		}
		if len(keysB.Keys) != 0 {
			t.Fatalf("tenant-b leaked tenant-a signing keys for %s: %+v", tc.name, keysB.Keys)
		}
	}

	// 4. on_behalf_of: tenant B agent cannot reference tenant A's human principal.
	if _, err := svc.ExchangeToken(ctxB, ExchangeTokenRequest{
		PrincipalID: agentB.ID,
		Audience:    "stravin-core",
		Scopes:      []string{"git:write"},
		OnBehalfOf:  aliceA.ID,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ExchangeToken(tenant-b on_behalf_of tenant-a human) err = %v, want ErrNotFound", err)
	}

	// 5. claims_epoch: tenant B cannot read or mutate tenant A's claims_epoch.
	epochA, err := svc.GetClaimsEpoch(ctxA, aliceA.ID)
	if err != nil || epochA < 1 {
		t.Fatalf("GetClaimsEpoch(tenant-a, aliceA) = (%d, %v), want >= 1", epochA, err)
	}
	epochAFromB, err := svc.GetClaimsEpoch(ctxB, aliceA.ID)
	if err != nil || epochAFromB != 0 {
		t.Fatalf("GetClaimsEpoch(tenant-b, aliceA) = (%d, %v), want (0, nil)", epochAFromB, err)
	}
	// Mutating tenant B's role binding for aliceA's ID must not alter tenant A's epoch.
	if _, err := svc.SetRoleBinding(ctxB, aliceA.ID, "beta/repo", RoleRead); err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetRoleBinding(tenant-b, aliceA): %v", err)
	}
	epochAAfter, err := svc.GetClaimsEpoch(ctxA, aliceA.ID)
	if err != nil || epochAAfter != epochA {
		t.Fatalf("tenant-a claims_epoch mutated by tenant-b: got %d, want %d (err=%v)", epochAAfter, epochA, err)
	}
	// Revoking agentB in tenant B must not affect tenant A's claims_epoch.
	if _, err := svc.RevokePrincipal(ctxB, agentB.ID, "rotate", false, nil); err != nil {
		t.Fatalf("RevokePrincipal(tenant-b, agentB): %v", err)
	}
	epochB, err := svc.GetClaimsEpoch(ctxB, agentB.ID)
	if err != nil || epochB != 1 {
		t.Fatalf("GetClaimsEpoch(tenant-b, agentB) = (%d, %v), want (1, nil)", epochB, err)
	}
	epochBFromA, err := svc.GetClaimsEpoch(ctxA, agentB.ID)
	if err != nil || epochBFromA != 0 {
		t.Fatalf("GetClaimsEpoch(tenant-a, agentB) = (%d, %v), want (0, nil)", epochBFromA, err)
	}
}

func TestResolvePrincipalsForOrg_TopLevelNestedAndTenantIsolation(t *testing.T) {
	t.Parallel()

	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")

	store := NewMemoryStore()
	svc, err := NewService(ServiceConfig{Store: store})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	admin, err := svc.CreatePrincipal(ctxA, CreatePrincipalRequest{
		Username:      "orgadmin",
		Email:         "orgadmin@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(admin): %v", err)
	}
	rootAuditor, err := svc.CreatePrincipal(ctxA, CreatePrincipalRequest{
		Username:      "root-auditor",
		Email:         "root-auditor@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(rootAuditor): %v", err)
	}
	engAuditor, err := svc.CreatePrincipal(ctxA, CreatePrincipalRequest{
		Username:      "eng-auditor",
		Email:         "eng-auditor@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(engAuditor): %v", err)
	}
	member, err := svc.CreatePrincipal(ctxA, CreatePrincipalRequest{
		Username:      "member",
		Email:         "member@acme.dev",
		EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(member): %v", err)
	}

	rootOrg, err := svc.CreateOrganization(ctxA, admin.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme): %v", err)
	}
	engOrg, err := svc.CreateOrganization(ctxA, admin.ID, CreateOrganizationRequest{
		ParentID:    rootOrg.ID,
		Slug:        "eng",
		DisplayName: "Engineering",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/eng): %v", err)
	}
	salesOrg, err := svc.CreateOrganization(ctxA, admin.ID, CreateOrganizationRequest{
		ParentID:    rootOrg.ID,
		Slug:        "sales",
		DisplayName: "Sales",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme/sales): %v", err)
	}

	// Non-admin root auditor: read-only org member + audit_view team on acme.
	if err := store.UpsertOrgMembership(ctxA, OrgMembership{
		TenantID: "tenant-a", OrgID: rootOrg.ID, PrincipalID: rootAuditor.ID, Role: RoleRead,
	}); err != nil {
		t.Fatalf("UpsertOrgMembership(rootAuditor): %v", err)
	}
	rootTeam, err := svc.CreateOrgTeam(ctxA, admin.ID, rootOrg.FullPath, CreateOrgTeamRequest{
		Slug: "sec-audit", Name: "Sec Audit",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(root): %v", err)
	}
	if _, err := svc.UpdateOrgTeam(ctxA, admin.ID, rootOrg.FullPath, rootTeam.Slug, UpdateOrgTeamRequest{
		Settings: map[string]any{"audit_view": true},
	}); err != nil {
		t.Fatalf("UpdateOrgTeam(root): %v", err)
	}
	if err := svc.AddOrgTeamMember(ctxA, admin.ID, rootOrg.FullPath, rootTeam.Slug, rootAuditor.Username); err != nil {
		t.Fatalf("AddOrgTeamMember(root): %v", err)
	}

	// Non-admin nested org auditor: read-only org member + audit_view team on acme/eng.
	if err := store.UpsertOrgMembership(ctxA, OrgMembership{
		TenantID: "tenant-a", OrgID: engOrg.ID, PrincipalID: engAuditor.ID, Role: RoleRead,
	}); err != nil {
		t.Fatalf("UpsertOrgMembership(engAuditor): %v", err)
	}
	engTeam, err := svc.CreateOrgTeam(ctxA, admin.ID, engOrg.FullPath, CreateOrgTeamRequest{
		Slug: "eng-audit", Name: "Eng Audit",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(eng): %v", err)
	}
	if _, err := svc.UpdateOrgTeam(ctxA, admin.ID, engOrg.FullPath, engTeam.Slug, UpdateOrgTeamRequest{
		Settings: map[string]any{"audit_view": true},
	}); err != nil {
		t.Fatalf("UpdateOrgTeam(eng): %v", err)
	}
	if err := svc.AddOrgTeamMember(ctxA, admin.ID, engOrg.FullPath, engTeam.Slug, engAuditor.Username); err != nil {
		t.Fatalf("AddOrgTeamMember(eng): %v", err)
	}

	// Regular member: write on acme/eng, no audit_view.
	if err := store.UpsertOrgMembership(ctxA, OrgMembership{
		TenantID: "tenant-a", OrgID: engOrg.ID, PrincipalID: member.ID, Role: RoleWrite,
	}); err != nil {
		t.Fatalf("UpsertOrgMembership(member): %v", err)
	}

	hasScope := func(scopes []string, want string) bool {
		for _, s := range scopes {
			if s == want {
				return true
			}
		}
		return false
	}

	// 1. Top-level org by ID and slug.
	for _, ref := range []string{rootOrg.ID, rootOrg.FullPath} {
		res, err := svc.ResolvePrincipalsForOrg(ctxA, ref, []string{rootAuditor.ID, engAuditor.ID, member.ID})
		if err != nil {
			t.Fatalf("ResolvePrincipalsForOrg(%q): %v", ref, err)
		}
		if len(res.OrgAncestorIDs) != 1 || res.OrgAncestorIDs[0] != rootOrg.ID {
			t.Fatalf("ResolvePrincipalsForOrg(%q) ancestors = %v, want [%s]", ref, res.OrgAncestorIDs, rootOrg.ID)
		}
		if !hasScope(res.Principals[0].AuditViewScopes, rootOrg.ID) {
			t.Fatalf("rootAuditor missing %s in audit_view_scopes for %q: %v", rootOrg.ID, ref, res.Principals[0].AuditViewScopes)
		}
		if len(res.Principals[1].AuditViewScopes) != 0 {
			t.Fatalf("engAuditor must not escalate to parent org %q: %v", ref, res.Principals[1].AuditViewScopes)
		}
		if len(res.Principals[2].AuditViewScopes) != 0 {
			t.Fatalf("member must have no audit_view_scopes on %q: %v", ref, res.Principals[2].AuditViewScopes)
		}
	}

	// 2. Nested org by ID and full_path: both rootAuditor (inherited) and engAuditor (direct) succeed.
	for _, ref := range []string{engOrg.ID, engOrg.FullPath} {
		res, err := svc.ResolvePrincipalsForOrg(ctxA, ref, []string{rootAuditor.ID, engAuditor.ID, member.ID})
		if err != nil {
			t.Fatalf("ResolvePrincipalsForOrg(%q): %v", ref, err)
		}
		if len(res.OrgAncestorIDs) != 2 || res.OrgAncestorIDs[0] != rootOrg.ID || res.OrgAncestorIDs[1] != engOrg.ID {
			t.Fatalf("ResolvePrincipalsForOrg(%q) ancestors = %v, want [%s %s]", ref, res.OrgAncestorIDs, rootOrg.ID, engOrg.ID)
		}
		if !hasScope(res.Principals[0].AuditViewScopes, rootOrg.ID) {
			t.Fatalf("rootAuditor missing ancestor scope %s on %q: %v", rootOrg.ID, ref, res.Principals[0].AuditViewScopes)
		}
		if !hasScope(res.Principals[1].AuditViewScopes, engOrg.ID) {
			t.Fatalf("engAuditor missing direct scope %s on %q: %v", engOrg.ID, ref, res.Principals[1].AuditViewScopes)
		}
		if len(res.Principals[2].AuditViewScopes) != 0 {
			t.Fatalf("member must have no audit_view_scopes on %q: %v", ref, res.Principals[2].AuditViewScopes)
		}
	}

	// 3. Sibling org: engAuditor must NOT see salesOrg.
	salesRes, err := svc.ResolvePrincipalsForOrg(ctxA, salesOrg.FullPath, []string{engAuditor.ID})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForOrg(sales): %v", err)
	}
	if len(salesRes.Principals[0].AuditViewScopes) != 0 {
		t.Fatalf("engAuditor leaked into sibling org sales: %v", salesRes.Principals[0].AuditViewScopes)
	}

	// 4. Cross-tenant isolation: tenant-b cannot resolve tenant-a org or auditor.
	crossRes, err := svc.ResolvePrincipalsForOrg(ctxB, rootOrg.ID, []string{rootAuditor.ID})
	if err != nil {
		t.Fatalf("ResolvePrincipalsForOrg(tenant-b): %v", err)
	}
	if len(crossRes.OrgAncestorIDs) != 0 || len(crossRes.Principals[0].AuditViewScopes) != 0 {
		t.Fatalf("tenant-b leaked tenant-a org state: %+v", crossRes)
	}

	// 5. HTTP contract: POST /v1/auth/principals/resolve-for-org.
	h := NewHTTPHandler(svc, false)
	bodyBytes, _ := json.Marshal(map[string]any{
		"org_id":        engOrg.ID,
		"principal_ids": []string{engAuditor.ID},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/principals/resolve-for-org", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, "tenant-a")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/auth/principals/resolve-for-org status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var wire ResolvePrincipalsForRepoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil {
		t.Fatalf("decode resolve-for-org response: %v", err)
	}
	if len(wire.OrgAncestorIDs) != 2 || len(wire.Principals) != 1 || !hasScope(wire.Principals[0].AuditViewScopes, engOrg.ID) {
		t.Fatalf("unexpected HTTP resolve-for-org response: %+v", wire)
	}
}
