package run

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

// Service implements stravin-run's domain logic: DAG runs, regional placement,
// Phase 1 pull job-leases with 6-tuple binding & pool isolation, <200ms cancel propagation,
// live ANSI log streaming, Artifacts API, and branch/pool-isolated Cache API.
type Service struct {
	store                     Store
	blobs                     BlobStorage
	tokens                    *TokenManager
	logs                      LiveLogStream
	orchestrator              Orchestrator
	workflowCallResolver      *WorkflowCallResolver
	repoResolver              RepoResolver
	gitFetcher                GitWorkflowFetcher
	events                    *RunEventPublisher
	secretCipher              SecretCipher
	baseURL                   string
	cacheQuota                int64
	casQuota                  int64
	leaseDuration             time.Duration
	dispatchPollInterval      time.Duration
	dispatchHeartbeatInterval time.Duration

	policyMu        sync.RWMutex
	tenantPolicies  map[string]TenantPlacementPolicy
	repoHomeRegions map[string]string

	jobNotifyMu sync.Mutex
	jobNotify   map[string]chan struct{}

	casEvictSem chan struct{}
	casEvictWG  sync.WaitGroup
}

// ServiceOption customizes a Service instance.
type ServiceOption func(*Service)

// WithBlobStorage configures the BlobStorage adapter (local loopback or S3 presigned).
func WithBlobStorage(b BlobStorage) ServiceOption {
	return func(s *Service) { s.blobs = b }
}

// WithLiveLogStream configures the live job log stream backend (in-memory or JetStream).
func WithLiveLogStream(l LiveLogStream) ServiceOption {
	return func(s *Service) {
		if l != nil {
			s.logs = l
		}
	}
}

// WithTokenManager injects a custom TokenManager.
func WithTokenManager(tm *TokenManager) ServiceOption {
	return func(s *Service) { s.tokens = tm }
}

// WithOrchestrator injects a Temporal or in-process DAG Orchestrator.
func WithOrchestrator(o Orchestrator) ServiceOption {
	return func(s *Service) { s.orchestrator = o }
}

// WithWorkflowCallResolver enables Wave 4 reusable workflow_call subgraph resolution.
func WithWorkflowCallResolver(r *WorkflowCallResolver) ServiceOption {
	return func(s *Service) { s.workflowCallResolver = r }
}

// WithRepoResolver wires a catalog repository resolver for Core storage key resolution.
func WithRepoResolver(r RepoResolver) ServiceOption {
	return func(s *Service) { s.repoResolver = r }
}

// WithGitWorkflowFetcher wires a Core GitData workflow fetcher for PR target-branch resolution.
func WithGitWorkflowFetcher(g GitWorkflowFetcher) ServiceOption {
	return func(s *Service) { s.gitFetcher = g }
}

// WithEventPublisher enables STRAVIN_RUN JetStream event emission.
func WithEventPublisher(pub events.Publisher) ServiceOption {
	return func(s *Service) { s.events = NewRunEventPublisher(pub) }
}

// WithSecretCipher configures the SecretCipher used to encrypt org/repo workflow secrets at rest.
func WithSecretCipher(c SecretCipher) ServiceOption {
	return func(s *Service) {
		if c != nil {
			s.secretCipher = c
		}
	}
}

// WithBaseURL sets the external base URL used to mint log_stream_url endpoints.
func WithBaseURL(u string) ServiceOption {
	return func(s *Service) { s.baseURL = strings.TrimRight(u, "/") }
}

// WithCacheQuotaBytes overrides the per-repo cache LRU quota cap (default 10 GiB).
func WithCacheQuotaBytes(quota int64) ServiceOption {
	return func(s *Service) { s.cacheQuota = quota }
}

// WithCASQuotaBytes overrides the per-repo CAS blob LRU quota cap (defaults to cacheQuota).
func WithCASQuotaBytes(quota int64) ServiceOption {
	return func(s *Service) { s.casQuota = quota }
}

// NewService constructs a stravin-run Service.
func NewService(store Store, opts ...ServiceOption) *Service {
	s := &Service{
		store:                     store,
		tokens:                    NewTokenManager(nil),
		logs:                      NewLogBroker(),
		orchestrator:              NewInProcessOrchestrator(),
		baseURL:                   "http://127.0.0.1:8083",
		cacheQuota:                DefaultCacheQuota,
		leaseDuration:             60 * time.Second,
		dispatchPollInterval:      defaultDispatchPollInterval,
		dispatchHeartbeatInterval: defaultDispatchHeartbeatInterval,
		tenantPolicies:            make(map[string]TenantPlacementPolicy),
		repoHomeRegions:           make(map[string]string),
		jobNotify:                 make(map[string]chan struct{}),
		casEvictSem:               make(chan struct{}, casEvictConcurrency),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.blobs == nil {
		s.blobs = NewS3PresignedBlobStorage("", "stravin-run-blobs", DefaultHomeRegion, "local-dev", []byte("dev-signing-key"))
	}
	if s.secretCipher == nil {
		if c, err := NewAESGCMSecretCipher(nil); err == nil {
			s.secretCipher = c
		}
	}
	return s
}

// Tokens returns the Service's TokenManager (used by local mode and tests).
func (s *Service) Tokens() *TokenManager { return s.tokens }

// Logs returns the Service's LiveLogStream.
func (s *Service) Logs() LiveLogStream { return s.logs }

// Blobs returns the configured BlobStorage adapter.
func (s *Service) Blobs() BlobStorage { return s.blobs }

// SetTenantPolicy registers a tenant's regional placement and endpoint-override policy.
func (s *Service) SetTenantPolicy(tenantID string, policy TenantPlacementPolicy) {
	s.policyMu.Lock()
	s.tenantPolicies[tenantID] = policy
	s.policyMu.Unlock()
}

// SetRepoHomeRegion registers the home region for (tenantID, repoID).
func (s *Service) SetRepoHomeRegion(tenantID, repoID, region string) {
	s.policyMu.Lock()
	s.repoHomeRegions[tenantID+"\x00"+repoID] = region
	s.policyMu.Unlock()
}

// ResolvePlacement computes the target region and endpoint-override permission for a job (ADR-0005).
func (s *Service) ResolvePlacement(tenantID, repoID, runnerPool string, labels []string) (PlacementDecision, error) {
	s.policyMu.RLock()
	policy, hasPolicy := s.tenantPolicies[tenantID]
	repoRegion := s.repoHomeRegions[tenantID+"\x00"+repoID]
	s.policyMu.RUnlock()

	homeRegion := repoRegion
	if homeRegion == "" {
		homeRegion = policy.HomeRegion
	}
	if homeRegion == "" {
		homeRegion = DefaultHomeRegion
	}

	requestedRegion := homeRegion
	for _, lbl := range labels {
		if after, ok := strings.CutPrefix(strings.TrimSpace(lbl), "region:"); ok && after != "" {
			requestedRegion = after
			break
		}
	}
	if requestedRegion == homeRegion {
		if after, ok := strings.CutPrefix(strings.TrimSpace(runnerPool), "region-"); ok && after != "" {
			requestedRegion = after
		}
	}

	if hasPolicy && policy.HomeRegionOnly {
		if requestedRegion != homeRegion {
			return PlacementDecision{}, fmt.Errorf("%w: tenant %s locks placement to home region %s (requested %s)",
				ErrResidencyViolation, tenantID, homeRegion, requestedRegion)
		}
		return PlacementDecision{
			Region:                  homeRegion,
			EndpointOverrideAllowed: false,
		}, nil
	}

	if hasPolicy && len(policy.AllowedRegions) > 0 && !slices.Contains(policy.AllowedRegions, requestedRegion) {
		return PlacementDecision{}, fmt.Errorf("%w: region %s is not in tenant allowed regions", ErrResidencyViolation, requestedRegion)
	}

	overrideAllowed := true
	if hasPolicy {
		overrideAllowed = policy.AllowCacheURLOverride || policy.AllowRuntimeURLOverride
	}
	return PlacementDecision{
		Region:                  requestedRegion,
		EndpointOverrideAllowed: overrideAllowed,
	}, nil
}

// CreateRunInput holds parameters to launch a new workflow run.
type CreateRunInput struct {
	RepoID            string              `json:"repo_id"`
	CoreTenantID      string              `json:"core_tenant_id,omitempty"`
	CoreRepoID        string              `json:"core_repo_id,omitempty"`
	WorkflowPath      string              `json:"workflow_path"`
	WorkflowSource    WorkflowSourceKind  `json:"workflow_source,omitempty"`
	WorkflowSourceOID string              `json:"workflow_source_oid,omitempty"`
	TriggerEvent      string              `json:"trigger_event"`
	RefName           string              `json:"ref_name"`
	BaseRefName       string              `json:"base_ref_name,omitempty"`
	DefaultRefName    string              `json:"default_ref_name,omitempty"`
	CommitOID         string              `json:"commit_oid"`
	TreeOID           string              `json:"tree_oid"`
	AppID             string              `json:"app_id,omitempty"`
	PolicyVersion     string              `json:"policy_version,omitempty"`
	IsForkPR          bool                `json:"is_fork_pr,omitempty"`
	ApprovedBy        string              `json:"approved_by,omitempty"`
	ApprovedAt        *time.Time          `json:"approved_at,omitempty"`
	ActorID           string              `json:"actor_id,omitempty"`
	RunNumber         int                 `json:"run_number,omitempty"`
	CommitTitle       string              `json:"commit_title,omitempty"`
	ActorName         string              `json:"actor_name,omitempty"`
	Spec              workflow.WorkflowIR `json:"spec"`
}

// CreateWorkflowRun expands the WorkflowIR DAG, checks partitioned tree_oid verdict reuse,
// validates regional placement, persists jobs, emits run.job.queued events, and starts Temporal orchestration.
func (s *Service) CreateWorkflowRun(ctx context.Context, in CreateRunInput) (WorkflowRun, []WorkflowJob, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return WorkflowRun{}, nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if strings.TrimSpace(in.RepoID) == "" || strings.TrimSpace(in.CommitOID) == "" {
		return WorkflowRun{}, nil, fmt.Errorf("%w: repo_id and commit_oid are required", ErrInvalidArgument)
	}
	if in.AppID == "" {
		in.AppID = DefaultAppID
	}
	if in.PolicyVersion == "" {
		in.PolicyVersion = DefaultPolicyVersion
	}
	if in.DefaultRefName == "" {
		in.DefaultRefName = "refs/heads/main"
	}
	if in.RefName == "" {
		in.RefName = in.DefaultRefName
	}

	var outputMappings []WorkflowCallOutputMapping
	if HasWorkflowCalls(in.Spec) {
		if s.workflowCallResolver == nil {
			return WorkflowRun{}, nil, fmt.Errorf("%w: workflow_call resolver is not configured", ErrInvalidArgument)
		}
		resolved, rErr := s.workflowCallResolver.Resolve(ctx, WorkflowCallContext{
			TenantID:     tenantID,
			RepoID:       in.RepoID,
			CommitOID:    in.CommitOID,
			RefName:      in.RefName,
			WorkflowPath: in.WorkflowPath,
		}, in.Spec)
		if rErr != nil {
			return WorkflowRun{}, nil, rErr
		}
		in.Spec = resolved.Spec
		outputMappings = resolved.OutputMappings
	}

	nodes, err := ExpandWorkflowDAG(in.Spec)
	if err != nil {
		return WorkflowRun{}, nil, err
	}

	runUUID, err := id.NewID()
	if err != nil {
		return WorkflowRun{}, nil, err
	}
	now := time.Now().UTC()
	wfSource := NormalizeWorkflowSource(in.WorkflowSource, in.TriggerEvent)
	wfRun := WorkflowRun{
		ID:                "run_" + runUUID,
		TenantID:          tenantID,
		RepoID:            in.RepoID,
		CoreTenantID:      in.CoreTenantID,
		CoreRepoID:        in.CoreRepoID,
		WorkflowPath:      in.WorkflowPath,
		WorkflowName:      in.Spec.Name,
		WorkflowSource:    wfSource,
		WorkflowSourceOID: in.WorkflowSourceOID,
		TriggerEvent:      in.TriggerEvent,
		RefName:           in.RefName,
		BaseRefName:       in.BaseRefName,
		DefaultRefName:    in.DefaultRefName,
		CommitOID:         in.CommitOID,
		TreeOID:           in.TreeOID,
		AppID:             in.AppID,
		PolicyVersion:     in.PolicyVersion,
		IsForkPR:          in.IsForkPR,
		ApprovedBy:        in.ApprovedBy,
		ApprovedAt:        in.ApprovedAt,
		Status:            RunStatusQueued,
		ActorID:           in.ActorID,
		RunNumber:         in.RunNumber,
		CommitTitle:       in.CommitTitle,
		ActorName:         in.ActorName,
		Spec:              &in.Spec,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	jobs := make([]WorkflowJob, 0, len(nodes))
	reusedCount := 0
	for _, n := range nodes {
		placement, pErr := s.ResolvePlacement(tenantID, in.RepoID, n.RunnerPool, n.Labels)
		if pErr != nil {
			return WorkflowRun{}, nil, pErr
		}
		jobUUID, jErr := id.NewID()
		if jErr != nil {
			return WorkflowRun{}, nil, jErr
		}
		specCopy := n.Spec
		job := WorkflowJob{
			ID:         "job_" + jobUUID,
			TenantID:   tenantID,
			RunID:      wfRun.ID,
			RepoID:     in.RepoID,
			JobKey:     n.JobKey,
			Name:       n.Name,
			RunnerPool: n.RunnerPool,
			Region:     placement.Region,
			Labels:     n.Labels,
			Needs:      n.Needs,
			Matrix:     n.Matrix,
			Status:     JobStatusQueued,
			Attempt:    1,
			Spec:       &specCopy,
			CreatedAt:  now,
			UpdatedAt:  now,
		}

		// Partitioned tree_oid verdict reuse bound by check_binding_digest + workflow_source_oid
		// (ADR-0002 invariant 3 / ADR-0007 §7.3).
		if in.TreeOID != "" {
			poolClass := ClassifyRunnerPool(n.RunnerPool)
			bindingDigest := ComputeCheckBindingDigest(CheckBinding{
				AppID:           in.AppID,
				CheckName:       n.JobKey,
				RunnerPoolClass: poolClass,
				WorkflowPath:    in.WorkflowPath,
				WorkflowSource:  wfSource,
			})
			reuseKey := TreeOIDReuseKey{
				TenantID:           tenantID,
				RepoID:             in.RepoID,
				TreeOID:            in.TreeOID,
				CheckName:          n.JobKey,
				AppID:              in.AppID,
				RunnerPool:         n.RunnerPool,
				CheckBindingDigest: bindingDigest,
				WorkflowSourceOID:  in.WorkflowSourceOID,
				PolicyVersion:      in.PolicyVersion,
			}
			if _, ok, rErr := s.store.FindReusableVerdict(ctx, reuseKey); rErr == nil && ok {
				job.Status = JobStatusCompleted
				job.Conclusion = ConclusionSuccess
				job.CompletedAt = &now
				reusedCount++
			}
		}
		jobs = append(jobs, job)
	}

	createdRun, err := s.store.CreateRun(ctx, wfRun)
	if err != nil {
		return WorkflowRun{}, nil, err
	}
	wfRun = createdRun
	if err := s.store.CreateJobs(ctx, jobs); err != nil {
		return WorkflowRun{}, nil, err
	}

	// Record reused verdicts and emit run.job.queued for non-reused jobs (zero embedded Git tokens).
	queuedNonReused := 0
	for _, j := range jobs {
		if j.Status == JobStatusCompleted && j.Conclusion == ConclusionSuccess {
			_ = s.recordAndEmitVerdict(ctx, wfRun, j, ConclusionSuccess, true)
			continue
		}
		queuedNonReused++
		evtID, _ := id.NewID()
		_ = s.events.Publish(ctx, EventJobQueued, "evt_"+evtID, tenantID, in.RepoID, in.ActorID, JobQueuedPayload{
			RunID:      wfRun.ID,
			JobID:      j.ID,
			AttemptID:  fmt.Sprintf("att_%02d", j.Attempt),
			RunnerPool: j.RunnerPool,
			Labels:     j.Labels,
			Region:     j.Region,
		})
	}
	if queuedNonReused > 0 {
		s.bumpAndEmitChecksState(ctx, wfRun.TenantID, wfRun.RepoID, wfRun.CommitOID, wfRun.ActorID, wfRun.ID, "", ConclusionQueued, "", wfRun.WorkflowSource, "")
	}

	if reusedCount == len(jobs) {
		updated, err := s.store.UpdateRunStatus(ctx, tenantID, wfRun.ID, RunStatusCompleted, ConclusionSuccess, "", "")
		if err == nil {
			wfRun = updated
		}
		evtID, _ := id.NewID()
		_ = s.events.Publish(ctx, EventRunCompleted, "evt_"+evtID, tenantID, in.RepoID, in.ActorID, RunCompletedPayload{
			RunID:      wfRun.ID,
			CommitOID:  wfRun.CommitOID,
			TreeOID:    wfRun.TreeOID,
			Status:     wfRun.Status,
			Conclusion: wfRun.Conclusion,
		})
		return wfRun, jobs, nil
	}

	if s.orchestrator != nil {
		wfID, tRunID, err := s.orchestrator.StartWorkflow(ctx, WorkflowExecutionInput{
			TenantID:          tenantID,
			RepoID:            in.RepoID,
			RunID:             wfRun.ID,
			CommitOID:         in.CommitOID,
			TreeOID:           in.TreeOID,
			AppID:             in.AppID,
			PolicyVersion:     in.PolicyVersion,
			WorkflowPath:      wfRun.WorkflowPath,
			WorkflowSource:    wfRun.WorkflowSource,
			WorkflowSourceOID: wfRun.WorkflowSourceOID,
			Spec:              in.Spec,
			OutputMappings:    outputMappings,
		})
		if err != nil {
			return WorkflowRun{}, nil, err
		}
		updated, err := s.store.UpdateRunStatus(ctx, tenantID, wfRun.ID, RunStatusInProgress, ConclusionNone, wfID, tRunID)
		if err == nil {
			wfRun = updated
		}
	}

	return wfRun, jobs, nil
}

// GetWorkflowRun returns a run and its jobs for the authenticated tenant.
func (s *Service) GetWorkflowRun(ctx context.Context, runID string) (WorkflowRun, []WorkflowJob, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return WorkflowRun{}, nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	r, err := s.store.GetRun(ctx, tenantID, runID)
	if err != nil {
		return WorkflowRun{}, nil, err
	}
	jobs, err := s.store.ListJobsByRun(ctx, tenantID, runID)
	if err != nil {
		return WorkflowRun{}, nil, err
	}
	return r, jobs, nil
}

// ListWorkflowRuns lists runs for the authenticated tenant.
func (s *Service) ListWorkflowRuns(ctx context.Context, filter ListRunsFilter) ([]WorkflowRun, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	return s.store.ListRuns(ctx, tenantID, filter)
}

// RerunRunInput holds parameters to re-run an existing workflow run.
type RerunRunInput struct {
	ActorID    string `json:"actor_id,omitempty"`
	ActorName  string `json:"actor_name,omitempty"`
	FailedOnly bool   `json:"failed_only,omitempty"`
}

func isFailedOrCancelledJob(j WorkflowJob) bool {
	if j.Status == JobStatusCancelled {
		return true
	}
	switch j.Conclusion {
	case ConclusionFailure,
		ConclusionTimedOut,
		ConclusionInfraError,
		ConclusionExternalInfraError,
		ConclusionCancelled:
		return true
	}
	return j.Status == JobStatusCompleted && j.Conclusion != ConclusionSuccess
}

func computeRerunJobKeys(srcJobs []WorkflowJob, failedOnly bool) map[string]bool {
	rerunKeys := make(map[string]bool, len(srcJobs))
	if !failedOnly {
		for _, j := range srcJobs {
			rerunKeys[j.JobKey] = true
		}
		return rerunKeys
	}
	for _, j := range srcJobs {
		if isFailedOrCancelledJob(j) {
			rerunKeys[j.JobKey] = true
		}
	}
	// If no jobs failed/cancelled, fall back to re-running all jobs in the run.
	if len(rerunKeys) == 0 {
		for _, j := range srcJobs {
			rerunKeys[j.JobKey] = true
		}
		return rerunKeys
	}
	// Propagate re-run to any downstream job that transitively depends on a re-run job.
	changed := true
	for changed {
		changed = false
		for _, j := range srcJobs {
			if rerunKeys[j.JobKey] {
				continue
			}
			for _, dep := range j.Needs {
				if rerunKeys[dep] {
					rerunKeys[j.JobKey] = true
					changed = true
					break
				}
			}
		}
	}
	return rerunKeys
}

// RerunWorkflowRun creates a new WorkflowRun from an existing run with an incremented run_number,
// re-enqueueing failed/cancelled jobs (or all jobs when FailedOnly is false).
func (s *Service) RerunWorkflowRun(ctx context.Context, runID string, in RerunRunInput) (WorkflowRun, []WorkflowJob, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return WorkflowRun{}, nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	srcRun, err := s.store.GetRun(ctx, tenantID, runID)
	if err != nil {
		return WorkflowRun{}, nil, err
	}
	srcJobs, err := s.store.ListJobsByRun(ctx, tenantID, runID)
	if err != nil {
		return WorkflowRun{}, nil, err
	}

	actorID := strings.TrimSpace(in.ActorID)
	if actorID == "" {
		actorID = srcRun.ActorID
	}
	actorName := strings.TrimSpace(in.ActorName)
	if actorName == "" {
		actorName = srcRun.ActorName
	}

	runUUID, err := id.NewID()
	if err != nil {
		return WorkflowRun{}, nil, err
	}
	now := time.Now().UTC()
	var specCopy *workflow.WorkflowIR
	if srcRun.Spec != nil {
		sc := *srcRun.Spec
		specCopy = &sc
	}
	newRun := WorkflowRun{
		ID:                "run_" + runUUID,
		TenantID:          tenantID,
		RepoID:            srcRun.RepoID,
		CoreTenantID:      srcRun.CoreTenantID,
		CoreRepoID:        srcRun.CoreRepoID,
		WorkflowPath:      srcRun.WorkflowPath,
		WorkflowName:      srcRun.WorkflowName,
		WorkflowSource:    srcRun.WorkflowSource,
		WorkflowSourceOID: srcRun.WorkflowSourceOID,
		TriggerEvent:      srcRun.TriggerEvent,
		RefName:           srcRun.RefName,
		BaseRefName:       srcRun.BaseRefName,
		DefaultRefName:    srcRun.DefaultRefName,
		CommitOID:         srcRun.CommitOID,
		TreeOID:           srcRun.TreeOID,
		AppID:             srcRun.AppID,
		PolicyVersion:     srcRun.PolicyVersion,
		IsForkPR:          srcRun.IsForkPR,
		ApprovedBy:        srcRun.ApprovedBy,
		ApprovedAt:        srcRun.ApprovedAt,
		Status:            RunStatusQueued,
		ActorID:           actorID,
		CommitTitle:       srcRun.CommitTitle,
		ActorName:         actorName,
		Spec:              specCopy,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	newJobs := make([]WorkflowJob, 0, len(srcJobs))
	if len(srcJobs) > 0 {
		rerunKeys := computeRerunJobKeys(srcJobs, in.FailedOnly)
		for _, j := range srcJobs {
			placement, pErr := s.ResolvePlacement(tenantID, srcRun.RepoID, j.RunnerPool, j.Labels)
			if pErr != nil {
				return WorkflowRun{}, nil, pErr
			}
			jobUUID, jErr := id.NewID()
			if jErr != nil {
				return WorkflowRun{}, nil, jErr
			}
			var jobSpecCopy *workflow.JobIR
			if j.Spec != nil {
				js := *j.Spec
				jobSpecCopy = &js
			}
			cloned := WorkflowJob{
				ID:         "job_" + jobUUID,
				TenantID:   tenantID,
				RunID:      newRun.ID,
				RepoID:     srcRun.RepoID,
				JobKey:     j.JobKey,
				Name:       j.Name,
				RunnerPool: j.RunnerPool,
				Region:     placement.Region,
				Labels:     slices.Clone(j.Labels),
				Needs:      slices.Clone(j.Needs),
				Matrix:     j.Matrix,
				Status:     JobStatusQueued,
				Attempt:    1,
				Spec:       jobSpecCopy,
				CreatedAt:  now,
				UpdatedAt:  now,
			}
			if !rerunKeys[j.JobKey] && j.Status == JobStatusCompleted && j.Conclusion == ConclusionSuccess {
				cloned.Status = JobStatusCompleted
				cloned.Conclusion = ConclusionSuccess
				cloned.CompletedAt = &now
			}
			newJobs = append(newJobs, cloned)
		}
	} else if specCopy != nil && len(specCopy.Jobs) > 0 {
		nodes, dErr := ExpandWorkflowDAG(*specCopy)
		if dErr != nil {
			return WorkflowRun{}, nil, dErr
		}
		for _, n := range nodes {
			placement, pErr := s.ResolvePlacement(tenantID, srcRun.RepoID, n.RunnerPool, n.Labels)
			if pErr != nil {
				return WorkflowRun{}, nil, pErr
			}
			jobUUID, jErr := id.NewID()
			if jErr != nil {
				return WorkflowRun{}, nil, jErr
			}
			jobSpec := n.Spec
			newJobs = append(newJobs, WorkflowJob{
				ID:         "job_" + jobUUID,
				TenantID:   tenantID,
				RunID:      newRun.ID,
				RepoID:     srcRun.RepoID,
				JobKey:     n.JobKey,
				Name:       n.Name,
				RunnerPool: n.RunnerPool,
				Region:     placement.Region,
				Labels:     n.Labels,
				Needs:      n.Needs,
				Matrix:     n.Matrix,
				Status:     JobStatusQueued,
				Attempt:    1,
				Spec:       &jobSpec,
				CreatedAt:  now,
				UpdatedAt:  now,
			})
		}
	}

	createdRun, err := s.store.CreateRun(ctx, newRun)
	if err != nil {
		return WorkflowRun{}, nil, err
	}
	newRun = createdRun
	if len(newJobs) > 0 {
		if err := s.store.CreateJobs(ctx, newJobs); err != nil {
			return WorkflowRun{}, nil, err
		}
	}

	for _, j := range newJobs {
		if j.Status != JobStatusQueued {
			continue
		}
		evtID, _ := id.NewID()
		_ = s.events.Publish(ctx, EventJobQueued, "evt_"+evtID, tenantID, newRun.RepoID, actorID, JobQueuedPayload{
			RunID:      newRun.ID,
			JobID:      j.ID,
			AttemptID:  fmt.Sprintf("att_%02d", j.Attempt),
			RunnerPool: j.RunnerPool,
			Labels:     j.Labels,
			Region:     j.Region,
		})
	}

	if s.orchestrator != nil && specCopy != nil {
		wfID, tRunID, err := s.orchestrator.StartWorkflow(ctx, WorkflowExecutionInput{
			TenantID:      tenantID,
			RepoID:        newRun.RepoID,
			RunID:         newRun.ID,
			CommitOID:     newRun.CommitOID,
			TreeOID:       newRun.TreeOID,
			AppID:         newRun.AppID,
			PolicyVersion: newRun.PolicyVersion,
			Spec:          *specCopy,
		})
		if err != nil {
			return WorkflowRun{}, nil, err
		}
		updated, err := s.store.UpdateRunStatus(ctx, tenantID, newRun.ID, RunStatusQueued, ConclusionNone, wfID, tRunID)
		if err == nil {
			newRun = updated
		}
	}

	return newRun, newJobs, nil
}

// CancelWorkflowRun immediately marks active leases cancelled and revokes their JWT JTIs (<200ms SLA),
// cancels queued/running jobs, and notifies Temporal.
func (s *Service) CancelWorkflowRun(ctx context.Context, runID, reason string) (WorkflowRun, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return WorkflowRun{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	updated, transitioned, err := s.cancelRunState(ctx, tenantID, runID)
	if err != nil {
		return WorkflowRun{}, err
	}

	if s.orchestrator != nil && updated.TemporalWorkflowID != "" {
		_ = s.orchestrator.CancelWorkflow(ctx, updated.TemporalWorkflowID, updated.TemporalRunID, reason)
	}

	if transitioned {
		s.bumpAndEmitChecksState(ctx, updated.TenantID, updated.RepoID, updated.CommitOID, updated.ActorID, updated.ID, "", ConclusionCancelled, "", updated.WorkflowSource, "")
		s.publishRunCompleted(ctx, updated)
	}
	return updated, nil
}

func (s *Service) cancelRunState(ctx context.Context, tenantID, runID string) (WorkflowRun, bool, error) {
	r, err := s.store.GetRun(ctx, tenantID, runID)
	if err != nil {
		return WorkflowRun{}, false, err
	}

	// Revoke all active leases and mark cancel_requested immediately (<200ms cancel propagation).
	leases, err := s.store.ListActiveLeasesByRun(ctx, tenantID, runID)
	if err == nil {
		for _, l := range leases {
			l.State = LeaseStateCancelled
			l.CancelRequested = true
			_ = s.store.UpdateLease(ctx, l)
			s.tokens.RevokeJTI(l.TokenJTI)
		}
	}

	jobs, err := s.store.ListJobsByRun(ctx, tenantID, runID)
	if err == nil {
		now := time.Now().UTC()
		for _, j := range jobs {
			if j.Status != JobStatusCompleted && j.Status != JobStatusCancelled {
				j.Status = JobStatusCancelled
				j.Conclusion = ConclusionCancelled
				j.CompletedAt = &now
				if key := s.archiveJobLogs(ctx, tenantID, j); key != "" {
					j.LogObjectKey = key
				}
				_ = s.store.UpdateJob(ctx, j)
				_ = s.logs.Complete(ctx, tenantID, j.ID)
				s.notifyJobUpdate(tenantID, j.ID)
			}
		}
	}

	if r.Status == RunStatusCancelled && r.CompletedAt != nil {
		return r, false, nil
	}

	updated, err := s.store.UpdateRunStatus(ctx, tenantID, runID, RunStatusCancelled, ConclusionCancelled, "", "")
	if err != nil {
		return WorkflowRun{}, false, err
	}
	return updated, true, nil
}

func (s *Service) waitJobUpdate(tenantID, jobID string) <-chan struct{} {
	key := tenantID + "\x00" + jobID
	s.jobNotifyMu.Lock()
	defer s.jobNotifyMu.Unlock()
	if s.jobNotify == nil {
		s.jobNotify = make(map[string]chan struct{})
	}
	ch, ok := s.jobNotify[key]
	if !ok {
		ch = make(chan struct{})
		s.jobNotify[key] = ch
	}
	return ch
}

func (s *Service) notifyJobUpdate(tenantID, jobID string) {
	key := tenantID + "\x00" + jobID
	s.jobNotifyMu.Lock()
	if ch, ok := s.jobNotify[key]; ok {
		close(ch)
		delete(s.jobNotify, key)
	}
	s.jobNotifyMu.Unlock()
}

// ClaimLeaseInput is the Phase 1 pull job-lease claim request (POST /v1/runner/leases).
type ClaimLeaseInput struct {
	RunnerPool       string   `json:"runner_pool"`
	RunnerInstanceID string   `json:"runner_instance_id"`
	Labels           []string `json:"labels,omitempty"`
	JobID            string   `json:"job_id,omitempty"` // optional explicit JIT-bound job_id
}

// ClaimLeaseResult returns the 6-tuple-bound lease, job metadata, and short-lived tokens.
type ClaimLeaseResult struct {
	Lease        RunnerLease `json:"lease"`
	Job          WorkflowJob `json:"job"`
	CommitOID    string      `json:"commit_oid,omitempty"`
	RefName      string      `json:"ref_name,omitempty"`
	CoreTenantID string      `json:"core_tenant_id,omitempty"`
	CoreRepoID   string      `json:"core_repo_id,omitempty"`
}

// ClaimJobLease claims a queued job for the runner's authorized pool, enforcing strict pool isolation
// and 6-tuple lease binding (ADR-0002).
func (s *Service) ClaimJobLease(ctx context.Context, in ClaimLeaseInput) (ClaimLeaseResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return ClaimLeaseResult{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if strings.TrimSpace(in.RunnerPool) == "" || strings.TrimSpace(in.RunnerInstanceID) == "" {
		return ClaimLeaseResult{}, fmt.Errorf("%w: runner_pool and runner_instance_id are required", ErrInvalidArgument)
	}

	var job WorkflowJob
	if strings.TrimSpace(in.JobID) != "" {
		job, err = s.store.GetJob(ctx, tenantID, in.JobID)
		if err != nil {
			return ClaimLeaseResult{}, err
		}
		// Enforce strict pool isolation (ADR-0002 invariant 3): untrusted-pr can NEVER claim protected/gate jobs.
		if job.RunnerPool != in.RunnerPool {
			return ClaimLeaseResult{}, fmt.Errorf("%w: runner pool %q cannot lease job in pool %q",
				ErrPoolIsolationViolation, in.RunnerPool, job.RunnerPool)
		}
		if job.Status != JobStatusQueued {
			return ClaimLeaseResult{}, fmt.Errorf("%w: job %s is not queued (status=%s)", ErrConflict, job.ID, job.Status)
		}
	} else {
		job, err = s.store.FindQueuedJobForPool(ctx, tenantID, in.RunnerPool, in.Labels)
		if err != nil {
			return ClaimLeaseResult{}, err
		}
	}

	// Verify pool isolation invariant explicitly even on pool lookup.
	if IsUntrustedPool(in.RunnerPool) && IsProtectedPool(job.RunnerPool) {
		return ClaimLeaseResult{}, fmt.Errorf("%w: untrusted pool cannot lease protected/gate job", ErrPoolIsolationViolation)
	}

	wfRun, err := s.store.GetRun(ctx, tenantID, job.RunID)
	if err != nil {
		return ClaimLeaseResult{}, err
	}

	placement, err := s.ResolvePlacement(tenantID, job.RepoID, job.RunnerPool, job.Labels)
	if err != nil {
		return ClaimLeaseResult{}, err
	}

	now := time.Now().UTC()
	leaseUUID, err := id.NewID()
	if err != nil {
		return ClaimLeaseResult{}, err
	}
	attemptID := fmt.Sprintf("att_%02d", job.Attempt)

	claims := RuntimeTokenClaims{
		Subject:         job.ID,
		TenantID:        tenantID,
		RepoID:          job.RepoID,
		RunID:           job.RunID,
		JobID:           job.ID,
		AttemptID:       attemptID,
		RefScope:        wfRun.RefName,
		BaseRefScope:    wfRun.BaseRefName,
		DefaultRefScope: wfRun.DefaultRefName,
		RunnerPool:      job.RunnerPool,
		RunnerInstance:  in.RunnerInstanceID,
		CommitOID:       wfRun.CommitOID,
		Scopes:          []string{"artifact:read", "artifact:write", "cache:read", "cache:write", "logs:write"},
	}
	runtimeToken, jti, err := s.tokens.MintRuntimeToken(claims, MaxRuntimeTokenTTL)
	if err != nil {
		return ClaimLeaseResult{}, err
	}
	gitToken, _, err := s.tokens.MintGitReadToken(claims, MaxGitTokenTTL)
	if err != nil {
		return ClaimLeaseResult{}, err
	}

	lease := RunnerLease{
		LeaseID:                 "lse_" + leaseUUID,
		TenantID:                tenantID,
		RepoID:                  job.RepoID,
		RunID:                   job.RunID,
		JobID:                   job.ID,
		AttemptID:               attemptID,
		RunnerPool:              job.RunnerPool,
		RunnerInstanceID:        in.RunnerInstanceID,
		TokenJTI:                jti,
		State:                   LeaseStateActive,
		EndpointOverrideAllowed: placement.EndpointOverrideAllowed,
		LogStreamURL:            fmt.Sprintf("%s/v1/runner/leases/lse_%s/logs", s.baseURL, leaseUUID),
		RuntimeToken:            runtimeToken,
		GitReadToken:            gitToken,
		HeartbeatAt:             now,
		ExpiresAt:               now.Add(s.leaseDuration),
		CreatedAt:               now,
	}

	if err := s.store.CreateLease(ctx, lease); err != nil {
		return ClaimLeaseResult{}, err
	}

	job.Status = JobStatusInProgress
	job.StartedAt = &now
	if err := s.store.UpdateJob(ctx, job); err != nil {
		return ClaimLeaseResult{}, err
	}
	wfSource := NormalizeWorkflowSource(wfRun.WorkflowSource, wfRun.TriggerEvent)
	poolClass := ClassifyRunnerPool(job.RunnerPool)
	bindingDigest := ComputeCheckBindingDigest(CheckBinding{
		AppID:           wfRun.AppID,
		CheckName:       job.JobKey,
		RunnerPoolClass: poolClass,
		WorkflowPath:    wfRun.WorkflowPath,
		WorkflowSource:  wfSource,
	})
	s.bumpAndEmitChecksState(ctx, tenantID, job.RepoID, wfRun.CommitOID, wfRun.ActorID, job.RunID, job.JobKey, ConclusionInProgress, bindingDigest, wfSource, poolClass)

	coreTenantID := wfRun.CoreTenantID
	coreRepoID := wfRun.CoreRepoID
	if (coreTenantID == "" || coreRepoID == "") && s.repoResolver != nil {
		if meta, rErr := s.repoResolver.ResolveByFullName(ctx, tenantID, wfRun.RepoID); rErr == nil {
			coreTenantID = meta.CoreTenantID
			coreRepoID = meta.CoreRepoID
		}
	}

	return ClaimLeaseResult{
		Lease:        lease,
		Job:          job,
		CommitOID:    wfRun.CommitOID,
		RefName:      wfRun.RefName,
		CoreTenantID: coreTenantID,
		CoreRepoID:   coreRepoID,
	}, nil
}

// HeartbeatInput carries the 6-tuple lease binding for heartbeat & cancel-poll.
type HeartbeatInput struct {
	LeaseID string     `json:"lease_id"`
	Tuple   LeaseTuple `json:"tuple"`
}

// HeartbeatResult returns cancel directives (<200ms cancel-poll) and refreshed tokens.
type HeartbeatResult struct {
	CancelRequested       bool      `json:"cancel_requested"`
	RefreshedRuntimeToken string    `json:"refreshed_runtime_token,omitempty"`
	RefreshedGitReadToken string    `json:"refreshed_git_read_token,omitempty"`
	ExpiresAt             time.Time `json:"expires_at"`
}

// HeartbeatJobLease verifies 6-tuple lease binding, returns immediate cancel_requested directive,
// and refreshes short-lived tokens only while the lease remains active.
func (s *Service) HeartbeatJobLease(ctx context.Context, in HeartbeatInput) (HeartbeatResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return HeartbeatResult{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	lease, err := s.store.GetLease(ctx, tenantID, in.LeaseID)
	if err != nil {
		return HeartbeatResult{}, err
	}
	if in.Tuple.TenantID == "" {
		in.Tuple.TenantID = tenantID
	}
	if err := VerifyLeaseTuple(lease.Tuple(), in.Tuple); err != nil {
		return HeartbeatResult{}, err
	}

	if lease.CancelRequested || lease.State == LeaseStateCancelled || s.tokens.IsRevoked(lease.TokenJTI) {
		return HeartbeatResult{
			CancelRequested: true,
			ExpiresAt:       lease.ExpiresAt,
		}, nil
	}
	if lease.State != LeaseStateActive {
		return HeartbeatResult{}, fmt.Errorf("%w: lease is %s", ErrConflict, lease.State)
	}

	wfRun, err := s.store.GetRun(ctx, tenantID, lease.RunID)
	if err != nil {
		return HeartbeatResult{}, err
	}

	now := time.Now().UTC()
	claims := RuntimeTokenClaims{
		Subject:         lease.JobID,
		TenantID:        lease.TenantID,
		RepoID:          lease.RepoID,
		RunID:           lease.RunID,
		JobID:           lease.JobID,
		AttemptID:       lease.AttemptID,
		RefScope:        wfRun.RefName,
		BaseRefScope:    wfRun.BaseRefName,
		DefaultRefScope: wfRun.DefaultRefName,
		RunnerPool:      lease.RunnerPool,
		RunnerInstance:  lease.RunnerInstanceID,
		CommitOID:       wfRun.CommitOID,
		Scopes:          []string{"artifact:read", "artifact:write", "cache:read", "cache:write", "logs:write"},
	}
	newRuntimeToken, newJTI, err := s.tokens.MintRuntimeToken(claims, MaxRuntimeTokenTTL)
	if err != nil {
		return HeartbeatResult{}, err
	}
	newGitToken, _, err := s.tokens.MintGitReadToken(claims, MaxGitTokenTTL)
	if err != nil {
		return HeartbeatResult{}, err
	}

	lease.TokenJTI = newJTI
	lease.HeartbeatAt = now
	lease.ExpiresAt = now.Add(s.leaseDuration)
	if err := s.store.UpdateLease(ctx, lease); err != nil {
		return HeartbeatResult{}, err
	}

	return HeartbeatResult{
		CancelRequested:       false,
		RefreshedRuntimeToken: newRuntimeToken,
		RefreshedGitReadToken: newGitToken,
		ExpiresAt:             lease.ExpiresAt,
	}, nil
}

// AppendLogsInput appends ANSI log chunks for an active lease.
type AppendLogsInput struct {
	LeaseID string     `json:"lease_id"`
	Tuple   LeaseTuple `json:"tuple"`
	Chunks  []LogChunk `json:"chunks"`
}

// AppendJobLogs verifies the 6-tuple lease binding and fans out ANSI log chunks to SSE subscribers.
func (s *Service) AppendJobLogs(ctx context.Context, in AppendLogsInput) (int64, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	lease, err := s.store.GetLease(ctx, tenantID, in.LeaseID)
	if err != nil {
		return 0, err
	}
	if in.Tuple.TenantID == "" {
		in.Tuple.TenantID = tenantID
	}
	if err := VerifyLeaseTuple(lease.Tuple(), in.Tuple); err != nil {
		return 0, err
	}
	return s.logs.Append(ctx, tenantID, lease.JobID, in.Chunks)
}

// ReportResultInput reports terminal job conclusion and outputs for a 6-tuple lease.
type ReportResultInput struct {
	LeaseID    string            `json:"lease_id"`
	Tuple      LeaseTuple        `json:"tuple"`
	Conclusion Conclusion        `json:"conclusion"`
	Outputs    map[string]string `json:"outputs,omitempty"`
}

// ReportJobResult verifies 6-tuple lease binding, idempotently records job conclusion and verdict,
// emits run.verdict.recorded (and run.completed when all jobs finish), and completes the log stream.
func (s *Service) ReportJobResult(ctx context.Context, in ReportResultInput) (WorkflowJob, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return WorkflowJob{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	lease, err := s.store.GetLease(ctx, tenantID, in.LeaseID)
	if err != nil {
		return WorkflowJob{}, err
	}
	if in.Tuple.TenantID == "" {
		in.Tuple.TenantID = tenantID
	}
	if err := VerifyLeaseTuple(lease.Tuple(), in.Tuple); err != nil {
		return WorkflowJob{}, err
	}

	job, err := s.store.GetJob(ctx, tenantID, lease.JobID)
	if err != nil {
		return WorkflowJob{}, err
	}
	if job.Status == JobStatusCompleted {
		return job, nil // idempotent replay
	}

	wfRun, runErr := s.store.GetRun(ctx, tenantID, job.RunID)
	appID := DefaultAppID
	if runErr == nil && wfRun.AppID != "" {
		appID = wfRun.AppID
	}
	normConc := NormalizeConclusion(appID, in.Conclusion)

	now := time.Now().UTC()
	job.Status = JobStatusCompleted
	job.Conclusion = normConc
	job.Outputs = in.Outputs
	job.CompletedAt = &now
	if key := s.archiveJobLogs(ctx, tenantID, job); key != "" {
		job.LogObjectKey = key
	}
	if err := s.store.UpdateJob(ctx, job); err != nil {
		return WorkflowJob{}, err
	}

	lease.State = LeaseStateCompleted
	_ = s.store.UpdateLease(ctx, lease)
	s.tokens.RevokeJTI(lease.TokenJTI)
	_ = s.logs.Complete(ctx, tenantID, job.ID)
	s.notifyJobUpdate(tenantID, job.ID)

	if runErr == nil {
		_ = s.recordAndEmitVerdict(ctx, wfRun, job, normConc, false)
		s.maybeCompleteRun(ctx, wfRun)
	}
	return job, nil
}

// LoadArchivedJobLogs reads and decodes a job's archived JSONL log stream from BlobStorage.
func (s *Service) LoadArchivedJobLogs(ctx context.Context, objectKey string) ([]LogChunk, error) {
	raw, err := s.blobs.GetObject(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	return DecodeLogChunksJSONL(raw)
}

func (s *Service) archiveJobLogs(ctx context.Context, tenantID string, job WorkflowJob) string {
	chunks, err := s.logs.Snapshot(ctx, tenantID, job.ID)
	if err != nil {
		slog.WarnContext(ctx, "failed to snapshot job logs for archival", "job_id", job.ID, "err", err)
		return ""
	}
	if len(chunks) == 0 {
		return ""
	}
	raw, err := EncodeLogChunksJSONL(chunks)
	if err != nil {
		slog.WarnContext(ctx, "failed to encode job logs as jsonl", "job_id", job.ID, "err", err)
		return ""
	}
	key, err := JobLogObjectKey(tenantID, job.RunID, job.ID)
	if err != nil {
		slog.WarnContext(ctx, "failed to build job log object key", "job_id", job.ID, "err", err)
		return ""
	}
	if err := s.blobs.PutObject(ctx, key, "application/x-ndjson", raw); err != nil {
		slog.WarnContext(ctx, "failed to archive job logs to blob storage", "job_id", job.ID, "key", key, "err", err)
		return ""
	}
	if err := s.store.SetJobLogObjectKey(ctx, tenantID, job.ID, key); err != nil {
		slog.WarnContext(ctx, "failed to persist job log_object_key", "job_id", job.ID, "key", key, "err", err)
	}
	return key
}

func (s *Service) recordAndEmitVerdict(ctx context.Context, wfRun WorkflowRun, job WorkflowJob, conc Conclusion, reused bool) error {
	vUUID, err := id.NewID()
	if err != nil {
		return err
	}
	appID := wfRun.AppID
	if appID == "" {
		appID = DefaultAppID
	}
	normConc := NormalizeConclusion(appID, conc)
	poolClass := ClassifyRunnerPool(job.RunnerPool)
	wfSource := NormalizeWorkflowSource(wfRun.WorkflowSource, wfRun.TriggerEvent)
	bindingDigest := ComputeCheckBindingDigest(CheckBinding{
		AppID:           appID,
		CheckName:       job.JobKey,
		RunnerPoolClass: poolClass,
		WorkflowPath:    wfRun.WorkflowPath,
		WorkflowSource:  wfSource,
	})
	v := CheckVerdict{
		ID:                 "vrd_" + vUUID,
		TenantID:           wfRun.TenantID,
		RepoID:             wfRun.RepoID,
		RunID:              wfRun.ID,
		CommitOID:          wfRun.CommitOID,
		TreeOID:            wfRun.TreeOID,
		CheckName:          job.JobKey,
		AppID:              appID,
		RunnerPool:         job.RunnerPool,
		RunnerPoolClass:    poolClass,
		WorkflowPath:       wfRun.WorkflowPath,
		WorkflowSource:     wfSource,
		WorkflowSourceOID:  wfRun.WorkflowSourceOID,
		TriggerEvent:       wfRun.TriggerEvent,
		CheckBindingDigest: bindingDigest,
		PolicyVersion:      wfRun.PolicyVersion,
		Conclusion:         normConc,
		ReusedFromTreeOID:  reused,
		CreatedAt:          time.Now().UTC(),
	}
	if err := s.store.RecordVerdict(ctx, v); err != nil {
		return err
	}
	rev := s.bumpAndEmitChecksState(ctx, v.TenantID, v.RepoID, v.CommitOID, wfRun.ActorID, v.RunID, v.CheckName, v.Conclusion, v.CheckBindingDigest, v.WorkflowSource, v.RunnerPoolClass)

	evtID, _ := id.NewID()
	return s.events.Publish(ctx, EventVerdictRecorded, "evt_"+evtID, wfRun.TenantID, wfRun.RepoID, wfRun.ActorID, VerdictRecordedPayload{
		VerdictID:          v.ID,
		RunID:              v.RunID,
		CommitOID:          v.CommitOID,
		TreeOID:            v.TreeOID,
		CheckName:          v.CheckName,
		AppID:              v.AppID,
		RunnerPool:         v.RunnerPool,
		RunnerPoolClass:    v.RunnerPoolClass,
		WorkflowPath:       v.WorkflowPath,
		WorkflowSource:     v.WorkflowSource,
		WorkflowSourceOID:  v.WorkflowSourceOID,
		TriggerEvent:       v.TriggerEvent,
		CheckBindingDigest: v.CheckBindingDigest,
		PolicyVersion:      v.PolicyVersion,
		Conclusion:         v.Conclusion,
		ReusedFromTreeOID:  v.ReusedFromTreeOID,
		ChecksStateRev:     rev,
	})
}

func (s *Service) bumpAndEmitChecksState(
	ctx context.Context,
	tenantID, repoID, commitOID, actorID, runID, checkName string,
	conc Conclusion,
	bindingDigest string,
	wfSource WorkflowSourceKind,
	poolClass RunnerPoolClass,
) int64 {
	if tenantID == "" || repoID == "" || commitOID == "" {
		return 0
	}
	rev, err := s.store.BumpCommitChecksStateRev(ctx, tenantID, repoID, commitOID)
	if err != nil {
		slog.WarnContext(ctx, "failed to bump commit checks_state_rev", "repo_id", repoID, "commit_oid", commitOID, "err", err)
		return 0
	}
	evtID, _ := id.NewID()
	_ = s.events.Publish(ctx, EventChecksStateUpdated, "evt_"+evtID, tenantID, repoID, actorID, ChecksStateUpdatedPayload{
		CommitOID:          commitOID,
		ChecksStateRev:     rev,
		RunID:              runID,
		CheckName:          checkName,
		Conclusion:         conc,
		CheckBindingDigest: bindingDigest,
		WorkflowSource:     wfSource,
		RunnerPoolClass:    poolClass,
	})
	return rev
}

// GetCommitChecks returns the latest check conclusions with provenance and monotonic checks_state_rev
// for (tenant_id, repo_id, commit_oid).
func (s *Service) GetCommitChecks(ctx context.Context, repoID, commitOID string) (CommitChecksResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return CommitChecksResult{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	repoID = strings.TrimSpace(repoID)
	commitOID = strings.TrimSpace(commitOID)
	if repoID == "" || commitOID == "" {
		return CommitChecksResult{}, fmt.Errorf("%w: repo_id and commit_oid are required", ErrInvalidArgument)
	}
	return s.store.ListCommitChecks(ctx, tenantID, repoID, commitOID)
}

// RecordCheckVerdictInput records a check verdict directly (e.g. external Checks API or Gate/Run verdict ingestion).
type RecordCheckVerdictInput struct {
	RepoID            string             `json:"repo_id"`
	RunID             string             `json:"run_id,omitempty"`
	BatchRunID        string             `json:"batch_run_id,omitempty"`
	QueueEntryID      string             `json:"queue_entry_id,omitempty"`
	CommitOID         string             `json:"commit_oid"`
	TreeOID           string             `json:"tree_oid,omitempty"`
	CheckName         string             `json:"check_name"`
	AppID             string             `json:"app_id"`
	RunnerPool        string             `json:"runner_pool"`
	WorkflowPath      string             `json:"workflow_path,omitempty"`
	WorkflowSource    WorkflowSourceKind `json:"workflow_source,omitempty"`
	WorkflowSourceOID string             `json:"workflow_source_oid,omitempty"`
	TriggerEvent      string             `json:"trigger_event,omitempty"`
	PolicyVersion     string             `json:"policy_version,omitempty"`
	Conclusion        Conclusion         `json:"conclusion"`
	ActorID           string             `json:"actor_id,omitempty"`
}

// RecordCheckVerdict validates, normalizes Run-only INFRA_ERROR, persists provenance + check_binding_digest,
// bumps checks_state_rev, and emits STRAVIN_RUN verdict and state-rev events.
func (s *Service) RecordCheckVerdict(ctx context.Context, in RecordCheckVerdictInput) (CheckVerdict, int64, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return CheckVerdict{}, 0, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if strings.TrimSpace(in.RepoID) == "" || strings.TrimSpace(in.CommitOID) == "" || strings.TrimSpace(in.CheckName) == "" {
		return CheckVerdict{}, 0, fmt.Errorf("%w: repo_id, commit_oid, and check_name are required", ErrInvalidArgument)
	}
	appID := strings.TrimSpace(in.AppID)
	if appID == "" {
		appID = DefaultAppID
	}
	pool := strings.TrimSpace(in.RunnerPool)
	if pool == "" {
		pool = PoolDefault
	}
	policyVer := strings.TrimSpace(in.PolicyVersion)
	if policyVer == "" {
		policyVer = DefaultPolicyVersion
	}
	normConc := NormalizeConclusion(appID, in.Conclusion)
	poolClass := ClassifyRunnerPool(pool)
	wfSource := NormalizeWorkflowSource(in.WorkflowSource, in.TriggerEvent)
	bindingDigest := ComputeCheckBindingDigest(CheckBinding{
		AppID:           appID,
		CheckName:       in.CheckName,
		RunnerPoolClass: poolClass,
		WorkflowPath:    in.WorkflowPath,
		WorkflowSource:  wfSource,
	})

	vUUID, err := id.NewID()
	if err != nil {
		return CheckVerdict{}, 0, err
	}
	v := CheckVerdict{
		ID:                 "vrd_" + vUUID,
		TenantID:           tenantID,
		RepoID:             strings.TrimSpace(in.RepoID),
		RunID:              strings.TrimSpace(in.RunID),
		BatchRunID:         strings.TrimSpace(in.BatchRunID),
		QueueEntryID:       strings.TrimSpace(in.QueueEntryID),
		CommitOID:          strings.TrimSpace(in.CommitOID),
		TreeOID:            strings.TrimSpace(in.TreeOID),
		CheckName:          strings.TrimSpace(in.CheckName),
		AppID:              appID,
		RunnerPool:         pool,
		RunnerPoolClass:    poolClass,
		WorkflowPath:       strings.TrimSpace(in.WorkflowPath),
		WorkflowSource:     wfSource,
		WorkflowSourceOID:  strings.TrimSpace(in.WorkflowSourceOID),
		TriggerEvent:       strings.TrimSpace(in.TriggerEvent),
		CheckBindingDigest: bindingDigest,
		PolicyVersion:      policyVer,
		Conclusion:         normConc,
		CreatedAt:          time.Now().UTC(),
	}
	if err := s.store.RecordVerdict(ctx, v); err != nil {
		return CheckVerdict{}, 0, err
	}
	rev := s.bumpAndEmitChecksState(ctx, v.TenantID, v.RepoID, v.CommitOID, in.ActorID, v.RunID, v.CheckName, v.Conclusion, v.CheckBindingDigest, v.WorkflowSource, v.RunnerPoolClass)

	evtID, _ := id.NewID()
	_ = s.events.Publish(ctx, EventVerdictRecorded, "evt_"+evtID, v.TenantID, v.RepoID, in.ActorID, VerdictRecordedPayload{
		VerdictID:          v.ID,
		RunID:              v.RunID,
		BatchRunID:         v.BatchRunID,
		QueueEntryID:       v.QueueEntryID,
		CommitOID:          v.CommitOID,
		TreeOID:            v.TreeOID,
		CheckName:          v.CheckName,
		AppID:              v.AppID,
		RunnerPool:         v.RunnerPool,
		RunnerPoolClass:    v.RunnerPoolClass,
		WorkflowPath:       v.WorkflowPath,
		WorkflowSource:     v.WorkflowSource,
		WorkflowSourceOID:  v.WorkflowSourceOID,
		TriggerEvent:       v.TriggerEvent,
		CheckBindingDigest: v.CheckBindingDigest,
		PolicyVersion:      v.PolicyVersion,
		Conclusion:         v.Conclusion,
		ChecksStateRev:     rev,
	})
	return v, rev, nil
}

func (s *Service) maybeCompleteRun(ctx context.Context, wfRun WorkflowRun) {
	jobs, err := s.store.ListJobsByRun(ctx, wfRun.TenantID, wfRun.ID)
	if err != nil || len(jobs) == 0 {
		return
	}
	overall := ConclusionSuccess
	for _, j := range jobs {
		if j.Status != JobStatusCompleted && j.Status != JobStatusCancelled {
			return
		}
		if j.Conclusion != ConclusionSuccess && j.Conclusion != ConclusionSkipped && j.Conclusion != ConclusionNeutral && overall == ConclusionSuccess {
			overall = j.Conclusion
		}
	}
	updated, err := s.store.UpdateRunStatus(ctx, wfRun.TenantID, wfRun.ID, RunStatusCompleted, overall, "", "")
	if err != nil {
		return
	}
	evtID, _ := id.NewID()
	_ = s.events.Publish(ctx, EventRunCompleted, "evt_"+evtID, wfRun.TenantID, wfRun.RepoID, wfRun.ActorID, RunCompletedPayload{
		RunID:      updated.ID,
		CommitOID:  updated.CommitOID,
		TreeOID:    updated.TreeOID,
		Status:     updated.Status,
		Conclusion: updated.Conclusion,
	})
}

// ---- Artifacts Wire API (run-artifacts-cache.md Section 5) ----

// CreateArtifactInput initiates an artifact multipart upload.
type CreateArtifactInput struct {
	Name             string `json:"name"`
	ArchiveFormat    string `json:"archive_format,omitempty"`
	RetentionDays    int    `json:"retention_days,omitempty"`
	EstimatedBytes   int64  `json:"estimated_bytes,omitempty"`
	InitialPartCount int    `json:"initial_part_count,omitempty"`
	Overwrite        bool   `json:"overwrite,omitempty"`
}

// CreateArtifactResult is returned on 201 Created for POST /v1/artifacts.
type CreateArtifactResult struct {
	ArtifactID    string          `json:"artifact_id"`
	UploadID      string          `json:"upload_id"`
	Mode          string          `json:"mode"`
	PartSizeBytes int64           `json:"part_size_bytes"`
	MaxParts      int             `json:"max_parts"`
	ExpiresAt     time.Time       `json:"expires_at"`
	Parts         []PresignedPart `json:"parts"`
}

// CreateArtifact authorizes the runtime token, inserts a PENDING artifact, and mints upload part URLs.
func (s *Service) CreateArtifact(ctx context.Context, claims RuntimeTokenClaims, in CreateArtifactInput) (CreateArtifactResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "artifact:write"); err != nil {
		return CreateArtifactResult{}, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return CreateArtifactResult{}, fmt.Errorf("%w: artifact name is required", ErrInvalidArgument)
	}
	archiveFormat, err := normalizeArchiveFormat(in.ArchiveFormat)
	if err != nil {
		return CreateArtifactResult{}, err
	}
	in.ArchiveFormat = archiveFormat
	if err := validateKeySegment("tenant_id", claims.TenantID); err != nil {
		return CreateArtifactResult{}, err
	}
	if err := validateObjectKey(claims.RepoID); err != nil {
		return CreateArtifactResult{}, fmt.Errorf("%w: invalid repo_id", ErrInvalidArgument)
	}
	if err := validateKeySegment("run_id", claims.RunID); err != nil {
		return CreateArtifactResult{}, err
	}
	retention := in.RetentionDays
	if retention <= 0 {
		retention = DefaultRetentionDays
	}
	if retention > MaxRetentionDays {
		retention = MaxRetentionDays
	}
	partCount := in.InitialPartCount
	if partCount <= 0 {
		partCount = 1
	}

	artUUID, err := id.NewID()
	if err != nil {
		return CreateArtifactResult{}, err
	}
	uploadUUID, err := id.NewID()
	if err != nil {
		return CreateArtifactResult{}, err
	}

	now := time.Now().UTC()
	artID := "art_" + artUUID
	uploadID := "mpu_" + uploadUUID
	s3Key := fmt.Sprintf("tenants/%s/repos/%s/artifacts/%s/%s.%s", claims.TenantID, claims.RepoID, claims.RunID, artID, in.ArchiveFormat)
	if err := validateObjectKey(s3Key); err != nil {
		return CreateArtifactResult{}, err
	}

	art := Artifact{
		ID:            artID,
		TenantID:      claims.TenantID,
		RepoID:        claims.RepoID,
		RunID:         claims.RunID,
		JobID:         claims.JobID,
		Name:          in.Name,
		ArchiveFormat: in.ArchiveFormat,
		Status:        ArtifactStatusPending,
		UploadID:      uploadID,
		S3Key:         s3Key,
		ExpiresAt:     now.Add(time.Duration(retention) * 24 * time.Hour),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.CreateArtifact(ctx, art, in.Overwrite); err != nil {
		return CreateArtifactResult{}, err
	}

	parts, err := s.blobs.MintUploadParts(ctx, s3Key, uploadID, 1, partCount, MaxUploadURLTTL)
	if err != nil {
		return CreateArtifactResult{}, err
	}

	return CreateArtifactResult{
		ArtifactID:    artID,
		UploadID:      uploadID,
		Mode:          s.blobs.Mode(),
		PartSizeBytes: DefaultPartSizeBytes,
		MaxParts:      MaxMultipartParts,
		ExpiresAt:     art.ExpiresAt,
		Parts:         parts,
	}, nil
}

// MintArtifactParts mints additional upload part URLs for an in-flight artifact upload.
func (s *Service) MintArtifactParts(ctx context.Context, claims RuntimeTokenClaims, artifactID, uploadID string, startPart, count int) ([]PresignedPart, error) {
	if err := verifyTokenTenancy(ctx, claims, "artifact:write"); err != nil {
		return nil, err
	}
	art, err := s.store.GetArtifact(ctx, claims.TenantID, artifactID)
	if err != nil {
		return nil, err
	}
	if art.UploadID != uploadID {
		return nil, fmt.Errorf("%w: upload_id mismatch", ErrInvalidArgument)
	}
	return s.blobs.MintUploadParts(ctx, art.S3Key, uploadID, startPart, count, MaxUploadURLTTL)
}

// FinalizeArtifactInput completes an artifact upload and records its SHA-256 manifest.
type FinalizeArtifactInput struct {
	UploadID          string                  `json:"upload_id"`
	ArchiveSHA256     string                  `json:"archive_sha256"`
	TotalBytes        int64                   `json:"total_bytes"`
	UncompressedBytes int64                   `json:"uncompressed_bytes"`
	FileCount         int                     `json:"file_count"`
	ETags             []PartETag              `json:"etags"`
	SHA256Manifest    []ArtifactManifestEntry `json:"sha256_manifest"`
}

// FinalizeArtifact completes multipart storage and transitions the artifact to READY.
func (s *Service) FinalizeArtifact(ctx context.Context, claims RuntimeTokenClaims, artifactID string, in FinalizeArtifactInput) (Artifact, error) {
	if err := verifyTokenTenancy(ctx, claims, "artifact:write"); err != nil {
		return Artifact{}, err
	}
	art, err := s.store.GetArtifact(ctx, claims.TenantID, artifactID)
	if err != nil {
		return Artifact{}, err
	}
	if art.UploadID != in.UploadID {
		return Artifact{}, fmt.Errorf("%w: upload_id mismatch", ErrInvalidArgument)
	}
	if err := s.blobs.CompleteUpload(ctx, art.S3Key, in.UploadID, in.ETags); err != nil {
		return Artifact{}, err
	}
	return s.store.FinalizeArtifact(ctx, claims.TenantID, artifactID, in.UploadID, in.ArchiveSHA256, in.TotalBytes, in.UncompressedBytes, in.FileCount, in.SHA256Manifest)
}

// ListArtifacts returns READY artifacts for runID.
func (s *Service) ListArtifacts(ctx context.Context, claims RuntimeTokenClaims, runID, nameFilter string) ([]Artifact, error) {
	if err := verifyTokenTenancy(ctx, claims, "artifact:read"); err != nil {
		return nil, err
	}
	return s.store.ListArtifacts(ctx, claims.TenantID, runID, nameFilter)
}

// ArtifactDownloadResult contains the presigned GET URL and verified manifest.
type ArtifactDownloadResult struct {
	ArtifactID     string                  `json:"artifact_id"`
	Name           string                  `json:"name"`
	ArchiveFormat  string                  `json:"archive_format"`
	DownloadURL    string                  `json:"download_url"`
	URLExpiresAt   time.Time               `json:"url_expires_at"`
	TotalBytes     int64                   `json:"total_bytes"`
	ArchiveSHA256  string                  `json:"archive_sha256"`
	SHA256Manifest []ArtifactManifestEntry `json:"sha256_manifest,omitempty"`
}

// GetArtifactDownloadURL mints a <=120s download URL for a READY artifact.
func (s *Service) GetArtifactDownloadURL(ctx context.Context, claims RuntimeTokenClaims, artifactID string) (ArtifactDownloadResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "artifact:read"); err != nil {
		return ArtifactDownloadResult{}, err
	}
	art, err := s.store.GetArtifact(ctx, claims.TenantID, artifactID)
	if err != nil {
		return ArtifactDownloadResult{}, err
	}
	if art.Status != ArtifactStatusReady {
		return ArtifactDownloadResult{}, fmt.Errorf("%w: artifact %s is not ready", ErrNotFound, artifactID)
	}
	dlURL, exp, err := s.blobs.MintDownloadURL(ctx, art.S3Key, MaxDownloadURLTTL)
	if err != nil {
		return ArtifactDownloadResult{}, err
	}
	return ArtifactDownloadResult{
		ArtifactID:     art.ID,
		Name:           art.Name,
		ArchiveFormat:  art.ArchiveFormat,
		DownloadURL:    dlURL,
		URLExpiresAt:   exp,
		TotalBytes:     art.TotalBytes,
		ArchiveSHA256:  art.ArchiveSHA256,
		SHA256Manifest: art.Manifest,
	}, nil
}

// ---- Cache Wire API (run-artifacts-cache.md Section 6) ----

// AllowedCacheReadScopes derives the ordered cache read search path strictly from verified JWT claims
// enforcing Section 4.2 branch/pool cache-poisoning isolation.
func AllowedCacheReadScopes(claims RuntimeTokenClaims) []string {
	var scopes []string
	add := func(sc string) {
		sc = strings.TrimSpace(sc)
		if sc == "" || slices.Contains(scopes, sc) {
			return
		}
		// Non-Negotiable Invariant 2: gate/protected pools NEVER read from unmerged PR scopes.
		if IsProtectedPool(claims.RunnerPool) && IsPRRefScope(sc) {
			return
		}
		scopes = append(scopes, sc)
	}

	add(claims.RefScope)
	add(claims.BaseRefScope)
	add(claims.DefaultRefScope)
	return scopes
}

// LookupCacheInput queries cache entries across the caller's allowed read scopes.
type LookupCacheInput struct {
	PrimaryKey  string   `json:"primary_key"`
	RestoreKeys []string `json:"restore_keys,omitempty"`
	Version     string   `json:"version"`
}

// LookupCacheResult returns exact, restore, or miss with a short-lived download URL on hit.
type LookupCacheResult struct {
	CacheHit      CacheHitTier `json:"cache_hit"`
	MatchedKey    string       `json:"matched_key,omitempty"`
	MatchedScope  string       `json:"matched_scope,omitempty"`
	CacheID       string       `json:"cache_id,omitempty"`
	ArchiveFormat string       `json:"archive_format,omitempty"`
	TotalBytes    int64        `json:"total_bytes,omitempty"`
	ArchiveSHA256 string       `json:"archive_sha256,omitempty"`
	DownloadURL   string       `json:"download_url,omitempty"`
	URLExpiresAt  *time.Time   `json:"url_expires_at,omitempty"`
}

// LookupCache evaluates primary_key across ordered read scopes first, then restore_keys[] in caller order.
func (s *Service) LookupCache(ctx context.Context, claims RuntimeTokenClaims, in LookupCacheInput) (LookupCacheResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:read"); err != nil {
		return LookupCacheResult{}, err
	}
	if strings.TrimSpace(in.PrimaryKey) == "" || strings.TrimSpace(in.Version) == "" {
		return LookupCacheResult{}, fmt.Errorf("%w: primary_key and version are required", ErrInvalidArgument)
	}

	scopes := AllowedCacheReadScopes(claims)

	// 1. Exact primary_key across ordered read scopes.
	for _, sc := range scopes {
		entry, ok, err := s.store.LookupCacheExact(ctx, claims.TenantID, claims.RepoID, sc, in.Version, in.PrimaryKey)
		if err != nil {
			return LookupCacheResult{}, err
		}
		if ok && !cacheEntryViolatesPoolIsolation(claims.RunnerPool, entry) {
			return s.buildCacheHitResult(ctx, CacheHitExact, entry)
		}
	}

	// 2. Ordered restore_keys[] prefix matches across ordered read scopes.
	for _, prefix := range in.RestoreKeys {
		if strings.TrimSpace(prefix) == "" {
			continue
		}
		for _, sc := range scopes {
			entry, ok, err := s.store.LookupCachePrefix(ctx, claims.TenantID, claims.RepoID, sc, in.Version, prefix)
			if err != nil {
				return LookupCacheResult{}, err
			}
			if ok && !cacheEntryViolatesPoolIsolation(claims.RunnerPool, entry) {
				return s.buildCacheHitResult(ctx, CacheHitRestore, entry)
			}
		}
	}

	return LookupCacheResult{CacheHit: CacheHitMiss}, nil
}

func cacheEntryViolatesPoolIsolation(callerPool string, entry CacheEntry) bool {
	if IsProtectedPool(callerPool) && (IsUntrustedPool(entry.RunnerPool) || IsPRRefScope(entry.RefScope)) {
		return true
	}
	return false
}

func (s *Service) buildCacheHitResult(ctx context.Context, tier CacheHitTier, entry CacheEntry) (LookupCacheResult, error) {
	_ = s.store.TouchCacheAccessed(ctx, entry.TenantID, entry.ID, time.Now().UTC())
	dlURL, exp, err := s.blobs.MintDownloadURL(ctx, entry.S3Key, MaxDownloadURLTTL)
	if err != nil {
		return LookupCacheResult{}, err
	}
	return LookupCacheResult{
		CacheHit:      tier,
		MatchedKey:    entry.PrimaryKey,
		MatchedScope:  entry.RefScope,
		CacheID:       entry.ID,
		ArchiveFormat: entry.ArchiveFormat,
		TotalBytes:    entry.TotalBytes,
		ArchiveSHA256: entry.ArchiveSHA256,
		DownloadURL:   dlURL,
		URLExpiresAt:  &exp,
	}, nil
}

// ReserveCacheInput acquires an idempotent write lock in the caller's own ref_scope.
type ReserveCacheInput struct {
	PrimaryKey       string `json:"primary_key"`
	Version          string `json:"version"`
	ArchiveFormat    string `json:"archive_format,omitempty"`
	EstimatedBytes   int64  `json:"estimated_bytes,omitempty"`
	InitialPartCount int    `json:"initial_part_count,omitempty"`
}

// ReserveCacheResult returns the reserved cache_id and upload part URLs.
type ReserveCacheResult struct {
	CacheID       string          `json:"cache_id"`
	UploadID      string          `json:"upload_id"`
	Mode          string          `json:"mode"`
	PartSizeBytes int64           `json:"part_size_bytes"`
	Parts         []PresignedPart `json:"parts"`
}

// ReserveCache enforces write-to-own-scope-only isolation and returns 409 Conflict on duplicate.
func (s *Service) ReserveCache(ctx context.Context, claims RuntimeTokenClaims, in ReserveCacheInput) (ReserveCacheResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:write"); err != nil {
		return ReserveCacheResult{}, err
	}
	if strings.TrimSpace(in.PrimaryKey) == "" || strings.TrimSpace(in.Version) == "" {
		return ReserveCacheResult{}, fmt.Errorf("%w: primary_key and version are required", ErrInvalidArgument)
	}
	if strings.Contains(in.PrimaryKey, ",") || len(in.PrimaryKey) > 512 {
		return ReserveCacheResult{}, fmt.Errorf("%w: primary_key must be <=512 bytes with no commas", ErrInvalidArgument)
	}
	if in.EstimatedBytes > MaxSingleCacheBytes {
		return ReserveCacheResult{}, fmt.Errorf("%w: cache entry exceeds 5 GiB limit", ErrPayloadTooLarge)
	}
	if strings.TrimSpace(claims.RefScope) == "" {
		return ReserveCacheResult{}, fmt.Errorf("%w: token missing ref_scope", ErrPermissionDenied)
	}

	// Non-Negotiable Invariant 1: untrusted-pr can NEVER write to default, protected, or gate scopes.
	if IsUntrustedPool(claims.RunnerPool) {
		if claims.RefScope == claims.DefaultRefScope ||
			strings.HasPrefix(claims.RefScope, "refs/stravin/gate/") ||
			!IsPRRefScope(claims.RefScope) {
			return ReserveCacheResult{}, fmt.Errorf("%w: untrusted-pr pool cannot write to scope %q",
				ErrPoolIsolationViolation, claims.RefScope)
		}
	}

	archiveFormat, err := normalizeArchiveFormat(in.ArchiveFormat)
	if err != nil {
		return ReserveCacheResult{}, err
	}
	in.ArchiveFormat = archiveFormat
	if err := validateKeySegment("tenant_id", claims.TenantID); err != nil {
		return ReserveCacheResult{}, err
	}
	if err := validateObjectKey(claims.RepoID); err != nil {
		return ReserveCacheResult{}, fmt.Errorf("%w: invalid repo_id", ErrInvalidArgument)
	}
	partCount := in.InitialPartCount
	if partCount <= 0 {
		partCount = 1
	}

	cacheUUID, err := id.NewID()
	if err != nil {
		return ReserveCacheResult{}, err
	}
	uploadUUID, err := id.NewID()
	if err != nil {
		return ReserveCacheResult{}, err
	}

	now := time.Now().UTC()
	cacheID := "cch_" + cacheUUID
	uploadID := "mpu_" + uploadUUID
	s3Key := fmt.Sprintf("tenants/%s/repos/%s/cache/%s.%s", claims.TenantID, claims.RepoID, cacheID, in.ArchiveFormat)
	if err := validateObjectKey(s3Key); err != nil {
		return ReserveCacheResult{}, err
	}

	entry := CacheEntry{
		ID:             cacheID,
		TenantID:       claims.TenantID,
		RepoID:         claims.RepoID,
		RefScope:       claims.RefScope,
		RunnerPool:     claims.RunnerPool,
		PrimaryKey:     in.PrimaryKey,
		Version:        in.Version,
		ArchiveFormat:  in.ArchiveFormat,
		Status:         CacheStatusPending,
		UploadID:       uploadID,
		S3Key:          s3Key,
		LastAccessedAt: now,
		CreatedAt:      now,
	}
	if err := s.store.ReserveCache(ctx, entry); err != nil {
		return ReserveCacheResult{}, err
	}

	parts, err := s.blobs.MintUploadParts(ctx, s3Key, uploadID, 1, partCount, MaxUploadURLTTL)
	if err != nil {
		return ReserveCacheResult{}, err
	}
	return ReserveCacheResult{
		CacheID:       cacheID,
		UploadID:      uploadID,
		Mode:          s.blobs.Mode(),
		PartSizeBytes: DefaultPartSizeBytes,
		Parts:         parts,
	}, nil
}

// MintCacheParts mints additional upload part URLs for an in-flight cache upload.
func (s *Service) MintCacheParts(ctx context.Context, claims RuntimeTokenClaims, cacheID, uploadID string, startPart, count int) ([]PresignedPart, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:write"); err != nil {
		return nil, err
	}
	entry, err := s.store.GetCacheEntry(ctx, claims.TenantID, cacheID)
	if err != nil {
		return nil, err
	}
	if entry.UploadID != uploadID {
		return nil, fmt.Errorf("%w: upload_id mismatch", ErrInvalidArgument)
	}
	return s.blobs.MintUploadParts(ctx, entry.S3Key, uploadID, startPart, count, MaxUploadURLTTL)
}

// CommitCacheInput completes a reserved cache upload.
type CommitCacheInput struct {
	UploadID      string     `json:"upload_id"`
	ArchiveSHA256 string     `json:"archive_sha256"`
	TotalBytes    int64      `json:"total_bytes"`
	ETags         []PartETag `json:"etags"`
}

// CommitCache atomically publishes the cache entry and enforces per-repo LRU quota eviction.
func (s *Service) CommitCache(ctx context.Context, claims RuntimeTokenClaims, cacheID string, in CommitCacheInput) (CacheEntry, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:write"); err != nil {
		return CacheEntry{}, err
	}
	entry, err := s.store.GetCacheEntry(ctx, claims.TenantID, cacheID)
	if err != nil {
		return CacheEntry{}, err
	}
	if entry.UploadID != in.UploadID {
		return CacheEntry{}, fmt.Errorf("%w: upload_id mismatch", ErrInvalidArgument)
	}
	if err := s.blobs.CompleteUpload(ctx, entry.S3Key, in.UploadID, in.ETags); err != nil {
		return CacheEntry{}, err
	}
	committed, err := s.store.CommitCache(ctx, claims.TenantID, cacheID, in.UploadID, in.ArchiveSHA256, in.TotalBytes)
	if err != nil {
		return CacheEntry{}, err
	}

	evicted, err := s.store.EvictCacheLRU(ctx, claims.TenantID, claims.RepoID, s.cacheQuota)
	if err == nil {
		for _, e := range evicted {
			_ = s.blobs.DeleteObject(ctx, e.S3Key)
		}
	}
	return committed, nil
}

func normalizeArchiveFormat(raw string) (string, error) {
	if raw == "" {
		return DefaultArchiveFormat, nil
	}
	switch raw {
	case "tar.zst", "tar.gz", "zip":
		return raw, nil
	default:
		return "", fmt.Errorf("%w: unsupported archive_format %q", ErrInvalidArgument, raw)
	}
}

func validateKeySegment(field, raw string) error {
	if raw == "" || raw == "." || raw == ".." || strings.ContainsAny(raw, "/\\\x00") {
		return fmt.Errorf("%w: invalid %s", ErrInvalidArgument, field)
	}
	return nil
}

func verifyTokenTenancy(ctx context.Context, claims RuntimeTokenClaims, requiredScope string) error {
	if !claims.HasScope(requiredScope) {
		return fmt.Errorf("%w: missing scope %s", ErrPermissionDenied, requiredScope)
	}
	ctxTenant, err := tenant.FromContext(ctx)
	if err == nil && !tenant.Match(ctxTenant, claims.TenantID) {
		return fmt.Errorf("%w: header tenant does not match token tenant", ErrTenantMismatch)
	}
	return nil
}
