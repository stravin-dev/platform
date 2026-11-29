package run_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

func TestWiredDAGActivities_CheckReuseDispatchAndCompleteRun(t *testing.T) {
	store := run.NewMemoryStore()
	pub := &mockEventPublisher{}
	svc := run.NewService(store, run.WithEventPublisher(pub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	const (
		repoID        = "platform"
		treeOID       = "cccccccccccccccccccccccccccccccccccccccc"
		commitOID     = "dddddddddddddddddddddddddddddddddddddddd"
		policyVersion = "v1"
	)

	// Pre-populate a reusable SUCCESS verdict for "lint" on the same 7-tuple.
	if err := store.RecordVerdict(ctx, run.CheckVerdict{
		ID:            "vrd_prev_lint",
		TenantID:      "acme",
		RepoID:        repoID,
		RunID:         "run_prev",
		CommitOID:     "1111111111111111111111111111111111111111",
		TreeOID:       treeOID,
		CheckName:     "lint",
		AppID:         run.DefaultAppID,
		RunnerPool:    run.PoolDefault,
		PolicyVersion: policyVersion,
		Conclusion:    run.ConclusionSuccess,
		CreatedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("RecordVerdict: %v", err)
	}

	spec := workflow.WorkflowIR{
		SchemaVersion: workflow.SchemaVersion,
		Name:          "CI",
		Jobs: []workflow.JobIR{
			{ID: "lint", Name: "Lint", RunnerPool: run.PoolDefault},
			{ID: "test", Name: "Test", Needs: []string{"lint"}, RunnerPool: run.PoolDefault},
		},
	}

	wfRun, _, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:        repoID,
		CommitOID:     commitOID,
		TreeOID:       treeOID,
		PolicyVersion: policyVersion,
		ActorID:       "usr_1",
		Spec:          spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}

	// Simulate stravin-runner claiming and completing the "test" job once DispatchJobActivity starts.
	runnerErrCh := make(chan error, 1)

	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	env.RegisterActivity(svc.NewDAGActivities())
	env.SetOnActivityStartedListener(func(activityInfo *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if activityInfo.ActivityType.Name != "DispatchJobActivity" {
			return
		}
		go func() {
			claim, cErr := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
				RunnerPool:       run.PoolDefault,
				RunnerInstanceID: "runner-vm-1",
			})
			if cErr != nil {
				runnerErrCh <- cErr
				return
			}
			_, rErr := svc.ReportJobResult(ctx, run.ReportResultInput{
				LeaseID:    claim.Lease.LeaseID,
				Tuple:      claim.Lease.Tuple(),
				Conclusion: run.ConclusionSuccess,
				Outputs:    map[string]string{"coverage": "94.2"},
			})
			runnerErrCh <- rErr
		}()
	})

	env.ExecuteWorkflow(run.ExecuteDAGWorkflow, run.WorkflowExecutionInput{
		TenantID:      "acme",
		RepoID:        repoID,
		RunID:         wfRun.ID,
		CommitOID:     commitOID,
		TreeOID:       treeOID,
		AppID:         run.DefaultAppID,
		PolicyVersion: policyVersion,
		Spec:          spec,
	})

	if err := <-runnerErrCh; err != nil {
		t.Fatalf("simulated runner failed: %v", err)
	}
	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}

	var res run.WorkflowExecutionResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("GetWorkflowResult: %v", err)
	}
	if res.Conclusion != run.ConclusionSuccess {
		t.Fatalf("expected SUCCESS conclusion, got %s", res.Conclusion)
	}
	if len(res.ReusedJobKeys) != 1 || res.ReusedJobKeys[0] != "lint" {
		t.Fatalf("expected lint reused from tree_oid cache, got %v", res.ReusedJobKeys)
	}
	if res.JobOutputs["test"]["coverage"] != "94.2" {
		t.Fatalf("expected test outputs propagated, got %v", res.JobOutputs)
	}

	// Verify terminal run state persisted in store.
	gotRun, err := store.GetRun(ctx, "acme", wfRun.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if gotRun.Status != run.RunStatusCompleted || gotRun.Conclusion != run.ConclusionSuccess {
		t.Fatalf("expected persisted COMPLETED/SUCCESS run, got %s/%s", gotRun.Status, gotRun.Conclusion)
	}

	// Verify run.completed event published on NATS JetStream exactly once.
	var completedEvents []recordedEvent
	for _, ev := range pub.snapshot() {
		if ev.Env.EventType == run.EventRunCompleted {
			completedEvents = append(completedEvents, ev)
		}
	}
	if len(completedEvents) != 1 {
		t.Fatalf("expected exactly 1 run.completed event, got %d", len(completedEvents))
	}
	var payload run.RunCompletedPayload
	if err := json.Unmarshal(completedEvents[0].Env.Payload, &payload); err != nil {
		t.Fatalf("unmarshal run.completed payload: %v", err)
	}
	if payload.RunID != wfRun.ID || payload.Status != run.RunStatusCompleted || payload.Conclusion != run.ConclusionSuccess {
		t.Fatalf("unexpected run.completed payload: %+v", payload)
	}
}

func TestWiredDAGActivities_CancelRunRevokesLeasesAndMarksCancelled(t *testing.T) {
	store := run.NewMemoryStore()
	pub := &mockEventPublisher{}
	svc := run.NewService(store, run.WithEventPublisher(pub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	spec := workflow.WorkflowIR{
		SchemaVersion: workflow.SchemaVersion,
		Name:          "SlowCI",
		Jobs: []workflow.JobIR{
			{ID: "build", Name: "Build", RunnerPool: run.PoolDefault},
		},
	}

	wfRun, jobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:    "platform",
		CommitOID: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		ActorID:   "usr_2",
		Spec:      spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}

	// Runner claims lease and holds it active while Temporal cancels the workflow.
	claim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolDefault,
		RunnerInstanceID: "runner-vm-cancel",
		JobID:            jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease: %v", err)
	}

	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	env.RegisterActivity(svc.NewDAGActivities())

	var cancelStart time.Time
	env.RegisterDelayedCallback(func() {
		cancelStart = time.Now()
		env.CancelWorkflow()
	}, 20*time.Millisecond)

	env.ExecuteWorkflow(run.ExecuteDAGWorkflow, run.WorkflowExecutionInput{
		TenantID: "acme",
		RepoID:   "platform",
		RunID:    wfRun.ID,
		Spec:     spec,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected cancelled workflow to complete")
	}

	// Verify lease was revoked and cancel_requested=true within <200ms SLA.
	hb, err := svc.HeartbeatJobLease(ctx, run.HeartbeatInput{
		LeaseID: claim.Lease.LeaseID,
		Tuple:   claim.Lease.Tuple(),
	})
	if err != nil {
		t.Fatalf("HeartbeatJobLease: %v", err)
	}
	if !hb.CancelRequested {
		t.Fatal("expected cancel_requested=true after CancelRunActivity")
	}
	if elapsed := time.Since(cancelStart); elapsed > 200*time.Millisecond {
		t.Fatalf("cancel propagation exceeded 200ms SLA: %v", elapsed)
	}
	if _, err := svc.Tokens().Verify(claim.Lease.RuntimeToken, run.AudienceRunRuntime); !errors.Is(err, run.ErrUnauthenticated) {
		t.Fatalf("expected runtime token JTI revoked, got %v", err)
	}

	// Verify job and run persisted as CANCELLED.
	gotJob, err := store.GetJob(ctx, "acme", jobs[0].ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if gotJob.Status != run.JobStatusCancelled || gotJob.Conclusion != run.ConclusionCancelled {
		t.Fatalf("expected CANCELLED job, got %s/%s", gotJob.Status, gotJob.Conclusion)
	}
	gotRun, err := store.GetRun(ctx, "acme", wfRun.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if gotRun.Status != run.RunStatusCancelled || gotRun.Conclusion != run.ConclusionCancelled {
		t.Fatalf("expected CANCELLED run, got %s/%s", gotRun.Status, gotRun.Conclusion)
	}

	// Verify run.completed emitted with CANCELLED status.
	var sawCancelledEvent bool
	for _, ev := range pub.snapshot() {
		if ev.Env.EventType == run.EventRunCompleted {
			var p run.RunCompletedPayload
			if err := json.Unmarshal(ev.Env.Payload, &p); err == nil && p.Status == run.RunStatusCancelled {
				sawCancelledEvent = true
			}
		}
	}
	if !sawCancelledEvent {
		t.Fatal("expected run.completed event with CANCELLED status")
	}
}

func TestWiredDAGActivities_CompleteRunPersistsSkippedFailureAndPublishesEvent(t *testing.T) {
	store := run.NewMemoryStore()
	pub := &mockEventPublisher{}
	svc := run.NewService(store, run.WithEventPublisher(pub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	spec := workflow.WorkflowIR{
		SchemaVersion: workflow.SchemaVersion,
		Name:          "FailFastCI",
		Jobs: []workflow.JobIR{
			{ID: "build", Name: "Build", RunnerPool: run.PoolDefault},
			{ID: "deploy", Name: "Deploy", Needs: []string{"build"}, RunnerPool: run.PoolDefault},
		},
	}

	wfRun, jobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:    "platform",
		CommitOID: "ffffffffffffffffffffffffffffffffffffffff",
		ActorID:   "usr_3",
		Spec:      spec,
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}

	// Runner fails the "build" job; "deploy" is skipped by ExecuteDAGWorkflow so
	// ReportJobResult's maybeCompleteRun does NOT complete the run -- CompleteRunActivity must!
	go func() {
		var buildJobID string
		for _, j := range jobs {
			if j.JobKey == "build" {
				buildJobID = j.ID
				break
			}
		}
		claim, cErr := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
			RunnerPool:       run.PoolDefault,
			RunnerInstanceID: "runner-vm-fail",
			JobID:            buildJobID,
		})
		if cErr != nil {
			return
		}
		_, _ = svc.ReportJobResult(ctx, run.ReportResultInput{
			LeaseID:    claim.Lease.LeaseID,
			Tuple:      claim.Lease.Tuple(),
			Conclusion: run.ConclusionFailure,
		})
	}()

	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	env.RegisterActivity(svc.NewDAGActivities())

	env.ExecuteWorkflow(run.ExecuteDAGWorkflow, run.WorkflowExecutionInput{
		TenantID: "acme",
		RepoID:   "platform",
		RunID:    wfRun.ID,
		Spec:     spec,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}

	var res run.WorkflowExecutionResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("GetWorkflowResult: %v", err)
	}
	if res.Conclusion != run.ConclusionFailure || res.JobOutcomes["deploy"] != run.ConclusionSkipped {
		t.Fatalf("expected FAILURE with deploy SKIPPED, got %+v", res)
	}

	// CompleteRunActivity must have persisted terminal run status & published run.completed.
	gotRun, err := store.GetRun(ctx, "acme", wfRun.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if gotRun.Status != run.RunStatusCompleted || gotRun.Conclusion != run.ConclusionFailure {
		t.Fatalf("expected COMPLETED/FAILURE run, got %s/%s", gotRun.Status, gotRun.Conclusion)
	}

	var completedCount int
	for _, ev := range pub.snapshot() {
		if ev.Env.EventType == run.EventRunCompleted {
			completedCount++
		}
	}
	if completedCount != 1 {
		t.Fatalf("expected 1 run.completed event, got %d", completedCount)
	}
}
