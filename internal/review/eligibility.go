package review

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// MaxBatchEligibilityItems is the maximum number of PRs accepted in a single
// POST /v1/prs/eligibility:batch call (docs/interfaces/review-gate.md §4.5).
const MaxBatchEligibilityItems = 50

// DismissReviewInput requests manual dismissal of an existing PR review.
type DismissReviewInput struct {
	PullRequestID string   `json:"-"`
	ReviewID      string   `json:"-"`
	ActorID       string   `json:"actor_id,omitempty"`
	ActorRole     string   `json:"actor_role,omitempty"`
	ActorTeamIDs  []string `json:"actor_team_ids,omitempty"`
	Reason        string   `json:"reason"`
}

// EligibilityApproval captures an active (non-dismissed) approval record with logical staleness metadata.
type EligibilityApproval struct {
	ReviewID        string    `json:"review_id"`
	ActorID         string    `json:"actor_id"`
	ActorKind       ActorKind `json:"actor_kind"`
	CommitOID       string    `json:"commit_oid"`
	TreeOID         string    `json:"tree_oid,omitempty"`
	SubmittedAt     time.Time `json:"submitted_at"`
	CodeownerGroups []string  `json:"codeowner_groups,omitempty"`
}

// EligibilityChangesRequested captures an active (non-dismissed) CHANGES_REQUESTED review record.
type EligibilityChangesRequested struct {
	ReviewID    string    `json:"review_id"`
	ActorID     string    `json:"actor_id"`
	ActorKind   ActorKind `json:"actor_kind"`
	CommitOID   string    `json:"commit_oid"`
	TreeOID     string    `json:"tree_oid,omitempty"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// PREligibilitySnapshot is the authoritative point-in-time review eligibility proof for Stravin Gate.
// Logical staleness is evaluated by Gate from approval commit_oid/tree_oid vs. head_commit_oid.
type PREligibilitySnapshot struct {
	PullRequestID         string                        `json:"pr_id"`
	PRNumber              int64                         `json:"pr_number"`
	RepoID                string                        `json:"repo_id"`
	State                 PRState                       `json:"state"`
	IsDraft               bool                          `json:"is_draft"`
	BaseCommitOID         string                        `json:"base_commit_oid"`
	HeadCommitOID         string                        `json:"head_commit_oid"`
	AuthorID              string                        `json:"author_id"`
	InitiatorID           string                        `json:"initiator_id,omitempty"`
	LastPusherID          string                        `json:"last_pusher_id,omitempty"`
	ReviewStateRev        int64                         `json:"review_state_rev"`
	UnresolvedThreadCount int                           `json:"unresolved_thread_count"`
	Approvals             []EligibilityApproval         `json:"approvals"`
	ChangesRequestedBy    []string                      `json:"changes_requested_by"`
	ChangesRequested      []EligibilityChangesRequested `json:"changes_requested,omitempty"`
	SignatureVerified     bool                          `json:"signature_verified"`
	EvaluatedAt           time.Time                     `json:"evaluated_at"`
}

// BatchEligibilityItem identifies one pull request (and optional pinned head_oid) in a batch read.
type BatchEligibilityItem struct {
	PullRequestID string `json:"pr_id"`
	HeadOID       string `json:"head_oid,omitempty"`
}

// BatchEligibilityRequest matches POST /v1/prs/eligibility:batch (review-gate.md §4.5).
type BatchEligibilityRequest struct {
	TenantID string                 `json:"tenant_id,omitempty"`
	RepoID   string                 `json:"repo_id,omitempty"`
	Items    []BatchEligibilityItem `json:"items"`
}

// BatchEligibilityResponse returns one snapshot per requested item in input order.
type BatchEligibilityResponse struct {
	Snapshots []*PREligibilitySnapshot `json:"snapshots"`
}

// DismissReview manually dismisses an active APPROVED or CHANGES_REQUESTED review,
// enforcing restrict_review_dismissals when configured on the target branch policy.
func (s *Service) DismissReview(ctx context.Context, in DismissReviewInput) (*Review, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	prID := strings.TrimSpace(in.PullRequestID)
	reviewID := strings.TrimSpace(in.ReviewID)
	actorID := strings.TrimSpace(in.ActorID)
	reason := strings.TrimSpace(in.Reason)
	if prID == "" || reviewID == "" || actorID == "" {
		return nil, fmt.Errorf("%w: pull_request_id, review_id, and actor_id are required", ErrInvalidArgument)
	}
	if reason == "" {
		return nil, fmt.Errorf("%w: dismissal reason is required", ErrInvalidArgument)
	}

	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	existing, err := s.store.GetReview(ctx, tenantID, pr.ID, reviewID)
	if err != nil {
		return nil, err
	}
	if existing.IsDismissed() {
		return nil, fmt.Errorf("%w: review %s is already dismissed", ErrInvalidState, existing.ID)
	}
	if existing.Decision != ReviewDecisionApproved && existing.Decision != ReviewDecisionChangesRequested {
		return nil, fmt.Errorf("%w: only APPROVED or CHANGES_REQUESTED reviews can be dismissed", ErrInvalidState)
	}

	if err := s.authorizeReviewDismissal(ctx, tenantID, pr, actorID, in.ActorRole, in.ActorTeamIDs); err != nil {
		return nil, err
	}

	dismissed, err := s.store.DismissReview(ctx, tenantID, pr.ID, existing.ID, actorID, reason, s.now())
	if err != nil {
		return nil, err
	}
	if _, revErr := s.store.IncrementReviewStateRev(ctx, tenantID, pr.ID); revErr != nil {
		return nil, revErr
	}

	eventID := fmt.Sprintf("review:%s:%s:%s:dismiss:%s", EventPREligibilityChanged, tenantID, pr.ID, dismissed.ID)
	_ = s.publisher.Publish(ctx, EventPREligibilityChanged, eventID, tenantID, pr.RepoID, actorID, dismissed)
	s.enrichReview(ctx, tenantID, dismissed)
	return dismissed, nil
}

func (s *Service) authorizeReviewDismissal(
	ctx context.Context,
	tenantID string,
	pr *PullRequest,
	actorID string,
	actorRole string,
	actorTeamIDs []string,
) error {
	if s.gatePolicy == nil {
		return nil
	}
	policy, err := s.gatePolicy.GetBranchPolicy(ctx, tenantID, pr.RepoID, pr.TargetBranch, actorID)
	if err != nil {
		return fmt.Errorf("%w: failed to verify review dismissal policy: %w", ErrPolicyBlocked, err)
	}
	if policy == nil || policy.RestrictReviewDismissals.IsEmpty() {
		return nil
	}

	restriction := policy.RestrictReviewDismissals
	for _, allowedUser := range restriction.AllowedUserIDs {
		if strings.TrimSpace(allowedUser) == actorID {
			return nil
		}
	}
	if len(restriction.AllowedTeamIDs) > 0 && len(actorTeamIDs) > 0 {
		teamSet := make(map[string]struct{}, len(actorTeamIDs))
		for _, tid := range actorTeamIDs {
			if trimmed := strings.TrimSpace(tid); trimmed != "" {
				teamSet[trimmed] = struct{}{}
			}
		}
		for _, allowedTeam := range restriction.AllowedTeamIDs {
			if _, ok := teamSet[strings.TrimSpace(allowedTeam)]; ok {
				return nil
			}
		}
	}
	for _, allowedRole := range restriction.AllowedRoles {
		role := strings.ToLower(strings.TrimSpace(allowedRole))
		if role == "" {
			continue
		}
		if actorRole != "" && rbacRoleRank(actorRole) >= rbacRoleRank(role) {
			return nil
		}
		if s.rbac != nil {
			if ok, checkErr := s.rbac.CheckPermission(ctx, tenantID, actorID, pr.RepoID, role); checkErr == nil && ok {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: actor %s is not permitted by restrict_review_dismissals on %q", ErrForbidden, actorID, pr.TargetBranch)
}

func rbacRoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case rbac.RoleRead:
		return 1
	case rbac.RoleWrite:
		return 2
	case rbac.RoleMaintainer:
		return 3
	case rbac.RoleAdmin:
		return 4
	case rbac.RoleOwner:
		return 5
	default:
		return 0
	}
}

// GetPREligibility builds the authoritative eligibility snapshot for a single pull request.
// When expectedHeadOID is non-empty and differs from pr.HeadCommitOID, ErrHeadOIDMismatch is returned.
func (s *Service) GetPREligibility(ctx context.Context, prID, expectedHeadOID string) (*PREligibilitySnapshot, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	prID = strings.TrimSpace(prID)
	if prID == "" {
		return nil, fmt.Errorf("%w: pr_id is required", ErrInvalidArgument)
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, prID)
	if err != nil {
		return nil, err
	}
	return s.buildPREligibilitySnapshot(ctx, tenantID, pr, strings.TrimSpace(expectedHeadOID))
}

// GetPREligibilityBatch builds consistent eligibility snapshots for a batch of pull requests
// (e.g. a FULL_STACK_ATOMIC group) in one call.
func (s *Service) GetPREligibilityBatch(ctx context.Context, req BatchEligibilityRequest) (*BatchEligibilityResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if reqTenant := strings.TrimSpace(req.TenantID); reqTenant != "" && !tenant.Match(tenantID, reqTenant) {
		return nil, fmt.Errorf("%w: request tenant %q != context tenant %q", ErrTenantMismatch, reqTenant, tenantID)
	}
	if len(req.Items) == 0 {
		return nil, fmt.Errorf("%w: items must contain at least 1 pull request", ErrInvalidArgument)
	}
	if len(req.Items) > MaxBatchEligibilityItems {
		return nil, fmt.Errorf("%w: batch size %d exceeds maximum %d", ErrInvalidArgument, len(req.Items), MaxBatchEligibilityItems)
	}

	repoFilter := strings.TrimSpace(req.RepoID)
	snapshots := make([]*PREligibilitySnapshot, 0, len(req.Items))
	for _, item := range req.Items {
		prID := strings.TrimSpace(item.PullRequestID)
		if prID == "" {
			return nil, fmt.Errorf("%w: each batch item requires pr_id", ErrInvalidArgument)
		}
		pr, prErr := s.store.GetPullRequest(ctx, tenantID, prID)
		if prErr != nil {
			return nil, prErr
		}
		if repoFilter != "" && pr.RepoID != repoFilter {
			return nil, fmt.Errorf("%w: pull request %s does not belong to repo %q", ErrNotFound, pr.ID, repoFilter)
		}
		snap, snapErr := s.buildPREligibilitySnapshot(ctx, tenantID, pr, strings.TrimSpace(item.HeadOID))
		if snapErr != nil {
			return nil, snapErr
		}
		snapshots = append(snapshots, snap)
	}
	return &BatchEligibilityResponse{Snapshots: snapshots}, nil
}

func (s *Service) buildPREligibilitySnapshot(
	ctx context.Context,
	tenantID string,
	pr *PullRequest,
	expectedHeadOID string,
) (*PREligibilitySnapshot, error) {
	if expectedHeadOID != "" && pr.HeadCommitOID != "" && pr.HeadCommitOID != expectedHeadOID {
		return nil, fmt.Errorf("%w: PR %s head_commit_oid is %s, requested %s", ErrHeadOIDMismatch, pr.ID, pr.HeadCommitOID, expectedHeadOID)
	}

	reviews, err := s.store.ListReviews(ctx, tenantID, pr.ID)
	if err != nil {
		return nil, err
	}

	// Keep each reviewer's latest non-dismissed decisive review (APPROVED or CHANGES_REQUESTED).
	// Logical staleness is evaluated by Gate using commit_oid/tree_oid vs. head_commit_oid.
	latestByReviewer := make(map[string]*Review)
	for _, rev := range reviews {
		if rev == nil || rev.IsDismissed() || strings.TrimSpace(rev.ReviewerID) == "" {
			continue
		}
		if rev.Decision == ReviewDecisionApproved || rev.Decision == ReviewDecisionChangesRequested {
			latestByReviewer[rev.ReviewerID] = rev
		}
	}

	approvals := make([]EligibilityApproval, 0)
	changesRequestedBy := make([]string, 0)
	changesRequested := make([]EligibilityChangesRequested, 0)
	for _, rev := range latestByReviewer {
		kind := rev.ActorKind
		if kind == "" {
			kind = ActorKindHuman
		}
		switch rev.Decision {
		case ReviewDecisionApproved:
			approvals = append(approvals, EligibilityApproval{
				ReviewID:    rev.ID,
				ActorID:     rev.ReviewerID,
				ActorKind:   kind,
				CommitOID:   rev.CommitOID,
				TreeOID:     rev.TreeOID,
				SubmittedAt: rev.CreatedAt,
			})
		case ReviewDecisionChangesRequested:
			changesRequestedBy = append(changesRequestedBy, rev.ReviewerID)
			changesRequested = append(changesRequested, EligibilityChangesRequested{
				ReviewID:    rev.ID,
				ActorID:     rev.ReviewerID,
				ActorKind:   kind,
				CommitOID:   rev.CommitOID,
				TreeOID:     rev.TreeOID,
				SubmittedAt: rev.CreatedAt,
			})
		}
	}
	sort.Slice(approvals, func(i, j int) bool {
		if approvals[i].ActorID != approvals[j].ActorID {
			return approvals[i].ActorID < approvals[j].ActorID
		}
		return approvals[i].ReviewID < approvals[j].ReviewID
	})
	sort.Strings(changesRequestedBy)
	sort.Slice(changesRequested, func(i, j int) bool {
		if changesRequested[i].ActorID != changesRequested[j].ActorID {
			return changesRequested[i].ActorID < changesRequested[j].ActorID
		}
		return changesRequested[i].ReviewID < changesRequested[j].ReviewID
	})

	comments, err := s.store.ListInlineComments(ctx, tenantID, pr.ID)
	if err != nil {
		return nil, err
	}
	unresolvedThreads := make(map[string]struct{})
	for _, c := range comments {
		if c != nil && !c.IsConversation() && !c.Resolved && !c.Outdated {
			unresolvedThreads[c.ThreadID] = struct{}{}
		}
	}

	revNum := pr.ReviewStateRev
	if revNum <= 0 {
		revNum = 1
	}

	return &PREligibilitySnapshot{
		PullRequestID:         pr.ID,
		PRNumber:              pr.Number,
		RepoID:                pr.RepoID,
		State:                 pr.State,
		IsDraft:               pr.State == PRStateDraft,
		BaseCommitOID:         pr.BaseCommitOID,
		HeadCommitOID:         pr.HeadCommitOID,
		AuthorID:              pr.AuthorID,
		InitiatorID:           pr.InitiatorID,
		LastPusherID:          pr.LastPusherID,
		ReviewStateRev:        revNum,
		UnresolvedThreadCount: len(unresolvedThreads),
		Approvals:             approvals,
		ChangesRequestedBy:    changesRequestedBy,
		ChangesRequested:      changesRequested,
		SignatureVerified:     s.isPRHeadSignatureVerified(ctx, tenantID, pr),
		EvaluatedAt:           s.now(),
	}, nil
}

func (s *Service) resolveCommitTreeOID(ctx context.Context, tenantID, repoID, commitOID string) string {
	if s.gitData == nil || strings.TrimSpace(commitOID) == "" {
		return ""
	}
	coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, repoID)
	logResp, err := s.gitData.GetCommitLog(tenant.WithTenant(ctx, coreTenant), &GetCommitLogRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Ref:      commitOID,
		Limit:    1,
	})
	if err == nil && logResp != nil && len(logResp.Commits) > 0 {
		return strings.TrimSpace(logResp.Commits[0].TreeOID)
	}
	return ""
}
