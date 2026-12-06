package gate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

const (
	// TaskQueueGate is the Temporal task queue for stravin-gate merge queue workflows and activities.
	TaskQueueGate = "stravin-gate"

	// QueryQueueState is the Temporal query name returning the durable MergeQueueWorkflowState.
	QueryQueueState = "queue_state"

	maxSignalsBeforeContinueAsNew = 1000
)

// MergeQueueWorkflowInput initializes a durable per-(tenant, repo, branch) merge queue workflow.
type MergeQueueWorkflowInput struct {
	TenantID     string                   `json:"tenant_id"`
	RepoID       string                   `json:"repo_id"`
	TargetBranch string                   `json:"target_branch"`
	IdleTimeout  time.Duration            `json:"idle_timeout,omitempty"`
	CarryState   *MergeQueueWorkflowState `json:"carry_state,omitempty"`
}

// MergeQueueWorkflowEntry tracks the durable per-entry state inside MergeQueueWorkflow.
type MergeQueueWorkflowEntry struct {
	QueueEntryID         string               `json:"queue_entry_id"`
	BatchRunID           string               `json:"batch_run_id,omitempty"`
	SpeculativeCommitOID string               `json:"speculative_commit_oid,omitempty"`
	SpeculativeTreeOID   string               `json:"speculative_tree_oid,omitempty"`
	BaseCommitOID        string               `json:"base_commit_oid,omitempty"`
	RequiredChecks       []RequiredCheck      `json:"required_checks,omitempty"`
	PassedChecks         map[string]bool      `json:"passed_checks,omitempty"`
	State                EntryState           `json:"state"`
	EvictionReason       string               `json:"eviction_reason,omitempty"`
	MergeInput           *MergeExecutionInput `json:"merge_input,omitempty"`
}

// MergeQueueWorkflowState is the durable, queryable state of a branch merge queue workflow.
type MergeQueueWorkflowState struct {
	WorkflowID     string                              `json:"workflow_id"`
	TenantID       string                              `json:"tenant_id"`
	RepoID         string                              `json:"repo_id"`
	TargetBranch   string                              `json:"target_branch"`
	Paused         bool                                `json:"paused"`
	PauseReason    string                              `json:"pause_reason,omitempty"`
	BaseCommitOID  string                              `json:"base_commit_oid,omitempty"`
	ActiveOrder    []string                            `json:"active_order"`
	Entries        map[string]*MergeQueueWorkflowEntry `json:"entries"`
	MergedEntries  []string                            `json:"merged_entries,omitempty"`
	EvictedEntries []string                            `json:"evicted_entries,omitempty"`
	LastMergedOID  string                              `json:"last_merged_oid,omitempty"`
	SignalsHandled int                                 `json:"signals_handled"`
}

// GateActivities executes durable Temporal activities for speculative merge trees,
// stravin-run gate builds, fast-cancel, DecideAndLand, and Core AtomicRefCAS landing.
type GateActivities struct {
	Core    CoreClient
	Run     RunClient
	Service *Service
}

// NewGateActivities constructs GateActivities with safe local defaults when clients are nil.
func NewGateActivities(core CoreClient, run RunClient) *GateActivities {
	if core == nil {
		core = NewLocalCoreClient()
	}
	if run == nil {
		run = NewLocalRunClient()
	}
	return &GateActivities{
		Core: core,
		Run:  run,
	}
}

// NewGateActivitiesWithService constructs GateActivities wired with svc for DecideAndLandActivity.
func NewGateActivitiesWithService(core CoreClient, run RunClient, svc *Service) *GateActivities {
	acts := NewGateActivities(core, run)
	acts.Service = svc
	return acts
}

// RegisterTemporalWorker registers the stravin-gate merge queue workflow and activities on w.
func RegisterTemporalWorker(w worker.Worker, core CoreClient, run RunClient, svc *Service) *GateActivities {
	acts := NewGateActivitiesWithService(core, run, svc)
	w.RegisterWorkflow(MergeQueueWorkflow)
	w.RegisterActivity(acts)
	return acts
}

// ComputeSpeculativeMergeActivity computes a speculative merge tree via CoreClient.
func (a *GateActivities) ComputeSpeculativeMergeActivity(ctx context.Context, req ComputeMergeTreeRequest) (*ComputeMergeTreeResponse, error) {
	return a.Core.ComputeMergeTree(ctx, req)
}

// TriggerGateBuildActivity triggers a speculative CI batch build via RunClient.
func (a *GateActivities) TriggerGateBuildActivity(ctx context.Context, req GateBuildRequest) (*GateBuildResponse, error) {
	return a.Run.TriggerGateBuild(ctx, req)
}

// CancelGateBuildActivity fast-cancels a speculative CI batch build bounded by FastCancelTimeout.
func (a *GateActivities) CancelGateBuildActivity(ctx context.Context, req CancelGateBuildRequest) error {
	if strings.TrimSpace(req.BatchRunID) == "" {
		return nil
	}
	cancelCtx, cancel := context.WithTimeout(ctx, FastCancelTimeout)
	defer cancel()
	return a.Run.CancelGateBuild(cancelCtx, req)
}

// DecideAndLandActivity executes the single merge executor activity shared by direct merges and queue lands (ADR-0007 §0.2).
func (a *GateActivities) DecideAndLandActivity(ctx context.Context, in DecideAndLandInput) (*DecideAndLandResult, error) {
	if a.Service == nil {
		return nil, fmt.Errorf("%w: gate service is not wired on GateActivities", ErrGateUnavailable)
	}
	return a.Service.DecideAndLand(ctx, in)
}

// ExecuteAtomicMergeActivity lands a verified speculative commit onto target_branch via CoreClient.AtomicRefCAS.
func (a *GateActivities) ExecuteAtomicMergeActivity(ctx context.Context, in MergeExecutionInput) (*AtomicRefCASResponse, error) {
	updates := []RefTransition{
		{
			RefName: "refs/heads/" + NormalizeBranchName(in.TargetBranch),
			OldOID:  in.BaseCommitOID,
			NewOID:  in.TargetOID,
		},
	}
	if len(updates) > MaxAtomicRefUpdates {
		return nil, ErrAtomicLimitExceed
	}
	return a.Core.AtomicRefCAS(ctx, AtomicRefCASRequest{
		TenantID:       in.TenantID,
		RepoID:         in.RepoID,
		ExpectedEpoch:  in.ExpectedEpoch,
		IdempotencyKey: in.IdempotencyKey,
		Updates:        updates,
		MergeToken:     in.MergeToken,
	})
}

// MergeQueueWorkflow is the durable per-(tenant, repo, branch) Temporal merge queue workflow
// (`gate-mq:<tenant>:<repo>:<branch>`). It listens on ENQUEUE, EVICT, VERDICT, REF_DRIFT,
// and QUEUE_RESUMED signal channels, runs speculative batch builds via RunClient activities,
// fast-cancels on drift/eviction, and executes atomic branch landing via CoreClient.AtomicRefCAS.
func MergeQueueWorkflow(ctx workflow.Context, input MergeQueueWorkflowInput) (MergeQueueWorkflowState, error) {
	state := initWorkflowState(input)

	if err := workflow.SetQueryHandler(ctx, QueryQueueState, func() (MergeQueueWorkflowState, error) {
		return state, nil
	}); err != nil {
		return state, err
	}

	enqueueCh := workflow.GetSignalChannel(ctx, string(SignalEnqueue))
	evictCh := workflow.GetSignalChannel(ctx, string(SignalEvict))
	verdictCh := workflow.GetSignalChannel(ctx, string(SignalVerdict))
	driftCh := workflow.GetSignalChannel(ctx, string(SignalRefDrift))
	resumedCh := workflow.GetSignalChannel(ctx, string(SignalQueueResumed))

	handleSignal := func(sig QueueSignal) {
		state.SignalsHandled++
		switch sig.Type {
		case SignalEnqueue:
			handleEnqueueSignal(ctx, &state, sig)
		case SignalEvict:
			handleEvictSignal(ctx, &state, sig)
		case SignalVerdict:
			handleVerdictSignal(ctx, &state, sig)
		case SignalRefDrift:
			handleRefDriftSignal(ctx, &state, sig)
		case SignalQueueResumed:
			handleQueueResumedSignal(ctx, &state, sig)
		}
	}

	drainAll := func() {
		drainChannel(enqueueCh, SignalEnqueue, handleSignal)
		drainChannel(evictCh, SignalEvict, handleSignal)
		drainChannel(verdictCh, SignalVerdict, handleSignal)
		drainChannel(driftCh, SignalRefDrift, handleSignal)
		drainChannel(resumedCh, SignalQueueResumed, handleSignal)
	}

	for {
		if ctx.Err() != nil {
			return state, nil
		}

		if shouldContinueAsNew(ctx, &state) {
			drainAll()
			carry := state
			nextInput := input
			nextInput.CarryState = &carry
			return state, workflow.NewContinueAsNewError(ctx, MergeQueueWorkflow, nextInput)
		}

		selector := workflow.NewSelector(ctx)
		selector.AddReceive(enqueueCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig QueueSignal
			c.Receive(ctx, &sig)
			if sig.Type == "" {
				sig.Type = SignalEnqueue
			}
			handleSignal(sig)
		})
		selector.AddReceive(evictCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig QueueSignal
			c.Receive(ctx, &sig)
			if sig.Type == "" {
				sig.Type = SignalEvict
			}
			handleSignal(sig)
		})
		selector.AddReceive(verdictCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig QueueSignal
			c.Receive(ctx, &sig)
			if sig.Type == "" {
				sig.Type = SignalVerdict
			}
			handleSignal(sig)
		})
		selector.AddReceive(driftCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig QueueSignal
			c.Receive(ctx, &sig)
			if sig.Type == "" {
				sig.Type = SignalRefDrift
			}
			handleSignal(sig)
		})
		selector.AddReceive(resumedCh, func(c workflow.ReceiveChannel, _ bool) {
			var sig QueueSignal
			c.Receive(ctx, &sig)
			if sig.Type == "" {
				sig.Type = SignalQueueResumed
			}
			handleSignal(sig)
		})

		idleFired := false
		var timerCancel workflow.CancelFunc
		if input.IdleTimeout > 0 && len(state.ActiveOrder) == 0 {
			timerCtx, cancel := workflow.WithCancel(ctx)
			timerCancel = cancel
			selector.AddFuture(workflow.NewTimer(timerCtx, input.IdleTimeout), func(f workflow.Future) {
				if f.Get(timerCtx, nil) == nil {
					idleFired = true
				}
			})
		}

		selector.AddReceive(ctx.Done(), func(_ workflow.ReceiveChannel, _ bool) {})
		selector.Select(ctx)

		if timerCancel != nil {
			timerCancel()
		}
		if idleFired {
			drainAll()
			if len(state.ActiveOrder) == 0 {
				return state, nil
			}
		}
	}
}

func initWorkflowState(input MergeQueueWorkflowInput) MergeQueueWorkflowState {
	if input.CarryState != nil {
		st := *input.CarryState
		if st.Entries == nil {
			st.Entries = make(map[string]*MergeQueueWorkflowEntry)
		}
		st.SignalsHandled = 0
		return st
	}
	branch := NormalizeBranchName(input.TargetBranch)
	key := QueueWorkflowKey{
		TenantID:     input.TenantID,
		RepoID:       input.RepoID,
		TargetBranch: branch,
	}
	return MergeQueueWorkflowState{
		WorkflowID:   key.WorkflowID(),
		TenantID:     input.TenantID,
		RepoID:       input.RepoID,
		TargetBranch: branch,
		Entries:      make(map[string]*MergeQueueWorkflowEntry),
	}
}

func shouldContinueAsNew(ctx workflow.Context, state *MergeQueueWorkflowState) bool {
	if state.SignalsHandled >= maxSignalsBeforeContinueAsNew {
		return true
	}
	return workflow.GetInfo(ctx).GetContinueAsNewSuggested()
}

func drainChannel(ch workflow.ReceiveChannel, defaultType QueueSignalType, handle func(QueueSignal)) {
	for {
		var sig QueueSignal
		if !ch.ReceiveAsync(&sig) {
			return
		}
		if sig.Type == "" {
			sig.Type = defaultType
		}
		handle(sig)
	}
}

func standardActivityCtx(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    200 * time.Millisecond,
			BackoffCoefficient: 2.0,
			MaximumInterval:    5 * time.Second,
			MaximumAttempts:    3,
		},
	})
}

func fastCancelActivityCtx(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 1,
		},
	})
}

func handleEnqueueSignal(ctx workflow.Context, state *MergeQueueWorkflowState, sig QueueSignal) {
	if sig.QueueEntryID == "" {
		return
	}
	entry, exists := state.Entries[sig.QueueEntryID]
	if !exists {
		entry = &MergeQueueWorkflowEntry{
			QueueEntryID: sig.QueueEntryID,
			State:        EntryStateQueued,
			PassedChecks: make(map[string]bool),
		}
		state.Entries[sig.QueueEntryID] = entry
		state.ActiveOrder = append(state.ActiveOrder, sig.QueueEntryID)
	}
	if sig.MergeInput != nil {
		entry.MergeInput = sig.MergeInput
	}
	if sig.BatchPlan != nil && !state.Paused {
		runSpeculativeBatch(ctx, state, entry, sig.BatchPlan)
	}
}

func runSpeculativeBatch(ctx workflow.Context, state *MergeQueueWorkflowState, entry *MergeQueueWorkflowEntry, plan *SpeculativeBatchPlan) {
	if plan == nil || plan.Entry == nil {
		return
	}
	actCtx := standardActivityCtx(ctx)
	var acts *GateActivities

	var mergeResp ComputeMergeTreeResponse
	err := workflow.ExecuteActivity(actCtx, acts.ComputeSpeculativeMergeActivity, ComputeMergeTreeRequest{
		TenantID:  plan.Entry.TenantID,
		RepoID:    plan.Entry.RepoID,
		BaseOID:   plan.BaseCommitOID,
		HeadOIDs:  plan.HeadOIDs,
		Strategy:  "merge",
		TargetRef: plan.SpeculativeRef,
	}).Get(ctx, &mergeResp)
	if err != nil {
		return
	}
	if mergeResp.Conflict {
		evictEntryInWorkflow(ctx, state, entry.QueueEntryID, string(EvictionMergeConflict), nil)
		return
	}

	entry.BaseCommitOID = plan.BaseCommitOID
	entry.SpeculativeCommitOID = mergeResp.MergeCommitOID
	entry.SpeculativeTreeOID = mergeResp.MergeTreeOID
	if plan.Policy != nil {
		entry.RequiredChecks = append([]RequiredCheck(nil), plan.Policy.RequiredChecks...)
	}
	if entry.PassedChecks == nil {
		entry.PassedChecks = make(map[string]bool)
	}
	for _, reused := range plan.ReusedChecks {
		entry.PassedChecks[reused] = true
	}

	if len(plan.ChecksToRun) > 0 {
		idempKey := fmt.Sprintf("%s:%s:%s:%s", plan.Entry.TenantID, plan.Entry.RepoID, plan.Entry.ID, mergeResp.MergeCommitOID)
		var policyVersion string
		var allowReuse bool
		var timeoutSec int
		if plan.Policy != nil {
			policyVersion = plan.Policy.PolicyVersion
			allowReuse = plan.Policy.AllowTreeOIDReuse
			timeoutSec = plan.Policy.TimeoutSeconds
		}

		var runResp GateBuildResponse
		err = workflow.ExecuteActivity(actCtx, acts.TriggerGateBuildActivity, GateBuildRequest{
			IdempotencyKey:    idempKey,
			TenantID:          plan.Entry.TenantID,
			RepoID:            plan.Entry.RepoID,
			QueueEntryID:      plan.Entry.ID,
			TargetRef:         "refs/heads/" + NormalizeBranchName(plan.Entry.TargetBranch),
			SpeculativeRef:    plan.SpeculativeRef,
			CommitOID:         mergeResp.MergeCommitOID,
			TreeOID:           mergeResp.MergeTreeOID,
			PolicyVersion:     policyVersion,
			RequiredChecks:    plan.ChecksToRun,
			Priority:          plan.Entry.Priority,
			AllowTreeOIDReuse: allowReuse,
			TimeoutSeconds:    timeoutSec,
		}).Get(ctx, &runResp)
		if err != nil {
			return
		}
		entry.BatchRunID = runResp.BatchRunID
		for _, reused := range runResp.ReusedChecks {
			entry.PassedChecks[reused] = true
		}
		entry.State = EntryStateTesting
		return
	}

	entry.State = EntryStateTesting
	tryAdvanceReadyHead(ctx, state, nil)
}

func handleVerdictSignal(ctx workflow.Context, state *MergeQueueWorkflowState, sig QueueSignal) {
	entry, ok := state.Entries[sig.QueueEntryID]
	if !ok || (entry.State != EntryStateTesting && entry.State != EntryStateQueued) {
		return
	}
	if sig.Verdict == nil {
		return
	}

	if sig.Verdict.Conclusion == VerdictInfraError && sig.Verdict.Source == RunSourceID {
		if entry.BatchRunID != "" {
			cancelBuildInWorkflow(ctx, CancelGateBuildRequest{
				TenantID:     state.TenantID,
				RepoID:       state.RepoID,
				BatchRunID:   entry.BatchRunID,
				QueueEntryID: entry.QueueEntryID,
				Reason:       "INFRA_ERROR_REQUEUE",
			})
			entry.BatchRunID = ""
		}
		entry.State = EntryStateQueued
		if sig.Reason != "" {
			state.Paused = true
			state.PauseReason = sig.Reason
		}
		return
	}

	if sig.Verdict.Conclusion != VerdictPassed {
		reason := string(EvictionRequiredCheckFailed)
		if sig.Verdict.Conclusion == VerdictTimedOut {
			reason = string(EvictionQueueTimeout)
		}
		evictEntryInWorkflow(ctx, state, entry.QueueEntryID, reason, sig.CancelReq)
		return
	}

	if entry.PassedChecks == nil {
		entry.PassedChecks = make(map[string]bool)
	}
	entry.PassedChecks[sig.Verdict.CheckName] = true
	if sig.MergeInput != nil {
		entry.MergeInput = sig.MergeInput
	}
	tryAdvanceReadyHead(ctx, state, sig.MergeInput)
}

func handleEvictSignal(ctx workflow.Context, state *MergeQueueWorkflowState, sig QueueSignal) {
	reason := sig.Reason
	if reason == "" {
		reason = string(EvictionUserDequeued)
	}
	evictEntryInWorkflow(ctx, state, sig.QueueEntryID, reason, sig.CancelReq)
}

func handleRefDriftSignal(ctx workflow.Context, state *MergeQueueWorkflowState, sig QueueSignal) {
	reason := sig.Reason
	if reason == "" {
		reason = "REF_DRIFT"
	}
	if sig.NewBaseOID != "" {
		state.BaseCommitOID = sig.NewBaseOID
	}

	// Per-entry drift eviction when QueueEntryID is specified.
	if sig.QueueEntryID != "" {
		evictEntryInWorkflow(ctx, state, sig.QueueEntryID, reason, sig.CancelReq)
		return
	}

	// Branch-wide ref drift: fast-cancel all active speculative builds and reset entries to QUEUED.
	for _, entryID := range state.ActiveOrder {
		entry := state.Entries[entryID]
		if entry == nil {
			continue
		}
		if entry.BatchRunID != "" {
			cancelBuildInWorkflow(ctx, CancelGateBuildRequest{
				TenantID:             state.TenantID,
				RepoID:               state.RepoID,
				BatchRunID:           entry.BatchRunID,
				QueueEntryID:         entry.QueueEntryID,
				Reason:               reason,
				SupersededByCommitID: sig.NewBaseOID,
			})
			entry.BatchRunID = ""
		}
		entry.PassedChecks = make(map[string]bool)
		entry.State = EntryStateQueued
	}
}

func handleQueueResumedSignal(ctx workflow.Context, state *MergeQueueWorkflowState, sig QueueSignal) {
	state.Paused = false
	state.PauseReason = ""
	if sig.QueueEntryID != "" && sig.BatchPlan != nil {
		if entry, ok := state.Entries[sig.QueueEntryID]; ok {
			runSpeculativeBatch(ctx, state, entry, sig.BatchPlan)
		}
	}
}

func evictEntryInWorkflow(ctx workflow.Context, state *MergeQueueWorkflowState, entryID, reason string, explicitCancel *CancelGateBuildRequest) {
	if entryID == "" {
		return
	}
	idx := indexOfActive(state.ActiveOrder, entryID)
	if idx >= 0 {
		for i := idx; i < len(state.ActiveOrder); i++ {
			e := state.Entries[state.ActiveOrder[i]]
			if e == nil {
				continue
			}
			if e.BatchRunID != "" {
				cReason := "QUEUE_RESET"
				if e.QueueEntryID == entryID {
					cReason = reason
				}
				cancelBuildInWorkflow(ctx, CancelGateBuildRequest{
					TenantID:     state.TenantID,
					RepoID:       state.RepoID,
					BatchRunID:   e.BatchRunID,
					QueueEntryID: e.QueueEntryID,
					Reason:       cReason,
				})
				e.BatchRunID = ""
			}
			if e.QueueEntryID != entryID {
				e.State = EntryStateQueued
				e.PassedChecks = make(map[string]bool)
			}
		}
		state.ActiveOrder = append(state.ActiveOrder[:idx], state.ActiveOrder[idx+1:]...)
	} else if explicitCancel != nil && explicitCancel.BatchRunID != "" {
		cancelBuildInWorkflow(ctx, *explicitCancel)
	}

	if entry, ok := state.Entries[entryID]; ok {
		entry.State = EntryStateEvicted
		entry.EvictionReason = reason
	}
	state.EvictedEntries = append(state.EvictedEntries, entryID)
}

func cancelBuildInWorkflow(ctx workflow.Context, req CancelGateBuildRequest) {
	if strings.TrimSpace(req.BatchRunID) == "" {
		return
	}
	var acts *GateActivities
	_ = workflow.ExecuteActivity(fastCancelActivityCtx(ctx), acts.CancelGateBuildActivity, req).Get(ctx, nil)
}

func tryAdvanceReadyHead(ctx workflow.Context, state *MergeQueueWorkflowState, overrideMerge *MergeExecutionInput) {
	actCtx := standardActivityCtx(ctx)
	var acts *GateActivities

	for len(state.ActiveOrder) > 0 {
		headID := state.ActiveOrder[0]
		head := state.Entries[headID]
		if head == nil || !entryChecksSatisfied(head) {
			return
		}
		if head.SpeculativeCommitOID == "" && head.MergeInput == nil && overrideMerge == nil {
			return
		}

		mergeIn := buildMergeInput(state, head, overrideMerge)
		overrideMerge = nil

		var casResp AtomicRefCASResponse
		if err := workflow.ExecuteActivity(actCtx, acts.ExecuteAtomicMergeActivity, mergeIn).Get(ctx, &casResp); err != nil {
			return
		}

		head.State = EntryStateMerged
		state.LastMergedOID = casResp.CommittedOID
		state.BaseCommitOID = casResp.CommittedOID
		state.ActiveOrder = state.ActiveOrder[1:]
		state.MergedEntries = append(state.MergedEntries, head.QueueEntryID)
	}
}

func buildMergeInput(state *MergeQueueWorkflowState, head *MergeQueueWorkflowEntry, override *MergeExecutionInput) MergeExecutionInput {
	if override != nil {
		return *override
	}
	if head.MergeInput != nil {
		return *head.MergeInput
	}
	return MergeExecutionInput{
		TenantID:       state.TenantID,
		RepoID:         state.RepoID,
		TargetBranch:   state.TargetBranch,
		BaseCommitOID:  head.BaseCommitOID,
		TargetOID:      head.SpeculativeCommitOID,
		IdempotencyKey: fmt.Sprintf("%s:%s:%s:merge", state.TenantID, state.RepoID, head.QueueEntryID),
	}
}

func entryChecksSatisfied(entry *MergeQueueWorkflowEntry) bool {
	for _, rc := range entry.RequiredChecks {
		if !entry.PassedChecks[rc.CheckName] {
			return false
		}
	}
	return true
}

func indexOfActive(order []string, id string) int {
	for i, cur := range order {
		if cur == id {
			return i
		}
	}
	return -1
}

// TemporalSDKOrchestrator implements QueueOrchestrator backed by a real go.temporal.io/sdk/client.Client.
// Enqueuing or signaling a PR starts/signals a durable `gate-mq:<tenant>:<repo>:<branch>` workflow
// visible in Temporal Web UI, while preserving synchronous Core/Run activity execution for the service layer.
type TemporalSDKOrchestrator struct {
	client    client.Client
	taskQueue string
	fallback  *TemporalQueueOrchestrator
}

// NewTemporalSDKOrchestrator constructs a QueueOrchestrator backed by Temporal client c.
func NewTemporalSDKOrchestrator(c client.Client, taskQueue string, core CoreClient, run RunClient) *TemporalSDKOrchestrator {
	if strings.TrimSpace(taskQueue) == "" {
		taskQueue = TaskQueueGate
	}
	return &TemporalSDKOrchestrator{
		client:    c,
		taskQueue: taskQueue,
		fallback:  NewTemporalQueueOrchestrator(core, run),
	}
}

// SignalQueue atomically starts (if needed) and signals the durable merge queue workflow in Temporal.
func (o *TemporalSDKOrchestrator) SignalQueue(ctx context.Context, key QueueWorkflowKey, sig QueueSignal) (string, error) {
	wfID := key.WorkflowID()
	signalName := string(sig.Type)
	if signalName == "" {
		return "", fmt.Errorf("%w: queue signal type is required", ErrInvalidArgument)
	}
	we, err := o.client.SignalWithStartWorkflow(
		ctx,
		wfID,
		signalName,
		sig,
		client.StartWorkflowOptions{
			ID:        wfID,
			TaskQueue: o.taskQueue,
		},
		MergeQueueWorkflow,
		MergeQueueWorkflowInput{
			TenantID:     key.TenantID,
			RepoID:       key.RepoID,
			TargetBranch: NormalizeBranchName(key.TargetBranch),
		},
	)
	if err != nil {
		return "", fmt.Errorf("signal-with-start temporal merge queue %s: %w", wfID, err)
	}
	if we != nil && we.GetID() != "" {
		return we.GetID(), nil
	}
	return wfID, nil
}

// ExecuteSpeculativeBatch runs ComputeMergeTree and triggers stravin-run for a speculative batch.
func (o *TemporalSDKOrchestrator) ExecuteSpeculativeBatch(ctx context.Context, plan SpeculativeBatchPlan) (*SpeculativeBatchResult, error) {
	return o.fallback.ExecuteSpeculativeBatch(ctx, plan)
}

// CancelSpeculativeBatch invokes stravin-run's fast-cancel endpoint bounded by FastCancelTimeout (<200ms).
func (o *TemporalSDKOrchestrator) CancelSpeculativeBatch(ctx context.Context, req CancelGateBuildRequest) error {
	return o.fallback.CancelSpeculativeBatch(ctx, req)
}

// ExecuteAtomicMerge lands the verified commit onto target_branch via Core AtomicRefCAS.
func (o *TemporalSDKOrchestrator) ExecuteAtomicMerge(ctx context.Context, in MergeExecutionInput) (*AtomicRefCASResponse, error) {
	return o.fallback.ExecuteAtomicMerge(ctx, in)
}
