package auth

import (
	"context"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestCheckPermission_OrgAndPersonalOrgInheritance(t *testing.T) {
	svc, err := NewService(ServiceConfig{Store: NewMemoryStore(), Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := tenant.WithTenant(context.Background(), "acme")

	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@acme.dev",
		Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(alice): %v", err)
	}
	bob, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "bob",
		Email:    "bob@acme.dev",
		Password: "StrongPassword!456",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(bob): %v", err)
	}
	charlie, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "charlie",
		Email:    "charlie@acme.dev",
		Password: "StrongPassword!789",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(charlie): %v", err)
	}

	// Create organization "happy" with Alice as owner.
	if _, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "happy",
		DisplayName: "Happy Org",
	}); err != nil {
		t.Fatalf("CreateOrganization(happy): %v", err)
	}

	// Add Charlie to "happy" with read role.
	if _, err := svc.UpsertOrgMembership(ctx, alice.ID, "happy", "charlie", RoleRead, MembershipVisibilityPrivate); err != nil {
		t.Fatalf("UpsertOrgMembership(charlie): %v", err)
	}

	// 1. Org owner (Alice) can read/admin private repos in "happy" without explicit role_bindings.
	allowed, role, err := svc.CheckPermission(ctx, alice.ID, "happy/testing", RoleRead)
	if err != nil || !allowed || role != RoleOwner {
		t.Fatalf("org owner read check = (%v, %q, %v), want (true, owner, nil)", allowed, role, err)
	}
	allowed, role, err = svc.CheckPermission(ctx, alice.ID, "Happy/Testing", RoleAdmin)
	if err != nil || !allowed || role != RoleOwner {
		t.Fatalf("org owner mixed-case admin check = (%v, %q, %v), want (true, owner, nil)", allowed, role, err)
	}

	// 2. Org read member (Charlie) satisfies RoleRead, NOT RoleAdmin.
	allowed, role, err = svc.CheckPermission(ctx, charlie.ID, "happy/testing", RoleRead)
	if err != nil || !allowed || role != RoleRead {
		t.Fatalf("org read member read check = (%v, %q, %v), want (true, read, nil)", allowed, role, err)
	}
	allowed, role, err = svc.CheckPermission(ctx, charlie.ID, "happy/testing", RoleAdmin)
	if err != nil || allowed || role != RoleRead {
		t.Fatalf("org read member admin check = (%v, %q, %v), want (false, read, nil)", allowed, role, err)
	}

	// 3. Explicit repo role_binding higher than org role takes precedence.
	if _, err := svc.SetRoleBinding(ctx, charlie.ID, "happy/testing", RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding(charlie): %v", err)
	}
	allowed, role, err = svc.CheckPermission(ctx, charlie.ID, "happy/testing", RoleAdmin)
	if err != nil || !allowed || role != RoleAdmin {
		t.Fatalf("elevated repo binding check = (%v, %q, %v), want (true, admin, nil)", allowed, role, err)
	}

	// 4. Personal-org owner (Alice) can read her own private personal repo.
	allowed, role, err = svc.CheckPermission(ctx, alice.ID, "alice/secret", RoleRead)
	if err != nil || !allowed || role != RoleOwner {
		t.Fatalf("personal org owner check = (%v, %q, %v), want (true, owner, nil)", allowed, role, err)
	}

	// 5. Non-member (Bob) is denied on both org and Alice's personal private repo.
	allowed, role, err = svc.CheckPermission(ctx, bob.ID, "happy/testing", RoleRead)
	if err != nil || allowed || role != RoleNone {
		t.Fatalf("non-member org repo check = (%v, %q, %v), want (false, \"\", nil)", allowed, role, err)
	}
	allowed, role, err = svc.CheckPermission(ctx, bob.ID, "alice/secret", RoleRead)
	if err != nil || allowed || role != RoleNone {
		t.Fatalf("non-member personal repo check = (%v, %q, %v), want (false, \"\", nil)", allowed, role, err)
	}

	// 6. Cross-tenant isolation: tenant "other" cannot inherit tenant "acme" org membership.
	otherCtx := tenant.WithTenant(context.Background(), "other")
	allowed, role, err = svc.CheckPermission(otherCtx, alice.ID, "happy/testing", RoleRead)
	if err != nil || allowed || role != RoleNone {
		t.Fatalf("cross-tenant check = (%v, %q, %v), want (false, \"\", nil)", allowed, role, err)
	}

	// 7. Deactivated principal is denied even if org owner.
	if _, err := svc.RevokePrincipal(ctx, alice.ID, "suspended", true, nil); err != nil {
		t.Fatalf("RevokePrincipal(alice): %v", err)
	}
	allowed, role, err = svc.CheckPermission(ctx, alice.ID, "happy/testing", RoleRead)
	if err != nil || allowed || role != RoleNone {
		t.Fatalf("inactive org owner check = (%v, %q, %v), want (false, \"\", nil)", allowed, role, err)
	}
}
