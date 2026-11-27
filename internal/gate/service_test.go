package gate

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type spyRunClient struct {
	mu      sync.Mutex
	inner   *LocalRunClient
	builds  []GateBuildRequest
	cancels []CancelGateBuildRequest
	// cancelLatencies records how fast cancel was invoked and whether ctx had a <=200ms deadline.
	cancelDeadlines []time.Duration
}

func newSpyRunClient() *spyRunClient {
	return &spyRunClient{inner: NewLocalRunClient()}
}

func (s *spyRunClient) TriggerGateBuild(ctx context.Context, req GateBuildRequest) (*GateBuildResponse, error) {
	s.mu.Lock()
	s.builds = append(s.builds, req)
	s.mu.Unlock()
	return s.inner.TriggerGateBuild(ctx, req)
}

func (s *spyRunClient) CancelGateBuild(ctx context.Context, req CancelGateBuildRequest) error {
	var rem time.Duration
	if dl, ok := ctx.Deadline(); ok {
		rem = time.Until(dl)
	}
	s.mu.Lock()
	s.cancels = append(s.cancels, req)
	s.cancelDeadlines = append(s.cancelDeadlines, rem)
	s.mu.Unlock()
	return s.inner.CancelGateBuild(ctx, req)
}

func (s *spyRunClient) GetGateBuild(ctx context.Context, tenantID, batchRunID string) (*GateBuildStatus, error) {
	return s.inner.GetGateBuild(ctx, tenantID, batchRunID)
}

func (s *spyRunClient) cancelledBatchRunIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.cancels))
	for _, c := range s.cancels {
		out = append(out, c.BatchRunID)
	}
	return out
}

type spyReviewClient struct {
	mu        sync.Mutex
	retargets []RetargetPRBaseRequest
}

func (s *spyReviewClient) RetargetPRBase(_ context.Context, req RetargetPRBaseRequest) error {
	s.mu.Lock()
	s.retargets = append(s.retargets, req)
	s.mu.Unlock()
	return nil
}

type spyPublisher struct {
	mu       sync.Mutex
	subjects []string
	envs     []events.Envelope
}

func (s *spyPublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	s.mu.Lock()
	s.subjects = append(s.subjects, subject)
	s.envs = append(s.envs, env)
	s.mu.Unlock()
	return nil
}

func (s *spyPublisher) hasEventType(eventType string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.envs {
		if e.EventType == eventType {
			return true
		}
	}
	return false
}

func approvedEligibility(commitOID string) EligibilitySnapshot {
	return EligibilitySnapshot{
		Approvals:         []ApprovalRecord{{ActorID: "usr_reviewer", CommitOID: commitOID}},
		SignatureVerified: true,
		IsLinearHistory:   true,
	}
}

func TestSpeculativeBatching_FailFastCancelAndDownstreamRebuild(t *testing.T) {
	store := NewMemoryStore()
	core := NewLocalCoreClient()
	core.SetBranchHead("acme", "monorepo", "main", "base_000")
	runSpy := newSpyRunClient()
	pubSpy := &spyPublisher{}

	svc := NewService(store,
		WithCoreClient(core),
		WithRunClient(runSpy),
		WithEventPublisher(pubSpy),
	)
	ctx := tenant.WithTenant(context.Background(), "acme")

	policy, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "go-test", AppID: RunSourceID}},
		MaxBatchSize:      3,
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}

	e1, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_1",
		HeadCommitOID: "head_1",
		EnqueuedBy:    "usr_alice",
		Eligibility:   approvedEligibility("head_1"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR(pr_1) error: %v", err)
	}
	e2, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_2",
		HeadCommitOID: "head_2",
		EnqueuedBy:    "usr_bob",
		Eligibility:   approvedEligibility("head_2"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR(pr_2) error: %v", err)
	}

	// Verify speculative chain: e1 builds on base_000, e2 builds on e1's speculative commit.
	b1, _, err := svc.GetSpeculativeBatch(ctx, e1.SpeculativeBatchID)
	if err != nil {
		t.Fatalf("GetSpeculativeBatch(e1) error: %v", err)
	}
	b2Old, _, err := svc.GetSpeculativeBatch(ctx, e2.SpeculativeBatchID)
	if err != nil {
		t.Fatalf("GetSpeculativeBatch(e2) error: %v", err)
	}
	if b1.BaseCommitOID != "base_000" {
		t.Fatalf("b1 base=%s, want base_000", b1.BaseCommitOID)
	}
	if b2Old.BaseCommitOID != b1.SpeculativeCommitOID {
		t.Fatalf("b2 base=%s, want b1 speculative commit %s", b2Old.BaseCommitOID, b1.SpeculativeCommitOID)
	}

	// Trigger fail-fast eviction on e1 and measure latency (<200ms).
	start := time.Now()
	res, err := svc.RecordVerdict(ctx, RecordVerdictInput{
		RepoID:        "monorepo",
		QueueEntryID:  e1.ID,
		BatchRunID:    b1.BatchRunID,
		CommitOID:     b1.SpeculativeCommitOID,
		TreeOID:       b1.SpeculativeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "go-test",
		Conclusion:    VerdictFailed,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RecordVerdict(FAILED) error: %v", err)
	}
	if res.Action != "evicted" {
		t.Fatalf("expected action=evicted, got %s", res.Action)
	}
	if elapsed >= FastCancelTimeout {
		t.Fatalf("fail-fast cancel took %v, expected < %v", elapsed, FastCancelTimeout)
	}

	// Both b1 and downstream b2Old must have been cancelled with <=200ms deadline.
	cancelled := runSpy.cancelledBatchRunIDs()
	if len(cancelled) < 2 {
		t.Fatalf("expected at least 2 cancelled batch runs (b1 + b2Old), got %v", cancelled)
	}
	for _, dl := range runSpy.cancelDeadlines {
		if dl <= 0 || dl > FastCancelTimeout {
			t.Fatalf("expected cancel context deadline in (0, %v], got %v", FastCancelTimeout, dl)
		}
	}

	// e2 must now be rebuilt at position 1 directly on base_000.
	e2After, err := svc.GetQueueEntry(ctx, e2.ID)
	if err != nil {
		t.Fatalf("GetQueueEntry(e2) error: %v", err)
	}
	if e2After.Position != 1 {
		t.Fatalf("expected e2 promoted to position 1, got %d", e2After.Position)
	}
	b2New, _, err := svc.GetSpeculativeBatch(ctx, e2After.SpeculativeBatchID)
	if err != nil {
		t.Fatalf("GetSpeculativeBatch(e2After) error: %v", err)
	}
	if b2New.ID == b2Old.ID {
		t.Fatal("expected downstream e2 to get a rebuilt speculative batch")
	}
	if b2New.BaseCommitOID != "base_000" {
		t.Fatalf("expected rebuilt e2 base=base_000, got %s", b2New.BaseCommitOID)
	}

	// Verify JetStream events emitted.
	for _, evType := range []string{EventEntryEnqueued, EventBatchUpdated, EventEntryEvicted} {
		if !pubSpy.hasEventType(evType) {
			t.Errorf("expected JetStream event %q to be published", evType)
		}
	}
}

func TestTreeOIDVerdictReuse_PartitionedAndTrustedPoolOnly(t *testing.T) {
	store := NewMemoryStore()
	core := NewLocalCoreClient()
	core.SetBranchHead("acme", "monorepo", "main", "base_tree_test")
	runSpy := newSpyRunClient()
	svc := NewService(store, WithCoreClient(core), WithRunClient(runSpy))
	ctx := tenant.WithTenant(context.Background(), "acme")

	policy, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "lint", AppID: RunSourceID}},
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}

	// Compute the exact speculative tree_oid that pr_reuse will produce on base_tree_test.
	preview, err := core.ComputeMergeTree(ctx, ComputeMergeTreeRequest{
		TenantID: "acme",
		RepoID:   "monorepo",
		BaseOID:  "base_tree_test",
		HeadOIDs: []string{"head_reuse"},
	})
	if err != nil {
		t.Fatalf("ComputeMergeTree error: %v", err)
	}

	// Seed an untrusted-pr passing verdict for the same tree_oid -> MUST NOT be reused.
	if err := store.UpsertGateVerdict(ctx, &GateVerdict{
		ID:            "gv_untrusted",
		TenantID:      "acme",
		RepoID:        "monorepo",
		QueueEntryID:  "qe_prior_untrusted",
		BatchRunID:    "br_prior_untrusted",
		CommitOID:     "other_commit",
		TreeOID:       preview.MergeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    UntrustedPRPool,
		CheckName:     "lint",
		Conclusion:    VerdictPassed,
		ReceivedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed untrusted verdict error: %v", err)
	}

	eUntrusted, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_reuse_1",
		HeadCommitOID: "head_reuse",
		EnqueuedBy:    "usr_alice",
		Eligibility:   approvedEligibility("head_reuse"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR(pr_reuse_1) error: %v", err)
	}
	if eUntrusted.State == EntryStateMerged {
		t.Fatal("untrusted-pr verdict must NEVER be inherited to auto-merge a PR")
	}
	if len(runSpy.builds) != 1 {
		t.Fatalf("expected stravin-run build triggered when only untrusted-pr cache exists, got %d", len(runSpy.builds))
	}

	// Evict pr_reuse_1 and now seed a trusted gate-pool passing verdict for the exact 7-tuple.
	if _, err := svc.EvictEntry(ctx, EvictEntryInput{QueueEntryID: eUntrusted.ID, Reason: EvictionUserDequeued}); err != nil {
		t.Fatalf("EvictEntry error: %v", err)
	}
	if err := store.UpsertGateVerdict(ctx, &GateVerdict{
		ID:            "gv_trusted",
		TenantID:      "acme",
		RepoID:        "monorepo",
		QueueEntryID:  "qe_prior_trusted",
		BatchRunID:    "br_prior_trusted",
		CommitOID:     "prior_commit",
		TreeOID:       preview.MergeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "lint",
		Conclusion:    VerdictPassed,
		ReceivedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed trusted verdict error: %v", err)
	}

	buildsBefore := len(runSpy.builds)
	eReused, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_reuse_2",
		HeadCommitOID: "head_reuse",
		EnqueuedBy:    "usr_alice",
		Eligibility:   approvedEligibility("head_reuse"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR(pr_reuse_2) error: %v", err)
	}
	if len(runSpy.builds) != buildsBefore {
		t.Fatalf("expected 0 new stravin-run builds when tree_oid verdict is reused, got %d", len(runSpy.builds)-buildsBefore)
	}
	if eReused.State != EntryStateMerged {
		t.Fatalf("expected entry auto-merged via trusted tree_oid verdict inheritance, got state=%s", eReused.State)
	}
	verdicts, _ := store.ListVerdictsForEntry(ctx, "acme", eReused.ID)
	if len(verdicts) != 1 || !verdicts[0].ReusedFromTreeOID {
		t.Fatalf("expected inherited verdict with ReusedFromTreeOID=true, got %+v", verdicts)
	}
}

func TestRunOnlyInfraError_RequeuePauseVsExternalRejection(t *testing.T) {
	store := NewMemoryStore()
	core := NewLocalCoreClient()
	core.SetBranchHead("acme", "monorepo", "main", "base_infra")
	svc := NewService(store, WithCoreClient(core))
	ctx := tenant.WithTenant(context.Background(), "acme")

	policy, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks: []RequiredCheck{
			{CheckName: "ci", AppID: RunSourceID},
			{CheckName: "ext-ci", AppID: "app_external"},
		},
		MaxInfraRetries: 1,
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}

	// 1. Run-originated INFRA_ERROR requeues non-blame up to MaxInfraRetries (1), then pauses queue.
	e1, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_run_infra",
		HeadCommitOID: "head_infra_1",
		EnqueuedBy:    "usr_alice",
		Eligibility:   approvedEligibility("head_infra_1"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR error: %v", err)
	}
	b1, _, _ := svc.GetSpeculativeBatch(ctx, e1.SpeculativeBatchID)

	res1, err := svc.RecordVerdict(ctx, RecordVerdictInput{
		RepoID:        "monorepo",
		QueueEntryID:  e1.ID,
		BatchRunID:    b1.BatchRunID,
		CommitOID:     b1.SpeculativeCommitOID,
		TreeOID:       b1.SpeculativeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "ci",
		Conclusion:    VerdictInfraError,
	})
	if err != nil || res1.Action != "requeued" {
		t.Fatalf("expected first Run INFRA_ERROR to requeue, got action=%v err=%v", res1, err)
	}

	e1After1, _ := svc.GetQueueEntry(ctx, e1.ID)
	if e1After1.InfraRetryCount != 1 || e1After1.State != EntryStateTesting {
		t.Fatalf("expected retry_count=1 and TESTING after requeue, got %+v", e1After1)
	}

	// Second Run INFRA_ERROR exceeds MaxInfraRetries=1 -> pauses queue without evicting PR.
	b1Retry, _, _ := svc.GetSpeculativeBatch(ctx, e1After1.SpeculativeBatchID)
	res2, err := svc.RecordVerdict(ctx, RecordVerdictInput{
		RepoID:        "monorepo",
		QueueEntryID:  e1.ID,
		BatchRunID:    b1Retry.BatchRunID,
		CommitOID:     b1Retry.SpeculativeCommitOID,
		TreeOID:       b1Retry.SpeculativeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "ci",
		Conclusion:    VerdictInfraError,
	})
	if err != nil || res2.Action != "queue_paused" {
		t.Fatalf("expected second Run INFRA_ERROR to pause queue, got %+v err=%v", res2, err)
	}
	qStatus, _ := svc.GetQueue(ctx, "monorepo", "main")
	if !qStatus.Paused {
		t.Fatal("expected queue to be paused")
	}

	// Resume queue and test external caller attempting INFRA_ERROR -> must NOT requeue or pause!
	if err := svc.ResumeQueue(ctx, "monorepo", "main"); err != nil {
		t.Fatalf("ResumeQueue error: %v", err)
	}
	e1Resumed, _ := svc.GetQueueEntry(ctx, e1.ID)
	bResumed, _, _ := svc.GetSpeculativeBatch(ctx, e1Resumed.SpeculativeBatchID)

	extRes, err := svc.RecordVerdict(ctx, RecordVerdictInput{
		RepoID:        "monorepo",
		QueueEntryID:  e1.ID,
		BatchRunID:    bResumed.BatchRunID,
		CommitOID:     bResumed.SpeculativeCommitOID,
		TreeOID:       bResumed.SpeculativeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         "app_external",
		Source:        "external-checks-api",
		RunnerPool:    DefaultGatePool,
		CheckName:     "ext-ci",
		Conclusion:    VerdictInfraError,
	})
	if err != nil {
		t.Fatalf("external RecordVerdict error: %v", err)
	}
	if extRes.Conclusion != VerdictExternalInfraError {
		t.Fatalf("expected external INFRA_ERROR mapped to EXTERNAL_INFRA_ERROR, got %s", extRes.Conclusion)
	}
	if extRes.Action != "evicted" {
		t.Fatalf("expected external INFRA_ERROR to evict (never auto-requeue), got action=%s", extRes.Action)
	}
}

func TestStackedMerge_FullStackAtomic(t *testing.T) {
	store := NewMemoryStore()
	core := NewLocalCoreClient()
	core.SetBranchHead("acme", "monorepo", "main", "base_stack_atomic")
	pubSpy := &spyPublisher{}
	svc := NewService(store, WithCoreClient(core), WithEventPublisher(pubSpy))
	ctx := tenant.WithTenant(context.Background(), "acme")

	policy, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "ci", AppID: RunSourceID}},
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}

	entry, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:         "monorepo",
		TargetBranch:   "main",
		StackID:        "stk_atomic_1",
		StackMergeMode: StackMergeModeFullStackAtomic,
		EnqueuedBy:     "usr_alice",
		StackItems: []StackItem{
			{
				PullRequestID: "pr_101",
				BaseRef:       "refs/heads/main",
				HeadRef:       "refs/heads/feat/auth",
				HeadCommitOID: "oid_101",
				Eligibility:   approvedEligibility("oid_101"),
			},
			{
				PullRequestID: "pr_102",
				BaseRef:       "refs/heads/feat/auth",
				HeadRef:       "refs/heads/feat/auth-ui",
				HeadCommitOID: "oid_102",
				Eligibility:   approvedEligibility("oid_102"),
			},
		},
	})
	if err != nil {
		t.Fatalf("EnqueuePR(FULL_STACK_ATOMIC) error: %v", err)
	}

	batch, _, err := svc.GetSpeculativeBatch(ctx, entry.SpeculativeBatchID)
	if err != nil {
		t.Fatalf("GetSpeculativeBatch error: %v", err)
	}

	res, err := svc.RecordVerdict(ctx, RecordVerdictInput{
		RepoID:        "monorepo",
		QueueEntryID:  entry.ID,
		BatchRunID:    batch.BatchRunID,
		CommitOID:     batch.SpeculativeCommitOID,
		TreeOID:       batch.SpeculativeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "ci",
		Conclusion:    VerdictPassed,
	})
	if err != nil {
		t.Fatalf("RecordVerdict error: %v", err)
	}
	if res.Action != "merged" {
		t.Fatalf("expected action=merged, got %s", res.Action)
	}
	if len(res.MergedPRIDs) != 2 || res.MergedPRIDs[0] != "pr_101" || res.MergedPRIDs[1] != "pr_102" {
		t.Fatalf("expected both stacked PRs merged atomically, got %v", res.MergedPRIDs)
	}
	if !pubSpy.hasEventType(EventEntryMerged) {
		t.Fatal("expected gate.entry.merged event published")
	}
}

func TestStackedMerge_BottomUpCascade(t *testing.T) {
	store := NewMemoryStore()
	core := NewLocalCoreClient()
	core.SetBranchHead("acme", "monorepo", "main", "base_cascade_0")
	reviewSpy := &spyReviewClient{}
	svc := NewService(store, WithCoreClient(core), WithReviewClient(reviewSpy))
	ctx := tenant.WithTenant(context.Background(), "acme")

	policy, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "ci", AppID: RunSourceID}},
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}

	entry, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:         "monorepo",
		TargetBranch:   "main",
		StackID:        "stk_cascade_1",
		StackMergeMode: StackMergeModeBottomUpCascade,
		EnqueuedBy:     "usr_alice",
		StackItems: []StackItem{
			{
				PullRequestID: "pr_201",
				BaseRef:       "refs/heads/main",
				HeadRef:       "refs/heads/feat/base",
				HeadCommitOID: "oid_201",
				Eligibility:   approvedEligibility("oid_201"),
			},
			{
				PullRequestID: "pr_202",
				BaseRef:       "refs/heads/feat/base",
				HeadRef:       "refs/heads/feat/child",
				HeadCommitOID: "oid_202",
				Eligibility:   approvedEligibility("oid_202"),
			},
		},
	})
	if err != nil {
		t.Fatalf("EnqueuePR(BOTTOM_UP_CASCADE) error: %v", err)
	}
	if entry.PullRequestID != "pr_201" {
		t.Fatalf("expected bottom PR pr_201 queued first, got %s", entry.PullRequestID)
	}

	b1, _, _ := svc.GetSpeculativeBatch(ctx, entry.SpeculativeBatchID)
	res, err := svc.RecordVerdict(ctx, RecordVerdictInput{
		RepoID:        "monorepo",
		QueueEntryID:  entry.ID,
		BatchRunID:    b1.BatchRunID,
		CommitOID:     b1.SpeculativeCommitOID,
		TreeOID:       b1.SpeculativeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "ci",
		Conclusion:    VerdictPassed,
	})
	if err != nil {
		t.Fatalf("RecordVerdict error: %v", err)
	}
	if res.Action != "merged" || !res.FastForward {
		t.Fatalf("expected fast-forward merge, got %+v", res)
	}
	if len(res.MergedPRIDs) != 1 || res.MergedPRIDs[0] != "pr_201" {
		t.Fatalf("expected only bottom PR pr_201 merged first, got %v", res.MergedPRIDs)
	}
	if res.RetargetedPRID != "pr_202" || res.NewBaseRef != "refs/heads/main" {
		t.Fatalf("expected pr_202 retargeted to refs/heads/main, got pr=%q base=%q", res.RetargetedPRID, res.NewBaseRef)
	}
	if len(reviewSpy.retargets) != 1 || reviewSpy.retargets[0].PullRequestID != "pr_202" {
		t.Fatalf("expected ReviewClient.RetargetPRBase called for pr_202, got %+v", reviewSpy.retargets)
	}

	// Verify pr_202 was automatically cascaded into the queue and is now TESTING on the new main head.
	q, err := svc.GetQueue(ctx, "monorepo", "main")
	if err != nil {
		t.Fatalf("GetQueue error: %v", err)
	}
	if len(q.Entries) != 1 || q.Entries[0].PullRequestID != "pr_202" || q.Entries[0].State != EntryStateTesting {
		t.Fatalf("expected pr_202 cascaded into TESTING state, got %+v", q.Entries)
	}
}

func TestPriorityOrderingAndDuplicateRejection(t *testing.T) {
	svc := NewService(NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "acme")

	_, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "ci", AppID: RunSourceID}},
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}

	eNorm, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_norm",
		HeadCommitOID: "oid_norm",
		Priority:      PriorityNormal,
		EnqueuedBy:    "usr_a",
		Eligibility:   approvedEligibility("oid_norm"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR(norm) error: %v", err)
	}

	// Duplicate active PR rejected.
	if _, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_norm",
		HeadCommitOID: "oid_norm",
		EnqueuedBy:    "usr_a",
		Eligibility:   approvedEligibility("oid_norm"),
	}); !errors.Is(err, ErrAlreadyQueued) {
		t.Fatalf("expected ErrAlreadyQueued, got %v", err)
	}

	// Emergency PR jumps to position 1 ahead of normal PR.
	eEmerg, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_hotfix",
		HeadCommitOID: "oid_hotfix",
		Priority:      PriorityEmergency,
		EnqueuedBy:    "usr_oncall",
		Eligibility:   approvedEligibility("oid_hotfix"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR(emergency) error: %v", err)
	}
	if eEmerg.Position != 1 {
		t.Fatalf("expected emergency PR at position 1, got %d", eEmerg.Position)
	}
	eNormAfter, _ := svc.GetQueueEntry(ctx, eNorm.ID)
	if eNormAfter.Position != 2 {
		t.Fatalf("expected normal PR shifted to position 2, got %d", eNormAfter.Position)
	}
}
