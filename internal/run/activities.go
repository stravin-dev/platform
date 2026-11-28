package run

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/sdk/activity"

	"stravin.dev/platform/pkg/id"
)

const (
	defaultDispatchPollInterval      = 500 * time.Millisecond
	defaultDispatchHeartbeatInterval = 5 * time.Second
)

// NewDAGActivities constructs Temporal DAGActivities wired to real Service, Store,
// lease/token revocation, and NATS JetStream event publication behavior.
func (s *Service) NewDAGActivities() *DAGActivities {
	return &DAGActivities{
		CheckReuse:  s.checkTreeOIDReuse,
		DispatchJob: s.dispatchJobActivity,
		CancelRun:   s.cancelRunActivity,
		CompleteRun: s.completeRunActivity,
	}
}

func (s *Service) checkTreeOIDReuse(ctx context.Context, key TreeOIDReuseKey) (CheckVerdict, bool, error) {
	return s.store.FindReusableVerdict(ctx, key)
}

func (s *Service) dispatchJobActivity(ctx context.Context, in JobDispatchInput) (JobDispatchResult, error) {
	job, err := s.ensureJobQueuedForDispatch(ctx, in)
	if err != nil {
		return JobDispatchResult{}, err
	}
	if res, done := terminalJobDispatchResult(job); done {
		return res, nil
	}

	pollInterval := s.dispatchPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultDispatchPollInterval
	}
	hbInterval := s.dispatchHeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = defaultDispatchHeartbeatInterval
	}

	pollTicker := time.NewTicker(pollInterval)
	defer pollTicker.Stop()
	hbTicker := time.NewTicker(hbInterval)
	defer hbTicker.Stop()

	recordActivityHeartbeat(ctx, job.Status)

	for {
		ch := s.waitJobUpdate(in.TenantID, job.ID)

		cur, gErr := s.store.GetJob(ctx, in.TenantID, job.ID)
		if gErr != nil {
			return JobDispatchResult{}, gErr
		}
		if res, done := terminalJobDispatchResult(cur); done {
			return res, nil
		}

		select {
		case <-ctx.Done():
			conc := ConclusionCancelled
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				conc = ConclusionTimedOut
			}
			return JobDispatchResult{JobKey: in.Node.JobKey, Conclusion: conc}, ctx.Err()
		case <-ch:
		case <-pollTicker.C:
		case <-hbTicker.C:
			recordActivityHeartbeat(ctx, cur.Status)
		}
	}
}

func (s *Service) ensureJobQueuedForDispatch(ctx context.Context, in JobDispatchInput) (WorkflowJob, error) {
	jobs, err := s.store.ListJobsByRun(ctx, in.TenantID, in.RunID)
	if err != nil {
		return WorkflowJob{}, err
	}
	for _, j := range jobs {
		if j.JobKey != in.Node.JobKey {
			continue
		}
		if len(in.NeedsOutputs) > 0 && j.Status == JobStatusQueued {
			specCopy := in.Node.Spec
			j.Spec = &specCopy
			if uErr := s.store.UpdateJob(ctx, j); uErr != nil {
				return WorkflowJob{}, uErr
			}
		}
		return j, nil
	}

	placement, err := s.ResolvePlacement(in.TenantID, in.RepoID, in.Node.RunnerPool, in.Node.Labels)
	if err != nil {
		return WorkflowJob{}, err
	}
	jobUUID, err := id.NewID()
	if err != nil {
		return WorkflowJob{}, err
	}
	now := time.Now().UTC()
	specCopy := in.Node.Spec
	job := WorkflowJob{
		ID:         "job_" + jobUUID,
		TenantID:   in.TenantID,
		RunID:      in.RunID,
		RepoID:     in.RepoID,
		JobKey:     in.Node.JobKey,
		Name:       in.Node.Name,
		RunnerPool: in.Node.RunnerPool,
		Region:     placement.Region,
		Labels:     in.Node.Labels,
		Needs:      in.Node.Needs,
		Matrix:     in.Node.Matrix,
		Status:     JobStatusQueued,
		Attempt:    1,
		Spec:       &specCopy,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.store.CreateJobs(ctx, []WorkflowJob{job}); err != nil {
		return WorkflowJob{}, err
	}
	evtID, _ := id.NewID()
	_ = s.events.Publish(ctx, EventJobQueued, "evt_"+evtID, in.TenantID, in.RepoID, "", JobQueuedPayload{
		RunID:      in.RunID,
		JobID:      job.ID,
		AttemptID:  fmt.Sprintf("att_%02d", job.Attempt),
		RunnerPool: job.RunnerPool,
		Labels:     job.Labels,
		Region:     job.Region,
	})
	return job, nil
}

func terminalJobDispatchResult(job WorkflowJob) (JobDispatchResult, bool) {
	switch job.Status {
	case JobStatusCompleted:
		return JobDispatchResult{
			JobKey:     job.JobKey,
			Conclusion: job.Conclusion,
			Outputs:    job.Outputs,
		}, true
	case JobStatusCancelled:
		return JobDispatchResult{
			JobKey:     job.JobKey,
			Conclusion: ConclusionCancelled,
		}, true
	default:
		return JobDispatchResult{}, false
	}
}

func (s *Service) cancelRunActivity(ctx context.Context, in CancelRunInput) error {
	updated, transitioned, err := s.cancelRunState(ctx, in.TenantID, in.RunID)
	if err != nil {
		return err
	}
	if transitioned {
		s.publishRunCompleted(ctx, updated)
	}
	return nil
}

func (s *Service) completeRunActivity(ctx context.Context, in CompleteRunInput) error {
	wfRun, err := s.store.GetRun(ctx, in.TenantID, in.RunID)
	if err != nil {
		return err
	}
	status := in.Status
	if status == "" {
		status = RunStatusCompleted
	}
	if wfRun.Status == status && wfRun.Conclusion == in.Conclusion && wfRun.CompletedAt != nil {
		return nil
	}
	updated, err := s.store.UpdateRunStatus(ctx, in.TenantID, in.RunID, status, in.Conclusion, "", "")
	if err != nil {
		return err
	}
	s.publishRunCompleted(ctx, updated)
	return nil
}

func (s *Service) publishRunCompleted(ctx context.Context, wfRun WorkflowRun) {
	evtID, _ := id.NewID()
	_ = s.events.Publish(ctx, EventRunCompleted, "evt_"+evtID, wfRun.TenantID, wfRun.RepoID, wfRun.ActorID, RunCompletedPayload{
		RunID:      wfRun.ID,
		CommitOID:  wfRun.CommitOID,
		TreeOID:    wfRun.TreeOID,
		Status:     wfRun.Status,
		Conclusion: wfRun.Conclusion,
	})
}

func recordActivityHeartbeat(ctx context.Context, details ...any) {
	if activity.IsActivity(ctx) {
		activity.RecordHeartbeat(ctx, details...)
	}
}
