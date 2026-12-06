package gate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
)

const (
	DefaultAuditMaxBatchSize  = 500
	DefaultAuditFlushInterval = 50 * time.Millisecond
	DefaultAuditLeaseTTL      = 15 * time.Second
	DefaultAuditMaxRetries    = 5
	DefaultAuditQueueSize     = 2048
)

// AuditAppenderConfig configures the asynchronous batched single-writer audit appender (ADR-0007 §4.3).
type AuditAppenderConfig struct {
	LeaseOwner     string
	LeaseTTL       time.Duration
	MaxBatchSize   int
	FlushInterval  time.Duration
	MaxRetries     int
	QueueSize      int
	ColdSink       ColdAuditSink
	Events         *GateEventPublisher
	OwnersResolver ScopeOwnersResolver
	Logger         *slog.Logger
	Now            func() time.Time
}

type evalWorkItem struct {
	record   *RuleEvaluationRecord
	onCommit func(error)
	flushCh  chan error
}

type configWorkItem struct {
	record   *RulesetAuditLogRecord
	onCommit func(error)
	flushCh  chan error
}

type evalChainWorker struct {
	key AuditChainKey
	ch  chan evalWorkItem
}

type configChainWorker struct {
	key AuditChainKey
	ch  chan configWorkItem
}

// AuditAppender is the asynchronous, batched, single-writer per-chain appender for
// gate.rule_evaluations (16 chains/repo) and gate.ruleset_audit_log (1 chain/scope).
// It never locks gate.audit_chain_heads on any request path, deduplicates batch candidates
// BEFORE computing SHA-256 chain links, re-links cleanly on retry conflict, and invokes
// per-message commit callbacks (JetStream ACK) ONLY AFTER the Postgres transaction commits.
type AuditAppender struct {
	store          AuditStore
	leaseOwner     string
	leaseTTL       time.Duration
	maxBatchSize   int
	flushInterval  time.Duration
	maxRetries     int
	queueSize      int
	coldSink       ColdAuditSink
	events         *GateEventPublisher
	ownersResolver ScopeOwnersResolver
	logger         *slog.Logger
	now            func() time.Time

	mu            sync.Mutex
	closed        bool
	runCtx        context.Context
	runCancel     context.CancelFunc
	evalWorkers   map[string]*evalChainWorker
	configWorkers map[string]*configChainWorker
	wg            sync.WaitGroup
}

var (
	_ TerminalAuditSink = (*AuditAppender)(nil)
	_ ConfigAuditSink   = (*AuditAppender)(nil)
)

// NewAuditAppender constructs an AuditAppender backed by store.
func NewAuditAppender(store AuditStore, cfg AuditAppenderConfig) *AuditAppender {
	owner := strings.TrimSpace(cfg.LeaseOwner)
	if owner == "" {
		raw, _ := id.NewID()
		owner = "appender_" + raw
	}
	leaseTTL := cfg.LeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = DefaultAuditLeaseTTL
	}
	maxBatch := cfg.MaxBatchSize
	if maxBatch <= 0 {
		maxBatch = DefaultAuditMaxBatchSize
	}
	flushInterval := cfg.FlushInterval
	if flushInterval <= 0 {
		flushInterval = DefaultAuditFlushInterval
	}
	maxRetries := cfg.MaxRetries
	if maxRetries <= 0 {
		maxRetries = DefaultAuditMaxRetries
	}
	queueSize := cfg.QueueSize
	if queueSize <= 0 {
		queueSize = DefaultAuditQueueSize
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	runCtx, runCancel := context.WithCancel(context.Background())

	return &AuditAppender{
		store:          store,
		leaseOwner:     owner,
		leaseTTL:       leaseTTL,
		maxBatchSize:   maxBatch,
		flushInterval:  flushInterval,
		maxRetries:     maxRetries,
		queueSize:      queueSize,
		coldSink:       cfg.ColdSink,
		events:         cfg.Events,
		ownersResolver: cfg.OwnersResolver,
		logger:         logger,
		now:            nowFn,
		runCtx:         runCtx,
		runCancel:      runCancel,
		evalWorkers:    make(map[string]*evalChainWorker),
		configWorkers:  make(map[string]*configChainWorker),
	}
}

// Close stops accepting new items, drains all buffered chain batches, and waits for workers to exit.
func (a *AuditAppender) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	for _, w := range a.evalWorkers {
		close(w.ch)
	}
	for _, w := range a.configWorkers {
		close(w.ch)
	}
	a.mu.Unlock()

	a.wg.Wait()
	a.runCancel()
}

// Flush forces every active chain worker to commit all currently queued items and waits for completion.
func (a *AuditAppender) Flush(ctx context.Context) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	evals := make([]*evalChainWorker, 0, len(a.evalWorkers))
	for _, w := range a.evalWorkers {
		evals = append(evals, w)
	}
	configs := make([]*configChainWorker, 0, len(a.configWorkers))
	for _, w := range a.configWorkers {
		configs = append(configs, w)
	}
	a.mu.Unlock()

	var firstErr error
	for _, w := range evals {
		ch := make(chan error, 1)
		select {
		case w.ch <- evalWorkItem{flushCh: ch}:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case err := <-ch:
			if err != nil && firstErr == nil {
				firstErr = err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, w := range configs {
		ch := make(chan error, 1)
		select {
		case w.ch <- configWorkItem{flushCh: ch}:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case err := <-ch:
			if err != nil && firstErr == nil {
				firstErr = err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return firstErr
}

// EnqueueRuleEvaluation schedules a terminal RuleEvaluationRecord onto its partitioned chain worker.
// onCommit (if non-nil) is invoked ONLY AFTER the batch Postgres transaction commits (or fails).
func (a *AuditAppender) EnqueueRuleEvaluation(ctx context.Context, record *RuleEvaluationRecord, onCommit func(error)) error {
	if record == nil {
		return fmt.Errorf("%w: nil RuleEvaluationRecord", ErrInvalidArgument)
	}
	if strings.TrimSpace(record.TenantID) == "" || strings.TrimSpace(record.RepoID) == "" {
		return fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	cp := cloneRuleEvaluation(record)
	if cp.ID == "" {
		raw, err := id.NewID()
		if err != nil {
			return err
		}
		cp.ID = "ev_" + raw
	}
	if cp.OccurredAt.IsZero() {
		cp.OccurredAt = a.now().UTC().Truncate(time.Microsecond)
	} else {
		cp.OccurredAt = cp.OccurredAt.UTC().Truncate(time.Microsecond)
	}
	cp.ChainPartition = ChainPartitionForEventID(cp.ID)

	chain := AuditChainKey{
		TenantID:       cp.TenantID,
		TableName:      AuditTableRuleEvaluations,
		ScopeType:      RulesetScopeRepo,
		ScopeID:        cp.RepoID,
		ChainPartition: cp.ChainPartition,
	}
	w, err := a.getOrStartEvalWorker(chain)
	if err != nil {
		return err
	}

	select {
	case w.ch <- evalWorkItem{record: cp, onCommit: onCommit}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// EnqueueConfigMutation schedules a RulesetAuditLogRecord onto its scope's single-writer chain worker.
func (a *AuditAppender) EnqueueConfigMutation(ctx context.Context, record *RulesetAuditLogRecord, onCommit func(error)) error {
	if record == nil {
		return fmt.Errorf("%w: nil RulesetAuditLogRecord", ErrInvalidArgument)
	}
	if strings.TrimSpace(record.TenantID) == "" || strings.TrimSpace(record.ScopeID) == "" {
		return fmt.Errorf("%w: tenant_id and scope_id are required", ErrInvalidArgument)
	}
	cp := cloneRulesetAuditLog(record)
	if cp.ID == "" {
		raw, err := id.NewID()
		if err != nil {
			return err
		}
		cp.ID = "ral_" + raw
	}
	if cp.OccurredAt.IsZero() {
		cp.OccurredAt = a.now().UTC().Truncate(time.Microsecond)
	} else {
		cp.OccurredAt = cp.OccurredAt.UTC().Truncate(time.Microsecond)
	}

	chain := AuditChainKey{
		TenantID:       cp.TenantID,
		TableName:      AuditTableRulesetAuditLog,
		ScopeType:      cp.ScopeType,
		ScopeID:        cp.ScopeID,
		ChainPartition: 0,
	}
	w, err := a.getOrStartConfigWorker(chain)
	if err != nil {
		return err
	}

	select {
	case w.ch <- configWorkItem{record: cp, onCommit: onCommit}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// EnqueueHookVerdict routes a Core HookVerdictRecord to either the cold audit sink (routine passes
// on unprotected refs unless root org sets audit_all_passed_pushes: true) or the chained appender.
// onCommit is invoked ONLY AFTER the cold sink write or Postgres batch transaction commits.
func (a *AuditAppender) EnqueueHookVerdict(ctx context.Context, verdict HookVerdictRecord, rootOrgID string, onCommit func(error)) error {
	rawID, err := id.NewID()
	if err != nil {
		return err
	}
	record, err := HookVerdictToRuleEvaluation(verdict, "ev_"+rawID)
	if err != nil {
		return err
	}

	if IsRoutineUnprotectedPass(verdict) {
		auditAll := false
		checkOrgID := strings.TrimSpace(rootOrgID)
		if checkOrgID == "" {
			checkOrgID = strings.TrimSpace(verdict.OrgID)
		}
		if checkOrgID != "" && a.store != nil {
			if pol, polErr := a.store.GetAuditRetentionPolicy(ctx, record.TenantID, RulesetScopeOrg, checkOrgID); polErr == nil && pol != nil {
				auditAll = pol.AuditAllPassedPushes
			}
		}
		if !auditAll {
			var writeErr error
			if a.coldSink != nil {
				writeErr = a.coldSink.WriteRoutinePass(ctx, record)
			}
			if onCommit != nil {
				onCommit(writeErr)
			}
			return writeErr
		}
	}

	return a.EnqueueRuleEvaluation(ctx, record, onCommit)
}

// RecordLandedMerge implements TerminalAuditSink: asynchronously enqueues LANDED merge decisions
// without locking gate.audit_chain_heads on the DecideAndLand request path.
func (a *AuditAppender) RecordLandedMerge(ctx context.Context, decision *MergeDecision, outcome *RulesetEvaluationOutcome) {
	if decision == nil || decision.Status != MergeDecisionLanded {
		return
	}
	rawID, err := id.NewID()
	if err != nil {
		a.logger.ErrorContext(ctx, "failed to generate audit event id for landed merge", "decision_id", decision.ID, "err", err)
		return
	}
	rec, err := MergeDecisionToRuleEvaluation(decision, outcome, "ev_"+rawID)
	if err != nil {
		a.logger.ErrorContext(ctx, "failed to convert landed merge to audit record", "decision_id", decision.ID, "err", err)
		return
	}
	tenantID := decision.TenantID
	decID := decision.ID
	if err := a.EnqueueRuleEvaluation(ctx, rec, func(commitErr error) {
		if commitErr != nil {
			a.logger.Error("failed to commit landed merge audit record", "tenant_id", tenantID, "decision_id", decID, "err", commitErr)
			return
		}
		_ = a.store.MarkMergeDecisionsAuditChained(a.runCtx, tenantID, []string{decID}, a.now())
	}); err != nil {
		a.logger.ErrorContext(ctx, "failed to enqueue landed merge audit record", "decision_id", decision.ID, "err", err)
	}
}

// RecordConfigMutation implements ConfigAuditSink: asynchronously enqueues policy-relevant
// configuration mutations without locking gate.audit_chain_heads on the CRUD path.
func (a *AuditAppender) RecordConfigMutation(ctx context.Context, record *RulesetAuditLogRecord) {
	if record == nil {
		return
	}
	if err := a.EnqueueConfigMutation(ctx, record, nil); err != nil {
		a.logger.ErrorContext(ctx, "failed to enqueue config audit record", "action", record.Action, "scope_id", record.ScopeID, "err", err)
	}
}

// DrainUnchainedLandedDecisions reconciles LANDED gate.merge_decisions rows whose async audit
// enqueue was interrupted (e.g., pod crash between step 6 and step 7 of DecideAndLand).
func (a *AuditAppender) DrainUnchainedLandedDecisions(ctx context.Context, tenantID string, limit int) (int, error) {
	decisions, err := a.store.ListUnchainedLandedDecisions(ctx, tenantID, limit)
	if err != nil {
		return 0, err
	}
	enqueued := 0
	for _, d := range decisions {
		if d == nil || d.Status != MergeDecisionLanded {
			continue
		}
		a.RecordLandedMerge(ctx, d, nil)
		enqueued++
	}
	return enqueued, nil
}

// ReconcileRefUpdated reconciles a Core ref.updated event carrying decision_id by looking up
// the LANDED merge decision and enqueueing it to the audit appender (idempotent via pre-hash dedup).
func (a *AuditAppender) ReconcileRefUpdated(ctx context.Context, store Store, evt CoreRefUpdatedEvent) error {
	if strings.TrimSpace(evt.DecisionID) == "" || store == nil {
		return nil
	}
	dec, err := store.GetMergeDecision(ctx, evt.TenantID, evt.DecisionID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if dec.Status != MergeDecisionLanded {
		return nil
	}
	a.RecordLandedMerge(ctx, dec, nil)
	return nil
}

func (a *AuditAppender) getOrStartEvalWorker(chain AuditChainKey) (*evalChainWorker, error) {
	workerKey := entityKey(chain.TenantID, chain.ChainID())
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, fmt.Errorf("audit appender is closed")
	}
	if w, ok := a.evalWorkers[workerKey]; ok {
		return w, nil
	}
	w := &evalChainWorker{
		key: chain,
		ch:  make(chan evalWorkItem, a.queueSize),
	}
	a.evalWorkers[workerKey] = w
	a.wg.Add(1)
	go a.runEvalWorker(w)
	return w, nil
}

func (a *AuditAppender) getOrStartConfigWorker(chain AuditChainKey) (*configChainWorker, error) {
	workerKey := entityKey(chain.TenantID, chain.ChainID())
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, fmt.Errorf("audit appender is closed")
	}
	if w, ok := a.configWorkers[workerKey]; ok {
		return w, nil
	}
	w := &configChainWorker{
		key: chain,
		ch:  make(chan configWorkItem, a.queueSize),
	}
	a.configWorkers[workerKey] = w
	a.wg.Add(1)
	go a.runConfigWorker(w)
	return w, nil
}

func (a *AuditAppender) runEvalWorker(w *evalChainWorker) {
	defer a.wg.Done()

	var (
		batch      []evalWorkItem
		leaseToken int64
		leaseExp   time.Time
		timer      *time.Timer
		timerCh    <-chan time.Time
	)

	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}

	flush := func() error {
		stopTimer()
		if len(batch) == 0 {
			return nil
		}
		err := a.commitEvalBatchWithRetry(w.key, &leaseToken, &leaseExp, batch)
		for _, item := range batch {
			if item.onCommit != nil {
				item.onCommit(err)
			}
		}
		batch = batch[:0]
		return err
	}

	for {
		select {
		case item, ok := <-w.ch:
			if !ok {
				_ = flush()
				return
			}
			if item.flushCh != nil {
				item.flushCh <- flush()
				continue
			}
			batch = append(batch, item)
			if len(batch) == 1 {
				timer = time.NewTimer(a.flushInterval)
				timerCh = timer.C
			}
			if len(batch) >= a.maxBatchSize {
				_ = flush()
			}
		case <-timerCh:
			_ = flush()
		}
	}
}

func (a *AuditAppender) commitEvalBatchWithRetry(chain AuditChainKey, leaseToken *int64, leaseExp *time.Time, batch []evalWorkItem) error {
	candidates := make([]*RuleEvaluationRecord, len(batch))
	for i, item := range batch {
		candidates[i] = item.record
	}

	var lastErr error
	for attempt := 0; attempt < a.maxRetries; attempt++ {
		now := a.now()
		if *leaseToken == 0 || !leaseExp.After(now.Add(a.leaseTTL/3)) {
			head, err := a.store.AcquireAuditChainLease(a.runCtx, AcquireChainLeaseRequest{
				Chain:      chain,
				LeaseOwner: a.leaseOwner,
				LeaseTTL:   a.leaseTTL,
				Now:        now,
			})
			if err != nil {
				lastErr = err
				if errors.Is(err, ErrAuditLeaseConflict) {
					continue
				}
				return err
			}
			*leaseToken = head.LeaseToken
			if head.LeaseExpiresAt != nil {
				*leaseExp = *head.LeaseExpiresAt
			}
		}

		var committed []*RuleEvaluationRecord
		_, err := a.store.CommitRuleEvaluationBatch(
			a.runCtx,
			chain,
			a.leaseOwner,
			*leaseToken,
			candidates,
			func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error) {
				linked, linkErr := LinkRuleEvaluationBatch(head, newCandidates)
				if linkErr != nil {
					return nil, linkErr
				}
				committed = linked
				return linked, nil
			},
		)
		if err == nil {
			a.emitCommittedEvalEvents(committed)
			return nil
		}
		lastErr = err
		if errors.Is(err, ErrAuditLeaseConflict) {
			// Force lease refresh and re-link against updated head on next attempt.
			*leaseToken = 0
			continue
		}
		return err
	}
	return fmt.Errorf("commit eval batch after %d attempts: %w", a.maxRetries, lastErr)
}

func (a *AuditAppender) emitCommittedEvalEvents(records []*RuleEvaluationRecord) {
	if a.events == nil || len(records) == 0 {
		return
	}
	for _, rec := range records {
		if rec == nil {
			continue
		}
		evalPayload := buildRuleEvaluatedPayload(rec)
		if err := a.events.Publish(a.runCtx, EventRuleEvaluated, "evt_eval_"+rec.ID, rec.TenantID, rec.RepoID, rec.ActorID, evalPayload); err != nil {
			a.logger.Warn("failed to publish rule.evaluated event", "tenant_id", rec.TenantID, "eval_id", rec.ID, "err", err)
		}

		bypassed, exempted := extractBypassAndExemptSummaries(rec)
		if rec.BypassUsed || rec.EnforcedResult == AuditEnforcedBypassed || len(bypassed) > 0 {
			var owners []string
			if a.ownersResolver != nil {
				owners = a.ownersResolver(a.runCtx, rec.TenantID, RulesetScopeRepo, rec.RepoID)
			}
			bypassPayload := buildRuleBypassedPayload(rec, bypassed, owners)
			if err := a.events.Publish(a.runCtx, EventRuleBypassed, "evt_bypass_"+rec.ID, rec.TenantID, rec.RepoID, rec.ActorID, bypassPayload); err != nil {
				a.logger.Warn("failed to publish rule.bypassed event", "tenant_id", rec.TenantID, "eval_id", rec.ID, "err", err)
			}
		}
		if rec.ExemptUsed || rec.EnforcedResult == AuditEnforcedExempt || len(exempted) > 0 {
			var owners []string
			if a.ownersResolver != nil {
				owners = a.ownersResolver(a.runCtx, rec.TenantID, RulesetScopeRepo, rec.RepoID)
			}
			exemptPayload := buildRuleExemptedPayload(rec, exempted, owners)
			if err := a.events.Publish(a.runCtx, EventRuleExempted, "evt_exempt_"+rec.ID, rec.TenantID, rec.RepoID, rec.ActorID, exemptPayload); err != nil {
				a.logger.Warn("failed to publish rule.exempted event", "tenant_id", rec.TenantID, "eval_id", rec.ID, "err", err)
			}
		}
	}
}

func (a *AuditAppender) runConfigWorker(w *configChainWorker) {
	defer a.wg.Done()

	var (
		batch      []configWorkItem
		leaseToken int64
		leaseExp   time.Time
		timer      *time.Timer
		timerCh    <-chan time.Time
	)

	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}

	flush := func() error {
		stopTimer()
		if len(batch) == 0 {
			return nil
		}
		err := a.commitConfigBatchWithRetry(w.key, &leaseToken, &leaseExp, batch)
		for _, item := range batch {
			if item.onCommit != nil {
				item.onCommit(err)
			}
		}
		batch = batch[:0]
		return err
	}

	for {
		select {
		case item, ok := <-w.ch:
			if !ok {
				_ = flush()
				return
			}
			if item.flushCh != nil {
				item.flushCh <- flush()
				continue
			}
			batch = append(batch, item)
			if len(batch) == 1 {
				timer = time.NewTimer(a.flushInterval)
				timerCh = timer.C
			}
			if len(batch) >= a.maxBatchSize {
				_ = flush()
			}
		case <-timerCh:
			_ = flush()
		}
	}
}

func (a *AuditAppender) commitConfigBatchWithRetry(chain AuditChainKey, leaseToken *int64, leaseExp *time.Time, batch []configWorkItem) error {
	candidates := make([]*RulesetAuditLogRecord, len(batch))
	for i, item := range batch {
		candidates[i] = item.record
	}

	var lastErr error
	for attempt := 0; attempt < a.maxRetries; attempt++ {
		now := a.now()
		if *leaseToken == 0 || !leaseExp.After(now.Add(a.leaseTTL/3)) {
			head, err := a.store.AcquireAuditChainLease(a.runCtx, AcquireChainLeaseRequest{
				Chain:      chain,
				LeaseOwner: a.leaseOwner,
				LeaseTTL:   a.leaseTTL,
				Now:        now,
			})
			if err != nil {
				lastErr = err
				if errors.Is(err, ErrAuditLeaseConflict) {
					continue
				}
				return err
			}
			*leaseToken = head.LeaseToken
			if head.LeaseExpiresAt != nil {
				*leaseExp = *head.LeaseExpiresAt
			}
		}

		_, err := a.store.CommitRulesetAuditLogBatch(
			a.runCtx,
			chain,
			a.leaseOwner,
			*leaseToken,
			candidates,
			LinkRulesetAuditLogBatch,
		)
		if err == nil {
			return nil
		}
		lastErr = err
		if errors.Is(err, ErrAuditLeaseConflict) {
			*leaseToken = 0
			continue
		}
		return err
	}
	return fmt.Errorf("commit config audit batch after %d attempts: %w", a.maxRetries, lastErr)
}
