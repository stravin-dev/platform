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
	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type staticCommitChecksProvider struct {
	checks map[string][]gate.CommitCheckFact
}

func (p *staticCommitChecksProvider) GetCommitChecks(
	_ context.Context, _, _, commitOID string,
) ([]gate.CommitCheckFact, int64, error) {
	return p.checks[commitOID], 1, nil
}

type staticPRContentProvider struct{}

func (p *staticPRContentProvider) GetPRContent(
	_ context.Context, _, _, _, _, headOID, _ string,
) (*gate.PRContentFacts, error) {
	return &gate.PRContentFacts{
		Files: []gate.PRFileFact{
			{Path: "internal/payments/retry.go", SizeBytes: 2048},
		},
		Commits: []gate.PRCommitFact{
			{OID: headOID, Message: "feat: add payment retries", AuthorEmail: "dev@acme.test", CommitterEmail: "dev@acme.test"},
		},
	}, nil
}

func TestRulesetsP7_1_FullE2E_Scenarios1And2AndBFFRBAC(t *testing.T) {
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

	repoID := "acme/eng/payments"
	baseOID := "1111111111111111111111111111111111111111"
	headOID1 := "2222222222222222222222222222222222222222"
	headOID2 := "3333333333333333333333333333333333333333"

	gateStore := gate.NewMemoryStore()
	coreClient := gate.NewLocalCoreClient()
	coreClient.SetBranchHead("acme", repoID, "main", baseOID)

	repoDir := gate.NewMemoryRepoDirectory()
	repoDir.UpsertRepo(gate.RepoMetadata{
		TenantID:      "acme",
		RepoID:        repoID,
		FullPath:      repoID,
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []gate.OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
	})

	pub := &spyGateEventPublisher{}
	gateEvents := gate.NewGateEventPublisher(pub)
	appender := gate.NewAuditAppender(gateStore, gate.AuditAppenderConfig{
		LeaseOwner:    "p7-e2e-audit-worker",
		MaxBatchSize:  16,
		FlushInterval: 10 * time.Millisecond,
		Events:        gateEvents,
	})
	t.Cleanup(func() { appender.Close() })

	checksProvider := &staticCommitChecksProvider{
		checks: map[string][]gate.CommitCheckFact{
			headOID1: {
				{
					CheckName:       "conditional-lint",
					AppID:           "stravin-run",
					Conclusion:      "SKIPPED",
					WorkflowPath:    ".stravin/workflows/ci.yml",
					WorkflowSource:  "target_branch",
					RunnerPoolClass: "trusted",
				},
			},
			headOID2: {
				{
					CheckName:       "conditional-lint",
					AppID:           "stravin-run",
					Conclusion:      "SKIPPED",
					WorkflowPath:    ".stravin/workflows/ci.yml",
					WorkflowSource:  "target_branch",
					RunnerPoolClass: "trusted",
				},
			},
		},
	}

	reviewClient := gate.NewHTTPReviewClient(reviewSrv.URL)
	principalProvider := gate.NewHTTPPrincipalFactProvider(authSrv.URL, authSrv.Client())
	teamDir := gate.NewHTTPTeamDirectory(authSrv.URL, authSrv.Client())

	gateSvc := gate.NewService(
		gateStore,
		gate.WithCoreClient(coreClient),
		gate.WithRepoDirectory(repoDir),
		gate.WithTeamDirectory(teamDir),
		gate.WithReviewClient(reviewClient),
		gate.WithEligibilityProvider(reviewClient),
		gate.WithLiveEligibilityProvider(reviewClient),
		gate.WithPRContentProvider(&staticPRContentProvider{}),
		gate.WithCommitChecksProvider(checksProvider),
		gate.WithPrincipalFactProvider(principalProvider),
		gate.WithEventPublisher(pub),
		gate.WithTerminalAuditSink(appender),
		gate.WithConfigAuditSink(appender),
		gate.WithBypassEnabled(true),
	)
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL:   authSrv.URL,
		ReviewUpstreamURL: reviewSrv.URL,
		GateUpstreamURL:   gateSrv.URL,
		AllowedOrigins:    []string{"http://localhost:8080"},
		DefaultTenantID:   "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "p7-admin", "admin-strong-pass")
	reviewerCookies, reviewerCSRF, reviewerID := env.createUserAndLogin(t, "acme", "p7-reviewer", "reviewer-strong-pass")
	devCookies, devCSRF, devID := env.createUserAndLogin(t, "acme", "p7-dev", "dev-strong-pass")

	for _, grant := range []struct {
		pid  string
		res  string
		role auth.Role
	}{
		{adminID, "org_acme", auth.RoleOwner},
		{adminID, "org_eng", auth.RoleOwner},
		{adminID, repoID, auth.RoleAdmin},
		{reviewerID, repoID, auth.RoleMaintainer},
		{devID, "org_acme", auth.RoleRead},
		{devID, repoID, auth.RoleWrite},
	} {
		if _, err := authSvc.SetRoleBinding(ctx, grant.pid, grant.res, grant.role); err != nil {
			t.Fatalf("grant %+v: %v", grant, err)
		}
	}

	send := func(method string, cookies []*http.Cookie, csrf, path, body string, extraHeaders map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// --- BFF RBAC check: non-admin dev cannot create org or repo rulesets (403) ---
	rec := send(http.MethodPost, devCookies, devCSRF, "/api/v1/gate/orgs/org_acme/rulesets", `{"name":"Unauthorized","target_category":"push","enforcement":"active","repo_selector":{"match_all":true},"rules":[{"rule_type":"max_file_size","params":{"max_file_size_bytes":1000}}]}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin org ruleset create, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = send(http.MethodPost, devCookies, devCSRF, "/api/v1/gate/repos/acme%2Feng%2Fpayments/rulesets", `{"name":"Unauthorized","target_category":"branch","enforcement":"active","ref_selector":{"include":["main"]},"rules":[{"rule_type":"deletion","params":{}}]}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin repo ruleset create, got %d: %s", rec.Code, rec.Body.String())
	}

	// --- Scenario 1: Create parent-org Push + Branch rulesets and repo Branch + Tag rulesets via BFF ---
	// 1a. Parent-org Push ruleset
	rec = send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/orgs/org_acme/rulesets", `{
		"name": "Parent Org Push Guard",
		"scope_path": "acme",
		"target_category": "push",
		"enforcement": "active",
		"repo_selector": {"match_all": true},
		"rules": [{"rule_type": "file_extension_restriction", "params": {"extensions": [".pem", ".key"]}}]
	}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create parent-org push ruleset = %d: %s", rec.Code, rec.Body.String())
	}

	// 1b. Parent-org Branch ruleset (block deletion, non-bypassable)
	rec = send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/orgs/org_acme/rulesets", `{
		"name": "Parent Org Main Guard",
		"scope_path": "acme",
		"target_category": "branch",
		"enforcement": "active",
		"repo_selector": {"match_all": true},
		"ref_selector": {"include": ["~DEFAULT_BRANCH"]},
		"rules": [{"rule_type": "deletion", "params": {}, "bypass_policy": "none"}]
	}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create parent-org branch ruleset = %d: %s", rec.Code, rec.Body.String())
	}

	// 1c. Repo Branch ruleset (1 maintainer approval + conditional-lint allow_skipped=true, bypassable by repo admin)
	rec = send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/repos/acme%2Feng%2Fpayments/rulesets", `{
		"name": "Repo Main Approvals & Checks",
		"target_category": "branch",
		"enforcement": "active",
		"ref_selector": {"include": ["refs/heads/main"]},
		"default_bypass_actors": [{"actor_type": "repo_role", "actor_ref": "admin", "bypass_mode": "pull_request_only"}],
		"require_bypass_reason": true,
		"rules": [
			{
				"rule_type": "pull_request_approvals",
				"params": {"min_approvals": 1, "min_role": "maintainer", "eligible_principal_kinds": ["human"]},
				"bypass_policy": "inherit"
			},
			{
				"rule_type": "required_status_checks",
				"params": {"checks": [{"check_name": "conditional-lint", "app_id": "stravin-run", "workflow_path": ".stravin/workflows/ci.yml", "workflow_source": "target_branch", "runner_pool_class": "trusted", "allow_skipped": true}]},
				"bypass_policy": "inherit"
			}
		]
	}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create repo branch ruleset = %d: %s", rec.Code, rec.Body.String())
	}

	// 1d. Repo Tag ruleset (immutable v* release tags)
	rec = send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/repos/acme%2Feng%2Fpayments/rulesets", `{
		"name": "Repo Release Tag Guard",
		"target_category": "tag",
		"enforcement": "active",
		"ref_selector": {"include": ["refs/tags/v*"]},
		"rules": [{"rule_type": "deletion", "params": {}, "bypass_policy": "none"}]
	}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create repo tag ruleset = %d: %s", rec.Code, rec.Body.String())
	}

	// 1e. Verify Effective Rules via BFF returns layered root-org + repo provenance
	rec = send(http.MethodGet, devCookies, devCSRF, "/api/v1/gate/repos/acme%2Feng%2Fpayments/rulesets/effective?ref=main", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET effective rules = %d: %s", rec.Code, rec.Body.String())
	}
	var eff gate.EffectiveRulesResult
	if err := json.Unmarshal(rec.Body.Bytes(), &eff); err != nil {
		t.Fatalf("decode effective rules: %v", err)
	}
	if len(eff.MatchedRulesets) < 3 {
		t.Fatalf("expected >= 3 matched rulesets (push + parent branch + repo branch), got %d", len(eff.MatchedRulesets))
	}
	if !eff.DeletionBlocked.Enabled || len(eff.ApprovalRules) != 1 || len(eff.RequiredStatusChecks) != 1 {
		t.Fatalf("unexpected effective rules composition: deletion=%v approvals=%d checks=%d",
			eff.DeletionBlocked.Enabled, len(eff.ApprovalRules), len(eff.RequiredStatusChecks))
	}

	// 1f. Open PR #1 as dev -> verify merge is blocked before approval
	pr1, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "Add payment retries",
		SourceBranch:  "feat/retries",
		TargetBranch:  "main",
		AuthorID:      devID,
		BaseCommitOID: baseOID,
		HeadCommitOID: headOID1,
	})
	if err != nil {
		t.Fatalf("open PR 1: %v", err)
	}

	evalBody1, _ := json.Marshal(map[string]any{
		"repo_id": repoID, "pr_id": pr1.ID, "target_ref": "refs/heads/main",
		"base_oid": baseOID, "head_oid": headOID1, "review_state_rev": 1,
	})
	rec = send(http.MethodPost, reviewerCookies, reviewerCSRF, "/api/v1/gate/policies/evaluate", string(evalBody1), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("evaluate PR 1 before approval = %d: %s, want 422", rec.Code, rec.Body.String())
	}
	var eval1 gate.RulesetEvaluationOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &eval1); err != nil {
		t.Fatalf("decode eval1: %v", err)
	}
	if eval1.Mergeable {
		t.Fatalf("expected PR 1 merge to be blocked before approval")
	}

	// 1g. Reviewer approves PR #1 + conditional-lint is SKIPPED (allowed) -> merge via Gate!
	if _, err := reviewSvc.SubmitReview(ctx, review.SubmitReviewInput{
		PullRequestID: pr1.ID,
		ReviewerID:    reviewerID,
		Decision:      review.ReviewDecisionApproved,
		CommitOID:     headOID1,
		Summary:       "LGTM",
	}); err != nil {
		t.Fatalf("submit approval on PR 1: %v", err)
	}

	mergeBody1, _ := json.Marshal(map[string]any{
		"repo_id": repoID, "pr_id": pr1.ID, "target_ref": "refs/heads/main",
		"head_oid": headOID1, "merge_method": "squash",
	})
	rec = send(http.MethodPost, reviewerCookies, reviewerCSRF, "/api/v1/gate/merges", string(mergeBody1), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("merge PR 1 via Gate = %d: %s", rec.Code, rec.Body.String())
	}

	// --- Scenario 2: Break-glass bypass -> Rule Insights + rule.bypassed alert + S3 Object Lock checkpoint verifier ---
	newBaseOID, _, err := coreClient.GetBranchHead(ctx, "acme", repoID, "main")
	if err != nil {
		t.Fatalf("GetBranchHead after PR 1: %v", err)
	}
	pr2, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "Sev-1 incident hotfix",
		SourceBranch:  "hotfix/sev1",
		TargetBranch:  "main",
		AuthorID:      devID,
		BaseCommitOID: newBaseOID,
		HeadCommitOID: headOID2,
	})
	if err != nil {
		t.Fatalf("open PR 2: %v", err)
	}

	evalBody2, _ := json.Marshal(map[string]any{
		"repo_id": repoID, "pr_id": pr2.ID, "target_ref": "refs/heads/main",
		"base_oid": newBaseOID, "head_oid": headOID2, "review_state_rev": 1,
	})
	rec = send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/policies/evaluate", string(evalBody2), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("evaluate PR 2 = %d: %s, want 422", rec.Code, rec.Body.String())
	}
	var eval2 gate.RulesetEvaluationOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &eval2); err != nil {
		t.Fatalf("decode eval2: %v", err)
	}
	if eval2.Mergeable || len(eval2.FailingRuleIDs) == 0 {
		t.Fatalf("expected PR 2 to fail approvals before bypass")
	}

	justification := "Sev-1 production checkout outage INC-9001"
	bypassMergeBody, _ := json.Marshal(map[string]any{
		"repo_id":                 repoID,
		"pr_id":                   pr2.ID,
		"target_ref":              "refs/heads/main",
		"head_oid":                headOID2,
		"merge_method":            "squash",
		"evaluated_policy_digest": eval2.EvaluatedPolicyDigest,
		"bypass_rule_ids":         eval2.FailingRuleIDs,
		"bypass_reason":           justification,
	})
	rec = send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/merges", string(bypassMergeBody), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("bypass merge PR 2 = %d: %s", rec.Code, rec.Body.String())
	}

	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("flush audit appender: %v", err)
	}

	// Verify Rule Insights via BFF contains both Scenario 1 (PASSED) and Scenario 2 (BYPASSED + verbatim justification)
	rec = send(http.MethodGet, adminCookies, adminCSRF, "/api/v1/gate/repos/acme%2Feng%2Fpayments/rule-insights", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET rule-insights = %d: %s", rec.Code, rec.Body.String())
	}
	var insights gate.RuleInsightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &insights); err != nil {
		t.Fatalf("decode rule insights: %v", err)
	}
	var sawPassed, sawBypassedWithReason bool
	for _, entry := range insights.Entries {
		if entry.PullRequestID == pr1.ID && entry.EnforcedResult == gate.AuditEnforcedPassed {
			sawPassed = true
		}
		if entry.PullRequestID == pr2.ID && entry.EnforcedResult == gate.AuditEnforcedBypassed && entry.BypassUsed {
			for _, ro := range entry.RuleOutcomes {
				if ro.BypassReason == justification {
					sawBypassedWithReason = true
				}
			}
		}
	}
	if !sawPassed {
		t.Fatalf("Rule Insights missing Scenario 1 PASSED merge for PR 1: %+v", insights.Entries)
	}
	if !sawBypassedWithReason {
		t.Fatalf("Rule Insights missing Scenario 2 BYPASSED merge with justification %q", justification)
	}

	// Verify rule.bypassed alert event fired
	if bypassEvents := pub.byType(gate.EventRuleBypassed); len(bypassEvents) == 0 {
		t.Fatalf("expected rule.bypassed alert event to fire, got 0")
	}

	// Anchor checkpoint to WORM Object Lock compliance store and run incremental AuditVerifier
	signer := gate.NewLocalKMSSigner()
	lockStore := gate.NewMemoryObjectLockStore()
	checkpointJob := gate.NewAuditCheckpointJob(gateStore, signer, lockStore, gate.AuditCheckpointJobConfig{
		HashAlg: gate.AuditHashAlgSHA256,
		Events:  gateEvents,
	})
	cp, err := checkpointJob.CheckpointTenant(ctx, "acme")
	if err != nil {
		t.Fatalf("CheckpointTenant: %v", err)
	}
	if cp.Payload.CheckpointID == "" {
		t.Fatalf("expected non-empty checkpoint ID")
	}

	verifier := gate.NewAuditVerifier(gateStore, signer, lockStore, gate.AuditVerifierConfig{
		Events: gateEvents,
	})
	rep, err := verifier.VerifyTenantIncremental(ctx, "acme")
	if err != nil {
		t.Fatalf("VerifyTenantIncremental: %v", err)
	}
	if !rep.Passed || len(rep.Failures) > 0 {
		t.Fatalf("expected anchored checkpoint verification to pass, got passed=%v failures=%+v", rep.Passed, rep.Failures)
	}
}
