package auth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"stravin.dev/platform/pkg/tenant"
)

func doAuthJSONReq(
	t *testing.T,
	handler http.Handler,
	method, path, tenantID, bearer string,
	body any,
) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if tenantID != "" {
		req.Header.Set(tenant.HeaderName, tenantID)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func newProfileTestHarness(t *testing.T, now time.Time) (*Service, http.Handler) {
	t.Helper()
	jwksMgr, err := NewJWKSManager(DefaultIssuer, 3, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ServiceConfig{
		Store:       NewMemoryStore(),
		Hasher:      fastHasher(),
		JWKS:        jwksMgr,
		Revocations: NewMemoryRevocationStore(func() time.Time { return now }),
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, NewHTTPHandler(svc, true)
}

func createUserAndSession(t *testing.T, svc *Service, tenantID, username string) (Principal, string) {
	t.Helper()
	ctx := tenant.WithTenant(context.Background(), tenantID)
	p, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      username,
		Email:         username + "@" + tenantID + ".dev",
		EmailVerified: true,
		Password:      "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal(%s): %v", username, err)
	}
	login, err := svc.LoginWithPassword(ctx, username, "correct-horse-battery-staple", time.Hour)
	if err != nil {
		t.Fatalf("LoginWithPassword(%s): %v", username, err)
	}
	return p, login.SessionSecret
}

func generateTestSSHPublicKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

func TestUserProfile_CRUDValidationSigningAndFollows(t *testing.T) {
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	svc, handler := newProfileTestHarness(t, now)

	alice, aliceTok := createUserAndSession(t, svc, "acme", "alice")
	_, bobTok := createUserAndSession(t, svc, "acme", "bob")

	// Missing tenant header rejected on /v1/users/*
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/users/alice", "", "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without tenant header, got %d", rec.Code)
	}

	// Default profile readable anonymously before any PATCH
	rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/users/alice", "acme", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET default profile = %d: %s", rec.Code, rec.Body.String())
	}
	var prof UserProfileView
	if err := json.Unmarshal(rec.Body.Bytes(), &prof); err != nil {
		t.Fatal(err)
	}
	if prof.Username != "alice" || prof.DisplayName != "alice" || prof.CommitSigningActive {
		t.Fatalf("unexpected default profile: %+v", prof)
	}

	// Register SSH signing key -> ssh_signing_verified becomes true
	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := svc.RegisterSSHKey(ctx, alice.ID, "laptop", generateTestSSHPublicKey(t), true); err != nil {
		t.Fatalf("RegisterSSHKey: %v", err)
	}

	// Anonymous PATCH -> 401; Bob PATCH Alice -> 403
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/users/alice", "acme", "", map[string]any{"bio": "nope"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous PATCH, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/users/alice", "acme", bobTok, map[string]any{"bio": "hijack"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-user PATCH, got %d", rec.Code)
	}

	// Input validation: non-HTTPS URLs, bio > 500 runes, pinned repos > 6
	invalidPayloads := []struct {
		name string
		body map[string]any
	}{
		{"http website", map[string]any{"website_url": "http://example.com"}},
		{"javascript website", map[string]any{"website_url": "javascript:alert(1)"}},
		{"data avatar", map[string]any{"avatar_url": "data:image/png;base64,AAAA"}},
		{"bio 501 runes", map[string]any{"bio": strings.Repeat("é", 501)}},
		{"7 pinned repos", map[string]any{"pinned_repo_ids": []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7"}}},
		{"empty pinned repo", map[string]any{"pinned_repo_ids": []string{"r1", " "}}},
	}
	for _, tc := range invalidPayloads {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/users/alice", "acme", aliceTok, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Valid PATCH with 500-rune bio, https URLs, and deduplicated pinned repos
	validBio := strings.Repeat("é", 500)
	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/users/alice", "acme", aliceTok, map[string]any{
		"display_name":    "Alice Lovelace",
		"bio":             validBio,
		"company":         "@stravin-dev",
		"location":        "Seattle, WA",
		"website_url":     "https://alice.dev",
		"avatar_url":      "https://cdn.alice.dev/avatar.png",
		"pinned_repo_ids": []string{"stravin/core", "stravin/platform", "stravin/core"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prof); err != nil {
		t.Fatal(err)
	}
	if prof.DisplayName != "Alice Lovelace" || prof.Bio != validBio || len(prof.PinnedRepoIDs) != 2 {
		t.Fatalf("unexpected updated profile: %+v", prof)
	}
	if !prof.SSHSigningVerified || !prof.CommitSigningActive {
		t.Fatalf("expected SSH signing verified, got %+v", prof)
	}

	// Follow / Unfollow
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/users/alice/follow", "acme", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous follow, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/users/alice/follow", "acme", aliceTok, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 self-follow, got %d", rec.Code)
	}
	rec = doAuthJSONReq(t, handler, http.MethodPost, "/v1/users/alice/follow", "acme", bobTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("follow = %d: %s", rec.Code, rec.Body.String())
	}
	// Idempotent second follow
	rec = doAuthJSONReq(t, handler, http.MethodPost, "/v1/users/alice/follow", "acme", bobTok, nil)
	var flw FollowResult
	if err := json.Unmarshal(rec.Body.Bytes(), &flw); err != nil {
		t.Fatal(err)
	}
	if !flw.Following || flw.FollowerCount != 1 {
		t.Fatalf("unexpected follow result: %+v", flw)
	}

	// Bob viewing Alice sees follower_count=1 and is_following=true
	rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/users/alice", "acme", bobTok, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &prof); err != nil {
		t.Fatal(err)
	}
	if prof.FollowerCount != 1 || !prof.IsFollowing {
		t.Fatalf("expected follower_count=1 is_following=true, got %+v", prof)
	}

	// Unfollow
	rec = doAuthJSONReq(t, handler, http.MethodDelete, "/v1/users/alice/follow", "acme", bobTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("unfollow = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &flw); err != nil {
		t.Fatal(err)
	}
	if flw.Following || flw.FollowerCount != 0 {
		t.Fatalf("unexpected unfollow result: %+v", flw)
	}
}

func TestOrganizations_CRUDAndRBACVisibilityIsolation(t *testing.T) {
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	svc, handler := newProfileTestHarness(t, now)

	_, ownerTok := createUserAndSession(t, svc, "acme", "owner")
	_, adminTok := createUserAndSession(t, svc, "acme", "admin")
	_, memberTok := createUserAndSession(t, svc, "acme", "member")
	_, outsiderTok := createUserAndSession(t, svc, "acme", "outsider")

	// Create org as owner
	rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", ownerTok, map[string]any{
		"slug":            "stravin-dev",
		"display_name":    "Stravin",
		"description":     "High-throughput Git forge.",
		"verified_domain": "stravin.dev",
		"domain_verified": true,
		"website_url":     "https://stravin.dev",
		"pinned_repo_ids": []string{"stravin-dev/core", "stravin-dev/platform"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org = %d: %s", rec.Code, rec.Body.String())
	}

	// Add admin (private membership) and regular member (private membership)
	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/orgs/stravin-dev/members/admin", "acme", ownerTok, map[string]any{
		"role": "admin", "visibility": "private",
	}); rec.Code != http.StatusOK {
		t.Fatalf("add admin = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/orgs/stravin-dev/members/member", "acme", ownerTok, map[string]any{
		"role": "write", "visibility": "private",
	}); rec.Code != http.StatusOK {
		t.Fatalf("add member = %d: %s", rec.Code, rec.Body.String())
	}

	// Create team & add member
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/stravin-dev/teams", "acme", adminTok, map[string]any{
		"slug": "core-eng", "name": "Core Engineering", "description": "Core Git engine team",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("create team = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/orgs/stravin-dev/teams/core-eng/members/member", "acme", adminTok, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("add team member = %d: %s", rec.Code, rec.Body.String())
	}

	// PATCH org RBAC: anonymous -> 401, outsider -> 403, regular member -> 403, admin -> 200
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/stravin-dev", "acme", "", map[string]any{"description": "x"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous org PATCH, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/stravin-dev", "acme", outsiderTok, map[string]any{"description": "x"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 outsider org PATCH, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/stravin-dev", "acme", memberTok, map[string]any{"description": "x"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 member org PATCH, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/stravin-dev", "acme", adminTok, map[string]any{
		"location": "San Francisco, CA",
	}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 admin org PATCH, got %d: %s", rec.Code, rec.Body.String())
	}

	// GET /v1/orgs/{org}: outsider sees only public member count (1) and team_count (0)
	var orgView OrganizationView
	rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev", "acme", outsiderTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET org outsider = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &orgView); err != nil {
		t.Fatal(err)
	}
	if orgView.MemberCount != 1 || orgView.TeamCount != 0 || orgView.DomainVerified {
		t.Fatalf("outsider org view leaked private counts or self-asserted domain_verified: %+v", orgView)
	}

	// Org member sees full member_count (3) and team_count (1)
	rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev", "acme", memberTok, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &orgView); err != nil {
		t.Fatal(err)
	}
	if orgView.MemberCount != 3 || orgView.TeamCount != 1 {
		t.Fatalf("member org view mismatch: %+v", orgView)
	}

	// GET /v1/orgs/{org}/members: outsider sees only public member ("owner") with no role
	var membersResp struct {
		Members []OrgMemberView `json:"members"`
	}
	rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev/members", "acme", outsiderTok, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &membersResp); err != nil {
		t.Fatal(err)
	}
	if len(membersResp.Members) != 1 || membersResp.Members[0].Username != "owner" || membersResp.Members[0].Role != "" {
		t.Fatalf("outsider members list leaked private member or role: %+v", membersResp.Members)
	}

	// Org member sees all 3 members with their roles
	rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev/members", "acme", memberTok, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &membersResp); err != nil {
		t.Fatal(err)
	}
	if len(membersResp.Members) != 3 {
		t.Fatalf("expected 3 members for org member, got %d", len(membersResp.Members))
	}
	for _, m := range membersResp.Members {
		if m.Role == "" {
			t.Fatalf("expected role populated for org member view, got %+v", m)
		}
	}

	// Private org membership on GET /v1/users/member & /v1/users/member/orgs:
	// Anonymous & outsider MUST NOT see stravin-dev; self & co-member MUST see it!
	for _, tok := range []string{"", outsiderTok} {
		rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/users/member", "acme", tok, nil)
		var p UserProfileView
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Organizations) != 0 {
			t.Fatalf("private org membership leaked to external caller: %+v", p.Organizations)
		}
	}
	for _, tok := range []string{memberTok, ownerTok} {
		rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/users/member/orgs", "acme", tok, nil)
		var orgsResp struct {
			Organizations []UserOrgSummary `json:"organizations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &orgsResp); err != nil {
			t.Fatal(err)
		}
		if len(orgsResp.Organizations) != 1 || orgsResp.Organizations[0].Slug != "stravin-dev" {
			t.Fatalf("expected private org visible to self/co-member, got %+v", orgsResp.Organizations)
		}
	}

	// GET /v1/orgs/{org}/teams: anonymous -> 401, outsider -> 403, member -> 200
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev/teams", "acme", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous teams, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev/teams", "acme", outsiderTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 outsider teams, got %d", rec.Code)
	}
	rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev/teams", "acme", memberTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 member teams, got %d: %s", rec.Code, rec.Body.String())
	}
	var teamsResp struct {
		Teams []OrgTeamView `json:"teams"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &teamsResp); err != nil {
		t.Fatal(err)
	}
	if len(teamsResp.Teams) != 1 || teamsResp.Teams[0].Slug != "core-eng" || teamsResp.Teams[0].MemberCount != 1 {
		t.Fatalf("unexpected teams response: %+v", teamsResp.Teams)
	}

	// Cross-tenant isolation: tenant "beta" cannot see acme's org or users
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/stravin-dev", "beta", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant org, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/users/owner", "beta", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant user, got %d", rec.Code)
	}
}

func TestUserContributions_StrictRBACAnd52WeekWindow(t *testing.T) {
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	svc, handler := newProfileTestHarness(t, now)
	ctx := tenant.WithTenant(context.Background(), "acme")

	alice, aliceTok := createUserAndSession(t, svc, "acme", "alice")
	bob, bobTok := createUserAndSession(t, svc, "acme", "bob")
	_, charlieTok := createUserAndSession(t, svc, "acme", "charlie")

	// Grant Bob read access ONLY to private-repo-a (NOT private-repo-b)
	if _, err := svc.SetRoleBinding(ctx, bob.ID, "acme/private-repo-a", RoleRead); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	dayToday := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	dayOld := dayToday.AddDate(0, 0, -400) // outside 52-week window

	records := []RecordContributionRequest{
		{PrincipalID: alice.ID, Day: dayToday, RepoID: "acme/public-repo", Visibility: ContributionVisibilityPublic, CommitCount: 3, PRCount: 1},
		{PrincipalID: alice.ID, Day: dayToday, RepoID: "acme/private-repo-a", Visibility: ContributionVisibilityPrivate, CommitCount: 5, ReviewCount: 2},
		{PrincipalID: alice.ID, Day: dayToday, RepoID: "acme/private-repo-b", Visibility: ContributionVisibilityPrivate, CommitCount: 10, MergeCount: 1},
		{PrincipalID: alice.ID, Day: dayOld, RepoID: "acme/public-repo", Visibility: ContributionVisibilityPublic, CommitCount: 99},
	}
	for _, r := range records {
		if err := svc.RecordContribution(ctx, r); err != nil {
			t.Fatalf("RecordContribution: %v", err)
		}
	}

	checkTotal := func(label, tok string, wantTotal int64) {
		t.Helper()
		rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/users/alice/contributions", "acme", tok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s contributions = %d: %s", label, rec.Code, rec.Body.String())
		}
		var view UserContributionsView
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if view.TotalContributions != wantTotal {
			t.Fatalf("%s total = %d, want %d (days=%+v)", label, view.TotalContributions, wantTotal, view.Days)
		}
	}

	// Anonymous: only public-repo (3+1 = 4); old public record excluded
	checkTotal("anonymous", "", 4)
	// Charlie (authenticated, no private repo RBAC): only public-repo (4)
	checkTotal("charlie", charlieTok, 4)
	// Bob (read access on private-repo-a only): public (4) + private-repo-a (5+2=7) = 11
	checkTotal("bob", bobTok, 11)
	// Alice (self): public (4) + private-repo-a (7) + private-repo-b (10+1=11) = 22
	checkTotal("alice-self", aliceTok, 22)
}

func TestSeedDevProfiles_IdempotentAndConcurrentSafe(t *testing.T) {
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	svc, _ := newProfileTestHarness(t, now)
	ctx := tenant.WithTenant(context.Background(), "default")

	if err := svc.SeedDevProfiles(ctx); err != nil {
		t.Fatalf("first SeedDevProfiles: %v", err)
	}
	if err := svc.SeedDevProfiles(ctx); err != nil {
		t.Fatalf("second SeedDevProfiles: %v", err)
	}
	prof, err := svc.GetUserProfile(ctx, "stravin-dev", "")
	if err != nil {
		t.Fatalf("GetUserProfile after seed: %v", err)
	}
	if prof.DisplayName != "Stravin Developer" || len(prof.Organizations) != 1 {
		t.Fatalf("unexpected seeded profile: %+v", prof)
	}

	// Concurrent race check: parallel follows, profile reads/updates, contribution writes
	bob, _ := createUserAndSession(t, svc, "default", "bob")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = svc.FollowUser(ctx, "stravin-dev", bob.ID)
			_, _ = svc.GetUserProfile(ctx, "stravin-dev", bob.ID)
			_ = svc.RecordContribution(ctx, RecordContributionRequest{
				PrincipalID: prof.PrincipalID,
				Day:         now,
				RepoID:      "stravin-dev/core",
				Visibility:  ContributionVisibilityPublic,
				CommitCount: 1,
			})
			_, _ = svc.GetUserContributions(ctx, "stravin-dev", bob.ID)
			if i%2 == 0 {
				_, _ = svc.UnfollowUser(ctx, "stravin-dev", bob.ID)
			}
		}(i)
	}
	wg.Wait()
}

func TestOrganizationSlashDisallowed(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	svc, _ := newProfileTestHarness(t, now)
	ctx := tenant.WithTenant(context.Background(), "default")
	alice, _ := createUserAndSession(t, svc, "default", "alice")

	if _, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "acme/payments",
		DisplayName: "Acme Payments",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CreateOrganization with slash in slug: expected ErrInvalidInput, got %v", err)
	}

	if _, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme / Payments",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CreateOrganization with slash in display_name: expected ErrInvalidInput, got %v", err)
	}

	org, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization valid: %v", err)
	}

	badName := "Acme / Engineering"
	if _, err := svc.UpdateOrganization(ctx, org.Slug, alice.ID, UpdateOrganizationRequest{
		DisplayName: &badName,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpdateOrganization with slash in display_name: expected ErrInvalidInput, got %v", err)
	}
}

func TestOrganizationPinnedReposPatchAndSubOrg(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	svc, handler := newProfileTestHarness(t, now)
	_, ownerTok := createUserAndSession(t, svc, "acme", "owner")

	// Create root org and nested sub-org
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", ownerTok, map[string]any{
		"slug":         "acme",
		"display_name": "Acme",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("create root org = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", ownerTok, map[string]any{
		"slug":         "payments",
		"parent_path":  "acme",
		"display_name": "Payments",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("create sub-org = %d: %s", rec.Code, rec.Body.String())
	}

	// Update root org pinned_repo_ids, then clear to empty slice []
	rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/acme", "acme", ownerTok, map[string]any{
		"pinned_repo_ids": []string{"repo-1", "repo-2"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch root pinned = %d: %s", rec.Code, rec.Body.String())
	}
	var view OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.PinnedRepoIDs) != 2 || view.PinnedRepoIDs[0] != "repo-1" || view.PinnedRepoIDs[1] != "repo-2" {
		t.Fatalf("unexpected root pinned_repo_ids: %+v", view.PinnedRepoIDs)
	}

	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/acme", "acme", ownerTok, map[string]any{
		"pinned_repo_ids": []string{},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear root pinned = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.PinnedRepoIDs) != 0 {
		t.Fatalf("expected empty root pinned_repo_ids after clear, got %+v", view.PinnedRepoIDs)
	}

	// Update and clear nested sub-org pinned_repo_ids via URL-encoded full_path
	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/acme%2Fpayments", "acme", ownerTok, map[string]any{
		"pinned_repo_ids": []string{"repo-sub-1"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch sub-org pinned = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.PinnedRepoIDs) != 1 || view.PinnedRepoIDs[0] != "repo-sub-1" {
		t.Fatalf("unexpected sub-org pinned_repo_ids: %+v", view.PinnedRepoIDs)
	}

	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/acme%2Fpayments", "acme", ownerTok, map[string]any{
		"pinned_repo_ids": []string{},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear sub-org pinned = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.PinnedRepoIDs) != 0 {
		t.Fatalf("expected empty sub-org pinned_repo_ids after clear, got %+v", view.PinnedRepoIDs)
	}
}

func TestSettingsPersistence_UserOrgAndTeamRoundTrip(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	svc, err := NewService(ServiceConfig{Store: NewMemoryStore()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@acme.test",
		Password: "alice-password-123",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal alice: %v", err)
	}
	bob, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "bob",
		Email:    "bob@acme.test",
		Password: "bob-password-123",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal bob: %v", err)
	}

	// 1. User settings merge + visibility gating (self sees settings, anonymous does not)
	if _, err := svc.UpdateUserProfile(ctx, "alice", alice.ID, UpdateUserProfileRequest{
		Settings: map[string]any{
			"account": map[string]any{"defaultBranch": "trunk"},
		},
	}); err != nil {
		t.Fatalf("UpdateUserProfile #1: %v", err)
	}
	if _, err := svc.UpdateUserProfile(ctx, "alice", alice.ID, UpdateUserProfileRequest{
		Settings: map[string]any{
			"appearance": map[string]any{"theme": "light"},
		},
	}); err != nil {
		t.Fatalf("UpdateUserProfile #2: %v", err)
	}
	selfView, err := svc.GetUserProfile(ctx, "alice", alice.ID)
	if err != nil {
		t.Fatalf("GetUserProfile self: %v", err)
	}
	if selfView.Settings == nil || selfView.Settings["account"] == nil || selfView.Settings["appearance"] == nil {
		t.Fatalf("expected merged user settings for self, got %#v", selfView.Settings)
	}
	anonView, err := svc.GetUserProfile(ctx, "alice", "")
	if err != nil {
		t.Fatalf("GetUserProfile anon: %v", err)
	}
	if len(anonView.Settings) != 0 {
		t.Fatalf("expected private user settings hidden from anon, got %#v", anonView.Settings)
	}

	// 2. Organization settings merge + visibility gating
	org, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if _, err := svc.UpsertOrgMembership(ctx, alice.ID, org.Slug, "bob", RoleRead, MembershipVisibilityPrivate); err != nil {
		t.Fatalf("UpsertOrgMembership bob: %v", err)
	}
	if _, err := svc.UpdateOrganization(ctx, org.Slug, alice.ID, UpdateOrganizationRequest{
		Settings: map[string]any{
			"policies": map[string]any{"requireCommitSigning": true},
		},
	}); err != nil {
		t.Fatalf("UpdateOrganization #1: %v", err)
	}
	if _, err := svc.UpdateOrganization(ctx, org.Slug, alice.ID, UpdateOrganizationRequest{
		Settings: map[string]any{
			"repo_defaults": map[string]any{"defaultBranch": "trunk"},
		},
	}); err != nil {
		t.Fatalf("UpdateOrganization #2: %v", err)
	}
	memberOrgView, err := svc.GetOrganization(ctx, org.Slug, alice.ID)
	if err != nil {
		t.Fatalf("GetOrganization member: %v", err)
	}
	if memberOrgView.Settings == nil || memberOrgView.Settings["policies"] == nil || memberOrgView.Settings["repo_defaults"] == nil {
		t.Fatalf("expected merged org settings for member, got %#v", memberOrgView.Settings)
	}
	anonOrgView, err := svc.GetOrganization(ctx, org.Slug, "")
	if err != nil {
		t.Fatalf("GetOrganization anon: %v", err)
	}
	if len(anonOrgView.Settings) != 0 {
		t.Fatalf("expected private org settings hidden from anon, got %#v", anonOrgView.Settings)
	}

	// 3. Team CRUD, settings merge, member roles, self-leave, and deletion
	team, err := svc.CreateOrgTeam(ctx, alice.ID, org.Slug, CreateOrgTeamRequest{
		Slug:        "core-eng",
		Name:        "Core Engineering",
		Description: "Initial",
	})
	if err != nil {
		t.Fatalf("CreateOrgTeam: %v", err)
	}
	newDesc := "Persisted charter"
	updatedTeam, err := svc.UpdateOrgTeam(ctx, alice.ID, org.Slug, team.Slug, UpdateOrgTeamRequest{
		Description: &newDesc,
		Settings: map[string]any{
			"visibility":  "secret",
			"code_review": map[string]any{"enabled": true, "algorithm": "load_balance"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateOrgTeam: %v", err)
	}
	if updatedTeam.Description != "Persisted charter" || updatedTeam.Settings["visibility"] != "secret" {
		t.Fatalf("unexpected updatedTeam: %+v", updatedTeam)
	}
	if err := svc.UpsertOrgTeamMember(ctx, alice.ID, org.Slug, team.Slug, "bob", "maintainer"); err != nil {
		t.Fatalf("UpsertOrgTeamMember: %v", err)
	}
	teamMembers, err := svc.ListOrgTeamMembers(ctx, alice.ID, org.Slug, team.Slug)
	if err != nil {
		t.Fatalf("ListOrgTeamMembers: %v", err)
	}
	if len(teamMembers) != 1 || teamMembers[0].Username != "bob" || teamMembers[0].Role != "maintainer" {
		t.Fatalf("unexpected teamMembers: %+v", teamMembers)
	}
	// Self-leave works for non-admin member bob
	if err := svc.RemoveOrgTeamMember(ctx, bob.ID, org.Slug, team.Slug, "bob"); err != nil {
		t.Fatalf("self-leave RemoveOrgTeamMember: %v", err)
	}
	if err := svc.DeleteOrgTeam(ctx, alice.ID, org.Slug, team.Slug); err != nil {
		t.Fatalf("DeleteOrgTeam: %v", err)
	}
	teamsAfterDelete, err := svc.ListOrganizationTeams(ctx, org.Slug, alice.ID)
	if err != nil {
		t.Fatalf("ListOrganizationTeams: %v", err)
	}
	if len(teamsAfterDelete) != 0 {
		t.Fatalf("expected 0 teams after delete, got %d", len(teamsAfterDelete))
	}
}

func TestListOrgChildrenRecursiveAndViewerRole(t *testing.T) {
	store := NewMemoryStore()
	svc, err := NewService(ServiceConfig{Store: store})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := tenant.WithTenant(context.Background(), "default")
	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	login, err := svc.LoginWithPassword(ctx, "alice", "correct-horse-battery-staple", time.Hour)
	if err != nil {
		t.Fatalf("LoginWithPassword: %v", err)
	}

	root, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization root: %v", err)
	}
	eng, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "eng",
		DisplayName: "Engineering",
		ParentID:    root.ID,
	})
	if err != nil {
		t.Fatalf("CreateOrganization eng: %v", err)
	}
	payments, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "payments",
		DisplayName: "Payments",
		ParentID:    eng.ID,
	})
	if err != nil {
		t.Fatalf("CreateOrganization payments: %v", err)
	}
	clearing, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "clearing",
		DisplayName: "Clearing",
		ParentID:    payments.ID,
	})
	if err != nil {
		t.Fatalf("CreateOrganization clearing: %v", err)
	}

	// Direct children only (default)
	direct, err := svc.ListChildOrganizations(ctx, "acme", alice.ID)
	if err != nil {
		t.Fatalf("ListChildOrganizations: %v", err)
	}
	if len(direct) != 1 || direct[0].FullPath != "acme/eng" || direct[0].Depth != 1 {
		t.Fatalf("expected only direct child acme/eng, got %+v", direct)
	}
	if direct[0].ViewerRole != RoleOwner {
		t.Fatalf("expected inherited viewer_role=owner, got %q", direct[0].ViewerRole)
	}

	// Recursive descendants via service
	descendants, err := svc.ListDescendantOrganizations(ctx, "acme", alice.ID)
	if err != nil {
		t.Fatalf("ListDescendantOrganizations: %v", err)
	}
	if len(descendants) != 3 {
		t.Fatalf("expected 3 descendants, got %d: %+v", len(descendants), descendants)
	}
	if descendants[0].FullPath != "acme/eng" || descendants[0].Depth != 1 ||
		descendants[1].FullPath != "acme/eng/payments" || descendants[1].Depth != 2 ||
		descendants[2].FullPath != clearing.FullPath || descendants[2].Depth != 3 {
		t.Fatalf("unexpected descendants order/depths: %+v", descendants)
	}

	// HTTP handler: default vs ?recursive=true vs ?include_descendants=true
	h := NewHTTPHandler(svc, false)
	doChildren := func(query string) []OrganizationView {
		req := httptest.NewRequest(http.MethodGet, "/v1/orgs/acme/children"+query, nil)
		req.Header.Set(tenant.HeaderName, "default")
		req.Header.Set("Authorization", "Bearer "+login.SessionSecret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /v1/orgs/acme/children%s: status=%d body=%s", query, rec.Code, rec.Body.String())
		}
		var resp struct {
			Organizations []OrganizationView `json:"organizations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp.Organizations
	}

	if got := doChildren(""); len(got) != 1 {
		t.Fatalf("default children: expected 1, got %d", len(got))
	}
	if got := doChildren("?recursive=true"); len(got) != 3 {
		t.Fatalf("recursive=true children: expected 3, got %d", len(got))
	}
	if got := doChildren("?include_descendants=true"); len(got) != 3 {
		t.Fatalf("include_descendants=true children: expected 3, got %d", len(got))
	}
}

func TestOrganizations_MarkdownDescriptionLengthLimit(t *testing.T) {
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	svc, handler := newProfileTestHarness(t, now)

	_, ownerTok := createUserAndSession(t, svc, "acme", "owner")

	longMarkdown := "## Overview\n\n" + strings.Repeat("Stravin builds fast Git infrastructure. ", 30)
	if len(longMarkdown) <= maxBioRunes {
		t.Fatalf("test fixture must exceed maxBioRunes (%d), got %d", maxBioRunes, len(longMarkdown))
	}

	rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", ownerTok, map[string]any{
		"slug":         "markdown-org",
		"display_name": "Markdown Org",
		"description":  longMarkdown,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org with markdown description (>500 chars) = %d: %s", rec.Code, rec.Body.String())
	}

	updatedMarkdown := "## Updated\n\n" + strings.Repeat("**bold** item\n", 100)
	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/markdown-org", "acme", ownerTok, map[string]any{
		"description": updatedMarkdown,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch org with markdown description = %d: %s", rec.Code, rec.Body.String())
	}

	tooLong := strings.Repeat("a", maxOrgDescriptionRunes+1)
	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/markdown-org", "acme", ownerTok, map[string]any{
		"description": tooLong,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for description exceeding %d runes, got %d: %s", maxOrgDescriptionRunes, rec.Code, rec.Body.String())
	}
}
