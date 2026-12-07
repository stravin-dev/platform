package review

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// Service orchestrates Pull Request lifecycle, Stacked PR resolution & merge cascades,
// inline diff comment threads, commit signature verification, and Core GitData reads.
type Service struct {
	store                  Store
	gitData                GitDataClient
	verifier               *SignatureVerifier
	commitFetcher          CommitPayloadFetcher
	publisher              *ReviewEventPublisher
	orgAuthorizer          OrgAuthorizer
	principalResolver      PrincipalResolver
	assignableResolver     AssignableResolver
	usernameCache          *usernameCache
	gatePolicy             GatePolicyClient
	gateMerge              GateMergeExecutor
	impactChecker          RulesetImpactChecker
	auditRecorder          PolicyAuditRecorder
	rbac                   rbac.Checker
	teamResolver           ActorTeamResolver
	codeownersCache        *CodeownersMatchCache
	codeownersTeamExpander CodeownersTeamExpander
	codeownersRoleResolver CodeownersPrincipalEligibilityResolver
	codeownersUserLookup   CodeownersUserLookup
	codeownersRepoAdmins   CodeownersRepoAdminResolver
	routeMap               RouteMapPublisher
	httpsCloneBase         string
	sshCloneBase           string
	now                    func() time.Time
}

// ServiceOption configures optional dependencies on Service.
type ServiceOption func(*Service)

// WithGitDataClient attaches a Core GitDataClient.
func WithGitDataClient(c GitDataClient) ServiceOption {
	return func(s *Service) { s.gitData = c }
}

// WithSignatureVerifier attaches a GPG/SSH SignatureVerifier.
func WithSignatureVerifier(v *SignatureVerifier) ServiceOption {
	return func(s *Service) { s.verifier = v }
}

// WithCommitPayloadFetcher attaches a fetcher used to re-verify signatures on ref.updated.
func WithCommitPayloadFetcher(f CommitPayloadFetcher) ServiceOption {
	return func(s *Service) { s.commitFetcher = f }
}

// WithEventPublisher attaches a STRAVIN_REVIEW JetStream publisher.
func WithEventPublisher(pub events.Publisher) ServiceOption {
	return func(s *Service) { s.publisher = NewReviewEventPublisher(pub) }
}

// WithOrgAuthorizer attaches an OrgAuthorizer backed by stravin-auth for repository lifecycle RBAC.
func WithOrgAuthorizer(a OrgAuthorizer) ServiceOption {
	return func(s *Service) { s.orgAuthorizer = a }
}

// WithGatePolicyClient attaches a GatePolicyClient backed by stravin-gate for branch protection checks on merge.
// If c also implements GateMergeExecutor, protected merges are routed through Gate POST /v1/merges.
func WithGatePolicyClient(c GatePolicyClient) ServiceOption {
	return func(s *Service) {
		s.gatePolicy = c
		if exec, ok := c.(GateMergeExecutor); ok && s.gateMerge == nil {
			s.gateMerge = exec
		}
	}
}

// WithGateMergeExecutor attaches a GateMergeExecutor for routing protected-ref merges to Gate POST /v1/merges.
func WithGateMergeExecutor(exec GateMergeExecutor) ServiceOption {
	return func(s *Service) { s.gateMerge = exec }
}

// WithRulesetImpactChecker attaches a Gate RulesetImpactChecker guarding policy-relevant mutations (ADR-0007 §1.3).
func WithRulesetImpactChecker(c RulesetImpactChecker) ServiceOption {
	return func(s *Service) { s.impactChecker = c }
}

// WithPolicyAuditRecorder attaches a Phase 3 audit hook recorder for policy-relevant configuration mutations.
func WithPolicyAuditRecorder(r PolicyAuditRecorder) ServiceOption {
	return func(s *Service) { s.auditRecorder = r }
}

// WithServiceRBACChecker attaches an RBAC checker used by service-layer guards such as restrict_review_dismissals.
func WithServiceRBACChecker(c rbac.Checker) ServiceOption {
	return func(s *Service) { s.rbac = c }
}

// WithActorTeamResolver attaches a trusted server-side team membership resolver for restrict_review_dismissals.
func WithActorTeamResolver(r ActorTeamResolver) ServiceOption {
	return func(s *Service) { s.teamResolver = r }
}

// WithCodeownersMatchCache overrides the default immutable CODEOWNERS match cache.
func WithCodeownersMatchCache(c *CodeownersMatchCache) ServiceOption {
	return func(s *Service) { s.codeownersCache = c }
}

// WithCodeownersTeamExpander attaches a live team membership expander (stravin-auth ExpandTeamMembers).
func WithCodeownersTeamExpander(e CodeownersTeamExpander) ServiceOption {
	return func(s *Service) { s.codeownersTeamExpander = e }
}

// WithCodeownersPrincipalEligibilityResolver attaches a live principal role & actor_kind resolver.
func WithCodeownersPrincipalEligibilityResolver(r CodeownersPrincipalEligibilityResolver) ServiceOption {
	return func(s *Service) { s.codeownersRoleResolver = r }
}

// WithCodeownersUserLookup attaches an optional @user / email resolver for CODEOWNERS evaluation.
func WithCodeownersUserLookup(u CodeownersUserLookup) ServiceOption {
	return func(s *Service) { s.codeownersUserLookup = u }
}

// WithCodeownersRepoAdminResolver attaches an optional repo admin resolver for implicit @repo-admins ownership.
func WithCodeownersRepoAdminResolver(r CodeownersRepoAdminResolver) ServiceOption {
	return func(s *Service) { s.codeownersRepoAdmins = r }
}

// WithCodeownersAuthClient attaches a combined stravin-auth client for both team expansion and role eligibility.
func WithCodeownersAuthClient(c *HTTPCodeownersAuthClient) ServiceOption {
	return func(s *Service) {
		if c == nil {
			return
		}
		s.codeownersTeamExpander = c
		s.codeownersRoleResolver = c
	}
}

// WithRouteMapPublisher attaches a Valkey/in-memory route map publisher consumed by stravin-edge.
func WithRouteMapPublisher(pub RouteMapPublisher) ServiceOption {
	return func(s *Service) { s.routeMap = pub }
}

// WithCloneBaseURLs configures the HTTPS and SSH clone base prefixes returned on repository creation.
func WithCloneBaseURLs(httpsBase, sshBase string) ServiceOption {
	return func(s *Service) {
		if trimmed := strings.TrimRight(strings.TrimSpace(httpsBase), "/"); trimmed != "" {
			s.httpsCloneBase = trimmed
		}
		if trimmed := strings.TrimRight(strings.TrimSpace(sshBase), ":"); trimmed != "" {
			s.sshCloneBase = trimmed
		}
	}
}

// NewService constructs a Review Service.
func NewService(store Store, opts ...ServiceOption) *Service {
	s := &Service{
		store:           store,
		usernameCache:   newUsernameCache(),
		impactChecker:   AllowAllRulesetImpactChecker{},
		auditRecorder:   NoopPolicyAuditRecorder{},
		codeownersCache: NewCodeownersMatchCache(),
		httpsCloneBase:  defaultHTTPSCloneBase,
		sshCloneBase:    defaultSSHCloneBase,
		now:             func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// OpenPRInput contains fields to open a new Pull Request.
type OpenPRInput struct {
	RepoID         string         `json:"repo_id"`
	Title          string         `json:"title"`
	Description    string         `json:"description"`
	AuthorID       string         `json:"author_id"`
	InitiatorID    string         `json:"initiator_id,omitempty"`
	OnBehalfOf     string         `json:"on_behalf_of,omitempty"`
	LastPusherID   string         `json:"last_pusher_id,omitempty"`
	SourceBranch   string         `json:"source_branch"`
	TargetBranch   string         `json:"target_branch"`
	HeadCommitOID  string         `json:"head_commit_oid"`
	BaseCommitOID  string         `json:"base_commit_oid"`
	ObjectFormat   string         `json:"object_format,omitempty"`
	Draft          bool           `json:"draft"`
	StackMergeMode StackMergeMode `json:"stack_merge_mode,omitempty"`
}

// UpdatePRInput contains mutable Pull Request fields.
type UpdatePRInput struct {
	Title          *string         `json:"title,omitempty"`
	Description    *string         `json:"description,omitempty"`
	Draft          *bool           `json:"draft,omitempty"`
	TargetBranch   *string         `json:"target_branch,omitempty"`
	StackMergeMode *StackMergeMode `json:"stack_merge_mode,omitempty"`
	Reviewers      *[]PRReviewer   `json:"reviewers,omitempty"`
	Assignees      *[]PRAssignee   `json:"assignees,omitempty"`
	Labels         *[]RepoLabel    `json:"labels,omitempty"`
	ActorID        string          `json:"actor_id,omitempty"`
}

// MergePRInput controls how a PR (or its stack) is merged.
type MergePRInput struct {
	MergeMode             StackMergeMode `json:"merge_mode,omitempty"`
	Method                string         `json:"method,omitempty"`
	Strategy              string         `json:"strategy,omitempty"`
	CommitMessage         string         `json:"commit_message,omitempty"`
	ExpectedBaseOID       string         `json:"expected_base_oid,omitempty"`
	ExpectedHeadOID       string         `json:"expected_head_oid,omitempty"`
	DeleteSourceBranch    bool           `json:"delete_source_branch,omitempty"`
	ActorID               string         `json:"actor_id,omitempty"`
	BypassRuleIDs         []string       `json:"bypass_rule_ids,omitempty"`
	BypassAllFailing      bool           `json:"bypass_all_failing,omitempty"`
	AcknowledgedRuleIDs   []string       `json:"acknowledged_rule_ids,omitempty"`
	BypassReason          string         `json:"bypass_reason,omitempty"`
	EvaluatedPolicyDigest string         `json:"evaluated_policy_digest,omitempty"`

	// Trusted caller identity populated from verified internal headers (never JSON body).
	CallerUsername string `json:"-"`
	CallerEmail    string `json:"-"`
	BearerToken    string `json:"-"`
}

// MergePRResult reports which PRs were merged and which child PRs were retargeted.
type MergePRResult struct {
	MergedPRs      []*PullRequest `json:"merged_prs"`
	RetargetedPRs  []*PullRequest `json:"retargeted_prs,omitempty"`
	MergeMode      StackMergeMode `json:"merge_mode"`
	MergeCommitOID string         `json:"merge_commit_oid,omitempty"`
}

// SubmitReviewInput submits a reviewer decision.
type SubmitReviewInput struct {
	PullRequestID string         `json:"pull_request_id"`
	ReviewerID    string         `json:"reviewer_id"`
	ActorKind     ActorKind      `json:"actor_kind,omitempty"`
	Decision      ReviewDecision `json:"decision"`
	Summary       string         `json:"summary"`
	CommitOID     string         `json:"commit_oid,omitempty"`
	TreeOID       string         `json:"tree_oid,omitempty"`
}

// CreateInlineCommentInput creates a new diff thread or replies to an existing thread.
type CreateInlineCommentInput struct {
	PullRequestID string `json:"pull_request_id"`
	ThreadID      string `json:"thread_id,omitempty"`
	AuthorID      string `json:"author_id"`
	FilePath      string `json:"file_path"`
	LineNumber    int32  `json:"line_number"`
	CommitOID     string `json:"commit_oid,omitempty"`
	Body          string `json:"body"`
}

// UpdateConversationCommentInput updates the body and/or hidden_reason of a
// standard PR conversation comment. Pointer fields distinguish omitted from set.
type UpdateConversationCommentInput struct {
	PullRequestID string  `json:"-"`
	CommentID     string  `json:"-"`
	Body          *string `json:"body,omitempty"`
	HiddenReason  *string `json:"hidden_reason,omitempty"`
}

// OpenPR creates a pull request and automatically resolves branch-on-branch stack links.
func (s *Service) OpenPR(ctx context.Context, in OpenPRInput) (*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	source := NormalizeBranch(in.SourceBranch)
	target := NormalizeBranch(in.TargetBranch)
	if strings.TrimSpace(in.RepoID) == "" || strings.TrimSpace(in.Title) == "" || source == "" || target == "" {
		return nil, fmt.Errorf("%w: repo_id, title, source_branch, and target_branch are required", ErrInvalidArgument)
	}
	if source == target {
		return nil, fmt.Errorf("%w: source_branch and target_branch must differ", ErrInvalidArgument)
	}

	objFormat := in.ObjectFormat
	if objFormat == "" {
		objFormat = "sha1"
	}
	if !ValidObjectFormat(objFormat) {
		return nil, fmt.Errorf("%w: unsupported object_format %q", ErrInvalidArgument, objFormat)
	}

	mergeMode := in.StackMergeMode
	if mergeMode == "" {
		mergeMode = StackMergeModeFullStackAtomic
	}
	if !mergeMode.IsValid() {
		return nil, fmt.Errorf("%w: invalid stack_merge_mode %q", ErrInvalidArgument, mergeMode)
	}

	openPRs, err := s.store.ListOpenByRepo(ctx, tenantID, in.RepoID)
	if err != nil {
		return nil, err
	}
	if err := detectBranchCycle(openPRs, source, target, ""); err != nil {
		return nil, err
	}

	prID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	num, err := s.store.NextPRNumber(ctx, tenantID, in.RepoID)
	if err != nil {
		return nil, err
	}

	headOID := strings.TrimSpace(in.HeadCommitOID)
	baseOID := strings.TrimSpace(in.BaseCommitOID)
	if s.gitData != nil && (headOID == "" || baseOID == "") {
		coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, in.RepoID)
		coreCtx := tenant.WithTenant(ctx, coreTenant)
		if headOID == "" {
			headOID = s.resolveBranchCommitOID(coreCtx, coreTenant, coreRepo, source)
		}
		if baseOID == "" {
			baseOID = s.resolveBranchCommitOID(coreCtx, coreTenant, coreRepo, target)
		}
	}

	state := PRStateOpen
	if in.Draft {
		state = PRStateDraft
	}
	authorID := strings.TrimSpace(in.AuthorID)
	initiatorID := strings.TrimSpace(in.InitiatorID)
	if initiatorID == "" {
		initiatorID = strings.TrimSpace(in.OnBehalfOf)
	}
	lastPusherID := strings.TrimSpace(in.LastPusherID)
	if lastPusherID == "" {
		lastPusherID = authorID
	}
	now := s.now()
	pr := &PullRequest{
		ID:                  prID,
		TenantID:            tenantID,
		RepoID:              in.RepoID,
		Number:              num,
		Title:               strings.TrimSpace(in.Title),
		Description:         in.Description,
		AuthorID:            authorID,
		InitiatorID:         initiatorID,
		LastPusherID:        lastPusherID,
		ReviewStateRev:      1,
		SourceBranch:        source,
		TargetBranch:        target,
		HeadCommitOID:       headOID,
		BaseCommitOID:       baseOID,
		ObjectFormat:        objFormat,
		State:               state,
		StackMergeMode:      mergeMode,
		HeadSignatureStatus: SignatureStatusUnverified,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	if err := s.store.CreatePullRequest(ctx, pr); err != nil {
		return nil, err
	}

	if err := s.recomputeRepoStacks(ctx, tenantID, in.RepoID); err != nil {
		return nil, err
	}
	pr, err = s.store.GetPullRequest(ctx, tenantID, pr.ID)
	if err != nil {
		return nil, err
	}

	eventID := fmt.Sprintf("review:%s:%s:%s", EventPROpened, tenantID, pr.ID)
	_ = s.publisher.Publish(ctx, EventPROpened, eventID, tenantID, pr.RepoID, pr.AuthorID, pr)
	if c, cErr := otel.Meter("stravin-review").Int64Counter("stravin_review_prs_total"); cErr == nil {
		c.Add(ctx, 1, metric.WithAttributes(attribute.String("action", "opened")))
	}
	s.enrichPullRequest(ctx, tenantID, pr)
	return pr, nil
}

func parsePRNumber(ref string) (int64, bool) {
	if ref == "" {
		return 0, false
	}
	for i := 0; i < len(ref); i++ {
		if ref[i] < '0' || ref[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// ResolvePullRequest resolves a pull request reference (either a positive integer PR number
// or a PR UUID) strictly scoped to the caller's tenant and repoID across all PR states.
func (s *Service) ResolvePullRequest(ctx context.Context, repoID, prRef string) (*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID = strings.TrimSpace(repoID)
	prRef = strings.TrimSpace(prRef)
	if repoID == "" || prRef == "" {
		return nil, ErrNotFound
	}
	var pr *PullRequest
	if num, ok := parsePRNumber(prRef); ok {
		pr, err = s.store.GetPullRequestByNumber(ctx, tenantID, repoID, num)
	} else {
		pr, err = s.store.GetPullRequest(ctx, tenantID, prRef)
		if err == nil && pr.RepoID != repoID {
			return nil, ErrNotFound
		}
	}
	if err != nil {
		return nil, err
	}
	s.enrichPullRequest(ctx, tenantID, pr)
	return pr, nil
}

// GetPR returns a pull request by ID within the caller's tenant.
func (s *Service) GetPR(ctx context.Context, prID string) (*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	s.enrichPullRequest(ctx, tenantID, pr)
	return pr, nil
}

// ListPRs lists pull requests within the caller's tenant.
func (s *Service) ListPRs(ctx context.Context, filter ListPRFilter) ([]*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	prs, err := s.store.ListPullRequests(ctx, tenantID, filter)
	if err != nil {
		return nil, err
	}
	s.enrichPullRequests(ctx, tenantID, prs)
	return prs, nil
}

// UpdatePR updates mutable PR fields and recalculates stack links if TargetBranch changed.
func (s *Service) UpdatePR(ctx context.Context, prID string, in UpdatePRInput) (*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	if pr.State == PRStateMerged {
		return nil, fmt.Errorf("%w: cannot update a merged pull request", ErrInvalidState)
	}

	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" {
			return nil, fmt.Errorf("%w: title cannot be empty", ErrInvalidArgument)
		}
		pr.Title = t
	}
	if in.Description != nil {
		pr.Description = *in.Description
	}
	reviewStateChanged := false
	if in.Draft != nil {
		if pr.State == PRStateClosed {
			return nil, fmt.Errorf("%w: cannot toggle draft on closed pull request", ErrInvalidState)
		}
		prevState := pr.State
		if *in.Draft {
			pr.State = PRStateDraft
		} else {
			pr.State = PRStateOpen
		}
		if pr.State != prevState {
			reviewStateChanged = true
		}
	}
	if in.StackMergeMode != nil {
		if !in.StackMergeMode.IsValid() {
			return nil, fmt.Errorf("%w: invalid stack_merge_mode %q", ErrInvalidArgument, *in.StackMergeMode)
		}
		pr.StackMergeMode = *in.StackMergeMode
	}

	if in.Reviewers != nil || in.Assignees != nil {
		var assignable *AssignableResponse
		if resolver := s.effectiveAssignableResolver(); resolver != nil {
			res, resErr := resolver.ListAssignable(ctx, tenantID, pr.RepoID, "write")
			if resErr != nil {
				return nil, fmt.Errorf("validate assignable principals: %w", resErr)
			}
			assignable = res
		}
		if in.Reviewers != nil {
			norm, revErr := validateAndNormalizeReviewers(*in.Reviewers, assignable)
			if revErr != nil {
				return nil, revErr
			}
			pr.Reviewers = norm
		}
		if in.Assignees != nil {
			norm, asgErr := validateAndNormalizeAssignees(*in.Assignees, assignable)
			if asgErr != nil {
				return nil, asgErr
			}
			pr.Assignees = norm
		}
	}

	if in.Labels != nil {
		norm, lblErr := validateAndNormalizeLabels(*in.Labels)
		if lblErr != nil {
			return nil, lblErr
		}
		pr.Labels = norm
	}

	recompute := false
	if in.TargetBranch != nil {
		newTarget := NormalizeBranch(*in.TargetBranch)
		if newTarget == "" || newTarget == pr.SourceBranch {
			return nil, fmt.Errorf("%w: invalid target_branch %q", ErrInvalidArgument, *in.TargetBranch)
		}
		if newTarget != pr.TargetBranch {
			openPRs, listErr := s.store.ListOpenByRepo(ctx, tenantID, pr.RepoID)
			if listErr != nil {
				return nil, listErr
			}
			if cycErr := detectBranchCycle(openPRs, pr.SourceBranch, newTarget, pr.ID); cycErr != nil {
				return nil, cycErr
			}
			pr.TargetBranch = newTarget
			recompute = true
		}
	}

	pr.UpdatedAt = s.now()
	if err := s.store.UpdatePullRequest(ctx, pr); err != nil {
		return nil, err
	}
	if reviewStateChanged || recompute {
		rev, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, pr.ID)
		if revErr != nil {
			return nil, revErr
		}
		pr.ReviewStateRev = rev
	}
	if recompute {
		if err := s.recomputeRepoStacks(ctx, tenantID, pr.RepoID); err != nil {
			return nil, err
		}
		pr, err = s.store.GetPullRequest(ctx, tenantID, pr.ID)
		if err != nil {
			return nil, err
		}
	}

	eventID := fmt.Sprintf("review:%s:%s:%s:%d", EventPRUpdated, tenantID, pr.ID, pr.UpdatedAt.UnixNano())
	_ = s.publisher.Publish(ctx, EventPRUpdated, eventID, tenantID, pr.RepoID, in.ActorID, pr)
	s.enrichPullRequest(ctx, tenantID, pr)
	return pr, nil
}

// ClosePR transitions an open or draft PR to CLOSED.
func (s *Service) ClosePR(ctx context.Context, prID, actorID string) (*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	if !pr.State.IsOpenLike() {
		return nil, fmt.Errorf("%w: cannot close PR in state %s", ErrInvalidState, pr.State)
	}
	pr.State = PRStateClosed
	pr.UpdatedAt = s.now()
	if err := s.store.UpdatePullRequest(ctx, pr); err != nil {
		return nil, err
	}
	rev, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, pr.ID)
	if revErr != nil {
		return nil, revErr
	}
	pr.ReviewStateRev = rev
	if err := s.recomputeRepoStacks(ctx, tenantID, pr.RepoID); err != nil {
		return nil, err
	}
	eventID := fmt.Sprintf("review:%s:%s:%s:close:%d", EventPRUpdated, tenantID, pr.ID, pr.UpdatedAt.UnixNano())
	_ = s.publisher.Publish(ctx, EventPRUpdated, eventID, tenantID, pr.RepoID, actorID, pr)
	s.enrichPullRequest(ctx, tenantID, pr)
	return pr, nil
}

// ReopenPR transitions a closed PR back to OPEN and re-resolves stack links.
func (s *Service) ReopenPR(ctx context.Context, prID, actorID string) (*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	if pr.State != PRStateClosed {
		return nil, fmt.Errorf("%w: cannot reopen PR in state %s", ErrInvalidState, pr.State)
	}
	openPRs, err := s.store.ListOpenByRepo(ctx, tenantID, pr.RepoID)
	if err != nil {
		return nil, err
	}
	if err := detectBranchCycle(openPRs, pr.SourceBranch, pr.TargetBranch, pr.ID); err != nil {
		return nil, err
	}

	pr.State = PRStateOpen
	pr.UpdatedAt = s.now()
	if err := s.store.UpdatePullRequest(ctx, pr); err != nil {
		return nil, err
	}
	rev, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, pr.ID)
	if revErr != nil {
		return nil, revErr
	}
	pr.ReviewStateRev = rev
	if err := s.recomputeRepoStacks(ctx, tenantID, pr.RepoID); err != nil {
		return nil, err
	}
	pr, err = s.store.GetPullRequest(ctx, tenantID, pr.ID)
	if err != nil {
		return nil, err
	}
	eventID := fmt.Sprintf("review:%s:%s:%s:reopen:%d", EventPRUpdated, tenantID, pr.ID, pr.UpdatedAt.UnixNano())
	_ = s.publisher.Publish(ctx, EventPRUpdated, eventID, tenantID, pr.RepoID, actorID, pr)
	s.enrichPullRequest(ctx, tenantID, pr)
	return pr, nil
}

// GetStack returns the ordered stack members for a pull request.
// For a standalone PR, returns a 1-element slice containing that PR.
func (s *Service) GetStack(ctx context.Context, prID string) ([]*PullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	if pr.StackID == "" {
		s.enrichPullRequest(ctx, tenantID, pr)
		return []*PullRequest{pr}, nil
	}
	members, err := s.store.ListByStack(ctx, tenantID, pr.StackID)
	if err != nil {
		return nil, err
	}
	s.enrichPullRequests(ctx, tenantID, members)
	return members, nil
}

// MergePR merges a standalone PR or executes FULL_STACK_ATOMIC / BOTTOM_UP_CASCADE on a stacked PR.
func (s *Service) MergePR(ctx context.Context, prID string, in MergePRInput) (*MergePRResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	if pr.State != PRStateOpen {
		return nil, fmt.Errorf("%w: only OPEN pull requests can be merged (current: %s)", ErrInvalidState, pr.State)
	}

	mode := in.MergeMode
	if mode == "" {
		mode = pr.StackMergeMode
	}
	if mode == "" {
		mode = StackMergeModeFullStackAtomic
	}
	if !mode.IsValid() {
		return nil, fmt.Errorf("%w: invalid merge_mode %q", ErrInvalidArgument, mode)
	}
	strategy, err := normalizeMergeStrategy(in.Method, in.Strategy)
	if err != nil {
		return nil, err
	}

	// Standalone PR: route protected refs through Gate POST /v1/merges; unprotected refs keep Core MergeRefs.
	if pr.StackID == "" {
		mergeOID, err := s.executeMergeViaGateOrCore(ctx, tenantID, pr, pr.TargetBranch, pr.SourceBranch, strategy, in, []*PullRequest{pr})
		if err != nil {
			return nil, err
		}
		now := s.now()
		pr.State = PRStateMerged
		if mergeOID != "" {
			pr.MergeCommitOID = mergeOID
		}
		pr.UpdatedAt = now
		if err := s.store.UpdatePullRequest(ctx, pr); err != nil {
			return nil, err
		}
		eventID := fmt.Sprintf("review:%s:%s:%s", EventPRMerged, tenantID, pr.ID)
		_ = s.publisher.Publish(ctx, EventPRMerged, eventID, tenantID, pr.RepoID, in.ActorID, pr)
		s.enrichPullRequest(ctx, tenantID, pr)
		return &MergePRResult{MergedPRs: []*PullRequest{pr}, MergeMode: mode, MergeCommitOID: mergeOID}, nil
	}

	var res *MergePRResult
	switch mode {
	case StackMergeModeFullStackAtomic:
		res, err = s.mergeFullStackAtomic(ctx, tenantID, pr, strategy, in)
	case StackMergeModeBottomUpCascade:
		res, err = s.mergeBottomUpCascade(ctx, tenantID, pr, strategy, in)
	default:
		return nil, fmt.Errorf("%w: unsupported merge_mode %q", ErrInvalidArgument, mode)
	}
	if err != nil {
		return nil, err
	}
	s.enrichPullRequests(ctx, tenantID, res.MergedPRs)
	s.enrichPullRequests(ctx, tenantID, res.RetargetedPRs)
	return res, nil
}

func normalizeMergeStrategy(method, strategy string) (string, error) {
	raw := strings.TrimSpace(method)
	if raw == "" {
		raw = strings.TrimSpace(strategy)
	}
	switch strings.ToLower(raw) {
	case "", "merge", "merge_commit":
		return "merge", nil
	case "squash":
		return "squash", nil
	case "rebase":
		return "rebase", nil
	default:
		return "", fmt.Errorf("%w: invalid merge strategy %q", ErrInvalidArgument, raw)
	}
}

func (s *Service) resolveMergeAuthor(ctx context.Context, tenantID string, in MergePRInput) (name, email string) {
	var access OrgAccessInfo
	username := strings.TrimSpace(in.CallerUsername)
	callerEmail := strings.TrimSpace(in.CallerEmail)
	if (username == "" || callerEmail == "") && strings.TrimSpace(in.ActorID) != "" {
		if resolver := s.effectivePrincipalResolver(); resolver != nil {
			if resolved, err := resolver.ResolvePrincipal(ctx, tenantID, strings.TrimSpace(in.ActorID), in.BearerToken); err == nil {
				access.CallerUsername = resolved.Username
				access.CallerEmail = resolved.Email
			}
		}
	}
	return initAuthorIdentity(access, "", username, callerEmail)
}

func (s *Service) executeCoreMerge(
	ctx context.Context,
	tenantID string,
	pr *PullRequest,
	baseBranch, headBranch, strategy string,
	in MergePRInput,
) (string, error) {
	if s.gitData == nil {
		return "", nil
	}
	coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, pr.RepoID)
	authorName, authorEmail := s.resolveMergeAuthor(ctx, tenantID, in)
	baseNorm := NormalizeBranch(baseBranch)
	headNorm := NormalizeBranch(headBranch)
	commitMsg := strings.TrimSpace(in.CommitMessage)
	if commitMsg == "" {
		commitMsg = fmt.Sprintf("Merge pull request #%d from %s\n\n%s", pr.Number, headNorm, pr.Title)
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	resp, err := s.gitData.MergeRefs(coreCtx, &MergeRefsRequest{
		TenantID:           coreTenant,
		RepoID:             coreRepo,
		BaseRef:            "refs/heads/" + baseNorm,
		HeadRef:            "refs/heads/" + headNorm,
		ExpectedBaseOID:    strings.TrimSpace(in.ExpectedBaseOID),
		ExpectedHeadOID:    strings.TrimSpace(in.ExpectedHeadOID),
		Strategy:           strategy,
		AuthorName:         authorName,
		AuthorEmail:        authorEmail,
		CommitMessage:      commitMsg,
		DeleteSourceBranch: in.DeleteSourceBranch,
	})
	if err != nil {
		if st, ok := status.FromError(err); ok && st.Code() == codes.FailedPrecondition {
			return "", fmt.Errorf("%w: %s", ErrConflict, st.Message())
		}
		return "", fmt.Errorf("execute git merge in core: %w", err)
	}
	if resp == nil {
		return "", nil
	}
	return strings.TrimSpace(resp.MergeCommitOID), nil
}

func (s *Service) resolveCatalogRepoByID(ctx context.Context, tenantID, repoID string) (*Repository, error) {
	idx := strings.LastIndex(repoID, "/")
	if idx <= 0 || idx >= len(repoID)-1 {
		return nil, fmt.Errorf("%w: repo_id must be in org/repo format", ErrInvalidArgument)
	}
	owner, err := ValidateOrgPath(repoID[:idx])
	if err != nil {
		return nil, err
	}
	name, err := validateSlugPart("name", repoID[idx+1:])
	if err != nil {
		return nil, err
	}
	return s.store.GetRepositoryByOwnerName(ctx, tenantID, owner, name)
}

func mapDeleteRefError(kind string, err error) error {
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.NotFound:
			return fmt.Errorf("%w: %s", ErrNotFound, st.Message())
		case codes.FailedPrecondition:
			return fmt.Errorf("%w: %s", ErrConflict, st.Message())
		case codes.InvalidArgument:
			return fmt.Errorf("%w: %s", ErrInvalidArgument, st.Message())
		}
	}
	return fmt.Errorf("delete %s in core: %w", kind, err)
}

// DeleteBranch deletes a non-default, unprotected branch from stravin-core via GitData.DeleteRef.
func (s *Service) DeleteBranch(ctx context.Context, repoID, branch, actorID string) (*DeleteRefResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID = strings.TrimSpace(repoID)
	normBranch := NormalizeBranch(branch)
	if repoID == "" || normBranch == "" || strings.Contains(normBranch, "..") || strings.HasPrefix(normBranch, "/") || strings.HasSuffix(normBranch, "/") {
		return nil, fmt.Errorf("%w: repo_id and valid branch are required", ErrInvalidArgument)
	}

	repo, err := s.resolveCatalogRepoByID(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}

	defaultBranch := NormalizeBranch(repo.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if normBranch == defaultBranch {
		return nil, fmt.Errorf("%w: cannot delete default branch %q", ErrConflict, normBranch)
	}

	if s.gatePolicy != nil {
		policy, pErr := s.gatePolicy.GetBranchPolicy(ctx, tenantID, repoID, normBranch, actorID)
		if pErr != nil {
			return nil, fmt.Errorf("%w: failed to verify branch protection policy for %q: %w", ErrConflict, normBranch, pErr)
		}
		if policy != nil {
			return nil, fmt.Errorf("%w: cannot delete protected branch %q", ErrConflict, normBranch)
		}
	}

	if s.gitData == nil {
		return nil, fmt.Errorf("gitdata client is not configured")
	}
	coreTenant, coreRepo := repo.CoreKeys()
	coreCtx := tenant.WithTenant(ctx, coreTenant)
	resp, err := s.gitData.DeleteRef(coreCtx, &DeleteRefRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		RefName:  normBranch,
	})
	if err != nil {
		return nil, mapDeleteRefError("branch", err)
	}
	if resp == nil {
		return &DeleteRefResponse{Deleted: true, RefName: "refs/heads/" + normBranch}, nil
	}
	return resp, nil
}

// DeleteTag deletes a tag from stravin-core via GitData.DeleteRef.
func (s *Service) DeleteTag(ctx context.Context, repoID, tag string) (*DeleteRefResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID = strings.TrimSpace(repoID)
	normTag := NormalizeTag(tag)
	if repoID == "" || normTag == "" ||
		strings.HasPrefix(normTag, "refs/") ||
		strings.Contains(normTag, "..") ||
		strings.Contains(normTag, "//") ||
		strings.ContainsAny(normTag, " \t\r\n~^:?*[\\") ||
		strings.HasPrefix(normTag, "/") ||
		strings.HasSuffix(normTag, "/") ||
		strings.HasSuffix(normTag, ".lock") {
		return nil, fmt.Errorf("%w: repo_id and valid tag are required", ErrInvalidArgument)
	}

	repo, err := s.resolveCatalogRepoByID(ctx, tenantID, repoID)
	if err != nil {
		return nil, err
	}

	if s.gitData == nil {
		return nil, fmt.Errorf("gitdata client is not configured")
	}
	coreTenant, coreRepo := repo.CoreKeys()
	coreCtx := tenant.WithTenant(ctx, coreTenant)
	fullRef := "refs/tags/" + normTag
	resp, err := s.gitData.DeleteRef(coreCtx, &DeleteRefRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		RefName:  fullRef,
	})
	if err != nil {
		return nil, mapDeleteRefError("tag", err)
	}
	if resp == nil {
		return &DeleteRefResponse{Deleted: true, RefName: fullRef}, nil
	}
	return resp, nil
}

func (s *Service) mergeFullStackAtomic(ctx context.Context, tenantID string, pr *PullRequest, strategy string, in MergePRInput) (*MergePRResult, error) {
	actorID := in.ActorID
	members, err := s.store.ListByStack(ctx, tenantID, pr.StackID)
	if err != nil {
		return nil, err
	}

	// Collect all unmerged PRs in stack order (bottom -> tip).
	unmerged := make([]*PullRequest, 0, len(members))
	for _, m := range members {
		if m.State == PRStateMerged {
			continue
		}
		if m.State != PRStateOpen {
			return nil, fmt.Errorf("%w: stack member #%d (%s) is in state %s", ErrInvalidState, m.Number, m.ID, m.State)
		}
		if m.NeedsRebase {
			return nil, fmt.Errorf("%w: stack member #%d (%s) needs rebase", ErrStackNeedsRebase, m.Number, m.ID)
		}
		unmerged = append(unmerged, m)
	}
	if len(unmerged) == 0 {
		return nil, fmt.Errorf("%w: no open pull requests in stack", ErrInvalidState)
	}
	tip := unmerged[len(unmerged)-1]
	mergeOID, err := s.executeMergeViaGateOrCore(ctx, tenantID, tip, unmerged[0].TargetBranch, tip.SourceBranch, strategy, in, unmerged)
	if err != nil {
		return nil, err
	}

	now := s.now()
	for _, m := range unmerged {
		m.State = PRStateMerged
		m.StackMergeMode = StackMergeModeFullStackAtomic
		if mergeOID != "" {
			m.MergeCommitOID = mergeOID
		}
		m.UpdatedAt = now
		if err := s.store.UpdatePullRequest(ctx, m); err != nil {
			return nil, err
		}
		eventID := fmt.Sprintf("review:%s:%s:%s", EventPRMerged, tenantID, m.ID)
		_ = s.publisher.Publish(ctx, EventPRMerged, eventID, tenantID, m.RepoID, actorID, m)
	}
	return &MergePRResult{
		MergedPRs:      unmerged,
		MergeMode:      StackMergeModeFullStackAtomic,
		MergeCommitOID: mergeOID,
	}, nil
}

func (s *Service) mergeBottomUpCascade(ctx context.Context, tenantID string, pr *PullRequest, strategy string, in MergePRInput) (*MergePRResult, error) {
	actorID := in.ActorID
	members, err := s.store.ListByStack(ctx, tenantID, pr.StackID)
	if err != nil {
		return nil, err
	}

	// Find the bottom-most unmerged PR in the stack (position 1 / no unmerged parent).
	var bottom *PullRequest
	for _, m := range members {
		if m.State.IsOpenLike() {
			bottom = m
			break
		}
	}
	if bottom == nil {
		return nil, fmt.Errorf("%w: no open pull requests in stack", ErrInvalidState)
	}
	if bottom.State != PRStateOpen {
		return nil, fmt.Errorf("%w: bottom stack PR #%d must be OPEN (current: %s)", ErrInvalidState, bottom.Number, bottom.State)
	}
	if bottom.NeedsRebase {
		return nil, fmt.Errorf("%w: bottom stack PR #%d needs rebase", ErrStackNeedsRebase, bottom.Number)
	}
	mergeOID, err := s.executeMergeViaGateOrCore(ctx, tenantID, bottom, bottom.TargetBranch, bottom.SourceBranch, strategy, in, []*PullRequest{bottom})
	if err != nil {
		return nil, err
	}

	now := s.now()
	bottom.State = PRStateMerged
	bottom.StackMergeMode = StackMergeModeBottomUpCascade
	if mergeOID != "" {
		bottom.MergeCommitOID = mergeOID
	}
	bottom.UpdatedAt = now
	if err := s.store.UpdatePullRequest(ctx, bottom); err != nil {
		return nil, err
	}
	eventID := fmt.Sprintf("review:%s:%s:%s", EventPRMerged, tenantID, bottom.ID)
	_ = s.publisher.Publish(ctx, EventPRMerged, eventID, tenantID, bottom.RepoID, actorID, bottom)

	// Automatically retarget direct child PRs whose target branch was bottom.SourceBranch.
	retargeted := make([]*PullRequest, 0)
	for _, m := range members {
		if !m.State.IsOpenLike() {
			continue
		}
		if m.ParentPullRequestID == bottom.ID || m.TargetBranch == bottom.SourceBranch {
			m.TargetBranch = bottom.TargetBranch
			m.ParentPullRequestID = ""
			if mergeOID != "" {
				m.BaseCommitOID = mergeOID
			} else if bottom.HeadCommitOID != "" {
				m.BaseCommitOID = bottom.HeadCommitOID
			}
			m.NeedsRebase = false
			m.UpdatedAt = now
			if err := s.store.UpdatePullRequest(ctx, m); err != nil {
				return nil, err
			}
			retargeted = append(retargeted, m)
		}
	}

	// Recompute stack positions for remaining open PRs in this repo.
	if err := s.recomputeRepoStacks(ctx, tenantID, bottom.RepoID); err != nil {
		return nil, err
	}

	// Refresh retargeted PRs and emit base_retargeted events.
	for i, child := range retargeted {
		refreshed, getErr := s.store.GetPullRequest(ctx, tenantID, child.ID)
		if getErr == nil {
			retargeted[i] = refreshed
		}
		retargetEvtID := fmt.Sprintf("review:%s:%s:%s:%s", EventPRBaseRetarget, tenantID, retargeted[i].ID, bottom.ID)
		_ = s.publisher.Publish(ctx, EventPRBaseRetarget, retargetEvtID, tenantID, retargeted[i].RepoID, actorID, retargeted[i])
	}

	return &MergePRResult{
		MergedPRs:      []*PullRequest{bottom},
		RetargetedPRs:  retargeted,
		MergeMode:      StackMergeModeBottomUpCascade,
		MergeCommitOID: mergeOID,
	}, nil
}

// SubmitReview records a review verdict (APPROVED, CHANGES_REQUESTED, COMMENTED) on a PR.
// Enforces universal separation of duties: neither pr.AuthorID nor pr.InitiatorID may approve.
func (s *Service) SubmitReview(ctx context.Context, in SubmitReviewInput) (*Review, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if !in.Decision.IsValid() {
		return nil, fmt.Errorf("%w: invalid review decision %q", ErrInvalidArgument, in.Decision)
	}
	reviewerID := strings.TrimSpace(in.ReviewerID)
	if reviewerID == "" {
		return nil, fmt.Errorf("%w: reviewer_id is required", ErrInvalidArgument)
	}
	actorKind, ok := NormalizeActorKind(string(in.ActorKind))
	if !ok {
		return nil, fmt.Errorf("%w: invalid actor_kind %q", ErrInvalidArgument, in.ActorKind)
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, in.PullRequestID)
	if err != nil {
		return nil, err
	}

	if in.Decision == ReviewDecisionApproved {
		if (strings.TrimSpace(pr.AuthorID) != "" && reviewerID == strings.TrimSpace(pr.AuthorID)) ||
			(strings.TrimSpace(pr.InitiatorID) != "" && reviewerID == strings.TrimSpace(pr.InitiatorID)) {
			return nil, fmt.Errorf("%w: reviewer %s cannot approve PR #%d", ErrSelfApprovalForbidden, reviewerID, pr.Number)
		}
	}

	commitOID := strings.TrimSpace(in.CommitOID)
	if commitOID == "" {
		commitOID = strings.TrimSpace(pr.HeadCommitOID)
	}
	treeOID := strings.TrimSpace(in.TreeOID)
	if treeOID == "" && commitOID != "" {
		treeOID = s.resolveCommitTreeOID(ctx, tenantID, pr.RepoID, commitOID)
	}

	revID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	rev := &Review{
		ID:            revID,
		TenantID:      tenantID,
		PullRequestID: pr.ID,
		ReviewerID:    reviewerID,
		Decision:      in.Decision,
		Summary:       in.Summary,
		CommitOID:     commitOID,
		TreeOID:       treeOID,
		ActorKind:     actorKind,
		CreatedAt:     s.now(),
	}
	if err := s.store.CreateReview(ctx, rev); err != nil {
		return nil, err
	}
	if _, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, pr.ID); revErr != nil {
		return nil, revErr
	}

	eventID := fmt.Sprintf("review:%s:%s:%s", EventPRReviewed, tenantID, rev.ID)
	_ = s.publisher.Publish(ctx, EventPRReviewed, eventID, tenantID, pr.RepoID, rev.ReviewerID, rev)
	s.enrichReview(ctx, tenantID, rev)
	return rev, nil
}

// ListReviews lists all reviews on a pull request.
func (s *Service) ListReviews(ctx context.Context, prID string) ([]*Review, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.GetPullRequest(ctx, tenantID, prID); err != nil {
		return nil, err
	}
	reviews, err := s.store.ListReviews(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	s.enrichReviews(ctx, tenantID, reviews)
	return reviews, nil
}

// CreateInlineComment adds an inline diff thread comment (when FilePath is set)
// or a general PR conversation comment (when FilePath is empty).
func (s *Service) CreateInlineComment(ctx context.Context, in CreateInlineCommentInput) (*InlineComment, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.AuthorID) == "" || strings.TrimSpace(in.Body) == "" {
		return nil, fmt.Errorf("%w: author_id and body are required", ErrInvalidArgument)
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, in.PullRequestID)
	if err != nil {
		return nil, err
	}

	commentID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		threadID, err = id.NewID()
		if err != nil {
			return nil, err
		}
	}

	filePath := strings.TrimSpace(in.FilePath)
	lineNumber := in.LineNumber
	commitOID := strings.TrimSpace(in.CommitOID)
	outdated := false
	if filePath == "" {
		// General PR conversation comment: never anchored to a file/line or commit.
		lineNumber = 0
		commitOID = ""
	} else {
		if commitOID == "" {
			commitOID = pr.HeadCommitOID
		}
		outdated = pr.HeadCommitOID != "" && commitOID != "" && commitOID != pr.HeadCommitOID
	}

	comment := &InlineComment{
		ID:            commentID,
		TenantID:      tenantID,
		PullRequestID: pr.ID,
		ThreadID:      threadID,
		AuthorID:      strings.TrimSpace(in.AuthorID),
		FilePath:      filePath,
		LineNumber:    lineNumber,
		CommitOID:     commitOID,
		Body:          in.Body,
		Resolved:      false,
		Outdated:      outdated,
		CreatedAt:     s.now(),
	}
	if err := s.store.CreateInlineComment(ctx, comment); err != nil {
		return nil, err
	}
	if _, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, pr.ID); revErr != nil {
		return nil, revErr
	}
	s.enrichInlineComment(ctx, tenantID, comment)
	return comment, nil
}

// GetInlineComment returns a single PR comment by ID.
func (s *Service) GetInlineComment(ctx context.Context, prID, commentID string) (*InlineComment, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(commentID) == "" {
		return nil, fmt.Errorf("%w: comment_id is required", ErrInvalidArgument)
	}
	if _, err := s.store.GetPullRequest(ctx, tenantID, prID); err != nil {
		return nil, err
	}
	comment, err := s.store.GetInlineComment(ctx, tenantID, prID, commentID)
	if err != nil {
		return nil, err
	}
	s.enrichInlineComment(ctx, tenantID, comment)
	return comment, nil
}

// UpdateConversationComment updates the body and/or hidden_reason of a standard
// PR conversation comment. Inline code review comments cannot be edited here.
func (s *Service) UpdateConversationComment(ctx context.Context, in UpdateConversationCommentInput) (*InlineComment, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	commentID := strings.TrimSpace(in.CommentID)
	if commentID == "" {
		return nil, fmt.Errorf("%w: comment_id is required", ErrInvalidArgument)
	}
	if in.Body == nil && in.HiddenReason == nil {
		return nil, fmt.Errorf("%w: at least one of body or hidden_reason is required", ErrInvalidArgument)
	}
	if _, err := s.store.GetPullRequest(ctx, tenantID, in.PullRequestID); err != nil {
		return nil, err
	}
	comment, err := s.store.GetInlineComment(ctx, tenantID, in.PullRequestID, commentID)
	if err != nil {
		return nil, err
	}
	if !comment.IsConversation() {
		return nil, fmt.Errorf("%w: only standard PR conversation comments can be edited", ErrInvalidArgument)
	}
	if in.Body != nil {
		if strings.TrimSpace(*in.Body) == "" {
			return nil, fmt.Errorf("%w: body cannot be empty", ErrInvalidArgument)
		}
		comment.Body = *in.Body
	}
	if in.HiddenReason != nil {
		canonical, ok := NormalizeCommentHiddenReason(*in.HiddenReason)
		if !ok {
			return nil, fmt.Errorf("%w: unsupported hidden_reason %q", ErrInvalidArgument, *in.HiddenReason)
		}
		comment.HiddenReason = canonical
	}
	now := s.now()
	comment.UpdatedAt = &now
	if err := s.store.UpdateInlineComment(ctx, comment); err != nil {
		return nil, err
	}
	s.enrichInlineComment(ctx, tenantID, comment)
	return comment, nil
}

// DeleteConversationComment deletes a standard PR conversation comment.
// Inline code review comments cannot be deleted here.
func (s *Service) DeleteConversationComment(ctx context.Context, prID, commentID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return fmt.Errorf("%w: comment_id is required", ErrInvalidArgument)
	}
	if _, err := s.store.GetPullRequest(ctx, tenantID, prID); err != nil {
		return err
	}
	comment, err := s.store.GetInlineComment(ctx, tenantID, prID, commentID)
	if err != nil {
		return err
	}
	if !comment.IsConversation() {
		return fmt.Errorf("%w: only standard PR conversation comments can be deleted", ErrInvalidArgument)
	}
	return s.store.DeleteInlineComment(ctx, tenantID, prID, commentID)
}

// ListInlineComments returns all inline comments for a PR.
func (s *Service) ListInlineComments(ctx context.Context, prID string) ([]*InlineComment, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.GetPullRequest(ctx, tenantID, prID); err != nil {
		return nil, err
	}
	comments, err := s.store.ListInlineComments(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	s.enrichInlineComments(ctx, tenantID, comments)
	return comments, nil
}

// SetThreadResolved resolves or unresolves an inline comment or conversation thread.
func (s *Service) SetThreadResolved(ctx context.Context, prID, threadID string, resolved bool) (int, error) {
	res, err := s.SetThreadResolvedBy(ctx, prID, threadID, resolved, "")
	if err != nil {
		return 0, err
	}
	return res.Updated, nil
}

// SetThreadResolvedBy resolves or unresolves an inline comment or conversation thread,
// recording the resolving actor and timestamp when resolved (and clearing them on unresolve).
func (s *Service) SetThreadResolvedBy(ctx context.Context, prID, threadID string, resolved bool, actorID string) (*ThreadResolutionResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, fmt.Errorf("%w: thread_id is required", ErrInvalidArgument)
	}
	if _, err := s.store.GetPullRequest(ctx, tenantID, prID); err != nil {
		return nil, err
	}

	var resolvedBy string
	var resolvedAt *time.Time
	if resolved {
		resolvedBy = strings.TrimSpace(actorID)
		now := s.now()
		resolvedAt = &now
	}

	updated, err := s.store.SetThreadResolved(ctx, tenantID, prID, threadID, resolved, resolvedBy, resolvedAt)
	if err != nil {
		return nil, err
	}
	if updated > 0 {
		if _, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, prID); revErr != nil {
			return nil, revErr
		}
	}

	res := &ThreadResolutionResult{
		ThreadID:   threadID,
		Resolved:   resolved,
		Updated:    updated,
		ResolvedBy: resolvedBy,
		ResolvedAt: resolvedAt,
	}
	if resolved && resolvedBy != "" {
		if isPrincipalID(resolvedBy) {
			if names := s.resolveUsernames(ctx, tenantID, []string{resolvedBy}); names != nil {
				res.ResolvedByUsername = names[resolvedBy]
			}
		} else {
			res.ResolvedByUsername = resolvedBy
		}
	}
	return res, nil
}

// VerifyCommitSignature cryptographically verifies a commit's GPG/SSH signature and caches the result.
func (s *Service) VerifyCommitSignature(ctx context.Context, in CommitVerificationInput) (*CommitSignature, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if in.TenantID != "" && !tenant.Match(tenantID, in.TenantID) {
		return nil, ErrTenantMismatch
	}
	in.TenantID = tenantID
	if strings.TrimSpace(in.RepoID) == "" || strings.TrimSpace(in.CommitOID) == "" {
		return nil, fmt.Errorf("%w: repo_id and commit_oid are required", ErrInvalidArgument)
	}
	if s.verifier == nil {
		return nil, fmt.Errorf("signature verifier is not configured")
	}

	res, err := s.verifier.Verify(ctx, in)
	if err != nil {
		return nil, err
	}

	sigID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	record := &CommitSignature{
		ID:                sigID,
		TenantID:          tenantID,
		RepoID:            in.RepoID,
		CommitOID:         in.CommitOID,
		Status:            res.Status,
		SignerPrincipalID: res.SignerPrincipalID,
		KeyFingerprint:    res.KeyFingerprint,
		VerifiedAt:        res.VerifiedAt,
	}
	if err := s.store.UpsertCommitSignature(ctx, record); err != nil {
		return nil, err
	}
	return record, nil
}

// GetCommitSignature fetches the cached signature verification status for a commit.
func (s *Service) GetCommitSignature(ctx context.Context, repoID, commitOID string) (*CommitSignature, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.GetCommitSignature(ctx, tenantID, repoID, commitOID)
}

func (s *Service) resolveCoreRepoKeys(ctx context.Context, fallbackTenant, rawRepoID string) (coreTenant, coreRepo string) {
	trimmed := strings.TrimSpace(rawRepoID)
	if idx := strings.LastIndex(trimmed, "/"); idx > 0 && idx < len(trimmed)-1 {
		rawOwner := trimmed[:idx]
		rawName := trimmed[idx+1:]
		if s.store != nil {
			if owner, oErr := ValidateOrgPath(rawOwner); oErr == nil {
				if name, nErr := validateSlugPart("name", rawName); nErr == nil {
					if repo, rErr := s.store.GetRepositoryByOwnerName(ctx, fallbackTenant, owner, name); rErr == nil && repo != nil {
						return repo.CoreKeys()
					}
				}
			}
		}
		return rawOwner, rawName
	}
	return fallbackTenant, trimmed
}

func (s *Service) resolveBranchOIDFromRefs(ctx context.Context, coreTenant, coreRepo, branch string) string {
	norm := NormalizeBranch(branch)
	if s.gitData == nil || norm == "" {
		return ""
	}
	fullRef := "refs/heads/" + norm
	refsResp, err := s.gitData.ListRefs(ctx, &ListRefsRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Prefix:   fullRef,
	})
	if err != nil || refsResp == nil {
		return ""
	}
	for _, ref := range refsResp.Refs {
		if (ref.Name == fullRef || (ref.Kind == "branch" && ref.ShortName == norm)) && strings.TrimSpace(ref.TargetOID) != "" {
			return strings.TrimSpace(ref.TargetOID)
		}
	}
	return ""
}

func (s *Service) resolveBranchCommitOID(ctx context.Context, coreTenant, coreRepo, branch string) string {
	norm := NormalizeBranch(branch)
	if s.gitData == nil || norm == "" {
		return ""
	}
	if oid := s.resolveBranchOIDFromRefs(ctx, coreTenant, coreRepo, norm); oid != "" {
		return oid
	}
	logResp, err := s.gitData.GetCommitLog(ctx, &GetCommitLogRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Ref:      norm,
		Limit:    1,
	})
	if err == nil && logResp != nil && len(logResp.Commits) > 0 {
		return strings.TrimSpace(logResp.Commits[0].OID)
	}
	return ""
}

func (s *Service) resolvePRCommitOIDs(ctx context.Context, tenantID string, pr *PullRequest, coreTenant, coreRepo string) (baseOID, headOID string) {
	coreCtx := tenant.WithTenant(ctx, coreTenant)
	baseOID = strings.TrimSpace(pr.BaseCommitOID)
	headOID = strings.TrimSpace(pr.HeadCommitOID)

	if pr.ParentPullRequestID != "" {
		if parent, pErr := s.store.GetPullRequest(ctx, tenantID, pr.ParentPullRequestID); pErr == nil {
			if strings.TrimSpace(parent.HeadCommitOID) != "" {
				baseOID = strings.TrimSpace(parent.HeadCommitOID)
			} else if parent.SourceBranch != "" {
				if resolved := s.resolveBranchCommitOID(coreCtx, coreTenant, coreRepo, parent.SourceBranch); resolved != "" {
					baseOID = resolved
				}
			}
		}
	}

	if pr.State.IsOpenLike() {
		if liveHead := s.resolveBranchOIDFromRefs(coreCtx, coreTenant, coreRepo, pr.SourceBranch); liveHead != "" {
			headOID = liveHead
		} else if headOID == "" {
			headOID = s.resolveBranchCommitOID(coreCtx, coreTenant, coreRepo, pr.SourceBranch)
		}
		if baseOID == "" {
			baseOID = s.resolveBranchCommitOID(coreCtx, coreTenant, coreRepo, pr.TargetBranch)
		}
		if (headOID != "" && headOID != pr.HeadCommitOID) || (baseOID != "" && pr.ParentPullRequestID == "" && baseOID != pr.BaseCommitOID) {
			updated := *pr
			if headOID != "" {
				updated.HeadCommitOID = headOID
			}
			if baseOID != "" && pr.ParentPullRequestID == "" {
				updated.BaseCommitOID = baseOID
			}
			_ = s.store.UpdatePullRequest(ctx, &updated)
		}
	}
	return baseOID, headOID
}

// PRDiffOptions scopes a pull request diff to a single commit or an explicit commit range within the PR.
type PRDiffOptions struct {
	CommitOID string
	BaseOID   string
	HeadOID   string
}

func isValidGitOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	for i := 0; i < len(oid); i++ {
		c := oid[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// GetPRDiff fetches the incremental diff for a PR from Core's GitData gRPC service.
// When stacked, base_oid is automatically the parent PR's head_commit_oid.
func (s *Service) GetPRDiff(ctx context.Context, prID string) (*GetDiffResponse, error) {
	return s.GetPRDiffWithOptions(ctx, prID, PRDiffOptions{})
}

// GetPRDiffWithOptions fetches either the full PR diff or a commit/range-scoped diff
// validated against the PR's actual commit list.
func (s *Service) GetPRDiffWithOptions(ctx context.Context, prID string, opts PRDiffOptions) (*GetDiffResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}

	commitOID := strings.ToLower(strings.TrimSpace(opts.CommitOID))
	reqBaseOID := strings.ToLower(strings.TrimSpace(opts.BaseOID))
	reqHeadOID := strings.ToLower(strings.TrimSpace(opts.HeadOID))

	if commitOID != "" && (reqBaseOID != "" || reqHeadOID != "") {
		return nil, fmt.Errorf("%w: commit cannot be combined with base_oid or head_oid", ErrInvalidArgument)
	}
	if (reqBaseOID != "" && reqHeadOID == "") || (reqBaseOID == "" && reqHeadOID != "") {
		return nil, fmt.Errorf("%w: base_oid and head_oid must both be provided", ErrInvalidArgument)
	}
	if commitOID != "" && !isValidGitOID(commitOID) {
		return nil, fmt.Errorf("%w: invalid commit OID", ErrInvalidArgument)
	}
	if reqBaseOID != "" && (!isValidGitOID(reqBaseOID) || !isValidGitOID(reqHeadOID)) {
		return nil, fmt.Errorf("%w: invalid base_oid or head_oid", ErrInvalidArgument)
	}

	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, pr.RepoID)
	prBaseOID, prHeadOID := s.resolvePRCommitOIDs(ctx, tenantID, pr, coreTenant, coreRepo)
	coreCtx := tenant.WithTenant(ctx, coreTenant)

	// Unscoped full PR diff.
	if commitOID == "" && reqBaseOID == "" && reqHeadOID == "" {
		return s.gitData.GetDiff(coreCtx, &GetDiffRequest{
			TenantID: coreTenant,
			RepoID:   coreRepo,
			BaseOID:  prBaseOID,
			HeadOID:  prHeadOID,
			ThreeDot: true,
		})
	}

	// Fetch the PR's commit list to validate requested OID(s) belong to this PR.
	ref := prHeadOID
	if ref == "" {
		ref = pr.SourceBranch
	}
	logResp, err := s.gitData.GetCommitLog(coreCtx, &GetCommitLogRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Ref:      ref,
		Limit:    MaxCommitLogLimit,
	})
	if err != nil {
		return nil, err
	}

	prCommits := make([]CommitEntry, 0)
	prCommitIndex := make(map[string]int)
	if logResp != nil {
		for i := range logResp.Commits {
			c := logResp.Commits[i]
			if prBaseOID != "" && strings.EqualFold(c.OID, prBaseOID) {
				break
			}
			prCommitIndex[strings.ToLower(c.OID)] = len(prCommits)
			prCommits = append(prCommits, c)
		}
	}

	if commitOID != "" {
		idx, ok := prCommitIndex[commitOID]
		if !ok {
			return nil, fmt.Errorf("%w: commit %s does not belong to pull request", ErrNotFound, commitOID)
		}
		target := prCommits[idx]
		var diffBase string
		switch {
		case len(target.ParentOIDs) > 0 && strings.TrimSpace(target.ParentOIDs[0]) != "":
			diffBase = target.ParentOIDs[0]
		case idx+1 < len(prCommits):
			diffBase = prCommits[idx+1].OID
		default:
			diffBase = prBaseOID
		}
		return s.gitData.GetDiff(coreCtx, &GetDiffRequest{
			TenantID: coreTenant,
			RepoID:   coreRepo,
			BaseOID:  diffBase,
			HeadOID:  target.OID,
			ThreeDot: false,
		})
	}

	// Range diff: base_oid..head_oid.
	headIdx, headOK := prCommitIndex[reqHeadOID]
	if !headOK {
		return nil, fmt.Errorf("%w: head_oid %s does not belong to pull request", ErrNotFound, reqHeadOID)
	}
	resolvedHead := prCommits[headIdx].OID

	var resolvedBase string
	if prBaseOID != "" && strings.EqualFold(reqBaseOID, prBaseOID) {
		resolvedBase = prBaseOID
	} else if baseIdx, baseOK := prCommitIndex[reqBaseOID]; baseOK {
		// prCommits is newest-first, so base must be strictly older (higher index) than head.
		if baseIdx <= headIdx {
			return nil, fmt.Errorf("%w: base_oid must precede head_oid in pull request history", ErrInvalidArgument)
		}
		resolvedBase = prCommits[baseIdx].OID
	} else if len(prCommits) > 0 {
		oldest := prCommits[len(prCommits)-1]
		if len(oldest.ParentOIDs) > 0 && strings.EqualFold(strings.TrimSpace(oldest.ParentOIDs[0]), reqBaseOID) {
			resolvedBase = strings.TrimSpace(oldest.ParentOIDs[0])
		}
	}
	if resolvedBase == "" {
		return nil, fmt.Errorf("%w: base_oid %s does not belong to pull request", ErrNotFound, reqBaseOID)
	}

	return s.gitData.GetDiff(coreCtx, &GetDiffRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		BaseOID:  resolvedBase,
		HeadOID:  resolvedHead,
		ThreeDot: false,
	})
}

// ListPRCommits returns the verified commit list on a pull request's head branch since its base commit.
func (s *Service) ListPRCommits(ctx context.Context, prID string, limit uint32) (*RepoCommitsResponse, error) {
	return s.ListPRCommitsWithCursor(ctx, prID, limit, "")
}

// ListPRCommitsWithCursor returns a page of verified commits on a pull request's head branch since its base commit.
// When cursor is non-empty, it must be a valid commit OID returned as next_cursor from a previous page.
func (s *Service) ListPRCommitsWithCursor(ctx context.Context, prID string, limit uint32, cursor string) (*RepoCommitsResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}
	cursor = strings.TrimSpace(cursor)
	if cursor != "" && !isValidGitOID(cursor) {
		return nil, fmt.Errorf("%w: invalid cursor OID", ErrInvalidArgument)
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = DefaultCommitLogLimit
	}
	if limit > MaxCommitLogLimit {
		limit = MaxCommitLogLimit
	}

	coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, pr.RepoID)
	baseOID, headOID := s.resolvePRCommitOIDs(ctx, tenantID, pr, coreTenant, coreRepo)
	if cursor != "" && baseOID != "" && strings.EqualFold(cursor, baseOID) {
		return &RepoCommitsResponse{
			Ref:          pr.SourceBranch,
			TotalCommits: 0,
			Commits:      []VerifiedCommit{},
			HasMore:      false,
		}, nil
	}
	ref := cursor
	if ref == "" {
		ref = headOID
	}
	if ref == "" {
		ref = pr.SourceBranch
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	logResp, err := s.gitData.GetCommitLog(coreCtx, &GetCommitLogRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Ref:      ref,
		Limit:    limit,
	})
	if err != nil {
		return nil, err
	}

	commits := make([]VerifiedCommit, 0)
	reachedBase := false
	var lastEntry *CommitEntry
	if logResp != nil {
		for i := range logResp.Commits {
			c := logResp.Commits[i]
			if baseOID != "" && strings.EqualFold(c.OID, baseOID) {
				reachedBase = true
				break
			}
			lastEntry = &logResp.Commits[i]
			if vc := s.verifyCommitEntry(ctx, tenantID, pr.RepoID, &c); vc != nil {
				commits = append(commits, *vc)
			}
		}
	}

	var hasMore bool
	var nextCursor string
	if !reachedBase && logResp != nil && uint32(len(logResp.Commits)) >= limit && lastEntry != nil {
		if len(lastEntry.ParentOIDs) > 0 {
			parent := strings.TrimSpace(lastEntry.ParentOIDs[0])
			if parent != "" && (baseOID == "" || !strings.EqualFold(parent, baseOID)) {
				hasMore = true
				nextCursor = parent
			}
		} else if logResp.TotalCommits > uint64(len(logResp.Commits)) {
			hasMore = true
		}
	}

	return &RepoCommitsResponse{
		Ref:          pr.SourceBranch,
		TotalCommits: uint64(len(commits)),
		Commits:      commits,
		HasMore:      hasMore,
		NextCursor:   nextCursor,
	}, nil
}

// GetBlob streams raw blob bytes from Core's GitData gRPC service with mandatory tenant propagation.
func (s *Service) GetBlob(ctx context.Context, repoID, blobOID string, maxBytes uint64) ([]byte, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}
	coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, repoID)
	return s.gitData.GetBlob(tenant.WithTenant(ctx, coreTenant), &GetBlobRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		BlobOID:  blobOID,
		MaxBytes: maxBytes,
	})
}

// ListTree lists directory entries from Core's GitData gRPC service with mandatory tenant propagation.
func (s *Service) ListTree(ctx context.Context, req *ListTreeRequest) (*ListTreeResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}
	if req == nil {
		return nil, fmt.Errorf("%w: ListTree request is nil", ErrInvalidArgument)
	}
	reqCopy := *req
	coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, reqCopy.RepoID)
	reqCopy.TenantID = coreTenant
	reqCopy.RepoID = coreRepo
	return s.gitData.ListTree(tenant.WithTenant(ctx, coreTenant), &reqCopy)
}

// HandleCoreRefUpdated processes a STRAVIN_CORE ref.updated event:
// updates matching PR head OIDs, marks outdated inline comments, recalculates stacked bases
// & needs_rebase flags, and re-verifies commit signatures when configured.
func (s *Service) HandleCoreRefUpdated(ctx context.Context, env CoreRefUpdatedEnvelope) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if !tenant.Match(tenantID, env.TenantID) {
		return ErrTenantMismatch
	}

	branch := NormalizeBranch(env.Data.Ref)
	openPRs, err := s.store.ListOpenByRepo(ctx, tenantID, env.RepoID)
	if err != nil {
		return err
	}

	var updatedHeadPRIDs []string
	now := s.now()

	for _, pr := range openPRs {
		if pr.SourceBranch != branch {
			continue
		}
		// Idempotency: ignore duplicate or older ULID events for the same PR.
		if env.Data.ULID != "" && pr.LastRefULID != "" && env.Data.ULID <= pr.LastRefULID {
			continue
		}

		oldHead := pr.HeadCommitOID
		pr.HeadCommitOID = env.Data.OID
		if pusher := strings.TrimSpace(env.Data.ActorID); pusher != "" {
			pr.LastPusherID = pusher
		}
		if env.Data.ULID != "" {
			pr.LastRefULID = env.Data.ULID
		}
		if env.Data.ObjectFormat != "" && ValidObjectFormat(env.Data.ObjectFormat) {
			pr.ObjectFormat = env.Data.ObjectFormat
		}

		// Re-verify head commit signature if verifier + commit fetcher are configured.
		if s.verifier != nil && s.commitFetcher != nil {
			if verifyIn, fetchErr := s.commitFetcher.FetchCommitForVerification(ctx, tenantID, env.RepoID, env.Data.OID); fetchErr == nil {
				if sigRec, vErr := s.VerifyCommitSignature(ctx, verifyIn); vErr == nil {
					pr.HeadSignatureStatus = sigRec.Status
				}
			}
		}

		// If this PR was updated after its parent changed, clear NeedsRebase when re-pushed.
		// Reviews are never physically dismissed on push; Gate evaluates logical staleness via commit_oid/tree_oid.
		if oldHead != "" && oldHead != env.Data.OID {
			pr.NeedsRebase = false
			_, _ = s.store.MarkCommentsOutdated(ctx, tenantID, pr.ID, env.Data.OID)
		}

		pr.UpdatedAt = now
		if err := s.store.UpdatePullRequest(ctx, pr); err != nil {
			return err
		}
		if _, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, pr.ID); revErr != nil {
			return revErr
		}
		updatedHeadPRIDs = append(updatedHeadPRIDs, pr.ID)
	}

	// Mark direct children of any updated parent PR as needing rebase and refresh effective base OID.
	if len(updatedHeadPRIDs) > 0 {
		updatedSet := make(map[string]struct{}, len(updatedHeadPRIDs))
		for _, id := range updatedHeadPRIDs {
			updatedSet[id] = struct{}{}
		}
		refreshedOpen, err := s.store.ListOpenByRepo(ctx, tenantID, env.RepoID)
		if err != nil {
			return err
		}
		byID := make(map[string]*PullRequest, len(refreshedOpen))
		for _, p := range refreshedOpen {
			byID[p.ID] = p
		}
		for _, child := range refreshedOpen {
			if _, parentUpdated := updatedSet[child.ParentPullRequestID]; parentUpdated {
				parent := byID[child.ParentPullRequestID]
				if parent != nil && parent.HeadCommitOID != "" && child.BaseCommitOID != parent.HeadCommitOID {
					child.BaseCommitOID = parent.HeadCommitOID
					child.NeedsRebase = true
					child.UpdatedAt = now
					if err := s.store.UpdatePullRequest(ctx, child); err != nil {
						return err
					}
				}
			}
		}

		if err := s.recomputeRepoStacks(ctx, tenantID, env.RepoID); err != nil {
			return err
		}

		for _, prID := range updatedHeadPRIDs {
			if pr, gErr := s.store.GetPullRequest(ctx, tenantID, prID); gErr == nil {
				evtID := fmt.Sprintf("review:%s:%s:%s:%s", EventPRUpdated, tenantID, pr.ID, env.Data.OID)
				_ = s.publisher.Publish(ctx, EventPRUpdated, evtID, tenantID, pr.RepoID, env.Data.ActorID, pr)
			}
		}
	}

	return nil
}

// detectBranchCycle checks whether adding/updating source -> target introduces a cycle among open PRs.
func detectBranchCycle(openPRs []*PullRequest, source, target, excludePRID string) error {
	targetOf := make(map[string]string, len(openPRs)+1)
	for _, p := range openPRs {
		if p.ID == excludePRID {
			continue
		}
		targetOf[p.SourceBranch] = p.TargetBranch
	}
	targetOf[source] = target

	visited := make(map[string]bool)
	cur := source
	for cur != "" {
		if visited[cur] {
			return ErrStackCycle
		}
		visited[cur] = true
		cur = targetOf[cur]
	}
	return nil
}

// recomputeRepoStacks resolves branch-on-branch parent/child links, stack IDs, positions,
// and effective base OIDs for all open/draft PRs in a repository.
func (s *Service) recomputeRepoStacks(ctx context.Context, tenantID, repoID string) error {
	openPRs, err := s.store.ListOpenByRepo(ctx, tenantID, repoID)
	if err != nil {
		return err
	}
	if len(openPRs) == 0 {
		return nil
	}

	bySource := make(map[string]*PullRequest, len(openPRs))
	for _, pr := range openPRs {
		bySource[pr.SourceBranch] = pr
	}

	// Build parent pointers and children adjacency lists.
	parentOf := make(map[string]*PullRequest, len(openPRs))
	childrenOf := make(map[string][]*PullRequest, len(openPRs))
	for _, pr := range openPRs {
		if parent, ok := bySource[pr.TargetBranch]; ok && parent.ID != pr.ID {
			parentOf[pr.ID] = parent
			childrenOf[parent.ID] = append(childrenOf[parent.ID], pr)
		}
	}

	// Find roots (open PRs with no open parent PR).
	var roots []*PullRequest
	for _, pr := range openPRs {
		if parentOf[pr.ID] == nil {
			roots = append(roots, pr)
		}
	}

	for _, root := range roots {
		// Traverse connected stack component from root via BFS.
		component := []*PullRequest{root}
		for i := 0; i < len(component); i++ {
			cur := component[i]
			kids := childrenOf[cur.ID]
			sort.Slice(kids, func(a, b int) bool { return kids[a].Number < kids[b].Number })
			component = append(component, kids...)
		}

		if len(component) == 1 {
			// Standalone PR (not stacked).
			changed := root.StackID != "" || root.ParentPullRequestID != "" || root.StackPosition != 0
			if changed {
				root.StackID = ""
				root.ParentPullRequestID = ""
				root.StackPosition = 0
				if err := s.store.UpdatePullRequest(ctx, root); err != nil {
					return err
				}
			}
			continue
		}

		// Preserve an existing StackID in the component if any, otherwise mint a new UUIDv7.
		stackID := ""
		for _, m := range component {
			if m.StackID != "" {
				stackID = m.StackID
				break
			}
		}
		if stackID == "" {
			stackID, err = id.NewID()
			if err != nil {
				return err
			}
		}

		for idx, m := range component {
			pos := idx + 1
			parentID := ""
			effectiveBase := m.BaseCommitOID
			if p := parentOf[m.ID]; p != nil {
				parentID = p.ID
				if p.HeadCommitOID != "" {
					effectiveBase = p.HeadCommitOID
				}
			}

			if m.StackID != stackID || m.ParentPullRequestID != parentID || m.StackPosition != pos || m.BaseCommitOID != effectiveBase {
				m.StackID = stackID
				m.ParentPullRequestID = parentID
				m.StackPosition = pos
				m.BaseCommitOID = effectiveBase
				if err := s.store.UpdatePullRequest(ctx, m); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
