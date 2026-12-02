package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestListAssignableForRepo_FiltersWriteEligibleUsersAndTeams(t *testing.T) {
	store := NewMemoryStore()
	svc, err := NewService(ServiceConfig{
		Store:  store,
		Hasher: fastHasher(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := tenant.WithTenant(context.Background(), "acme")

	createUser := func(username, displayName string) Principal {
		t.Helper()
		p, createErr := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
			Username: username,
			Email:    username + "@acme.dev",
			Password: "StrongPassword!123",
		})
		if createErr != nil {
			t.Fatalf("CreatePrincipal(%s): %v", username, createErr)
		}
		if displayName != "" {
			if _, profErr := svc.UpdateUserProfile(ctx, username, p.ID, UpdateUserProfileRequest{
				DisplayName: &displayName,
			}); profErr != nil {
				t.Fatalf("UpdateUserProfile(%s): %v", username, profErr)
			}
		}
		return p
	}

	parentOwner := createUser("parent-owner", "Parent Owner")
	repoWriter := createUser("repo-writer", "Repo Writer")
	teamWriter := createUser("team-writer", "Team Writer")
	readOnlyUser := createUser("readonly-user", "Read Only")
	orgReader := createUser("org-reader", "Org Reader")
	noAccessUser := createUser("outsider", "Outsider")
	inactiveWriter := createUser("inactive-writer", "Inactive Writer")

	// Parent org acme-corp -> child org eng
	parentOrg, err := svc.CreateOrganization(ctx, parentOwner.ID, CreateOrganizationRequest{
		Slug:        "acme-corp",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme-corp): %v", err)
	}
	childOrg, err := svc.CreateOrganization(ctx, parentOwner.ID, CreateOrganizationRequest{
		Slug:        "eng",
		ParentID:    parentOrg.ID,
		DisplayName: "Engineering",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(eng): %v", err)
	}

	repoID := "acme-corp/eng/api"

	// Direct repo bindings
	if _, err := svc.SetRoleBinding(ctx, repoWriter.ID, repoID, RoleWrite); err != nil {
		t.Fatalf("SetRoleBinding(repoWriter): %v", err)
	}
	if _, err := svc.SetRoleBinding(ctx, readOnlyUser.ID, repoID, RoleRead); err != nil {
		t.Fatalf("SetRoleBinding(readOnlyUser): %v", err)
	}
	if _, err := svc.SetRoleBinding(ctx, inactiveWriter.ID, repoID, RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding(inactiveWriter): %v", err)
	}
	if _, err := store.IncrementRevEpoch(ctx, "acme", inactiveWriter.ID, true); err != nil {
		t.Fatalf("deactivate inactiveWriter: %v", err)
	}

	// Org read-only membership
	if _, err := svc.UpsertOrgMembership(ctx, parentOwner.ID, childOrg.FullPath, orgReader.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(orgReader): %v", err)
	}

	// Teams: write team (on repo), maintainer team (on parent org), read-only team (on repo), unrelated team
	writeTeam, err := svc.CreateOrgTeam(ctx, parentOwner.ID, childOrg.FullPath, CreateOrgTeamRequest{
		Slug:        "backend",
		Name:        "Backend",
		Description: "Backend engineers",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(backend): %v", err)
	}
	if _, err := svc.AddTeamRoleBinding(ctx, parentOwner.ID, childOrg.FullPath, writeTeam.Slug, CreateTeamRoleBindingRequest{
		TargetType: TeamTargetTypeRepo,
		TargetID:   repoID,
		Role:       RoleWrite,
	}); err != nil {
		t.Fatalf("AddTeamRoleBinding(backend): %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, parentOwner.ID, childOrg.FullPath, teamWriter.Username, RoleRead, MembershipVisibilityPublic); err != nil {
		t.Fatalf("UpsertOrgMembership(teamWriter): %v", err)
	}
	if err := svc.AddOrgTeamMember(ctx, parentOwner.ID, childOrg.FullPath, writeTeam.Slug, teamWriter.Username); err != nil {
		t.Fatalf("AddOrgTeamMember(teamWriter): %v", err)
	}

	maintTeam, err := svc.CreateOrgTeam(ctx, parentOwner.ID, parentOrg.FullPath, CreateOrgTeamRequest{
		Slug:        "platform-maintainers",
		Name:        "Platform Maintainers",
		Description: "Org-level maintainers",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(platform-maintainers): %v", err)
	}
	if _, err := svc.AddTeamRoleBinding(ctx, parentOwner.ID, parentOrg.FullPath, maintTeam.Slug, CreateTeamRoleBindingRequest{
		TargetType: TeamTargetTypeOrg,
		TargetID:   parentOrg.FullPath,
		Role:       RoleMaintainer,
	}); err != nil {
		t.Fatalf("AddTeamRoleBinding(platform-maintainers): %v", err)
	}

	readTeam, err := svc.CreateOrgTeam(ctx, parentOwner.ID, childOrg.FullPath, CreateOrgTeamRequest{
		Slug: "observers",
		Name: "Observers",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam(observers): %v", err)
	}
	if _, err := svc.AddTeamRoleBinding(ctx, parentOwner.ID, childOrg.FullPath, readTeam.Slug, CreateTeamRoleBindingRequest{
		TargetType: TeamTargetTypeRepo,
		TargetID:   repoID,
		Role:       RoleRead,
	}); err != nil {
		t.Fatalf("AddTeamRoleBinding(observers): %v", err)
	}

	// Test HTTP endpoint GET /v1/auth/rbac/assignable
	handler := NewHTTPHandler(svc, false)
	req := httptest.NewRequest(http.MethodGet, "/v1/auth/rbac/assignable?repo_id="+repoID, nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var res AssignableResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	userByUsername := make(map[string]AssignableUser, len(res.Users))
	for _, u := range res.Users {
		userByUsername[u.Username] = u
	}

	// Write-eligible users MUST be present
	for _, want := range []string{"parent-owner", "repo-writer", "team-writer"} {
		if _, ok := userByUsername[want]; !ok {
			t.Errorf("expected write-eligible user %q in assignable list, got %+v", want, res.Users)
		}
	}
	if userByUsername["repo-writer"].DisplayName != "Repo Writer" {
		t.Errorf("expected display_name 'Repo Writer', got %q", userByUsername["repo-writer"].DisplayName)
	}

	// Read-only, outsider, and inactive users MUST be excluded
	for _, forbidden := range []string{readOnlyUser.Username, orgReader.Username, noAccessUser.Username, inactiveWriter.Username} {
		if _, ok := userByUsername[forbidden]; ok {
			t.Errorf("expected non-write/inactive user %q to be excluded, got %+v", forbidden, userByUsername[forbidden])
		}
	}

	teamBySlug := make(map[string]AssignableTeam, len(res.Teams))
	for _, tm := range res.Teams {
		teamBySlug[tm.Slug] = tm
	}
	if _, ok := teamBySlug["backend"]; !ok {
		t.Errorf("expected write team 'backend' in assignable teams, got %+v", res.Teams)
	}
	if _, ok := teamBySlug["platform-maintainers"]; !ok {
		t.Errorf("expected inherited maintainer team 'platform-maintainers' in assignable teams, got %+v", res.Teams)
	}
	if _, ok := teamBySlug["observers"]; ok {
		t.Errorf("expected read-only team 'observers' to be excluded, got %+v", res.Teams)
	}

	// Missing repo_id returns 400
	badReq := httptest.NewRequest(http.MethodGet, "/v1/auth/rbac/assignable", nil)
	badReq.Header.Set(tenant.HeaderName, "acme")
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing repo_id, got %d", badRec.Code)
	}
}
