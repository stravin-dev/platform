package gate

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

type auditContentionMetrics struct {
	rejectionsCommitted int64
	mergesLanded        int64
	lockTimeouts        int64
	decideDBP50         time.Duration
	decideDBP99         time.Duration
	auditLagP50         time.Duration
	auditLagP99         time.Duration
	activePartitions    int
	elapsed             time.Duration
}

// latencyTrackingStore wraps Store+AuditStore to measure DecideAndLand operational DB latency
// separately from async audit chain appends, verifying ADR-0007 §8.2 benchmark 3.
type latencyTrackingStore struct {
	*MemoryStore
	mu              sync.Mutex
	decideDBLatency []time.Duration
}

func (s *latencyTrackingStore) UpsertMergeDecision(ctx context.Context, decision *MergeDecision) error {
	start := time.Now()
	err := s.MemoryStore.UpsertMergeDecision(ctx, decision)
	dur := time.Since(start)
	s.mu.Lock()
	s.decideDBLatency = append(s.decideDBLatency, dur)
	s.mu.Unlock()
	return err
}

func runAuditContentionWorkload(tb testing.TB, duration time.Duration, targetRejectRPS, targetMergeRPS int) auditContentionMetrics {
	tb.Helper()

	baseStore := NewMemoryStore()
	store := &latencyTrackingStore{MemoryStore: baseStore}

	appender := NewAuditAppender(baseStore, AuditAppenderConfig{
		LeaseOwner:    "bench-appender",
		MaxBatchSize:  DefaultAuditMaxBatchSize,
		FlushInterval: DefaultAuditFlushInterval,
		QueueSize:     4096,
	})
	defer appender.Close()

	core := NewLocalCoreClient()
	core.SetBranchHead("acme", "monorepo", "main", "base_sha_0")

	elig := &spyLiveEligibility{
		byPR: map[string]*PREvaluationFacts{
			"pr_bench": {
				PullRequestID: "pr_bench",
				HeadCommitOID: "head_sha_bench",
				AuthorID:      "usr_author",
				Approvals:     []ApprovalFact{{ActorID: "usr_reviewer", CommitOID: "head_sha_bench"}},
			},
		},
	}
	principals := &staticPrincipalProvider{
		principals: map[string]PrincipalFact{
			"usr_reviewer": {PrincipalID: "usr_reviewer", ActorKind: "human", RepoRole: "maintainer"},
			"usr_merger":   {PrincipalID: "usr_merger", ActorKind: "human", RepoRole: "maintainer"},
		},
	}

	svc := NewService(store,
		WithCoreClient(core),
		WithLiveEligibilityProvider(elig),
		WithPrincipalFactProvider(principals),
		WithTerminalAuditSink(appender),
		WithConfigAuditSink(appender),
	)

	var (
		rejectCount  atomic.Int64
		mergeCount   atomic.Int64
		lockTimeouts atomic.Int64

		lagMu    sync.Mutex
		auditLag []time.Duration
	)

	recordLag := func(d time.Duration) {
		lagMu.Lock()
		auditLag = append(auditLag, d)
		lagMu.Unlock()
	}

	startWall := time.Now()
	deadline := startWall.Add(duration)
	var wg sync.WaitGroup

	// 1. Concurrent main-targeted hook.verdict rejections (500 req/s across 8 workers).
	const rejectWorkers = 8
	perWorkerInterval := time.Second / time.Duration((targetRejectRPS+rejectWorkers-1)/rejectWorkers)
	for w := 0; w < rejectWorkers; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(perWorkerInterval)
			defer ticker.Stop()
			var seq int64
			emit := func() {
				seq++
				enqueuedAt := time.Now()
				verdict := HookVerdictRecord{
					TenantID:  "acme",
					OrgID:     "org_acme",
					RepoID:    "monorepo",
					VerdictID: fmt.Sprintf("ver_rej_%d_%d", workerID, seq),
					Operation: "receive_pack",
					Decision:  "REJECT",
					Updates: []RefTransition{{
						RefName: "refs/heads/main",
						OldOID:  "base_sha_0",
						NewOID:  "bad_sha",
					}},
					ActorID:      "usr_dev",
					ActorKind:    "human",
					ProtectedRef: true,
					Rulesets: []AuditRulesetRef{
						{RulesetID: "rs_main", PolicyVersion: 1, Enforcement: EnforcementActive},
					},
					RuleOutcomes: []AuditRuleOutcome{
						{RuleID: "rule_nff", RulesetID: "rs_main", RuleType: "non_fast_forward", Result: "FAILED"},
					},
					OccurredAt: enqueuedAt.UTC(),
				}
				if err := appender.EnqueueHookVerdict(context.Background(), verdict, "org_acme", func(commitErr error) {
					if commitErr != nil {
						lockTimeouts.Add(1)
						return
					}
					rejectCount.Add(1)
					recordLag(time.Since(enqueuedAt))
				}); err != nil {
					lockTimeouts.Add(1)
				}
			}
			emit()
			for now := range ticker.C {
				if now.After(deadline) {
					return
				}
				emit()
			}
		}()
	}

	// 2. Concurrent DecideAndLand merges targeting refs/heads/main (20 merges/s).
	mergeInterval := time.Second / time.Duration(targetMergeRPS)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx := tenant.WithTenant(context.Background(), "acme")
		ticker := time.NewTicker(mergeInterval)
		defer ticker.Stop()
		var seq int64
		land := func() {
			seq++
			_, err := svc.DecideAndLand(ctx, DecideAndLandInput{
				RepoID:         "monorepo",
				PullRequestID:  "pr_bench",
				TargetRef:      "refs/heads/main",
				HeadOID:        "head_sha_bench",
				ActorID:        "usr_merger",
				IdempotencyKey: fmt.Sprintf("bench_merge_%d", seq),
			})
			if err != nil {
				lockTimeouts.Add(1)
				return
			}
			mergeCount.Add(1)
		}
		land()
		for now := range ticker.C {
			if now.After(deadline) {
				return
			}
			land()
		}
	}()

	wg.Wait()
	elapsed := time.Since(startWall)

	if err := appender.Flush(context.Background()); err != nil {
		tb.Fatalf("appender.Flush: %v", err)
	}

	// Verify all 16 hash chains are cryptographically intact and spread across partitions.
	activePartitions := 0
	for p := int16(0); p < AuditChainCount; p++ {
		rows, err := baseStore.ListRuleEvaluationsByChain(context.Background(), "acme", "monorepo", p, 0, 100000)
		if err != nil {
			tb.Fatalf("ListRuleEvaluationsByChain(p=%d): %v", p, err)
		}
		if len(rows) > 0 {
			activePartitions++
			if err := VerifyRuleEvaluationChain("acme", "monorepo", p, rows); err != nil {
				tb.Fatalf("VerifyRuleEvaluationChain(p=%d): %v", p, err)
			}
		}
	}

	store.mu.Lock()
	dbDurs := append([]time.Duration(nil), store.decideDBLatency...)
	store.mu.Unlock()

	lagMu.Lock()
	lagDurs := append([]time.Duration(nil), auditLag...)
	lagMu.Unlock()

	return auditContentionMetrics{
		rejectionsCommitted: rejectCount.Load(),
		mergesLanded:        mergeCount.Load(),
		lockTimeouts:        lockTimeouts.Load(),
		decideDBP50:         percentileDuration(dbDurs, 50),
		decideDBP99:         percentileDuration(dbDurs, 99),
		auditLagP50:         percentileDuration(lagDurs, 50),
		auditLagP99:         percentileDuration(lagDurs, 99),
		activePartitions:    activePartitions,
		elapsed:             elapsed,
	}
}

func percentileDuration(samples []time.Duration, pct int) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := (len(sorted)*pct + 99) / 100
	if idx <= 0 {
		idx = 1
	}
	if idx > len(sorted) {
		idx = len(sorted)
	}
	return sorted[idx-1]
}

// BenchmarkAuditContention implements ADR-0007 §8.2 Benchmark 3:
// 500 req/s concurrent main-targeted hook.verdict rejections alongside 20 merges/s
// into gate.rule_evaluations (16 chains/repo, async batched single-writer appender).
// Pass criteria: 0 lock timeouts, < 10 ms p99 DecideAndLand DB latency, < 5 s end-to-end audit lag.
func BenchmarkAuditContention(b *testing.B) {
	b.ResetTimer()
	var last auditContentionMetrics
	for i := 0; i < b.N; i++ {
		last = runAuditContentionWorkload(b, 1*time.Second, 500, 20)
		if last.lockTimeouts != 0 {
			b.Fatalf("lock timeouts = %d, want 0", last.lockTimeouts)
		}
		if last.decideDBP99 >= 10*time.Millisecond {
			b.Fatalf("p99 DecideAndLand DB latency = %s, want < 10ms", last.decideDBP99)
		}
		if last.auditLagP99 >= 5*time.Second {
			b.Fatalf("p99 end-to-end audit lag = %s, want < 5s", last.auditLagP99)
		}
	}
	b.StopTimer()
	secs := last.elapsed.Seconds()
	if secs <= 0 {
		secs = 1
	}
	b.ReportMetric(float64(last.decideDBP99.Microseconds())/1000.0, "p99-decide-db-ms")
	b.ReportMetric(float64(last.auditLagP99.Microseconds())/1000.0, "p99-audit-lag-ms")
	b.ReportMetric(float64(last.lockTimeouts), "lock-timeouts")
	b.ReportMetric(float64(last.rejectionsCommitted)/secs, "rejections/s")
	b.ReportMetric(float64(last.mergesLanded)/secs, "merges/s")
}

// TestAuditContention_ADR0007Benchmark3 enforces the ADR-0007 §8.2 Benchmark 3 exit criteria
// during standard `go test -race` CI runs.
func TestAuditContention_ADR0007Benchmark3(t *testing.T) {
	m := runAuditContentionWorkload(t, 1*time.Second, 500, 20)
	t.Logf(
		"ADR-0007 §8.2 Benchmark 3: rejections=%d merges=%d partitions=%d/16 lock_timeouts=%d decide_db_p99=%s audit_lag_p99=%s elapsed=%s",
		m.rejectionsCommitted, m.mergesLanded, m.activePartitions, m.lockTimeouts, m.decideDBP99, m.auditLagP99, m.elapsed,
	)
	if m.lockTimeouts != 0 {
		t.Fatalf("lock timeouts = %d, want 0", m.lockTimeouts)
	}
	if m.decideDBP99 >= 10*time.Millisecond {
		t.Fatalf("p99 DecideAndLand DB latency = %s, want < 10ms", m.decideDBP99)
	}
	if m.auditLagP99 >= 5*time.Second {
		t.Fatalf("p99 end-to-end audit lag = %s, want < 5s", m.auditLagP99)
	}
	if m.rejectionsCommitted < 400 {
		t.Fatalf("rejections committed = %d, want >= 400 in 1s burst", m.rejectionsCommitted)
	}
	if m.mergesLanded < 15 {
		t.Fatalf("merges landed = %d, want >= 15 in 1s burst", m.mergesLanded)
	}
	if m.activePartitions != AuditChainCount {
		t.Fatalf("active partitions = %d, want all %d chains populated", m.activePartitions, AuditChainCount)
	}
}
