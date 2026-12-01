package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/index"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

func TestParseSearchQuery(t *testing.T) {
	t.Parallel()

	parsed := web.ParseSearchQuery(`repo:acme/platform/api org:acme lang:Go path:"internal/web" branch:refs/heads/main state:OPEN status:success type:pull_requests NewHandler "auth middleware"`, "")
	if parsed.Repo != "acme/platform/api" {
		t.Fatalf("expected repo acme/platform/api, got %q", parsed.Repo)
	}
	if parsed.Org != "acme" {
		t.Fatalf("expected org acme, got %q", parsed.Org)
	}
	if parsed.Lang != "go" {
		t.Fatalf("expected lang go, got %q", parsed.Lang)
	}
	if parsed.Path != "internal/web" {
		t.Fatalf("expected path internal/web, got %q", parsed.Path)
	}
	if parsed.Branch != "main" {
		t.Fatalf("expected branch main, got %q", parsed.Branch)
	}
	if parsed.State != "open" {
		t.Fatalf("expected state open, got %q", parsed.State)
	}
	if parsed.Status != "passed" {
		t.Fatalf("expected status passed, got %q", parsed.Status)
	}
	if parsed.Type != "prs" {
		t.Fatalf("expected type prs, got %q", parsed.Type)
	}
	if parsed.Text != "NewHandler auth middleware" {
		t.Fatalf("expected text %q, got %q", "NewHandler auth middleware", parsed.Text)
	}

	// Explicit type fallback when inline type: is absent
	p2 := web.ParseSearchQuery("repo:acme/sdk hello", "actions")
	if p2.Type != "actions" {
		t.Fatalf("expected explicit type actions, got %q", p2.Type)
	}
}

func TestUnifiedSearchRBACAndMultiCategory(t *testing.T) {
	t.Parallel()

	const tid = "default"
	ctx := tenant.WithTenant(context.Background(), tid)

	// 1. Wire stravin-auth
	authSvc, err := auth.NewService(auth.ServiceConfig{
		Store: auth.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authSrv.Close()

	alice, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@stravin.dev",
		Password: "alice-password-1234",
	})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	aliceLogin, err := authSvc.LoginWithPassword(ctx, "alice", "alice-password-1234", time.Hour)
	if err != nil {
		t.Fatalf("login alice: %v", err)
	}

	if _, err := authSvc.CreatePrincipal(ctx, auth.CreatePrincipalRequest{
		Username: "bob",
		Email:    "bob@stravin.dev",
		Password: "bob-password-1234",
	}); err != nil {
		t.Fatalf("create bob: %v", err)
	}
	bobLogin, err := authSvc.LoginWithPassword(ctx, "bob", "bob-password-1234", time.Hour)
	if err != nil {
		t.Fatalf("login bob: %v", err)
	}

	if _, err := authSvc.CreateOrganization(ctx, alice.ID, auth.CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Engineering",
		Description: "Unified search test org",
	}); err != nil {
		t.Fatalf("create acme org: %v", err)
	}
	// Grant alice read/admin on acme/private-core (bob has NO access).
	if _, err := authSvc.SetRoleBinding(ctx, alice.ID, "acme/private-core", auth.RoleAdmin); err != nil {
		t.Fatalf("bind alice role: %v", err)
	}

	// 2. Wire stravin-review with stub gitdata
	gitData := &stubCoreGitData{
		refs: &review.ListRefsResponse{
			DefaultBranch: "main",
			HeadOID:       "1111111111111111111111111111111111111111",
			BranchCount:   1,
			Refs:          []review.RefEntry{{Name: "refs/heads/main", ShortName: "main", Kind: "branch", TargetOID: "1111111111111111111111111111111111111111", IsDefault: true}},
		},
		log: &review.GetCommitLogResponse{
			TotalCommits: 1,
			Commits: []review.CommitEntry{
				{
					OID:           "1111111111111111111111111111111111111111",
					ShortOID:      "1111111",
					AuthorName:    "Alice",
					AuthorEmail:   "alice@stravin.dev",
					AuthorTime:    time.Now().UTC().Format(time.RFC3339),
					CommitterName: "Alice",
					CommitterTime: time.Now().UTC().Format(time.RFC3339),
					Subject:       "feat(search): implement alpha indexer",
				},
			},
		},
	}
	reviewSvc := review.NewService(review.NewMemoryStore(), review.WithGitDataClient(gitData))
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc))
	defer reviewSrv.Close()

	pubRepo, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "acme",
		Name:          "public-sdk",
		Description:   "Alpha public SDK",
		Visibility:    review.RepoVisibilityPublic,
		DefaultBranch: "main",
		Languages:     map[string]int64{"Go": 12000},
	})
	if err != nil {
		t.Fatalf("upsert pubRepo: %v", err)
	}
	privRepo, err := reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "acme",
		Name:          "private-core",
		Description:   "Alpha secret core engine",
		Visibility:    review.RepoVisibilityPrivate,
		DefaultBranch: "main",
		Languages:     map[string]int64{"Go": 50000},
	})
	if err != nil {
		t.Fatalf("upsert privRepo: %v", err)
	}

	if _, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        pubRepo.FullName,
		Title:         "feat(sdk): add alpha client",
		Description:   "Public PR description",
		AuthorID:      alice.ID,
		SourceBranch:  "feat/alpha",
		TargetBranch:  "main",
		HeadCommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		BaseCommitOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}); err != nil {
		t.Fatalf("create public PR: %v", err)
	}
	if _, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        privRepo.FullName,
		Title:         "feat(core): add alpha secret vault",
		Description:   "Private PR description",
		AuthorID:      alice.ID,
		SourceBranch:  "feat/secret-alpha",
		TargetBranch:  "main",
		HeadCommitOID: "cccccccccccccccccccccccccccccccccccccccc",
		BaseCommitOID: "dddddddddddddddddddddddddddddddddddddddd",
	}); err != nil {
		t.Fatalf("create private PR: %v", err)
	}

	// 3. Wire stravin-run (no upstream RBAC checker so we specifically verify BFF fail-closed filtering)
	runSvc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(runSvc))
	defer runSrv.Close()

	if _, _, err := runSvc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       pubRepo.FullName,
		WorkflowPath: ".stravin/workflows/ci.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    "1111111111111111111111111111111111111111",
		TreeOID:      "2222222222222222222222222222222222222222",
		ActorID:      alice.ID,
		ActorName:    "alice",
		CommitTitle:  "feat: alpha public build",
		Spec: workflow.WorkflowIR{
			Name: "Alpha Public CI",
			Jobs: []workflow.JobIR{{ID: "test", Name: "Test", RunsOn: []string{"hosted-default"}}},
		},
	}); err != nil {
		t.Fatalf("create public run: %v", err)
	}
	if _, _, err := runSvc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       privRepo.FullName,
		WorkflowPath: ".stravin/workflows/secret.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    "3333333333333333333333333333333333333333",
		TreeOID:      "4444444444444444444444444444444444444444",
		ActorID:      alice.ID,
		ActorName:    "alice",
		CommitTitle:  "feat: alpha private deploy",
		Spec: workflow.WorkflowIR{
			Name: "Alpha Private CI",
			Jobs: []workflow.JobIR{{ID: "deploy", Name: "Deploy", RunsOn: []string{"hosted-default"}}},
		},
	}); err != nil {
		t.Fatalf("create private run: %v", err)
	}

	// 4. Wire stravin-index
	indexEngine := index.NewEngine()
	if _, err := indexEngine.Reindex(ctx, index.ReindexRequest{
		RepoID:    pubRepo.FullName,
		RefName:   "refs/heads/main",
		CommitOID: "1111111111111111111111111111111111111111",
		Files: []index.FileChange{
			{Path: "pkg/sdk/alpha.go", Content: "package sdk\nfunc AlphaPublic() string { return \"ok\" }\n"},
		},
	}); err != nil {
		t.Fatalf("reindex pubRepo: %v", err)
	}
	if _, err := indexEngine.Reindex(ctx, index.ReindexRequest{
		RepoID:    privRepo.FullName,
		RefName:   "refs/heads/main",
		CommitOID: "3333333333333333333333333333333333333333",
		Files: []index.FileChange{
			{Path: "internal/vault/alpha.go", Content: "package vault\nfunc AlphaPrivateSecret() string { return \"secret\" }\n"},
		},
	}); err != nil {
		t.Fatalf("reindex privRepo: %v", err)
	}
	indexSrv := httptest.NewServer(index.NewHandler(indexEngine))
	defer indexSrv.Close()

	// 5. Wire stravin-web BFF
	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		RunUpstreamURL:    runSrv.URL,
		IndexUpstreamURL:  indexSrv.URL,
		DefaultTenantID:   tid,
	})
	if err != nil {
		t.Fatalf("new web handler: %v", err)
	}

	doSearch := func(query string, sessionCookie string) web.UnifiedSearchResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/search?"+query, nil)
		if sessionCookie != "" {
			req.AddCookie(&http.Cookie{Name: web.SessionCookieName, Value: sessionCookie})
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/search?%s returned %d: %s", query, rec.Code, rec.Body.String())
		}
		var out web.UnifiedSearchResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode search response: %v", err)
		}
		return out
	}

	// Case A: Anonymous caller searching "alpha" sees ONLY public-sdk across all categories, NEVER private-core.
	anonRes := doSearch("q=alpha", "")
	if anonRes.Counts.Repositories != 1 || anonRes.Repositories[0].FullName != "acme/public-sdk" {
		t.Fatalf("anon repos leaked or missing: %+v", anonRes.Repositories)
	}
	if anonRes.Counts.Code != 1 || anonRes.Code[0].RepoID != "acme/public-sdk" {
		t.Fatalf("anon code hits leaked or missing: %+v", anonRes.Code)
	}
	if anonRes.Counts.PullRequests != 1 || anonRes.PullRequests[0].RepoFullName != "acme/public-sdk" {
		t.Fatalf("anon PRs leaked or missing: %+v", anonRes.PullRequests)
	}
	if anonRes.Counts.Actions != 1 || anonRes.Actions[0].RepoID != "acme/public-sdk" {
		t.Fatalf("anon actions leaked or missing: %+v", anonRes.Actions)
	}
	if anonRes.Counts.Commits != 1 || anonRes.Commits[0].RepoFullName != "acme/public-sdk" {
		t.Fatalf("anon commits leaked or missing: %+v", anonRes.Commits)
	}

	// Case B: Anonymous caller explicitly scoping to repo:acme/private-core gets 0 results (fail-closed).
	anonPriv := doSearch("q=repo:acme/private-core+alpha", "")
	if anonPriv.Counts.Repositories != 0 || anonPriv.Counts.Code != 0 || anonPriv.Counts.PullRequests != 0 || anonPriv.Counts.Actions != 0 || anonPriv.Counts.Commits != 0 {
		t.Fatalf("anon explicit private repo query leaked data: %+v", anonPriv.Counts)
	}

	// Case C: Authenticated unauthorized user (bob) NEVER sees private-core even with explicit repo:acme/private-core.
	bobRes := doSearch("q=alpha", bobLogin.SessionSecret)
	for _, r := range bobRes.Repositories {
		if r.FullName == "acme/private-core" {
			t.Fatalf("bob saw private-core in repositories")
		}
	}
	for _, h := range bobRes.Code {
		if h.RepoID == "acme/private-core" {
			t.Fatalf("bob saw private-core in code hits")
		}
	}
	for _, pr := range bobRes.PullRequests {
		if pr.RepoFullName == "acme/private-core" {
			t.Fatalf("bob saw private-core in pull requests")
		}
	}
	for _, runItem := range bobRes.Actions {
		if runItem.RepoID == "acme/private-core" {
			t.Fatalf("bob saw private-core in actions runs")
		}
	}
	bobPriv := doSearch("q=repo:acme/private-core+alpha", bobLogin.SessionSecret)
	if bobPriv.Counts.Repositories != 0 || bobPriv.Counts.Code != 0 || bobPriv.Counts.PullRequests != 0 || bobPriv.Counts.Actions != 0 {
		t.Fatalf("bob explicit private repo query leaked data: %+v", bobPriv.Counts)
	}

	// Case D: Authenticated authorized user (alice) sees BOTH public-sdk and private-core.
	aliceRes := doSearch("q=alpha", aliceLogin.SessionSecret)
	if aliceRes.Counts.Repositories != 2 {
		t.Fatalf("alice expected 2 repos, got %d", aliceRes.Counts.Repositories)
	}
	if aliceRes.Counts.Code != 2 {
		t.Fatalf("alice expected 2 code hits, got %d", aliceRes.Counts.Code)
	}
	if aliceRes.Counts.PullRequests != 2 {
		t.Fatalf("alice expected 2 PRs, got %d", aliceRes.Counts.PullRequests)
	}
	if aliceRes.Counts.Actions != 2 {
		t.Fatalf("alice expected 2 actions runs, got %d", aliceRes.Counts.Actions)
	}

	// Case E: Qualifier filtering for alice (repo:acme/private-core + path:internal/vault)
	aliceScoped := doSearch("q=repo:acme/private-core+path:internal/vault+alpha", aliceLogin.SessionSecret)
	if aliceScoped.Counts.Code != 1 || aliceScoped.Code[0].Path != "internal/vault/alpha.go" {
		t.Fatalf("expected 1 scoped code hit in internal/vault/alpha.go, got %+v", aliceScoped.Code)
	}
	if aliceScoped.Counts.Organizations != 0 || aliceScoped.Counts.Users != 0 {
		t.Fatalf("repo-scoped search should omit orgs/users, got orgs=%d users=%d", aliceScoped.Counts.Organizations, aliceScoped.Counts.Users)
	}

	// Case F: Org & user matching
	orgUserRes := doSearch("q=acme", "")
	if orgUserRes.Counts.Organizations != 1 || orgUserRes.Organizations[0].Slug != "acme" {
		t.Fatalf("expected acme org match, got %+v", orgUserRes.Organizations)
	}
	userRes := doSearch("q=alice", "")
	if userRes.Counts.Users != 1 || userRes.Users[0].Username != "alice" {
		t.Fatalf("expected alice user match, got %+v", userRes.Users)
	}

	// Case G: Invalid session cookie fails closed (no private data leaked)
	badCookieRes := doSearch("q=alpha", "invalid-session-token")
	if badCookieRes.Counts.Repositories != 1 || badCookieRes.Repositories[0].FullName != "acme/public-sdk" {
		t.Fatalf("invalid cookie leaked private data: %+v", badCookieRes.Repositories)
	}

	// Case H: Empty query returns 200 with empty arrays
	emptyRes := doSearch("q=", aliceLogin.SessionSecret)
	if emptyRes.Counts.Repositories != 0 || emptyRes.Counts.Code != 0 {
		t.Fatalf("empty query should return 0 results, got %+v", emptyRes.Counts)
	}

	// Case I: SPA serves 200 HTML for /search?q=...&type=code
	spaReq := httptest.NewRequest(http.MethodGet, "/search?q=repo:acme/public-sdk+alpha&type=code", nil)
	spaRec := httptest.NewRecorder()
	bff.ServeHTTP(spaRec, spaReq)
	if spaRec.Code != http.StatusOK || !strings.Contains(spaRec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected 200 text/html for /search SPA route, got %d %q", spaRec.Code, spaRec.Header().Get("Content-Type"))
	}
}
