package gate

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/mocks"
	"go.temporal.io/sdk/testsuite"
)

type recordingCoreClient struct {
	mu           sync.Mutex
	inner        *LocalCoreClient
	computeReqs  []ComputeMergeTreeRequest
	casReqs      []AtomicRefCASRequest
	conflictNext bool
	casErrNext   error
}

func newRecordingCoreClient() *recordingCoreClient {
	return &recordingCoreClient{inner: NewLocalCoreClient()}
}

func (c *recordingCoreClient) GetBranchHead(ctx context.Context, tenantID, repoID, targetBranch string) (string, uint64, error) {
	return c.inner.GetBranchHead(ctx, tenantID, repoID, targetBranch)
}

func (c *recordingCoreClient) ComputeMergeTree(ctx context.Context, req ComputeMergeTreeRequest) (*ComputeMergeTreeResponse, error) {
	c.mu.Lock()
	c.computeReqs = append(c.computeReqs, req)
	conflict := c.conflictNext
	c.conflictNext = false
	c.mu.Unlock()
	if conflict {
		return &ComputeMergeTreeResponse{
			Conflict:      true,
			ConflictPaths: []string{"README.md"},
		}, nil
	}
	return c.inner.ComputeMergeTree(ctx, req)
}

func (c *recordingCoreClient) AtomicRefCAS(ctx context.Context, req AtomicRefCASRequest) (*AtomicRefCASResponse, error) {
	c.mu.Lock()
	c.casReqs = append(c.casReqs, req)
	casErr := c.casErrNext
	c.casErrNext = nil
	c.mu.Unlock()
	if casErr != nil {
		return nil, casErr
	}
	return c.inner.AtomicRefCAS(ctx, req)
}

func sampleBatchPlan(entryID, baseOID, headOID string, checks []RequiredCheck) *SpeculativeBatchPlan {
	return &SpeculativeBatchPlan{
		WorkflowID: "gate-mq:acme:monorepo:main",
		Policy: &BranchPolicy{
			TenantID:          "acme",
			RepoID:            "monorepo",
			BranchPattern:     "main",
			PolicyVersion:     "pv_1",
			RequiredChecks:    checks,
			AllowTreeOIDReuse: true,
			TimeoutSeconds:    600,
		},
		Entry: &MergeQueueEntry{
			ID:            entryID,
			TenantID:      "acme",
			RepoID:        "monorepo",
			TargetBranch:  "main",
			PullRequestID: "pr_" + entryID,
			HeadCommitOID: headOID,
			Priority:      PriorityNormal,
		},
		BaseCommitOID:  baseOID,
		HeadOIDs:       []string{headOID},
		ChecksToRun:    checks,
		SpeculativeRef: "refs/stravin/gate/main/" + entryID,
	}
}

func TestMergeQueueWorkflow_EnqueueSpeculativeBatchVerdictAndAtomicMerge(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	core := newRecordingCoreClient()
	core.inner.SetBranchHead("acme", "monorepo", "main", "base_001")
	runSpy := newSpyRunClient()

	acts := NewGateActivities(core, runSpy)
	env.RegisterWorkflow(MergeQueueWorkflow)
	env.RegisterActivity(acts)

	checks := []RequiredCheck{{CheckName: "ci/unit", AppID: RunSourceID}}
	plan := sampleBatchPlan("qe_1", "base_001", "head_1", checks)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_1",
			BatchPlan:    plan,
		})
	}, 1*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalVerdict), QueueSignal{
			Type:         SignalVerdict,
			QueueEntryID: "qe_1",
			Verdict: &GateVerdict{
				TenantID:      "acme",
				RepoID:        "monorepo",
				QueueEntryID:  "qe_1",
				CheckName:     "ci/unit",
				AppID:         RunSourceID,
				Source:        RunSourceID,
				RunnerPool:    DefaultGatePool,
				PolicyVersion: "pv_1",
				Conclusion:    VerdictPassed,
			},
		})
	}, 2*time.Second)

	env.ExecuteWorkflow(MergeQueueWorkflow, MergeQueueWorkflowInput{
		TenantID:     "acme",
		RepoID:       "monorepo",
		TargetBranch: "main",
		IdleTimeout:  5 * time.Second,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete after idle timeout")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}

	var state MergeQueueWorkflowState
	if err := env.GetWorkflowResult(&state); err != nil {
		t.Fatalf("get workflow result: %v", err)
	}
	if len(state.MergedEntries) != 1 || state.MergedEntries[0] != "qe_1" {
		t.Fatalf("expected qe_1 merged, got %+v", state.MergedEntries)
	}
	if state.LastMergedOID == "" {
		t.Fatal("expected LastMergedOID to be set after AtomicRefCAS")
	}
	if len(state.ActiveOrder) != 0 {
		t.Fatalf("expected empty active order after merge, got %+v", state.ActiveOrder)
	}

	core.mu.Lock()
	computeCount := len(core.computeReqs)
	casCount := len(core.casReqs)
	core.mu.Unlock()
	if computeCount != 1 {
		t.Fatalf("expected 1 ComputeMergeTree call, got %d", computeCount)
	}
	if casCount != 1 {
		t.Fatalf("expected 1 AtomicRefCAS call, got %d", casCount)
	}

	runSpy.mu.Lock()
	buildCount := len(runSpy.builds)
	runSpy.mu.Unlock()
	if buildCount != 1 {
		t.Fatalf("expected 1 TriggerGateBuild call, got %d", buildCount)
	}
}

func TestMergeQueueWorkflow_EvictCancelsTargetAndDownstreamBuilds(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	core := newRecordingCoreClient()
	core.inner.SetBranchHead("acme", "monorepo", "main", "base_001")
	runSpy := newSpyRunClient()

	acts := NewGateActivities(core, runSpy)
	env.RegisterWorkflow(MergeQueueWorkflow)
	env.RegisterActivity(acts)

	checks := []RequiredCheck{{CheckName: "ci/unit", AppID: RunSourceID}}
	plan1 := sampleBatchPlan("qe_1", "base_001", "head_1", checks)
	plan2 := sampleBatchPlan("qe_2", "base_001", "head_2", checks)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_1",
			BatchPlan:    plan1,
		})
	}, 1*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_2",
			BatchPlan:    plan2,
		})
	}, 2*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEvict), QueueSignal{
			Type:         SignalEvict,
			QueueEntryID: "qe_1",
			Reason:       string(EvictionUserDequeued),
		})
	}, 3*time.Second)

	env.RegisterDelayedCallback(func() {
		val, err := env.QueryWorkflow(QueryQueueState)
		if err != nil {
			t.Errorf("query queue_state failed: %v", err)
			return
		}
		var st MergeQueueWorkflowState
		if err := val.Get(&st); err != nil {
			t.Errorf("decode queue_state failed: %v", err)
			return
		}
		if len(st.EvictedEntries) != 1 || st.EvictedEntries[0] != "qe_1" {
			t.Errorf("expected qe_1 evicted, got %+v", st.EvictedEntries)
		}
		if len(st.ActiveOrder) != 1 || st.ActiveOrder[0] != "qe_2" {
			t.Errorf("expected only qe_2 active, got %+v", st.ActiveOrder)
		}
		if st.Entries["qe_2"].State != EntryStateQueued || st.Entries["qe_2"].BatchRunID != "" {
			t.Errorf("expected qe_2 reset to QUEUED with empty BatchRunID, got %+v", st.Entries["qe_2"])
		}
	}, 4*time.Second)

	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 5*time.Second)

	env.ExecuteWorkflow(MergeQueueWorkflow, MergeQueueWorkflowInput{
		TenantID:     "acme",
		RepoID:       "monorepo",
		TargetBranch: "main",
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete on cancel")
	}

	cancels := runSpy.cancelledBatchRunIDs()
	if len(cancels) != 2 {
		t.Fatalf("expected 2 fast-cancel calls (qe_1 + downstream qe_2), got %d (%+v)", len(cancels), cancels)
	}
}

func TestMergeQueueWorkflow_RefDriftCancelsAllBuildsAndSupportsDriftEviction(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	core := newRecordingCoreClient()
	core.inner.SetBranchHead("acme", "monorepo", "main", "base_001")
	runSpy := newSpyRunClient()

	acts := NewGateActivities(core, runSpy)
	env.RegisterWorkflow(MergeQueueWorkflow)
	env.RegisterActivity(acts)

	checks := []RequiredCheck{{CheckName: "ci/unit", AppID: RunSourceID}}
	plan1 := sampleBatchPlan("qe_1", "base_001", "head_1", checks)
	plan2 := sampleBatchPlan("qe_2", "base_001", "head_2", checks)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_1",
			BatchPlan:    plan1,
		})
	}, 1*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_2",
			BatchPlan:    plan2,
		})
	}, 2*time.Second)

	// Target branch drift cancels both active builds and resets entries to QUEUED on base_002.
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalRefDrift), QueueSignal{
			Type:       SignalRefDrift,
			NewBaseOID: "base_002",
			Reason:     "REF_DRIFT",
		})
	}, 3*time.Second)

	// Per-entry drift eviction removes qe_1.
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalRefDrift), QueueSignal{
			Type:         SignalRefDrift,
			QueueEntryID: "qe_1",
			Reason:       string(EvictionHeadOIDChanged),
		})
	}, 4*time.Second)

	env.RegisterDelayedCallback(func() {
		val, err := env.QueryWorkflow(QueryQueueState)
		if err != nil {
			t.Errorf("query queue_state failed: %v", err)
			return
		}
		var st MergeQueueWorkflowState
		if err := val.Get(&st); err != nil {
			t.Errorf("decode queue_state failed: %v", err)
			return
		}
		if st.BaseCommitOID != "base_002" {
			t.Errorf("expected BaseCommitOID base_002, got %q", st.BaseCommitOID)
		}
		if len(st.EvictedEntries) != 1 || st.EvictedEntries[0] != "qe_1" {
			t.Errorf("expected qe_1 drift-evicted, got %+v", st.EvictedEntries)
		}
		if len(st.ActiveOrder) != 1 || st.ActiveOrder[0] != "qe_2" {
			t.Errorf("expected qe_2 remaining active, got %+v", st.ActiveOrder)
		}
	}, 5*time.Second)

	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 6*time.Second)

	env.ExecuteWorkflow(MergeQueueWorkflow, MergeQueueWorkflowInput{
		TenantID:     "acme",
		RepoID:       "monorepo",
		TargetBranch: "main",
	})

	cancels := runSpy.cancelledBatchRunIDs()
	if len(cancels) != 2 {
		t.Fatalf("expected 2 fast-cancel calls on REF_DRIFT, got %d", len(cancels))
	}
}

func TestMergeQueueWorkflow_FailedVerdictEvictsAndInfraPauseResumes(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	core := newRecordingCoreClient()
	core.inner.SetBranchHead("acme", "monorepo", "main", "base_001")
	runSpy := newSpyRunClient()

	acts := NewGateActivities(core, runSpy)
	env.RegisterWorkflow(MergeQueueWorkflow)
	env.RegisterActivity(acts)

	checks := []RequiredCheck{{CheckName: "ci/unit", AppID: RunSourceID}}
	plan1 := sampleBatchPlan("qe_1", "base_001", "head_1", checks)
	plan2 := sampleBatchPlan("qe_2", "base_001", "head_2", checks)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_1",
			BatchPlan:    plan1,
		})
	}, 1*time.Second)

	// Failed verdict evicts qe_1 and fast-cancels its build.
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalVerdict), QueueSignal{
			Type:         SignalVerdict,
			QueueEntryID: "qe_1",
			Verdict: &GateVerdict{
				QueueEntryID: "qe_1",
				CheckName:    "ci/unit",
				AppID:        RunSourceID,
				Source:       RunSourceID,
				Conclusion:   VerdictFailed,
			},
		})
	}, 2*time.Second)

	// Enqueue qe_2, hit INFRA_ERROR pause, then QUEUE_RESUMED unpauses and rebuilds.
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_2",
			BatchPlan:    plan2,
		})
	}, 3*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalVerdict), QueueSignal{
			Type:         SignalVerdict,
			QueueEntryID: "qe_2",
			Reason:       "infra_error retry budget exhausted",
			Verdict: &GateVerdict{
				QueueEntryID: "qe_2",
				CheckName:    "ci/unit",
				AppID:        RunSourceID,
				Source:       RunSourceID,
				Conclusion:   VerdictInfraError,
			},
		})
	}, 4*time.Second)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalQueueResumed), QueueSignal{
			Type:         SignalQueueResumed,
			QueueEntryID: "qe_2",
			BatchPlan:    plan2,
		})
	}, 5*time.Second)

	env.RegisterDelayedCallback(func() {
		val, err := env.QueryWorkflow(QueryQueueState)
		if err != nil {
			t.Errorf("query queue_state failed: %v", err)
			return
		}
		var st MergeQueueWorkflowState
		if err := val.Get(&st); err != nil {
			t.Errorf("decode queue_state failed: %v", err)
			return
		}
		if st.Paused {
			t.Errorf("expected queue unpaused after QUEUE_RESUMED")
		}
		if len(st.EvictedEntries) != 1 || st.EvictedEntries[0] != "qe_1" {
			t.Errorf("expected qe_1 evicted on failed verdict, got %+v", st.EvictedEntries)
		}
		if st.Entries["qe_2"].State != EntryStateTesting || st.Entries["qe_2"].BatchRunID == "" {
			t.Errorf("expected qe_2 rebuilt after QUEUE_RESUMED, got %+v", st.Entries["qe_2"])
		}
	}, 6*time.Second)

	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 7*time.Second)

	env.ExecuteWorkflow(MergeQueueWorkflow, MergeQueueWorkflowInput{
		TenantID:     "acme",
		RepoID:       "monorepo",
		TargetBranch: "main",
	})

	runSpy.mu.Lock()
	buildCount := len(runSpy.builds)
	runSpy.mu.Unlock()
	if buildCount != 3 {
		t.Fatalf("expected 3 builds (qe_1, qe_2, qe_2 after resume), got %d", buildCount)
	}
}

func TestMergeQueueWorkflow_SpeculativeMergeConflictEvictsWithoutTriggeringRun(t *testing.T) {
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	core := newRecordingCoreClient()
	core.conflictNext = true
	runSpy := newSpyRunClient()

	acts := NewGateActivities(core, runSpy)
	env.RegisterWorkflow(MergeQueueWorkflow)
	env.RegisterActivity(acts)

	checks := []RequiredCheck{{CheckName: "ci/unit", AppID: RunSourceID}}
	plan := sampleBatchPlan("qe_conflict", "base_001", "head_bad", checks)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(string(SignalEnqueue), QueueSignal{
			Type:         SignalEnqueue,
			QueueEntryID: "qe_conflict",
			BatchPlan:    plan,
		})
	}, 1*time.Second)

	env.ExecuteWorkflow(MergeQueueWorkflow, MergeQueueWorkflowInput{
		TenantID:     "acme",
		RepoID:       "monorepo",
		TargetBranch: "main",
		IdleTimeout:  3 * time.Second,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow completion")
	}
	var state MergeQueueWorkflowState
	if err := env.GetWorkflowResult(&state); err != nil {
		t.Fatalf("get workflow result: %v", err)
	}
	if len(state.EvictedEntries) != 1 || state.EvictedEntries[0] != "qe_conflict" {
		t.Fatalf("expected qe_conflict evicted, got %+v", state.EvictedEntries)
	}
	if state.Entries["qe_conflict"].EvictionReason != string(EvictionMergeConflict) {
		t.Fatalf("expected MERGE_CONFLICT reason, got %q", state.Entries["qe_conflict"].EvictionReason)
	}

	runSpy.mu.Lock()
	buildCount := len(runSpy.builds)
	runSpy.mu.Unlock()
	if buildCount != 0 {
		t.Fatalf("expected 0 Run builds on conflict, got %d", buildCount)
	}
}

func TestTemporalSDKOrchestrator_SignalWithStartWorkflow(t *testing.T) {
	mockClient := &mocks.Client{}
	mockRun := &mocks.WorkflowRun{}
	mockRun.On("GetID").Return("gate-mq:acme:monorepo:main")

	key := QueueWorkflowKey{TenantID: "acme", RepoID: "monorepo", TargetBranch: "refs/heads/main"}
	sig := QueueSignal{Type: SignalEnqueue, QueueEntryID: "qe_42"}

	mockClient.On(
		"SignalWithStartWorkflow",
		mock.Anything,
		"gate-mq:acme:monorepo:main",
		string(SignalEnqueue),
		sig,
		mock.MatchedBy(func(opts client.StartWorkflowOptions) bool {
			return opts.ID == "gate-mq:acme:monorepo:main" && opts.TaskQueue == TaskQueueGate
		}),
		mock.Anything,
		MergeQueueWorkflowInput{
			TenantID:     "acme",
			RepoID:       "monorepo",
			TargetBranch: "main",
		},
	).Return(mockRun, nil).Once()

	orch := NewTemporalSDKOrchestrator(mockClient, "", nil, nil)
	wfID, err := orch.SignalQueue(context.Background(), key, sig)
	if err != nil {
		t.Fatalf("SignalQueue failed: %v", err)
	}
	if wfID != "gate-mq:acme:monorepo:main" {
		t.Fatalf("expected workflow ID gate-mq:acme:monorepo:main, got %q", wfID)
	}
	mockClient.AssertExpectations(t)

	// Error propagation check.
	errClient := &mocks.Client{}
	errClient.On(
		"SignalWithStartWorkflow",
		mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
	).Return(nil, errors.New("temporal unavailable")).Once()

	errOrch := NewTemporalSDKOrchestrator(errClient, TaskQueueGate, nil, nil)
	if _, err := errOrch.SignalQueue(context.Background(), key, sig); err == nil {
		t.Fatal("expected error from SignalQueue when Temporal client fails")
	}
}
