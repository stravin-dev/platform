package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type capturePublisher struct {
	mu   sync.Mutex
	evts []events.Envelope
}

func (p *capturePublisher) Publish(_ context.Context, _ string, env events.Envelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.evts = append(p.evts, env)
	return nil
}

func (p *capturePublisher) countType(eventType string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.evts {
		if e.EventType == eventType {
			n++
		}
	}
	return n
}

func TestNestedOrgs_DepthCapPersonalLeafMoveAndRedirects(t *testing.T) {
	pub := &capturePublisher{}
	svc, err := NewService(ServiceConfig{
		Store:  NewMemoryStore(),
		Hasher: fastHasher(),
		Events: pub,
	})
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

	// 1. Personal org is strictly leaf-only (cannot have child orgs or be moved).
	if _, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:       "child-of-personal",
		ParentPath: "alice",
	}); !errors.Is(err, ErrPersonalOrgProtected) {
		t.Fatalf("create under personal org err = %v, want ErrPersonalOrgProtected", err)
	}
	newSlug := "alice-renamed"
	if _, err := svc.MoveOrganization(ctx, alice.ID, "alice", MoveOrganizationRequest{Slug: &newSlug}); !errors.Is(err, ErrPersonalOrgProtected) {
		t.Fatalf("move personal org err = %v, want ErrPersonalOrgProtected", err)
	}

	// 2. Bounded nesting depth 0..3 allowed, depth 4 rejected.
	d0, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "corp", DisplayName: "Corp"})
	if err != nil || d0.Depth != 0 || d0.FullPath != "corp" {
		t.Fatalf("depth 0 org = (%+v, %v)", d0, err)
	}
	d1, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "eng", ParentID: d0.ID})
	if err != nil || d1.Depth != 1 || d1.FullPath != "corp/eng" || len(d1.AncestorIDs) != 1 || d1.AncestorIDs[0] != d0.ID {
		t.Fatalf("depth 1 org = (%+v, %v)", d1, err)
	}
	d2, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "payments", ParentPath: "corp/eng"})
	if err != nil || d2.Depth != 2 || d2.FullPath != "corp/eng/payments" || len(d2.AncestorIDs) != 2 {
		t.Fatalf("depth 2 org = (%+v, %v)", d2, err)
	}
	d3, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "ledger", ParentPath: "corp/eng/payments"})
	if err != nil || d3.Depth != 3 || d3.FullPath != "corp/eng/payments/ledger" || len(d3.AncestorIDs) != 3 {
		t.Fatalf("depth 3 org = (%+v, %v)", d3, err)
	}
	if _, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "too-deep", ParentPath: "corp/eng/payments/ledger"}); !errors.Is(err, ErrMaxDepthExceeded) {
		t.Fatalf("depth 4 org err = %v, want ErrMaxDepthExceeded", err)
	}

	// 3. Cycle prevention on move (self and descendant).
	if _, err := svc.MoveOrganization(ctx, alice.ID, d1.ID, MoveOrganizationRequest{ParentID: &d1.ID}); !errors.Is(err, ErrOrgCycle) {
		t.Fatalf("self-cycle move err = %v, want ErrOrgCycle", err)
	}
	if _, err := svc.MoveOrganization(ctx, alice.ID, d1.ID, MoveOrganizationRequest{ParentID: &d3.ID}); !errors.Is(err, ErrOrgCycle) {
		t.Fatalf("descendant-cycle move err = %v, want ErrOrgCycle", err)
	}

	// 4. Depth overflow on move: moving d1 (height 2) under a depth-2 sibling would yield depth 5 > 3.
	sibling, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "platform", ParentID: d0.ID})
	if err != nil {
		t.Fatalf("create sibling: %v", err)
	}
	sibChild, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{Slug: "core", ParentID: sibling.ID})
	if err != nil {
		t.Fatalf("create sibChild: %v", err)
	}
	if _, err := svc.MoveOrganization(ctx, alice.ID, d1.ID, MoveOrganizationRequest{ParentID: &sibChild.ID}); !errors.Is(err, ErrMaxDepthExceeded) {
		t.Fatalf("depth-overflow move err = %v, want ErrMaxDepthExceeded", err)
	}

	// 5. Valid move/rename of d2 ("corp/eng/payments" -> "corp/platform/billing") updates descendants + records redirect aliases.
	renamedSlug := "billing"
	moved, err := svc.MoveOrganization(ctx, alice.ID, d2.FullPath, MoveOrganizationRequest{
		ParentID: &sibling.ID,
		Slug:     &renamedSlug,
	})
	if err != nil {
		t.Fatalf("MoveOrganization: %v", err)
	}
	if moved.FullPath != "corp/platform/billing" || moved.Depth != 2 {
		t.Fatalf("moved org = (%+v), want full_path=corp/platform/billing depth=2", moved)
	}
	if pub.countType("auth.org.moved") == 0 {
		t.Fatalf("expected auth.org.moved event to be published")
	}

	// Descendant d3 ("corp/eng/payments/ledger") updated to "corp/platform/billing/ledger".
	resOld, err := svc.ResolveOrganizationPath(ctx, "corp/eng/payments/ledger", alice.ID)
	if err != nil {
		t.Fatalf("ResolveOrganizationPath(old descendant): %v", err)
	}
	if !resOld.Redirect || resOld.CanonicalPath != "corp/platform/billing/ledger" || resOld.Organization.ID != d3.ID {
		t.Fatalf("redirect resolve = %+v, want redirect=true canonical=corp/platform/billing/ledger", resOld)
	}
	resNew, err := svc.ResolveOrganizationPath(ctx, "corp/platform/billing/ledger", alice.ID)
	if err != nil {
		t.Fatalf("ResolveOrganizationPath(canonical): %v", err)
	}
	if resNew.Redirect || resNew.CanonicalPath != "corp/platform/billing/ledger" {
		t.Fatalf("canonical resolve = %+v, want redirect=false", resNew)
	}

	// 6. Cascade delete of "corp/platform" deletes platform, billing, and ledger and emits auth.org.deleted for all.
	if err := svc.DeleteOrganization(ctx, alice.ID, "corp/platform", "corp/platform"); err != nil {
		t.Fatalf("DeleteOrganization(corp/platform): %v", err)
	}
	if _, err := svc.GetOrganization(ctx, "corp/platform/billing/ledger", alice.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected descendant deleted, got err=%v", err)
	}
	if got := pub.countType("auth.org.deleted"); got != 4 {
		// platform + core + billing + ledger = 4
		t.Fatalf("auth.org.deleted count = %d, want 4", got)
	}
}

func TestMonotonicRBAC_TeamOverlaysAndProvenance(t *testing.T) {
	pub := &capturePublisher{}
	svc, err := NewService(ServiceConfig{
		Store:  NewMemoryStore(),
		Hasher: fastHasher(),
		Events: pub,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := tenant.WithTenant(context.Background(), "acme")

	owner, _ := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "owner", Email: "owner@acme.dev", Password: "StrongPassword!1"})
	engAdmin, _ := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "engadmin", Email: "engadmin@acme.dev", Password: "StrongPassword!2"})
	auditor, _ := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "auditor", Email: "auditor@acme.dev", Password: "StrongPassword!3"})
	outsider, _ := svc.CreatePrincipal(ctx, CreatePrincipalRequest{Username: "outsider", Email: "outsider@acme.dev", Password: "StrongPassword!4"})

	// Hierarchy: corp -> corp/eng -> corp/eng/payments, corp/sales, corp/security
	corp, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "corp", DisplayName: "Corp"})
	if err != nil {
		t.Fatalf("create corp: %v", err)
	}
	eng, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "eng", ParentID: corp.ID})
	if err != nil {
		t.Fatalf("create eng: %v", err)
	}
	payments, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "payments", ParentID: eng.ID})
	if err != nil {
		t.Fatalf("create payments: %v", err)
	}
	sales, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{Slug: "sales", ParentID: corp.ID})
	if err != nil {
		t.Fatalf("create sales: %v", err)
	}

	// Give engAdmin admin on corp/eng, and a LOWER direct role ("read") on corp/eng/payments -> monotonic MAX must keep "admin".
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, eng.FullPath, "engadmin", RoleAdmin, MembershipVisibilityPrivate); err != nil {
		t.Fatalf("upsert engAdmin on eng: %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, payments.FullPath, "engadmin", RoleRead, MembershipVisibilityPrivate); err != nil {
		t.Fatalf("upsert engAdmin on payments: %v", err)
	}

	allowed, eff, err := svc.CheckPermission(ctx, engAdmin.ID, "corp/eng/payments/ledger", RoleAdmin)
	if err != nil || !allowed || eff != RoleAdmin {
		t.Fatalf("monotonic inheritance check = (%v, %q, %v), want (true, admin, nil)", allowed, eff, err)
	}
	// engAdmin has NO access to unrelated sibling corp/sales.
	allowed, eff, err = svc.CheckPermission(ctx, engAdmin.ID, "corp/sales/crm", RoleRead)
	if err != nil || allowed || eff != RoleNone {
		t.Fatalf("unrelated sibling check = (%v, %q, %v), want (false, \"\", nil)", allowed, eff, err)
	}

	// Team overlay scoped to corp hierarchy: Infosec Auditors in corp elevates auditor from baseline read
	// to write on repo corp/eng/payments/ledger and org corp/sales (without elevating corp/eng/other).
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, corp.FullPath, "auditor", RoleRead, MembershipVisibilityPrivate); err != nil {
		t.Fatalf("add auditor to corp org: %v", err)
	}
	if _, err := svc.CreateOrgTeam(ctx, owner.ID, corp.FullPath, CreateOrgTeamRequest{
		Slug: "infosec-auditors",
		Name: "Infosec Auditors",
	}); err != nil {
		t.Fatalf("create infosec team: %v", err)
	}
	if err := svc.AddOrgTeamMember(ctx, owner.ID, corp.FullPath, "infosec-auditors", "auditor"); err != nil {
		t.Fatalf("add auditor to team: %v", err)
	}
	repoBinding, err := svc.AddTeamRoleBinding(ctx, owner.ID, corp.FullPath, "infosec-auditors", CreateTeamRoleBindingRequest{
		TargetType: TeamTargetTypeRepo,
		TargetID:   "corp/eng/payments/ledger",
		Role:       RoleWrite,
	})
	if err != nil {
		t.Fatalf("bind team to repo: %v", err)
	}
	if _, err := svc.AddTeamRoleBinding(ctx, owner.ID, corp.FullPath, "infosec-auditors", CreateTeamRoleBindingRequest{
		TargetType: TeamTargetTypeOrg,
		TargetID:   sales.ID,
		Role:       RoleWrite,
	}); err != nil {
		t.Fatalf("bind team to sales org: %v", err)
	}

	// Auditor gets write on corp/eng/payments/ledger and corp/sales/crm, NOT maintainer, and only baseline read on corp/eng/other.
	if ok, role, err := svc.CheckPermission(ctx, auditor.ID, "corp/eng/payments/ledger", RoleWrite); err != nil || !ok || role != RoleWrite {
		t.Fatalf("auditor repo overlay write = (%v, %q, %v), want (true, write, nil)", ok, role, err)
	}
	if ok, role, err := svc.CheckPermission(ctx, auditor.ID, "corp/eng/payments/ledger", RoleMaintainer); err != nil || ok || role != RoleWrite {
		t.Fatalf("auditor repo overlay maintainer = (%v, %q, %v), want (false, write, nil)", ok, role, err)
	}
	if ok, role, err := svc.CheckPermission(ctx, auditor.ID, "corp/sales/crm", RoleWrite); err != nil || !ok || role != RoleWrite {
		t.Fatalf("auditor org overlay write = (%v, %q, %v), want (true, write, nil)", ok, role, err)
	}
	if ok, role, err := svc.CheckPermission(ctx, auditor.ID, "corp/eng/other", RoleWrite); err != nil || ok || role != RoleRead {
		t.Fatalf("auditor unrelated repo write = (%v, %q, %v), want (false, read, nil)", ok, role, err)
	}

	// FilterPrincipals evaluates ancestors + team overlay in a single batched call.
	allowedIDs, deniedIDs, err := svc.FilterPrincipals(ctx, "corp/eng/payments/ledger", "repo:write", []string{owner.ID, engAdmin.ID, auditor.ID, outsider.ID})
	if err != nil {
		t.Fatalf("FilterPrincipals: %v", err)
	}
	if len(allowedIDs) != 3 || len(deniedIDs) != 1 || deniedIDs[0] != outsider.ID {
		t.Fatalf("FilterPrincipals = (allowed=%v, denied=%v), want 3 allowed and [outsider] denied", allowedIDs, deniedIDs)
	}

	// Provenance breakdown for engAdmin (inherited from corp/eng + direct org role on corp/eng/payments) and auditor (via team).
	provEng, err := svc.GetPermissionProvenance(ctx, engAdmin.ID, "corp/eng/payments/ledger")
	if err != nil {
		t.Fatalf("GetPermissionProvenance(engAdmin): %v", err)
	}
	if provEng.EffectiveRole != RoleAdmin || len(provEng.Entries) < 2 {
		t.Fatalf("engAdmin provenance = %+v", provEng)
	}
	hasInherited := false
	for _, e := range provEng.Entries {
		if e.Label == "Inherited from corp/eng" && e.Role == RoleAdmin {
			hasInherited = true
		}
	}
	if !hasInherited {
		t.Fatalf("expected 'Inherited from corp/eng' in provenance entries: %+v", provEng.Entries)
	}

	provAud, err := svc.GetPermissionProvenance(ctx, auditor.ID, "corp/eng/payments/ledger")
	if err != nil {
		t.Fatalf("GetPermissionProvenance(auditor): %v", err)
	}
	if provAud.EffectiveRole != RoleWrite || len(provAud.Entries) < 1 || provAud.Entries[0].Label != "Via team Infosec Auditors" {
		t.Fatalf("auditor provenance = %+v", provAud)
	}

	// Delete team binding revokes elevated write access immediately and emits auth.principal.role_changed.
	beforeEvents := pub.countType("auth.principal.role_changed")
	if err := svc.DeleteTeamRoleBinding(ctx, owner.ID, corp.FullPath, "infosec-auditors", repoBinding.ID); err != nil {
		t.Fatalf("DeleteTeamRoleBinding: %v", err)
	}
	if pub.countType("auth.principal.role_changed") <= beforeEvents {
		t.Fatalf("expected auth.principal.role_changed on DeleteTeamRoleBinding")
	}
	if ok, role, err := svc.CheckPermission(ctx, auditor.ID, "corp/eng/payments/ledger", RoleWrite); err != nil || ok || role != RoleRead {
		t.Fatalf("auditor after binding delete = (%v, %q, %v), want (false, read, nil)", ok, role, err)
	}
}

func TestNestedOrgs_HTTPEndpointsAndTraversalRejection(t *testing.T) {
	svc, err := NewService(ServiceConfig{Store: NewMemoryStore(), Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHTTPHandler(svc, false)
	ctx := tenant.WithTenant(context.Background(), "acme")

	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@acme.dev",
		Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	login, err := svc.LoginWithPassword(ctx, "alice", "StrongPassword!123", 0)
	if err != nil {
		t.Fatalf("LoginWithPassword: %v", err)
	}

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode body: %v", err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set(tenant.HeaderName, "acme")
		req.Header.Set("Authorization", "Bearer "+login.SessionSecret)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Create root + sub-org over HTTP.
	rec := doReq(http.MethodPost, "/v1/orgs", map[string]any{"slug": "acme-root", "display_name": "Acme Root"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/orgs root status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/v1/orgs", map[string]any{"slug": "sub", "parent_path": "acme-root"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/orgs sub status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Resolve canonical path over HTTP.
	rec = doReq(http.MethodGet, "/v1/orgs/resolve?path=acme-root/sub", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/orgs/resolve status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resolveResp OrgResolveResult
	if err := json.Unmarshal(rec.Body.Bytes(), &resolveResp); err != nil {
		t.Fatalf("decode resolve: %v", err)
	}
	if resolveResp.Redirect || resolveResp.CanonicalPath != "acme-root/sub" {
		t.Fatalf("resolveResp = %+v", resolveResp)
	}

	// Provenance endpoint over HTTP.
	rec = doReq(http.MethodGet, "/v1/rbac/provenance?principal_id="+alice.ID+"&target=acme-root/sub/repo1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/rbac/provenance status=%d body=%s", rec.Code, rec.Body.String())
	}
	var prov PermissionProvenance
	if err := json.Unmarshal(rec.Body.Bytes(), &prov); err != nil {
		t.Fatalf("decode provenance: %v", err)
	}
	if prov.EffectiveRole != RoleOwner || len(prov.Entries) == 0 {
		t.Fatalf("provenance = %+v", prov)
	}

	// Path traversal rejection on NormalizeOrgPath.
	for _, bad := range []string{"../etc", "acme/../other", "acme//sub", "acme/-/settings", "acme\\sub", "acme/\x00sub"} {
		if _, err := NormalizeOrgPath(bad); err == nil {
			t.Errorf("NormalizeOrgPath(%q) succeeded, want error", bad)
		}
	}
	if got, err := NormalizeOrgPath("  Acme/Eng/Payments  "); err != nil || !strings.EqualFold(got, "acme/eng/payments") {
		t.Fatalf("NormalizeOrgPath(valid) = (%q, %v)", got, err)
	}
}

func TestUpdateNestedOrganizationSettingsAndRBAC(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{Store: NewMemoryStore(), Hasher: fastHasher()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHTTPHandler(svc, false)

	owner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "owner", Email: "owner@acme.dev", Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	parentCoOwner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "coowner", Email: "coowner@acme.dev", Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatalf("create coowner: %v", err)
	}
	if _, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "outsider", Email: "outsider@acme.dev", Password: "StrongPassword!123",
	}); err != nil {
		t.Fatalf("create outsider: %v", err)
	}

	ownerLogin, err := svc.LoginWithPassword(ctx, "owner", "StrongPassword!123", 0)
	if err != nil {
		t.Fatalf("login owner: %v", err)
	}
	coOwnerLogin, err := svc.LoginWithPassword(ctx, "coowner", "StrongPassword!123", 0)
	if err != nil {
		t.Fatalf("login coowner: %v", err)
	}
	outsiderLogin, err := svc.LoginWithPassword(ctx, "outsider", "StrongPassword!123", 0)
	if err != nil {
		t.Fatalf("login outsider: %v", err)
	}

	// Create depth 1..4 hierarchy: parent -> parent/world -> parent/world/team -> parent/world/team/leaf.
	parentOrg, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{
		Slug:        "parent",
		DisplayName: "Parent",
	})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	// Grant coowner Owner role on parent only (no direct membership on child sub-orgs).
	if _, err := svc.UpsertOrgMembership(ctx, owner.ID, parentOrg.FullPath, parentCoOwner.Username, RoleOwner, MembershipVisibilityPrivate); err != nil {
		t.Fatalf("add coowner to parent: %v", err)
	}

	worldOrg, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{
		Slug:        "world",
		DisplayName: "World",
		ParentPath:  "parent",
	})
	if err != nil {
		t.Fatalf("create parent/world: %v", err)
	}
	teamOrg, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{
		Slug:        "team",
		DisplayName: "Team",
		ParentPath:  worldOrg.FullPath,
	})
	if err != nil {
		t.Fatalf("create parent/world/team: %v", err)
	}
	leafOrg, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{
		Slug:        "leaf",
		DisplayName: "Leaf",
		ParentPath:  teamOrg.FullPath,
	})
	if err != nil {
		t.Fatalf("create parent/world/team/leaf: %v", err)
	}

	doPatch := func(token, rawPath string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
		req := httptest.NewRequest(http.MethodPatch, rawPath, &buf)
		req.Header.Set(tenant.HeaderName, "acme")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Direct owner updates depth-2 sub-org (parent/world) over HTTP with %2F encoding.
	rec := doPatch(ownerLogin.SessionSecret, "/v1/orgs/parent%2Fworld", map[string]any{
		"display_name":    "World Updated",
		"description":     "something to describe what this org is for",
		"location":        "Seattle",
		"verified_domain": "stravin.dev",
		"website_url":     "https://stravin.dev",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /v1/orgs/parent%%2Fworld status=%d body=%s", rec.Code, rec.Body.String())
	}
	var updated OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated org: %v", err)
	}
	if updated.ID != worldOrg.ID || updated.FullPath != "parent/world" {
		t.Fatalf("updated org identity = (id=%q path=%q), want (id=%q path=%q)", updated.ID, updated.FullPath, worldOrg.ID, "parent/world")
	}
	if updated.Description != "something to describe what this org is for" || updated.DisplayName != "World Updated" || updated.Location != "Seattle" || updated.VerifiedDomain != "stravin.dev" || updated.WebsiteURL != "https://stravin.dev" {
		t.Fatalf("updated fields mismatch: %+v", updated)
	}

	// 2. Inherited parent org owner updates depth-4 sub-org (parent/world/team/leaf).
	rec = doPatch(coOwnerLogin.SessionSecret, "/v1/orgs/parent%2Fworld%2Fteam%2Fleaf", map[string]any{
		"description": "deep sub-org updated by inherited parent owner",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH depth-4 by inherited parent owner status=%d body=%s", rec.Code, rec.Body.String())
	}
	var updatedLeaf OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &updatedLeaf); err != nil {
		t.Fatalf("decode updated leaf: %v", err)
	}
	if updatedLeaf.ID != leafOrg.ID || updatedLeaf.FullPath != "parent/world/team/leaf" || updatedLeaf.Description != "deep sub-org updated by inherited parent owner" {
		t.Fatalf("updatedLeaf = %+v", updatedLeaf)
	}

	// 3. Even when a separate root org with the same leaf slug ("world") exists,
	//    updating "parent/world" must update and return "parent/world" (never root "world").
	rootWorld, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{
		Slug:        "world",
		DisplayName: "Root World",
		Description: "root description",
	})
	if err != nil {
		t.Fatalf("create root world: %v", err)
	}
	subDesc := "sub-org world description"
	subView, err := svc.UpdateOrganization(ctx, "parent/world", owner.ID, UpdateOrganizationRequest{
		Description: &subDesc,
	})
	if err != nil {
		t.Fatalf("UpdateOrganization(parent/world) with colliding root slug: %v", err)
	}
	if subView.ID != worldOrg.ID || subView.FullPath != "parent/world" || subView.Description != subDesc {
		t.Fatalf("subView = %+v, want ID=%q full_path=parent/world", subView, worldOrg.ID)
	}
	rootWorldAfter, err := svc.GetOrganization(ctx, rootWorld.FullPath, owner.ID)
	if err != nil {
		t.Fatalf("GetOrganization(world): %v", err)
	}
	if rootWorldAfter.Description != "root description" {
		t.Fatalf("root world description mutated: got %q", rootWorldAfter.Description)
	}

	// 4. Fail-closed RBAC: unauthenticated -> 401, outsider -> 403.
	if rec := doPatch("", "/v1/orgs/parent%2Fworld", map[string]any{"description": "anon"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous PATCH sub-org status=%d body=%s, want 401", rec.Code, rec.Body.String())
	}
	if rec := doPatch(outsiderLogin.SessionSecret, "/v1/orgs/parent%2Fworld", map[string]any{"description": "pwn"}); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider PATCH sub-org status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
}
