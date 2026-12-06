package web_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/tenant"
)

type stubCoreGitData struct {
	refs  *review.ListRefsResponse
	log   *review.GetCommitLogResponse
	trees map[string]*review.ListTreeResponse
	blobs map[string][]byte
}

func (s *stubCoreGitData) InitRepo(_ context.Context, req *review.InitRepoRequest) (*review.InitRepoResponse, error) {
	return &review.InitRepoResponse{DefaultBranch: req.DefaultBranch, CommitOID: "init1", TreeOID: "tree1"}, nil
}

func (s *stubCoreGitData) GetDiff(_ context.Context, _ *review.GetDiffRequest) (*review.GetDiffResponse, error) {
	return &review.GetDiffResponse{}, nil
}

func (s *stubCoreGitData) GetBlob(_ context.Context, req *review.GetBlobRequest) ([]byte, error) {
	b, ok := s.blobs[req.BlobOID]
	if !ok {
		return nil, review.ErrNotFound
	}
	return b, nil
}

func (s *stubCoreGitData) ListTree(_ context.Context, req *review.ListTreeRequest) (*review.ListTreeResponse, error) {
	if t, ok := s.trees[req.Path]; ok {
		return t, nil
	}
	return &review.ListTreeResponse{Entries: []review.TreeEntry{}}, nil
}

func (s *stubCoreGitData) ListRefs(_ context.Context, _ *review.ListRefsRequest) (*review.ListRefsResponse, error) {
	if s.refs == nil {
		return &review.ListRefsResponse{DefaultBranch: "main"}, nil
	}
	return s.refs, nil
}

func (s *stubCoreGitData) GetCommitLog(_ context.Context, _ *review.GetCommitLogRequest) (*review.GetCommitLogResponse, error) {
	if s.log == nil {
		return &review.GetCommitLogResponse{}, nil
	}
	return s.log, nil
}

func (s *stubCoreGitData) MergeRefs(_ context.Context, req *review.MergeRefsRequest) (*review.MergeRefsResponse, error) {
	return &review.MergeRefsResponse{MergeCommitOID: "merge1", BaseRef: req.BaseRef, Strategy: req.Strategy}, nil
}

func (s *stubCoreGitData) DeleteRef(_ context.Context, req *review.DeleteRefRequest) (*review.DeleteRefResponse, error) {
	return &review.DeleteRefResponse{Deleted: true, RefName: req.RefName, PreviousOID: "prev1"}, nil
}

func (s *stubCoreGitData) ListChangedPaths(_ context.Context, _ *review.ListChangedPathsRequest) ([]review.ChangedPath, error) {
	return []review.ChangedPath{}, nil
}

func newBrowserTestEnv(t *testing.T, gd review.GitDataClient) *testEnv {
	t.Helper()
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	reviewSvc := review.NewService(
		review.NewMemoryStore(),
		review.WithGitDataClient(gd),
		review.WithSignatureVerifier(review.NewSignatureVerifier(review.NewInMemoryPublicKeyProvider())),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	t.Cleanup(reviewSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	return &testEnv{
		authSrv:   authSrv,
		reviewSrv: reviewSrv,
		bff:       bff,
		authSvc:   authSvc,
		reviewSvc: reviewSvc,
	}
}

func TestBFF_ProfileOrgProxiesAndCSRFEnforcement(t *testing.T) {
	env := newBrowserTestEnv(t, &stubCoreGitData{})
	aliceCookies, aliceCSRF, aliceID := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	bobCookies, bobCSRF, _ := env.createUserAndLogin(t, "acme", "bob", "StrongPass!456")

	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := env.authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "stravin-dev",
		DisplayName: "Stravin",
		Description: "Forge platform",
	}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if _, err := env.authSvc.CreateOrgTeam(ctx, aliceID, "stravin-dev", auth.CreateOrgTeamRequest{
		Slug: "core",
		Name: "Core Team",
	}); err != nil {
		t.Fatalf("CreateOrgTeam: %v", err)
	}

	// 1. Anonymous GET /api/v1/users/alice succeeds (public profile)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/alice", nil)
	env.bff.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for anonymous user profile, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. PATCH /api/v1/users/alice WITHOUT CSRF token -> 403 Forbidden
	patchBody := []byte(`{"bio":"Principal Engineer"}`)
	noCSRFRec := httptest.NewRecorder()
	noCSRFReq := httptest.NewRequest(http.MethodPatch, "/api/v1/users/alice", bytes.NewReader(patchBody))
	noCSRFReq.Header.Set("Content-Type", "application/json")
	noCSRFReq.Header.Set("Origin", "http://localhost:8080")
	for _, c := range aliceCookies {
		noCSRFReq.AddCookie(c)
	}
	env.bff.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token on PATCH profile, got %d", noCSRFRec.Code)
	}

	// 3. PATCH /api/v1/users/alice WITH valid CSRF + Alice session -> 200 OK
	okPatchRec := httptest.NewRecorder()
	okPatchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/users/alice", bytes.NewReader(patchBody))
	okPatchReq.Header.Set("Content-Type", "application/json")
	okPatchReq.Header.Set("Origin", "http://localhost:8080")
	okPatchReq.Header.Set(web.CSRFHeaderName, aliceCSRF)
	for _, c := range aliceCookies {
		okPatchReq.AddCookie(c)
	}
	env.bff.ServeHTTP(okPatchRec, okPatchReq)
	if okPatchRec.Code != http.StatusOK || !strings.Contains(okPatchRec.Body.String(), "Principal Engineer") {
		t.Fatalf("expected 200 updating own profile, got %d: %s", okPatchRec.Code, okPatchRec.Body.String())
	}

	// 4. Bob tries to PATCH Alice's profile -> 403 Forbidden (RBAC preserved)
	bobPatchRec := httptest.NewRecorder()
	bobPatchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/users/alice", bytes.NewReader(patchBody))
	bobPatchReq.Header.Set("Content-Type", "application/json")
	bobPatchReq.Header.Set("Origin", "http://localhost:8080")
	bobPatchReq.Header.Set(web.CSRFHeaderName, bobCSRF)
	for _, c := range bobCookies {
		bobPatchReq.AddCookie(c)
	}
	env.bff.ServeHTTP(bobPatchRec, bobPatchReq)
	if bobPatchRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Bob patches Alice profile, got %d: %s", bobPatchRec.Code, bobPatchRec.Body.String())
	}

	// 5. Bob follows & unfollows Alice with CSRF
	followRec := httptest.NewRecorder()
	followReq := httptest.NewRequest(http.MethodPost, "/api/v1/users/alice/follow", nil)
	followReq.Header.Set("Origin", "http://localhost:8080")
	followReq.Header.Set(web.CSRFHeaderName, bobCSRF)
	for _, c := range bobCookies {
		followReq.AddCookie(c)
	}
	env.bff.ServeHTTP(followRec, followReq)
	if followRec.Code != http.StatusOK || !strings.Contains(followRec.Body.String(), `"following":true`) {
		t.Fatalf("expected 200 follow, got %d: %s", followRec.Code, followRec.Body.String())
	}

	unfollowRec := httptest.NewRecorder()
	unfollowReq := httptest.NewRequest(http.MethodDelete, "/api/v1/users/alice/follow", nil)
	unfollowReq.Header.Set("Origin", "http://localhost:8080")
	unfollowReq.Header.Set(web.CSRFHeaderName, bobCSRF)
	for _, c := range bobCookies {
		unfollowReq.AddCookie(c)
	}
	env.bff.ServeHTTP(unfollowRec, unfollowReq)
	if unfollowRec.Code != http.StatusOK || !strings.Contains(unfollowRec.Body.String(), `"following":false`) {
		t.Fatalf("expected 200 unfollow, got %d: %s", unfollowRec.Code, unfollowRec.Body.String())
	}

	// 6. Org teams RBAC: anonymous -> 401, Bob (non-member) -> 403, Alice (owner) -> 200
	anonTeams := httptest.NewRecorder()
	env.bff.ServeHTTP(anonTeams, httptest.NewRequest(http.MethodGet, "/api/v1/orgs/stravin-dev/teams", nil))
	if anonTeams.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous org teams, got %d", anonTeams.Code)
	}

	bobTeams := httptest.NewRecorder()
	bobTeamsReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/stravin-dev/teams", nil)
	for _, c := range bobCookies {
		bobTeamsReq.AddCookie(c)
	}
	env.bff.ServeHTTP(bobTeams, bobTeamsReq)
	if bobTeams.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member Bob on org teams, got %d", bobTeams.Code)
	}

	aliceTeams := httptest.NewRecorder()
	aliceTeamsReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/stravin-dev/teams", nil)
	for _, c := range aliceCookies {
		aliceTeamsReq.AddCookie(c)
	}
	env.bff.ServeHTTP(aliceTeams, aliceTeamsReq)
	if aliceTeams.Code != http.StatusOK || !strings.Contains(aliceTeams.Body.String(), "Core Team") {
		t.Fatalf("expected 200 for owner Alice on org teams, got %d: %s", aliceTeams.Code, aliceTeams.Body.String())
	}
}

func TestBFF_PrivateRepoRBACAndCodeBrowser(t *testing.T) {
	gd := &stubCoreGitData{
		refs: &review.ListRefsResponse{
			DefaultBranch: "main",
			HeadOID:       "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			BranchCount:   1,
			Refs:          []review.RefEntry{{Name: "refs/heads/main", ShortName: "main", TargetOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Kind: "branch", IsDefault: true}},
		},
		log: &review.GetCommitLogResponse{
			TotalCommits: 5,
			Commits: []review.CommitEntry{{
				OID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				ShortOID: "aaaaaaa",
				Subject:  "initial commit",
			}},
		},
		trees: map[string]*review.ListTreeResponse{
			"": {
				TreeOID: "t1",
				Entries: []review.TreeEntry{
					{Name: "README.md", Path: "README.md", Mode: "100644", Type: "blob", OID: "b_readme", SizeBytes: 42},
					{Name: "icon.svg", Path: "icon.svg", Mode: "100644", Type: "blob", OID: "b_svg", SizeBytes: 40},
				},
			},
		},
		blobs: map[string][]byte{
			"b_readme": []byte("# Hello\n\n<script>alert(1)</script>Safe text"),
			"b_svg":    []byte(`<svg onload="alert(1)"></svg>`),
		},
	}

	env := newBrowserTestEnv(t, gd)
	aliceCookies, _, aliceID := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	bobCookies, _, _ := env.createUserAndLogin(t, "acme", "bob", "StrongPass!456")

	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := env.reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "stravin-dev",
		Name:       "public-core",
		Visibility: review.RepoVisibilityPublic,
		Languages:  map[string]int64{"Go": 1000},
	}); err != nil {
		t.Fatalf("UpsertRepository public: %v", err)
	}
	if _, err := env.reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "stravin-dev",
		Name:       "private-vault",
		Visibility: review.RepoVisibilityPrivate,
		Languages:  map[string]int64{"Go": 500},
	}); err != nil {
		t.Fatalf("UpsertRepository private: %v", err)
	}
	// Grant Alice read access to private-vault; Bob has none.
	if _, err := env.authSvc.SetRoleBinding(ctx, aliceID, "stravin-dev/private-vault", auth.RoleRead); err != nil {
		t.Fatalf("SetRoleBinding: %v", err)
	}

	// 1. Anonymous org repo listing omits private-vault
	anonList := httptest.NewRecorder()
	env.bff.ServeHTTP(anonList, httptest.NewRequest(http.MethodGet, "/api/v1/orgs/stravin-dev/repos", nil))
	if anonList.Code != http.StatusOK {
		t.Fatalf("expected 200 for anonymous org repos, got %d", anonList.Code)
	}
	if strings.Contains(anonList.Body.String(), "private-vault") || !strings.Contains(anonList.Body.String(), "public-core") {
		t.Fatalf("anonymous repo listing leaked private repo or missed public repo: %s", anonList.Body.String())
	}

	// 2. Unauthorized Bob omits private-vault and gets 404 on direct overview
	bobList := httptest.NewRecorder()
	bobListReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/stravin-dev/repos", nil)
	for _, c := range bobCookies {
		bobListReq.AddCookie(c)
	}
	env.bff.ServeHTTP(bobList, bobListReq)
	if strings.Contains(bobList.Body.String(), "private-vault") {
		t.Fatalf("unauthorized user Bob saw private-vault in org repos: %s", bobList.Body.String())
	}

	bobOverview := httptest.NewRecorder()
	bobOverviewReq := httptest.NewRequest(http.MethodGet, "/api/v1/repos/stravin-dev/private-vault/overview", nil)
	for _, c := range bobCookies {
		bobOverviewReq.AddCookie(c)
	}
	env.bff.ServeHTTP(bobOverview, bobOverviewReq)
	if bobOverview.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unauthorized private repo overview, got %d", bobOverview.Code)
	}

	// 3. Authorized Alice sees private-vault in list AND can fetch overview, readme, and raw SVG blob
	aliceList := httptest.NewRecorder()
	aliceListReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/stravin-dev/repos", nil)
	for _, c := range aliceCookies {
		aliceListReq.AddCookie(c)
	}
	env.bff.ServeHTTP(aliceList, aliceListReq)
	if !strings.Contains(aliceList.Body.String(), "private-vault") {
		t.Fatalf("authorized user Alice did not see private-vault: %s", aliceList.Body.String())
	}

	aliceOverview := httptest.NewRecorder()
	aliceOverviewReq := httptest.NewRequest(http.MethodGet, "/api/v1/repos/stravin-dev/private-vault/overview?ref=main", nil)
	for _, c := range aliceCookies {
		aliceOverviewReq.AddCookie(c)
	}
	env.bff.ServeHTTP(aliceOverview, aliceOverviewReq)
	if aliceOverview.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized private repo overview, got %d: %s", aliceOverview.Code, aliceOverview.Body.String())
	}

	// 4. Path traversal rejected with 400
	travRec := httptest.NewRecorder()
	env.bff.ServeHTTP(travRec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/stravin-dev/public-core/tree?ref=main&path=../etc/passwd", nil))
	if travRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on path traversal, got %d: %s", travRec.Code, travRec.Body.String())
	}

	// 5. README XSS sanitized
	readmeRec := httptest.NewRecorder()
	env.bff.ServeHTTP(readmeRec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/stravin-dev/public-core/readme?ref=main", nil))
	if readmeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for public readme, got %d: %s", readmeRec.Code, readmeRec.Body.String())
	}
	var rm review.RepoReadmeResponse
	if err := json.Unmarshal(readmeRec.Body.Bytes(), &rm); err != nil {
		t.Fatalf("unmarshal readme: %v", err)
	}
	if strings.Contains(strings.ToLower(rm.SanitizedHTML), "<script") {
		t.Fatalf("script tag leaked in BFF readme response: %s", rm.SanitizedHTML)
	}

	// 6. Raw SVG blob forces attachment + sandbox CSP
	svgRec := httptest.NewRecorder()
	env.bff.ServeHTTP(svgRec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/stravin-dev/public-core/blob?ref=main&path=icon.svg&raw=true", nil))
	if svgRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for raw svg blob, got %d", svgRec.Code)
	}
	if !strings.HasPrefix(svgRec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected attachment disposition for raw SVG, got %q", svgRec.Header().Get("Content-Disposition"))
	}
	if svgRec.Header().Get("Content-Security-Policy") != web.SandboxBlobCSP {
		t.Fatalf("expected SandboxBlobCSP, got %q", svgRec.Header().Get("Content-Security-Policy"))
	}
}

func TestBFF_PrivateOrgAndPersonalRepoInheritance(t *testing.T) {
	gd := &stubCoreGitData{
		refs: &review.ListRefsResponse{
			DefaultBranch: "main",
			HeadOID:       "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			BranchCount:   1,
			Refs:          []review.RefEntry{{Name: "refs/heads/main", ShortName: "main", TargetOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Kind: "branch", IsDefault: true}},
		},
		log: &review.GetCommitLogResponse{
			TotalCommits: 1,
			Commits: []review.CommitEntry{{
				OID:      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				ShortOID: "bbbbbbb",
				Subject:  "Initial commit",
			}},
		},
		trees: map[string]*review.ListTreeResponse{
			"": {
				TreeOID: "t1",
				Entries: []review.TreeEntry{
					{Name: "README.md", Path: "README.md", Mode: "100644", Type: "blob", OID: "b_readme", SizeBytes: 12},
				},
			},
		},
		blobs: map[string][]byte{
			"b_readme": []byte("# Private\n"),
		},
	}

	env := newBrowserTestEnv(t, gd)
	aliceCookies, _, aliceID := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	charlieCookies, _, _ := env.createUserAndLogin(t, "acme", "charlie", "StrongPass!789")
	bobCookies, _, _ := env.createUserAndLogin(t, "acme", "bob", "StrongPass!456")

	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := env.authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "happy",
		DisplayName: "Happy Org",
	}); err != nil {
		t.Fatalf("CreateOrganization(happy): %v", err)
	}
	if _, err := env.authSvc.UpsertOrgMembership(ctx, aliceID, "happy", "charlie", auth.RoleRead, auth.MembershipVisibilityPrivate); err != nil {
		t.Fatalf("UpsertOrgMembership(charlie): %v", err)
	}

	// Create private org repo happy/testing and private personal repo alice/secret (no explicit SetRoleBinding).
	if _, err := env.reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "happy",
		Name:       "testing",
		Visibility: review.RepoVisibilityPrivate,
	}); err != nil {
		t.Fatalf("UpsertRepository(happy/testing): %v", err)
	}
	if _, err := env.reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeUser,
		OwnerSlug:  "alice",
		Name:       "secret",
		Visibility: review.RepoVisibilityPrivate,
	}); err != nil {
		t.Fatalf("UpsertRepository(alice/secret): %v", err)
	}

	doGET := func(path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		env.bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. Org owner Alice can read happy/testing across all repo endpoints and org listing.
	for _, path := range []string{
		"/api/v1/repos/happy/testing/overview?ref=main",
		"/api/v1/repos/happy/testing/tree?ref=main",
		"/api/v1/repos/happy/testing/blob?ref=main&path=README.md",
		"/api/v1/repos/happy/testing/readme?ref=main",
		"/api/v1/repos/happy/testing/refs",
		"/api/v1/repos/happy/testing/commits?ref=main&limit=10",
		"/api/v1/repos/happy/testing/commits/main",
	} {
		if rec := doGET(path, aliceCookies); rec.Code != http.StatusOK {
			t.Fatalf("org owner Alice GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	if rec := doGET("/api/v1/orgs/happy/repos", aliceCookies); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "testing") {
		t.Fatalf("org owner Alice org repo list = %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Org read member Charlie can read happy/testing and sees it in org listing.
	if rec := doGET("/api/v1/repos/happy/testing/overview?ref=main", charlieCookies); rec.Code != http.StatusOK {
		t.Fatalf("org read member Charlie GET overview = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doGET("/api/v1/orgs/happy/repos", charlieCookies); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "testing") {
		t.Fatalf("org read member Charlie org repo list = %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Personal-org owner Alice can read alice/secret and sees it in user repo listing.
	if rec := doGET("/api/v1/repos/alice/secret/overview?ref=main", aliceCookies); rec.Code != http.StatusOK {
		t.Fatalf("personal owner Alice GET overview = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doGET("/api/v1/users/alice/repos", aliceCookies); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("personal owner Alice user repo list = %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Non-member Bob and anonymous callers get 404 and do not see private repos in listings.
	for name, cookies := range map[string][]*http.Cookie{
		"non-member Bob": bobCookies,
		"anonymous":      nil,
	} {
		if rec := doGET("/api/v1/repos/happy/testing/overview?ref=main", cookies); rec.Code != http.StatusNotFound {
			t.Fatalf("%s GET happy/testing overview = %d, want 404", name, rec.Code)
		}
		if rec := doGET("/api/v1/repos/alice/secret/overview?ref=main", cookies); rec.Code != http.StatusNotFound {
			t.Fatalf("%s GET alice/secret overview = %d, want 404", name, rec.Code)
		}
		if rec := doGET("/api/v1/repos/happy/testing/commits?ref=main", cookies); rec.Code != http.StatusNotFound {
			t.Fatalf("%s GET happy/testing commits = %d, want 404", name, rec.Code)
		}
		if rec := doGET("/api/v1/orgs/happy/repos", cookies); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "testing") {
			t.Fatalf("%s org repo list leaked private repo: %d %s", name, rec.Code, rec.Body.String())
		}
		if rec := doGET("/api/v1/users/alice/repos", cookies); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "secret") {
			t.Fatalf("%s user repo list leaked private repo: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

func TestBFF_RepoDirectoryArchiveDownloadAndRBAC(t *testing.T) {
	gd := &stubCoreGitData{
		refs: &review.ListRefsResponse{
			DefaultBranch: "main",
			HeadOID:       "a8f31c9000000000000000000000000000000000",
			Refs: []review.RefEntry{
				{Name: "refs/heads/main", ShortName: "main", TargetOID: "a8f31c9000000000000000000000000000000000", Kind: "branch", IsDefault: true},
			},
		},
		trees: map[string]*review.ListTreeResponse{
			".github/workflows": {
				TreeOID: "tree-wf",
				Entries: []review.TreeEntry{
					{Name: "ci.yml", Path: ".github/workflows/ci.yml", Type: "blob", OID: "blob-ci", SizeBytes: 18},
					{Name: "nested", Path: ".github/workflows/nested", Type: "tree", OID: "tree-nested"},
				},
			},
			".github/workflows/nested": {
				TreeOID: "tree-nested",
				Entries: []review.TreeEntry{
					{Name: "release.yml", Path: ".github/workflows/nested/release.yml", Type: "blob", OID: "blob-rel", SizeBytes: 22},
				},
			},
		},
		blobs: map[string][]byte{
			"blob-ci":  []byte("name: CI\non: push\n"),
			"blob-rel": []byte("name: Release\non: tag\n"),
		},
	}

	env := newBrowserTestEnv(t, gd)
	aliceCookies, _, aliceID := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	bobCookies, _, _ := env.createUserAndLogin(t, "acme", "bob", "StrongPass!456")

	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := env.authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "stravin-dev",
		DisplayName: "Stravin",
	}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if _, err := env.reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "stravin-dev",
		Name:          "secret-repo",
		Visibility:    review.RepoVisibilityPrivate,
		DefaultBranch: "main",
	}); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	doGET := func(rawURL string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthorized user and anonymous caller get 404 on private repo archive.
	for name, cookies := range map[string][]*http.Cookie{
		"non-member Bob": bobCookies,
		"anonymous":      nil,
	} {
		rec := doGET("/api/v1/repos/stravin-dev/secret-repo/archive?ref=main&path=.github/workflows", cookies)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s GET private archive = %d, want 404", name, rec.Code)
		}
	}

	// 2. Path traversal attempts are rejected with 400.
	for _, badPath := range []string{"../etc", ".github/../../secret", "foo\\bar"} {
		rec := doGET("/api/v1/repos/stravin-dev/secret-repo/archive?ref=main&path="+badPath, aliceCookies)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("path traversal %q = %d, want 400", badPath, rec.Code)
		}
	}

	// 3. Missing directory returns 404.
	if rec := doGET("/api/v1/repos/stravin-dev/secret-repo/archive?ref=main&path=does/not/exist", aliceCookies); rec.Code != http.StatusNotFound {
		t.Fatalf("missing directory archive = %d, want 404", rec.Code)
	}

	// 4. Authorized owner downloads valid zip containing nested directory files and sandbox headers.
	rec := doGET("/api/v1/repos/stravin-dev/secret-repo/archive?ref=main&path=.github/workflows", aliceCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("Alice GET archive = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("Content-Type = %q, want application/zip", ct)
	}
	if disp := rec.Header().Get("Content-Disposition"); disp != `attachment; filename="workflows.zip"` {
		t.Fatalf("Content-Disposition = %q, want attachment; filename=\"workflows.zip\"", disp)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Fatalf("Content-Security-Policy = %q, want sandbox", csp)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}

	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	gotFiles := map[string]string{}
	for _, f := range zr.File {
		rc, openErr := f.Open()
		if openErr != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, openErr)
		}
		data, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, readErr)
		}
		gotFiles[f.Name] = string(data)
	}
	if gotFiles["workflows/ci.yml"] != "name: CI\non: push\n" {
		t.Fatalf("workflows/ci.yml = %q", gotFiles["workflows/ci.yml"])
	}
	if gotFiles["workflows/nested/release.yml"] != "name: Release\non: tag\n" {
		t.Fatalf("workflows/nested/release.yml = %q", gotFiles["workflows/nested/release.yml"])
	}
}

func TestBFF_RepoListEndpointsReturnDescriptions(t *testing.T) {
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	reviewSvc := review.NewService(
		review.NewMemoryStore(),
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{BaseURL: authSrv.URL, Client: authSrv.Client()}),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	t.Cleanup(reviewSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	env := &testEnv{
		authSrv:   authSrv,
		reviewSrv: reviewSrv,
		bff:       bff,
		authSvc:   authSvc,
		reviewSvc: reviewSvc,
	}

	aliceCookies, aliceCSRF, aliceID := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := env.authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "stravin-dev",
		DisplayName: "Stravin",
	}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	doJSON := func(method, path, body string) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("Origin", "http://localhost:8080")
			req.Header.Set("X-CSRF-Token", aliceCSRF)
		}
		for _, c := range aliceCookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		return rec
	}

	// Create org repo and personal repo with descriptions.
	if rec := doJSON(http.MethodPost, "/api/v1/orgs/stravin-dev/repos", `{"name":"core","visibility":"public","description":"Initial core engine"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST org repo = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(http.MethodPost, "/api/v1/orgs/alice/repos", `{"name":"dotfiles","visibility":"public","description":"Alice shell configs"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST user repo = %d: %s", rec.Code, rec.Body.String())
	}

	// Update org repo description via PATCH /api/v1/orgs/{org}/repos/{repo}.
	if rec := doJSON(http.MethodPatch, "/api/v1/orgs/stravin-dev/repos/core", `{"description":"Distributed Git engine"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH org repo = %d: %s", rec.Code, rec.Body.String())
	}

	// 1. GET /api/v1/orgs/stravin-dev/repos includes updated description.
	orgRec := doJSON(http.MethodGet, "/api/v1/orgs/stravin-dev/repos", "")
	if orgRec.Code != http.StatusOK {
		t.Fatalf("GET org repos = %d: %s", orgRec.Code, orgRec.Body.String())
	}
	var orgPayload struct {
		Repositories []review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(orgRec.Body.Bytes(), &orgPayload); err != nil {
		t.Fatalf("unmarshal org repos: %v", err)
	}
	if len(orgPayload.Repositories) != 1 || orgPayload.Repositories[0].Description != "Distributed Git engine" {
		t.Fatalf("org repos description mismatch: %+v", orgPayload.Repositories)
	}

	// 2. GET /api/v1/users/alice/repos includes personal repo description.
	userRec := doJSON(http.MethodGet, "/api/v1/users/alice/repos", "")
	if userRec.Code != http.StatusOK {
		t.Fatalf("GET user repos = %d: %s", userRec.Code, userRec.Body.String())
	}
	var userPayload struct {
		Repositories []review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(userRec.Body.Bytes(), &userPayload); err != nil {
		t.Fatalf("unmarshal user repos: %v", err)
	}
	if len(userPayload.Repositories) != 1 || userPayload.Repositories[0].Description != "Alice shell configs" {
		t.Fatalf("user repos description mismatch: %+v", userPayload.Repositories)
	}

	// 3. GET /api/v1/dashboard includes descriptions for both repos.
	dashRec := doJSON(http.MethodGet, "/api/v1/dashboard", "")
	if dashRec.Code != http.StatusOK {
		t.Fatalf("GET dashboard = %d: %s", dashRec.Code, dashRec.Body.String())
	}
	var dashPayload struct {
		Repositories []review.Repository `json:"repositories"`
	}
	if err := json.Unmarshal(dashRec.Body.Bytes(), &dashPayload); err != nil {
		t.Fatalf("unmarshal dashboard: %v", err)
	}
	descs := map[string]string{}
	for _, r := range dashPayload.Repositories {
		descs[r.FullName] = r.Description
	}
	if descs["stravin-dev/core"] != "Distributed Git engine" || descs["alice/dotfiles"] != "Alice shell configs" {
		t.Fatalf("dashboard repo descriptions mismatch: %+v", descs)
	}
}

func TestBFF_ListOrgReposRecursive(t *testing.T) {
	env := newBrowserTestEnv(t, &stubCoreGitData{})
	aliceCookies, _, aliceID := env.createUserAndLogin(t, "acme", "alice", "StrongPass!123")
	bobCookies, _, bobID := env.createUserAndLogin(t, "acme", "bob", "StrongPass!456")

	ctx := tenant.WithTenant(context.Background(), "acme")
	rootOrg, err := env.authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "acme-corp",
		DisplayName: "Acme Corp",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(acme-corp): %v", err)
	}
	engOrg, err := env.authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "eng",
		DisplayName: "Engineering",
		ParentID:    rootOrg.ID,
	})
	if err != nil {
		t.Fatalf("CreateOrganization(eng): %v", err)
	}
	if _, err := env.authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "payments",
		DisplayName: "Payments",
		ParentID:    engOrg.ID,
	}); err != nil {
		t.Fatalf("CreateOrganization(payments): %v", err)
	}
	if _, err := env.authSvc.CreateOrganization(ctx, bobID, auth.CreateOrganizationRequest{
		Slug:        "other-org",
		DisplayName: "Other Org",
	}); err != nil {
		t.Fatalf("CreateOrganization(other-org): %v", err)
	}

	seedRepos := []review.UpsertRepositoryInput{
		{
			OwnerType:   review.RepoOwnerTypeOrg,
			OwnerSlug:   "acme-corp",
			Name:        "platform",
			Description: "Root platform",
			Visibility:  review.RepoVisibilityPublic,
			Languages:   map[string]int64{"Go": 1200},
		},
		{
			OwnerType:   review.RepoOwnerTypeOrg,
			OwnerSlug:   "acme-corp/eng",
			Name:        "gateway",
			Description: "API gateway",
			Visibility:  review.RepoVisibilityPublic,
			Languages:   map[string]int64{"Go": 900},
		},
		{
			OwnerType:   review.RepoOwnerTypeOrg,
			OwnerSlug:   "acme-corp/eng/payments",
			Name:        "ledger",
			Description: "Payments ledger",
			Visibility:  review.RepoVisibilityPrivate,
			Languages:   map[string]int64{"Rust": 2400},
		},
		{
			OwnerType:   review.RepoOwnerTypeOrg,
			OwnerSlug:   "other-org",
			Name:        "unrelated",
			Description: "Unrelated org repo",
			Visibility:  review.RepoVisibilityPublic,
		},
	}
	for _, in := range seedRepos {
		if _, err := env.reviewSvc.UpsertRepository(ctx, in); err != nil {
			t.Fatalf("UpsertRepository(%s/%s): %v", in.OwnerSlug, in.Name, err)
		}
	}

	fetchRepos := func(rawURL string, cookies []*http.Cookie) []review.Repository {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", rawURL, rec.Code, rec.Body.String())
		}
		var payload struct {
			Repositories []review.Repository `json:"repositories"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal %s: %v", rawURL, err)
		}
		return payload.Repositories
	}

	// 1. Default (non-recursive) omits descendant sub-org repositories.
	direct := fetchRepos("/api/v1/orgs/acme-corp/repos", aliceCookies)
	if len(direct) != 1 || direct[0].FullName != "acme-corp/platform" {
		t.Fatalf("default org repos = %+v, want only acme-corp/platform", direct)
	}

	// 2. ?recursive=false also omits descendant sub-org repositories.
	explicitFalse := fetchRepos("/api/v1/orgs/acme-corp/repos?recursive=false", aliceCookies)
	if len(explicitFalse) != 1 || explicitFalse[0].FullName != "acme-corp/platform" {
		t.Fatalf("recursive=false org repos = %+v, want only acme-corp/platform", explicitFalse)
	}

	// 3. ?recursive=true for org owner Alice returns direct + all readable descendant repos with full metadata.
	aliceRecursive := fetchRepos("/api/v1/orgs/acme-corp/repos?recursive=true", aliceCookies)
	if len(aliceRecursive) != 3 {
		t.Fatalf("alice recursive repos count = %d (%+v), want 3", len(aliceRecursive), aliceRecursive)
	}
	byFullName := map[string]review.Repository{}
	for _, r := range aliceRecursive {
		byFullName[r.FullName] = r
	}
	if _, ok := byFullName["other-org/unrelated"]; ok {
		t.Fatalf("recursive org repos leaked unrelated org repo")
	}
	ledger, ok := byFullName["acme-corp/eng/payments/ledger"]
	if !ok {
		t.Fatalf("missing descendant repo acme-corp/eng/payments/ledger in %+v", byFullName)
	}
	if ledger.OwnerSlug != "acme-corp/eng/payments" || ledger.Description != "Payments ledger" || ledger.Visibility != review.RepoVisibilityPrivate || ledger.Languages["Rust"] != 2400 {
		t.Fatalf("descendant repo metadata mismatch: %+v", ledger)
	}

	// 4. ?recursive=true enforces read RBAC: non-member Bob & anonymous omit private descendant repo.
	for name, cookies := range map[string][]*http.Cookie{
		"non-member Bob": bobCookies,
		"anonymous":      nil,
	} {
		got := fetchRepos("/api/v1/orgs/acme-corp/repos?recursive=true", cookies)
		if len(got) != 2 {
			t.Fatalf("%s recursive repos count = %d (%+v), want 2 public repos", name, len(got), got)
		}
		for _, r := range got {
			if r.Name == "ledger" {
				t.Fatalf("%s recursive repos leaked private descendant repo", name)
			}
		}
	}

	// 5. Sub-org recursive listing scopes to that sub-org subtree only.
	engRecursive := fetchRepos("/api/v1/orgs/acme-corp%2Feng/repos?recursive=true", aliceCookies)
	if len(engRecursive) != 2 {
		t.Fatalf("sub-org recursive repos count = %d (%+v), want 2", len(engRecursive), engRecursive)
	}
	for _, r := range engRecursive {
		if r.FullName == "acme-corp/platform" {
			t.Fatalf("sub-org recursive listing leaked parent org repo")
		}
	}
}
