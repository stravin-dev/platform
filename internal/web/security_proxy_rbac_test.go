package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/internal/index"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/internal/webhooks"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

func TestSecurity_BFFProxyAllowlistsAndCrossUserRepoRBAC(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())

	reviewSvc := review.NewService(review.NewMemoryStore())
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

	gateSvc := gate.NewService(gate.NewMemoryStore())
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	webhooksSvc, err := webhooks.NewService(webhooks.NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	webhooksSrv := httptest.NewServer(webhooks.NewHandler(webhooksSvc, webhooks.WithRBACChecker(checker)))
	t.Cleanup(webhooksSrv.Close)

	runSvc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(runSvc, run.WithRBACChecker(checker)))
	t.Cleanup(runSrv.Close)

	indexEngine := index.NewEngine()
	if _, err := indexEngine.Reindex(ctx, index.ReindexRequest{
		RepoID: "secret-repo", RefName: "refs/heads/main", CommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Files: []index.FileChange{{Path: "secret.go", Content: "package secret\nconst APIKey = \"top-secret-token\"\n"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := indexEngine.Reindex(ctx, index.ReindexRequest{
		RepoID: "shared-repo", RefName: "refs/heads/main", CommitOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Files: []index.FileChange{{Path: "shared.go", Content: "package shared\nconst APIKey = \"shared-token\"\n"}},
	}); err != nil {
		t.Fatal(err)
	}
	indexSrv := httptest.NewServer(index.NewHandler(indexEngine, index.WithRBACChecker(checker)))
	t.Cleanup(indexSrv.Close)

	oid := "0123456789abcdef0123456789abcdef01234567"
	blobs := &stubBlobFetcher{
		blobs: map[string][]byte{
			"acme/secret-repo/" + oid: []byte("top-secret-blob"),
		},
	}

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:     authSrv.URL,
		ReviewUpstreamURL:   reviewSrv.URL,
		GateUpstreamURL:     gateSrv.URL,
		WebhooksUpstreamURL: webhooksSrv.URL,
		RunUpstreamURL:      runSrv.URL,
		IndexUpstreamURL:    indexSrv.URL,
		AllowedOrigins:      []string{"http://localhost:8080"},
		DefaultTenantID:     "acme",
		BlobFetcher:         blobs,
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	aliceCookies, aliceCSRF, aliceID := env.createUserAndLogin(t, "acme", "alice", "alice-strong-pass")
	bobCookies, bobCSRF, bobID := env.createUserAndLogin(t, "acme", "bob", "bob-strong-pass")

	// Alice owns secret-repo; Bob has access ONLY to shared-repo.
	if _, err := authSvc.SetRoleBinding(ctx, aliceID, "secret-repo", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, bobID, "shared-repo", auth.RoleRead); err != nil {
		t.Fatal(err)
	}

	// Seed resources in secret-repo as Alice.
	pr, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID: "secret-repo", Title: "Secret PR", SourceBranch: "feat", TargetBranch: "main",
		HeadCommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		BaseCommitOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ObjectFormat:  "sha1",
	})
	if err != nil {
		t.Fatal(err)
	}
	wfRun, _, err := runSvc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID: "secret-repo", WorkflowPath: ".stravin/ci.yml", TriggerEvent: "push", RefName: "refs/heads/main",
		CommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Spec: workflow.WorkflowIR{
			Name: "ci",
			Jobs: []workflow.JobIR{{ID: "test", Name: "test", Steps: []workflow.StepIR{{Name: "run", Run: "echo ok"}}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	epRes, err := webhooksSvc.CreateEndpoint(ctx, webhooks.CreateEndpointInput{
		RepoID: "secret-repo", URL: "https://example.com/hook", Events: []string{"push"},
	})
	if err != nil {
		t.Fatal(err)
	}

	sendAs := func(cookies []*http.Cookie, csrf, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. Cross-user same-tenant private-repo access denied (403/404) for Bob across all services + handleGetBlob.
	crossUserCases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"handleGetBlob", http.MethodGet, "/api/v1/repos/acme/secret-repo/blobs/" + oid, ""},
		{"review get PR", http.MethodGet, "/api/v1/review/repos/secret-repo/pulls/" + pr.ID, ""},
		{"review get PR diff", http.MethodGet, "/api/v1/review/repos/secret-repo/pulls/" + pr.ID + "/diff", ""},
		{"review open PR", http.MethodPost, "/api/v1/review/repos/secret-repo/pulls", `{"title":"pwn"}`},
		{"review merge PR", http.MethodPost, "/api/v1/review/repos/secret-repo/pulls/" + pr.ID + "/merge", `{}`},
		{"index search explicit private repo", http.MethodGet, "/api/v1/index/search?q=APIKey&repo_id=secret-repo", ""},
		{"index hover private repo", http.MethodGet, "/api/v1/index/hover?repo_id=secret-repo&path=secret.go", ""},
		{"index status private repo", http.MethodGet, "/api/v1/index/repos/secret-repo/status", ""},
		{"gate list policies", http.MethodGet, "/api/v1/gate/repos/secret-repo/policies", ""},
		{"gate set policy", http.MethodPut, "/api/v1/gate/repos/secret-repo/policies", `{"branch_pattern":"main"}`},
		{"gate enqueue PR", http.MethodPost, "/api/v1/gate/queues/entries", `{"repo_id":"secret-repo","pr_id":"1"}`},
		{"webhooks list", http.MethodGet, "/api/v1/webhooks/endpoints?repo_id=secret-repo", ""},
		{"webhooks create", http.MethodPost, "/api/v1/webhooks/endpoints", `{"repo_id":"secret-repo","url":"https://evil.example/hook"}`},
		{"webhooks delete by id", http.MethodDelete, "/api/v1/webhooks/endpoints/" + epRes.Endpoint.ID, ""},
		{"run list", http.MethodGet, "/api/v1/run/runs?repo_id=secret-repo", ""},
		{"run create", http.MethodPost, "/api/v1/run/runs", `{"repo_id":"secret-repo","workflow_name":"ci"}`},
		{"run get by id", http.MethodGet, "/api/v1/run/runs/" + wfRun.ID, ""},
		{"run cancel by id", http.MethodPost, "/api/v1/run/runs/" + wfRun.ID + "/cancel", `{}`},
	}
	for _, tc := range crossUserCases {
		t.Run("bob_denied_"+tc.name, func(t *testing.T) {
			rec := sendAs(bobCookies, bobCSRF, tc.method, tc.path, tc.body)
			if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s: got %d (%s), want 403 or 404", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}

	// 2. Tenant-wide /api/v1/index/search filters out unauthorized secret-repo hits, keeping shared-repo hits.
	searchRec := sendAs(bobCookies, bobCSRF, http.MethodGet, "/api/v1/index/search?q=APIKey", "")
	if searchRec.Code != http.StatusOK {
		t.Fatalf("bob tenant-wide search status = %d: %s", searchRec.Code, searchRec.Body.String())
	}
	var searchOut struct {
		Hits []struct {
			RepoID string `json:"repo_id"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(searchRec.Body.Bytes(), &searchOut); err != nil {
		t.Fatal(err)
	}
	if len(searchOut.Hits) != 1 || searchOut.Hits[0].RepoID != "shared-repo" {
		t.Fatalf("expected only shared-repo hit for bob, got %+v", searchOut.Hits)
	}

	// 3. Internal control-plane endpoints are ALWAYS blocked (403) at the BFF even for authenticated repo admins (Alice).
	internalBlockedCases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"auth sts exchange", http.MethodPost, "/api/v1/auth/sts/exchange", `{}`},
		{"auth jwks rotate", http.MethodPost, "/api/v1/auth/jwks/rotate", `{}`},
		{"auth rbac check", http.MethodPost, "/api/v1/auth/rbac/check", `{}`},
		{"auth rbac filter", http.MethodPost, "/api/v1/auth/rbac/filter", `{}`},
		{"auth rbac bindings", http.MethodPut, "/api/v1/auth/rbac/bindings", `{}`},
		{"auth ssh resolve", http.MethodPost, "/api/v1/auth/ssh/resolve", `{}`},
		{"auth pats verify", http.MethodPost, "/api/v1/auth/pats/verify", `{}`},
		{"auth sessions verify", http.MethodPost, "/api/v1/auth/sessions/verify", `{}`},
		{"auth scim users", http.MethodGet, "/api/v1/auth/scim/v2/Users", ""},
		{"auth revoke principal", http.MethodPost, "/api/v1/auth/principals/" + bobID + "/revoke", `{}`},
		{"auth revoke jti", http.MethodPost, "/api/v1/auth/tokens/revoke", `{}`},
		{"review cascade delete org repos", http.MethodDelete, "/api/v1/review/orgs/acme/repos", ""},
		{"review catalog upsert", http.MethodPut, "/api/v1/review/catalog/repos/acme/secret-repo", `{}`},
		{"review raw blob", http.MethodGet, "/api/v1/review/repos/secret-repo/blobs/" + oid, ""},
		{"run claim lease", http.MethodPost, "/api/v1/run/runner/leases", `{}`},
		{"run loopback blob", http.MethodGet, "/api/v1/run/blobs/download", ""},
		{"gate record verdict", http.MethodPost, "/api/v1/gate/verdicts", `{}`},
		{"index reindex", http.MethodPost, "/api/v1/index/repos/secret-repo/reindex", `{}`},
	}
	for _, tc := range internalBlockedCases {
		t.Run("internal_blocked_"+tc.name, func(t *testing.T) {
			rec := sendAs(aliceCookies, aliceCSRF, tc.method, tc.path, tc.body)
			if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s: got %d (%s), want 403 or 404", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}

	// 4. Alice (repo admin) succeeds on her own secret-repo across handleGetBlob and proxied services,
	//    and can manage her own PATs through the BFF (proving Bearer session forwarding works).
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/repos/acme/secret-repo/blobs/"+oid, ""); rec.Code != http.StatusOK {
		t.Fatalf("alice handleGetBlob: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/review/repos/secret-repo/pulls/"+pr.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("alice review get PR: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/run/runs/"+wfRun.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("alice run get: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/webhooks/endpoints?repo_id=secret-repo", ""); rec.Code != http.StatusOK {
		t.Fatalf("alice webhooks list: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/auth/pats", `{"name":"my-pat","scopes":["git:read"]}`); rec.Code != http.StatusCreated {
		t.Fatalf("alice create own PAT via BFF: got %d: %s", rec.Code, rec.Body.String())
	}
	// Bob cannot create a PAT for Alice through the BFF either.
	if rec := sendAs(bobCookies, bobCSRF, http.MethodPost, "/api/v1/auth/pats", `{"principal_id":"`+aliceID+`","name":"hijack","scopes":["git:read"]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("bob create PAT for alice via BFF: got %d, want 403", rec.Code)
	}
}

func TestOrgRepoCreatorAccessAndOutsiderDenied_Issue109(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())

	reviewSvc := review.NewService(review.NewMemoryStore())
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

	gateSvc := gate.NewService(gate.NewMemoryStore())
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	webhooksSvc, err := webhooks.NewService(webhooks.NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	webhooksSrv := httptest.NewServer(webhooks.NewHandler(webhooksSvc, webhooks.WithRBACChecker(checker)))
	t.Cleanup(webhooksSrv.Close)

	runSvc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(runSvc, run.WithRBACChecker(checker)))
	t.Cleanup(runSrv.Close)

	indexEngine := index.NewEngine()
	for _, repoID := range []string{"hello/bar", "hello/world/bar"} {
		if _, err := indexEngine.Reindex(ctx, index.ReindexRequest{
			RepoID:    repoID,
			RefName:   "refs/heads/main",
			CommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Files:     []index.FileChange{{Path: "main.go", Content: "package main\nconst Token = \"org-secret\"\n"}},
		}); err != nil {
			t.Fatalf("reindex %s: %v", repoID, err)
		}
	}
	indexSrv := httptest.NewServer(index.NewHandler(indexEngine, index.WithRBACChecker(checker)))
	t.Cleanup(indexSrv.Close)

	oid := "0123456789abcdef0123456789abcdef01234567"
	blobs := &stubBlobFetcher{
		blobs: map[string][]byte{
			"acme/hello/bar/" + oid:       []byte("hello-bar-blob"),
			"acme/hello/world/bar/" + oid: []byte("hello-world-bar-blob"),
		},
	}

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:     authSrv.URL,
		ReviewUpstreamURL:   reviewSrv.URL,
		GateUpstreamURL:     gateSrv.URL,
		WebhooksUpstreamURL: webhooksSrv.URL,
		RunUpstreamURL:      runSrv.URL,
		IndexUpstreamURL:    indexSrv.URL,
		AllowedOrigins:      []string{"http://localhost:8080"},
		DefaultTenantID:     "acme",
		BlobFetcher:         blobs,
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	aliceCookies, aliceCSRF, aliceID := env.createUserAndLogin(t, "acme", "alice", "alice-strong-pass")
	bobCookies, bobCSRF, _ := env.createUserAndLogin(t, "acme", "bob", "bob-strong-pass")
	eveCookies, eveCSRF, _ := env.createUserAndLogin(t, "other", "eve", "eve-strong-pass")

	// Alice creates top-level org "hello" and nested sub-org "hello/world".
	helloOrg, err := authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "hello",
		DisplayName: "Hello Org",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(hello): %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "world",
		DisplayName: "World Sub-Org",
		ParentID:    helloOrg.ID,
	}); err != nil {
		t.Fatalf("CreateOrganization(hello/world): %v", err)
	}

	sendAs := func(cookies []*http.Cookie, csrf, method, rawURL, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, rawURL, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	metaFetcher, err := web.NewHTTPReviewMetaFetcher(reviewSrv.URL, reviewSrv.Client())
	if err != nil {
		t.Fatal(err)
	}

	for _, repoID := range []string{"hello/bar", "hello/world/bar"} {
		t.Run(repoID, func(t *testing.T) {
			escapedRepo := url.PathEscape(repoID)
			queryRepo := url.QueryEscape(repoID)

			// 1. Pull Requests tab (stravin-review): list, open, get, blob, and OG metadata.
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/review/repos/"+escapedRepo+"/pulls?state=OPEN", ""); rec.Code != http.StatusOK {
				t.Fatalf("alice list PRs: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			openBody := `{"title":"Org PR","description":"desc","author_id":"` + aliceID + `","source_branch":"feat","target_branch":"main","head_commit_oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","base_commit_oid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","object_format":"sha1"}`
			openRec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/review/repos/"+escapedRepo+"/pulls", openBody)
			if openRec.Code != http.StatusCreated {
				t.Fatalf("alice open PR: got %d (%s), want 201", openRec.Code, openRec.Body.String())
			}
			var createdPR struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(openRec.Body.Bytes(), &createdPR); err != nil || createdPR.ID == "" {
				t.Fatalf("decode created PR: err=%v body=%s", err, openRec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/review/repos/"+escapedRepo+"/pulls/"+createdPR.ID, ""); rec.Code != http.StatusOK {
				t.Fatalf("alice get PR: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/repos/acme/"+escapedRepo+"/blobs/"+oid, ""); rec.Code != http.StatusOK {
				t.Fatalf("alice get blob: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			if meta, err := metaFetcher.GetPRMetadata(ctx, "acme", aliceID, repoID, createdPR.ID); err != nil || meta == nil || meta.Title != "Org PR" {
				t.Fatalf("GetPRMetadata(%s): got (%+v, %v), want Org PR", repoID, meta, err)
			}

			// 2. Actions tab (stravin-run): list runs, create run.
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/run/runs?repo_id="+queryRepo, ""); rec.Code != http.StatusOK {
				t.Fatalf("alice list runs: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			runBody := `{"repo_id":"` + repoID + `","workflow_path":".stravin/ci.yml","trigger_event":"push","ref_name":"refs/heads/main","commit_oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","spec":{"name":"ci","jobs":[{"id":"test","name":"test","steps":[{"name":"run","run":"echo ok"}]}]}}`
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/run/runs", runBody); rec.Code != http.StatusCreated {
				t.Fatalf("alice create run: got %d (%s), want 201", rec.Code, rec.Body.String())
			}

			// 3. Settings tab (stravin-gate policies + stravin-webhooks endpoints).
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/gate/repos/"+escapedRepo+"/policies", ""); rec.Code != http.StatusOK {
				t.Fatalf("alice list branch policies: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			policyBody := `{"branch_pattern":"main","required_approvals":1,"merge_queue_enabled":true}`
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPut, "/api/v1/gate/repos/"+escapedRepo+"/policies", policyBody); rec.Code != http.StatusOK {
				t.Fatalf("alice put branch policy: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/webhooks/endpoints?repo_id="+queryRepo, ""); rec.Code != http.StatusOK {
				t.Fatalf("alice list webhooks: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			hookBody := `{"repo_id":"` + repoID + `","url":"https://example.com/hook","events":["push"]}`
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/webhooks/endpoints", hookBody); rec.Code != http.StatusCreated {
				t.Fatalf("alice create webhook: got %d (%s), want 201", rec.Code, rec.Body.String())
			}

			// 4. Merge Queue tab (stravin-gate): get queue, resume queue.
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/gate/repos/"+escapedRepo+"/queues/main", ""); rec.Code != http.StatusOK {
				t.Fatalf("alice get queue: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/gate/repos/"+escapedRepo+"/queues/main/resume", `{}`); rec.Code != http.StatusOK {
				t.Fatalf("alice resume queue: got %d (%s), want 200", rec.Code, rec.Body.String())
			}

			// 5. Code Search tab (stravin-index): search + status.
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/index/search?q=Token&repo_id="+queryRepo, ""); rec.Code != http.StatusOK {
				t.Fatalf("alice search code: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/index/repos/"+escapedRepo+"/status?ref=refs/heads/main", ""); rec.Code != http.StatusOK {
				t.Fatalf("alice index status: got %d (%s), want 200", rec.Code, rec.Body.String())
			}

			// 6. Security invariant: same-tenant outsider (Bob) and cross-tenant user (Eve) MUST be denied (403).
			deniedChecks := []struct {
				name   string
				method string
				path   string
				body   string
			}{
				{"list PRs", http.MethodGet, "/api/v1/review/repos/" + escapedRepo + "/pulls?state=OPEN", ""},
				{"get PR", http.MethodGet, "/api/v1/review/repos/" + escapedRepo + "/pulls/" + createdPR.ID, ""},
				{"open PR", http.MethodPost, "/api/v1/review/repos/" + escapedRepo + "/pulls", openBody},
				{"get blob", http.MethodGet, "/api/v1/repos/acme/" + escapedRepo + "/blobs/" + oid, ""},
				{"list runs", http.MethodGet, "/api/v1/run/runs?repo_id=" + queryRepo, ""},
				{"create run", http.MethodPost, "/api/v1/run/runs", runBody},
				{"get queue", http.MethodGet, "/api/v1/gate/repos/" + escapedRepo + "/queues/main", ""},
				{"search code", http.MethodGet, "/api/v1/index/search?q=Token&repo_id=" + queryRepo, ""},
				{"index status", http.MethodGet, "/api/v1/index/repos/" + escapedRepo + "/status?ref=refs/heads/main", ""},
				{"list policies", http.MethodGet, "/api/v1/gate/repos/" + escapedRepo + "/policies", ""},
				{"list webhooks", http.MethodGet, "/api/v1/webhooks/endpoints?repo_id=" + queryRepo, ""},
			}
			for _, dc := range deniedChecks {
				if rec := sendAs(bobCookies, bobCSRF, dc.method, dc.path, dc.body); rec.Code != http.StatusForbidden {
					t.Fatalf("outsider bob %s (%s): got %d (%s), want 403", dc.name, dc.path, rec.Code, rec.Body.String())
				}
				if rec := sendAs(eveCookies, eveCSRF, dc.method, dc.path, dc.body); rec.Code != http.StatusForbidden {
					t.Fatalf("cross-tenant eve %s (%s): got %d (%s), want 403", dc.name, dc.path, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

func TestSecurity117_BFFGateEnqueueRequiresMaintainerAndAdminForEmergency(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	defer authSrv.Close()

	gateUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"qe_1"}`))
	}))
	defer gateUpstream.Close()

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		GateUpstreamURL: gateUpstream.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	writerCookies, writerCSRF, writerID := env.createUserAndLogin(t, "acme", "writer", "writer-passphrase-123")
	maintCookies, maintCSRF, maintID := env.createUserAndLogin(t, "acme", "maint", "maint-passphrase-123")
	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "admin", "admin-passphrase-123")

	if _, err := authSvc.SetRoleBinding(ctx, writerID, "core", auth.RoleWrite); err != nil {
		t.Fatalf("SetRoleBinding writer: %v", err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, maintID, "core", auth.RoleMaintainer); err != nil {
		t.Fatalf("SetRoleBinding maint: %v", err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, adminID, "core", auth.RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding admin: %v", err)
	}

	post := func(cookies []*http.Cookie, csrf, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/gate/queues/entries", strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set(web.CSRFHeaderName, csrf)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	normalBody := `{"repo_id":"core","target_branch":"main","pull_request_id":"pr_1","head_commit_oid":"oid_1","priority":"normal"}`
	emergencyBody := `{"repo_id":"core","target_branch":"main","pull_request_id":"pr_1","head_commit_oid":"oid_1","priority":"emergency"}`

	if rec := post(writerCookies, writerCSRF, normalBody); rec.Code != http.StatusForbidden {
		t.Fatalf("RoleWrite enqueue normal: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := post(maintCookies, maintCSRF, normalBody); rec.Code != http.StatusCreated {
		t.Fatalf("RoleMaintainer enqueue normal: got %d (%s), want 201", rec.Code, rec.Body.String())
	}
	if rec := post(maintCookies, maintCSRF, emergencyBody); rec.Code != http.StatusForbidden {
		t.Fatalf("RoleMaintainer enqueue emergency: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if rec := post(adminCookies, adminCSRF, emergencyBody); rec.Code != http.StatusCreated {
		t.Fatalf("RoleAdmin enqueue emergency: got %d (%s), want 201", rec.Code, rec.Body.String())
	}
}

func TestSecurity_WebhooksDLQCrossRepoIsolation_Issue118(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	var (
		victimOK   atomic.Bool
		victimHits atomic.Int32
		sandboxOK  atomic.Bool
	)
	victimTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !victimOK.Load() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		victimHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(victimTarget.Close)

	sandboxTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !sandboxOK.Load() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(sandboxTarget.Close)

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())
	webhooksSvc, err := webhooks.NewService(
		webhooks.NewMemoryStore(),
		webhooks.WithSSRFConfig(webhooks.SSRFConfig{AllowPrivateNetworks: true, RequireHTTPS: false}),
		webhooks.WithBackoff(webhooks.BackoffPolicy{MaxAttempts: 1}),
	)
	if err != nil {
		t.Fatal(err)
	}
	webhooksSrv := httptest.NewServer(webhooks.NewHandler(webhooksSvc, webhooks.WithRBACChecker(checker)))
	t.Cleanup(webhooksSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:     authSrv.URL,
		WebhooksUpstreamURL: webhooksSrv.URL,
		AllowedOrigins:      []string{"http://localhost:8080"},
		DefaultTenantID:     "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	aliceCookies, aliceCSRF, aliceID := env.createUserAndLogin(t, "acme", "alice", "alice-strong-pass")
	bobCookies, bobCSRF, bobID := env.createUserAndLogin(t, "acme", "bob", "bob-strong-pass")

	if _, err := authSvc.SetRoleBinding(ctx, aliceID, "secret-repo", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, bobID, "sandbox-repo", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	victimEP, err := webhooksSvc.CreateEndpoint(ctx, webhooks.CreateEndpointInput{
		RepoID: "secret-repo",
		URL:    victimTarget.URL,
		Events: []string{"core.ref.updated"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sandboxEP, err := webhooksSvc.CreateEndpoint(ctx, webhooks.CreateEndpointInput{
		RepoID: "sandbox-repo",
		URL:    sandboxTarget.URL,
		Events: []string{"core.ref.updated"},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, _ = webhooksSvc.FanOutEvent(ctx, events.Envelope{
		EventID:   "evt_secret",
		EventType: "core.ref.updated",
		TenantID:  "acme",
		RepoID:    "secret-repo",
		Payload:   json.RawMessage(`{"classified":"top-secret-dlq-payload"}`),
	})
	_, _ = webhooksSvc.FanOutEvent(ctx, events.Envelope{
		EventID:   "evt_sandbox",
		EventType: "core.ref.updated",
		TenantID:  "acme",
		RepoID:    "sandbox-repo",
		Payload:   json.RawMessage(`{"sandbox":"ok"}`),
	})

	victimEntries, err := webhooksSvc.ListDLQEntries(ctx, "secret-repo", victimEP.Endpoint.ID, 10)
	if err != nil || len(victimEntries) != 1 {
		t.Fatalf("expected 1 victim DLQ entry, got %d (err=%v)", len(victimEntries), err)
	}
	victimDLQ := victimEntries[0]

	victimOK.Store(true)
	sandboxOK.Store(true)

	sendAs := func(cookies []*http.Cookie, csrf, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// Bob (admin of sandbox-repo) lists DLQ with ?repo_id=sandbox-repo: only sandbox entry returned.
	bobList := sendAs(bobCookies, bobCSRF, http.MethodGet, "/api/v1/webhooks/dlq?repo_id=sandbox-repo", "")
	if bobList.Code != http.StatusOK {
		t.Fatalf("bob list own repo DLQ: got %d (%s)", bobList.Code, bobList.Body.String())
	}
	if strings.Contains(bobList.Body.String(), "top-secret-dlq-payload") {
		t.Fatalf("cross-repo DLQ payload disclosed to bob via BFF: %s", bobList.Body.String())
	}
	var bobResp struct {
		Entries []webhooks.DLQEntry `json:"entries"`
	}
	if err := json.Unmarshal(bobList.Body.Bytes(), &bobResp); err != nil {
		t.Fatal(err)
	}
	if len(bobResp.Entries) != 1 || bobResp.Entries[0].EndpointID != sandboxEP.Endpoint.ID {
		t.Fatalf("expected only sandbox DLQ entry, got %+v", bobResp.Entries)
	}

	// Bob denied on tenant-wide DLQ, victim endpoint DLQ, and victim replay (with or without ?repo_id=sandbox-repo).
	bobDenied := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/webhooks/dlq", ""},
		{http.MethodGet, "/api/v1/webhooks/dlq?endpoint_id=" + victimEP.Endpoint.ID + "&repo_id=sandbox-repo", ""},
		{http.MethodPost, "/api/v1/webhooks/dlq/" + victimDLQ.ID + "/replay?repo_id=sandbox-repo", `{}`},
		{http.MethodPost, "/api/v1/webhooks/deliveries/" + victimDLQ.DeliveryID + "/replay?repo_id=sandbox-repo", `{}`},
	}
	for _, tc := range bobDenied {
		rec := sendAs(bobCookies, bobCSRF, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
			t.Fatalf("bob %s %s: got %d (%s), want 403 or 404", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if victimHits.Load() != 0 {
		t.Fatalf("unauthorized replay via BFF hit victim target %d times", victimHits.Load())
	}

	// Alice (admin of secret-repo) can list by endpoint_id and replay her own DLQ/delivery without needing org admin.
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/webhooks/dlq?endpoint_id="+victimEP.Endpoint.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("alice list own endpoint DLQ via BFF: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/webhooks/dlq/"+victimDLQ.ID+"/replay", `{}`); rec.Code != http.StatusOK {
		t.Fatalf("alice replay own DLQ via BFF: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/webhooks/deliveries/"+victimDLQ.DeliveryID+"/replay", `{}`); rec.Code != http.StatusOK {
		t.Fatalf("alice replay own delivery via BFF: got %d (%s)", rec.Code, rec.Body.String())
	}
	if victimHits.Load() != 2 {
		t.Fatalf("expected 2 legitimate replay hits for alice via BFF, got %d", victimHits.Load())
	}
}

func TestSecurity141_BFFGateBranchPoliciesAndPRMergeEndToEnd(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())

	gateSvc := gate.NewService(gate.NewMemoryStore())
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	reviewSvc := review.NewService(
		review.NewMemoryStore(),
		review.WithGatePolicyClient(review.NewHTTPGatePolicyClient(gateSrv.URL, gateSrv.Client())),
	)
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithRBACChecker(checker)))
	t.Cleanup(reviewSrv.Close)

	reviewClient := gate.NewHTTPReviewClient(reviewSrv.URL)
	gateSvc = gate.NewService(
		gate.NewMemoryStore(),
		gate.WithReviewClient(reviewClient),
		gate.WithEligibilityProvider(reviewClient),
		gate.WithLiveEligibilityProvider(reviewClient),
	)
	gateSrv.Config.Handler = gate.NewHandler(gateSvc, gate.WithRBACChecker(checker))

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		GateUpstreamURL:   gateSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	aliceCookies, aliceCSRF, aliceID := env.createUserAndLogin(t, "acme", "alice", "alice-strong-pass")
	bobCookies, bobCSRF, _ := env.createUserAndLogin(t, "acme", "bob", "bob-strong-pass")

	helloOrg, err := authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "hello",
		DisplayName: "Hello Org",
	})
	if err != nil {
		t.Fatalf("CreateOrganization(hello): %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, aliceID, auth.CreateOrganizationRequest{
		Slug:        "world",
		DisplayName: "World Sub-Org",
		ParentID:    helloOrg.ID,
	}); err != nil {
		t.Fatalf("CreateOrganization(hello/world): %v", err)
	}

	sendAs := func(cookies []*http.Cookie, csrf, method, rawURL, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, rawURL, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	for _, repoID := range []string{"hello/bar", "hello/world/bar"} {
		t.Run(repoID, func(t *testing.T) {
			escaped := url.PathEscape(repoID)

			// 1. Empty branch policies list -> 200 with [] (not null), specific branch -> 404.
			listRec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/gate/repos/"+escaped+"/policies", "")
			if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"policies":[]`) {
				t.Fatalf("alice list empty policies: got %d (%s), want 200 with []", listRec.Code, listRec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/gate/repos/"+escaped+"/policies/main", ""); rec.Code != http.StatusNotFound {
				t.Fatalf("alice get missing policy: got %d (%s), want 404", rec.Code, rec.Body.String())
			}

			// 2. Open PR #1 and merge via numeric PR number with no policy configured -> 200 OK.
			open1 := `{"title":"First PR","author_id":"` + aliceID + `","source_branch":"feat/1","target_branch":"main","head_commit_oid":"1111111111111111111111111111111111111111","base_commit_oid":"0000000000000000000000000000000000000000","object_format":"sha1"}`
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/review/repos/"+escaped+"/pulls", open1); rec.Code != http.StatusCreated {
				t.Fatalf("open PR #1: got %d (%s), want 201", rec.Code, rec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/review/repos/"+escaped+"/pulls/1/merge", `{}`); rec.Code != http.StatusOK {
				t.Fatalf("merge PR #1 (no policy): got %d (%s), want 200", rec.Code, rec.Body.String())
			}

			// 3. Save branch protection policy via BFF -> stravin-gate -> 200 OK.
			policyBody := `{"branch_pattern":"main","required_approvals":1,"merge_queue_enabled":false,"require_linear_history":true}`
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPut, "/api/v1/gate/repos/"+escaped+"/policies", policyBody); rec.Code != http.StatusOK {
				t.Fatalf("alice save policy: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
			getRec := sendAs(aliceCookies, aliceCSRF, http.MethodGet, "/api/v1/gate/repos/"+escaped+"/policies/main", "")
			if getRec.Code != http.StatusOK {
				t.Fatalf("alice get saved policy: got %d (%s), want 200", getRec.Code, getRec.Body.String())
			}

			// 4. Open PR #2 -> blocked (422) until approved by a non-author reviewer, then merges cleanly (200).
			open2 := `{"title":"Second PR","author_id":"usr_pr_author","source_branch":"feat/2","target_branch":"main","head_commit_oid":"2222222222222222222222222222222222222222","base_commit_oid":"1111111111111111111111111111111111111111","object_format":"sha1"}`
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/review/repos/"+escaped+"/pulls", open2); rec.Code != http.StatusCreated {
				t.Fatalf("open PR #2: got %d (%s), want 201", rec.Code, rec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/review/repos/"+escaped+"/pulls/2/merge", `{}`); rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("merge PR #2 before approval: got %d (%s), want 422", rec.Code, rec.Body.String())
			}
			approveBody := `{"reviewer_id":"` + aliceID + `","decision":"APPROVED","summary":"LGTM"}`
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/review/repos/"+escaped+"/pulls/2/reviews", approveBody); rec.Code != http.StatusCreated {
				t.Fatalf("approve PR #2: got %d (%s), want 201", rec.Code, rec.Body.String())
			}
			if rec := sendAs(aliceCookies, aliceCSRF, http.MethodPost, "/api/v1/review/repos/"+escaped+"/pulls/2/merge", `{"method":"squash"}`); rec.Code != http.StatusOK {
				t.Fatalf("merge PR #2 after approval: got %d (%s), want 200", rec.Code, rec.Body.String())
			}

			// 5. Outsider Bob is denied (403) on policy read/write and PR merge.
			if rec := sendAs(bobCookies, bobCSRF, http.MethodGet, "/api/v1/gate/repos/"+escaped+"/policies", ""); rec.Code != http.StatusForbidden {
				t.Fatalf("bob list policies: got %d, want 403", rec.Code)
			}
			if rec := sendAs(bobCookies, bobCSRF, http.MethodPut, "/api/v1/gate/repos/"+escaped+"/policies", policyBody); rec.Code != http.StatusForbidden {
				t.Fatalf("bob put policy: got %d, want 403", rec.Code)
			}
			if rec := sendAs(bobCookies, bobCSRF, http.MethodPost, "/api/v1/review/repos/"+escaped+"/pulls/2/merge", `{}`); rec.Code != http.StatusForbidden {
				t.Fatalf("bob merge PR: got %d, want 403", rec.Code)
			}
		})
	}
}

func TestWebhooksDLQ_OrgAdminAndRepoAdminScoping(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())
	webhooksSvc, err := webhooks.NewService(
		webhooks.NewMemoryStore(),
		webhooks.WithSSRFConfig(webhooks.SSRFConfig{AllowPrivateNetworks: true, RequireHTTPS: false}),
		webhooks.WithBackoff(webhooks.BackoffPolicy{MaxAttempts: 1}),
	)
	if err != nil {
		t.Fatalf("webhooks.NewService: %v", err)
	}
	webhooksSrv := httptest.NewServer(webhooks.NewHandler(webhooksSvc, webhooks.WithRBACChecker(checker)))
	t.Cleanup(webhooksSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:     authSrv.URL,
		WebhooksUpstreamURL: webhooksSrv.URL,
		AllowedOrigins:      []string{"http://localhost:8080"},
		DefaultTenantID:     "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	orgAdminCookies, orgAdminCSRF, orgAdminID := env.createUserAndLogin(t, "acme", "org-owner", "owner-strong-pass")
	otherOrgCookies, otherOrgCSRF, otherOrgID := env.createUserAndLogin(t, "acme", "other-owner", "other-strong-pass")
	repoAdminCookies, repoAdminCSRF, repoAdminID := env.createUserAndLogin(t, "acme", "repo-admin", "repo-strong-pass")

	if _, err := authSvc.CreateOrganization(ctx, orgAdminID, auth.CreateOrganizationRequest{
		Slug:        "acme-org",
		DisplayName: "Acme Org",
	}); err != nil {
		t.Fatalf("CreateOrganization(acme-org): %v", err)
	}
	if _, err := authSvc.CreateOrganization(ctx, otherOrgID, auth.CreateOrganizationRequest{
		Slug:        "rival-org",
		DisplayName: "Rival Org",
	}); err != nil {
		t.Fatalf("CreateOrganization(rival-org): %v", err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, repoAdminID, "acme-org/platform", auth.RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding(repo-admin): %v", err)
	}

	failTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failTarget.Close)

	orgEP, err := webhooksSvc.CreateEndpoint(ctx, webhooks.CreateEndpointInput{
		RepoID: "acme-org",
		URL:    failTarget.URL,
		Events: []string{"core.ref.updated"},
	})
	if err != nil {
		t.Fatalf("CreateEndpoint(org): %v", err)
	}
	repoEP, err := webhooksSvc.CreateEndpoint(ctx, webhooks.CreateEndpointInput{
		RepoID: "acme-org/platform",
		URL:    failTarget.URL,
		Events: []string{"core.ref.updated"},
	})
	if err != nil {
		t.Fatalf("CreateEndpoint(repo): %v", err)
	}
	rivalEP, err := webhooksSvc.CreateEndpoint(ctx, webhooks.CreateEndpointInput{
		RepoID: "rival-org",
		URL:    failTarget.URL,
		Events: []string{"core.ref.updated"},
	})
	if err != nil {
		t.Fatalf("CreateEndpoint(rival): %v", err)
	}

	for _, ev := range []events.Envelope{
		{EventID: "evt_org", EventType: "core.ref.updated", TenantID: "acme", RepoID: "acme-org", Payload: json.RawMessage(`{"scope":"acme-org"}`)},
		{EventID: "evt_repo", EventType: "core.ref.updated", TenantID: "acme", RepoID: "acme-org/platform", Payload: json.RawMessage(`{"scope":"acme-org/platform"}`)},
		{EventID: "evt_rival", EventType: "core.ref.updated", TenantID: "acme", RepoID: "rival-org", Payload: json.RawMessage(`{"scope":"rival-secret"}`)},
	} {
		_, _ = webhooksSvc.FanOutEvent(ctx, ev)
	}

	sendAs := func(cookies []*http.Cookie, csrf, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Origin", "http://localhost:8080")
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// Org owner (not tenant-wide * admin) can list org-scoped DLQ without 403 and sees only acme-org entries.
	orgRec := sendAs(orgAdminCookies, orgAdminCSRF, "/api/v1/webhooks/dlq?repo_id=acme-org")
	if orgRec.Code != http.StatusOK {
		t.Fatalf("org owner list org DLQ: got %d (%s), want 200", orgRec.Code, orgRec.Body.String())
	}
	if strings.Contains(orgRec.Body.String(), "rival-secret") || strings.Contains(orgRec.Body.String(), "acme-org/platform") {
		t.Fatalf("org DLQ leaked cross-org/repo entry: %s", orgRec.Body.String())
	}
	var orgResp struct {
		Entries []webhooks.DLQEntry `json:"entries"`
	}
	if err := json.Unmarshal(orgRec.Body.Bytes(), &orgResp); err != nil {
		t.Fatalf("unmarshal org DLQ: %v", err)
	}
	if len(orgResp.Entries) != 1 || orgResp.Entries[0].EndpointID != orgEP.Endpoint.ID {
		t.Fatalf("expected 1 acme-org DLQ entry, got %+v", orgResp.Entries)
	}

	// Repo admin sees only acme-org/platform DLQ entries, and is denied on org-level or rival-org DLQ.
	repoRec := sendAs(repoAdminCookies, repoAdminCSRF, "/api/v1/webhooks/dlq?repo_id="+url.QueryEscape("acme-org/platform"))
	if repoRec.Code != http.StatusOK {
		t.Fatalf("repo admin list repo DLQ: got %d (%s), want 200", repoRec.Code, repoRec.Body.String())
	}
	var repoResp struct {
		Entries []webhooks.DLQEntry `json:"entries"`
	}
	if err := json.Unmarshal(repoRec.Body.Bytes(), &repoResp); err != nil {
		t.Fatalf("unmarshal repo DLQ: %v", err)
	}
	if len(repoResp.Entries) != 1 || repoResp.Entries[0].EndpointID != repoEP.Endpoint.ID {
		t.Fatalf("expected 1 acme-org/platform DLQ entry, got %+v", repoResp.Entries)
	}
	if rec := sendAs(repoAdminCookies, repoAdminCSRF, "/api/v1/webhooks/dlq?repo_id=acme-org"); rec.Code != http.StatusForbidden {
		t.Fatalf("repo admin on org DLQ: got %d, want 403", rec.Code)
	}

	// Rival org admin is denied on acme-org and acme-org/platform, and sees only rival-org.
	if rec := sendAs(otherOrgCookies, otherOrgCSRF, "/api/v1/webhooks/dlq?repo_id=acme-org"); rec.Code != http.StatusForbidden {
		t.Fatalf("rival org admin on acme-org DLQ: got %d, want 403", rec.Code)
	}
	if rec := sendAs(otherOrgCookies, otherOrgCSRF, "/api/v1/webhooks/dlq?repo_id="+url.QueryEscape("acme-org/platform")); rec.Code != http.StatusForbidden {
		t.Fatalf("rival org admin on acme-org/platform DLQ: got %d, want 403", rec.Code)
	}
	rivalRec := sendAs(otherOrgCookies, otherOrgCSRF, "/api/v1/webhooks/dlq?repo_id=rival-org")
	if rivalRec.Code != http.StatusOK {
		t.Fatalf("rival org admin list own DLQ: got %d (%s), want 200", rivalRec.Code, rivalRec.Body.String())
	}
	var rivalResp struct {
		Entries []webhooks.DLQEntry `json:"entries"`
	}
	if err := json.Unmarshal(rivalRec.Body.Bytes(), &rivalResp); err != nil {
		t.Fatalf("unmarshal rival DLQ: %v", err)
	}
	if len(rivalResp.Entries) != 1 || rivalResp.Entries[0].EndpointID != rivalEP.Endpoint.ID {
		t.Fatalf("expected 1 rival-org DLQ entry, got %+v", rivalResp.Entries)
	}
}

func TestBFFSCIMTokensList_RBACAndMetadataOnly(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "admin-scim", "admin-strong-pass")
	memberCookies, memberCSRF, _ := env.createUserAndLogin(t, "acme", "member-scim", "member-strong-pass")
	if _, err := authSvc.SetRoleBinding(ctx, adminID, auth.OrgWildcardRepo, auth.RoleAdmin); err != nil {
		t.Fatalf("SetRoleBinding(admin): %v", err)
	}

	created, err := authSvc.CreateSCIMToken(ctx, "idp_okta", "Okta Prod")
	if err != nil {
		t.Fatalf("CreateSCIMToken: %v", err)
	}

	sendAs := func(cookies []*http.Cookie, csrf, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Origin", "http://localhost:8080")
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// Unauthenticated -> 401
	if rec := sendAs(nil, "", "/api/v1/auth/scim/tokens"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/v1/auth/scim/tokens: got %d, want 401", rec.Code)
	}
	// Non-admin member -> 403
	if rec := sendAs(memberCookies, memberCSRF, "/api/v1/auth/scim/tokens"); rec.Code != http.StatusForbidden {
		t.Fatalf("member GET /api/v1/auth/scim/tokens: got %d, want 403", rec.Code)
	}
	// Tenant admin -> 200 with metadata only (no plaintext secret, no hash)
	adminRec := sendAs(adminCookies, adminCSRF, "/api/v1/auth/scim/tokens")
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin GET /api/v1/auth/scim/tokens: got %d (%s), want 200", adminRec.Code, adminRec.Body.String())
	}
	if strings.Contains(adminRec.Body.String(), created.PlaintextSecret) ||
		strings.Contains(adminRec.Body.String(), "token_hash") ||
		strings.Contains(adminRec.Body.String(), "plaintext_secret") {
		t.Fatalf("BFF GET /api/v1/auth/scim/tokens leaked secret/hash: %s", adminRec.Body.String())
	}
	var resp struct {
		Tokens []auth.SCIMToken `json:"tokens"`
	}
	if err := json.Unmarshal(adminRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal scim tokens: %v", err)
	}
	if len(resp.Tokens) != 1 || resp.Tokens[0].ID != created.Token.ID || resp.Tokens[0].Name != "Okta Prod" {
		t.Fatalf("unexpected BFF scim tokens: %+v", resp.Tokens)
	}
}
