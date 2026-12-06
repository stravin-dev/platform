package gate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type spyLiveEligibility struct {
	mu           sync.Mutex
	byPR         map[string]*PREvaluationFacts
	singleCalls  atomic.Int64
	batchCalls   atomic.Int64
	singleDelay  time.Duration
	onBeforeRead func()
}

func (s *spyLiveEligibility) GetLivePREligibility(_ context.Context, _, _, prID, _, _ string) (*PREvaluationFacts, error) {
	if s.singleDelay > 0 {
		time.Sleep(s.singleDelay)
	}
	s.singleCalls.Add(1)
	if s.onBeforeRead != nil {
		s.onBeforeRead()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pf, ok := s.byPR[prID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *pf
	return &cp, nil
}

func (s *spyLiveEligibility) BatchGetLivePREligibility(_ context.Context, _, _ string, items []BatchEligibilityRequestItem, _ string) ([]*PREvaluationFacts, error) {
	s.batchCalls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*PREvaluationFacts, 0, len(items))
	for _, it := range items {
		pf, ok := s.byPR[it.PullRequestID]
		if !ok {
			return nil, ErrNotFound
		}
		cp := *pf
		out = append(out, &cp)
	}
	return out, nil
}

type spyCommitChecks struct {
	mu     sync.Mutex
	checks map[string][]CommitCheckFact
	rev    int64
	calls  atomic.Int64
}

func (s *spyCommitChecks) GetCommitChecks(_ context.Context, _, _, commitOID string) ([]CommitCheckFact, int64, error) {
	s.calls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]CommitCheckFact(nil), s.checks[commitOID]...), s.rev, nil
}

type staticPrincipalProvider struct {
	principals map[string]PrincipalFact
}

func (p *staticPrincipalProvider) ResolvePrincipalsForRepo(_ context.Context, _, _ string, ids []string) (map[string]PrincipalFact, error) {
	out := make(map[string]PrincipalFact, len(ids))
	for _, id := range ids {
		if pf, ok := p.principals[id]; ok {
			out[id] = pf
		}
	}
	return out, nil
}

type spyCoreClient struct {
	mu              sync.Mutex
	headOID         string
	epoch           uint64
	computeCalls    atomic.Int64
	casCalls        atomic.Int64
	lastCAS         AtomicRefCASRequest
	casErr          error
	computeMergeOID string
}

func (c *spyCoreClient) GetBranchHead(_ context.Context, _, _, _ string) (string, uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.headOID, c.epoch, nil
}

func (c *spyCoreClient) ComputeMergeTree(_ context.Context, _ ComputeMergeTreeRequest) (*ComputeMergeTreeResponse, error) {
	c.computeCalls.Add(1)
	c.mu.Lock()
	oid := c.computeMergeOID
	c.mu.Unlock()
	if oid == "" {
		oid = "cccccccccccccccccccccccccccccccccccccccc"
	}
	return &ComputeMergeTreeResponse{
		MergeCommitOID: oid,
		MergeTreeOID:   "dddddddddddddddddddddddddddddddddddddddd",
	}, nil
}

func (c *spyCoreClient) AtomicRefCAS(_ context.Context, req AtomicRefCASRequest) (*AtomicRefCASResponse, error) {
	c.casCalls.Add(1)
	c.mu.Lock()
	c.lastCAS = req
	err := c.casErr
	if err == nil && len(req.Updates) > 0 {
		c.headOID = req.Updates[0].NewOID
	}
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &AtomicRefCASResponse{CommittedOID: req.Updates[0].NewOID}, nil
}

type spyAuditSink struct {
	mu      sync.Mutex
	records []*MergeDecision
}

func (a *spyAuditSink) RecordLandedMerge(_ context.Context, decision *MergeDecision, _ *RulesetEvaluationOutcome) {
	a.mu.Lock()
	a.records = append(a.records, decision)
	a.mu.Unlock()
}

func (a *spyAuditSink) Count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.records)
}

func TestDecideAndLand_SpeculativeReuse_FullStackAtomic_AndConcurrentPushAbort(t *testing.T) {
	baseOID := "1111111111111111111111111111111111111111"
	head1 := "2222222222222222222222222222222222222222"
	head2 := "3333333333333333333333333333333333333333"
	specOID := "9999999999999999999999999999999999999999"

	ctx := tenant.WithTenant(context.Background(), "acme")

	t.Run("queue land reuses unchanged-base speculative commit, skips ComputeMergeTree, mints <=60s Merge Token", func(t *testing.T) {
		store := NewMemoryStore()
		core := &spyCoreClient{headOID: baseOID, epoch: 7}
		elig := &spyLiveEligibility{
			byPR: map[string]*PREvaluationFacts{
				"pr_1": {
					PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: head1,
					AuthorID:  "usr_author",
					Approvals: []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: head1}},
				},
			},
		}
		checks := &spyCommitChecks{
			checks: map[string][]CommitCheckFact{
				specOID: {{CheckName: "ci/test", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPool: "gate", Conclusion: "success"}},
			},
		}
		principals := &staticPrincipalProvider{
			principals: map[string]PrincipalFact{"usr_maint": {PrincipalID: "usr_maint", ActorKind: "human", RepoRole: "maintainer"}},
		}
		audit := &spyAuditSink{}
		svc := NewService(store,
			WithCoreClient(core),
			WithLiveEligibilityProvider(elig),
			WithCommitChecksProvider(checks),
			WithPrincipalFactProvider(principals),
			WithTerminalAuditSink(audit),
		)

		_, err := svc.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType: RulesetScopeRepo, ScopeID: "acme/core", Name: "Main",
			TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
			RefSelector: RefSelector{Include: []string{"refs/heads/main"}},
			Rules: []RulesetRule{
				{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})},
				{ID: "rr_chk", RuleType: RuleRequiredStatusChecks, Params: mustJSON(t, RequiredStatusChecksParams{
					Checks: []RequiredStatusCheckBinding{{CheckName: "ci/test", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPoolClass: "gate"}},
				})},
				{ID: "rr_mq", RuleType: RuleMergeQueue, Params: mustJSON(t, MergeQueueRuleParams{MaxBatchSize: 5})},
			},
		})
		if err != nil {
			t.Fatalf("CreateRuleset: %v", err)
		}

		res, err := svc.DecideAndLand(ctx, DecideAndLandInput{
			RepoID:               "acme/core",
			PullRequestID:        "pr_1",
			QueueEntryID:         "qe_1",
			TargetRef:            "refs/heads/main",
			HeadOID:              head1,
			ActorID:              "usr_maint",
			IsQueueLand:          true,
			SpeculativeBaseOID:   baseOID,
			SpeculativeCommitOID: specOID,
		})
		if err != nil {
			t.Fatalf("DecideAndLand queue land: %v", err)
		}
		if !res.ReusedSpeculative {
			t.Fatalf("expected ReusedSpeculative=true")
		}
		if core.computeCalls.Load() != 0 {
			t.Fatalf("ComputeMergeTree MUST be skipped on unchanged-base speculative reuse, got %d calls", core.computeCalls.Load())
		}
		if res.MergedCommitOID != specOID {
			t.Fatalf("MergedCommitOID = %q, want %q", res.MergedCommitOID, specOID)
		}
		if core.lastCAS.MergeToken == "" {
			t.Fatalf("expected Gate Merge Token on AtomicRefCAS")
		}
		claims, err := svc.JWKS().VerifyMergeToken(core.lastCAS.MergeToken)
		if err != nil {
			t.Fatalf("VerifyMergeToken: %v", err)
		}
		if claims.ExpectedBaseOID != baseOID || claims.ResultOID != specOID || claims.DecisionID != res.DecisionID {
			t.Fatalf("unexpected token claims: %+v", claims)
		}
		if claims.ExpiresAt-claims.IssuedAt > 60 {
			t.Fatalf("merge token TTL exceeded 60s: %d", claims.ExpiresAt-claims.IssuedAt)
		}
		dec, err := store.GetMergeDecision(ctx, "acme", res.DecisionID)
		if err != nil || dec.Status != MergeDecisionLanded || dec.MergedCommitOID != specOID {
			t.Fatalf("expected LANDED decision in store, got (%+v, %v)", dec, err)
		}
		if audit.Count() != 1 {
			t.Fatalf("expected 1 terminal audit record, got %d", audit.Count())
		}
	})

	t.Run("FULL_STACK_ATOMIC enforces per-PR approvals via single batch RPC", func(t *testing.T) {
		store := NewMemoryStore()
		core := &spyCoreClient{headOID: baseOID, epoch: 1}
		elig := &spyLiveEligibility{
			byPR: map[string]*PREvaluationFacts{
				"pr_1": {
					PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: head1,
					AuthorID:  "usr_author",
					Approvals: []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: head1}},
				},
				"pr_2": {
					PullRequestID: "pr_2", RepoID: "acme/core", BaseCommitOID: head1, HeadCommitOID: head2,
					AuthorID:  "usr_author",
					Approvals: nil, // child PR unapproved!
				},
			},
		}
		principals := &staticPrincipalProvider{
			principals: map[string]PrincipalFact{"usr_maint": {PrincipalID: "usr_maint", ActorKind: "human", RepoRole: "maintainer"}},
		}
		svc := NewService(store,
			WithCoreClient(core),
			WithLiveEligibilityProvider(elig),
			WithPrincipalFactProvider(principals),
		)
		_, _ = svc.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType: RulesetScopeRepo, ScopeID: "acme/core", Name: "Main",
			TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
			RefSelector: RefSelector{Include: []string{"refs/heads/main"}},
			Rules:       []RulesetRule{{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})}},
		})

		stackItems := []BatchEligibilityRequestItem{
			{PullRequestID: "pr_1", HeadOID: head1},
			{PullRequestID: "pr_2", HeadOID: head2},
		}
		_, err := svc.DecideAndLand(ctx, DecideAndLandInput{
			RepoID: "acme/core", TargetRef: "refs/heads/main", StackItems: stackItems, ActorID: "usr_maint",
		})
		if !errors.Is(err, ErrPolicyIneligible) {
			t.Fatalf("expected ErrPolicyIneligible for unapproved child PR in FULL_STACK_ATOMIC, got %v", err)
		}
		if elig.batchCalls.Load() != 1 || elig.singleCalls.Load() != 0 {
			t.Fatalf("expected 1 batch eligibility RPC and 0 single RPCs, got batch=%d single=%d", elig.batchCalls.Load(), elig.singleCalls.Load())
		}

		// Approve child PR #2 -> atomic land succeeds!
		elig.mu.Lock()
		elig.byPR["pr_2"].Approvals = []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: head2}}
		elig.mu.Unlock()
		res, err := svc.DecideAndLand(ctx, DecideAndLandInput{
			RepoID: "acme/core", TargetRef: "refs/heads/main", StackItems: stackItems, ActorID: "usr_maint",
		})
		if err != nil {
			t.Fatalf("expected FULL_STACK_ATOMIC land to succeed once all PRs approved, got %v", err)
		}
		if res.EnforcedResult != EnforcedResultPassed || core.casCalls.Load() != 1 {
			t.Fatalf("unexpected stack land result: %+v casCalls=%d", res, core.casCalls.Load())
		}
	})

	t.Run("concurrent push moving head_oid between evaluate and land aborts with ABORTED and zero audit rows", func(t *testing.T) {
		store := NewMemoryStore()
		core := &spyCoreClient{headOID: baseOID, epoch: 1}
		elig := &spyLiveEligibility{
			byPR: map[string]*PREvaluationFacts{
				"pr_1": {
					PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: head1,
					AuthorID:  "usr_author",
					Approvals: []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: head1}},
				},
			},
		}
		principals := &staticPrincipalProvider{
			principals: map[string]PrincipalFact{"usr_maint": {PrincipalID: "usr_maint", ActorKind: "human", RepoRole: "maintainer"}},
		}
		audit := &spyAuditSink{}
		svc := NewService(store,
			WithCoreClient(core),
			WithLiveEligibilityProvider(elig),
			WithPrincipalFactProvider(principals),
			WithTerminalAuditSink(audit),
			WithPreLandHeadCheck(func(_ context.Context, _, _ string, _ []BatchEligibilityRequestItem) (bool, error) {
				return true, nil // simulates concurrent push moving head_oid between evaluate and land!
			}),
		)
		_, _ = svc.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType: RulesetScopeRepo, ScopeID: "acme/core", Name: "Main",
			TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
			RefSelector: RefSelector{Include: []string{"refs/heads/main"}},
			Rules:       []RulesetRule{{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})}},
		})

		_, err := svc.DecideAndLand(ctx, DecideAndLandInput{
			RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main", HeadOID: head1, ActorID: "usr_maint",
		})
		if !errors.Is(err, ErrMergeAbortedConcurrent) {
			t.Fatalf("expected ErrMergeAbortedConcurrent, got %v", err)
		}
		if core.casCalls.Load() != 0 {
			t.Fatalf("AtomicRefCAS MUST NOT run when head_oid moved, got %d calls", core.casCalls.Load())
		}
		if audit.Count() != 0 {
			t.Fatalf("expected ZERO terminal audit rows on aborted merge, got %d", audit.Count())
		}
	})
}

// startFakeValkeyEvalServer runs a minimal in-process RESP2 server supporting GET, SET, INCR, and EVAL
// to verify ValkeyEvalCache wire protocol and exact 1-RTT warm hit behavior.
func startFakeValkeyEvalServer(t *testing.T) (addr string, evalCount *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake valkey: %v", err)
	}
	var mu sync.Mutex
	kv := make(map[string]string)
	var evals atomic.Int64

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				w := bufio.NewWriter(c)
				for {
					args, err := readRESPCommand(r)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					cmd := strings.ToUpper(args[0])
					mu.Lock()
					switch cmd {
					case "SET":
						if len(args) >= 3 {
							kv[args[1]] = args[2]
						}
						_, _ = w.WriteString("+OK\r\n")
					case "INCR":
						n, _ := strconv.Atoi(kv[args[1]])
						n++
						kv[args[1]] = strconv.Itoa(n)
						_, _ = fmt.Fprintf(w, ":%d\r\n", n)
					case "EVAL":
						evals.Add(1)
						// args: EVAL script 2 KEYS[1] KEYS[2] ARGV[1] ARGV[2]
						rv := kv[args[3]]
						if rv == "" {
							rv = "0"
						}
						cr := kv[args[4]]
						if cr == "" {
							cr = "0"
						}
						key := args[5] + ":" + rv + ":" + args[6] + ":" + cr
						val := kv[key]
						_, _ = fmt.Fprintf(w, "*3\r\n$%d\r\n%s\r\n$%d\r\n%s\r\n$%d\r\n%s\r\n",
							len(rv), rv, len(cr), cr, len(val), val)
					default:
						_, _ = w.WriteString("-ERR unsupported\r\n")
					}
					mu.Unlock()
					_ = w.Flush()
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), &evals
}

func readRESPCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "*") {
		return nil, errors.New("expected array")
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for range n {
		lenLine, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		l, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(lenLine), "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, l+2)
		if err := readFullBuf(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:l]))
	}
	return args, nil
}

func TestEvaluatePRPolicies_ValkeyCache_Singleflight_Coalescing_AndRBAC(t *testing.T) {
	addr, evalRTTs := startFakeValkeyEvalServer(t)
	valkeyCache, err := NewValkeyEvalCache(ValkeyEvalCacheConfig{Addr: addr})
	if err != nil {
		t.Fatalf("NewValkeyEvalCache: %v", err)
	}
	t.Cleanup(func() { _ = valkeyCache.Close() })

	baseOID := "1111111111111111111111111111111111111111"
	headOID := "2222222222222222222222222222222222222222"
	store := NewMemoryStore()
	elig := &spyLiveEligibility{
		singleDelay: 15 * time.Millisecond,
		byPR: map[string]*PREvaluationFacts{
			"pr_1": {
				PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID:       "usr_author",
				ReviewStateRev: 5,
				Approvals:      []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: headOID}},
			},
		},
	}
	checks := &spyCommitChecks{
		rev: 2,
		checks: map[string][]CommitCheckFact{
			headOID: {{CheckName: "ci/test", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPool: "protected", Conclusion: "success"}},
		},
	}
	principals := &staticPrincipalProvider{
		principals: map[string]PrincipalFact{"usr_maint": {PrincipalID: "usr_maint", ActorKind: "human", RepoRole: "maintainer"}},
	}

	svc := NewService(store,
		WithEvalCache(valkeyCache),
		WithEvalCoalesceWindow(50*time.Millisecond),
		WithLiveEligibilityProvider(elig),
		WithCommitChecksProvider(checks),
		WithPrincipalFactProvider(principals),
	)
	ctx := tenant.WithTenant(context.Background(), "acme")
	_, _ = svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeRepo, ScopeID: "acme/core", Name: "Main",
		TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
		RefSelector: RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})},
		},
	})

	// 1. Concurrent cache misses for the exact (pr_id, base_oid, head_oid) share 1 evaluation via singleflight!
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, eErr := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
				RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
				BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 5, ViewerID: "usr_viewer_1",
			})
			if eErr != nil || !out.Mergeable {
				t.Errorf("EvaluatePRPolicies concurrent miss failed: out=%+v err=%v", out, eErr)
			}
		}()
	}
	wg.Wait()
	if elig.singleCalls.Load() != 1 {
		t.Fatalf("singleflight should coalesce 8 concurrent misses into 1 Review RPC, got %d", elig.singleCalls.Load())
	}

	// 2. Warm hit: 1 Valkey RTT, 0 Review RPCs, 0 Run RPCs!
	beforeElig := elig.singleCalls.Load()
	beforeChecks := checks.calls.Load()
	beforeRTTs := evalRTTs.Load()
	out, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
		BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 5, ViewerID: "usr_viewer_2",
	})
	if err != nil || !out.Mergeable {
		t.Fatalf("warm hit failed: %+v %v", out, err)
	}
	if elig.singleCalls.Load() != beforeElig || checks.calls.Load() != beforeChecks {
		t.Fatalf("warm hit MUST make 0 Review/Run RPCs, got review=%d run=%d",
			elig.singleCalls.Load()-beforeElig, checks.calls.Load()-beforeChecks)
	}
	if gotRTTs := evalRTTs.Load() - beforeRTTs; gotRTTs != 1 {
		t.Fatalf("warm hit MUST take exactly 1 Valkey RTT, got %d", gotRTTs)
	}

	// 3. Cross-tenant isolation: tenant "other" MUST NOT hit tenant "acme"'s cached entry.
	otherCtx := tenant.WithTenant(context.Background(), "other")
	beforeElig = elig.singleCalls.Load()
	_, _ = svc.EvaluatePRPolicies(otherCtx, EvaluatePRPoliciesInput{
		RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
		BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 5,
	})
	if elig.singleCalls.Load() == beforeElig {
		t.Fatalf("cross-tenant cache hit detected! Tenant 'other' read tenant 'acme' cache entry")
	}

	// 4. NATS checks_state_rev bump invalidates warm cache immediately AND coalesces 50 burst events into 1 trailing flush.
	var flushes atomic.Int64
	for i := int64(3); i <= 52; i++ {
		svc.OnChecksStateChanged(ctx, "acme", "acme/core", headOID, i, func() {
			flushes.Add(1)
		})
	}
	beforeElig = elig.singleCalls.Load()
	_, err = svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
		BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 5,
	})
	if err != nil {
		t.Fatalf("post-invalidation evaluate: %v", err)
	}
	if elig.singleCalls.Load() != beforeElig+1 {
		t.Fatalf("expected cache miss after checks_state_rev bump, got %d new Review calls", elig.singleCalls.Load()-beforeElig)
	}
	time.Sleep(100 * time.Millisecond)
	if flushes.Load() != 1 {
		t.Fatalf("expected 50 invalidations to coalesce into 1 trailing-edge flush, got %d", flushes.Load())
	}

	// 5. Server-side RBAC on POST /v1/merges (RoleMaintainer required) and POST /v1/policies/evaluate (RoleRead required) + JWKS endpoint.
	checker := &mapGateRBAC{
		roles: map[string]string{
			"usr_writer|acme/core": rbac.RoleWrite,
			"usr_maint|acme/core":  rbac.RoleMaintainer,
		},
	}
	handler := NewHandler(svc, WithRBACChecker(checker))

	// JWKS endpoint serves active Ed25519 key.
	jwksRec := httptest.NewRecorder()
	handler.ServeHTTP(jwksRec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
	if jwksRec.Code != http.StatusOK || !strings.Contains(jwksRec.Body.String(), `"EdDSA"`) {
		t.Fatalf("GET /.well-known/jwks.json = %d %s", jwksRec.Code, jwksRec.Body.String())
	}

	// RoleWrite rejected on POST /v1/merges (403 Forbidden).
	mergeBody, _ := json.Marshal(DecideAndLandInput{
		RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main", HeadOID: headOID,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/merges", bytes.NewReader(mergeBody))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(rbac.ActorHeaderName, "usr_writer")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RoleWrite POST /v1/merges = %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// Unauthenticated caller rejected on POST /v1/policies/evaluate (401 Unauthorized).
	evalBody, _ := json.Marshal(EvaluatePRPoliciesInput{
		RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main", BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 5,
	})
	req = httptest.NewRequest(http.MethodPost, "/v1/policies/evaluate", bytes.NewReader(evalBody))
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /v1/policies/evaluate = %d (%s), want 401", rec.Code, rec.Body.String())
	}
}

type mapGateRBAC struct {
	roles map[string]string
}

func (m *mapGateRBAC) CheckPermission(_ context.Context, _, principalID, repoID, minimumRole string) (bool, error) {
	return roleMeetsMinimum(m.roles[principalID+"|"+repoID], minimumRole), nil
}

func TestPerformanceBudgets_ADR0007_Section81(t *testing.T) {
	addr, _ := startFakeValkeyEvalServer(t)
	valkeyCache, err := NewValkeyEvalCache(ValkeyEvalCacheConfig{Addr: addr})
	if err != nil {
		t.Fatalf("NewValkeyEvalCache: %v", err)
	}
	t.Cleanup(func() { _ = valkeyCache.Close() })

	baseOID := "1111111111111111111111111111111111111111"
	headOID := "2222222222222222222222222222222222222222"
	specOID := "9999999999999999999999999999999999999999"

	store := NewMemoryStore()
	core := &spyCoreClient{headOID: baseOID, epoch: 1}
	elig := &spyLiveEligibility{
		byPR: map[string]*PREvaluationFacts{
			"pr_1": {
				PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID: "usr_author", ReviewStateRev: 1,
				Approvals: []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: headOID}},
			},
		},
	}
	checks := &spyCommitChecks{
		rev: 1,
		checks: map[string][]CommitCheckFact{
			headOID: {{CheckName: "ci/test", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPool: "protected", Conclusion: "success"}},
			specOID: {{CheckName: "ci/test", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPool: "gate", Conclusion: "success"}},
		},
	}
	principals := &staticPrincipalProvider{
		principals: map[string]PrincipalFact{"usr_maint": {PrincipalID: "usr_maint", ActorKind: "human", RepoRole: "maintainer"}},
	}

	svc := NewService(store,
		WithCoreClient(core),
		WithEvalCache(valkeyCache),
		WithLiveEligibilityProvider(elig),
		WithCommitChecksProvider(checks),
		WithPrincipalFactProvider(principals),
	)
	ctx := tenant.WithTenant(context.Background(), "acme")
	_, _ = svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeRepo, ScopeID: "acme/core", Name: "Main",
		TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
		RefSelector: RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "rr_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})},
			{ID: "rr_chk", RuleType: RuleRequiredStatusChecks, Params: mustJSON(t, RequiredStatusChecksParams{
				Checks: []RequiredStatusCheckBinding{{CheckName: "ci/test", AppID: RunSourceID, WorkflowSource: "target_branch", RunnerPoolClass: "trusted"}},
			})},
		},
	})

	// Prime cache.
	_, err = svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
		BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 1,
	})
	if err != nil {
		t.Fatalf("prime cache: %v", err)
	}

	const N = 100
	evalDurs := make([]time.Duration, N)
	beforeElig := elig.singleCalls.Load()
	for i := range N {
		start := time.Now()
		if _, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
			RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
			BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 1,
		}); err != nil {
			t.Fatalf("warm evaluate %d: %v", i, err)
		}
		evalDurs[i] = time.Since(start)
	}
	if elig.singleCalls.Load() != beforeElig {
		t.Fatalf("expected 0 Review RPCs across %d warm hits", N)
	}
	evalP50, evalP99 := percentile(evalDurs, 50), percentile(evalDurs, 99)
	t.Logf("evaluate warm hit (Valkey RESP2): p50=%v p99=%v (budget <5ms / <15ms)", evalP50, evalP99)
	if evalP50 >= 5*time.Millisecond || evalP99 >= 15*time.Millisecond {
		t.Fatalf("evaluate warm hit exceeded ADR-0007 §8.1 budget: p50=%v p99=%v", evalP50, evalP99)
	}

	queueDurs := make([]time.Duration, N)
	for i := range N {
		core.mu.Lock()
		core.headOID = baseOID
		core.mu.Unlock()
		start := time.Now()
		if _, err := svc.DecideAndLand(ctx, DecideAndLandInput{
			RepoID: "acme/core", PullRequestID: "pr_1", QueueEntryID: fmt.Sprintf("qe_%d", i),
			TargetRef: "refs/heads/main", HeadOID: headOID, ActorID: "usr_maint",
			IsQueueLand: true, SpeculativeBaseOID: baseOID, SpeculativeCommitOID: specOID,
		}); err != nil {
			t.Fatalf("queue DecideAndLand %d: %v", i, err)
		}
		queueDurs[i] = time.Since(start)
	}
	qP50, qP99 := percentile(queueDurs, 50), percentile(queueDurs, 99)
	t.Logf("DecideAndLand queue land (speculative reuse): p50=%v p99=%v (budget <25ms / <80ms)", qP50, qP99)
	if qP50 >= 25*time.Millisecond || qP99 >= 80*time.Millisecond {
		t.Fatalf("queue DecideAndLand exceeded ADR-0007 §8.1 budget: p50=%v p99=%v", qP50, qP99)
	}

	directDurs := make([]time.Duration, N)
	for i := range N {
		core.mu.Lock()
		core.headOID = baseOID
		core.mu.Unlock()
		start := time.Now()
		if _, err := svc.DecideAndLand(ctx, DecideAndLandInput{
			RepoID: "acme/core", PullRequestID: "pr_1",
			TargetRef: "refs/heads/main", HeadOID: headOID, ActorID: "usr_maint", MergeMethod: "squash",
		}); err != nil {
			t.Fatalf("direct DecideAndLand %d: %v", i, err)
		}
		directDurs[i] = time.Since(start)
	}
	dP50, dP99 := percentile(directDurs, 50), percentile(directDurs, 99)
	t.Logf("DecideAndLand direct merge: p50=%v p99=%v (budget <50ms / <150ms)", dP50, dP99)
	if dP50 >= 50*time.Millisecond || dP99 >= 150*time.Millisecond {
		t.Fatalf("direct DecideAndLand exceeded ADR-0007 §8.1 budget: p50=%v p99=%v", dP50, dP99)
	}
}

func percentile(durs []time.Duration, pct int) time.Duration {
	cp := append([]time.Duration(nil), durs...)
	slices.Sort(cp)
	idx := (len(cp)*pct + 99) / 100
	if idx <= 0 {
		idx = 1
	}
	if idx > len(cp) {
		idx = len(cp)
	}
	return cp[idx-1]
}

func BenchmarkEvaluatePRPolicies_WarmHit(b *testing.B) {
	baseOID := "1111111111111111111111111111111111111111"
	headOID := "2222222222222222222222222222222222222222"
	store := NewMemoryStore()
	elig := &spyLiveEligibility{
		byPR: map[string]*PREvaluationFacts{
			"pr_1": {
				PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID: "usr_author", ReviewStateRev: 1,
				Approvals: []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: headOID}},
			},
		},
	}
	svc := NewService(store,
		WithLiveEligibilityProvider(elig),
		WithPrincipalFactProvider(&staticPrincipalProvider{
			principals: map[string]PrincipalFact{"usr_maint": {PrincipalID: "usr_maint", ActorKind: "human", RepoRole: "maintainer"}},
		}),
	)
	ctx := tenant.WithTenant(context.Background(), "acme")
	_, _ = svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
		BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 1,
	})
	b.ResetTimer()
	for range b.N {
		if _, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
			RepoID: "acme/core", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
			BaseOID: baseOID, HeadOID: headOID, ReviewStateRev: 1,
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecideAndLand_QueueLandSpeculativeReuse(b *testing.B) {
	baseOID := "1111111111111111111111111111111111111111"
	headOID := "2222222222222222222222222222222222222222"
	specOID := "9999999999999999999999999999999999999999"
	store := NewMemoryStore()
	core := &spyCoreClient{headOID: baseOID, epoch: 1}
	elig := &spyLiveEligibility{
		byPR: map[string]*PREvaluationFacts{
			"pr_1": {
				PullRequestID: "pr_1", RepoID: "acme/core", BaseCommitOID: baseOID, HeadCommitOID: headOID,
				AuthorID: "usr_author", ReviewStateRev: 1,
				Approvals: []ApprovalFact{{ActorID: "usr_maint", ActorKind: "human", CommitOID: headOID}},
			},
		},
	}
	svc := NewService(store,
		WithCoreClient(core),
		WithLiveEligibilityProvider(elig),
		WithPrincipalFactProvider(&staticPrincipalProvider{
			principals: map[string]PrincipalFact{"usr_maint": {PrincipalID: "usr_maint", ActorKind: "human", RepoRole: "maintainer"}},
		}),
	)
	ctx := tenant.WithTenant(context.Background(), "acme")
	b.ResetTimer()
	for range b.N {
		core.mu.Lock()
		core.headOID = baseOID
		core.mu.Unlock()
		if _, err := svc.DecideAndLand(ctx, DecideAndLandInput{
			RepoID: "acme/core", PullRequestID: "pr_1", QueueEntryID: "qe_bench",
			TargetRef: "refs/heads/main", HeadOID: headOID, ActorID: "usr_maint",
			IsQueueLand: true, SpeculativeBaseOID: baseOID, SpeculativeCommitOID: specOID,
		}); err != nil {
			b.Fatal(err)
		}
	}
}
