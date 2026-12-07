package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type spyGateEventPublisher struct {
	mu        sync.Mutex
	envelopes []events.Envelope
}

func (p *spyGateEventPublisher) Publish(_ context.Context, _ string, env events.Envelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.envelopes = append(p.envelopes, env)
	return nil
}

func (p *spyGateEventPublisher) byType(eventType string) []events.Envelope {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []events.Envelope
	for _, env := range p.envelopes {
		if env.EventType == eventType {
			out = append(out, env)
		}
	}
	return out
}

func TestBypassE2E_BFFToGateToRuleInsightsAndAlert(t *testing.T) {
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

	repoID := "acme/payments"
	baseOID := "1111111111111111111111111111111111111111"
	headOID := "2222222222222222222222222222222222222222"

	gateStore := gate.NewMemoryStore()
	coreClient := gate.NewLocalCoreClient()
	coreClient.SetBranchHead("acme", repoID, "main", baseOID)

	repoDir := gate.NewMemoryRepoDirectory()
	repoDir.UpsertRepo(gate.RepoMetadata{
		TenantID:      "acme",
		RepoID:        repoID,
		FullPath:      repoID,
		DefaultBranch: "main",
		OrgID:         "org_acme",
		OrgPath:       "acme",
		OrgAncestors:  []gate.OrgAncestor{{OrgID: "org_acme", OrgPath: "acme", Depth: 0}},
	})

	pub := &spyGateEventPublisher{}
	gateEvents := gate.NewGateEventPublisher(pub)
	appender := gate.NewAuditAppender(gateStore, gate.AuditAppenderConfig{
		LeaseOwner:    "e2e-audit-worker",
		MaxBatchSize:  16,
		FlushInterval: 10 * time.Millisecond,
		Events:        gateEvents,
	})
	t.Cleanup(func() { appender.Close() })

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
	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "admin-user", "admin-strong-pass")
	authorCookies, authorCSRF, authorID := env.createUserAndLogin(t, "acme", "author-user", "author-strong-pass")
	maintCookies, maintCSRF, maintID := env.createUserAndLogin(t, "acme", "maint-user", "maint-strong-pass")

	if _, err := authSvc.SetRoleBinding(ctx, adminID, repoID, auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, authorID, repoID, auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, maintID, repoID, auth.RoleMaintainer); err != nil {
		t.Fatal(err)
	}

	pr, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "SEV-1 emergency hotfix",
		AuthorID:      authorID,
		SourceBranch:  "fix/sev1",
		TargetBranch:  "main",
		BaseCommitOID: baseOID,
		HeadCommitOID: headOID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Active repo ruleset: pull_request_approvals bypassable by repo_role:admin (pull_request_only).
	if _, err := gateSvc.CreateRuleset(ctx, gate.CreateRulesetInput{
		ScopeType:      gate.RulesetScopeRepo,
		ScopeID:        repoID,
		Name:           "Payments Main Approvals",
		TargetCategory: gate.RulesetCategoryBranch,
		Enforcement:    gate.EnforcementActive,
		RefSelector:    gate.RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []gate.RulesetRule{
			{
				ID:           "rule_approvals_e2e",
				RuleType:     gate.RulePullRequestApprovals,
				Params:       json.RawMessage(`{"min_approvals":2,"min_role":"maintainer"}`),
				BypassPolicy: gate.BypassPolicyOverride,
				BypassActors: []gate.BypassActor{
					{
						ActorType:  gate.BypassActorRepoRole,
						ActorRef:   "admin",
						BypassMode: gate.BypassModePullRequestOnly,
					},
				},
			},
		},
		ActorID: adminID,
	}); err != nil {
		t.Fatal(err)
	}

	send := func(method string, cookies []*http.Cookie, csrf, path, body string, extraHeaders map[string]string) *httptest.ResponseRecorder {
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

	evalBody := `{"repo_id":"` + repoID + `","pr_id":"` + pr.ID + `","target_ref":"refs/heads/main","base_oid":"` + baseOID + `","head_oid":"` + headOID + `","review_state_rev":1}`

	// 1. Evaluate as authorized admin -> viewer_can_bypass=true.
	adminEvalRec := send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/policies/evaluate", evalBody, nil)
	if adminEvalRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("admin evaluate status = %d body=%s, want 422", adminEvalRec.Code, adminEvalRec.Body.String())
	}
	var adminEval gate.RulesetEvaluationOutcome
	if err := json.Unmarshal(adminEvalRec.Body.Bytes(), &adminEval); err != nil {
		t.Fatalf("decode admin evaluation: %v", err)
	}
	if !strings.HasPrefix(adminEval.EvaluatedPolicyDigest, "epd_") {
		t.Fatalf("expected epd_ digest, got %q", adminEval.EvaluatedPolicyDigest)
	}
	if len(adminEval.Rulesets) != 1 || len(adminEval.Rulesets[0].Rules) != 1 || !adminEval.Rulesets[0].Rules[0].ViewerCanBypass {
		t.Fatalf("expected admin viewer_can_bypass=true, got %+v", adminEval.Rulesets)
	}

	// 2. Evaluate as PR author (even with admin role) -> BYPASS_DISALLOWED_FOR_AUTHOR.
	authorEvalRec := send(http.MethodPost, authorCookies, authorCSRF, "/api/v1/gate/policies/evaluate", evalBody, nil)
	if authorEvalRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("author evaluate status = %d, want 422", authorEvalRec.Code)
	}
	var authorEval gate.RulesetEvaluationOutcome
	if err := json.Unmarshal(authorEvalRec.Body.Bytes(), &authorEval); err != nil {
		t.Fatalf("decode author evaluation: %v", err)
	}
	authorRule := authorEval.Rulesets[0].Rules[0]
	if authorRule.ViewerCanBypass || authorRule.NotBypassableReason == nil || *authorRule.NotBypassableReason != "BYPASS_DISALLOWED_FOR_AUTHOR" {
		t.Fatalf("expected author BYPASS_DISALLOWED_FOR_AUTHOR, got %+v", authorRule)
	}

	// 3. BFF preserves 409 POLICY_DIGEST_STALE with code & fresh digest on /api/v1/gate/merges.
	staleMergeBody, _ := json.Marshal(map[string]any{
		"repo_id":                 repoID,
		"pr_id":                   pr.ID,
		"target_ref":              "refs/heads/main",
		"head_oid":                headOID,
		"bypass_rule_ids":         []string{"rule_approvals_e2e"},
		"acknowledged_rule_ids":   []string{"rule_approvals_e2e"},
		"bypass_reason":           "SEV-1 hotfix",
		"evaluated_policy_digest": "epd_stale_digest_0000",
	})
	staleRec := send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/merges", string(staleMergeBody), nil)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale digest merge status = %d body=%s, want 409", staleRec.Code, staleRec.Body.String())
	}
	var staleErr map[string]any
	if err := json.Unmarshal(staleRec.Body.Bytes(), &staleErr); err != nil {
		t.Fatalf("decode stale error: %v", err)
	}
	if staleErr["code"] != "POLICY_DIGEST_STALE" {
		t.Fatalf("stale error code = %v, want POLICY_DIGEST_STALE", staleErr["code"])
	}
	if staleErr["evaluated_policy_digest"] != adminEval.EvaluatedPolicyDigest {
		t.Fatalf("stale error digest = %v, want %q", staleErr["evaluated_policy_digest"], adminEval.EvaluatedPolicyDigest)
	}

	// 4. BFF preserves 422 BYPASS_REASON_REQUIRED when bypass_reason is empty.
	noReasonBody, _ := json.Marshal(map[string]any{
		"repo_id":                 repoID,
		"pr_id":                   pr.ID,
		"target_ref":              "refs/heads/main",
		"head_oid":                headOID,
		"bypass_rule_ids":         []string{"rule_approvals_e2e"},
		"acknowledged_rule_ids":   []string{"rule_approvals_e2e"},
		"bypass_reason":           "   ",
		"evaluated_policy_digest": adminEval.EvaluatedPolicyDigest,
	})
	noReasonRec := send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/merges", string(noReasonBody), nil)
	if noReasonRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing reason merge status = %d body=%s, want 422", noReasonRec.Code, noReasonRec.Body.String())
	}
	var noReasonErr map[string]any
	_ = json.Unmarshal(noReasonRec.Body.Bytes(), &noReasonErr)
	if noReasonErr["code"] != "BYPASS_REASON_REQUIRED" {
		t.Fatalf("missing reason code = %v, want BYPASS_REASON_REQUIRED", noReasonErr["code"])
	}

	// 5. Maintainer (unauthorized to bypass repo_role:admin) receives 422 BYPASS_NOT_AUTHORIZED through BFF.
	unauthBypassBody, _ := json.Marshal(map[string]any{
		"repo_id":                 repoID,
		"pr_id":                   pr.ID,
		"target_ref":              "refs/heads/main",
		"head_oid":                headOID,
		"bypass_rule_ids":         []string{"rule_approvals_e2e"},
		"acknowledged_rule_ids":   []string{"rule_approvals_e2e"},
		"bypass_reason":           "Trying to bypass without admin",
		"evaluated_policy_digest": adminEval.EvaluatedPolicyDigest,
	})
	unauthRec := send(http.MethodPost, maintCookies, maintCSRF, "/api/v1/gate/merges", string(unauthBypassBody), nil)
	if unauthRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unauthorized bypass status = %d body=%s, want 422", unauthRec.Code, unauthRec.Body.String())
	}
	var unauthErr map[string]any
	_ = json.Unmarshal(unauthRec.Body.Bytes(), &unauthErr)
	if unauthErr["code"] != "BYPASS_NOT_AUTHORIZED" {
		t.Fatalf("unauthorized bypass code = %v, want BYPASS_NOT_AUTHORIZED", unauthErr["code"])
	}

	// 6. Authorized admin executes break-glass bypass merge through BFF -> Gate -> Core -> Audit -> Rule Insights + rule.bypassed alert!
	verbatimReason := "SEV-1 payment gateway outage; incident #INC-9921 approved by on-call VP"
	validBypassBody, _ := json.Marshal(map[string]any{
		"repo_id":                 repoID,
		"pr_id":                   pr.ID,
		"target_ref":              "refs/heads/main",
		"head_oid":                headOID,
		"bypass_rule_ids":         []string{"rule_approvals_e2e"},
		"acknowledged_rule_ids":   []string{"rule_approvals_e2e"},
		"bypass_reason":           verbatimReason,
		"evaluated_policy_digest": adminEval.EvaluatedPolicyDigest,
	})
	mergeRec := send(http.MethodPost, adminCookies, adminCSRF, "/api/v1/gate/merges", string(validBypassBody), map[string]string{
		"Idempotency-Key": "e2e-bypass-merge-1",
	})
	if mergeRec.Code != http.StatusOK {
		t.Fatalf("authorized bypass merge status = %d body=%s, want 200", mergeRec.Code, mergeRec.Body.String())
	}
	var mergeRes gate.DecideAndLandResult
	if err := json.Unmarshal(mergeRec.Body.Bytes(), &mergeRes); err != nil {
		t.Fatalf("decode merge result: %v", err)
	}
	if mergeRes.EnforcedResult != gate.EnforcedResultBypassed {
		t.Fatalf("enforced_result = %q, want BYPASSED", mergeRes.EnforcedResult)
	}
	if len(mergeRes.BypassedRuleIDs) != 1 || mergeRes.BypassedRuleIDs[0] != "rule_approvals_e2e" {
		t.Fatalf("bypassed_rule_ids = %v, want [rule_approvals_e2e]", mergeRes.BypassedRuleIDs)
	}

	// Flush asynchronous audit appender so the chained evaluation commits and fires gate.rule.bypassed.
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("appender.Flush: %v", err)
	}

	// 7. Query Rule Insights via BFF and verify the bypass appears with verbatim justification.
	insightsRec := send(
		http.MethodGet,
		adminCookies,
		"",
		"/api/v1/gate/repos/acme%2Fpayments/rule-insights?view=evaluations&bypass_used=true",
		"",
		nil,
	)
	if insightsRec.Code != http.StatusOK {
		t.Fatalf("rule-insights status = %d body=%s, want 200", insightsRec.Code, insightsRec.Body.String())
	}
	insightsBody := insightsRec.Body.String()
	if !strings.Contains(insightsBody, verbatimReason) {
		t.Fatalf("rule-insights response missing verbatim justification %q: %s", verbatimReason, insightsBody)
	}
	if !strings.Contains(insightsBody, mergeRes.DecisionID) {
		t.Fatalf("rule-insights response missing decision_id %q: %s", mergeRes.DecisionID, insightsBody)
	}

	// 8. Verify high-priority rule.bypassed alert was published with verbatim justification.
	bypassEvents := pub.byType(gate.EventRuleBypassed)
	if len(bypassEvents) != 1 {
		t.Fatalf("rule.bypassed event count = %d, want 1", len(bypassEvents))
	}
	rawPayload, _ := json.Marshal(bypassEvents[0].Payload)
	var alertPayload gate.RuleBypassedEventPayload
	if err := json.Unmarshal(rawPayload, &alertPayload); err != nil {
		t.Fatalf("decode rule.bypassed payload: %v", err)
	}
	if alertPayload.Priority != gate.EventPriorityHigh {
		t.Fatalf("alert priority = %q, want high", alertPayload.Priority)
	}
	if alertPayload.DecisionID != mergeRes.DecisionID {
		t.Fatalf("alert decision_id = %q, want %q", alertPayload.DecisionID, mergeRes.DecisionID)
	}
	if len(alertPayload.BypassedRules) != 1 || alertPayload.BypassedRules[0].BypassReason != verbatimReason {
		t.Fatalf("alert bypassed_rules = %+v, want verbatim reason %q", alertPayload.BypassedRules, verbatimReason)
	}
}

func TestBypassE2E_BFFBypassAndEnqueueProxying(t *testing.T) {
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

	repoID := "acme/queued-repo"
	baseOID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	headOID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	gateStore := gate.NewMemoryStore()
	coreClient := gate.NewLocalCoreClient()
	coreClient.SetBranchHead("acme", repoID, "main", baseOID)

	repoDir := gate.NewMemoryRepoDirectory()
	repoDir.UpsertRepo(gate.RepoMetadata{
		TenantID:      "acme",
		RepoID:        repoID,
		FullPath:      repoID,
		DefaultBranch: "main",
		OrgID:         "org_acme",
		OrgPath:       "acme",
		OrgAncestors:  []gate.OrgAncestor{{OrgID: "org_acme", OrgPath: "acme", Depth: 0}},
	})

	reviewClient := gate.NewHTTPReviewClient(reviewSrv.URL)
	principalProvider := gate.NewHTTPPrincipalFactProvider(authSrv.URL, authSrv.Client())

	gateSvc := gate.NewService(
		gateStore,
		gate.WithCoreClient(coreClient),
		gate.WithRepoDirectory(repoDir),
		gate.WithReviewClient(reviewClient),
		gate.WithEligibilityProvider(reviewClient),
		gate.WithLiveEligibilityProvider(reviewClient),
		gate.WithPrincipalFactProvider(principalProvider),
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
	adminCookies, adminCSRF, adminID := env.createUserAndLogin(t, "acme", "q-admin", "admin-strong-pass")
	_, _, authorID := env.createUserAndLogin(t, "acme", "q-author", "author-strong-pass")

	if _, err := authSvc.SetRoleBinding(ctx, adminID, repoID, auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, authorID, repoID, auth.RoleWrite); err != nil {
		t.Fatal(err)
	}

	queueEnabled := true
	if _, err := gateSvc.SetBranchPolicy(ctx, gate.SetBranchPolicyInput{
		RepoID:            repoID,
		BranchPattern:     "main",
		MergeQueueEnabled: &queueEnabled,
		RequiredApprovals: 0,
	}); err != nil {
		t.Fatal(err)
	}

	pr, err := reviewSvc.OpenPR(ctx, review.OpenPRInput{
		RepoID:        repoID,
		Title:         "Bypass & Enqueue PR",
		AuthorID:      authorID,
		SourceBranch:  "feat/q-bypass",
		TargetBranch:  "main",
		BaseCommitOID: baseOID,
		HeadCommitOID: headOID,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := gateSvc.CreateRuleset(ctx, gate.CreateRulesetInput{
		ScopeType:      gate.RulesetScopeRepo,
		ScopeID:        repoID,
		Name:           "Queue + Approvals",
		TargetCategory: gate.RulesetCategoryBranch,
		Enforcement:    gate.EnforcementActive,
		RefSelector:    gate.RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []gate.RulesetRule{
			{
				ID:           "rule_q_approvals",
				RuleType:     gate.RulePullRequestApprovals,
				Params:       json.RawMessage(`{"min_approvals":1,"min_role":"maintainer"}`),
				BypassPolicy: gate.BypassPolicyOverride,
				BypassActors: []gate.BypassActor{
					{
						ActorType:  gate.BypassActorRepoRole,
						ActorRef:   "admin",
						BypassMode: gate.BypassModePullRequestOnly,
					},
				},
			},
		},
		ActorID: adminID,
	}); err != nil {
		t.Fatal(err)
	}

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(web.CSRFHeaderName, adminCSRF)
		for _, c := range adminCookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	evalBody := `{"repo_id":"` + repoID + `","pr_id":"` + pr.ID + `","target_ref":"refs/heads/main","base_oid":"` + baseOID + `","head_oid":"` + headOID + `","review_state_rev":1}`
	evalRec := post("/api/v1/gate/policies/evaluate", evalBody)
	if evalRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("evaluate status = %d body=%s, want 422", evalRec.Code, evalRec.Body.String())
	}
	var evalOut gate.RulesetEvaluationOutcome
	if err := json.Unmarshal(evalRec.Body.Bytes(), &evalOut); err != nil {
		t.Fatalf("decode evalOut: %v", err)
	}

	// 1. Stale digest on /api/v1/gate/queues/entries preserves 409 POLICY_DIGEST_STALE through BFF.
	staleEnqBody, _ := json.Marshal(map[string]any{
		"repo_id":                 repoID,
		"target_branch":           "main",
		"pull_request_id":         pr.ID,
		"head_commit_oid":         headOID,
		"bypass_rule_ids":         []string{"rule_q_approvals"},
		"acknowledged_rule_ids":   []string{"rule_q_approvals"},
		"bypass_reason":           "Urgent queue bypass",
		"evaluated_policy_digest": "epd_stale_0000",
	})
	staleEnqRec := post("/api/v1/gate/queues/entries", string(staleEnqBody))
	if staleEnqRec.Code != http.StatusConflict {
		t.Fatalf("stale enqueue status = %d body=%s, want 409", staleEnqRec.Code, staleEnqRec.Body.String())
	}
	var staleEnqErr map[string]any
	_ = json.Unmarshal(staleEnqRec.Body.Bytes(), &staleEnqErr)
	if staleEnqErr["code"] != "POLICY_DIGEST_STALE" {
		t.Fatalf("stale enqueue code = %v, want POLICY_DIGEST_STALE", staleEnqErr["code"])
	}

	// 2. Valid Bypass & Enqueue succeeds with 201 Created and persists bypass fields on queue entry.
	validEnqBody, _ := json.Marshal(map[string]any{
		"repo_id":                 repoID,
		"target_branch":           "main",
		"pull_request_id":         pr.ID,
		"head_commit_oid":         headOID,
		"bypass_rule_ids":         []string{"rule_q_approvals"},
		"acknowledged_rule_ids":   []string{"rule_q_approvals"},
		"bypass_reason":           "Urgent patch — keep speculative CI in queue",
		"evaluated_policy_digest": evalOut.EvaluatedPolicyDigest,
	})
	enqRec := post("/api/v1/gate/queues/entries", string(validEnqBody))
	if enqRec.Code != http.StatusCreated {
		t.Fatalf("valid bypass enqueue status = %d body=%s, want 201", enqRec.Code, enqRec.Body.String())
	}
	var entry gate.MergeQueueEntry
	if err := json.Unmarshal(enqRec.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode queue entry: %v", err)
	}
	if entry.BypassReason != "Urgent patch — keep speculative CI in queue" {
		t.Fatalf("entry.BypassReason = %q, want verbatim reason", entry.BypassReason)
	}
	if len(entry.BypassRuleIDs) != 1 || entry.BypassRuleIDs[0] != "rule_q_approvals" {
		t.Fatalf("entry.BypassRuleIDs = %v, want [rule_q_approvals]", entry.BypassRuleIDs)
	}
}
