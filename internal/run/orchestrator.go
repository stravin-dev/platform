package run

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	temporalworkflow "go.temporal.io/sdk/workflow"

	"stravin.dev/platform/pkg/workflow"
)

// TaskQueueRunDAG is the Temporal task queue for stravin-run workflow DAG orchestration.
const TaskQueueRunDAG = "stravin-run-dag"

// WorkflowExecutionInput is the serializable input to Temporal ExecuteDAGWorkflow.
type WorkflowExecutionInput struct {
	TenantID          string                      `json:"tenant_id"`
	RepoID            string                      `json:"repo_id"`
	RunID             string                      `json:"run_id"`
	CommitOID         string                      `json:"commit_oid"`
	TreeOID           string                      `json:"tree_oid"`
	AppID             string                      `json:"app_id"`
	PolicyVersion     string                      `json:"policy_version"`
	WorkflowPath      string                      `json:"workflow_path,omitempty"`
	WorkflowSource    WorkflowSourceKind          `json:"workflow_source,omitempty"`
	WorkflowSourceOID string                      `json:"workflow_source_oid,omitempty"`
	Spec              workflow.WorkflowIR         `json:"spec"`
	OutputMappings    []WorkflowCallOutputMapping `json:"output_mappings,omitempty"`
}

// WorkflowExecutionResult summarizes the terminal outcome of a DAG workflow.
type WorkflowExecutionResult struct {
	RunID         string                       `json:"run_id"`
	Status        RunStatus                    `json:"status"`
	Conclusion    Conclusion                   `json:"conclusion"`
	JobOutcomes   map[string]Conclusion        `json:"job_outcomes"`
	JobOutputs    map[string]map[string]string `json:"job_outputs,omitempty"`
	CallerOutputs map[string]map[string]string `json:"caller_outputs,omitempty"`
	ReusedJobKeys []string                     `json:"reused_job_keys,omitempty"`
}

// ExpandedJobNode represents a concrete job execution node after matrix fan-out.
type ExpandedJobNode struct {
	JobKey     string            `json:"job_key"`
	BaseJobID  string            `json:"base_job_id"`
	Name       string            `json:"name"`
	Needs      []string          `json:"needs,omitempty"`
	RunnerPool string            `json:"runner_pool"`
	Labels     []string          `json:"labels,omitempty"`
	Matrix     map[string]string `json:"matrix,omitempty"`
	FailFast   bool              `json:"fail_fast,omitempty"`
	If         string            `json:"if,omitempty"`
	Spec       workflow.JobIR    `json:"spec"`
}

// JobDispatchInput is passed to the DispatchJob Temporal activity.
type JobDispatchInput struct {
	TenantID      string                       `json:"tenant_id"`
	RepoID        string                       `json:"repo_id"`
	RunID         string                       `json:"run_id"`
	CommitOID     string                       `json:"commit_oid"`
	TreeOID       string                       `json:"tree_oid"`
	AppID         string                       `json:"app_id"`
	PolicyVersion string                       `json:"policy_version"`
	Node          ExpandedJobNode              `json:"node"`
	NeedsOutputs  map[string]map[string]string `json:"needs_outputs,omitempty"`
}

// JobDispatchResult is returned by the DispatchJob Temporal activity.
type JobDispatchResult struct {
	JobKey            string            `json:"job_key"`
	Conclusion        Conclusion        `json:"conclusion"`
	ReusedFromTreeOID bool              `json:"reused_from_tree_oid"`
	Outputs           map[string]string `json:"outputs,omitempty"`
}

// CancelRunInput is passed to the CancelRun Temporal activity when a workflow is cancelled.
type CancelRunInput struct {
	TenantID string `json:"tenant_id"`
	RunID    string `json:"run_id"`
	Reason   string `json:"reason"`
}

// CompleteRunInput is passed to the CompleteRun Temporal activity at DAG completion.
type CompleteRunInput struct {
	TenantID   string     `json:"tenant_id"`
	RunID      string     `json:"run_id"`
	Status     RunStatus  `json:"status"`
	Conclusion Conclusion `json:"conclusion"`
}

// Orchestrator abstracts Temporal workflow lifecycle operations so stravin-run can run
// against a real Temporal server or an in-process DAG executor in local/test mode.
type Orchestrator interface {
	StartWorkflow(ctx context.Context, input WorkflowExecutionInput) (workflowID, runID string, err error)
	CancelWorkflow(ctx context.Context, workflowID, runID, reason string) error
}

// DAGActivities implements the Temporal Activities invoked by ExecuteDAGWorkflow.
type DAGActivities struct {
	CheckReuse  func(ctx context.Context, key TreeOIDReuseKey) (CheckVerdict, bool, error)
	DispatchJob func(ctx context.Context, in JobDispatchInput) (JobDispatchResult, error)
	CancelRun   func(ctx context.Context, in CancelRunInput) error
	CompleteRun func(ctx context.Context, in CompleteRunInput) error
}

// CheckTreeOIDReuseActivity checks if a partitioned tree_oid verdict can be reused.
func (a *DAGActivities) CheckTreeOIDReuseActivity(ctx context.Context, key TreeOIDReuseKey) (bool, error) {
	if a == nil || a.CheckReuse == nil {
		return false, nil
	}
	_, ok, err := a.CheckReuse(ctx, key)
	return ok, err
}

// DispatchJobActivity executes or queues a single expanded job node.
func (a *DAGActivities) DispatchJobActivity(ctx context.Context, in JobDispatchInput) (JobDispatchResult, error) {
	if a == nil || a.DispatchJob == nil {
		return JobDispatchResult{JobKey: in.Node.JobKey, Conclusion: ConclusionSuccess}, nil
	}
	return a.DispatchJob(ctx, in)
}

// CancelRunActivity revokes active leases and marks jobs cancelled (<200ms cancel propagation).
func (a *DAGActivities) CancelRunActivity(ctx context.Context, in CancelRunInput) error {
	if a == nil || a.CancelRun == nil {
		return nil
	}
	return a.CancelRun(ctx, in)
}

// CompleteRunActivity persists terminal run status and emits run.completed.
func (a *DAGActivities) CompleteRunActivity(ctx context.Context, in CompleteRunInput) error {
	if a == nil || a.CompleteRun == nil {
		return nil
	}
	return a.CompleteRun(ctx, in)
}

// ExpandWorkflowDAG expands matrix strategies and returns concrete job nodes in deterministic order.
func ExpandWorkflowDAG(spec workflow.WorkflowIR) ([]ExpandedJobNode, error) {
	if len(spec.Jobs) == 0 {
		return nil, fmt.Errorf("%w: workflow has no jobs", ErrInvalidArgument)
	}
	byBaseID := make(map[string]struct{}, len(spec.Jobs))
	for _, j := range spec.Jobs {
		byBaseID[j.ID] = struct{}{}
	}

	var nodes []ExpandedJobNode
	for _, job := range spec.Jobs {
		for _, dep := range job.Needs {
			if _, ok := byBaseID[dep]; !ok {
				return nil, fmt.Errorf("%w: job %q depends on unknown job %q", ErrInvalidArgument, job.ID, dep)
			}
		}
		combos := ExpandMatrix(job.Strategy)
		pool := job.RunnerPool
		if pool == "" {
			pool = PoolDefault
		}
		for idx, combo := range combos {
			jobKey := job.ID
			name := job.Name
			if name == "" {
				name = job.ID
			}
			if len(combo) > 0 {
				suffix := formatMatrixKey(combo, idx)
				jobKey = fmt.Sprintf("%s[%s]", job.ID, suffix)
				name = fmt.Sprintf("%s (%s)", name, suffix)
			}
			failFast := false
			if job.Strategy != nil {
				failFast = job.Strategy.FailFast
			}
			nodes = append(nodes, ExpandedJobNode{
				JobKey:     jobKey,
				BaseJobID:  job.ID,
				Name:       name,
				Needs:      append([]string(nil), job.Needs...),
				RunnerPool: pool,
				Labels:     append([]string(nil), job.RunsOn...),
				Matrix:     combo,
				FailFast:   failFast,
				If:         job.If,
				Spec:       job,
			})
		}
	}

	if err := detectDAGCycle(spec.Jobs); err != nil {
		return nil, err
	}
	return nodes, nil
}

// ExpandMatrix computes the deterministic cartesian product of matrix dimensions with include/exclude.
func ExpandMatrix(strategy *workflow.MatrixStrategyIR) []map[string]string {
	if strategy == nil || (len(strategy.Dimensions) == 0 && len(strategy.Include) == 0) {
		return []map[string]string{nil}
	}
	dimKeys := make([]string, 0, len(strategy.Dimensions))
	for k := range strategy.Dimensions {
		dimKeys = append(dimKeys, k)
	}
	sort.Strings(dimKeys)

	combos := []map[string]string{{}}
	for _, key := range dimKeys {
		vals := strategy.Dimensions[key]
		next := make([]map[string]string, 0, len(combos)*len(vals))
		for _, base := range combos {
			for _, v := range vals {
				c := make(map[string]string, len(base)+1)
				maps.Copy(c, base)
				c[key] = v
				next = append(next, c)
			}
		}
		combos = next
	}

	if len(strategy.Exclude) > 0 {
		filtered := make([]map[string]string, 0, len(combos))
		for _, c := range combos {
			if !matchesAnyMatrixFilter(c, strategy.Exclude) {
				filtered = append(filtered, c)
			}
		}
		combos = filtered
	}

	for _, inc := range strategy.Include {
		c := make(map[string]string, len(inc))
		maps.Copy(c, inc)
		combos = append(combos, c)
	}
	if len(combos) == 0 {
		return []map[string]string{nil}
	}
	return combos
}

func matchesAnyMatrixFilter(combo map[string]string, filters []map[string]string) bool {
	for _, f := range filters {
		if len(f) == 0 {
			continue
		}
		match := true
		for k, v := range f {
			if combo[k] != v {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func formatMatrixKey(combo map[string]string, fallbackIdx int) string {
	if len(combo) == 0 {
		return fmt.Sprintf("%d", fallbackIdx)
	}
	keys := make([]string, 0, len(combo))
	for k := range combo {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", k, combo[k]))
	}
	return strings.Join(parts, ",")
}

func detectDAGCycle(jobs []workflow.JobIR) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	adj := make(map[string][]string, len(jobs))
	for _, j := range jobs {
		adj[j.ID] = j.Needs
	}
	state := make(map[string]int, len(jobs))
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case visiting:
			return fmt.Errorf("%w: cycle detected in job needs involving %q", ErrInvalidArgument, id)
		case visited:
			return nil
		}
		state[id] = visiting
		for _, dep := range adj[id] {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[id] = visited
		return nil
	}
	for _, j := range jobs {
		if err := visit(j.ID); err != nil {
			return err
		}
	}
	return nil
}

// ExecuteDAGWorkflow is the Temporal Workflow executing a compiled WorkflowIR DAG
// with matrix fan-out/fan-in, needs edges, partitioned tree_oid reuse, and <200ms cancel propagation.
func ExecuteDAGWorkflow(ctx temporalworkflow.Context, input WorkflowExecutionInput) (WorkflowExecutionResult, error) {
	nodes, err := ExpandWorkflowDAG(input.Spec)
	if err != nil {
		return WorkflowExecutionResult{}, err
	}

	actOpts := temporalworkflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Minute,
		HeartbeatTimeout:    30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 1,
		},
	}
	actCtx := temporalworkflow.WithActivityOptions(ctx, actOpts)
	var acts *DAGActivities

	res := WorkflowExecutionResult{
		RunID:         input.RunID,
		Status:        RunStatusCompleted,
		Conclusion:    ConclusionSuccess,
		JobOutcomes:   make(map[string]Conclusion, len(nodes)),
		JobOutputs:    make(map[string]map[string]string),
		CallerOutputs: make(map[string]map[string]string),
	}

	// Group nodes by base job ID so needs edges fan-in across matrix shards.
	baseTotal := make(map[string]int)
	baseDone := make(map[string]int)
	baseFailed := make(map[string]bool)
	for _, n := range nodes {
		baseTotal[n.BaseJobID]++
	}

	pending := make(map[string]ExpandedJobNode, len(nodes))
	for _, n := range nodes {
		pending[n.JobKey] = n
	}

	type nodeResult struct {
		node ExpandedJobNode
		res  JobDispatchResult
		err  error
	}

	inFlight := 0
	resCh := temporalworkflow.NewChannel(ctx)

	computeCallerOutputs := func() {
		for _, m := range input.OutputMappings {
			allDone := len(m.TerminalIDs) > 0
			for _, tid := range m.TerminalIDs {
				if baseDone[tid] < baseTotal[tid] {
					allDone = false
					break
				}
			}
			if !allDone {
				continue
			}
			resolved := make(map[string]string, len(m.Outputs))
			for outName, expr := range m.Outputs {
				resolved[outName] = evaluateOutputExpr(expr, res.JobOutputs)
			}
			res.CallerOutputs[m.CallerJobID] = resolved
		}
	}

	buildNeedsOutputs := func() map[string]map[string]string {
		if len(res.JobOutputs) == 0 && len(res.CallerOutputs) == 0 {
			return nil
		}
		combined := make(map[string]map[string]string, len(res.JobOutputs)+len(res.CallerOutputs))
		for k, v := range res.JobOutputs {
			cp := make(map[string]string, len(v))
			maps.Copy(cp, v)
			combined[k] = cp
		}
		for k, v := range res.CallerOutputs {
			cp := make(map[string]string, len(v))
			maps.Copy(cp, v)
			combined[k] = cp
		}
		return combined
	}

	launchReady := func() {
		computeCallerOutputs()
		// Deterministic key order for Temporal replay safety.
		keys := make([]string, 0, len(pending))
		for k := range pending {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			node := pending[k]
			ready := true
			depFailed := false
			for _, dep := range node.Needs {
				if baseDone[dep] < baseTotal[dep] {
					ready = false
					break
				}
				if baseFailed[dep] {
					depFailed = true
				}
			}
			if !ready {
				continue
			}
			delete(pending, k)

			if depFailed && !strings.Contains(node.If, "always()") {
				res.JobOutcomes[node.JobKey] = ConclusionSkipped
				baseDone[node.BaseJobID]++
				baseFailed[node.BaseJobID] = true
				continue
			}

			needsOut := buildNeedsOutputs()
			inFlight++
			n := node
			if len(needsOut) > 0 {
				n.Spec = applyNeedsOutputsToJob(n.Spec, needsOut)
			}
			temporalworkflow.Go(ctx, func(gCtx temporalworkflow.Context) {
				gActCtx := temporalworkflow.WithActivityOptions(gCtx, actOpts)
				wfSource := NormalizeWorkflowSource(input.WorkflowSource, "")
				bindingDigest := ComputeCheckBindingDigest(CheckBinding{
					AppID:           input.AppID,
					CheckName:       n.JobKey,
					RunnerPoolClass: ClassifyRunnerPool(n.RunnerPool),
					WorkflowPath:    input.WorkflowPath,
					WorkflowSource:  wfSource,
				})
				reuseKey := TreeOIDReuseKey{
					TenantID:           input.TenantID,
					RepoID:             input.RepoID,
					TreeOID:            input.TreeOID,
					CheckName:          n.JobKey,
					AppID:              input.AppID,
					RunnerPool:         n.RunnerPool,
					CheckBindingDigest: bindingDigest,
					WorkflowSourceOID:  input.WorkflowSourceOID,
					PolicyVersion:      input.PolicyVersion,
				}
				var reused bool
				if input.TreeOID != "" {
					_ = temporalworkflow.ExecuteActivity(gActCtx, acts.CheckTreeOIDReuseActivity, reuseKey).Get(gCtx, &reused)
				}
				if reused {
					resCh.Send(gCtx, nodeResult{
						node: n,
						res: JobDispatchResult{
							JobKey:            n.JobKey,
							Conclusion:        ConclusionSuccess,
							ReusedFromTreeOID: true,
						},
					})
					return
				}

				var out JobDispatchResult
				callErr := temporalworkflow.ExecuteActivity(gActCtx, acts.DispatchJobActivity, JobDispatchInput{
					TenantID:      input.TenantID,
					RepoID:        input.RepoID,
					RunID:         input.RunID,
					CommitOID:     input.CommitOID,
					TreeOID:       input.TreeOID,
					AppID:         input.AppID,
					PolicyVersion: input.PolicyVersion,
					Node:          n,
					NeedsOutputs:  needsOut,
				}).Get(gCtx, &out)
				resCh.Send(gCtx, nodeResult{node: n, res: out, err: callErr})
			})
		}
	}

	launchReady()

	for inFlight > 0 || len(pending) > 0 {
		if inFlight == 0 {
			launchReady()
			if inFlight == 0 {
				break
			}
		}

		var nr nodeResult
		cancelled := false
		sel := temporalworkflow.NewSelector(ctx)
		sel.AddReceive(resCh, func(c temporalworkflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, &nr)
		})
		sel.AddReceive(ctx.Done(), func(_ temporalworkflow.ReceiveChannel, _ bool) {
			cancelled = true
		})
		sel.Select(ctx)

		if cancelled {
			discCtx, cancelDisc := temporalworkflow.NewDisconnectedContext(ctx)
			discActCtx := temporalworkflow.WithActivityOptions(discCtx, temporalworkflow.ActivityOptions{
				StartToCloseTimeout: 10 * time.Second,
			})
			_ = temporalworkflow.ExecuteActivity(discActCtx, acts.CancelRunActivity, CancelRunInput{
				TenantID: input.TenantID,
				RunID:    input.RunID,
				Reason:   "workflow cancelled",
			}).Get(discCtx, nil)
			cancelDisc()

			res.Status = RunStatusCancelled
			res.Conclusion = ConclusionCancelled
			return res, ctx.Err()
		}

		inFlight--
		conc := nr.res.Conclusion
		if nr.err != nil {
			if temporal.IsCanceledError(nr.err) {
				conc = ConclusionCancelled
			} else {
				conc = ConclusionFailure
			}
		}
		res.JobOutcomes[nr.node.JobKey] = conc
		if len(nr.res.Outputs) > 0 {
			cp := make(map[string]string, len(nr.res.Outputs))
			maps.Copy(cp, nr.res.Outputs)
			res.JobOutputs[nr.node.JobKey] = cp
			if nr.node.BaseJobID != "" && nr.node.BaseJobID != nr.node.JobKey {
				res.JobOutputs[nr.node.BaseJobID] = cp
			}
		}
		if nr.res.ReusedFromTreeOID {
			res.ReusedJobKeys = append(res.ReusedJobKeys, nr.node.JobKey)
		}
		baseDone[nr.node.BaseJobID]++
		if conc != ConclusionSuccess && conc != ConclusionSkipped && conc != ConclusionNeutral {
			baseFailed[nr.node.BaseJobID] = true
			if res.Conclusion == ConclusionSuccess {
				res.Conclusion = conc
			}
		}
		launchReady()
	}

	computeCallerOutputs()
	sort.Strings(res.ReusedJobKeys)
	_ = temporalworkflow.ExecuteActivity(actCtx, acts.CompleteRunActivity, CompleteRunInput{
		TenantID:   input.TenantID,
		RunID:      input.RunID,
		Status:     res.Status,
		Conclusion: res.Conclusion,
	}).Get(ctx, nil)

	return res, nil
}

func applyNeedsOutputsToJob(job workflow.JobIR, needsOut map[string]map[string]string) workflow.JobIR {
	jc := cloneJobIR(job)
	for k, v := range jc.Env {
		jc.Env[k] = substituteNeedsOutputs(v, needsOut)
	}
	for i := range jc.Steps {
		jc.Steps[i].Run = substituteNeedsOutputs(jc.Steps[i].Run, needsOut)
		for k, v := range jc.Steps[i].Env {
			jc.Steps[i].Env[k] = substituteNeedsOutputs(v, needsOut)
		}
		for k, v := range jc.Steps[i].With {
			jc.Steps[i].With[k] = substituteNeedsOutputs(v, needsOut)
		}
	}
	return jc
}

// TemporalOrchestrator executes DAG workflows via a real go.temporal.io/sdk/client.Client.
type TemporalOrchestrator struct {
	client    client.Client
	taskQueue string
}

// NewTemporalOrchestrator creates an Orchestrator backed by Temporal client c.
func NewTemporalOrchestrator(c client.Client, taskQueue string) *TemporalOrchestrator {
	if taskQueue == "" {
		taskQueue = TaskQueueRunDAG
	}
	return &TemporalOrchestrator{client: c, taskQueue: taskQueue}
}

func (o *TemporalOrchestrator) StartWorkflow(ctx context.Context, input WorkflowExecutionInput) (string, string, error) {
	wfID := "run-" + input.RunID
	we, err := o.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        wfID,
		TaskQueue: o.taskQueue,
	}, ExecuteDAGWorkflow, input)
	if err != nil {
		return "", "", fmt.Errorf("start temporal workflow: %w", err)
	}
	return we.GetID(), we.GetRunID(), nil
}

func (o *TemporalOrchestrator) CancelWorkflow(ctx context.Context, workflowID, runID, _ string) error {
	if err := o.client.CancelWorkflow(ctx, workflowID, runID); err != nil {
		return fmt.Errorf("cancel temporal workflow %s: %w", workflowID, err)
	}
	return nil
}

// InProcessOrchestrator tracks workflow cancellation in memory for local dev and unit tests
// without requiring an external Temporal server.
type InProcessOrchestrator struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

// NewInProcessOrchestrator creates a lightweight in-process Orchestrator.
func NewInProcessOrchestrator() *InProcessOrchestrator {
	return &InProcessOrchestrator{
		cancels: make(map[string]context.CancelFunc),
	}
}

func (o *InProcessOrchestrator) StartWorkflow(_ context.Context, input WorkflowExecutionInput) (string, string, error) {
	wfID := "inproc-" + input.RunID
	runID := "exec-" + input.RunID
	o.mu.Lock()
	o.cancels[wfID] = func() {}
	o.mu.Unlock()
	return wfID, runID, nil
}

func (o *InProcessOrchestrator) CancelWorkflow(_ context.Context, workflowID, _, _ string) error {
	o.mu.Lock()
	cancel, ok := o.cancels[workflowID]
	delete(o.cancels, workflowID)
	o.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
	return nil
}
