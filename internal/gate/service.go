package gate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// EnqueuePRInput enqueues a single PR or stacked PR group into a branch merge queue.
type EnqueuePRInput struct {
	RepoID                string              `json:"repo_id"`
	TargetBranch          string              `json:"target_branch"`
	TargetRef             string              `json:"target_ref,omitempty"`
	PullRequestID         string              `json:"pull_request_id"`
	HeadCommitOID         string              `json:"head_commit_oid"`
	TreeOID               string              `json:"tree_oid,omitempty"`
	StackID               string              `json:"stack_id,omitempty"`
	StackMergeMode        StackMergeMode      `json:"stack_merge_mode,omitempty"`
	StackItems            []StackItem         `json:"stack_items,omitempty"`
	Priority              QueuePriority       `json:"priority,omitempty"`
	EnqueuedBy            string              `json:"enqueued_by"`
	ActorID               string              `json:"actor_id,omitempty"`
	Eligibility           EligibilitySnapshot `json:"eligibility"`
	BypassRuleIDs         []string            `json:"bypass_rule_ids,omitempty"`
	BypassAllFailing      bool                `json:"bypass_all_failing,omitempty"`
	AcknowledgedRuleIDs   []string            `json:"acknowledged_rule_ids,omitempty"`
	BypassReason          string              `json:"bypass_reason,omitempty"`
	EvaluatedPolicyDigest string              `json:"evaluated_policy_digest,omitempty"`
}

// EvictEntryInput removes a queued or testing entry and triggers downstream speculative rebuilds.
type EvictEntryInput struct {
	QueueEntryID string         `json:"queue_entry_id"`
	Reason       EvictionReason `json:"reason"`
	ActorID      string         `json:"actor_id,omitempty"`
}

// RecordVerdictInput submits a CI check verdict bound to the canonical 6-tuple.
type RecordVerdictInput struct {
	RepoID            string            `json:"repo_id"`
	QueueEntryID      string            `json:"queue_entry_id"`
	BatchRunID        string            `json:"batch_run_id"`
	CommitOID         string            `json:"commit_oid"`
	TreeOID           string            `json:"tree_oid"`
	PolicyVersion     string            `json:"policy_version"`
	AppID             string            `json:"app_id"`
	Source            string            `json:"source"`
	RunnerPool        string            `json:"runner_pool"`
	CheckName         string            `json:"check_name"`
	Conclusion        VerdictConclusion `json:"conclusion"`
	ReusedFromTreeOID bool              `json:"reused_from_tree_oid"`
}

// RecordVerdictResult reports whether a verdict was accepted and any queue action taken.
type RecordVerdictResult struct {
	Accepted        bool              `json:"accepted"`
	RejectionReason string            `json:"rejection_reason,omitempty"`
	Verdict         *GateVerdict      `json:"verdict,omitempty"`
	Action          string            `json:"action"` // recorded | merged | evicted | requeued | queue_paused
	MergedEntryIDs  []string          `json:"merged_entry_ids,omitempty"`
	MergedPRIDs     []string          `json:"merged_pr_ids,omitempty"`
	RetargetedPRID  string            `json:"retargeted_pr_id,omitempty"`
	NewBaseRef      string            `json:"new_base_ref,omitempty"`
	MergedCommitOID string            `json:"merged_commit_oid,omitempty"`
	FastForward     bool              `json:"fast_forward,omitempty"`
	Conclusion      VerdictConclusion `json:"conclusion,omitempty"`
}

// ServiceOption customizes a Gate Service instance (GoF functional options).
type ServiceOption func(*Service)

// WithCoreClient injects a CoreClient seam.
func WithCoreClient(c CoreClient) ServiceOption {
	return func(s *Service) { s.core = c }
}

// WithRunClient injects a RunClient seam.
func WithRunClient(c RunClient) ServiceOption {
	return func(s *Service) { s.run = c }
}

// WithReviewClient injects a ReviewClient seam for BOTTOM_UP_CASCADE retargeting.
// If c also implements EligibilityProvider or LiveEligibilityProvider, those are wired too.
func WithReviewClient(c ReviewClient) ServiceOption {
	return func(s *Service) {
		s.review = c
		if ep, ok := c.(EligibilityProvider); ok && s.eligibility == nil {
			s.eligibility = ep
		}
		if lp, ok := c.(LiveEligibilityProvider); ok && s.liveEligibility == nil {
			s.liveEligibility = lp
		}
		if cp, ok := c.(PRContentProvider); ok && s.prContent == nil {
			s.prContent = cp
		}
	}
}

// WithEligibilityProvider injects an authoritative server-side EligibilityProvider (e.g. HTTPReviewClient).
func WithEligibilityProvider(p EligibilityProvider) ServiceOption {
	return func(s *Service) {
		s.eligibility = p
		if lp, ok := p.(LiveEligibilityProvider); ok && s.liveEligibility == nil {
			s.liveEligibility = lp
		}
		if cp, ok := p.(PRContentProvider); ok && s.prContent == nil {
			s.prContent = cp
		}
	}
}

// WithLiveEligibilityProvider injects an authoritative ADR-0007 single+batch PR eligibility provider.
func WithLiveEligibilityProvider(p LiveEligibilityProvider) ServiceOption {
	return func(s *Service) { s.liveEligibility = p }
}

// WithPRContentProvider injects a provider fetching PR effective new objects and commits
// for Push content and A4 metadata/signature rule evaluation (ADR-0007 §2.1 A4, §2.3).
func WithPRContentProvider(p PRContentProvider) ServiceOption {
	return func(s *Service) { s.prContent = p }
}

// WithCommitChecksProvider injects a Run check provenance provider (GET /v1/repos/{repo}/commits/{oid}/checks).
func WithCommitChecksProvider(p CommitChecksProvider) ServiceOption {
	return func(s *Service) { s.commitChecks = p }
}

// WithPrincipalFactProvider injects a server-side principal role/team/kind resolver from stravin-auth.
func WithPrincipalFactProvider(p PrincipalFactProvider) ServiceOption {
	return func(s *Service) { s.principalFacts = p }
}

// WithEvalCache injects a viewer-independent evaluation cache (Valkey or in-memory).
func WithEvalCache(c EvalCacheStore) ServiceOption {
	return func(s *Service) { s.evalCache = c }
}

// WithEvalCoalesceWindow overrides the 250-500ms trailing-edge invalidation coalescing window.
func WithEvalCoalesceWindow(d time.Duration) ServiceOption {
	return func(s *Service) { s.evalCoalescer = NewEvalCoalescer(d) }
}

// WithJWKSManager injects a Gate JWKSManager for minting short-lived Gate Merge Tokens.
func WithJWKSManager(m *JWKSManager) ServiceOption {
	return func(s *Service) { s.jwks = m }
}

// WithTerminalAuditSink injects an asynchronous terminal audit sink invoked only on LANDED merges.
func WithTerminalAuditSink(sink TerminalAuditSink) ServiceOption {
	return func(s *Service) { s.auditSink = sink }
}

// WithConfigAuditSink injects an asynchronous config audit sink for policy-relevant mutations.
func WithConfigAuditSink(sink ConfigAuditSink) ServiceOption {
	return func(s *Service) { s.configAuditSink = sink }
}

// WithScopeOwnersResolver injects a resolver returning scope owner/admin principal IDs for high-priority alerts.
func WithScopeOwnersResolver(r ScopeOwnersResolver) ServiceOption {
	return func(s *Service) { s.ownersResolver = r }
}

// WithPreLandHeadCheck injects an optional pre-land head_oid re-check hook (used for deterministic concurrency testing).
func WithPreLandHeadCheck(fn func(ctx context.Context, tenantID, repoID string, items []BatchEligibilityRequestItem) (bool, error)) ServiceOption {
	return func(s *Service) { s.preLandHeadCheck = fn }
}

// WithOrchestrator injects a custom QueueOrchestrator.
func WithOrchestrator(o QueueOrchestrator) ServiceOption {
	return func(s *Service) { s.orch = o }
}

// WithEventPublisher injects a pkg/events.Publisher for STRAVIN_GATE JetStream events.
func WithEventPublisher(p events.Publisher) ServiceOption {
	return func(s *Service) { s.events = NewGateEventPublisher(p) }
}

// WithClock overrides the clock for deterministic testing.
func WithClock(now func() time.Time) ServiceOption {
	return func(s *Service) { s.now = now }
}

// WithRepoDirectory injects a RepoDirectory for hierarchical org/repo ruleset resolution.
func WithRepoDirectory(d RepoDirectory) ServiceOption {
	return func(s *Service) { s.repoDir = d }
}

// WithScopeAuthorizer injects a server-side ScopeAuthorizer for ruleset impact and scope checks.
func WithScopeAuthorizer(a ScopeAuthorizer) ServiceOption {
	return func(s *Service) { s.scopeAuth = a }
}

// WithAuditVerifier injects an AuditVerifier for full-genesis verification on compliance exports (ADR-0007 §4.3).
func WithAuditVerifier(v *AuditVerifier) ServiceOption {
	return func(s *Service) { s.auditVerifier = v }
}

// WithPolicyPublisher injects a PolicyPublisher for signing and publishing per-scope PolicyData to Core.
func WithPolicyPublisher(p *PolicyPublisher) ServiceOption {
	return func(s *Service) { s.policyPublisher = p }
}

// WithCutoverOrchestrator injects a CutoverOrchestrator for per-repo cutover from legacy Wasm hooks.
func WithCutoverOrchestrator(c *CutoverOrchestrator) ServiceOption {
	return func(s *Service) { s.cutover = c }
}

// WithBypassEnabled controls the rulesets.bypass_enabled feature flag (default disabled per ADR-0007 / roadmap Phase 5).
func WithBypassEnabled(enabled bool) ServiceOption {
	return func(s *Service) { s.bypassEnabled = enabled }
}

// WithTeamDirectory injects a TeamDirectory for team ownership validation on bypass actors (ADR-0007 §3.1).
func WithTeamDirectory(d TeamDirectory) ServiceOption {
	return func(s *Service) { s.teamDir = d }
}

// WithCodeOwnersHealthChecker injects an optional checker for CODEOWNERS_GROUP_UNSATISFIABLE warnings
// on GET /v1/repos/{repo_id}/rulesets/effective.
func WithCodeOwnersHealthChecker(c CodeOwnersHealthChecker) ServiceOption {
	return func(s *Service) { s.codeOwnersHealth = c }
}

type queuePauseState struct {
	paused bool
	reason string
}

// Service implements stravin-gate's branch protection policy engine, Temporal speculative merge queue,
// stacked PR merge execution, and ADR-0002 security invariants.
type Service struct {
	store            Store
	core             CoreClient
	run              RunClient
	review           ReviewClient
	eligibility      EligibilityProvider
	liveEligibility  LiveEligibilityProvider
	prContent        PRContentProvider
	commitChecks     CommitChecksProvider
	principalFacts   PrincipalFactProvider
	evalCache        EvalCacheStore
	evalCoalescer    *EvalCoalescer
	jwks             *JWKSManager
	auditSink        TerminalAuditSink
	configAuditSink  ConfigAuditSink
	ownersResolver   ScopeOwnersResolver
	preLandHeadCheck func(ctx context.Context, tenantID, repoID string, items []BatchEligibilityRequestItem) (bool, error)
	orch             QueueOrchestrator
	events           *GateEventPublisher
	evaluator        PolicyEvaluator
	repoDir          RepoDirectory
	scopeAuth        ScopeAuthorizer
	auditVerifier    *AuditVerifier
	policyPublisher  *PolicyPublisher
	cutover          *CutoverOrchestrator
	teamDir          TeamDirectory
	codeOwnersHealth CodeOwnersHealthChecker
	legacyTagRules   LegacyTagRuleStore
	bypassEnabled    bool
	now              func() time.Time

	mu     sync.Mutex
	paused map[string]queuePauseState // key: tenant|repo|branch
}

// BypassEnabled reports whether the rulesets.bypass_enabled feature flag is active.
func (s *Service) BypassEnabled() bool {
	return s != nil && s.bypassEnabled
}

// JWKS returns the service's Gate Merge Token JWKSManager.
func (s *Service) JWKS() *JWKSManager {
	if s == nil {
		return nil
	}
	return s.jwks
}

// HasEligibilityProvider reports whether an authoritative server-side eligibility provider is configured.
func (s *Service) HasEligibilityProvider() bool {
	return s != nil && (s.eligibility != nil || s.liveEligibility != nil)
}

// NewService constructs a Gate Service with clean dependency defaults.
func NewService(store Store, opts ...ServiceOption) *Service {
	s := &Service{
		store:  store,
		core:   NewLocalCoreClient(),
		run:    NewLocalRunClient(),
		now:    func() time.Time { return time.Now().UTC() },
		paused: make(map[string]queuePauseState),
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.evalCache == nil {
		s.evalCache = NewMemoryEvalCache(s.now)
	}
	if s.evalCoalescer == nil {
		s.evalCoalescer = NewEvalCoalescer(DefaultCoalesceWindow)
	}
	if s.jwks == nil {
		mgr, _ := NewJWKSManager(MergeTokenIssuer, 3, s.now)
		s.jwks = mgr
	}
	if s.orch == nil {
		s.orch = NewTemporalQueueOrchestrator(s.core, s.run)
	}
	return s
}

func (s *Service) pauseKey(tenantID, repoID, branch string) string {
	return tenantID + "\x00" + repoID + "\x00" + NormalizeBranchName(branch)
}

func (s *Service) isQueuePaused(tenantID, repoID, branch string) (bool, string) {
	ps := s.paused[s.pauseKey(tenantID, repoID, branch)]
	return ps.paused, ps.reason
}

// SetBranchPolicy upserts a branch protection policy for (tenant_id, repo_id, branch_pattern).
func (s *Service) SetBranchPolicy(ctx context.Context, in SetBranchPolicyInput) (*BranchPolicy, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	allowReuse := true
	if in.AllowTreeOIDReuse != nil {
		allowReuse = *in.AllowTreeOIDReuse
	}
	mqEnabled := true
	if in.MergeQueueEnabled != nil {
		mqEnabled = *in.MergeQueueEnabled
	}

	policyID := ""
	createdAt := now
	if existing, getErr := s.store.GetBranchPolicy(ctx, tenantID, strings.TrimSpace(in.RepoID), NormalizeBranchName(in.BranchPattern)); getErr == nil {
		policyID = existing.ID
		createdAt = existing.CreatedAt
	} else {
		policyID, err = id.NewID()
		if err != nil {
			return nil, err
		}
	}

	policy := &BranchPolicy{
		ID:                    policyID,
		TenantID:              tenantID,
		RepoID:                in.RepoID,
		BranchPattern:         in.BranchPattern,
		RequireSignedCommits:  in.RequireSignedCommits,
		RequireLinearHistory:  in.RequireLinearHistory,
		RequiredApprovals:     in.RequiredApprovals,
		RequiredChecks:        in.RequiredChecks,
		AllowedAppIDs:         in.AllowedAppIDs,
		AllowTreeOIDReuse:     allowReuse,
		MergeQueueEnabled:     mqEnabled,
		DefaultStackMergeMode: in.DefaultStackMergeMode,
		MaxBatchSize:          in.MaxBatchSize,
		TimeoutSeconds:        in.TimeoutSeconds,
		MaxInfraRetries:       in.MaxInfraRetries,
		DisallowDeletion:      in.DisallowDeletion,
		DisallowForcePush:     in.DisallowForcePush,
		RequireCodeowners:     in.RequireCodeowners,
		CreatedAt:             createdAt,
		UpdatedAt:             now,
	}
	if err := NormalizeAndValidatePolicy(policy); err != nil {
		return nil, err
	}
	if err := s.store.UpsertBranchPolicy(ctx, policy); err != nil {
		return nil, err
	}
	if err := s.syncBranchPolicyToRuleset(ctx, policy); err != nil {
		return nil, err
	}
	return policy, nil
}

// GetBranchPolicy returns the matching branch protection policy for (tenant_id, repo_id, branch).
func (s *Service) GetBranchPolicy(ctx context.Context, repoID, branch string) (*BranchPolicy, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID = strings.TrimSpace(repoID)
	normBranch := NormalizeBranchName(branch)
	if repoID == "" || normBranch == "" {
		return nil, fmt.Errorf("%w: repo_id and branch_pattern are required", ErrInvalidArgument)
	}
	if p, getErr := s.store.GetBranchPolicy(ctx, tenantID, repoID, normBranch); getErr == nil {
		return p, nil
	}
	all, err := s.store.ListBranchPolicies(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}
	if matched := SelectMatchingPolicy(all, normBranch); matched != nil {
		return matched, nil
	}
	return nil, ErrNotFound
}

// ListBranchPolicies lists all branch policies for (tenant_id, repo_id).
func (s *Service) ListBranchPolicies(ctx context.Context, repoID string) ([]*BranchPolicy, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListBranchPolicies(ctx, tenantID, strings.TrimSpace(repoID))
}

// EvaluatePolicy evaluates a PR eligibility snapshot and optional verdicts against the active branch policy.
func (s *Service) EvaluatePolicy(ctx context.Context, in EvaluatePolicyInput) (*PolicyEvaluationResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	policy, err := s.GetBranchPolicy(ctx, in.RepoID, in.TargetBranch)
	if err != nil {
		return nil, err
	}
	res := s.evaluator.Evaluate(policy, tenantID, in.CommitOID, in.TreeOID, in.Eligibility, in.Verdicts, in.RequireChecks)
	return &res, nil
}

// EnqueuePR validates eligibility, inserts the PR (or stack) in priority/FIFO order, and plans speculative batches.
func (s *Service) EnqueuePR(ctx context.Context, in EnqueuePRInput) (*MergeQueueEntry, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	repoID := strings.TrimSpace(in.RepoID)
	rawTarget := strings.TrimSpace(in.TargetBranch)
	if rawTarget == "" {
		rawTarget = strings.TrimSpace(in.TargetRef)
	}
	targetBranch := NormalizeBranchName(rawTarget)
	if repoID == "" || targetBranch == "" {
		return nil, fmt.Errorf("%w: repo_id and target_branch are required", ErrInvalidArgument)
	}
	if strings.TrimSpace(in.EnqueuedBy) == "" {
		in.EnqueuedBy = strings.TrimSpace(in.ActorID)
	}
	if strings.TrimSpace(in.EnqueuedBy) == "" {
		in.EnqueuedBy = actorIDFromContext(ctx)
	}

	priority := QueuePriority(strings.ToLower(strings.TrimSpace(string(in.Priority))))
	if priority == "" {
		priority = PriorityNormal
	}
	if priority.Rank() == 0 {
		return nil, fmt.Errorf("%w: invalid priority %q", ErrInvalidArgument, in.Priority)
	}

	// Bypass & Enqueue (ADR-0007 §3.5): validate scoped per-rule bypass against live facts & digest
	// while keeping speculative CI running on the merge queue's gate pool.
	var (
		enqueueBypass          *BypassEvalOutcome
		enqueueRulesetVersions []RulesetVersionSnapshot
	)
	if len(in.BypassRuleIDs) > 0 || in.BypassAllFailing {
		var bErr error
		enqueueBypass, enqueueRulesetVersions, bErr = s.validateBypassAndEnqueue(ctx, tenantID, repoID, targetBranch, in)
		if bErr != nil {
			return nil, bErr
		}
	}

	if s.eligibility != nil {
		if err := s.populateAuthoritativeEligibility(ctx, tenantID, repoID, targetBranch, &in); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if paused, reason := s.isQueuePaused(tenantID, repoID, targetBranch); paused {
		return nil, fmt.Errorf("%w: %s", ErrQueuePaused, reason)
	}

	policy, err := s.resolvePolicyLocked(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return nil, err
	}
	if !policy.MergeQueueEnabled {
		return nil, fmt.Errorf("%w: merge queue is disabled for %s", ErrInvalidState, targetBranch)
	}

	mode := in.StackMergeMode
	if mode == "" {
		mode = policy.DefaultStackMergeMode
	}
	if mode != StackMergeModeFullStackAtomic && mode != StackMergeModeBottomUpCascade {
		return nil, fmt.Errorf("%w: invalid stack_merge_mode %q", ErrInvalidArgument, mode)
	}

	// Validate single PR or stacked items and policy eligibility (waiving pre-enqueue rules authorized via Bypass & Enqueue).
	prID, headOID, treeOID, stackItems, err := s.validateEnqueueItems(policy, tenantID, targetBranch, mode, in, enqueueBypass != nil)
	if err != nil {
		return nil, err
	}

	active, err := s.store.ListActiveQueueEntries(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return nil, err
	}
	for _, existing := range active {
		if existing.PullRequestID == prID {
			return nil, fmt.Errorf("%w: %s already active as %s", ErrAlreadyQueued, prID, existing.ID)
		}
		if in.StackID != "" && existing.StackID == in.StackID && mode == StackMergeModeFullStackAtomic {
			return nil, fmt.Errorf("%w: stack %s already active as %s", ErrAlreadyQueued, in.StackID, existing.ID)
		}
	}

	entryID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	now := s.now()
	entry := &MergeQueueEntry{
		ID:             "qe_" + entryID,
		TenantID:       tenantID,
		RepoID:         repoID,
		TargetBranch:   targetBranch,
		PullRequestID:  prID,
		StackID:        strings.TrimSpace(in.StackID),
		StackMergeMode: mode,
		StackItems:     stackItems,
		HeadCommitOID:  headOID,
		TreeOID:        treeOID,
		PolicyVersion:  policy.PolicyVersion,
		Priority:       priority,
		State:          EntryStateQueued,
		EnqueuedBy:     strings.TrimSpace(in.EnqueuedBy),
		EnqueuedAt:     now,
		UpdatedAt:      now,
	}
	if enqueueBypass != nil {
		entry.BypassRuleIDs = append([]string(nil), enqueueBypass.BypassedRuleIDs...)
		entry.BypassAllFailing = in.BypassAllFailing
		entry.AcknowledgedRuleIDs = append([]string(nil), in.AcknowledgedRuleIDs...)
		entry.BypassReason = strings.TrimSpace(in.BypassReason)
		entry.BypassEvaluatedPolicyDigest = strings.TrimSpace(in.EvaluatedPolicyDigest)
		entry.BypassRulesetVersions = append([]RulesetVersionSnapshot(nil), enqueueRulesetVersions...)
	}

	// Insert into priority/FIFO order and renumber positions.
	ordered := insertByPriority(active, entry)
	if err := s.store.CreateQueueEntry(ctx, entry); err != nil {
		return nil, err
	}
	for _, e := range ordered {
		if e.ID != entry.ID {
			e.UpdatedAt = now
			if updErr := s.store.UpdateQueueEntry(ctx, e); updErr != nil {
				return nil, updErr
			}
		} else {
			if updErr := s.store.UpdateQueueEntry(ctx, entry); updErr != nil {
				return nil, updErr
			}
		}
	}

	wfKey := QueueWorkflowKey{TenantID: tenantID, RepoID: repoID, TargetBranch: targetBranch}
	_, _ = s.orch.SignalQueue(ctx, wfKey, QueueSignal{Type: SignalEnqueue, QueueEntryID: entry.ID})

	_ = s.events.Publish(ctx, EventEntryEnqueued, entry.ID+":enqueued", tenantID, repoID, entry.EnqueuedBy, map[string]any{
		"queue_entry_id": entry.ID,
		"pull_request":   entry.PullRequestID,
		"target_branch":  entry.TargetBranch,
		"position":       entry.Position,
		"priority":       entry.Priority,
		"merge_mode":     entry.StackMergeMode,
		"stack_id":       entry.StackID,
		"policy_version": entry.PolicyVersion,
	})

	// Plan/advance speculative batches. If an emergency/high priority entry jumped ahead of existing
	// speculative entries, rebuild downstream batches on the new order.
	if err := s.reconcileSpeculativeBatchesLocked(ctx, tenantID, repoID, targetBranch, policy, "QUEUE_REORDERED"); err != nil {
		return nil, err
	}
	return s.store.GetQueueEntry(ctx, tenantID, entry.ID)
}

func (s *Service) populateAuthoritativeEligibility(
	ctx context.Context,
	tenantID, repoID, targetBranch string,
	in *EnqueuePRInput,
) error {
	actorID := actorIDFromContext(ctx)
	if len(in.StackItems) > 0 {
		items := append([]StackItem(nil), in.StackItems...)
		for i := range items {
			prID := strings.TrimSpace(items[i].PullRequestID)
			headOID := strings.TrimSpace(items[i].HeadCommitOID)
			if prID == "" || headOID == "" {
				return fmt.Errorf("%w: stack item %d missing pull_request_id or head_commit_oid", ErrInvalidArgument, i)
			}
			itemTarget := NormalizeBranchName(items[i].BaseRef)
			if itemTarget == "" {
				itemTarget = targetBranch
			}
			snap, err := s.eligibility.GetPREligibility(ctx, EligibilityRequest{
				TenantID:      tenantID,
				RepoID:        repoID,
				PullRequestID: prID,
				HeadCommitOID: headOID,
				TargetBranch:  itemTarget,
				ActorID:       actorID,
			})
			if err != nil {
				return err
			}
			items[i].Eligibility = *snap
		}
		in.StackItems = items
		return nil
	}

	prID := strings.TrimSpace(in.PullRequestID)
	headOID := strings.TrimSpace(in.HeadCommitOID)
	if prID == "" || headOID == "" {
		return fmt.Errorf("%w: pull_request_id and head_commit_oid are required", ErrInvalidArgument)
	}
	snap, err := s.eligibility.GetPREligibility(ctx, EligibilityRequest{
		TenantID:      tenantID,
		RepoID:        repoID,
		PullRequestID: prID,
		HeadCommitOID: headOID,
		TargetBranch:  targetBranch,
		ActorID:       actorID,
	})
	if err != nil {
		return err
	}
	in.Eligibility = *snap
	return nil
}

func (s *Service) validateBypassAndEnqueue(
	ctx context.Context,
	tenantID, repoID, targetBranch string,
	in EnqueuePRInput,
) (*BypassEvalOutcome, []RulesetVersionSnapshot, error) {
	if !s.bypassEnabled {
		return nil, nil, &MergeAPIError{
			HTTPStatus: 422,
			Code:       "BYPASS_NOT_AUTHORIZED",
			ErrorMsg:   "rule bypass is not enabled (rulesets.bypass_enabled is false)",
			Err:        ErrBypassNotAuthorized,
		}
	}
	targetRef := normalizeFullBranchRef(targetBranch)
	var items []BatchEligibilityRequestItem
	if len(in.StackItems) > 0 {
		items = make([]BatchEligibilityRequestItem, 0, len(in.StackItems))
		for _, si := range in.StackItems {
			items = append(items, BatchEligibilityRequestItem{
				PullRequestID: strings.TrimSpace(si.PullRequestID),
				HeadOID:       strings.TrimSpace(si.HeadCommitOID),
			})
		}
	} else {
		items = []BatchEligibilityRequestItem{{
			PullRequestID: strings.TrimSpace(in.PullRequestID),
			HeadOID:       strings.TrimSpace(in.HeadCommitOID),
		}}
	}
	if len(items) == 0 || items[0].PullRequestID == "" {
		return nil, nil, fmt.Errorf("%w: pull_request_id is required", ErrInvalidArgument)
	}

	var prFacts []*PREvaluationFacts
	if s.liveEligibility != nil || s.eligibility != nil {
		fetched, err := s.fetchLiveEligibilityItems(ctx, tenantID, repoID, items, in.EnqueuedBy)
		if err != nil {
			return nil, nil, err
		}
		prFacts = fetched
	} else {
		prFacts = []*PREvaluationFacts{legacySnapshotToPREvaluationFacts(repoID, items[0].PullRequestID, items[0].HeadOID, &in.Eligibility)}
	}

	expectedBase, _, err := s.core.GetBranchHead(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return nil, nil, err
	}
	matchedRules, _, err := s.loadMatchedBranchRulesets(ctx, tenantID, repoID, targetRef)
	if err != nil {
		return nil, nil, err
	}

	actorID := strings.TrimSpace(in.EnqueuedBy)
	principalIDs := collectCandidatePrincipals(prFacts)
	if actorID != "" {
		principalIDs = append(principalIDs, actorID)
	}
	principals, err := s.resolvePrincipals(ctx, tenantID, repoID, principalIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: resolve live principal facts: %w", ErrGateUnavailable, err)
	}

	headOID := strings.TrimSpace(in.HeadCommitOID)
	if headOID == "" && len(prFacts) > 0 {
		headOID = strings.TrimSpace(prFacts[len(prFacts)-1].HeadCommitOID)
	}
	checks, _, err := s.fetchCommitChecks(ctx, tenantID, repoID, headOID)
	if err != nil {
		return nil, nil, err
	}
	s.enrichPRFactsWithContent(ctx, tenantID, repoID, expectedBase, actorID, matchedRules, prFacts)

	var allFailing []string
	var mergeBoxFailing []string
	var queueEvalFailing []string
	var allUnmet []UnmetRequirement
	failingByPR := make(map[string][]*PREvaluationFacts)
	for _, pf := range prFacts {
		if pf.IsDraft {
			return nil, nil, &MergeAPIError{
				HTTPStatus: 422,
				Code:       "RULES_NOT_MET",
				ErrorMsg:   "draft pull request cannot be enqueued",
				Err:        ErrPolicyIneligible,
			}
		}
		if headOID == "" {
			headOID = pf.HeadCommitOID
		}
		evalOut := EvaluateRulesets(RulesetEvalRequest{
			TenantID:                   tenantID,
			RepoID:                     repoID,
			TargetRef:                  targetRef,
			ExpectedBaseOID:            expectedBase,
			HeadOID:                    pf.HeadCommitOID,
			IsQueueLand:                true,
			SkipStatusChecksForEnqueue: true,
			Rulesets:                   matchedRules,
			PR:                         *pf,
			Principals:                 principals,
		})
		if !evalOut.Mergeable {
			allFailing = append(allFailing, evalOut.FailingRuleIDs...)
			for _, rid := range evalOut.FailingRuleIDs {
				failingByPR[rid] = append(failingByPR[rid], pf)
			}
			allUnmet = append(allUnmet, evalOut.UnmetRequirements...)
		}
		// Also compute merge-box (IsQueueLand=false) and queue-evaluate (IsQueueLand=true, checks evaluated)
		// failing sets so a fresh digest from POST /v1/policies/evaluate is accepted without weakening tamper checks.
		mbOut := EvaluateRulesets(RulesetEvalRequest{
			TenantID:        tenantID,
			RepoID:          repoID,
			TargetRef:       targetRef,
			ExpectedBaseOID: expectedBase,
			HeadOID:         pf.HeadCommitOID,
			IsQueueLand:     false,
			Rulesets:        matchedRules,
			PR:              *pf,
			Checks:          checks,
			Principals:      principals,
		})
		if !mbOut.Mergeable {
			mergeBoxFailing = append(mergeBoxFailing, mbOut.FailingRuleIDs...)
		}
		qeOut := EvaluateRulesets(RulesetEvalRequest{
			TenantID:        tenantID,
			RepoID:          repoID,
			TargetRef:       targetRef,
			ExpectedBaseOID: expectedBase,
			HeadOID:         pf.HeadCommitOID,
			IsQueueLand:     true,
			Rulesets:        matchedRules,
			PR:              *pf,
			Checks:          checks,
			Principals:      principals,
		})
		if !qeOut.Mergeable {
			queueEvalFailing = append(queueEvalFailing, qeOut.FailingRuleIDs...)
		}
	}
	allFailing = dedupeTrimStrings(allFailing)
	mergeBoxFailing = dedupeTrimStrings(mergeBoxFailing)
	queueEvalFailing = dedupeTrimStrings(queueEvalFailing)

	enqueueDigest := ComputeEvaluatedPolicyDigest(matchedRules, expectedBase, headOID, allFailing)
	mergeBoxDigest := ComputeEvaluatedPolicyDigest(matchedRules, expectedBase, headOID, mergeBoxFailing)
	queueEvalDigest := ComputeEvaluatedPolicyDigest(matchedRules, expectedBase, headOID, queueEvalFailing)

	submittedDigest := strings.TrimSpace(in.EvaluatedPolicyDigest)
	expectedDigest := enqueueDigest
	if submittedDigest != "" && (submittedDigest == enqueueDigest || submittedDigest == mergeBoxDigest || submittedDigest == queueEvalDigest) {
		expectedDigest = submittedDigest
	}

	var actorFact *PrincipalFact
	if actorID != "" {
		if pf, ok := principals[actorID]; ok {
			actorFact = &pf
		} else {
			actorFact = &PrincipalFact{PrincipalID: actorID, ActorKind: "human", RepoRole: "read"}
		}
	}
	var repoMeta *RepoMetadata
	if meta, ok := s.resolveRepoMetadata(ctx, tenantID, repoID); ok {
		repoMeta = &meta
	}

	outcome, bErr := EvaluateBypassRequest(ctx, BypassEvalRequest{
		TenantID:              tenantID,
		BypassEnabled:         s.bypassEnabled,
		Rulesets:              matchedRules,
		PRFacts:               prFacts,
		FailingRulesByPR:      failingByPR,
		FailingRuleIDs:        allFailing,
		UnmetRequirements:     allUnmet,
		EvaluatedPolicyDigest: expectedDigest,
		Actor:                 actorFact,
		RepoMeta:              repoMeta,
		TeamDir:               s.teamDir,
		BypassRuleIDs:         in.BypassRuleIDs,
		BypassAllFailing:      in.BypassAllFailing,
		AcknowledgedRuleIDs:   in.AcknowledgedRuleIDs,
		BypassReason:          in.BypassReason,
		SubmittedDigest:       submittedDigest,
	})
	if bErr != nil {
		return nil, nil, bErr
	}
	return outcome, snapshotRulesetVersions(matchedRules), nil
}

func (s *Service) validateEnqueueItems(
	policy *BranchPolicy,
	tenantID, targetBranch string,
	mode StackMergeMode,
	in EnqueuePRInput,
	bypassWaived bool,
) (prID, headOID, treeOID string, items []StackItem, err error) {
	if len(in.StackItems) > 0 {
		if err := validateStackContiguity(targetBranch, mode, in.StackItems); err != nil {
			return "", "", "", nil, err
		}
		if !bypassWaived {
			for _, item := range in.StackItems {
				eval := s.evaluator.Evaluate(policy, tenantID, item.HeadCommitOID, item.TreeOID, item.Eligibility, nil, false)
				if !eval.Eligible {
					return "", "", "", nil, fmt.Errorf("%w: PR %s: %s", ErrPolicyIneligible, item.PullRequestID, eval.UnmetRequirements[0].Message)
				}
			}
		}
		if mode == StackMergeModeFullStackAtomic {
			tip := in.StackItems[len(in.StackItems)-1]
			prID = strings.TrimSpace(in.PullRequestID)
			if prID == "" {
				prID = tip.PullRequestID
			}
			return prID, tip.HeadCommitOID, tip.TreeOID, append([]StackItem(nil), in.StackItems...), nil
		}
		// BOTTOM_UP_CASCADE lands items[0] first and retains remaining items for cascade retargeting.
		bottom := in.StackItems[0]
		prID = strings.TrimSpace(in.PullRequestID)
		if prID == "" {
			prID = bottom.PullRequestID
		}
		return prID, bottom.HeadCommitOID, bottom.TreeOID, append([]StackItem(nil), in.StackItems...), nil
	}

	prID = strings.TrimSpace(in.PullRequestID)
	headOID = strings.TrimSpace(in.HeadCommitOID)
	if prID == "" || headOID == "" {
		return "", "", "", nil, fmt.Errorf("%w: pull_request_id and head_commit_oid are required", ErrInvalidArgument)
	}
	if !bypassWaived {
		eval := s.evaluator.Evaluate(policy, tenantID, headOID, in.TreeOID, in.Eligibility, nil, false)
		if !eval.Eligible {
			return "", "", "", nil, fmt.Errorf("%w: %s", ErrPolicyIneligible, eval.UnmetRequirements[0].Message)
		}
	}
	return prID, headOID, strings.TrimSpace(in.TreeOID), nil, nil
}

func validateStackContiguity(targetBranch string, mode StackMergeMode, items []StackItem) error {
	if len(items) == 0 {
		return fmt.Errorf("%w: stack_items cannot be empty", ErrInvalidArgument)
	}
	if NormalizeBranchName(items[0].BaseRef) != NormalizeBranchName(targetBranch) {
		return fmt.Errorf("%w: bottom stack item base_ref %q must match target_branch %q", ErrInvalidArgument, items[0].BaseRef, targetBranch)
	}
	for i := 0; i < len(items); i++ {
		if strings.TrimSpace(items[i].PullRequestID) == "" || strings.TrimSpace(items[i].HeadCommitOID) == "" {
			return fmt.Errorf("%w: stack item %d missing pull_request_id or head_commit_oid", ErrInvalidArgument, i)
		}
		if i > 0 && mode == StackMergeModeFullStackAtomic {
			if NormalizeBranchName(items[i].BaseRef) != NormalizeBranchName(items[i-1].HeadRef) {
				return fmt.Errorf("%w: stack gap between %s and %s", ErrInvalidArgument, items[i-1].PullRequestID, items[i].PullRequestID)
			}
		}
	}
	return nil
}

func insertByPriority(existing []*MergeQueueEntry, added *MergeQueueEntry) []*MergeQueueEntry {
	all := make([]*MergeQueueEntry, 0, len(existing)+1)
	all = append(all, existing...)
	all = append(all, added)
	sort.SliceStable(all, func(i, j int) bool {
		ri, rj := all[i].Priority.Rank(), all[j].Priority.Rank()
		if ri != rj {
			return ri > rj
		}
		if !all[i].EnqueuedAt.Equal(all[j].EnqueuedAt) {
			return all[i].EnqueuedAt.Before(all[j].EnqueuedAt)
		}
		return all[i].Position < all[j].Position
	})
	for idx, e := range all {
		e.Position = idx + 1
	}
	return all
}

// GetQueue returns the active queue entries, speculative batches, and pause status.
func (s *Service) GetQueue(ctx context.Context, repoID, targetBranch string) (*QueueStatus, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	repoID = strings.TrimSpace(repoID)
	targetBranch = NormalizeBranchName(targetBranch)
	entries, err := s.store.ListActiveQueueEntries(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return nil, err
	}
	batches, err := s.store.ListActiveBatches(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return nil, err
	}
	paused, reason := s.isQueuePaused(tenantID, repoID, targetBranch)
	return &QueueStatus{
		RepoID:        repoID,
		TargetBranch:  targetBranch,
		Paused:        paused,
		PauseReason:   reason,
		Entries:       entries,
		ActiveBatches: batches,
	}, nil
}

// GetQueueEntry fetches a single tenant-scoped queue entry by ID.
func (s *Service) GetQueueEntry(ctx context.Context, entryID string) (*MergeQueueEntry, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.GetQueueEntry(ctx, tenantID, strings.TrimSpace(entryID))
}

// GetSpeculativeBatch fetches a speculative batch and its recorded verdicts.
func (s *Service) GetSpeculativeBatch(ctx context.Context, batchID string) (*SpeculativeBatch, []*GateVerdict, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	batch, err := s.store.GetSpeculativeBatch(ctx, tenantID, strings.TrimSpace(batchID))
	if err != nil {
		return nil, nil, err
	}
	var verdicts []*GateVerdict
	if batch.BatchRunID != "" {
		verdicts, err = s.store.ListVerdictsForBatch(ctx, tenantID, batch.BatchRunID)
		if err != nil {
			return nil, nil, err
		}
	}
	return batch, verdicts, nil
}

// ResumeQueue unpauses a queue that was paused after exhausting INFRA_ERROR retries and rebuilds batches.
func (s *Service) ResumeQueue(ctx context.Context, repoID, targetBranch string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	repoID = strings.TrimSpace(repoID)
	targetBranch = NormalizeBranchName(targetBranch)
	delete(s.paused, s.pauseKey(tenantID, repoID, targetBranch))

	policy, err := s.resolvePolicyLocked(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return err
	}
	wfKey := QueueWorkflowKey{TenantID: tenantID, RepoID: repoID, TargetBranch: targetBranch}
	_, _ = s.orch.SignalQueue(ctx, wfKey, QueueSignal{Type: SignalQueueResumed})
	return s.reconcileSpeculativeBatchesLocked(ctx, tenantID, repoID, targetBranch, policy, "QUEUE_RESUMED")
}

// EvictEntry manually or automatically removes an entry, cancels its batch + downstream batches (<200ms),
// and rebuilds the remaining speculative chain.
func (s *Service) EvictEntry(ctx context.Context, in EvictEntryInput) (*MergeQueueEntry, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, err := s.store.GetQueueEntry(ctx, tenantID, strings.TrimSpace(in.QueueEntryID))
	if err != nil {
		return nil, err
	}
	reason := in.Reason
	if reason == "" {
		reason = EvictionUserDequeued
	}
	return s.evictEntryLocked(ctx, tenantID, entry, reason, in.ActorID)
}

func (s *Service) evictEntryLocked(
	ctx context.Context,
	tenantID string,
	entry *MergeQueueEntry,
	reason EvictionReason,
	actorID string,
) (*MergeQueueEntry, error) {
	if entry.State != EntryStateQueued && entry.State != EntryStateTesting {
		return nil, fmt.Errorf("%w: entry %s is already %s", ErrInvalidState, entry.ID, entry.State)
	}

	active, err := s.store.ListActiveQueueEntries(ctx, tenantID, entry.RepoID, entry.TargetBranch)
	if err != nil {
		return nil, err
	}

	// Cancel this entry's speculative batch and every downstream speculative batch (<200ms SLA).
	now := s.now()
	evictedPos := entry.Position
	for _, e := range active {
		if e.Position < evictedPos {
			continue
		}
		if e.SpeculativeBatchID != "" {
			if batch, bErr := s.store.GetSpeculativeBatch(ctx, tenantID, e.SpeculativeBatchID); bErr == nil && batch.State == BatchStateBuilding {
				cancelReason := "QUEUE_RESET"
				if e.ID == entry.ID {
					cancelReason = string(reason)
				}
				_ = s.orch.CancelSpeculativeBatch(ctx, CancelGateBuildRequest{
					TenantID:     tenantID,
					RepoID:       entry.RepoID,
					BatchRunID:   batch.BatchRunID,
					QueueEntryID: e.ID,
					Reason:       cancelReason,
				})
				batch.State = BatchStateCancelled
				batch.UpdatedAt = now
				_ = s.store.UpdateSpeculativeBatch(ctx, batch)
			}
			if e.ID != entry.ID {
				e.SpeculativeBatchID = ""
				e.State = EntryStateQueued
				e.UpdatedAt = now
				_ = s.store.UpdateQueueEntry(ctx, e)
			}
		}
	}

	entry.State = EntryStateEvicted
	entry.EvictionReason = string(reason)
	entry.UpdatedAt = now
	if err := s.store.UpdateQueueEntry(ctx, entry); err != nil {
		return nil, err
	}

	// Renumber remaining active entries.
	remaining, err := s.store.ListActiveQueueEntries(ctx, tenantID, entry.RepoID, entry.TargetBranch)
	if err != nil {
		return nil, err
	}
	for idx, e := range remaining {
		e.Position = idx + 1
		e.UpdatedAt = now
		_ = s.store.UpdateQueueEntry(ctx, e)
	}

	wfKey := QueueWorkflowKey{TenantID: tenantID, RepoID: entry.RepoID, TargetBranch: entry.TargetBranch}
	_, _ = s.orch.SignalQueue(ctx, wfKey, QueueSignal{Type: SignalEvict, QueueEntryID: entry.ID, Reason: string(reason)})

	_ = s.events.Publish(ctx, EventEntryEvicted, entry.ID+":evicted", tenantID, entry.RepoID, actorID, map[string]any{
		"queue_entry_id": entry.ID,
		"pull_request":   entry.PullRequestID,
		"stack_id":       entry.StackID,
		"merge_mode":     entry.StackMergeMode,
		"reason_code":    reason,
	})

	if policy, pErr := s.resolvePolicyLocked(ctx, tenantID, entry.RepoID, entry.TargetBranch); pErr == nil {
		_ = s.reconcileSpeculativeBatchesLocked(ctx, tenantID, entry.RepoID, entry.TargetBranch, policy, "UPSTREAM_EVICTED")
	}
	return entry, nil
}

// RecordVerdict validates a 6-tuple CI verdict, enforces ADR-0002 security boundaries,
// triggers fail-fast eviction or non-blame Run INFRA_ERROR requeue, and executes merges when ready.
func (s *Service) RecordVerdict(ctx context.Context, in RecordVerdictInput) (*RecordVerdictResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, err := s.store.GetQueueEntry(ctx, tenantID, strings.TrimSpace(in.QueueEntryID))
	if err != nil {
		return nil, err
	}
	if entry.State != EntryStateTesting && entry.State != EntryStateQueued {
		return &RecordVerdictResult{
			Accepted:        false,
			RejectionReason: fmt.Sprintf("queue entry %s is in terminal state %s", entry.ID, entry.State),
			Action:          "rejected",
		}, fmt.Errorf("%w: entry %s is %s", ErrVerdictRejected, entry.ID, entry.State)
	}
	if entry.SpeculativeBatchID == "" {
		return &RecordVerdictResult{
			Accepted:        false,
			RejectionReason: "queue entry has no active speculative batch",
			Action:          "rejected",
		}, fmt.Errorf("%w: no active speculative batch", ErrVerdictRejected)
	}

	batch, err := s.store.GetSpeculativeBatch(ctx, tenantID, entry.SpeculativeBatchID)
	if err != nil {
		return nil, err
	}
	policy, err := s.resolvePolicyLocked(ctx, tenantID, entry.RepoID, entry.TargetBranch)
	if err != nil {
		return nil, err
	}

	verdictID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	source := strings.TrimSpace(in.Source)
	normalizedConclusion := NormalizeConclusion(source, in.AppID, in.Conclusion)

	verdict := &GateVerdict{
		ID:                "gv_" + verdictID,
		TenantID:          tenantID,
		RepoID:            strings.TrimSpace(in.RepoID),
		QueueEntryID:      entry.ID,
		BatchRunID:        strings.TrimSpace(in.BatchRunID),
		CommitOID:         strings.TrimSpace(in.CommitOID),
		TreeOID:           strings.TrimSpace(in.TreeOID),
		PolicyVersion:     strings.TrimSpace(in.PolicyVersion),
		AppID:             strings.TrimSpace(in.AppID),
		Source:            source,
		RunnerPool:        strings.TrimSpace(in.RunnerPool),
		CheckName:         strings.TrimSpace(in.CheckName),
		Conclusion:        normalizedConclusion,
		ReusedFromTreeOID: in.ReusedFromTreeOID,
		ReceivedAt:        s.now(),
	}

	expected := VerdictBinding{
		TenantID:      tenantID,
		RepoID:        entry.RepoID,
		TreeOID:       batch.SpeculativeTreeOID,
		CommitOID:     batch.SpeculativeCommitOID,
		PolicyVersion: batch.PolicyVersion,
	}
	if bindErr := ValidateVerdictBinding(policy, expected, verdict); bindErr != nil {
		return &RecordVerdictResult{
			Accepted:        false,
			RejectionReason: bindErr.Error(),
			Action:          "rejected",
		}, bindErr
	}

	if err := s.store.UpsertGateVerdict(ctx, verdict); err != nil {
		return nil, err
	}

	wfKey := QueueWorkflowKey{TenantID: tenantID, RepoID: entry.RepoID, TargetBranch: entry.TargetBranch}
	_, _ = s.orch.SignalQueue(ctx, wfKey, QueueSignal{Type: SignalVerdict, QueueEntryID: entry.ID})

	// Handle Run-only INFRA_ERROR (non-blame front-of-queue requeue or queue pause).
	if IsRunOriginatedInfraError(verdict) {
		return s.handleRunInfraErrorLocked(ctx, tenantID, entry, batch, policy, verdict)
	}

	// Any other non-passing conclusion (FAILED, EXTERNAL_INFRA_ERROR, TIMED_OUT, CANCELLED) triggers fail-fast eviction.
	if verdict.Conclusion != VerdictPassed {
		reason := EvictionRequiredCheckFailed
		if verdict.Conclusion == VerdictTimedOut {
			reason = EvictionQueueTimeout
		}
		if _, evErr := s.evictEntryLocked(ctx, tenantID, entry, reason, verdict.AppID); evErr != nil {
			return nil, evErr
		}
		return &RecordVerdictResult{
			Accepted:   true,
			Verdict:    verdict,
			Action:     "evicted",
			Conclusion: verdict.Conclusion,
		}, nil
	}

	// Check if all required checks for this speculative batch have passed.
	mergedRes, err := s.tryAdvanceReadyHeadLocked(ctx, tenantID, entry.RepoID, entry.TargetBranch, policy, verdict)
	if err != nil {
		return nil, err
	}
	if mergedRes != nil {
		return mergedRes, nil
	}

	return &RecordVerdictResult{
		Accepted:   true,
		Verdict:    verdict,
		Action:     "recorded",
		Conclusion: verdict.Conclusion,
	}, nil
}

func (s *Service) handleRunInfraErrorLocked(
	ctx context.Context,
	tenantID string,
	entry *MergeQueueEntry,
	batch *SpeculativeBatch,
	policy *BranchPolicy,
	verdict *GateVerdict,
) (*RecordVerdictResult, error) {
	now := s.now()
	if batch.BatchRunID != "" {
		_ = s.orch.CancelSpeculativeBatch(ctx, CancelGateBuildRequest{
			TenantID:     tenantID,
			RepoID:       entry.RepoID,
			BatchRunID:   batch.BatchRunID,
			QueueEntryID: entry.ID,
			Reason:       "INFRA_ERROR_REQUEUE",
		})
	}
	batch.State = BatchStateCancelled
	batch.UpdatedAt = now
	_ = s.store.UpdateSpeculativeBatch(ctx, batch)

	entry.InfraRetryCount++
	entry.SpeculativeBatchID = ""
	entry.State = EntryStateQueued
	entry.UpdatedAt = now

	if entry.InfraRetryCount > policy.MaxInfraRetries {
		// Pause queue instead of blaming an innocent PR.
		pauseReason := fmt.Sprintf("infra_error retry budget (%d) exhausted on %s", policy.MaxInfraRetries, entry.ID)
		s.paused[s.pauseKey(tenantID, entry.RepoID, entry.TargetBranch)] = queuePauseState{
			paused: true,
			reason: pauseReason,
		}
		_ = s.store.UpdateQueueEntry(ctx, entry)
		_ = s.events.Publish(ctx, EventBatchUpdated, batch.ID+":paused", tenantID, entry.RepoID, RunSourceID, map[string]any{
			"batch_id":       batch.ID,
			"queue_entry_id": entry.ID,
			"state":          "paused",
			"reason":         pauseReason,
		})
		return &RecordVerdictResult{
			Accepted:   true,
			Verdict:    verdict,
			Action:     "queue_paused",
			Conclusion: VerdictInfraError,
		}, nil
	}

	// Non-blame front-of-queue requeue: move entry to position 1 and rebuild speculative batches.
	active, err := s.store.ListActiveQueueEntries(ctx, tenantID, entry.RepoID, entry.TargetBranch)
	if err != nil {
		return nil, err
	}
	reordered := make([]*MergeQueueEntry, 0, len(active))
	reordered = append(reordered, entry)
	for _, e := range active {
		if e.ID != entry.ID {
			if e.SpeculativeBatchID != "" {
				if b, bErr := s.store.GetSpeculativeBatch(ctx, tenantID, e.SpeculativeBatchID); bErr == nil && b.State == BatchStateBuilding {
					_ = s.orch.CancelSpeculativeBatch(ctx, CancelGateBuildRequest{
						TenantID:     tenantID,
						RepoID:       entry.RepoID,
						BatchRunID:   b.BatchRunID,
						QueueEntryID: e.ID,
						Reason:       "INFRA_ERROR_REQUEUE",
					})
					b.State = BatchStateCancelled
					b.UpdatedAt = now
					_ = s.store.UpdateSpeculativeBatch(ctx, b)
				}
				e.SpeculativeBatchID = ""
				e.State = EntryStateQueued
			}
			reordered = append(reordered, e)
		}
	}
	for idx, e := range reordered {
		e.Position = idx + 1
		e.UpdatedAt = now
		_ = s.store.UpdateQueueEntry(ctx, e)
	}

	_ = s.reconcileSpeculativeBatchesLocked(ctx, tenantID, entry.RepoID, entry.TargetBranch, policy, "INFRA_ERROR_REQUEUE")
	return &RecordVerdictResult{
		Accepted:   true,
		Verdict:    verdict,
		Action:     "requeued",
		Conclusion: VerdictInfraError,
	}, nil
}

func (s *Service) reconcileSpeculativeBatchesLocked(
	ctx context.Context,
	tenantID, repoID, targetBranch string,
	policy *BranchPolicy,
	resetReason string,
) error {
	if paused, _ := s.isQueuePaused(tenantID, repoID, targetBranch); paused {
		return nil
	}
	active, err := s.store.ListActiveQueueEntries(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return err
	}
	if len(active) == 0 {
		return nil
	}

	baseOID, _, err := s.core.GetBranchHead(ctx, tenantID, repoID, targetBranch)
	if err != nil {
		return err
	}

	limit := min(len(active), policy.MaxBatchSize)
	wfKey := QueueWorkflowKey{TenantID: tenantID, RepoID: repoID, TargetBranch: targetBranch}
	wfID := wfKey.WorkflowID()

	curBase := baseOID
	for i := range limit {
		entry := active[i]
		// If this entry already has an active batch built on the exact expected curBase and policy_version, keep it.
		if entry.SpeculativeBatchID != "" {
			if existing, bErr := s.store.GetSpeculativeBatch(ctx, tenantID, entry.SpeculativeBatchID); bErr == nil &&
				existing.State == BatchStateBuilding &&
				existing.BaseCommitOID == curBase &&
				existing.PolicyVersion == policy.PolicyVersion {
				curBase = existing.SpeculativeCommitOID
				continue
			} else if bErr == nil && existing.State == BatchStateBuilding {
				_ = s.orch.CancelSpeculativeBatch(ctx, CancelGateBuildRequest{
					TenantID:     tenantID,
					RepoID:       repoID,
					BatchRunID:   existing.BatchRunID,
					QueueEntryID: entry.ID,
					Reason:       resetReason,
				})
				existing.State = BatchStateCancelled
				existing.UpdatedAt = s.now()
				_ = s.store.UpdateSpeculativeBatch(ctx, existing)
			}
		}

		headOIDs := collectEntryHeadOIDs(entry)
		specRef := fmt.Sprintf("refs/stravin/gate/%s/%s", NormalizeBranchName(targetBranch), entry.ID)

		// Compute merge tree first to inspect speculative_tree_oid for partitioned tree_oid reuse.
		preview, err := s.core.ComputeMergeTree(ctx, ComputeMergeTreeRequest{
			TenantID:  tenantID,
			RepoID:    repoID,
			BaseOID:   curBase,
			HeadOIDs:  headOIDs,
			Strategy:  "merge",
			TargetRef: specRef,
		})
		if err != nil {
			return err
		}
		if preview.Conflict {
			_, _ = s.evictEntryLocked(ctx, tenantID, entry, EvictionMergeConflict, "stravin-gate")
			return nil
		}

		reusedChecks, checksToRun, reusedVerdicts := s.partitionChecksByTreeOID(ctx, tenantID, repoID, preview.MergeTreeOID, policy)

		plan := SpeculativeBatchPlan{
			WorkflowID:     wfID,
			Policy:         policy,
			Entry:          entry,
			BaseCommitOID:  curBase,
			HeadOIDs:       headOIDs,
			ReusedChecks:   reusedChecks,
			ChecksToRun:    checksToRun,
			SpeculativeRef: specRef,
		}
		batchRes, err := s.orch.ExecuteSpeculativeBatch(ctx, plan)
		if err != nil {
			return err
		}
		if batchRes.Conflict {
			_, _ = s.evictEntryLocked(ctx, tenantID, entry, EvictionMergeConflict, "stravin-gate")
			return nil
		}

		batchID, err := id.NewID()
		if err != nil {
			return err
		}
		now := s.now()
		batch := &SpeculativeBatch{
			ID:                   "sb_" + batchID,
			TenantID:             tenantID,
			RepoID:               repoID,
			TargetBranch:         targetBranch,
			PolicyVersion:        policy.PolicyVersion,
			BaseCommitOID:        curBase,
			SpeculativeRef:       specRef,
			SpeculativeCommitOID: batchRes.SpeculativeCommitOID,
			SpeculativeTreeOID:   batchRes.SpeculativeTreeOID,
			BatchRunID:           batchRes.BatchRunID,
			State:                BatchStateBuilding,
			TemporalWorkflowID:   wfID,
			QueueEntryIDs:        []string{entry.ID},
			ReusedChecks:         batchRes.ReusedChecks,
			ScheduledChecks:      batchRes.ScheduledChecks,
			CreatedAt:            now,
			UpdatedAt:            now,
		}
		if err := s.store.CreateSpeculativeBatch(ctx, batch); err != nil {
			return err
		}

		// Persist inherited tree_oid verdicts bound to the new queue entry & speculative commit.
		for _, rv := range reusedVerdicts {
			vid, _ := id.NewID()
			inherited := &GateVerdict{
				ID:                "gv_" + vid,
				TenantID:          tenantID,
				RepoID:            repoID,
				QueueEntryID:      entry.ID,
				BatchRunID:        batch.BatchRunID,
				CommitOID:         batch.SpeculativeCommitOID,
				TreeOID:           batch.SpeculativeTreeOID,
				PolicyVersion:     policy.PolicyVersion,
				AppID:             rv.AppID,
				Source:            rv.Source,
				RunnerPool:        rv.RunnerPool,
				CheckName:         rv.CheckName,
				Conclusion:        VerdictPassed,
				ReusedFromTreeOID: true,
				ReceivedAt:        now,
			}
			_ = s.store.UpsertGateVerdict(ctx, inherited)
		}

		entry.SpeculativeBatchID = batch.ID
		entry.State = EntryStateTesting
		entry.UpdatedAt = now
		if err := s.store.UpdateQueueEntry(ctx, entry); err != nil {
			return err
		}

		_ = s.events.Publish(ctx, EventBatchUpdated, batch.ID+":building", tenantID, repoID, "stravin-gate", map[string]any{
			"batch_id":             batch.ID,
			"queue_entry_id":       entry.ID,
			"target_branch":        targetBranch,
			"base_commit_oid":      curBase,
			"speculative_commit":   batch.SpeculativeCommitOID,
			"speculative_tree_oid": batch.SpeculativeTreeOID,
			"batch_run_id":         batch.BatchRunID,
			"reused_checks":        batch.ReusedChecks,
			"scheduled_checks":     batch.ScheduledChecks,
			"state":                batch.State,
		})

		curBase = batch.SpeculativeCommitOID
	}

	// If head entry already has all required checks satisfied (e.g., via tree_oid reuse or 0 required checks), advance immediately.
	_, err = s.tryAdvanceReadyHeadLocked(ctx, tenantID, repoID, targetBranch, policy, nil)
	return err
}

func (s *Service) partitionChecksByTreeOID(
	ctx context.Context,
	tenantID, repoID, treeOID string,
	policy *BranchPolicy,
) (reused []string, toRun []RequiredCheck, reusedVerdicts []*GateVerdict) {
	for _, rc := range policy.RequiredChecks {
		if policy.AllowTreeOIDReuse && treeOID != "" {
			if cached, err := s.store.FindReusableTreeOIDVerdict(ctx, TreeOIDCacheKey{
				TenantID:      tenantID,
				RepoID:        repoID,
				TreeOID:       treeOID,
				CheckName:     rc.CheckName,
				AppID:         rc.AppID,
				RunnerPool:    DefaultGatePool,
				PolicyVersion: policy.PolicyVersion,
			}); err == nil && cached != nil {
				reused = append(reused, rc.CheckName)
				reusedVerdicts = append(reusedVerdicts, cached)
				continue
			}
		}
		toRun = append(toRun, rc)
	}
	return reused, toRun, reusedVerdicts
}

func (s *Service) tryAdvanceReadyHeadLocked(
	ctx context.Context,
	tenantID, repoID, targetBranch string,
	policy *BranchPolicy,
	triggerVerdict *GateVerdict,
) (*RecordVerdictResult, error) {
	active, err := s.store.ListActiveQueueEntries(ctx, tenantID, repoID, targetBranch)
	if err != nil || len(active) == 0 {
		return nil, err
	}

	var mergedEntryIDs []string
	var mergedPRIDs []string
	var lastMergedCommit string
	var lastFastForward bool
	var retargetedPRID string
	var newBaseRef string

	for len(active) > 0 {
		head := active[0]
		if head.SpeculativeBatchID == "" {
			break
		}
		batch, bErr := s.store.GetSpeculativeBatch(ctx, tenantID, head.SpeculativeBatchID)
		if bErr != nil || batch.State != BatchStateBuilding {
			break
		}
		verdicts, vErr := s.store.ListVerdictsForEntry(ctx, tenantID, head.ID)
		if vErr != nil {
			return nil, vErr
		}
		if !allRequiredChecksPassed(policy, tenantID, batch, verdicts) {
			break
		}

		// Execute AtomicRefCAS onto target_branch.
		curBase, epoch, headErr := s.core.GetBranchHead(ctx, tenantID, repoID, targetBranch)
		if headErr != nil {
			return nil, headErr
		}
		if curBase != batch.BaseCommitOID {
			// Base drifted concurrently; signal workflow and rebuild speculative batches.
			wfKey := QueueWorkflowKey{TenantID: tenantID, RepoID: repoID, TargetBranch: targetBranch}
			_, _ = s.orch.SignalQueue(ctx, wfKey, QueueSignal{Type: SignalRefDrift, NewBaseOID: curBase, Reason: "REF_DRIFT"})
			_ = s.reconcileSpeculativeBatchesLocked(ctx, tenantID, repoID, targetBranch, policy, "REF_DRIFT")
			break
		}

		fastForward := head.StackMergeMode == StackMergeModeBottomUpCascade
		var mergeOut *AtomicRefCASResponse
		var mErr error
		if s.liveEligibility != nil {
			var stackItems []BatchEligibilityRequestItem
			if head.StackMergeMode == StackMergeModeFullStackAtomic && len(head.StackItems) > 0 {
				stackItems = make([]BatchEligibilityRequestItem, 0, len(head.StackItems))
				for _, si := range head.StackItems {
					stackItems = append(stackItems, BatchEligibilityRequestItem{
						PullRequestID: si.PullRequestID,
						HeadOID:       si.HeadCommitOID,
					})
				}
			}
			landRes, landErr := s.DecideAndLand(ctx, DecideAndLandInput{
				TenantID:              tenantID,
				RepoID:                repoID,
				PullRequestID:         head.PullRequestID,
				StackItems:            stackItems,
				QueueEntryID:          head.ID,
				TargetRef:             normalizeFullBranchRef(targetBranch),
				HeadOID:               head.HeadCommitOID,
				ActorID:               head.EnqueuedBy,
				IdempotencyKey:        fmt.Sprintf("%s:%s:%s:merge", tenantID, repoID, head.ID),
				IsQueueLand:           true,
				SpeculativeBaseOID:    batch.BaseCommitOID,
				SpeculativeCommitOID:  batch.SpeculativeCommitOID,
				BypassRuleIDs:         head.BypassRuleIDs,
				BypassAllFailing:      head.BypassAllFailing,
				AcknowledgedRuleIDs:   head.AcknowledgedRuleIDs,
				BypassReason:          head.BypassReason,
				EvaluatedPolicyDigest: head.BypassEvaluatedPolicyDigest,
				BypassValidatedAtEnq:  len(head.BypassRuleIDs) > 0 || head.BypassAllFailing,
				BypassRulesetVersions: head.BypassRulesetVersions,
			})
			if landErr != nil {
				mErr = landErr
			} else {
				mergeOut = &AtomicRefCASResponse{
					CommittedOID: landRes.MergedCommitOID,
					FastForward:  fastForward,
				}
			}
		} else {
			mergeOut, mErr = s.orch.ExecuteAtomicMerge(ctx, MergeExecutionInput{
				TenantID:       tenantID,
				RepoID:         repoID,
				TargetBranch:   targetBranch,
				BaseCommitOID:  batch.BaseCommitOID,
				TargetOID:      batch.SpeculativeCommitOID,
				ExpectedEpoch:  epoch,
				IdempotencyKey: fmt.Sprintf("%s:%s:%s:merge", tenantID, repoID, head.ID),
				FastForward:    fastForward,
			})
		}
		if mErr != nil {
			if errors.Is(mErr, ErrRefConflict) || errors.Is(mErr, ErrMergeAbortedConcurrent) {
				_ = s.reconcileSpeculativeBatchesLocked(ctx, tenantID, repoID, targetBranch, policy, "REF_CONFLICT")
				break
			}
			return nil, mErr
		}

		now := s.now()
		batch.State = BatchStatePassed
		batch.UpdatedAt = now
		_ = s.store.UpdateSpeculativeBatch(ctx, batch)

		head.State = EntryStateMerged
		head.UpdatedAt = now
		_ = s.store.UpdateQueueEntry(ctx, head)

		entryMergedPRs := collectMergedPRIDs(head)
		mergedEntryIDs = append(mergedEntryIDs, head.ID)
		mergedPRIDs = append(mergedPRIDs, entryMergedPRs...)
		lastMergedCommit = mergeOut.CommittedOID
		lastFastForward = mergeOut.FastForward

		// Handle BOTTOM_UP_CASCADE: retarget next child PR in stack to target_branch and enqueue it cleanly.
		var cascadeNext *StackItem
		if head.StackMergeMode == StackMergeModeBottomUpCascade && len(head.StackItems) > 1 {
			nextItem := head.StackItems[1]
			prevBase := nextItem.BaseRef
			nextItem.BaseRef = "refs/heads/" + NormalizeBranchName(targetBranch)
			cascadeNext = &nextItem
			retargetedPRID = nextItem.PullRequestID
			newBaseRef = nextItem.BaseRef

			if s.review != nil {
				_ = s.review.RetargetPRBase(ctx, RetargetPRBaseRequest{
					TenantID:              tenantID,
					RepoID:                repoID,
					PullRequestID:         nextItem.PullRequestID,
					StackID:               head.StackID,
					PreviousBaseRef:       prevBase,
					NewBaseRef:            nextItem.BaseRef,
					ParentMergedCommitOID: mergeOut.CommittedOID,
				})
			}

			// Enqueue the next child PR with the remaining stack items for continuous bottom-up cascade.
			remainingStack := append([]StackItem{nextItem}, head.StackItems[2:]...)
			nextEntryID, _ := id.NewID()
			nextEntry := &MergeQueueEntry{
				ID:             "qe_" + nextEntryID,
				TenantID:       tenantID,
				RepoID:         repoID,
				TargetBranch:   targetBranch,
				PullRequestID:  nextItem.PullRequestID,
				StackID:        head.StackID,
				StackMergeMode: StackMergeModeBottomUpCascade,
				StackItems:     remainingStack,
				HeadCommitOID:  nextItem.HeadCommitOID,
				TreeOID:        nextItem.TreeOID,
				PolicyVersion:  policy.PolicyVersion,
				Priority:       head.Priority,
				Position:       1,
				State:          EntryStateQueued,
				EnqueuedBy:     head.EnqueuedBy,
				EnqueuedAt:     now,
				UpdatedAt:      now,
			}
			_ = s.store.CreateQueueEntry(ctx, nextEntry)
		}

		_ = s.events.Publish(ctx, EventEntryMerged, head.ID+":merged", tenantID, repoID, head.EnqueuedBy, map[string]any{
			"queue_entry_id":    head.ID,
			"merge_mode":        head.StackMergeMode,
			"stack_id":          head.StackID,
			"merged_pr_ids":     entryMergedPRs,
			"merged_commit_oid": mergeOut.CommittedOID,
			"fast_forward":      mergeOut.FastForward,
			"target_branch":     targetBranch,
			"policy_version":    head.PolicyVersion,
			"retargeted_pr_id":  retargetedPRID,
			"new_base_ref":      newBaseRef,
		})

		// Refresh remaining active entries, renumber, and plan batches if a cascade child was enqueued.
		active, err = s.store.ListActiveQueueEntries(ctx, tenantID, repoID, targetBranch)
		if err != nil {
			return nil, err
		}
		for idx, e := range active {
			e.Position = idx + 1
			e.UpdatedAt = now
			_ = s.store.UpdateQueueEntry(ctx, e)
		}
		if cascadeNext != nil {
			_ = s.reconcileSpeculativeBatchesLocked(ctx, tenantID, repoID, targetBranch, policy, "BOTTOM_UP_CASCADE")
			break
		}
	}

	if len(mergedEntryIDs) == 0 {
		return nil, nil
	}
	return &RecordVerdictResult{
		Accepted:        true,
		Verdict:         triggerVerdict,
		Action:          "merged",
		MergedEntryIDs:  mergedEntryIDs,
		MergedPRIDs:     mergedPRIDs,
		RetargetedPRID:  retargetedPRID,
		NewBaseRef:      newBaseRef,
		MergedCommitOID: lastMergedCommit,
		FastForward:     lastFastForward,
		Conclusion:      VerdictPassed,
	}, nil
}

func allRequiredChecksPassed(policy *BranchPolicy, tenantID string, batch *SpeculativeBatch, verdicts []*GateVerdict) bool {
	if len(policy.RequiredChecks) == 0 {
		return true
	}
	binding := VerdictBinding{
		TenantID:      tenantID,
		RepoID:        batch.RepoID,
		TreeOID:       batch.SpeculativeTreeOID,
		CommitOID:     batch.SpeculativeCommitOID,
		PolicyVersion: batch.PolicyVersion,
	}
	passed := make(map[string]bool, len(policy.RequiredChecks))
	for _, v := range verdicts {
		if v == nil || v.Conclusion != VerdictPassed {
			continue
		}
		if ValidateVerdictBinding(policy, binding, v) != nil {
			continue
		}
		passed[v.CheckName+"\x00"+v.AppID] = true
	}
	for _, rc := range policy.RequiredChecks {
		if !passed[rc.CheckName+"\x00"+rc.AppID] {
			return false
		}
	}
	return true
}

func collectEntryHeadOIDs(entry *MergeQueueEntry) []string {
	if entry.StackMergeMode == StackMergeModeFullStackAtomic && len(entry.StackItems) > 0 {
		oids := make([]string, 0, len(entry.StackItems))
		for _, item := range entry.StackItems {
			oids = append(oids, item.HeadCommitOID)
		}
		return oids
	}
	return []string{entry.HeadCommitOID}
}

func collectMergedPRIDs(entry *MergeQueueEntry) []string {
	if entry.StackMergeMode == StackMergeModeFullStackAtomic && len(entry.StackItems) > 0 {
		ids := make([]string, 0, len(entry.StackItems))
		for _, item := range entry.StackItems {
			ids = append(ids, item.PullRequestID)
		}
		return ids
	}
	return []string{entry.PullRequestID}
}

func (s *Service) resolvePolicyLocked(ctx context.Context, tenantID, repoID, targetBranch string) (*BranchPolicy, error) {
	if p, err := s.store.GetBranchPolicy(ctx, tenantID, repoID, targetBranch); err == nil {
		return p, nil
	}
	all, err := s.store.ListBranchPolicies(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}
	if matched := SelectMatchingPolicy(all, targetBranch); matched != nil {
		return matched, nil
	}
	return nil, fmt.Errorf("%w: no branch policy for %s/%s", ErrNotFound, repoID, targetBranch)
}
