package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

func TestAuditAppender_16ChainsIntegrityAndBatchedCommit(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	appender := NewAuditAppender(store, AuditAppenderConfig{
		LeaseOwner:    "worker-1",
		MaxBatchSize:  16,
		FlushInterval: 10 * time.Millisecond,
	})
	defer appender.Close()

	ctx := context.Background()
	const total = 80
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			evID := fmt.Sprintf("ev_hot_%03d", i)
			err := appender.EnqueueRuleEvaluation(ctx, &RuleEvaluationRecord{
				TenantID:           "acme",
				ID:                 evID,
				OrgID:              "org_acme",
				RepoID:             "monorepo",
				TargetCategory:     RulesetCategoryBranch,
				TargetRef:          "refs/heads/main",
				EventKind:          AuditEventPushRejected,
				DecisionID:         fmt.Sprintf("ver_%03d", i),
				Source:             AuditSourceCore,
				ActorID:            "usr_1",
				ActorKind:          AuditActorHuman,
				EnforcedResult:     AuditEnforcedFailed,
				ShadowResult:       ShadowResultNone,
				RulesetResultsJSON: json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
				OccurredAt:         time.Now().UTC(),
			}, nil)
			if err != nil {
				t.Errorf("EnqueueRuleEvaluation(%d): %v", i, err)
			}
		}()
	}
	wg.Wait()

	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	seenTotal := 0
	nonEmptyChains := 0
	for p := int16(0); p < AuditChainCount; p++ {
		rows, err := store.ListRuleEvaluationsByChain(ctx, "acme", "monorepo", p, 0, 1000)
		if err != nil {
			t.Fatalf("ListRuleEvaluationsByChain(%d): %v", p, err)
		}
		if len(rows) == 0 {
			continue
		}
		nonEmptyChains++
		seenTotal += len(rows)
		if err := VerifyRuleEvaluationChain("acme", "monorepo", p, rows); err != nil {
			t.Fatalf("chain %d integrity failed: %v", p, err)
		}
		head, err := store.GetAuditChainHead(ctx, "acme", EvalChainID("monorepo", p))
		if err != nil {
			t.Fatalf("GetAuditChainHead(%d): %v", p, err)
		}
		last := rows[len(rows)-1]
		if head.HeadSeq != last.ChainSeq || head.HeadHash != last.EventHash {
			t.Fatalf("chain %d head (%d, %s) != last row (%d, %s)", p, head.HeadSeq, head.HeadHash, last.ChainSeq, last.EventHash)
		}
	}
	if seenTotal != total {
		t.Fatalf("total chained rows = %d, want %d", seenTotal, total)
	}
	if nonEmptyChains < 8 {
		t.Fatalf("expected events spread across 16 chains, only %d chains populated", nonEmptyChains)
	}
}

type conflictOnceAuditStore struct {
	AuditStore
	conflictInjected atomic.Bool
	beforeRetryHook  func()
}

func (s *conflictOnceAuditStore) CommitRuleEvaluationBatch(
	ctx context.Context,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RuleEvaluationRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error),
) (*AuditBatchCommitResult, error) {
	if s.conflictInjected.CompareAndSwap(false, true) {
		if s.beforeRetryHook != nil {
			s.beforeRetryHook()
		}
		return nil, fmt.Errorf("%w: injected retry conflict", ErrAuditLeaseConflict)
	}
	return s.AuditStore.CommitRuleEvaluationBatch(ctx, chain, leaseOwner, leaseToken, candidates, linkFn)
}

func TestAuditAppender_DuplicateRedeliveryBeforeHashAndRetryRelink(t *testing.T) {
	t.Parallel()

	baseStore := NewMemoryStore()
	ctx := context.Background()

	// Pick event IDs that deterministically land on the same chain partition.
	var samePartIDs []string
	targetPart := ChainPartitionForEventID("ev_anchor_0")
	for i := 0; len(samePartIDs) < 6; i++ {
		cand := fmt.Sprintf("ev_same_%d", i)
		if ChainPartitionForEventID(cand) == targetPart {
			samePartIDs = append(samePartIDs, cand)
		}
	}

	makeRec := func(evID, decID string) *RuleEvaluationRecord {
		return &RuleEvaluationRecord{
			TenantID:           "acme",
			ID:                 evID,
			RepoID:             "repo_1",
			TargetCategory:     RulesetCategoryBranch,
			TargetRef:          "refs/heads/main",
			EventKind:          AuditEventPRMerge,
			DecisionID:         decID,
			Source:             AuditSourceGate,
			ActorID:            "usr_1",
			ActorKind:          AuditActorHuman,
			EnforcedResult:     AuditEnforcedPassed,
			ShadowResult:       ShadowResultNone,
			RulesetResultsJSON: json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
			OccurredAt:         time.Now().UTC(),
		}
	}

	// Step 1: Commit dec_1 and dec_2.
	appender := NewAuditAppender(baseStore, AuditAppenderConfig{
		LeaseOwner:    "worker-a",
		FlushInterval: 10 * time.Millisecond,
	})
	_ = appender.EnqueueRuleEvaluation(ctx, makeRec(samePartIDs[0], "dec_1"), nil)
	_ = appender.EnqueueRuleEvaluation(ctx, makeRec(samePartIDs[1], "dec_2"), nil)
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush 1: %v", err)
	}

	// Step 2: Redeliver dec_2 alongside new dec_3 AND in-batch duplicate dec_3.
	_ = appender.EnqueueRuleEvaluation(ctx, makeRec(samePartIDs[2], "dec_2"), nil)
	_ = appender.EnqueueRuleEvaluation(ctx, makeRec(samePartIDs[3], "dec_3"), nil)
	_ = appender.EnqueueRuleEvaluation(ctx, makeRec(samePartIDs[4], "dec_3"), nil)
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush 2: %v", err)
	}
	appender.Close()

	rows, err := baseStore.ListRuleEvaluationsByChain(ctx, "acme", "repo_1", targetPart, 0, 100)
	if err != nil {
		t.Fatalf("ListRuleEvaluationsByChain: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows len = %d, want 3 (zero duplicates on redelivery)", len(rows))
	}
	if err := VerifyRuleEvaluationChain("acme", "repo_1", targetPart, rows); err != nil {
		t.Fatalf("chain integrity failed after redelivery dedup: %v", err)
	}

	// Step 3: Inject ErrAuditLeaseConflict on first commit attempt; during conflict,
	// simulate another writer committing dec_4 before retry, then verify clean re-link of dec_5.
	chain := AuditChainKey{
		TenantID:       "acme",
		TableName:      AuditTableRuleEvaluations,
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_1",
		ChainPartition: targetPart,
	}
	conflictStore := &conflictOnceAuditStore{
		AuditStore: baseStore,
		beforeRetryHook: func() {
			// Concurrent writer advances chain with dec_4 (after lease expires).
			future := time.Now().UTC().Add(time.Minute)
			h, err := baseStore.AcquireAuditChainLease(ctx, AcquireChainLeaseRequest{
				Chain:      chain,
				LeaseOwner: "worker-concurrent",
				LeaseTTL:   time.Second,
				Now:        future,
			})
			if err == nil {
				_, _ = baseStore.CommitRuleEvaluationBatch(ctx, chain, "worker-concurrent", h.LeaseToken, []*RuleEvaluationRecord{
					makeRec(samePartIDs[4], "dec_4"),
				}, LinkRuleEvaluationBatch)
			}
		},
	}

	nowTick := time.Now().UTC().Add(2 * time.Minute)
	appender2 := NewAuditAppender(conflictStore, AuditAppenderConfig{
		LeaseOwner:    "worker-b",
		FlushInterval: 10 * time.Millisecond,
		Now:           func() time.Time { return nowTick },
	})
	defer appender2.Close()

	_ = appender2.EnqueueRuleEvaluation(ctx, makeRec(samePartIDs[4], "dec_4"), nil)
	_ = appender2.EnqueueRuleEvaluation(ctx, makeRec(samePartIDs[5], "dec_5"), nil)
	if err := appender2.Flush(ctx); err != nil {
		t.Fatalf("Flush after retry conflict: %v", err)
	}

	rows, err = baseStore.ListRuleEvaluationsByChain(ctx, "acme", "repo_1", targetPart, 0, 100)
	if err != nil {
		t.Fatalf("ListRuleEvaluationsByChain after retry: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("rows len = %d, want 5 (dec_1..dec_5 with zero dupes)", len(rows))
	}
	if err := VerifyRuleEvaluationChain("acme", "repo_1", targetPart, rows); err != nil {
		t.Fatalf("chain integrity failed after retry re-link: %v", err)
	}
}

type blockingAuditStore struct {
	AuditStore
	commitStarted chan struct{}
	unblockCommit chan struct{}
	commitErr     error
	leaseCalls    atomic.Int64
	commitCalls   atomic.Int64
}

func (s *blockingAuditStore) AcquireAuditChainLease(ctx context.Context, req AcquireChainLeaseRequest) (*AuditChainHead, error) {
	s.leaseCalls.Add(1)
	return s.AuditStore.AcquireAuditChainLease(ctx, req)
}

func (s *blockingAuditStore) CommitRuleEvaluationBatch(
	ctx context.Context,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RuleEvaluationRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error),
) (*AuditBatchCommitResult, error) {
	s.commitCalls.Add(1)
	if s.commitStarted != nil {
		select {
		case s.commitStarted <- struct{}{}:
		default:
		}
	}
	if s.unblockCommit != nil {
		<-s.unblockCommit
	}
	if s.commitErr != nil {
		return nil, s.commitErr
	}
	return s.AuditStore.CommitRuleEvaluationBatch(ctx, chain, leaseOwner, leaseToken, candidates, linkFn)
}

func TestCoreVerdictConsumer_PostCommitACK_AndNakOnFailure(t *testing.T) {
	t.Parallel()

	base := NewMemoryStore()
	blocked := &blockingAuditStore{
		AuditStore:    base,
		commitStarted: make(chan struct{}, 1),
		unblockCommit: make(chan struct{}),
	}
	appender := NewAuditAppender(blocked, AuditAppenderConfig{
		LeaseOwner:    "worker-ack",
		MaxBatchSize:  1,
		FlushInterval: 5 * time.Millisecond,
	})
	defer appender.Close()

	consumer := NewCoreVerdictConsumer(appender, nil, nil)
	payload, _ := json.Marshal(HookVerdictRecord{
		TenantID:     "acme",
		OrgID:        "org_acme",
		RepoID:       "repo_1",
		VerdictID:    "ver_ack_1",
		Operation:    "receive_pack",
		Decision:     "REJECT",
		ProtectedRef: true,
		Updates:      []RefTransition{{RefName: "refs/heads/main", OldOID: "aaa", NewOID: "bbb"}},
		ActorID:      "usr_1",
		ActorKind:    "human",
	})

	var acked, naked atomic.Bool
	if err := consumer.HandleMessage(
		context.Background(),
		"stravin.core.acme.repo_1.hook.verdict",
		payload,
		func() { acked.Store(true) },
		func() { naked.Store(true) },
	); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	// Wait until Postgres commit is in flight; ACK MUST NOT have fired yet.
	select {
	case <-blocked.commitStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for commit to start")
	}
	if acked.Load() || naked.Load() {
		t.Fatalf("JetStream message was settled BEFORE Postgres commit! acked=%v naked=%v", acked.Load(), naked.Load())
	}

	// Unblock commit -> ACK MUST fire now.
	close(blocked.unblockCommit)
	if err := appender.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if !acked.Load() || naked.Load() {
		t.Fatalf("expected ACK after Postgres commit; acked=%v naked=%v", acked.Load(), naked.Load())
	}

	// Cross-tenant mismatch MUST fail with ErrTenantMismatch and NAK.
	var mismatchAck, mismatchNak atomic.Bool
	err := consumer.HandleMessage(
		context.Background(),
		"stravin.core.other_tenant.repo_1.hook.verdict",
		payload,
		func() { mismatchAck.Store(true) },
		func() { mismatchNak.Store(true) },
	)
	if !errors.Is(err, ErrTenantMismatch) || mismatchAck.Load() || !mismatchNak.Load() {
		t.Fatalf("tenant mismatch: err=%v ack=%v nak=%v", err, mismatchAck.Load(), mismatchNak.Load())
	}

	// Store commit failure MUST NAK and never ACK.
	failStore := &blockingAuditStore{
		AuditStore: NewMemoryStore(),
		commitErr:  errors.New("postgres unavailable"),
	}
	failAppender := NewAuditAppender(failStore, AuditAppenderConfig{
		LeaseOwner:    "worker-fail",
		MaxBatchSize:  1,
		FlushInterval: 5 * time.Millisecond,
	})
	defer failAppender.Close()
	failConsumer := NewCoreVerdictConsumer(failAppender, nil, nil)
	var failAck, failNak atomic.Bool
	_ = failConsumer.HandleMessage(
		context.Background(),
		"stravin.core.acme.repo_1.hook.verdict",
		payload,
		func() { failAck.Store(true) },
		func() { failNak.Store(true) },
	)
	_ = failAppender.Flush(context.Background())
	if failAck.Load() || !failNak.Load() {
		t.Fatalf("expected NAK on commit failure; ack=%v nak=%v", failAck.Load(), failNak.Load())
	}
}

func TestCoreVerdictConsumer_EventKindsAndColdAuditRouting(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := NewMemoryStore()
	coldSink := NewMemoryColdAuditSink()
	appender := NewAuditAppender(store, AuditAppenderConfig{
		LeaseOwner:    "worker-route",
		FlushInterval: 10 * time.Millisecond,
		ColdSink:      coldSink,
	})
	defer appender.Close()
	consumer := NewCoreVerdictConsumer(appender, func(_ context.Context, _, _ string) string { return "org_root" }, nil)

	send := func(v HookVerdictRecord) {
		t.Helper()
		raw, _ := json.Marshal(v)
		var acked atomic.Bool
		if err := consumer.HandleMessage(ctx, "stravin.core.acme.repo_1.hook.verdict", raw, func() { acked.Store(true) }, nil); err != nil {
			t.Fatalf("HandleMessage(%s): %v", v.VerdictID, err)
		}
		if err := appender.Flush(ctx); err != nil {
			t.Fatalf("Flush(%s): %v", v.VerdictID, err)
		}
		if !acked.Load() {
			t.Fatalf("expected verdict %s to be ACKed", v.VerdictID)
		}
	}

	// 1. Routine pass on unprotected ref -> routed to cold sink, NOT chained.
	send(HookVerdictRecord{
		TenantID:     "acme",
		RepoID:       "repo_1",
		VerdictID:    "ver_routine_1",
		Operation:    "receive_pack",
		Decision:     "ALLOW",
		ProtectedRef: false,
		Updates:      []RefTransition{{RefName: "refs/heads/feature/x", OldOID: "000", NewOID: "111"}},
		RuleOutcomes: []AuditRuleOutcome{{RuleID: "rr_1", Result: "PASS"}},
		ActorID:      "usr_dev",
		ActorKind:    "human",
		OccurredAt:   time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	})
	if len(coldSink.Entries()) != 1 {
		t.Fatalf("coldSink entries = %d, want 1", len(coldSink.Entries()))
	}
	if gotKey := coldSink.Entries()[0].ObjectKey; gotKey == "" || gotKey[:35] != "audit/cold/tenant=acme/dt=2026-12-0" {
		t.Fatalf("unexpected cold audit object key: %q", gotKey)
	}
	heads, _ := store.ListAuditChainHeads(ctx, "acme", AuditTableRuleEvaluations, "repo_1")
	if len(heads) != 0 {
		t.Fatalf("expected 0 chained rows for routine unprotected pass, got %d heads", len(heads))
	}

	// 2. Rejected push -> chained as push_rejected.
	send(HookVerdictRecord{
		TenantID:     "acme",
		RepoID:       "repo_1",
		VerdictID:    "ver_rej_1",
		Operation:    "receive_pack",
		Decision:     "REJECT",
		ProtectedRef: true,
		Updates:      []RefTransition{{RefName: "refs/heads/main", OldOID: "111", NewOID: "222"}},
		RuleOutcomes: []AuditRuleOutcome{{RuleID: "rr_nff", Result: "FAIL"}},
		ActorID:      "usr_dev",
		ActorKind:    "human",
	})

	// 3. Deferred & shadow-failed outcomes on unprotected ref -> ALWAYS chained.
	send(HookVerdictRecord{
		TenantID:        "acme",
		RepoID:          "repo_1",
		VerdictID:       "ver_def_1",
		Operation:       "receive_pack",
		Decision:        "ALLOW",
		ProtectedRef:    false,
		DeferredRuleIDs: []string{"rr_push_size"},
		Updates:         []RefTransition{{RefName: "refs/heads/feature/big", OldOID: "111", NewOID: "333"}},
		RuleOutcomes:    []AuditRuleOutcome{{RuleID: "rr_shadow", Result: "EVALUATE_FAILED"}},
		ActorID:         "usr_agent",
		ActorKind:       "agent",
	})

	// 4. Enable audit_all_passed_pushes on root org -> routine unprotected pass IS chained.
	if err := store.UpsertAuditRetentionPolicy(ctx, &AuditRetentionPolicy{
		TenantID:             "acme",
		ScopeType:            RulesetScopeOrg,
		ScopeID:              "org_root",
		RetentionYears:       7,
		AuditAllPassedPushes: true,
	}); err != nil {
		t.Fatalf("UpsertAuditRetentionPolicy: %v", err)
	}
	send(HookVerdictRecord{
		TenantID:     "acme",
		RepoID:       "repo_1",
		VerdictID:    "ver_routine_2",
		Operation:    "receive_pack",
		Decision:     "ALLOW",
		ProtectedRef: false,
		Updates:      []RefTransition{{RefName: "refs/heads/feature/y", OldOID: "000", NewOID: "444"}},
		RuleOutcomes: []AuditRuleOutcome{{RuleID: "rr_1", Result: "PASS"}},
		ActorID:      "usr_dev",
		ActorKind:    "human",
	})
	if len(coldSink.Entries()) != 1 {
		t.Fatalf("coldSink should still have 1 entry when audit_all_passed_pushes=true, got %d", len(coldSink.Entries()))
	}

	// Collect all chained rows across all 16 partitions.
	byDecision := make(map[string]*RuleEvaluationRecord)
	for p := int16(0); p < AuditChainCount; p++ {
		rows, _ := store.ListRuleEvaluationsByChain(ctx, "acme", "repo_1", p, 0, 100)
		if len(rows) > 0 {
			if err := VerifyRuleEvaluationChain("acme", "repo_1", p, rows); err != nil {
				t.Fatalf("partition %d verify failed: %v", p, err)
			}
			for _, r := range rows {
				byDecision[r.DecisionID] = r
			}
		}
	}
	if len(byDecision) != 3 {
		t.Fatalf("chained decisions = %d, want 3 (ver_rej_1, ver_def_1, ver_routine_2)", len(byDecision))
	}
	if byDecision["ver_rej_1"].EventKind != AuditEventPushRejected || byDecision["ver_rej_1"].EnforcedResult != AuditEnforcedFailed {
		t.Fatalf("ver_rej_1 = (%s, %s), want (push_rejected, FAILED)", byDecision["ver_rej_1"].EventKind, byDecision["ver_rej_1"].EnforcedResult)
	}
	if byDecision["ver_def_1"].EnforcedResult != AuditEnforcedDeferred || byDecision["ver_def_1"].ShadowResult != ShadowResultEvaluateFailed {
		t.Fatalf("ver_def_1 = (%s, %s), want (DEFERRED, EVALUATE_FAILED)", byDecision["ver_def_1"].EnforcedResult, byDecision["ver_def_1"].ShadowResult)
	}
	if byDecision["ver_routine_2"].EventKind != AuditEventDirectPush || byDecision["ver_routine_2"].EnforcedResult != AuditEnforcedPassed {
		t.Fatalf("ver_routine_2 = (%s, %s), want (direct_push, PASSED)", byDecision["ver_routine_2"].EventKind, byDecision["ver_routine_2"].EnforcedResult)
	}
}

func TestAuditAppender_DecideAndLand_NonBlockingAndZeroRowsForDryRunAndAborted(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	blockedAudit := &blockingAuditStore{
		AuditStore:    store,
		commitStarted: make(chan struct{}, 1),
		unblockCommit: make(chan struct{}),
	}
	appender := NewAuditAppender(blockedAudit, AuditAppenderConfig{
		LeaseOwner:    "worker-land",
		MaxBatchSize:  1,
		FlushInterval: 5 * time.Millisecond,
	})
	defer appender.Close()

	core := NewLocalCoreClient()
	core.SetBranchHead("acme", "repo_1", "main", "base_sha_1")

	elig := &spyLiveEligibility{
		byPR: map[string]*PREvaluationFacts{
			"pr_1": {
				PullRequestID: "pr_1",
				HeadCommitOID: "head_sha_1",
				AuthorID:      "usr_author",
				Approvals:     []ApprovalFact{{ActorID: "usr_rev", CommitOID: "head_sha_1"}},
			},
		},
	}
	principals := &staticPrincipalProvider{
		principals: map[string]PrincipalFact{
			"usr_rev": {PrincipalID: "usr_rev", ActorKind: "human", RepoRole: "write"},
		},
	}

	svc := NewService(store,
		WithCoreClient(core),
		WithLiveEligibilityProvider(elig),
		WithPrincipalFactProvider(principals),
		WithTerminalAuditSink(appender),
		WithConfigAuditSink(appender),
	)

	ctx := tenant.WithTenant(context.Background(), "acme")

	// 1. Dry-run merge-box evaluation MUST write zero audit rows and never touch chain heads.
	if _, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID:        "repo_1",
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_sha_1",
		HeadOID:       "head_sha_1",
	}); err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}
	if blockedAudit.leaseCalls.Load() != 0 || blockedAudit.commitCalls.Load() != 0 {
		t.Fatalf("dry-run EvaluatePRPolicies touched audit chain heads!")
	}

	// 2. Aborted DecideAndLand (head_oid moved) MUST write zero audit rows.
	if _, err := svc.DecideAndLand(ctx, DecideAndLandInput{
		RepoID:        "repo_1",
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		HeadOID:       "stale_head_sha",
		ActorID:       "usr_merger",
	}); err == nil {
		t.Fatal("expected ABORTED error for stale head_oid")
	}
	if blockedAudit.leaseCalls.Load() != 0 || blockedAudit.commitCalls.Load() != 0 {
		t.Fatalf("ABORTED DecideAndLand touched audit chain heads!")
	}

	// 3. Successful DecideAndLand MUST return immediately even while audit store commit is blocked
	// (proving DecideAndLand never locks gate.audit_chain_heads on the request path).
	res, err := svc.DecideAndLand(ctx, DecideAndLandInput{
		RepoID:        "repo_1",
		PullRequestID: "pr_1",
		TargetRef:     "refs/heads/main",
		HeadOID:       "head_sha_1",
		ActorID:       "usr_merger",
	})
	if err != nil {
		t.Fatalf("DecideAndLand: %v", err)
	}

	// Unblock audit store commit and flush.
	close(blockedAudit.unblockCommit)
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Verify exactly 1 landed row chained and marked audit_chained_at.
	var found *RuleEvaluationRecord
	for p := int16(0); p < AuditChainCount; p++ {
		rows, _ := store.ListRuleEvaluationsByChain(ctx, "acme", "repo_1", p, 0, 100)
		for _, r := range rows {
			if r.DecisionID == res.DecisionID {
				found = r
			}
		}
	}
	if found == nil || found.EventKind != AuditEventPRMerge || found.Source != AuditSourceGate {
		t.Fatalf("expected chained pr_merge row for %s, got %+v", res.DecisionID, found)
	}

	// Reconciling via Core ref.updated with the same decision_id is idempotent (0 duplicates).
	if err := appender.ReconcileRefUpdated(ctx, store, CoreRefUpdatedEvent{
		TenantID:   "acme",
		RepoID:     "repo_1",
		Ref:        "refs/heads/main",
		OID:        res.MergedCommitOID,
		PrevOID:    res.ExpectedBaseOID,
		DecisionID: res.DecisionID,
	}); err != nil {
		t.Fatalf("ReconcileRefUpdated: %v", err)
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush after reconcile: %v", err)
	}
	totalRows := 0
	for p := int16(0); p < AuditChainCount; p++ {
		rows, _ := store.ListRuleEvaluationsByChain(ctx, "acme", "repo_1", p, 0, 100)
		totalRows += len(rows)
	}
	if totalRows != 1 {
		t.Fatalf("total audit rows after idempotent reconcile = %d, want 1", totalRows)
	}
}

func TestAuditAppender_ConfigMutationsChainedAndCrossTenantIsolated(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	appender := NewAuditAppender(store, AuditAppenderConfig{
		LeaseOwner:    "worker-cfg",
		FlushInterval: 10 * time.Millisecond,
	})
	defer appender.Close()

	svc := NewService(store, WithConfigAuditSink(appender))

	for _, tid := range []string{"tenant-a", "tenant-b"} {
		ctx := tenant.WithTenant(context.Background(), tid)
		created, err := svc.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType:      RulesetScopeRepo,
			ScopeID:        "repo_shared",
			Name:           "Protect main",
			TargetCategory: RulesetCategoryBranch,
			Enforcement:    EnforcementActive,
			RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
			Rules:          []RulesetRule{{RuleType: RuleDeletion}},
			ActorID:        "usr_admin",
		})
		if err != nil {
			t.Fatalf("%s CreateRuleset: %v", tid, err)
		}

		evalMode := EnforcementEvaluate
		if _, err := svc.UpdateRuleset(ctx, UpdateRulesetInput{
			ScopeType:       RulesetScopeRepo,
			ScopeID:         "repo_shared",
			RulesetID:       created.Ruleset.ID,
			ExpectedVersion: 1,
			Enforcement:     &evalMode,
			ActorID:         "usr_admin",
		}); err != nil {
			t.Fatalf("%s UpdateRuleset: %v", tid, err)
		}

		if err := svc.RecordPolicyConfigMutation(ctx, AuditActionPropertyChange, "usr_admin", AuditActorHuman, RulesetScopeRepo, "repo_shared",
			map[string]string{"tier": "standard"}, map[string]string{"tier": "critical"}, "prop_chg_1",
		); err != nil {
			t.Fatalf("%s RecordPolicyConfigMutation: %v", tid, err)
		}

		if err := svc.DeleteRuleset(ctx, RulesetScopeRepo, "repo_shared", created.Ruleset.ID, 2); err != nil {
			t.Fatalf("%s DeleteRuleset: %v", tid, err)
		}
	}

	if err := appender.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	rowsA, err := store.ListRulesetAuditLogByScope(context.Background(), "tenant-a", RulesetScopeRepo, "repo_shared", 0, 100)
	if err != nil {
		t.Fatalf("ListRulesetAuditLogByScope tenant-a: %v", err)
	}
	rowsB, err := store.ListRulesetAuditLogByScope(context.Background(), "tenant-b", RulesetScopeRepo, "repo_shared", 0, 100)
	if err != nil {
		t.Fatalf("ListRulesetAuditLogByScope tenant-b: %v", err)
	}
	if len(rowsA) != 4 || len(rowsB) != 4 {
		t.Fatalf("audit log counts = (%d, %d), want (4, 4)", len(rowsA), len(rowsB))
	}
	if err := VerifyRulesetAuditLogChain("tenant-a", RulesetScopeRepo, "repo_shared", rowsA); err != nil {
		t.Fatalf("tenant-a chain integrity failed: %v", err)
	}
	if err := VerifyRulesetAuditLogChain("tenant-b", RulesetScopeRepo, "repo_shared", rowsB); err != nil {
		t.Fatalf("tenant-b chain integrity failed: %v", err)
	}
	if rowsA[0].PrevEventHash == rowsB[0].PrevEventHash {
		t.Fatalf("cross-tenant genesis hashes must differ, both got %s", rowsA[0].PrevEventHash)
	}
	wantActions := []AuditConfigAction{AuditActionCreate, AuditActionEnforcementChange, AuditActionPropertyChange, AuditActionDelete}
	for i, want := range wantActions {
		if rowsA[i].Action != want {
			t.Fatalf("rowsA[%d].Action = %s, want %s", i, rowsA[i].Action, want)
		}
	}
}
