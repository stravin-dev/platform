package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

var (
	// ErrPolicyDigestStale indicates a bypass digest mismatch (HTTP 409 POLICY_DIGEST_STALE).
	ErrPolicyDigestStale = errors.New("evaluated policy digest is stale")
	// ErrMergeAbortedConcurrent indicates a concurrent ref/head/policy change during DecideAndLand (HTTP 409 MERGE_ABORTED_CONCURRENT_UPDATE).
	ErrMergeAbortedConcurrent = errors.New("merge aborted due to concurrent update")
	// ErrBypassNotAuthorized indicates bypass is not enabled or caller lacks bypass authority (HTTP 422 BYPASS_NOT_AUTHORIZED).
	ErrBypassNotAuthorized = errors.New("bypass not authorized")
	// ErrBypassReasonRequired indicates a missing bypass justification (HTTP 422 BYPASS_REASON_REQUIRED).
	ErrBypassReasonRequired = errors.New("bypass reason required")
	// ErrBypassDisallowedAuthor indicates the PR author/initiator/last pusher cannot bypass (HTTP 422 BYPASS_DISALLOWED_FOR_AUTHOR).
	ErrBypassDisallowedAuthor = errors.New("bypass disallowed for PR author or initiator")
	// ErrGateUnavailable indicates fail-closed unavailability (HTTP 503 GATE_UNAVAILABLE).
	ErrGateUnavailable = errors.New("merging is temporarily unavailable")
)

// MergeAPIError carries structured review-gate.md §4.4 error responses.
type MergeAPIError struct {
	HTTPStatus            int                `json:"-"`
	Code                  string             `json:"code"`
	ErrorMsg              string             `json:"error"`
	EvaluatedPolicyDigest string             `json:"evaluated_policy_digest,omitempty"`
	UnmetRequirements     []UnmetRequirement `json:"unmet_requirements,omitempty"`
	BlockingRuleIDs       []string           `json:"blocking_rule_ids,omitempty"`
	Err                   error              `json:"-"`
}

func (e *MergeAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.ErrorMsg != "" {
		return e.ErrorMsg
	}
	return e.Code
}

func (e *MergeAPIError) Unwrap() error {
	if e != nil && e.Err != nil {
		return e.Err
	}
	return nil
}

// BatchEligibilityRequestItem identifies one PR (and pinned head_oid) in a batch eligibility read.
type BatchEligibilityRequestItem struct {
	PullRequestID string `json:"pr_id"`
	HeadOID       string `json:"head_oid,omitempty"`
}

// LiveEligibilityProvider fetches authoritative ADR-0007 PR eligibility snapshots (single and batch)
// from stravin-review for DecideAndLand and POST /v1/policies/evaluate.
type LiveEligibilityProvider interface {
	GetLivePREligibility(ctx context.Context, tenantID, repoID, prID, headOID, actorID string) (*PREvaluationFacts, error)
	BatchGetLivePREligibility(ctx context.Context, tenantID, repoID string, items []BatchEligibilityRequestItem, actorID string) ([]*PREvaluationFacts, error)
}

// CommitChecksProvider fetches latest check conclusions with workflow provenance and checks_state_rev
// from stravin-run (GET /v1/repos/{repo_id}/commits/{commit_oid}/checks).
type CommitChecksProvider interface {
	GetCommitChecks(ctx context.Context, tenantID, repoID, commitOID string) ([]CommitCheckFact, int64, error)
}

// PRContentProvider fetches a PR's effective new objects and commits (without the push time budget)
// for Push content and Branch A4 metadata/signature rule evaluation inside Gate's merge executor
// (ADR-0007 §2.1 A4, §2.3, §5.4).
type PRContentProvider interface {
	GetPRContent(ctx context.Context, tenantID, repoID, prID, baseOID, headOID, actorID string) (*PRContentFacts, error)
}

// PrincipalFactProvider resolves live repo roles, actor_kind, and team memberships server-side from stravin-auth.
type PrincipalFactProvider interface {
	ResolvePrincipalsForRepo(ctx context.Context, tenantID, repoID string, principalIDs []string) (map[string]PrincipalFact, error)
}

// OrgPrincipalFactProvider resolves live org-scope principal facts and ancestor org IDs
// directly from stravin-auth without requiring a repository under that org.
type OrgPrincipalFactProvider interface {
	ResolvePrincipalsForOrg(ctx context.Context, tenantID, orgID string, principalIDs []string) ([]string, map[string]PrincipalFact, error)
}

// TerminalAuditSink receives terminal LANDED merge decisions asynchronously (never called for ABORTED merges).
type TerminalAuditSink interface {
	RecordLandedMerge(ctx context.Context, decision *MergeDecision, outcome *RulesetEvaluationOutcome)
}

// HTTPPrincipalFactProvider resolves live principal facts from stravin-auth
// POST /v1/auth/principals/resolve-for-repo and POST /v1/auth/principals/resolve-for-org.
type HTTPPrincipalFactProvider struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPPrincipalFactProvider constructs an HTTPPrincipalFactProvider targeting stravin-auth.
func NewHTTPPrincipalFactProvider(baseURL string, client *http.Client) *HTTPPrincipalFactProvider {
	if client == nil {
		client = telemetry.NewHTTPClient(3 * time.Second)
	}
	return &HTTPPrincipalFactProvider{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Client:  client,
	}
}

func (p *HTTPPrincipalFactProvider) ResolvePrincipalsForRepo(ctx context.Context, tenantID, repoID string, principalIDs []string) (map[string]PrincipalFact, error) {
	_, facts, err := p.resolvePrincipalsHTTP(ctx, tenantID, "/v1/auth/principals/resolve-for-repo", "repo_id", repoID, principalIDs)
	return facts, err
}

func (p *HTTPPrincipalFactProvider) ResolvePrincipalsForOrg(ctx context.Context, tenantID, orgID string, principalIDs []string) ([]string, map[string]PrincipalFact, error) {
	return p.resolvePrincipalsHTTP(ctx, tenantID, "/v1/auth/principals/resolve-for-org", "org_id", orgID, principalIDs)
}

func (p *HTTPPrincipalFactProvider) resolvePrincipalsHTTP(ctx context.Context, tenantID, endpoint, scopeField, scopeID string, principalIDs []string) ([]string, map[string]PrincipalFact, error) {
	ids := dedupeTrimStrings(principalIDs)
	out := make(map[string]PrincipalFact, len(ids))
	if len(ids) == 0 {
		return nil, out, nil
	}
	if p == nil || p.BaseURL == "" {
		return nil, out, nil
	}
	payload, err := json.Marshal(map[string]any{
		scopeField:      scopeID,
		"principal_ids": ids,
	})
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+endpoint, bytes.NewReader(payload)) //nolint:gosec // operator-configured stravin-auth URL
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := p.Client.Do(req) //nolint:gosec // operator-configured stravin-auth endpoint
	if err != nil {
		return nil, nil, fmt.Errorf("resolve principals from stravin-auth: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, nil, fmt.Errorf("stravin-auth %s returned HTTP %d", endpoint, resp.StatusCode)
	}
	type wireOrgScopeRole struct {
		OrgID string `json:"org_id"`
		Role  string `json:"role"`
	}
	type wirePrincipalFact struct {
		PrincipalID     string             `json:"principal_id"`
		ActorKind       string             `json:"actor_kind"`
		OnBehalfOf      string             `json:"on_behalf_of"`
		RepoRole        string             `json:"repo_role"`
		TeamIDs         []string           `json:"team_ids"`
		OrgRoles        []wireOrgScopeRole `json:"org_roles"`
		AuditViewScopes []string           `json:"audit_view_scopes"`
	}
	var body struct {
		OrgAncestorIDs []string            `json:"org_ancestor_ids"`
		Principals     []wirePrincipalFact `json:"principals"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, nil, err
	}
	for _, wp := range body.Principals {
		pid := strings.TrimSpace(wp.PrincipalID)
		var orgRoles map[string]string
		if len(wp.OrgRoles) > 0 {
			orgRoles = make(map[string]string, len(wp.OrgRoles))
			for _, or := range wp.OrgRoles {
				if oid := strings.TrimSpace(or.OrgID); oid != "" {
					orgRoles[oid] = strings.TrimSpace(or.Role)
				}
			}
		}
		out[pid] = PrincipalFact{
			PrincipalID:     pid,
			ActorKind:       wp.ActorKind,
			OnBehalfOf:      strings.TrimSpace(wp.OnBehalfOf),
			RepoRole:        wp.RepoRole,
			TeamIDs:         wp.TeamIDs,
			OrgRoles:        orgRoles,
			OrgAncestorIDs:  body.OrgAncestorIDs,
			AuditViewScopes: wp.AuditViewScopes,
		}
	}
	return body.OrgAncestorIDs, out, nil
}

// EvaluatePRPoliciesInput is the ADR-0007 §4.7 / review-gate.md §4.3 dry-run evaluation request.
type EvaluatePRPoliciesInput struct {
	RepoID         string `json:"repo_id"`
	PullRequestID  string `json:"pr_id"`
	TargetRef      string `json:"target_ref"`
	BaseOID        string `json:"base_oid"`
	HeadOID        string `json:"head_oid"`
	ReviewStateRev int64  `json:"review_state_rev"`
	MergeMethod    string `json:"merge_method,omitempty"`
	ViewerID       string `json:"viewer_id,omitempty"`
	IsQueueLand    bool   `json:"is_queue_land,omitempty"`
}

// DecideAndLandInput drives the single merge executor for both POST /v1/merges and queue lands (ADR-0007 §0.2).
type DecideAndLandInput struct {
	TenantID              string                        `json:"tenant_id,omitempty"`
	RepoID                string                        `json:"repo_id"`
	PullRequestID         string                        `json:"pr_id"`
	StackItems            []BatchEligibilityRequestItem `json:"stack_items,omitempty"`
	QueueEntryID          string                        `json:"queue_entry_id,omitempty"`
	TargetRef             string                        `json:"target_ref"`
	HeadOID               string                        `json:"head_oid"`
	MergeMethod           string                        `json:"merge_method,omitempty"`
	CommitMessage         string                        `json:"commit_message,omitempty"`
	ActorID               string                        `json:"actor_id,omitempty"`
	IdempotencyKey        string                        `json:"idempotency_key,omitempty"`
	IsQueueLand           bool                          `json:"is_queue_land,omitempty"`
	SpeculativeBaseOID    string                        `json:"speculative_base_oid,omitempty"`
	SpeculativeCommitOID  string                        `json:"speculative_commit_oid,omitempty"`
	BypassRuleIDs         []string                      `json:"bypass_rule_ids,omitempty"`
	BypassAllFailing      bool                          `json:"bypass_all_failing,omitempty"`
	AcknowledgedRuleIDs   []string                      `json:"acknowledged_rule_ids,omitempty"`
	BypassReason          string                        `json:"bypass_reason,omitempty"`
	EvaluatedPolicyDigest string                        `json:"evaluated_policy_digest,omitempty"`
	BypassValidatedAtEnq  bool                          `json:"-"`
	BypassRulesetVersions []RulesetVersionSnapshot      `json:"-"`
}

// DecideAndLandResult is returned by POST /v1/merges and shared queue lands (review-gate.md §4.2).
type DecideAndLandResult struct {
	DecisionID            string         `json:"decision_id"`
	MergedCommitOID       string         `json:"merged_commit_oid"`
	ResultOID             string         `json:"result_oid"`
	ExpectedBaseOID       string         `json:"expected_base_oid"`
	EvaluatedHeadOID      string         `json:"evaluated_head_oid"`
	EvaluatedPolicyDigest string         `json:"evaluated_policy_digest"`
	EnforcedResult        EnforcedResult `json:"enforced_result"`
	ShadowResult          ShadowResult   `json:"shadow_result"`
	BypassedRuleIDs       []string       `json:"bypassed_rule_ids"`
	ExemptedRuleIDs       []string       `json:"exempted_rule_ids,omitempty"`
	ReusedSpeculative     bool           `json:"reused_speculative,omitempty"`
	MergeToken            string         `json:"-"`
}

// EvaluatePRPolicies evaluates matching rulesets for a PR using the viewer-independent Valkey cache
// (1 Valkey RTT, 0 Review/Run RPCs on warm hits), singleflight on (pr_id, base_oid, head_oid),
// and in-memory per-viewer bypass overlay (ADR-0007 §4.7).
func (s *Service) EvaluatePRPolicies(ctx context.Context, in EvaluatePRPoliciesInput) (*RulesetEvaluationOutcome, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID := strings.TrimSpace(in.RepoID)
	prID := strings.TrimSpace(in.PullRequestID)
	targetRef := normalizeFullBranchRef(in.TargetRef)
	baseOID := strings.TrimSpace(in.BaseOID)
	headOID := strings.TrimSpace(in.HeadOID)
	if repoID == "" || prID == "" || targetRef == "" {
		return nil, fmt.Errorf("%w: repo_id, pr_id, and target_ref are required", ErrInvalidArgument)
	}

	if actorIDFromContext(ctx) == "" && strings.TrimSpace(in.ViewerID) != "" {
		ctx = withActorID(ctx, in.ViewerID)
	}

	// Fast path: 1 Valkey RTT lookup when base_oid and head_oid are supplied by Review (0 Review/Run RPCs on warm hits).
	var cachedRV, cachedCR string
	if s.evalCache != nil && baseOID != "" && headOID != "" {
		if cached, rv, cr, hit, cacheErr := s.evalCache.Lookup(ctx, tenantID, repoID, prID, baseOID, headOID, in.ReviewStateRev); cacheErr == nil && hit && cached != nil {
			return s.applyViewerBypassOverlayForRequest(ctx, tenantID, repoID, targetRef, cached, in.ViewerID, nil, nil), nil
		} else {
			cachedRV, cachedCR = rv, cr
		}
	}

	// Cache miss: coalesce concurrent misses for the exact (tenant, repo, pr_id, base_oid, head_oid).
	var missRulesets []*Ruleset
	var missPR *PREvaluationFacts
	outcome, err := s.evalCoalescer.Do(tenantID, repoID, prID, baseOID, headOID, func() (*RulesetEvaluationOutcome, error) {
		facts, rulesets, rulesetSetVer, checks, checksRev, expectedBase, principals, err := s.fetchEvalFactsParallel(
			ctx, tenantID, repoID, prID, targetRef, baseOID, headOID, in.ViewerID,
		)
		if err != nil {
			return nil, err
		}
		missRulesets = rulesets
		missPR = facts
		effBase := baseOID
		if effBase == "" {
			effBase = expectedBase
		}
		effHead := headOID
		if effHead == "" {
			effHead = facts.HeadCommitOID
		}

		evaluated := EvaluateRulesets(RulesetEvalRequest{
			TenantID:        tenantID,
			RepoID:          repoID,
			TargetRef:       targetRef,
			ExpectedBaseOID: effBase,
			HeadOID:         effHead,
			MergeMethod:     in.MergeMethod,
			IsQueueLand:     in.IsQueueLand,
			Rulesets:        rulesets,
			PR:              *facts,
			Checks:          checks,
			Principals:      principals,
		})

		if s.evalCache != nil && effBase != "" && effHead != "" {
			rv := cachedRV
			if rv == "" || rv == "0" {
				rv = rulesetSetVer
				if rv != "" {
					_ = s.evalCache.SetRulesetSetVersion(ctx, tenantID, repoID, rv)
				}
			}
			cr := cachedCR
			if cr == "" || cr == "0" {
				if checksRev > 0 {
					cr = fmt.Sprintf("%d", checksRev)
					_ = s.evalCache.BumpChecksStateRev(ctx, tenantID, repoID, effHead, checksRev)
				}
			}
			revToStore := in.ReviewStateRev
			if revToStore == 0 && facts.ReviewStateRev > 0 {
				revToStore = facts.ReviewStateRev
			}
			_ = s.evalCache.Store(ctx, tenantID, repoID, prID, effBase, effHead, rv, revToStore, cr, evaluated, DefaultEvalCacheTTL)
		}
		return evaluated, nil
	})
	if err != nil {
		return nil, err
	}
	return s.applyViewerBypassOverlayForRequest(ctx, tenantID, repoID, targetRef, outcome, in.ViewerID, missRulesets, missPR), nil
}

// applyViewerBypassOverlayForRequest computes per-viewer bypass metadata in memory without mutating
// or polluting the shared Valkey evaluation cache (ADR-0007 §4.7).
func (s *Service) applyViewerBypassOverlayForRequest(
	ctx context.Context,
	tenantID, repoID, targetRef string,
	cached *RulesetEvaluationOutcome,
	viewerID string,
	rulesets []*Ruleset,
	pr *PREvaluationFacts,
) *RulesetEvaluationOutcome {
	if cached == nil {
		return nil
	}
	if !s.bypassEnabled {
		return ApplyViewerBypassOverlay(cached, nil)
	}
	viewerID = strings.TrimSpace(viewerID)
	if viewerID == "" {
		viewerID = actorIDFromContext(ctx)
	}
	if len(rulesets) == 0 && len(cached.FailingRuleIDs) > 0 {
		loaded, _, err := s.loadMatchedBranchRulesets(ctx, tenantID, repoID, targetRef)
		if err == nil {
			rulesets = loaded
		}
	}
	var viewerFact *PrincipalFact
	if viewerID != "" {
		if resolved, err := s.resolvePrincipals(ctx, tenantID, repoID, []string{viewerID}); err == nil {
			if pf, ok := resolved[viewerID]; ok {
				viewerFact = &pf
			}
		}
	}
	var repoMeta *RepoMetadata
	if meta, ok := s.resolveRepoMetadata(ctx, tenantID, repoID); ok {
		repoMeta = &meta
	}
	return ApplyViewerBypassOverlayWithConfig(ctx, tenantID, cached, true, rulesets, viewerFact, pr, repoMeta, s.teamDir)
}

// DecideAndLand is the single merge executor shared by POST /v1/merges and merge-queue lands (ADR-0007 §0.2).
// Always re-reads live eligibility, evaluates every PR in FULL_STACK_ATOMIC groups, reuses unchanged-base
// speculative commits on queue lands, mints a <=60s Gate Merge Token, re-checks policy_version, executes
// AtomicRefCAS, and commits LANDED (or ABORTED with zero audit rows on concurrent updates).
func (s *Service) DecideAndLand(ctx context.Context, in DecideAndLandInput) (*DecideAndLandResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if in.TenantID != "" && !tenant.Match(tenantID, in.TenantID) {
		return nil, ErrTenantMismatch
	}
	repoID := strings.TrimSpace(in.RepoID)
	prID := strings.TrimSpace(in.PullRequestID)
	targetRef := normalizeFullBranchRef(in.TargetRef)
	headOID := strings.TrimSpace(in.HeadOID)
	if repoID == "" || targetRef == "" {
		return nil, fmt.Errorf("%w: repo_id and target_ref are required", ErrInvalidArgument)
	}
	if prID == "" && len(in.StackItems) == 0 {
		return nil, fmt.Errorf("%w: pr_id or stack_items is required", ErrInvalidArgument)
	}

	if actorIDFromContext(ctx) == "" && strings.TrimSpace(in.ActorID) != "" {
		ctx = withActorID(ctx, in.ActorID)
	}
	actorID := strings.TrimSpace(in.ActorID)
	if actorID == "" {
		actorID = actorIDFromContext(ctx)
	}

	// Gate explicit bypass requests immediately when rulesets.bypass_enabled is false.
	if !s.bypassEnabled && (len(in.BypassRuleIDs) > 0 || in.BypassAllFailing) {
		return nil, &MergeAPIError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       "BYPASS_NOT_AUTHORIZED",
			ErrorMsg:   "rule bypass is not enabled (rulesets.bypass_enabled is false)",
			Err:        ErrBypassNotAuthorized,
		}
	}

	items := in.StackItems
	if len(items) == 0 {
		items = []BatchEligibilityRequestItem{{PullRequestID: prID, HeadOID: headOID}}
	}
	if prID == "" {
		prID = items[len(items)-1].PullRequestID
	}
	if headOID == "" {
		headOID = items[len(items)-1].HeadOID
	}

	// Step 1: Parallel fresh-fact reads (Review eligibility, Run checks, Core branch head, matched rulesets).
	checksCommitOID := headOID
	if in.IsQueueLand && strings.TrimSpace(in.SpeculativeCommitOID) != "" {
		checksCommitOID = strings.TrimSpace(in.SpeculativeCommitOID)
	}

	var (
		prFacts      []*PREvaluationFacts
		checks       []CommitCheckFact
		expectedBase string
		epoch        uint64
		matchedRules []*Ruleset
		initialVers  map[string]int64
		factMu       sync.Mutex
	)

	g, gCtx := errgroup.WithContext(ctx)

	g.Go(func() error {
		fetched, fErr := s.fetchLiveEligibilityItems(gCtx, tenantID, repoID, items, in.ActorID)
		if fErr != nil {
			return fErr
		}
		factMu.Lock()
		prFacts = fetched
		factMu.Unlock()
		return nil
	})

	g.Go(func() error {
		c, _, cErr := s.fetchCommitChecks(gCtx, tenantID, repoID, checksCommitOID)
		if cErr != nil {
			return cErr
		}
		factMu.Lock()
		checks = c
		factMu.Unlock()
		return nil
	})

	g.Go(func() error {
		base, ep, hErr := s.core.GetBranchHead(gCtx, tenantID, repoID, NormalizeBranchName(targetRef))
		if hErr != nil {
			return hErr
		}
		factMu.Lock()
		expectedBase = base
		epoch = ep
		factMu.Unlock()
		return nil
	})

	g.Go(func() error {
		rsList, vers, rErr := s.loadMatchedBranchRulesets(gCtx, tenantID, repoID, targetRef)
		if rErr != nil {
			return rErr
		}
		factMu.Lock()
		matchedRules = rsList
		initialVers = vers
		factMu.Unlock()
		return nil
	})

	if err := g.Wait(); err != nil {
		return nil, err
	}

	// Verify pinned head_oid for every PR (abort with zero audit rows if a concurrent push moved head_oid).
	for i, item := range items {
		if i >= len(prFacts) || prFacts[i] == nil {
			return nil, fmt.Errorf("%w: missing eligibility snapshot for PR %s", ErrEligibilityUnavailable, item.PullRequestID)
		}
		if item.HeadOID != "" && prFacts[i].HeadCommitOID != "" && prFacts[i].HeadCommitOID != item.HeadOID {
			return nil, s.recordAbortedDecision(ctx, tenantID, repoID, prID, in.QueueEntryID, targetRef, expectedBase, headOID, "", in.ActorID, "HEAD_OID_MOVED")
		}
	}
	if headOID == "" && len(prFacts) > 0 {
		headOID = prFacts[len(prFacts)-1].HeadCommitOID
	}

	// Resolve live principal roles/teams/actor_kind for all candidate principals and the executing actor in one call.
	principalIDs := collectCandidatePrincipals(prFacts)
	if actorID != "" {
		principalIDs = append(principalIDs, actorID)
	}
	principals, err := s.resolvePrincipals(ctx, tenantID, repoID, principalIDs)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve live principal facts: %w", ErrGateUnavailable, err)
	}

	// Enrich PR facts with effective new objects and commits when Push or A4 commit rules match.
	s.enrichPRFactsWithContent(ctx, tenantID, repoID, expectedBase, actorID, matchedRules, prFacts)

	// Step 2: Evaluate every PR independently (enforcing per-PR approvals & CODEOWNERS in FULL_STACK_ATOMIC).
	var combinedOutcome *RulesetEvaluationOutcome
	var allFailing []string
	var allUnmet []UnmetRequirement
	failingByPR := make(map[string][]*PREvaluationFacts)
	anyDraft := false
	shadowResult := ShadowResultNone

	for idx, pf := range prFacts {
		if pf.IsDraft {
			anyDraft = true
		}
		prChecks := checks
		// For multi-PR FULL_STACK_ATOMIC, tip checks govern the combined tip; each PR must pass its own approvals/CODEOWNERS/conversations.
		evalOut := EvaluateRulesets(RulesetEvalRequest{
			TenantID:        tenantID,
			RepoID:          repoID,
			TargetRef:       targetRef,
			ExpectedBaseOID: expectedBase,
			HeadOID:         pf.HeadCommitOID,
			MergeMethod:     in.MergeMethod,
			IsQueueLand:     in.IsQueueLand,
			Rulesets:        matchedRules,
			PR:              *pf,
			Checks:          prChecks,
			Principals:      principals,
		})
		if idx == len(prFacts)-1 {
			combinedOutcome = evalOut
		}
		if !evalOut.Mergeable {
			allFailing = append(allFailing, evalOut.FailingRuleIDs...)
			for _, rid := range evalOut.FailingRuleIDs {
				failingByPR[rid] = append(failingByPR[rid], pf)
			}
			for _, u := range evalOut.UnmetRequirements {
				msg := u.Message
				if len(prFacts) > 1 {
					msg = fmt.Sprintf("PR %s: %s", pf.PullRequestID, u.Message)
				}
				allUnmet = append(allUnmet, UnmetRequirement{Code: u.Code, Message: msg})
			}
		}
		if evalOut.ShadowResult == ShadowResultEvaluateFailed {
			shadowResult = ShadowResultEvaluateFailed
		} else if evalOut.ShadowResult == ShadowResultEvaluatePassed && shadowResult == ShadowResultNone {
			shadowResult = ShadowResultEvaluatePassed
		}
	}

	allFailing = dedupeTrimStrings(allFailing)
	digest := ComputeEvaluatedPolicyDigest(matchedRules, expectedBase, headOID, allFailing)
	enforcedResult := EnforcedResultPassed
	var bypassOutcome *BypassEvalOutcome

	if anyDraft && len(allUnmet) > 0 {
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusUnprocessableEntity,
			Code:                  "RULES_NOT_MET",
			ErrorMsg:              allUnmet[0].Message,
			EvaluatedPolicyDigest: digest,
			UnmetRequirements:     allUnmet,
			BlockingRuleIDs:       allFailing,
			Err:                   ErrPolicyIneligible,
		}
	}

	if len(allUnmet) > 0 || len(in.BypassRuleIDs) > 0 || in.BypassAllFailing {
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
		submittedDigest := in.EvaluatedPolicyDigest
		if in.IsQueueLand && in.BypassValidatedAtEnq && strings.TrimSpace(submittedDigest) != "" {
			// For Bypass & Enqueue entries whose digest was already validated at enqueue time,
			// allow base_oid advancement during queue wait ONLY when the matched rulesets'
			// (ruleset_id, policy_version) set and pinned head_oid still match the enqueue snapshot.
			currentVersions := snapshotRulesetVersions(matchedRules)
			if len(in.BypassRulesetVersions) == 0 ||
				!rulesetVersionSnapshotsEqual(in.BypassRulesetVersions, currentVersions) ||
				strings.TrimSpace(in.HeadOID) == "" ||
				strings.TrimSpace(in.HeadOID) != strings.TrimSpace(headOID) {
				return nil, &MergeAPIError{
					HTTPStatus:            http.StatusConflict,
					Code:                  "POLICY_DIGEST_STALE",
					ErrorMsg:              "ruleset policy_version or head_oid changed while waiting in merge queue; re-evaluate and re-enqueue",
					EvaluatedPolicyDigest: digest,
					BlockingRuleIDs:       allFailing,
					Err:                   ErrPolicyDigestStale,
				}
			}
			submittedDigest = digest
		}
		var bErr error
		bypassOutcome, bErr = EvaluateBypassRequest(ctx, BypassEvalRequest{
			TenantID:              tenantID,
			BypassEnabled:         s.bypassEnabled,
			Rulesets:              matchedRules,
			PRFacts:               prFacts,
			FailingRulesByPR:      failingByPR,
			FailingRuleIDs:        allFailing,
			UnmetRequirements:     allUnmet,
			EvaluatedPolicyDigest: digest,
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
			return nil, bErr
		}
		enforcedResult = bypassOutcome.EnforcedResult
		if combinedOutcome != nil {
			combinedOutcome = applyBypassAttributionsToOutcome(combinedOutcome, bypassOutcome)
		}
	}

	rawDecID, err := id.NewID()
	if err != nil {
		return nil, fmt.Errorf("generate decision_id: %w", err)
	}
	decisionID := "dec_" + rawDecID

	// Step 3: ComputeMergeTree — SKIP on queue lands that reuse an unchanged-base speculative commit (ADR-0007 §0.2 step 3).
	var resultOID string
	reusedSpeculative := false
	if in.IsQueueLand && strings.TrimSpace(in.SpeculativeCommitOID) != "" && strings.TrimSpace(in.SpeculativeBaseOID) == expectedBase {
		resultOID = strings.TrimSpace(in.SpeculativeCommitOID)
		reusedSpeculative = true
	} else {
		strategy := strings.ToLower(strings.TrimSpace(in.MergeMethod))
		if strategy == "" {
			strategy = "merge"
		}
		headOIDs := make([]string, 0, len(prFacts))
		for _, pf := range prFacts {
			headOIDs = append(headOIDs, pf.HeadCommitOID)
		}
		if len(headOIDs) == 0 && headOID != "" {
			headOIDs = []string{headOID}
		}
		mergeResp, mErr := s.core.ComputeMergeTree(ctx, ComputeMergeTreeRequest{
			TenantID:      tenantID,
			RepoID:        repoID,
			BaseOID:       expectedBase,
			HeadOIDs:      headOIDs,
			Strategy:      strategy,
			TargetRef:     targetRef,
			CommitMessage: in.CommitMessage,
		})
		if mErr != nil {
			return nil, fmt.Errorf("compute merge tree: %w", mErr)
		}
		if mergeResp.Conflict {
			return nil, &MergeAPIError{
				HTTPStatus: http.StatusConflict,
				Code:       "MERGE_CONFLICT",
				ErrorMsg:   fmt.Sprintf("merge conflict on paths: %s", strings.Join(mergeResp.ConflictPaths, ", ")),
				Err:        ErrMergeConflict,
			}
		}
		resultOID = mergeResp.MergeCommitOID
	}

	// Step 4: Mint short-lived (<= 60s), single-use Gate Merge Token via agile JWKSManager.
	minted, err := s.jwks.MintMergeToken(MintMergeTokenRequest{
		TenantID:              tenantID,
		RepoID:                repoID,
		TargetRef:             targetRef,
		ExpectedBaseOID:       expectedBase,
		EvaluatedHeadOID:      headOID,
		ResultOID:             resultOID,
		DecisionID:            decisionID,
		EvaluatedPolicyDigest: digest,
		TTL:                   MaxMergeTokenTTL,
	})
	if err != nil {
		return nil, fmt.Errorf("mint gate merge token: %w", err)
	}

	// Step 5: Re-check policy_version of every matched ruleset (single indexed read) + optional pre-land head_oid re-check.
	currentVers, err := s.readMatchedPolicyVersions(ctx, tenantID, repoID, initialVers)
	if err != nil {
		return nil, err
	}
	if policyVersionsChanged(initialVers, currentVers) {
		return nil, s.recordAbortedDecision(ctx, tenantID, repoID, prID, in.QueueEntryID, targetRef, expectedBase, headOID, digest, in.ActorID, "POLICY_VERSION_CHANGED")
	}
	if s.preLandHeadCheck != nil {
		if moved, checkErr := s.preLandHeadCheck(ctx, tenantID, repoID, items); checkErr != nil || moved {
			return nil, s.recordAbortedDecision(ctx, tenantID, repoID, prID, in.QueueEntryID, targetRef, expectedBase, headOID, digest, in.ActorID, "HEAD_OID_MOVED")
		}
	}

	// Step 6: Land with AtomicRefCAS carrying the signed Gate Merge Token.
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("%s:%s:%s:%s", tenantID, repoID, decisionID, resultOID)
	}
	casResp, casErr := s.core.AtomicRefCAS(ctx, AtomicRefCASRequest{
		TenantID:       tenantID,
		RepoID:         repoID,
		ExpectedEpoch:  epoch,
		IdempotencyKey: idemKey,
		Updates: []RefTransition{
			{
				RefName: targetRef,
				OldOID:  expectedBase,
				NewOID:  resultOID,
			},
		},
		MergeToken: minted.Token,
	})
	if casErr != nil {
		return nil, s.recordAbortedDecision(ctx, tenantID, repoID, prID, in.QueueEntryID, targetRef, expectedBase, headOID, digest, in.ActorID, "ATOMIC_REF_CAS_FAILED: "+casErr.Error())
	}

	committedOID := resultOID
	if casResp != nil && strings.TrimSpace(casResp.CommittedOID) != "" {
		committedOID = strings.TrimSpace(casResp.CommittedOID)
	}

	// Step 7: Commit LANDED row in gate.merge_decisions and hand to async audit sink.
	now := s.now()
	var (
		actorKind       = "human"
		orgID           = ""
		prAuthorID      = ""
		prInitiatorID   = ""
		lastPusherID    = ""
		bypassUsed      = false
		exemptUsed      = false
		bypassedRuleIDs = []string{}
		exemptedRuleIDs []string
	)
	if actorID != "" {
		if pf, ok := principals[actorID]; ok && strings.TrimSpace(pf.ActorKind) != "" {
			actorKind = pf.ActorKind
		}
	}
	if meta, ok := s.resolveRepoMetadata(ctx, tenantID, repoID); ok {
		orgID = meta.OrgID
	}
	if len(prFacts) > 0 && prFacts[len(prFacts)-1] != nil {
		tip := prFacts[len(prFacts)-1]
		prAuthorID = tip.AuthorID
		prInitiatorID = tip.InitiatorID
		lastPusherID = tip.LastPusherID
	}
	if bypassOutcome != nil {
		bypassUsed = bypassOutcome.BypassUsed
		exemptUsed = bypassOutcome.ExemptUsed
		if len(bypassOutcome.BypassedRuleIDs) > 0 {
			bypassedRuleIDs = bypassOutcome.BypassedRuleIDs
		}
		if len(bypassOutcome.ExemptedRuleIDs) > 0 {
			exemptedRuleIDs = bypassOutcome.ExemptedRuleIDs
		}
	}

	decision := &MergeDecision{
		ID:                    decisionID,
		TenantID:              tenantID,
		RepoID:                repoID,
		PRID:                  prID,
		QueueEntryID:          in.QueueEntryID,
		TargetRef:             targetRef,
		ExpectedBaseOID:       expectedBase,
		EvaluatedHeadOID:      headOID,
		ResultOID:             resultOID,
		MergedCommitOID:       committedOID,
		EvaluatedPolicyDigest: digest,
		EnforcedResult:        string(enforcedResult),
		ShadowResult:          string(shadowResult),
		Status:                MergeDecisionLanded,
		ActorID:               actorID,
		ActorKind:             actorKind,
		OrgID:                 orgID,
		PRAuthorID:            prAuthorID,
		PRInitiatorID:         prInitiatorID,
		LastPusherID:          lastPusherID,
		BypassUsed:            bypassUsed,
		ExemptUsed:            exemptUsed,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := s.store.UpsertMergeDecision(ctx, decision); err != nil {
		return nil, fmt.Errorf("persist landed merge decision: %w", err)
	}
	if s.auditSink != nil {
		s.auditSink.RecordLandedMerge(ctx, decision, combinedOutcome)
	}
	if s.events != nil {
		_ = s.events.Publish(ctx, EventEntryMerged, decisionID+":landed", tenantID, repoID, actorID, map[string]any{
			"decision_id":       decisionID,
			"pr_id":             prID,
			"queue_entry_id":    in.QueueEntryID,
			"target_ref":        targetRef,
			"merged_commit_oid": committedOID,
			"enforced_result":   enforcedResult,
			"shadow_result":     shadowResult,
			"bypassed_rule_ids": bypassedRuleIDs,
		})
	}

	return &DecideAndLandResult{
		DecisionID:            decisionID,
		MergedCommitOID:       committedOID,
		ResultOID:             resultOID,
		ExpectedBaseOID:       expectedBase,
		EvaluatedHeadOID:      headOID,
		EvaluatedPolicyDigest: digest,
		EnforcedResult:        enforcedResult,
		ShadowResult:          shadowResult,
		BypassedRuleIDs:       bypassedRuleIDs,
		ExemptedRuleIDs:       exemptedRuleIDs,
		ReusedSpeculative:     reusedSpeculative,
		MergeToken:            minted.Token,
	}, nil
}

func (s *Service) recordAbortedDecision(
	ctx context.Context,
	tenantID, repoID, prID, queueEntryID, targetRef, expectedBase, headOID, digest, actorID, reason string,
) error {
	rawID, _ := id.NewID()
	now := s.now()
	_ = s.store.UpsertMergeDecision(ctx, &MergeDecision{
		ID:                    "dec_" + rawID,
		TenantID:              tenantID,
		RepoID:                repoID,
		PRID:                  prID,
		QueueEntryID:          queueEntryID,
		TargetRef:             targetRef,
		ExpectedBaseOID:       expectedBase,
		EvaluatedHeadOID:      headOID,
		EvaluatedPolicyDigest: digest,
		EnforcedResult:        string(EnforcedResultFailed),
		Status:                MergeDecisionAborted,
		ActorID:               actorID,
		AbortReason:           reason,
		CreatedAt:             now,
		UpdatedAt:             now,
	})
	return &MergeAPIError{
		HTTPStatus:            http.StatusConflict,
		Code:                  "MERGE_ABORTED_CONCURRENT_UPDATE",
		ErrorMsg:              fmt.Sprintf("merge aborted (%s); re-evaluate and retry", reason),
		EvaluatedPolicyDigest: digest,
		Err:                   ErrMergeAbortedConcurrent,
	}
}

func (s *Service) fetchEvalFactsParallel(
	ctx context.Context,
	tenantID, repoID, prID, targetRef, baseOID, headOID, actorID string,
) (*PREvaluationFacts, []*Ruleset, string, []CommitCheckFact, int64, string, map[string]PrincipalFact, error) {
	var (
		prFact        *PREvaluationFacts
		checks        []CommitCheckFact
		checksRev     int64
		expectedBase  string
		rulesets      []*Ruleset
		rulesetSetVer string
		mu            sync.Mutex
	)

	g, gCtx := errgroup.WithContext(ctx)
	g.Go(func() error {
		items, err := s.fetchLiveEligibilityItems(gCtx, tenantID, repoID, []BatchEligibilityRequestItem{{PullRequestID: prID, HeadOID: headOID}}, actorID)
		if err != nil {
			return err
		}
		if len(items) == 0 || items[0] == nil {
			return fmt.Errorf("%w: empty eligibility for PR %s", ErrEligibilityUnavailable, prID)
		}
		mu.Lock()
		prFact = items[0]
		mu.Unlock()
		return nil
	})

	if headOID != "" {
		g.Go(func() error {
			c, rev, err := s.fetchCommitChecks(gCtx, tenantID, repoID, headOID)
			if err != nil {
				return err
			}
			mu.Lock()
			checks = c
			checksRev = rev
			mu.Unlock()
			return nil
		})
	}

	if baseOID == "" {
		g.Go(func() error {
			b, _, err := s.core.GetBranchHead(gCtx, tenantID, repoID, NormalizeBranchName(targetRef))
			if err != nil {
				return err
			}
			mu.Lock()
			expectedBase = b
			mu.Unlock()
			return nil
		})
	} else {
		expectedBase = baseOID
	}

	g.Go(func() error {
		rsList, _, rsv, err := s.loadMatchedBranchRulesetsWithVersion(gCtx, tenantID, repoID, targetRef)
		if err != nil {
			return err
		}
		mu.Lock()
		rulesets = rsList
		rulesetSetVer = rsv
		mu.Unlock()
		return nil
	})

	if err := g.Wait(); err != nil {
		return nil, nil, "", nil, 0, "", nil, err
	}

	if headOID == "" && prFact.HeadCommitOID != "" {
		c, rev, err := s.fetchCommitChecks(ctx, tenantID, repoID, prFact.HeadCommitOID)
		if err != nil {
			return nil, nil, "", nil, 0, "", nil, err
		}
		checks = c
		checksRev = rev
	}

	principals, err := s.resolvePrincipals(ctx, tenantID, repoID, collectCandidatePrincipals([]*PREvaluationFacts{prFact}))
	if err != nil {
		return nil, nil, "", nil, 0, "", nil, err
	}
	effBase := baseOID
	if effBase == "" {
		effBase = expectedBase
	}
	s.enrichPRFactsWithContent(ctx, tenantID, repoID, effBase, actorID, rulesets, []*PREvaluationFacts{prFact})
	return prFact, rulesets, rulesetSetVer, checks, checksRev, expectedBase, principals, nil
}

func rulesetsNeedPRContent(rulesets []*Ruleset) bool {
	for _, rs := range rulesets {
		if rs == nil || rs.Enforcement == EnforcementDisabled {
			continue
		}
		for _, r := range rs.Rules {
			switch r.RuleType {
			case RuleFilePathRestriction, RuleMaxFilePathLength, RuleFileExtensionRestriction, RuleMaxFileSize,
				RuleRequiredLinearHistory, RuleRequiredSignatures, RuleRequiredSignoff,
				RuleCommitMessagePattern, RuleCommitAuthorEmailPattern, RuleCommitterEmailPattern:
				return true
			}
		}
	}
	return false
}

func rulesetsRequireStrictPRContent(rulesets []*Ruleset) bool {
	for _, rs := range rulesets {
		if rs == nil || rs.Enforcement == EnforcementDisabled {
			continue
		}
		for _, r := range rs.Rules {
			switch r.RuleType {
			case RuleFilePathRestriction, RuleMaxFilePathLength, RuleFileExtensionRestriction, RuleMaxFileSize,
				RuleRequiredLinearHistory, RuleRequiredSignatures, RuleRequiredSignoff,
				RuleCommitMessagePattern, RuleCommitAuthorEmailPattern, RuleCommitterEmailPattern:
				return true
			}
		}
	}
	return false
}

func (s *Service) enrichPRFactsWithContent(
	ctx context.Context,
	tenantID, repoID, expectedBase, actorID string,
	rulesets []*Ruleset,
	prFacts []*PREvaluationFacts,
) {
	if !rulesetsNeedPRContent(rulesets) {
		return
	}
	strict := rulesetsRequireStrictPRContent(rulesets)
	for _, pf := range prFacts {
		if pf == nil || pf.Content != nil {
			continue
		}
		if s.prContent == nil {
			if strict {
				pf.ContentUnavailable = true
				pf.ContentUnavailableReason = "PR content provider is not configured"
			}
			continue
		}
		effBase := strings.TrimSpace(pf.BaseCommitOID)
		if effBase == "" {
			effBase = strings.TrimSpace(expectedBase)
		}
		content, err := s.prContent.GetPRContent(ctx, tenantID, repoID, pf.PullRequestID, effBase, pf.HeadCommitOID, actorID)
		if err != nil {
			if strict {
				pf.ContentUnavailable = true
				pf.ContentUnavailableReason = err.Error()
			}
			continue
		}
		if content == nil {
			content = &PRContentFacts{}
		}
		pf.Content = content
	}
}

func (s *Service) fetchLiveEligibilityItems(
	ctx context.Context,
	tenantID, repoID string,
	items []BatchEligibilityRequestItem,
	actorID string,
) ([]*PREvaluationFacts, error) {
	if s.liveEligibility != nil {
		if len(items) > 1 {
			return s.liveEligibility.BatchGetLivePREligibility(ctx, tenantID, repoID, items, actorID)
		}
		one, err := s.liveEligibility.GetLivePREligibility(ctx, tenantID, repoID, items[0].PullRequestID, items[0].HeadOID, actorID)
		if err != nil {
			return nil, err
		}
		return []*PREvaluationFacts{one}, nil
	}
	if s.eligibility != nil {
		out := make([]*PREvaluationFacts, 0, len(items))
		for _, item := range items {
			snap, err := s.eligibility.GetPREligibility(ctx, EligibilityRequest{
				TenantID:      tenantID,
				RepoID:        repoID,
				PullRequestID: item.PullRequestID,
				HeadCommitOID: item.HeadOID,
				ActorID:       actorID,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, legacySnapshotToPREvaluationFacts(repoID, item.PullRequestID, item.HeadOID, snap))
		}
		return out, nil
	}
	return nil, ErrEligibilityUnavailable
}

func legacySnapshotToPREvaluationFacts(repoID, prID, headOID string, snap *EligibilitySnapshot) *PREvaluationFacts {
	if snap == nil {
		return &PREvaluationFacts{PullRequestID: prID, RepoID: repoID, HeadCommitOID: headOID}
	}
	approvals := make([]ApprovalFact, 0, len(snap.Approvals))
	for _, a := range snap.Approvals {
		approvals = append(approvals, ApprovalFact{
			ActorID:         a.ActorID,
			ActorKind:       "human",
			CommitOID:       a.CommitOID,
			CodeownerGroups: a.CodeownerGroups,
		})
	}
	changes := make([]ChangesRequestedFact, 0, len(snap.ChangesRequestedBy))
	for _, actor := range snap.ChangesRequestedBy {
		changes = append(changes, ChangesRequestedFact{
			ActorID:   actor,
			ActorKind: "human",
		})
	}
	return &PREvaluationFacts{
		PullRequestID:         prID,
		RepoID:                repoID,
		HeadCommitOID:         headOID,
		IsDraft:               snap.IsDraft,
		UnresolvedThreadCount: snap.UnresolvedThreadCount,
		Approvals:             approvals,
		ChangesRequested:      changes,
		SignatureVerified:     snap.SignatureVerified,
		IsLinearHistory:       snap.IsLinearHistory,
	}
}

func (s *Service) fetchCommitChecks(ctx context.Context, tenantID, repoID, commitOID string) ([]CommitCheckFact, int64, error) {
	if commitOID == "" {
		return nil, 0, nil
	}
	if s.commitChecks != nil {
		return s.commitChecks.GetCommitChecks(ctx, tenantID, repoID, commitOID)
	}
	if cp, ok := s.run.(CommitChecksProvider); ok {
		return cp.GetCommitChecks(ctx, tenantID, repoID, commitOID)
	}
	return nil, 0, nil
}

func (s *Service) resolvePrincipals(ctx context.Context, tenantID, repoID string, principalIDs []string) (map[string]PrincipalFact, error) {
	ids := dedupeTrimStrings(principalIDs)
	if len(ids) == 0 {
		return map[string]PrincipalFact{}, nil
	}
	if s.principalFacts != nil {
		return s.principalFacts.ResolvePrincipalsForRepo(ctx, tenantID, repoID, ids)
	}
	// When no external PrincipalFactProvider is wired (e.g., local in-memory tests without auth),
	// default human principals to write role so legacy branch_policies parity works cleanly.
	out := make(map[string]PrincipalFact, len(ids))
	for _, pid := range ids {
		out[pid] = PrincipalFact{
			PrincipalID: pid,
			ActorKind:   "human",
			RepoRole:    "write",
		}
	}
	return out, nil
}

func (s *Service) loadMatchedBranchRulesets(ctx context.Context, tenantID, repoID, targetRef string) ([]*Ruleset, map[string]int64, error) {
	rsList, vers, _, err := s.loadMatchedBranchRulesetsWithVersion(ctx, tenantID, repoID, targetRef)
	return rsList, vers, err
}

func (s *Service) loadMatchedBranchRulesetsWithVersion(ctx context.Context, tenantID, repoID, targetRef string) ([]*Ruleset, map[string]int64, string, error) {
	matches, err := s.store.ListRepoMatchedRulesets(ctx, tenantID, repoID)
	if err != nil {
		return nil, nil, "", err
	}
	defaultBranch := "main"
	if meta, ok := s.resolveRepoMetadata(ctx, tenantID, repoID); ok && meta.DefaultBranch != "" {
		defaultBranch = meta.DefaultBranch
	}

	rsv := ComputeRulesetSetVersion(matches)
	vers := make(map[string]int64, len(matches))
	rulesets := make([]*Ruleset, 0, len(matches))
	wantedIDs := make([]string, 0, len(matches))
	for _, m := range matches {
		if (m.TargetCategory != RulesetCategoryBranch && m.TargetCategory != RulesetCategoryPush) || m.Enforcement == EnforcementDisabled {
			continue
		}
		wantedIDs = append(wantedIDs, m.RulesetID)
	}
	if len(wantedIDs) > 0 {
		loaded, batchErr := s.store.GetRulesetsByIDs(ctx, tenantID, wantedIDs)
		if batchErr != nil {
			return nil, nil, "", batchErr
		}
		for _, rs := range loaded {
			if rs == nil || rs.Enforcement == EnforcementDisabled {
				continue
			}
			if rs.TargetCategory != RulesetCategoryBranch && rs.TargetCategory != RulesetCategoryPush {
				continue
			}
			if !MatchesRefSelector(rs.TargetCategory, rs.RefSelector, targetRef, defaultBranch) {
				continue
			}
			rulesets = append(rulesets, rs)
			vers[rs.ID] = rs.PolicyVersion
		}
	}

	// Fallback: if no materialized rulesets exist yet, also inspect repo-scoped rulesets and legacy branch_policies.
	if len(rulesets) == 0 {
		repoRS, lErr := s.store.ListRulesetsByScope(ctx, tenantID, RulesetScopeRepo, repoID)
		if lErr == nil {
			for _, rs := range repoRS {
				if rs == nil || (rs.TargetCategory != RulesetCategoryBranch && rs.TargetCategory != RulesetCategoryPush) || rs.Enforcement == EnforcementDisabled {
					continue
				}
				if !MatchesRefSelector(rs.TargetCategory, rs.RefSelector, targetRef, defaultBranch) {
					continue
				}
				rulesets = append(rulesets, rs)
				vers[rs.ID] = rs.PolicyVersion
			}
		}
	}
	if len(rulesets) == 0 {
		policies, pErr := s.store.ListBranchPolicies(ctx, tenantID, repoID)
		if pErr == nil {
			if bp := SelectMatchingPolicy(policies, NormalizeBranchName(targetRef)); bp != nil {
				rs := BranchPolicyToRuleset(bp)
				rulesets = append(rulesets, rs)
				vers[rs.ID] = rs.PolicyVersion
			}
		}
	}
	return rulesets, vers, rsv, nil
}

func (s *Service) readMatchedPolicyVersions(ctx context.Context, tenantID, repoID string, initial map[string]int64) (map[string]int64, error) {
	if len(initial) == 0 {
		return map[string]int64{}, nil
	}
	matches, err := s.store.ListRepoMatchedRulesets(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}
	current := make(map[string]int64, len(initial))
	for _, m := range matches {
		if _, tracked := initial[m.RulesetID]; tracked {
			current[m.RulesetID] = m.PolicyVersion
		}
	}
	var missingIDs []string
	for rsID := range initial {
		if _, found := current[rsID]; !found && !strings.HasPrefix(rsID, "rs_bp_") {
			missingIDs = append(missingIDs, rsID)
		}
	}
	if len(missingIDs) > 0 {
		loaded, batchErr := s.store.GetRulesetsByIDs(ctx, tenantID, missingIDs)
		if batchErr == nil {
			for _, rs := range loaded {
				if rs != nil {
					current[rs.ID] = rs.PolicyVersion
				}
			}
		}
	}
	return current, nil
}

func policyVersionsChanged(initial, current map[string]int64) bool {
	for rsID, v := range initial {
		if strings.HasPrefix(rsID, "rs_bp_") {
			continue
		}
		cur, ok := current[rsID]
		if !ok || cur != v {
			return true
		}
	}
	return false
}

func collectCandidatePrincipals(prFacts []*PREvaluationFacts) []string {
	var ids []string
	for _, pf := range prFacts {
		if pf == nil {
			continue
		}
		for _, a := range pf.Approvals {
			ids = append(ids, a.ActorID)
		}
		for _, cr := range pf.ChangesRequested {
			ids = append(ids, cr.ActorID)
		}
		if pf.Codeowners != nil {
			for _, g := range pf.Codeowners.Groups {
				ids = append(ids, g.EligiblePrincipalIDs...)
			}
			ids = append(ids, pf.Codeowners.CodeownersFileOwners...)
		}
	}
	return dedupeTrimStrings(ids)
}

func normalizeFullBranchRef(ref string) string {
	r := strings.TrimSpace(ref)
	if r == "" {
		return ""
	}
	if strings.HasPrefix(r, "refs/") {
		return r
	}
	return "refs/heads/" + r
}

// OnChecksStateChanged updates the lightweight Valkey checks_state_rev pointer immediately
// and schedules a trailing-edge coalesced invalidation hook (ADR-0007 §4.7).
func (s *Service) OnChecksStateChanged(ctx context.Context, tenantID, repoID, commitOID string, rev int64, onFlush func()) {
	if s.evalCache != nil && tenantID != "" && repoID != "" && commitOID != "" {
		_ = s.evalCache.BumpChecksStateRev(ctx, tenantID, repoID, commitOID, rev)
	}
	if s.evalCoalescer != nil && onFlush != nil {
		key := fmt.Sprintf("checks:%s:%s:%s", tenantID, repoID, commitOID)
		s.evalCoalescer.ScheduleInvalidation(key, onFlush)
	}
}

// OnRulesetVersionChanged updates the lightweight Valkey ruleset_set_version pointer for a repository.
func (s *Service) OnRulesetVersionChanged(ctx context.Context, tenantID, repoID, version string) {
	if s.evalCache != nil && tenantID != "" && repoID != "" {
		_ = s.evalCache.SetRulesetSetVersion(ctx, tenantID, repoID, version)
	}
}

// GetLivePREligibility fetches GET /v1/prs/{pr_id}/eligibility?head_oid=... from stravin-review.
func (c *HTTPReviewClient) GetLivePREligibility(ctx context.Context, tenantID, repoID, prID, headOID, actorID string) (*PREvaluationFacts, error) {
	path := fmt.Sprintf("/v1/prs/%s/eligibility", url.PathEscape(strings.TrimSpace(prID)))
	if strings.TrimSpace(headOID) != "" {
		path += "?head_oid=" + url.QueryEscape(strings.TrimSpace(headOID))
	}
	var snap reviewLiveEligibilityPayload
	status, err := c.getJSON(ctx, tenantID, actorID, path, &snap)
	if err != nil {
		if status == http.StatusNotFound {
			return nil, fmt.Errorf("%w: pull request %s", ErrNotFound, prID)
		}
		return nil, fmt.Errorf("fetch live PR eligibility %s: %w", prID, err)
	}
	return snap.toPREvaluationFacts(repoID), nil
}

// BatchGetLivePREligibility fetches POST /v1/prs/eligibility:batch from stravin-review in one RTT.
func (c *HTTPReviewClient) BatchGetLivePREligibility(ctx context.Context, tenantID, repoID string, items []BatchEligibilityRequestItem, actorID string) ([]*PREvaluationFacts, error) {
	payload, err := json.Marshal(map[string]any{
		"tenant_id": tenantID,
		"repo_id":   repoID,
		"items":     items,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/prs/eligibility:batch", bytes.NewReader(payload)) //nolint:gosec // operator-configured stravin-review URL
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	if strings.TrimSpace(actorID) != "" {
		req.Header.Set(rbac.ActorHeaderName, strings.TrimSpace(actorID))
	}
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.httpClient().Do(req) //nolint:gosec // operator-configured stravin-review endpoint
	if err != nil {
		return nil, fmt.Errorf("call stravin-review eligibility:batch: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("stravin-review eligibility:batch returned HTTP %d", resp.StatusCode)
	}
	var body struct {
		Snapshots []reviewLiveEligibilityPayload `json:"snapshots"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil, err
	}
	out := make([]*PREvaluationFacts, 0, len(body.Snapshots))
	for i := range body.Snapshots {
		out = append(out, body.Snapshots[i].toPREvaluationFacts(repoID))
	}
	return out, nil
}

type reviewLiveEligibilityPayload struct {
	PullRequestID         string                 `json:"pr_id"`
	PRNumber              int64                  `json:"pr_number"`
	RepoID                string                 `json:"repo_id"`
	IsDraft               bool                   `json:"is_draft"`
	BaseCommitOID         string                 `json:"base_commit_oid"`
	HeadCommitOID         string                 `json:"head_commit_oid"`
	HeadTreeOID           string                 `json:"head_tree_oid"`
	AuthorID              string                 `json:"author_id"`
	InitiatorID           string                 `json:"initiator_id"`
	LastPusherID          string                 `json:"last_pusher_id"`
	ReviewStateRev        int64                  `json:"review_state_rev"`
	UnresolvedThreadCount int                    `json:"unresolved_thread_count"`
	Approvals             []ApprovalFact         `json:"approvals"`
	ChangesRequestedBy    []string               `json:"changes_requested_by"`
	ChangesRequested      []ChangesRequestedFact `json:"changes_requested"`
	SignatureVerified     bool                   `json:"signature_verified"`
}

func (p *reviewLiveEligibilityPayload) toPREvaluationFacts(fallbackRepoID string) *PREvaluationFacts {
	repoID := p.RepoID
	if repoID == "" {
		repoID = fallbackRepoID
	}
	changes := p.ChangesRequested
	if len(changes) == 0 && len(p.ChangesRequestedBy) > 0 {
		changes = make([]ChangesRequestedFact, 0, len(p.ChangesRequestedBy))
		for _, actor := range p.ChangesRequestedBy {
			changes = append(changes, ChangesRequestedFact{ActorID: actor, ActorKind: "human"})
		}
	}
	return &PREvaluationFacts{
		PullRequestID:         p.PullRequestID,
		PRNumber:              p.PRNumber,
		RepoID:                repoID,
		BaseCommitOID:         p.BaseCommitOID,
		HeadCommitOID:         p.HeadCommitOID,
		HeadTreeOID:           p.HeadTreeOID,
		IsDraft:               p.IsDraft,
		AuthorID:              p.AuthorID,
		InitiatorID:           p.InitiatorID,
		LastPusherID:          p.LastPusherID,
		ReviewStateRev:        p.ReviewStateRev,
		UnresolvedThreadCount: p.UnresolvedThreadCount,
		Approvals:             p.Approvals,
		ChangesRequested:      changes,
		SignatureVerified:     p.SignatureVerified,
	}
}
