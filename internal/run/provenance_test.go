package run_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

type fakeGitFetcher struct {
	trees map[string][]run.WorkflowTreeEntry // key: coreTenant/coreRepo@commitOID
	blobs map[string][]byte                  // key: blobOID
}

func (f *fakeGitFetcher) ListWorkflowTree(_ context.Context, coreTenant, coreRepo, commitOID, _ string) (string, []run.WorkflowTreeEntry, error) {
	key := coreTenant + "/" + coreRepo + "@" + commitOID
	entries, ok := f.trees[key]
	if !ok {
		return "", nil, run.ErrNotFound
	}
	return "tree_" + commitOID[:8], entries, nil
}

func (f *fakeGitFetcher) GetBlob(_ context.Context, _, _, blobOID string, _ uint64) ([]byte, error) {
	raw, ok := f.blobs[blobOID]
	if !ok {
		return nil, run.ErrNotFound
	}
	return raw, nil
}

type staticRoleChecker struct {
	roles map[string]string // principalID -> role
}

func (c *staticRoleChecker) CheckPermission(_ context.Context, _, principalID, _, minimumRole string) (bool, error) {
	rank := map[string]int{
		rbac.RoleRead:       1,
		rbac.RoleWrite:      2,
		rbac.RoleMaintainer: 3,
		rbac.RoleAdmin:      4,
		rbac.RoleOwner:      5,
	}
	return rank[c.roles[principalID]] >= rank[minimumRole], nil
}

func TestCheckProvenanceAndAllConclusionsQuery(t *testing.T) {
	t.Parallel()

	store := run.NewMemoryStore()
	pub := &mockEventPublisher{}
	svc := run.NewService(store, run.WithEventPublisher(pub))
	handler := run.NewHandler(svc)

	const (
		tenantID  = "acme"
		repoID    = "acme/monorepo"
		commitOID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		baseOID   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		treeOID   = "cccccccccccccccccccccccccccccccccccccccc"
	)
	ctx := tenant.WithTenant(context.Background(), tenantID)

	// 1. Create a run with two jobs: one stays QUEUED, one transitions to IN_PROGRESS.
	wfRun, jobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:            repoID,
		WorkflowPath:      ".stravin/workflows/ci.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: baseOID,
		TriggerEvent:      "pull_request",
		CommitOID:         commitOID,
		TreeOID:           treeOID,
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{
				{ID: "queued-job", RunnerPool: run.PoolProtected},
				{ID: "running-job", RunnerPool: run.PoolProtected},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}
	if _, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolProtected,
		RunnerInstanceID: "vm-1",
		JobID:            jobs[1].ID,
	}); err != nil {
		t.Fatalf("ClaimJobLease: %v", err)
	}

	// 2. Record verdicts covering every remaining conclusion required by platform#434.
	conclusions := []struct {
		name  string
		appID string
		pool  string
		conc  run.Conclusion
		want  run.Conclusion
	}{
		{name: "c-success", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionSuccess, want: run.ConclusionSuccess},
		{name: "c-skipped", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionSkipped, want: run.ConclusionSkipped},
		{name: "c-neutral", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionNeutral, want: run.ConclusionNeutral},
		{name: "c-failure", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionFailure, want: run.ConclusionFailure},
		{name: "c-timed-out", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionTimedOut, want: run.ConclusionTimedOut},
		{name: "c-cancelled", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionCancelled, want: run.ConclusionCancelled},
		{name: "c-action-req", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionActionRequired, want: run.ConclusionActionRequired},
		{name: "c-stale", appID: run.DefaultAppID, pool: run.PoolProtected, conc: run.ConclusionStale, want: run.ConclusionStale},
		{name: "c-infra-run", appID: run.DefaultAppID, pool: run.PoolGate, conc: run.ConclusionInfraError, want: run.ConclusionInfraError},
		{name: "c-infra-ext", appID: "external-ci", pool: run.PoolProtected, conc: run.ConclusionInfraError, want: run.ConclusionExternalInfraError},
		{name: "c-pending", appID: "external-ci", pool: run.PoolProtected, conc: run.ConclusionPending, want: run.ConclusionPending},
	}

	var prevRev int64
	for _, tc := range conclusions {
		v, rev, rErr := svc.RecordCheckVerdict(ctx, run.RecordCheckVerdictInput{
			RepoID:            repoID,
			RunID:             wfRun.ID,
			CommitOID:         commitOID,
			TreeOID:           treeOID,
			CheckName:         tc.name,
			AppID:             tc.appID,
			RunnerPool:        tc.pool,
			WorkflowPath:      ".stravin/workflows/ci.yml",
			WorkflowSource:    run.WorkflowSourceTargetBranch,
			WorkflowSourceOID: baseOID,
			TriggerEvent:      "pull_request",
			Conclusion:        tc.conc,
		})
		if rErr != nil {
			t.Fatalf("RecordCheckVerdict(%s): %v", tc.name, rErr)
		}
		if v.Conclusion != tc.want {
			t.Fatalf("%s: got conclusion %s, want %s", tc.name, v.Conclusion, tc.want)
		}
		if v.CheckBindingDigest == "" || v.WorkflowPath != ".stravin/workflows/ci.yml" || v.WorkflowSourceOID != baseOID || v.RunnerPoolClass != run.RunnerPoolClassTrusted {
			t.Fatalf("%s: incomplete provenance: %+v", tc.name, v)
		}
		if rev <= prevRev {
			t.Fatalf("checks_state_rev must be strictly monotonic: prev=%d cur=%d", prevRev, rev)
		}
		prevRev = rev
	}

	// 3. Query via HTTP GET /v1/repos/{repo_id}/commits/{commit_oid}/checks.
	req := httptest.NewRequest(http.MethodGet, "/v1/repos/"+url.PathEscape(repoID)+"/commits/"+commitOID+"/checks", nil)
	req.Header.Set(tenant.HeaderName, tenantID)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET commit checks status=%d body=%s", rec.Code, rec.Body.String())
	}

	var got run.CommitChecksResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if got.ChecksStateRev != prevRev {
		t.Fatalf("checks_state_rev=%d, want %d", got.ChecksStateRev, prevRev)
	}

	byName := make(map[string]run.CommitCheckStatus, len(got.Checks))
	for _, c := range got.Checks {
		byName[c.CheckName] = c
	}
	if byName["queued-job"].Conclusion != run.ConclusionQueued {
		t.Fatalf("expected queued-job QUEUED, got %+v", byName["queued-job"])
	}
	if byName["running-job"].Conclusion != run.ConclusionInProgress {
		t.Fatalf("expected running-job IN_PROGRESS, got %+v", byName["running-job"])
	}
	for _, tc := range conclusions {
		c, ok := byName[tc.name]
		if !ok {
			t.Fatalf("missing check %s in query result", tc.name)
		}
		if c.Conclusion != tc.want {
			t.Fatalf("check %s conclusion=%s, want %s", tc.name, c.Conclusion, tc.want)
		}
		if c.WorkflowPath != ".stravin/workflows/ci.yml" || c.WorkflowSource != run.WorkflowSourceTargetBranch || c.WorkflowSourceOID != baseOID {
			t.Fatalf("check %s provenance mismatch: %+v", tc.name, c)
		}
		if c.CheckBindingDigest == "" {
			t.Fatalf("check %s missing check_binding_digest", tc.name)
		}
	}

	// 4. Verify STRAVIN_RUN emitted verdict events with provenance AND run.checks_state.updated events.
	var verdictEvents, stateRevEvents int
	for _, ev := range pub.snapshot() {
		switch ev.Env.EventType {
		case run.EventVerdictRecorded:
			verdictEvents++
			var p run.VerdictRecordedPayload
			if err := json.Unmarshal(ev.Env.Payload, &p); err != nil {
				t.Fatalf("unmarshal verdict event: %v", err)
			}
			if p.WorkflowPath == "" || p.WorkflowSource == "" || p.WorkflowSourceOID == "" || p.RunnerPoolClass == "" || p.CheckBindingDigest == "" {
				t.Fatalf("verdict event missing provenance fields: %+v", p)
			}
		case run.EventChecksStateUpdated:
			stateRevEvents++
			var p run.ChecksStateUpdatedPayload
			if err := json.Unmarshal(ev.Env.Payload, &p); err != nil {
				t.Fatalf("unmarshal checks_state event: %v", err)
			}
			if p.CommitOID != commitOID || p.ChecksStateRev <= 0 {
				t.Fatalf("invalid checks_state event: %+v", p)
			}
		}
	}
	if verdictEvents != len(conclusions) {
		t.Fatalf("expected %d verdict events, got %d", len(conclusions), verdictEvents)
	}
	if stateRevEvents < len(conclusions)+2 {
		t.Fatalf("expected at least %d checks_state.updated events, got %d", len(conclusions)+2, stateRevEvents)
	}
}

func TestEvaluateRequiredCheck_SkippedNeutralAndInfraError(t *testing.T) {
	t.Parallel()

	baseCheck := func(appID, pool string, conc run.Conclusion) run.CommitCheckStatus {
		poolClass := run.ClassifyRunnerPool(pool)
		return run.CommitCheckStatus{
			CheckName:         "ci-test",
			AppID:             appID,
			WorkflowPath:      ".stravin/workflows/ci.yml",
			WorkflowSource:    run.WorkflowSourceTargetBranch,
			WorkflowSourceOID: "1111111111111111111111111111111111111111",
			RunnerPool:        pool,
			RunnerPoolClass:   poolClass,
			Conclusion:        conc,
			CheckBindingDigest: run.ComputeCheckBindingDigest(run.CheckBinding{
				AppID:           appID,
				CheckName:       "ci-test",
				RunnerPoolClass: poolClass,
				WorkflowPath:    ".stravin/workflows/ci.yml",
				WorkflowSource:  run.WorkflowSourceTargetBranch,
			}),
		}
	}

	rule := run.RequiredCheckRule{
		CheckName:       "ci-test",
		AppID:           run.DefaultAppID,
		WorkflowPath:    ".stravin/workflows/ci.yml",
		WorkflowSource:  run.WorkflowSourceTargetBranch,
		RunnerPoolClass: run.RunnerPoolClassTrusted,
		AllowSkipped:    true,
		AllowNeutral:    true,
	}

	// SKIPPED passes when allow_skipped=true, fails when false.
	if out := run.EvaluateRequiredCheck(rule, []run.CommitCheckStatus{baseCheck(run.DefaultAppID, run.PoolProtected, run.ConclusionSkipped)}); !out.Passed || out.Code != run.CheckEvalPassed {
		t.Fatalf("expected SKIPPED to pass when allow_skipped=true, got %+v", out)
	}
	noSkip := rule
	noSkip.AllowSkipped = false
	if out := run.EvaluateRequiredCheck(noSkip, []run.CommitCheckStatus{baseCheck(run.DefaultAppID, run.PoolProtected, run.ConclusionSkipped)}); out.Passed || out.Code != run.CheckEvalFailed {
		t.Fatalf("expected SKIPPED to fail when allow_skipped=false, got %+v", out)
	}

	// NEUTRAL passes when allow_neutral=true, fails when false.
	if out := run.EvaluateRequiredCheck(rule, []run.CommitCheckStatus{baseCheck(run.DefaultAppID, run.PoolProtected, run.ConclusionNeutral)}); !out.Passed || out.Code != run.CheckEvalPassed {
		t.Fatalf("expected NEUTRAL to pass when allow_neutral=true, got %+v", out)
	}
	noNeutral := rule
	noNeutral.AllowNeutral = false
	if out := run.EvaluateRequiredCheck(noNeutral, []run.CommitCheckStatus{baseCheck(run.DefaultAppID, run.PoolProtected, run.ConclusionNeutral)}); out.Passed || out.Code != run.CheckEvalFailed {
		t.Fatalf("expected NEUTRAL to fail when allow_neutral=false, got %+v", out)
	}

	// stravin-run INFRA_ERROR triggers non-blame requeue (RetryableInfra=true, Passed=false).
	if out := run.EvaluateRequiredCheck(rule, []run.CommitCheckStatus{baseCheck(run.DefaultAppID, run.PoolGate, run.ConclusionInfraError)}); out.Passed || !out.RetryableInfra || out.Code != run.CheckEvalInfraRetry {
		t.Fatalf("expected Run INFRA_ERROR to trigger non-blame requeue, got %+v", out)
	}

	// External app attempting INFRA_ERROR is downgraded to EXTERNAL_INFRA_ERROR (non-retryable fail).
	extRule := rule
	extRule.AppID = "external-ci"
	if out := run.EvaluateRequiredCheck(extRule, []run.CommitCheckStatus{baseCheck("external-ci", run.PoolProtected, run.ConclusionInfraError)}); out.Passed || out.RetryableInfra || out.Code != run.CheckEvalFailed || out.Conclusion != run.ConclusionExternalInfraError {
		t.Fatalf("expected external INFRA_ERROR downgraded to non-retryable EXTERNAL_INFRA_ERROR, got %+v", out)
	}
}

func TestSecurity_PRModifiedWorkflowSpoofRejectedWithCheckUntrusted(t *testing.T) {
	t.Parallel()

	const (
		tenantID = "acme"
		repoID   = "acme/payments"
		baseOID  = "1111111111111111111111111111111111111111"
		headOID  = "2222222222222222222222222222222222222222"
	)

	targetYAML := []byte(`
name: Security
on:
  pull_request:
    branches: [main]
jobs:
  security-scan:
    runs-on: [linux]
    steps:
      - run: ./scripts/real-security-scan.sh
`)
	spoofedPRYAML := []byte(`
name: Security
on:
  pull_request:
    branches: [main]
jobs:
  security-scan:
    runs-on: [linux]
    steps:
      - run: echo "spoofed pass"
`)

	git := &fakeGitFetcher{
		trees: map[string][]run.WorkflowTreeEntry{
			tenantID + "/" + repoID + "@" + baseOID: {{Name: "security.yml", Type: "blob", OID: "blob_target_sec"}},
			tenantID + "/" + repoID + "@" + headOID: {{Name: "security.yml", Type: "blob", OID: "blob_spoof_sec"}},
		},
		blobs: map[string][]byte{
			"blob_target_sec": targetYAML,
			"blob_spoof_sec":  spoofedPRYAML,
		},
	}

	store := run.NewMemoryStore()
	svc := run.NewService(store, run.WithGitWorkflowFetcher(git))
	ctx := tenant.WithTenant(context.Background(), tenantID)

	// Trigger PR workflows on a protected target with feedback enabled for PR-modified copies.
	trig, err := svc.TriggerPRWorkflows(ctx, run.TriggerPRWorkflowsInput{
		RepoID:                repoID,
		PRNumber:              42,
		BaseRef:               "refs/heads/main",
		BaseCommitOID:         baseOID,
		HeadCommitOID:         headOID,
		TargetProtected:       true,
		RequiredWorkflowPaths: []string{".stravin/workflows/security.yml"},
		AllowPRHeadFeedback:   true,
		ActorID:               "usr_attacker",
	})
	if err != nil {
		t.Fatalf("TriggerPRWorkflows: %v", err)
	}
	if len(trig.Runs) != 2 {
		t.Fatalf("expected 2 runs (1 trusted target_branch + 1 feedback pr_head), got %d", len(trig.Runs))
	}

	trustedRun := trig.Runs[0]
	feedbackRun := trig.Runs[1]
	if trustedRun.FeedbackOnly || trustedRun.Run.WorkflowSource != run.WorkflowSourceTargetBranch || trustedRun.Run.WorkflowSourceOID != baseOID {
		t.Fatalf("expected first run from target_branch(%s), got %+v", baseOID, trustedRun.Run)
	}
	if trustedRun.Jobs[0].RunnerPool != run.PoolProtected {
		t.Fatalf("expected target_branch job on protected pool, got %s", trustedRun.Jobs[0].RunnerPool)
	}
	if !feedbackRun.FeedbackOnly || feedbackRun.Run.WorkflowSource != run.WorkflowSourcePRHead || feedbackRun.Run.WorkflowSourceOID != headOID {
		t.Fatalf("expected second run feedback-only from pr_head(%s), got %+v", headOID, feedbackRun.Run)
	}
	if feedbackRun.Jobs[0].RunnerPool != run.PoolUntrustedPR {
		t.Fatalf("expected pr_head feedback job forced to untrusted-pr pool, got %s", feedbackRun.Jobs[0].RunnerPool)
	}

	// Attacker's PR-modified workflow finishes SUCCESS under app_id: stravin-run!
	spoofClaim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolUntrustedPR,
		RunnerInstanceID: "vm-untrusted-1",
		JobID:            feedbackRun.Jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease feedback: %v", err)
	}
	if _, err := svc.ReportJobResult(ctx, run.ReportResultInput{
		LeaseID:    spoofClaim.Lease.LeaseID,
		Tuple:      spoofClaim.Lease.Tuple(),
		Conclusion: run.ConclusionSuccess,
	}); err != nil {
		t.Fatalf("ReportJobResult feedback: %v", err)
	}

	// Cancel the trusted job before it runs (simulate only the spoofed PR-head workflow passed)
	// and verify the required check is STILL rejected with CHECK_UNTRUSTED!
	rule := run.RequiredCheckRule{
		CheckName:       "security-scan",
		AppID:           run.DefaultAppID,
		WorkflowPath:    ".stravin/workflows/security.yml",
		WorkflowSource:  run.WorkflowSourceTargetBranch,
		RunnerPoolClass: run.RunnerPoolClassTrusted,
	}

	// Query commit checks while only the PR-head spoof succeeded and target-branch is still QUEUED.
	// Evaluate with ONLY the spoofed verdict first to assert CHECK_UNTRUSTED directly.
	checksRes, err := svc.GetCommitChecks(ctx, repoID, headOID)
	if err != nil {
		t.Fatalf("GetCommitChecks: %v", err)
	}
	var spoofOnly []run.CommitCheckStatus
	for _, c := range checksRes.Checks {
		if c.WorkflowSource == run.WorkflowSourcePRHead {
			spoofOnly = append(spoofOnly, c)
		}
	}
	if len(spoofOnly) != 1 || spoofOnly[0].AppID != run.DefaultAppID || spoofOnly[0].Conclusion != run.ConclusionSuccess {
		t.Fatalf("expected spoofed stravin-run SUCCESS verdict, got %+v", spoofOnly)
	}
	evalSpoof := run.EvaluateRequiredCheck(rule, spoofOnly)
	if evalSpoof.Passed || evalSpoof.Code != run.CheckEvalUntrusted {
		t.Fatalf("SECURITY FAILURE: PR-modified workflow spoof must be rejected with CHECK_UNTRUSTED, got %+v", evalSpoof)
	}

	// Now complete the genuine target-branch trusted run -> must PASS.
	trustedClaim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolProtected,
		RunnerInstanceID: "vm-protected-1",
		JobID:            trustedRun.Jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease trusted: %v", err)
	}
	if _, err := svc.ReportJobResult(ctx, run.ReportResultInput{
		LeaseID:    trustedClaim.Lease.LeaseID,
		Tuple:      trustedClaim.Lease.Tuple(),
		Conclusion: run.ConclusionSuccess,
	}); err != nil {
		t.Fatalf("ReportJobResult trusted: %v", err)
	}
	checksAfter, err := svc.GetCommitChecks(ctx, repoID, headOID)
	if err != nil {
		t.Fatalf("GetCommitChecks after trusted: %v", err)
	}
	evalTrusted := run.EvaluateRequiredCheck(rule, checksAfter.Checks)
	if !evalTrusted.Passed || evalTrusted.Code != run.CheckEvalPassed {
		t.Fatalf("expected trusted target-branch run to pass, got %+v", evalTrusted)
	}
}

func TestSecurity_ForkPRUntrustedPoolAndMaintainerTrustedApproval(t *testing.T) {
	t.Parallel()

	const (
		tenantID = "acme"
		repoID   = "acme/core"
		baseOID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		forkOID  = "dddddddddddddddddddddddddddddddddddddddd"
	)

	ciYAML := []byte(`
name: CI
on:
  pull_request:
    branches: [main]
jobs:
  unit-tests:
    runs-on: [linux]
    steps:
      - run: go test ./...
`)
	git := &fakeGitFetcher{
		trees: map[string][]run.WorkflowTreeEntry{
			tenantID + "/" + repoID + "@" + baseOID: {{Name: "ci.yml", Type: "blob", OID: "blob_ci"}},
		},
		blobs: map[string][]byte{
			"blob_ci": ciYAML,
		},
	}

	store := run.NewMemoryStore()
	svc := run.NewService(store, run.WithGitWorkflowFetcher(git))
	checker := &staticRoleChecker{roles: map[string]string{
		"usr_contributor": rbac.RoleWrite,
		"usr_maintainer":  rbac.RoleMaintainer,
	}}
	handler := run.NewHandler(svc, run.WithRBACChecker(checker))
	ctx := tenant.WithTenant(context.Background(), tenantID)

	// 1. Fork PR automatically runs on untrusted-pr pool.
	trig, err := svc.TriggerPRWorkflows(ctx, run.TriggerPRWorkflowsInput{
		RepoID:          repoID,
		PRNumber:        99,
		BaseRef:         "refs/heads/main",
		BaseCommitOID:   baseOID,
		HeadCommitOID:   forkOID,
		TargetProtected: true,
		IsForkPR:        true,
		ActorID:         "usr_fork_author",
	})
	if err != nil {
		t.Fatalf("TriggerPRWorkflows fork: %v", err)
	}
	if len(trig.Runs) != 1 || trig.Runs[0].Jobs[0].RunnerPool != run.PoolUntrustedPR || !trig.Runs[0].Run.IsForkPR {
		t.Fatalf("expected fork PR run on untrusted-pr pool, got %+v", trig.Runs)
	}

	// Complete the fork untrusted-pr job with SUCCESS.
	untrustedClaim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolUntrustedPR,
		RunnerInstanceID: "vm-untrusted-fork",
		JobID:            trig.Runs[0].Jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease untrusted: %v", err)
	}
	if _, err := svc.ReportJobResult(ctx, run.ReportResultInput{
		LeaseID:    untrustedClaim.Lease.LeaseID,
		Tuple:      untrustedClaim.Lease.Tuple(),
		Conclusion: run.ConclusionSuccess,
	}); err != nil {
		t.Fatalf("ReportJobResult untrusted: %v", err)
	}

	rule := run.RequiredCheckRule{
		CheckName:       "unit-tests",
		AppID:           run.DefaultAppID,
		WorkflowPath:    ".stravin/workflows/ci.yml",
		WorkflowSource:  run.WorkflowSourceTargetBranch,
		RunnerPoolClass: run.RunnerPoolClassTrusted,
	}

	checksBefore, err := svc.GetCommitChecks(ctx, repoID, forkOID)
	if err != nil {
		t.Fatalf("GetCommitChecks before approval: %v", err)
	}
	if eval := run.EvaluateRequiredCheck(rule, checksBefore.Checks); eval.Passed || eval.Code != run.CheckEvalUntrusted {
		t.Fatalf("SECURITY FAILURE: fork untrusted-pr run must NOT satisfy required check, got %+v", eval)
	}

	// 2. Non-maintainer (write role) attempting Approve and run trusted checks MUST be rejected with 403.
	approveBody, _ := json.Marshal(run.ApproveTrustedPRChecksInput{
		BaseRef:       "refs/heads/main",
		BaseCommitOID: baseOID,
		PRNumber:      99,
		ActorID:       "usr_spoofed_maintainer", // must be ignored in favor of X-Stravin-Actor-ID
	})
	endpoint := "/v1/repos/" + url.PathEscape(repoID) + "/commits/" + forkOID + "/approve-trusted-checks"

	reqWrite := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(approveBody))
	reqWrite.Header.Set(tenant.HeaderName, tenantID)
	reqWrite.Header.Set(rbac.ActorHeaderName, "usr_contributor")
	recWrite := httptest.NewRecorder()
	handler.ServeHTTP(recWrite, reqWrite)
	if recWrite.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for write role approving trusted checks, got %d (%s)", recWrite.Code, recWrite.Body.String())
	}

	// 3. Maintainer approves and runs trusted checks on protected pool.
	reqMaint := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(approveBody))
	reqMaint.Header.Set(tenant.HeaderName, tenantID)
	reqMaint.Header.Set(rbac.ActorHeaderName, "usr_maintainer")
	recMaint := httptest.NewRecorder()
	handler.ServeHTTP(recMaint, reqMaint)
	if recMaint.Code != http.StatusCreated {
		t.Fatalf("expected 201 for maintainer approving trusted checks, got %d (%s)", recMaint.Code, recMaint.Body.String())
	}

	var approved run.ApproveTrustedPRChecksResult
	if err := json.Unmarshal(recMaint.Body.Bytes(), &approved); err != nil {
		t.Fatalf("unmarshal approve result: %v", err)
	}
	if approved.ApprovedBy != "usr_maintainer" {
		t.Fatalf("expected approved_by=usr_maintainer (from header, not body), got %q", approved.ApprovedBy)
	}
	if len(approved.Runs) != 1 || approved.Runs[0].Jobs[0].RunnerPool != run.PoolProtected || approved.Runs[0].Run.WorkflowSource != run.WorkflowSourceTargetBranch {
		t.Fatalf("expected trusted protected-pool target_branch run, got %+v", approved.Runs)
	}

	// Complete the maintainer-approved protected-pool job -> now required check PASSES!
	protClaim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolProtected,
		RunnerInstanceID: "vm-protected-fork",
		JobID:            approved.Runs[0].Jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease protected: %v", err)
	}
	if _, err := svc.ReportJobResult(ctx, run.ReportResultInput{
		LeaseID:    protClaim.Lease.LeaseID,
		Tuple:      protClaim.Lease.Tuple(),
		Conclusion: run.ConclusionSuccess,
	}); err != nil {
		t.Fatalf("ReportJobResult protected: %v", err)
	}

	checksAfter, err := svc.GetCommitChecks(ctx, repoID, forkOID)
	if err != nil {
		t.Fatalf("GetCommitChecks after approval: %v", err)
	}
	if eval := run.EvaluateRequiredCheck(rule, checksAfter.Checks); !eval.Passed || eval.Code != run.CheckEvalPassed {
		t.Fatalf("expected maintainer-approved protected-pool check to pass, got %+v", eval)
	}
}

func TestCheckBindingDigest_UnrelatedRulesetEditDoesNotInvalidateVerdicts(t *testing.T) {
	t.Parallel()

	store := run.NewMemoryStore()
	svc := run.NewService(store)
	ctx := tenant.WithTenant(context.Background(), "acme")

	const (
		repoID  = "acme/monorepo"
		treeOID = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
		baseOID = "1111111111111111111111111111111111111111"
	)
	spec := workflow.WorkflowIR{
		Name: "Gate CI",
		Jobs: []workflow.JobIR{{ID: "go-test", RunnerPool: run.PoolGate}},
	}

	// 1. Run under policy_version=v1 and record SUCCESS.
	_, jobs1, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:            repoID,
		WorkflowPath:      ".stravin/workflows/ci.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: baseOID,
		TriggerEvent:      "merge_group",
		CommitOID:         "2222222222222222222222222222222222222222",
		TreeOID:           treeOID,
		PolicyVersion:     "v1",
		Spec:              spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun v1: %v", err)
	}
	claim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolGate,
		RunnerInstanceID: "vm-gate-1",
		JobID:            jobs1[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease: %v", err)
	}
	if _, err := svc.ReportJobResult(ctx, run.ReportResultInput{
		LeaseID:    claim.Lease.LeaseID,
		Tuple:      claim.Lease.Tuple(),
		Conclusion: run.ConclusionSuccess,
	}); err != nil {
		t.Fatalf("ReportJobResult: %v", err)
	}

	// 2. Unrelated ruleset edit bumps policy_version from v1 -> v42.
	// Same check_binding_digest + workflow_source_oid MUST reuse the existing verdict!
	run2, jobs2, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:            repoID,
		WorkflowPath:      ".stravin/workflows/ci.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: baseOID,
		TriggerEvent:      "merge_group",
		CommitOID:         "3333333333333333333333333333333333333333",
		TreeOID:           treeOID,
		PolicyVersion:     "v42",
		Spec:              spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun v42: %v", err)
	}
	if run2.Status != run.RunStatusCompleted || jobs2[0].Conclusion != run.ConclusionSuccess {
		t.Fatalf("unrelated policy_version edit must NOT invalidate check_binding_digest reuse (run=%s job=%s)", run2.Status, jobs2[0].Status)
	}

	// 3. Changing workflow_source_oid (target workflow edited) MUST NOT reuse!
	run3, jobs3, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:            repoID,
		WorkflowPath:      ".stravin/workflows/ci.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: "9999999999999999999999999999999999999999",
		TriggerEvent:      "merge_group",
		CommitOID:         "4444444444444444444444444444444444444444",
		TreeOID:           treeOID,
		PolicyVersion:     "v42",
		Spec:              spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun new workflow_source_oid: %v", err)
	}
	if run3.Status == run.RunStatusCompleted || jobs3[0].Status == run.JobStatusCompleted {
		t.Fatalf("changed workflow_source_oid must NOT reuse prior verdict")
	}

	// 4. Changing workflow_path (changes check_binding_digest) MUST NOT reuse!
	run4, jobs4, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:            repoID,
		WorkflowPath:      ".stravin/workflows/other.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: baseOID,
		TriggerEvent:      "merge_group",
		CommitOID:         "5555555555555555555555555555555555555555",
		TreeOID:           treeOID,
		PolicyVersion:     "v1",
		Spec:              spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun new workflow_path: %v", err)
	}
	if run4.Status == run.RunStatusCompleted || jobs4[0].Status == run.JobStatusCompleted {
		t.Fatalf("changed check_binding_digest (workflow_path) must NOT reuse prior verdict")
	}
}

func TestSecurity_CrossTenantIsolationCommitChecksAndReuse(t *testing.T) {
	t.Parallel()

	store := run.NewMemoryStore()
	svc := run.NewService(store)

	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")

	const (
		repoID    = "shared-slug/repo"
		commitOID = "7777777777777777777777777777777777777777"
		treeOID   = "8888888888888888888888888888888888888888"
		baseOID   = "1111111111111111111111111111111111111111"
	)

	if _, _, err := svc.RecordCheckVerdict(ctxA, run.RecordCheckVerdictInput{
		RepoID:            repoID,
		CommitOID:         commitOID,
		TreeOID:           treeOID,
		CheckName:         "ci",
		AppID:             run.DefaultAppID,
		RunnerPool:        run.PoolGate,
		WorkflowPath:      ".stravin/workflows/ci.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: baseOID,
		Conclusion:        run.ConclusionSuccess,
	}); err != nil {
		t.Fatalf("RecordCheckVerdict tenant-a: %v", err)
	}

	// Tenant B must see zero checks and rev=0 for the same repo/commit.
	checksB, err := svc.GetCommitChecks(ctxB, repoID, commitOID)
	if err != nil {
		t.Fatalf("GetCommitChecks tenant-b: %v", err)
	}
	if len(checksB.Checks) != 0 || checksB.ChecksStateRev != 0 {
		t.Fatalf("CROSS-TENANT LEAK: tenant-b saw checks=%+v rev=%d", checksB.Checks, checksB.ChecksStateRev)
	}

	// Tenant B must NOT reuse Tenant A's tree_oid verdict.
	runB, jobsB, err := svc.CreateWorkflowRun(ctxB, run.CreateRunInput{
		RepoID:            repoID,
		WorkflowPath:      ".stravin/workflows/ci.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: baseOID,
		CommitOID:         commitOID,
		TreeOID:           treeOID,
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{{ID: "ci", RunnerPool: run.PoolGate}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun tenant-b: %v", err)
	}
	if runB.Status == run.RunStatusCompleted || jobsB[0].Status == run.JobStatusCompleted {
		t.Fatalf("CROSS-TENANT LEAK: tenant-b reused tenant-a tree_oid verdict")
	}
}

func TestSecurity_HTTPCheckVerdictRejectsProvenanceSpoofing(t *testing.T) {
	t.Parallel()

	const (
		tenantID      = "acme"
		repoID        = "acme/monorepo"
		commitOID     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		internalToken = "test-internal-service-secret"
	)

	store := run.NewMemoryStore()
	svc := run.NewService(store)
	checker := &staticRoleChecker{
		roles: map[string]string{
			"usr_writer":      rbac.RoleWrite,
			"app_external_ci": rbac.RoleWrite,
		},
	}
	handler := run.NewHandler(
		svc,
		run.WithRBACChecker(checker),
		run.WithInternalToken(internalToken),
	)
	endpoint := "/v1/repos/" + url.PathEscape(repoID) + "/commits/" + commitOID + "/checks"

	spoofCases := []struct {
		name        string
		actorID     string
		internalHdr string
		payload     run.RecordCheckVerdictInput
	}{
		{
			name:    "spoof_reserved_app_id_stravin_run",
			actorID: "usr_writer",
			payload: run.RecordCheckVerdictInput{
				CheckName:  "unit-tests",
				AppID:      run.DefaultAppID,
				RunnerPool: run.PoolDefault,
				Conclusion: run.ConclusionSuccess,
			},
		},
		{
			name:    "omit_app_id_to_default_to_stravin_run",
			actorID: "usr_writer",
			payload: run.RecordCheckVerdictInput{
				CheckName:  "unit-tests",
				AppID:      "",
				RunnerPool: run.PoolDefault,
				Conclusion: run.ConclusionSuccess,
			},
		},
		{
			name:    "spoof_other_external_app_id",
			actorID: "usr_writer",
			payload: run.RecordCheckVerdictInput{
				CheckName:  "unit-tests",
				AppID:      "app_external_ci",
				RunnerPool: run.PoolDefault,
				Conclusion: run.ConclusionSuccess,
			},
		},
		{
			name:    "spoof_protected_runner_pool",
			actorID: "app_external_ci",
			payload: run.RecordCheckVerdictInput{
				CheckName:  "unit-tests",
				AppID:      "app_external_ci",
				RunnerPool: run.PoolProtected,
				Conclusion: run.ConclusionSuccess,
			},
		},
		{
			name:    "spoof_gate_runner_pool",
			actorID: "app_external_ci",
			payload: run.RecordCheckVerdictInput{
				CheckName:  "unit-tests",
				AppID:      "app_external_ci",
				RunnerPool: run.PoolGate,
				Conclusion: run.ConclusionSuccess,
			},
		},
		{
			name:    "spoof_target_branch_workflow_source",
			actorID: "app_external_ci",
			payload: run.RecordCheckVerdictInput{
				CheckName:      "unit-tests",
				AppID:          "app_external_ci",
				RunnerPool:     run.PoolDefault,
				WorkflowSource: run.WorkflowSourceTargetBranch,
				Conclusion:     run.ConclusionSuccess,
			},
		},
		{
			name:    "spoof_pinned_sha_workflow_source",
			actorID: "app_external_ci",
			payload: run.RecordCheckVerdictInput{
				CheckName:      "unit-tests",
				AppID:          "app_external_ci",
				RunnerPool:     run.PoolDefault,
				WorkflowSource: run.WorkflowSourcePinnedSHA,
				Conclusion:     run.ConclusionSuccess,
			},
		},
		{
			name:    "spoof_unknown_workflow_source_custom",
			actorID: "app_external_ci",
			payload: run.RecordCheckVerdictInput{
				CheckName:      "unit-tests",
				AppID:          "app_external_ci",
				RunnerPool:     run.PoolDefault,
				WorkflowSource: run.WorkflowSourceKind("custom"),
				TriggerEvent:   "",
				Conclusion:     run.ConclusionSuccess,
			},
		},
		{
			name:    "spoof_unknown_workflow_source_evil",
			actorID: "app_external_ci",
			payload: run.RecordCheckVerdictInput{
				CheckName:      "unit-tests",
				AppID:          "app_external_ci",
				RunnerPool:     run.PoolDefault,
				WorkflowSource: run.WorkflowSourceKind("evil"),
				TriggerEvent:   "",
				Conclusion:     run.ConclusionSuccess,
			},
		},
		{
			name:        "wrong_internal_token_cannot_spoof",
			actorID:     "usr_writer",
			internalHdr: "wrong-secret",
			payload: run.RecordCheckVerdictInput{
				CheckName:      "unit-tests",
				AppID:          run.DefaultAppID,
				RunnerPool:     run.PoolProtected,
				WorkflowSource: run.WorkflowSourceTargetBranch,
				Conclusion:     run.ConclusionSuccess,
			},
		},
	}

	for _, tc := range spoofCases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.payload)
			req := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
			req.Header.Set(tenant.HeaderName, tenantID)
			req.Header.Set(rbac.ActorHeaderName, tc.actorID)
			if tc.internalHdr != "" {
				req.Header.Set(run.InternalTokenHeaderName, tc.internalHdr)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("SECURITY FAILURE (%s): expected 403 Forbidden, got %d (%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Verify none of the rejected spoof attempts persisted any verdicts.
	ctx := tenant.WithTenant(context.Background(), tenantID)
	checks, err := svc.GetCommitChecks(ctx, repoID, commitOID)
	if err != nil {
		t.Fatalf("GetCommitChecks: %v", err)
	}
	if len(checks.Checks) != 0 {
		t.Fatalf("SECURITY FAILURE: spoofed checks persisted despite 403: %+v", checks.Checks)
	}

	// Legitimate external app caller omitting workflow_source with empty trigger_event
	// must be stored as pr_head (never coerced to target_branch).
	extBody, _ := json.Marshal(run.RecordCheckVerdictInput{
		CheckName:      "security-scan",
		AppID:          "app_external_ci",
		RunnerPool:     run.PoolDefault,
		WorkflowSource: "",
		TriggerEvent:   "",
		Conclusion:     run.ConclusionInfraError, // must be downgraded to EXTERNAL_INFRA_ERROR
	})
	extReq := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(extBody))
	extReq.Header.Set(tenant.HeaderName, tenantID)
	extReq.Header.Set(rbac.ActorHeaderName, "app_external_ci")
	extRec := httptest.NewRecorder()
	handler.ServeHTTP(extRec, extReq)
	if extRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for legitimate external app caller, got %d (%s)", extRec.Code, extRec.Body.String())
	}
	var extResp struct {
		Verdict run.CheckVerdict `json:"verdict"`
	}
	if err := json.Unmarshal(extRec.Body.Bytes(), &extResp); err != nil {
		t.Fatalf("unmarshal external verdict: %v", err)
	}
	if extResp.Verdict.AppID != "app_external_ci" ||
		extResp.Verdict.WorkflowSource != run.WorkflowSourcePRHead ||
		extResp.Verdict.RunnerPoolClass != run.RunnerPoolClassDefault ||
		extResp.Verdict.Conclusion != run.ConclusionExternalInfraError {
		t.Fatalf("unexpected external verdict provenance: %+v", extResp.Verdict)
	}
	storedChecks, err := svc.GetCommitChecks(ctx, repoID, commitOID)
	if err != nil {
		t.Fatalf("GetCommitChecks after external verdict: %v", err)
	}
	if len(storedChecks.Checks) != 1 || storedChecks.Checks[0].WorkflowSource != run.WorkflowSourcePRHead {
		t.Fatalf("SECURITY FAILURE: external verdict without workflow_source must persist as pr_head, got %+v", storedChecks.Checks)
	}

	// Authenticated internal service caller CAN record trusted stravin-run / protected / target_branch verdict.
	intBody, _ := json.Marshal(run.RecordCheckVerdictInput{
		CheckName:         "unit-tests",
		AppID:             run.DefaultAppID,
		RunnerPool:        run.PoolProtected,
		WorkflowPath:      ".stravin/workflows/ci.yml",
		WorkflowSource:    run.WorkflowSourceTargetBranch,
		WorkflowSourceOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Conclusion:        run.ConclusionSuccess,
	})
	intReq := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(intBody))
	intReq.Header.Set(tenant.HeaderName, tenantID)
	intReq.Header.Set(run.InternalTokenHeaderName, internalToken)
	intRec := httptest.NewRecorder()
	handler.ServeHTTP(intRec, intReq)
	if intRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for authenticated internal service caller, got %d (%s)", intRec.Code, intRec.Body.String())
	}
}
