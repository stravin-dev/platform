package run_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

func TestRerunWorkflowRun_FailedOnlyAndAllJobs(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	svc := run.NewService(run.NewMemoryStore())

	srcRun, srcJobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       "acme/widgets",
		WorkflowPath: ".stravin/workflows/ci.cue",
		TriggerEvent: "push",
		RefName:      "refs/heads/feat/checks",
		CommitOID:    "1111111111111111111111111111111111111111",
		TreeOID:      "2222222222222222222222222222222222222222",
		CommitTitle:  "feat: add checks",
		ActorID:      "user-alice",
		ActorName:    "alice",
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{
				{ID: "lint", Name: "Lint", RunnerPool: "hosted-default", Steps: []workflow.StepIR{{Name: "lint", Run: "echo lint"}}},
				{ID: "test", Name: "Test", RunnerPool: "hosted-default", Steps: []workflow.StepIR{{Name: "test", Run: "echo test"}}},
				{ID: "deploy", Name: "Deploy", RunnerPool: "hosted-default", Needs: []string{"test"}, Steps: []workflow.StepIR{{Name: "deploy", Run: "echo deploy"}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}
	if srcRun.RunNumber != 1 {
		t.Fatalf("expected run_number=1, got %d", srcRun.RunNumber)
	}
	if len(srcJobs) != 3 {
		t.Fatalf("expected 3 jobs, got %d", len(srcJobs))
	}

	// Mark lint as SUCCESS, test as FAILURE, deploy as CANCELLED.
	jobByKey := make(map[string]run.WorkflowJob, len(srcJobs))
	for _, j := range srcJobs {
		jobByKey[j.JobKey] = j
	}
	for _, tc := range []struct {
		key        string
		conclusion run.Conclusion
	}{
		{"lint", run.ConclusionSuccess},
		{"test", run.ConclusionFailure},
		{"deploy", run.ConclusionCancelled},
	} {
		claim, cErr := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
			JobID:            jobByKey[tc.key].ID,
			RunnerPool:       "hosted-default",
			RunnerInstanceID: "runner-1",
		})
		if cErr != nil {
			t.Fatalf("ClaimJobLease(%s): %v", tc.key, cErr)
		}
		if _, rErr := svc.ReportJobResult(ctx, run.ReportResultInput{
			LeaseID:    claim.Lease.LeaseID,
			Tuple:      claim.Lease.Tuple(),
			Conclusion: tc.conclusion,
		}); rErr != nil {
			t.Fatalf("ReportJobResult(%s): %v", tc.key, rErr)
		}
	}

	// 1. Failed-only re-run: lint stays COMPLETED/SUCCESS, test & deploy are QUEUED.
	failedRerun, failedJobs, err := svc.RerunWorkflowRun(ctx, srcRun.ID, run.RerunRunInput{
		ActorID:    "user-bob",
		ActorName:  "bob",
		FailedOnly: true,
	})
	if err != nil {
		t.Fatalf("RerunWorkflowRun(failedOnly=true): %v", err)
	}
	if failedRerun.ID == srcRun.ID {
		t.Fatalf("expected new run ID, got same %s", failedRerun.ID)
	}
	if failedRerun.RunNumber != 2 {
		t.Fatalf("expected run_number=2, got %d", failedRerun.RunNumber)
	}
	if failedRerun.Status != run.RunStatusQueued {
		t.Fatalf("expected status QUEUED, got %s", failedRerun.Status)
	}
	if failedRerun.RepoID != srcRun.RepoID ||
		failedRerun.WorkflowPath != srcRun.WorkflowPath ||
		failedRerun.WorkflowName != srcRun.WorkflowName ||
		failedRerun.RefName != srcRun.RefName ||
		failedRerun.CommitOID != srcRun.CommitOID ||
		failedRerun.CommitTitle != srcRun.CommitTitle ||
		failedRerun.TriggerEvent != srcRun.TriggerEvent {
		t.Fatalf("rerun metadata mismatch: %+v", failedRerun)
	}
	if failedRerun.ActorID != "user-bob" || failedRerun.ActorName != "bob" {
		t.Fatalf("expected actor bob/user-bob, got %s/%s", failedRerun.ActorName, failedRerun.ActorID)
	}
	if len(failedJobs) != 3 {
		t.Fatalf("expected 3 jobs, got %d", len(failedJobs))
	}
	gotStatus := make(map[string]run.JobStatus, len(failedJobs))
	for _, j := range failedJobs {
		gotStatus[j.JobKey] = j.Status
	}
	if gotStatus["lint"] != run.JobStatusCompleted {
		t.Fatalf("expected lint to stay COMPLETED on failed-only rerun, got %s", gotStatus["lint"])
	}
	if gotStatus["test"] != run.JobStatusQueued || gotStatus["deploy"] != run.JobStatusQueued {
		t.Fatalf("expected test and deploy QUEUED, got test=%s deploy=%s", gotStatus["test"], gotStatus["deploy"])
	}

	// 2. Full re-run: all 3 jobs are QUEUED and run_number increments to 3.
	allRerun, allJobs, err := svc.RerunWorkflowRun(ctx, srcRun.ID, run.RerunRunInput{
		FailedOnly: false,
	})
	if err != nil {
		t.Fatalf("RerunWorkflowRun(failedOnly=false): %v", err)
	}
	if allRerun.RunNumber != 3 {
		t.Fatalf("expected run_number=3, got %d", allRerun.RunNumber)
	}
	// Empty actor falls back to original run actor.
	if allRerun.ActorName != "alice" || allRerun.ActorID != "user-alice" {
		t.Fatalf("expected fallback actor alice/user-alice, got %s/%s", allRerun.ActorName, allRerun.ActorID)
	}
	for _, j := range allJobs {
		if j.Status != run.JobStatusQueued {
			t.Fatalf("expected job %s QUEUED on full rerun, got %s", j.JobKey, j.Status)
		}
	}

	// Runner can immediately claim a queued job from the re-run.
	claim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		JobID:            allJobs[0].ID,
		RunnerPool:       "hosted-default",
		RunnerInstanceID: "runner-2",
	})
	if err != nil {
		t.Fatalf("ClaimJobLease on rerun job: %v", err)
	}
	if claim.Lease.RunID != allRerun.ID {
		t.Fatalf("expected lease for rerun %s, got %s", allRerun.ID, claim.Lease.RunID)
	}
}

func TestRerunWorkflowRun_TenantIsolationAndHTTP(t *testing.T) {
	ctxAcme := tenant.WithTenant(context.Background(), "acme")
	ctxOther := tenant.WithTenant(context.Background(), "other-tenant")
	svc := run.NewService(run.NewMemoryStore())

	srcRun, _, err := svc.CreateWorkflowRun(ctxAcme, run.CreateRunInput{
		RepoID:       "acme/widgets",
		WorkflowPath: ".stravin/workflows/ci.cue",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ActorName:    "alice",
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{
				{ID: "build", Name: "Build", RunnerPool: "hosted-default", Steps: []workflow.StepIR{{Name: "build", Run: "echo ok"}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}

	// Cross-tenant rerun must return ErrNotFound.
	if _, _, err := svc.RerunWorkflowRun(ctxOther, srcRun.ID, run.RerunRunInput{}); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant rerun, got %v", err)
	}

	// HTTP endpoint test: 404 for wrong tenant, 201 for owning tenant with X-Stravin-Username.
	h := run.NewHandler(svc)

	req404 := httptest.NewRequest(http.MethodPost, "/v1/runs/"+srcRun.ID+"/rerun", bytes.NewBufferString(`{"failed_only":true}`))
	req404.Header.Set("X-Stravin-Tenant-ID", "other-tenant")
	rec404 := httptest.NewRecorder()
	h.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant HTTP rerun, got %d (%s)", rec404.Code, rec404.Body.String())
	}

	req201 := httptest.NewRequest(http.MethodPost, "/v1/runs/"+srcRun.ID+"/rerun", bytes.NewBufferString(`{"failed_only":false}`))
	req201.Header.Set("X-Stravin-Tenant-ID", "acme")
	req201.Header.Set("X-Stravin-Actor-ID", "user-carol")
	req201.Header.Set("X-Stravin-Username", "carol")
	rec201 := httptest.NewRecorder()
	h.ServeHTTP(rec201, req201)
	if rec201.Code != http.StatusCreated {
		t.Fatalf("expected 201 for HTTP rerun, got %d (%s)", rec201.Code, rec201.Body.String())
	}
	var resp struct {
		Run  run.WorkflowRun   `json:"run"`
		Jobs []run.WorkflowJob `json:"jobs"`
	}
	if err := json.Unmarshal(rec201.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Run.RunNumber != 2 || resp.Run.ActorName != "carol" || len(resp.Jobs) != 1 {
		t.Fatalf("unexpected HTTP rerun response: %+v", resp)
	}
}
