package gate

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// CutoverState tracks a repository's migration from legacy Wasm branch hooks
// to Core's native Go ruleset chain (ADR-0007 §6).
type CutoverState string

const (
	CutoverStateLegacy       CutoverState = "legacy"
	CutoverStatePublishing   CutoverState = "publishing"
	CutoverStateVerifying    CutoverState = "verifying"
	CutoverStateNativeActive CutoverState = "native_active"
	CutoverStateRolledBack   CutoverState = "rolled_back"
)

// RepoCutoverStatus reports whether push-time native rulesets are live for a repository
// and controls the UI "Not enforced on push yet" badge (ADR-0007 §6).
type RepoCutoverStatus struct {
	TenantID             string            `json:"tenant_id"`
	RepoID               string            `json:"repo_id"`
	State                CutoverState      `json:"state"`
	PushEnforced         bool              `json:"push_enforced"`
	ShowNotEnforcedBadge bool              `json:"show_not_enforced_badge"`
	ScopeBundleSHAs      map[string]string `json:"scope_bundle_shas,omitempty"`
	LegacyHookIDs        []string          `json:"legacy_hook_ids,omitempty"`
	LegacyHooksRemoved   bool              `json:"legacy_hooks_removed"`
	LastError            string            `json:"last_error,omitempty"`
	UpdatedBy            string            `json:"updated_by,omitempty"`
	UpdatedAt            time.Time         `json:"updated_at"`
}

// LegacyHookManager abstracts listing, removing, and restoring legacy Wasm branch hooks for a repository.
type LegacyHookManager interface {
	ListLegacyHooks(ctx context.Context, tenantID, repoID string) ([]string, error)
	RemoveLegacyHooks(ctx context.Context, tenantID, repoID string, hookIDs []string) error
	RestoreLegacyHooks(ctx context.Context, tenantID, repoID string, hookIDs []string) error
}

// NativeChainVerifier checks that Core's native ruleset chain is live with the expected scope bundles
// before legacy Wasm hooks are removed.
type NativeChainVerifier interface {
	VerifyNativeChainLive(ctx context.Context, tenantID, repoID string, expectedScopes map[RulesetScopeRef]string) error
}

// CutoverStore persists per-repository cutover state with tenant isolation.
type CutoverStore interface {
	GetRepoCutoverStatus(ctx context.Context, tenantID, repoID string) (*RepoCutoverStatus, error)
	UpsertRepoCutoverStatus(ctx context.Context, status *RepoCutoverStatus) error
}

// MemoryCutoverStore is a thread-safe, tenant-isolated CutoverStore for unit tests and local dev.
type MemoryCutoverStore struct {
	mu       sync.RWMutex
	statuses map[string]*RepoCutoverStatus // key: tenant|repo
}

// NewMemoryCutoverStore creates an empty MemoryCutoverStore.
func NewMemoryCutoverStore() *MemoryCutoverStore {
	return &MemoryCutoverStore{
		statuses: make(map[string]*RepoCutoverStatus),
	}
}

func (s *MemoryCutoverStore) GetRepoCutoverStatus(_ context.Context, tenantID, repoID string) (*RepoCutoverStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.statuses[entityKey(tenantID, repoID)]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneCutoverStatus(st), nil
}

func (s *MemoryCutoverStore) UpsertRepoCutoverStatus(_ context.Context, status *RepoCutoverStatus) error {
	if status == nil || strings.TrimSpace(status.TenantID) == "" || strings.TrimSpace(status.RepoID) == "" {
		return fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statuses[entityKey(status.TenantID, status.RepoID)] = cloneCutoverStatus(status)
	return nil
}

func cloneCutoverStatus(in *RepoCutoverStatus) *RepoCutoverStatus {
	if in == nil {
		return nil
	}
	cp := *in
	if in.ScopeBundleSHAs != nil {
		cp.ScopeBundleSHAs = make(map[string]string, len(in.ScopeBundleSHAs))
		for k, v := range in.ScopeBundleSHAs {
			cp.ScopeBundleSHAs[k] = v
		}
	}
	if in.LegacyHookIDs != nil {
		cp.LegacyHookIDs = append([]string(nil), in.LegacyHookIDs...)
	}
	return &cp
}

// MemoryLegacyHookManager is a thread-safe LegacyHookManager for unit tests and local dev.
type MemoryLegacyHookManager struct {
	mu        sync.RWMutex
	hooks     map[string][]string // key: tenant|repo
	removeErr error
}

// NewMemoryLegacyHookManager initializes an empty MemoryLegacyHookManager.
func NewMemoryLegacyHookManager() *MemoryLegacyHookManager {
	return &MemoryLegacyHookManager{
		hooks: make(map[string][]string),
	}
}

// SeedLegacyHooks registers legacy Wasm hook IDs for a repository.
func (m *MemoryLegacyHookManager) SeedLegacyHooks(tenantID, repoID string, hookIDs []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hooks[entityKey(tenantID, repoID)] = sortedStringsCopy(hookIDs)
}

func (m *MemoryLegacyHookManager) ListLegacyHooks(_ context.Context, tenantID, repoID string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]string(nil), m.hooks[entityKey(tenantID, repoID)]...), nil
}

func (m *MemoryLegacyHookManager) RemoveLegacyHooks(_ context.Context, tenantID, repoID string, hookIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.removeErr != nil {
		return m.removeErr
	}
	removeSet := make(map[string]struct{}, len(hookIDs))
	for _, h := range hookIDs {
		removeSet[h] = struct{}{}
	}
	key := entityKey(tenantID, repoID)
	existing := m.hooks[key]
	kept := make([]string, 0, len(existing))
	for _, h := range existing {
		if _, drop := removeSet[h]; !drop {
			kept = append(kept, h)
		}
	}
	m.hooks[key] = kept
	return nil
}

func (m *MemoryLegacyHookManager) RestoreLegacyHooks(_ context.Context, tenantID, repoID string, hookIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := entityKey(tenantID, repoID)
	combined := append(append([]string(nil), m.hooks[key]...), hookIDs...)
	m.hooks[key] = sortedStringsCopy(combined)
	return nil
}

// MemoryNativeChainVerifier verifies that every expected scope's bundle_sha256 is published in MemoryCoreAdminClient.
type MemoryNativeChainVerifier struct {
	mu        sync.RWMutex
	coreAdmin *MemoryCoreAdminClient
	failErr   error
	OnVerify  func(tenantID, repoID string)
}

// NewMemoryNativeChainVerifier creates a NativeChainVerifier backed by coreAdmin.
func NewMemoryNativeChainVerifier(coreAdmin *MemoryCoreAdminClient) *MemoryNativeChainVerifier {
	return &MemoryNativeChainVerifier{coreAdmin: coreAdmin}
}

// SetFailErr injects a verification failure for rollback testing.
func (v *MemoryNativeChainVerifier) SetFailErr(err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.failErr = err
}

func (v *MemoryNativeChainVerifier) VerifyNativeChainLive(_ context.Context, tenantID, repoID string, expectedScopes map[RulesetScopeRef]string) error {
	v.mu.RLock()
	failErr := v.failErr
	onVerify := v.OnVerify
	v.mu.RUnlock()

	if onVerify != nil {
		onVerify(tenantID, repoID)
	}
	if failErr != nil {
		return failErr
	}
	if v.coreAdmin == nil {
		return errors.New("core admin client not configured for native chain verification")
	}
	for scope, wantSHA := range expectedScopes {
		pub, ok := v.coreAdmin.GetPublishedPolicy(tenantID, scope.ScopeType, scope.ScopeID)
		if !ok {
			return fmt.Errorf("scope %s/%s not live in Core", scope.ScopeType, scope.ScopeID)
		}
		if subtle.ConstantTimeCompare([]byte(pub.BundleSHA256), []byte(wantSHA)) != 1 {
			return fmt.Errorf("scope %s/%s bundle_sha256 mismatch: live=%q want=%q", scope.ScopeType, scope.ScopeID, pub.BundleSHA256, wantSHA)
		}
		if pub.FailMode != CorePolicyFailModeClosed {
			return fmt.Errorf("scope %s/%s fail_mode=%q, want closed", scope.ScopeType, scope.ScopeID, pub.FailMode)
		}
	}
	return nil
}

// CutoverOrchestratorConfig configures CutoverOrchestrator dependencies.
type CutoverOrchestratorConfig struct {
	Publisher   *PolicyPublisher
	RepoDir     RepoDirectory
	LegacyHooks LegacyHookManager
	Verifier    NativeChainVerifier
	Store       CutoverStore
	AuditSink   ConfigAuditSink
	Now         func() time.Time
}

// CutoverOrchestrator safely switches individual repositories from legacy Wasm branch hooks
// to Core's native ruleset chain without ever leaving a protected repository unprotected.
type CutoverOrchestrator struct {
	publisher   *PolicyPublisher
	repoDir     RepoDirectory
	legacyHooks LegacyHookManager
	verifier    NativeChainVerifier
	store       CutoverStore
	auditSink   ConfigAuditSink
	now         func() time.Time
}

// NewCutoverOrchestrator constructs a CutoverOrchestrator with safe defaults.
func NewCutoverOrchestrator(cfg CutoverOrchestratorConfig) *CutoverOrchestrator {
	st := cfg.Store
	if st == nil {
		st = NewMemoryCutoverStore()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &CutoverOrchestrator{
		publisher:   cfg.Publisher,
		repoDir:     cfg.RepoDir,
		legacyHooks: cfg.LegacyHooks,
		verifier:    cfg.Verifier,
		store:       st,
		auditSink:   cfg.AuditSink,
		now:         nowFn,
	}
}

// GetStatus returns the repository's cutover status, defaulting to legacy (badge visible) if never cut over.
func (o *CutoverOrchestrator) GetStatus(ctx context.Context, tenantID, repoID string) (*RepoCutoverStatus, error) {
	tenantID = strings.TrimSpace(tenantID)
	repoID = strings.TrimSpace(repoID)
	if tenantID == "" || repoID == "" {
		return nil, fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	st, err := o.store.GetRepoCutoverStatus(ctx, tenantID, repoID)
	if errors.Is(err, ErrNotFound) {
		return &RepoCutoverStatus{
			TenantID:             tenantID,
			RepoID:               repoID,
			State:                CutoverStateLegacy,
			PushEnforced:         false,
			ShowNotEnforcedBadge: true,
			UpdatedAt:            o.now(),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return st, nil
}

// CutoverRepo publishes all scopes in the repository's ancestor chain, verifies the native chain is live,
// and ONLY THEN removes legacy Wasm hooks and clears the "Not enforced on push yet" badge.
// If any publish or verification step fails, legacy hooks are preserved intact and state rolls back safely.
func (o *CutoverOrchestrator) CutoverRepo(ctx context.Context, tenantID, repoID, actorID string) (*RepoCutoverStatus, error) {
	if o == nil || o.publisher == nil {
		return nil, errors.New("cutover orchestrator requires a configured PolicyPublisher")
	}
	tenantID = strings.TrimSpace(tenantID)
	repoID = strings.TrimSpace(repoID)
	if tenantID == "" || repoID == "" {
		return nil, fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}

	before, err := o.GetStatus(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}

	var legacyHookIDs []string
	if o.legacyHooks != nil {
		legacyHookIDs, err = o.legacyHooks.ListLegacyHooks(ctx, tenantID, repoID)
		if err != nil {
			return nil, fmt.Errorf("list legacy hooks for %s: %w", repoID, err)
		}
	}

	scopes := o.resolveScopeChain(ctx, tenantID, repoID)
	publishingStatus := &RepoCutoverStatus{
		TenantID:             tenantID,
		RepoID:               repoID,
		State:                CutoverStatePublishing,
		PushEnforced:         false,
		ShowNotEnforcedBadge: true,
		LegacyHookIDs:        legacyHookIDs,
		LegacyHooksRemoved:   false,
		UpdatedBy:            strings.TrimSpace(actorID),
		UpdatedAt:            o.now(),
	}
	if err := o.store.UpsertRepoCutoverStatus(ctx, publishingStatus); err != nil {
		return nil, err
	}

	expectedScopes := make(map[RulesetScopeRef]string, len(scopes))
	bundleMap := make(map[string]string, len(scopes))
	var repoBundleSHA string

	for _, sc := range scopes {
		res, pubErr := o.publisher.PublishScope(ctx, tenantID, sc.ScopeType, sc.ScopeID)
		if pubErr != nil {
			o.recordRollback(ctx, tenantID, repoID, actorID, legacyHookIDs, bundleMap, fmt.Sprintf("publish %s/%s failed: %v", sc.ScopeType, sc.ScopeID, pubErr))
			return nil, fmt.Errorf("cutover publish %s/%s failed (legacy hooks preserved): %w", sc.ScopeType, sc.ScopeID, pubErr)
		}
		expectedScopes[sc] = res.BundleSHA256
		bundleMap[string(sc.ScopeType)+":"+sc.ScopeID] = res.BundleSHA256
		if sc.ScopeType == RulesetScopeRepo && sc.ScopeID == repoID {
			repoBundleSHA = res.BundleSHA256
		}
	}

	verifyingStatus := cloneCutoverStatus(publishingStatus)
	verifyingStatus.State = CutoverStateVerifying
	verifyingStatus.ScopeBundleSHAs = bundleMap
	verifyingStatus.UpdatedAt = o.now()
	if err := o.store.UpsertRepoCutoverStatus(ctx, verifyingStatus); err != nil {
		return nil, err
	}

	if o.verifier != nil {
		if verifyErr := o.verifier.VerifyNativeChainLive(ctx, tenantID, repoID, expectedScopes); verifyErr != nil {
			o.recordRollback(ctx, tenantID, repoID, actorID, legacyHookIDs, bundleMap, fmt.Sprintf("verify native chain failed: %v", verifyErr))
			return nil, fmt.Errorf("cutover verification failed (legacy hooks preserved): %w", verifyErr)
		}
	}

	// Native chain is verified live: now safely remove legacy Wasm hooks.
	if o.legacyHooks != nil && len(legacyHookIDs) > 0 {
		if rmErr := o.legacyHooks.RemoveLegacyHooks(ctx, tenantID, repoID, legacyHookIDs); rmErr != nil {
			o.recordRollback(ctx, tenantID, repoID, actorID, legacyHookIDs, bundleMap, fmt.Sprintf("remove legacy hooks failed: %v", rmErr))
			return nil, fmt.Errorf("remove legacy hooks failed: %w", rmErr)
		}
	}

	activeStatus := &RepoCutoverStatus{
		TenantID:             tenantID,
		RepoID:               repoID,
		State:                CutoverStateNativeActive,
		PushEnforced:         true,
		ShowNotEnforcedBadge: false,
		ScopeBundleSHAs:      bundleMap,
		LegacyHookIDs:        legacyHookIDs,
		LegacyHooksRemoved:   true,
		UpdatedBy:            strings.TrimSpace(actorID),
		UpdatedAt:            o.now(),
	}
	if err := o.store.UpsertRepoCutoverStatus(ctx, activeStatus); err != nil {
		return nil, err
	}

	o.emitCutoverAudit(ctx, tenantID, repoID, actorID, before, activeStatus, repoBundleSHA)
	return activeStatus, nil
}

// RollbackRepo restores legacy Wasm hooks BEFORE reverting cutover state to rolled_back,
// guaranteeing zero unprotected window on rollback.
func (o *CutoverOrchestrator) RollbackRepo(ctx context.Context, tenantID, repoID, actorID, reason string) (*RepoCutoverStatus, error) {
	tenantID = strings.TrimSpace(tenantID)
	repoID = strings.TrimSpace(repoID)
	if tenantID == "" || repoID == "" {
		return nil, fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	before, err := o.GetStatus(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}
	if o.legacyHooks != nil && len(before.LegacyHookIDs) > 0 {
		if err := o.legacyHooks.RestoreLegacyHooks(ctx, tenantID, repoID, before.LegacyHookIDs); err != nil {
			return nil, fmt.Errorf("restore legacy hooks during rollback: %w", err)
		}
	}
	rolledBack := &RepoCutoverStatus{
		TenantID:             tenantID,
		RepoID:               repoID,
		State:                CutoverStateRolledBack,
		PushEnforced:         false,
		ShowNotEnforcedBadge: true,
		ScopeBundleSHAs:      before.ScopeBundleSHAs,
		LegacyHookIDs:        before.LegacyHookIDs,
		LegacyHooksRemoved:   false,
		LastError:            strings.TrimSpace(reason),
		UpdatedBy:            strings.TrimSpace(actorID),
		UpdatedAt:            o.now(),
	}
	if err := o.store.UpsertRepoCutoverStatus(ctx, rolledBack); err != nil {
		return nil, err
	}
	o.emitCutoverAudit(ctx, tenantID, repoID, actorID, before, rolledBack, before.ScopeBundleSHAs["repo:"+repoID])
	return rolledBack, nil
}

func (o *CutoverOrchestrator) recordRollback(
	ctx context.Context,
	tenantID, repoID, actorID string,
	legacyHookIDs []string,
	bundleMap map[string]string,
	errMsg string,
) {
	_ = o.store.UpsertRepoCutoverStatus(ctx, &RepoCutoverStatus{
		TenantID:             tenantID,
		RepoID:               repoID,
		State:                CutoverStateRolledBack,
		PushEnforced:         false,
		ShowNotEnforcedBadge: true,
		ScopeBundleSHAs:      bundleMap,
		LegacyHookIDs:        legacyHookIDs,
		LegacyHooksRemoved:   false,
		LastError:            errMsg,
		UpdatedBy:            strings.TrimSpace(actorID),
		UpdatedAt:            o.now(),
	})
}

func (o *CutoverOrchestrator) resolveScopeChain(ctx context.Context, tenantID, repoID string) []RulesetScopeRef {
	var scopes []RulesetScopeRef
	if o.repoDir != nil {
		if meta, err := o.repoDir.GetRepoMetadata(ctx, tenantID, repoID); err == nil && meta != nil {
			ancs := append([]OrgAncestor(nil), meta.OrgAncestors...)
			sort.Slice(ancs, func(i, j int) bool { return ancs[i].Depth < ancs[j].Depth })
			for _, a := range ancs {
				if strings.TrimSpace(a.OrgID) != "" {
					scopes = append(scopes, RulesetScopeRef{ScopeType: RulesetScopeOrg, ScopeID: a.OrgID})
				}
			}
		}
	}
	scopes = append(scopes, RulesetScopeRef{ScopeType: RulesetScopeRepo, ScopeID: repoID})
	return scopes
}

func (o *CutoverOrchestrator) emitCutoverAudit(
	ctx context.Context,
	tenantID, repoID, actorID string,
	before, after *RepoCutoverStatus,
	bundleSHA256 string,
) {
	if o.auditSink == nil {
		return
	}
	if !tenant.Match(tenantID, after.TenantID) {
		return
	}
	beforeRaw, err := marshalAuditSnapshot(before)
	if err != nil {
		return
	}
	afterRaw, err := marshalAuditSnapshot(after)
	if err != nil {
		return
	}
	rawID, err := id.NewID()
	if err != nil {
		return
	}
	o.auditSink.RecordConfigMutation(ctx, &RulesetAuditLogRecord{
		TenantID:     tenantID,
		ID:           "ral_" + rawID,
		Action:       AuditActionEnforcementChange,
		ActorID:      strings.TrimSpace(actorID),
		ActorKind:    AuditActorHuman,
		ScopeType:    RulesetScopeRepo,
		ScopeID:      repoID,
		BeforeJSON:   beforeRaw,
		AfterJSON:    afterRaw,
		BundleSHA256: strings.TrimSpace(bundleSHA256),
		DedupID:      fmt.Sprintf("cutover:%s:%s:%s", repoID, after.State, rawID),
		OccurredAt:   o.now().UTC().Truncate(time.Microsecond),
	})
}
