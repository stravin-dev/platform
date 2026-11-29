package run_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

type recordedEvent struct {
	Subject string
	Env     events.Envelope
}

type mockEventPublisher struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (m *mockEventPublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	m.mu.Lock()
	m.events = append(m.events, recordedEvent{Subject: subject, Env: env})
	m.mu.Unlock()
	return nil
}

func (m *mockEventPublisher) snapshot() []recordedEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]recordedEvent, len(m.events))
	copy(out, m.events)
	return out
}

func TestTemporalDAGWorkflow_MatrixNeedsAndTreeOIDReuse(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	var (
		mu             sync.Mutex
		executionOrder []string
		reuseChecks    []run.TreeOIDReuseKey
	)

	acts := &run.DAGActivities{
		CheckReuse: func(_ context.Context, key run.TreeOIDReuseKey) (run.CheckVerdict, bool, error) {
			mu.Lock()
			reuseChecks = append(reuseChecks, key)
			mu.Unlock()
			// Simulate lint already passing for this exact 7-tuple.
			if key.CheckName == "lint" && key.RunnerPool == run.PoolDefault && key.PolicyVersion == "v1" {
				return run.CheckVerdict{Conclusion: run.ConclusionSuccess}, true, nil
			}
			return run.CheckVerdict{}, false, nil
		},
		DispatchJob: func(_ context.Context, in run.JobDispatchInput) (run.JobDispatchResult, error) {
			mu.Lock()
			executionOrder = append(executionOrder, in.Node.JobKey)
			mu.Unlock()
			return run.JobDispatchResult{
				JobKey:     in.Node.JobKey,
				Conclusion: run.ConclusionSuccess,
			}, nil
		},
		CompleteRun: func(_ context.Context, _ run.CompleteRunInput) error {
			return nil
		},
	}
	env.RegisterActivity(acts)

	spec := workflow.WorkflowIR{
		SchemaVersion: workflow.SchemaVersion,
		Name:          "CI",
		Jobs: []workflow.JobIR{
			{ID: "lint", Name: "Lint", RunnerPool: run.PoolDefault},
			{
				ID:         "test",
				Name:       "Test",
				Needs:      []string{"lint"},
				RunnerPool: run.PoolDefault,
				Strategy: &workflow.MatrixStrategyIR{
					Dimensions: map[string][]string{
						"os": {"linux", "macos"},
						"go": {"1.26"},
					},
					Exclude: []map[string]string{{"os": "macos", "go": "1.26"}},
					Include: []map[string]string{{"os": "linux", "go": "1.26-race"}},
				},
			},
			{ID: "package", Name: "Package", Needs: []string{"test"}, RunnerPool: run.PoolDefault},
		},
	}

	env.ExecuteWorkflow(run.ExecuteDAGWorkflow, run.WorkflowExecutionInput{
		TenantID:      "acme",
		RepoID:        "platform",
		RunID:         "run_1",
		CommitOID:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		TreeOID:       "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		AppID:         run.DefaultAppID,
		PolicyVersion: "v1",
		Spec:          spec,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	var res run.WorkflowExecutionResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("get workflow result: %v", err)
	}
	if res.Conclusion != run.ConclusionSuccess {
		t.Fatalf("expected SUCCESS, got %s", res.Conclusion)
	}
	if len(res.ReusedJobKeys) != 1 || res.ReusedJobKeys[0] != "lint" {
		t.Fatalf("expected lint reused from tree_oid, got %v", res.ReusedJobKeys)
	}
	if len(res.JobOutcomes) != 4 {
		t.Fatalf("expected 4 expanded jobs (lint + 2 matrix tests + package), got %v", res.JobOutcomes)
	}
	// Package must run after both matrix test shards.
	if executionOrder[len(executionOrder)-1] != "package" {
		t.Fatalf("expected package last after fan-in, order=%v", executionOrder)
	}
	if len(reuseChecks) != 4 {
		t.Fatalf("expected 4 tree_oid reuse checks, got %d", len(reuseChecks))
	}
}

func TestTemporalDAGWorkflow_CancelPropagation(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	var cancelCalled bool
	var mu sync.Mutex

	acts := &run.DAGActivities{
		DispatchJob: func(ctx context.Context, in run.JobDispatchInput) (run.JobDispatchResult, error) {
			<-ctx.Done()
			return run.JobDispatchResult{JobKey: in.Node.JobKey, Conclusion: run.ConclusionCancelled}, ctx.Err()
		},
		CancelRun: func(_ context.Context, _ run.CancelRunInput) error {
			mu.Lock()
			cancelCalled = true
			mu.Unlock()
			return nil
		},
	}
	env.RegisterActivity(acts)
	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 10*time.Millisecond)

	env.ExecuteWorkflow(run.ExecuteDAGWorkflow, run.WorkflowExecutionInput{
		TenantID: "acme",
		RepoID:   "platform",
		RunID:    "run_cancel",
		Spec: workflow.WorkflowIR{
			Name: "Slow",
			Jobs: []workflow.JobIR{{ID: "slow"}},
		},
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected cancelled workflow to complete")
	}
	mu.Lock()
	gotCancel := cancelCalled
	mu.Unlock()
	if !gotCancel {
		t.Fatal("expected CancelRunActivity to be invoked on workflow cancel")
	}
}

func TestService_TreeOIDReusePartitioning(t *testing.T) {
	store := run.NewMemoryStore()
	pub := &mockEventPublisher{}
	svc := run.NewService(store, run.WithEventPublisher(pub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	spec := workflow.WorkflowIR{
		Name: "CI",
		Jobs: []workflow.JobIR{
			{ID: "unit", RunnerPool: run.PoolUntrustedPR},
		},
	}

	// 1. Run on untrusted-pr and record SUCCESS verdict for tree_oid.
	wfRun, jobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:        "repo-1",
		CommitOID:     "1111111111111111111111111111111111111111",
		TreeOID:       "tttttttttttttttttttttttttttttttttttttttt",
		PolicyVersion: "v1",
		Spec:          spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}
	claim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolUntrustedPR,
		RunnerInstanceID: "vm-1",
		JobID:            jobs[0].ID,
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

	// 2. Same tree_oid on gate pool MUST NOT reuse untrusted-pr verdict!
	gateSpec := workflow.WorkflowIR{
		Name: "Gate",
		Jobs: []workflow.JobIR{{ID: "unit", RunnerPool: run.PoolGate}},
	}
	gateRun, gateJobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:        "repo-1",
		CommitOID:     "2222222222222222222222222222222222222222",
		TreeOID:       wfRun.TreeOID,
		PolicyVersion: "v1",
		Spec:          gateSpec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun gate: %v", err)
	}
	if gateRun.Status == run.RunStatusCompleted || gateJobs[0].Status == run.JobStatusCompleted {
		t.Fatalf("gate pool must NOT reuse untrusted-pr verdict (run=%s job=%s)", gateRun.Status, gateJobs[0].Status)
	}

	// 3. Same tree_oid on untrusted-pr + same policy_version DOES reuse!
	reusedRun, reusedJobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:        "repo-1",
		CommitOID:     "3333333333333333333333333333333333333333",
		TreeOID:       wfRun.TreeOID,
		PolicyVersion: "v1",
		Spec:          spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun reused: %v", err)
	}
	if reusedRun.Status != run.RunStatusCompleted || reusedJobs[0].Conclusion != run.ConclusionSuccess {
		t.Fatalf("expected immediate tree_oid reuse completion, got run=%s job=%s", reusedRun.Status, reusedJobs[0].Status)
	}

	// 4. Verify run.job.queued events contain ZERO embedded Git tokens.
	for _, ev := range pub.snapshot() {
		if ev.Env.EventType == run.EventJobQueued {
			raw := string(ev.Env.Payload)
			if strings.Contains(raw, "token") || strings.Contains(raw, "secret") {
				t.Fatalf("run.job.queued must not embed tokens or secrets: %s", raw)
			}
		}
	}
}

func TestLease_PoolIsolationSixTupleCancelAndSSELogs(t *testing.T) {
	blobs, err := run.NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1")
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	svc := run.NewService(run.NewMemoryStore(), run.WithBlobStorage(blobs))
	srv := httptest.NewServer(run.NewHandler(svc))
	defer srv.Close()
	blobs.SetBaseURL(srv.URL)

	ctx := tenant.WithTenant(context.Background(), "acme")

	// Create a gate-pool run.
	wfRun, jobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:    "repo-1",
		CommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Spec: workflow.WorkflowIR{
			Name: "Gate",
			Jobs: []workflow.JobIR{{ID: "merge-check", RunnerPool: run.PoolGate}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}

	// untrusted-pr MUST NOT be able to lease a gate job.
	if _, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolUntrustedPR,
		RunnerInstanceID: "evil-vm",
		JobID:            jobs[0].ID,
	}); !errors.Is(err, run.ErrPoolIsolationViolation) {
		t.Fatalf("expected ErrPoolIsolationViolation, got %v", err)
	}

	// Authorized gate runner claims lease.
	claim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolGate,
		RunnerInstanceID: "gate-vm-1",
		JobID:            jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease gate: %v", err)
	}

	// Wrong runner_instance_id fails 6-tuple verification.
	badTuple := claim.Lease.Tuple()
	badTuple.RunnerInstanceID = "impostor-vm"
	if _, err := svc.HeartbeatJobLease(ctx, run.HeartbeatInput{
		LeaseID: claim.Lease.LeaseID,
		Tuple:   badTuple,
	}); !errors.Is(err, run.ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch, got %v", err)
	}

	// Stream logs via SSE while runner appends chunks.
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.URL+"/v1/run/jobs/"+jobs[0].ID+"/logs/stream", nil)
	sseReq.Header.Set(tenant.HeaderName, "acme")
	sseResp, err := srv.Client().Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	if _, err := svc.AppendJobLogs(ctx, run.AppendLogsInput{
		LeaseID: claim.Lease.LeaseID,
		Tuple:   claim.Lease.Tuple(),
		Chunks: []run.LogChunk{
			{StepID: "build", Data: "compiling...\n"},
		},
	}); err != nil {
		t.Fatalf("AppendJobLogs: %v", err)
	}

	// Cancel run and verify <200ms cancel propagation + immediate JWT revocation.
	startCancel := time.Now()
	if _, err := svc.CancelWorkflowRun(ctx, wfRun.ID, "evicted"); err != nil {
		t.Fatalf("CancelWorkflowRun: %v", err)
	}
	hb, err := svc.HeartbeatJobLease(ctx, run.HeartbeatInput{
		LeaseID: claim.Lease.LeaseID,
		Tuple:   claim.Lease.Tuple(),
	})
	if err != nil {
		t.Fatalf("HeartbeatJobLease after cancel: %v", err)
	}
	if !hb.CancelRequested {
		t.Fatal("expected cancel_requested=true after CancelWorkflowRun")
	}
	if elapsed := time.Since(startCancel); elapsed > 200*time.Millisecond {
		t.Fatalf("cancel propagation exceeded 200ms SLA: %v", elapsed)
	}

	// Verify runtime token jti was immediately revoked.
	if _, err := svc.Tokens().Verify(claim.Lease.RuntimeToken, run.AudienceRunRuntime); !errors.Is(err, run.ErrUnauthenticated) {
		t.Fatalf("expected revoked token to fail with ErrUnauthenticated, got %v", err)
	}

	// Verify SSE received our log event and eof.
	scanner := bufio.NewScanner(sseResp.Body)
	var sawLog, sawEOF bool
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "compiling...") {
			sawLog = true
		}
		if line == "event: eof" {
			sawEOF = true
			break
		}
	}
	if !sawLog || !sawEOF {
		t.Fatalf("expected SSE log and eof, sawLog=%v sawEOF=%v", sawLog, sawEOF)
	}
}

func TestRegionalPlacement_HomeDefaultOptInAndResidencyLock(t *testing.T) {
	svc := run.NewService(run.NewMemoryStore())
	svc.SetRepoHomeRegion("acme", "repo-eu", "eu-west-1")

	// Default uses repo home region.
	dec, err := svc.ResolvePlacement("acme", "repo-eu", run.PoolDefault, []string{"linux-amd64"})
	if err != nil {
		t.Fatalf("default placement: %v", err)
	}
	if dec.Region != "eu-west-1" || !dec.EndpointOverrideAllowed {
		t.Fatalf("unexpected default placement: %+v", dec)
	}

	// Opt-in multi-region via runs-on label.
	dec, err = svc.ResolvePlacement("acme", "repo-eu", run.PoolDefault, []string{"region:us-east-1", "gpu"})
	if err != nil {
		t.Fatalf("opt-in multi-region: %v", err)
	}
	if dec.Region != "us-east-1" {
		t.Fatalf("expected us-east-1, got %s", dec.Region)
	}

	// Enable tenant residency lock.
	svc.SetTenantPolicy("acme", run.TenantPlacementPolicy{
		HomeRegion:     "eu-west-1",
		HomeRegionOnly: true,
	})
	if _, err := svc.ResolvePlacement("acme", "repo-eu", run.PoolDefault, []string{"region:us-east-1"}); !errors.Is(err, run.ErrResidencyViolation) {
		t.Fatalf("expected ErrResidencyViolation, got %v", err)
	}
	locked, err := svc.ResolvePlacement("acme", "repo-eu", run.PoolDefault, []string{"linux-amd64"})
	if err != nil {
		t.Fatalf("home region under residency lock: %v", err)
	}
	if locked.EndpointOverrideAllowed {
		t.Fatal("expected EndpointOverrideAllowed=false when HomeRegionOnly=true")
	}
}

func TestCache_BranchScopePoisoningIsolationAndLRU(t *testing.T) {
	blobs, err := run.NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1")
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	// Small 100-byte quota to test LRU eviction deterministically.
	svc := run.NewService(run.NewMemoryStore(), run.WithBlobStorage(blobs), run.WithCacheQuotaBytes(100))
	ctx := tenant.WithTenant(context.Background(), "acme")

	mainClaims := run.RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "monorepo",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      run.PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	prClaims := run.RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "monorepo",
		RefScope:        "refs/pull/42/merge",
		BaseRefScope:    "refs/heads/release-2",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      run.PoolUntrustedPR,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	gateClaims := run.RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "monorepo",
		RefScope:        "refs/stravin/gate/main",
		BaseRefScope:    "refs/pull/42/merge", // even if somehow set, gate MUST ignore PR scope
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      run.PoolGate,
		Scopes:          []string{"cache:read", "cache:write"},
	}

	// 1. Default branch commits cache entry "go-v1".
	resMain, err := svc.ReserveCache(ctx, mainClaims, run.ReserveCacheInput{
		PrimaryKey: "go-linux-main-1",
		Version:    "v1",
	})
	if err != nil {
		t.Fatalf("ReserveCache main: %v", err)
	}
	// Duplicate reserve returns ErrCacheReservationInFlight (409).
	if _, err := svc.ReserveCache(ctx, mainClaims, run.ReserveCacheInput{
		PrimaryKey: "go-linux-main-1",
		Version:    "v1",
	}); !errors.Is(err, run.ErrCacheReservationInFlight) {
		t.Fatalf("expected ErrCacheReservationInFlight, got %v", err)
	}
	if _, err := svc.CommitCache(ctx, mainClaims, resMain.CacheID, run.CommitCacheInput{
		UploadID:      resMain.UploadID,
		ArchiveSHA256: "sha-main",
		TotalBytes:    40,
		ETags:         []run.PartETag{{PartNumber: 1, ETag: `"e1"`}},
	}); err != nil {
		t.Fatalf("CommitCache main: %v", err)
	}

	// 2. untrusted-pr CANNOT write to refs/heads/main.
	poisonClaims := prClaims
	poisonClaims.RefScope = "refs/heads/main"
	if _, err := svc.ReserveCache(ctx, poisonClaims, run.ReserveCacheInput{
		PrimaryKey: "poison-key",
		Version:    "v1",
	}); !errors.Is(err, run.ErrPoolIsolationViolation) {
		t.Fatalf("expected ErrPoolIsolationViolation when untrusted-pr writes to main, got %v", err)
	}

	// 3. untrusted-pr writes to its own PR scope "refs/pull/42/merge".
	resPR, err := svc.ReserveCache(ctx, prClaims, run.ReserveCacheInput{
		PrimaryKey: "go-linux-pr42",
		Version:    "v1",
	})
	if err != nil {
		t.Fatalf("ReserveCache pr: %v", err)
	}
	if _, err := svc.CommitCache(ctx, prClaims, resPR.CacheID, run.CommitCacheInput{
		UploadID:      resPR.UploadID,
		ArchiveSHA256: "sha-pr42",
		TotalBytes:    40,
		ETags:         []run.PartETag{{PartNumber: 1, ETag: `"e2"`}},
	}); err != nil {
		t.Fatalf("CommitCache pr: %v", err)
	}

	// 4. PR lookup falls back to main via restore_keys when exact misses.
	prHit, err := svc.LookupCache(ctx, prClaims, run.LookupCacheInput{
		PrimaryKey:  "go-linux-pr42-new",
		RestoreKeys: []string{"go-linux-main-"},
		Version:     "v1",
	})
	if err != nil || prHit.CacheHit != run.CacheHitRestore || prHit.MatchedScope != "refs/heads/main" {
		t.Fatalf("expected PR restore hit from main, got %+v err=%v", prHit, err)
	}

	// 5. Gate pool MUST NEVER read untrusted PR cache entry!
	gateLookup, err := svc.LookupCache(ctx, gateClaims, run.LookupCacheInput{
		PrimaryKey:  "go-linux-pr42",
		RestoreKeys: []string{"go-linux-pr"},
		Version:     "v1",
	})
	if err != nil {
		t.Fatalf("LookupCache gate: %v", err)
	}
	if gateLookup.CacheHit != run.CacheHitMiss {
		t.Fatalf("gate pool MUST NOT read untrusted PR cache, got %+v", gateLookup)
	}

	// 6. Trigger LRU quota eviction (total > 100 bytes evicts oldest accessed entry).
	resBig, err := svc.ReserveCache(ctx, mainClaims, run.ReserveCacheInput{
		PrimaryKey: "go-linux-main-big",
		Version:    "v1",
	})
	if err != nil {
		t.Fatalf("ReserveCache big: %v", err)
	}
	if _, err := svc.CommitCache(ctx, mainClaims, resBig.CacheID, run.CommitCacheInput{
		UploadID:      resBig.UploadID,
		ArchiveSHA256: "sha-big",
		TotalBytes:    70,
		ETags:         []run.PartETag{{PartNumber: 1, ETag: `"e3"`}},
	}); err != nil {
		t.Fatalf("CommitCache big: %v", err)
	}

	// The oldest entry ("go-linux-main-1" or "go-linux-pr42") should be evicted so total <= 90.
	afterMain, _ := svc.LookupCache(ctx, mainClaims, run.LookupCacheInput{
		PrimaryKey: "go-linux-main-big",
		Version:    "v1",
	})
	if afterMain.CacheHit != run.CacheHitExact {
		t.Fatalf("expected newest entry retained after LRU eviction, got %+v", afterMain)
	}
}

func TestArtifacts_HTTPMultipartUploadFinalizeListDownload(t *testing.T) {
	blobs, err := run.NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1")
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	svc := run.NewService(run.NewMemoryStore(), run.WithBlobStorage(blobs))
	srv := httptest.NewServer(run.NewHandler(svc))
	defer srv.Close()
	blobs.SetBaseURL(srv.URL)

	tok, _, err := svc.Tokens().MintRuntimeToken(run.RuntimeTokenClaims{
		Subject:         "job_1",
		TenantID:        "acme",
		RepoID:          "platform",
		RunID:           "run_1",
		JobID:           "job_1",
		AttemptID:       "att_01",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      run.PoolDefault,
		Scopes:          []string{"artifact:read", "artifact:write"},
	}, run.MaxRuntimeTokenTTL)
	if err != nil {
		t.Fatalf("MintRuntimeToken: %v", err)
	}

	doJSON := func(method, path string, body any) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req, _ := http.NewRequestWithContext(context.Background(), method, srv.URL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// 1. Create artifact with 1 initial part.
	createResp := doJSON(http.MethodPost, "/v1/artifacts", run.CreateArtifactInput{
		Name:             "dist-linux-amd64",
		RetentionDays:    30,
		InitialPartCount: 1,
	})
	defer func() { _ = createResp.Body.Close() }()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", createResp.StatusCode)
	}
	var created run.CreateArtifactResult
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create: %v", err)
	}

	// 2. Mint part 2 via POST /v1/artifacts/{id}/parts.
	partsResp := doJSON(http.MethodPost, "/v1/artifacts/"+created.ArtifactID+"/parts", map[string]any{
		"upload_id":         created.UploadID,
		"start_part_number": 2,
		"count":             1,
	})
	defer func() { _ = partsResp.Body.Close() }()
	if partsResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on parts, got %d", partsResp.StatusCode)
	}
	var minted struct {
		Parts []run.PresignedPart `json:"parts"`
	}
	_ = json.NewDecoder(partsResp.Body).Decode(&minted)

	// 3. PUT part 1 and part 2 bytes directly to loopback blob URLs.
	putPart := func(u string, data []byte) string {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut, u, bytes.NewReader(data))
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("PUT %s: %v", u, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s status=%d", u, resp.StatusCode)
		}
		return resp.Header.Get("ETag")
	}
	etag1 := putPart(created.Parts[0].UploadURL, []byte("hello-"))
	etag2 := putPart(minted.Parts[0].UploadURL, []byte("artifact"))

	// 4. Finalize with SHA-256 manifest.
	finResp := doJSON(http.MethodPost, "/v1/artifacts/"+created.ArtifactID+"/finalize", run.FinalizeArtifactInput{
		UploadID:      created.UploadID,
		ArchiveSHA256: "abc123",
		TotalBytes:    14,
		FileCount:     1,
		ETags: []run.PartETag{
			{PartNumber: 1, ETag: etag1},
			{PartNumber: 2, ETag: etag2},
		},
		SHA256Manifest: []run.ArtifactManifestEntry{
			{Path: "bin/stravin-runner", SHA256: "deadbeef", SizeBytes: 14, Mode: "0755"},
		},
	})
	defer func() { _ = finResp.Body.Close() }()
	if finResp.StatusCode != http.StatusOK {
		t.Fatalf("finalize status=%d", finResp.StatusCode)
	}

	// 5. List artifacts for run_1.
	listResp := doJSON(http.MethodGet, "/v1/runs/run_1/artifacts?name=dist-*", nil)
	defer func() { _ = listResp.Body.Close() }()
	var listed struct {
		Artifacts []run.Artifact `json:"artifacts"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listed)
	if len(listed.Artifacts) != 1 || listed.Artifacts[0].Name != "dist-linux-amd64" {
		t.Fatalf("unexpected listed artifacts: %+v", listed.Artifacts)
	}

	// 6. Download artifact via presigned loopback URL and verify exact concatenated bytes.
	dlMetaResp := doJSON(http.MethodGet, "/v1/artifacts/"+created.ArtifactID+"/download", nil)
	defer func() { _ = dlMetaResp.Body.Close() }()
	var dlMeta run.ArtifactDownloadResult
	_ = json.NewDecoder(dlMetaResp.Body).Decode(&dlMeta)

	blobResp, err := srv.Client().Get(dlMeta.DownloadURL)
	if err != nil {
		t.Fatalf("GET download_url: %v", err)
	}
	defer func() { _ = blobResp.Body.Close() }()
	gotBytes, _ := io.ReadAll(blobResp.Body)
	if string(gotBytes) != "hello-artifact" {
		t.Fatalf("expected %q, got %q", "hello-artifact", string(gotBytes))
	}

	// 7. Duplicate artifact name without overwrite returns 409 ARTIFACT_ALREADY_EXISTS.
	dupResp := doJSON(http.MethodPost, "/v1/artifacts", run.CreateArtifactInput{
		Name:      "dist-linux-amd64",
		Overwrite: false,
	})
	defer func() { _ = dupResp.Body.Close() }()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate artifact, got %d", dupResp.StatusCode)
	}
}
