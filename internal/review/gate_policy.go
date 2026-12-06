package review

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

// GateRequiredCheck mirrors a required CI check entry from stravin-gate's BranchPolicy.
type GateRequiredCheck struct {
	CheckName string `json:"check_name"`
	AppID     string `json:"app_id"`
}

// ReviewDismissalRestriction restricts who may manually dismiss pull request reviews (ADR-0007 §2.1 A2).
type ReviewDismissalRestriction struct {
	AllowedRoles   []string `json:"allowed_roles,omitempty"`
	AllowedTeamIDs []string `json:"allowed_team_ids,omitempty"`
	AllowedUserIDs []string `json:"allowed_user_ids,omitempty"`
}

// IsEmpty reports whether no dismissal restriction entries are configured.
func (r *ReviewDismissalRestriction) IsEmpty() bool {
	return r == nil || (len(r.AllowedRoles) == 0 && len(r.AllowedTeamIDs) == 0 && len(r.AllowedUserIDs) == 0)
}

// GateBranchPolicy mirrors the branch protection fields returned by stravin-gate.
type GateBranchPolicy struct {
	RepoID                   string                      `json:"repo_id"`
	BranchPattern            string                      `json:"branch_pattern"`
	PolicyVersion            string                      `json:"policy_version"`
	RequireSignedCommits     bool                        `json:"require_signed_commits"`
	RequireLinearHistory     bool                        `json:"require_linear_history"`
	RequiredApprovals        int                         `json:"required_approvals"`
	RequiredChecks           []GateRequiredCheck         `json:"required_checks"`
	MergeQueueEnabled        bool                        `json:"merge_queue_enabled"`
	RestrictReviewDismissals *ReviewDismissalRestriction `json:"restrict_review_dismissals,omitempty"`
}

// GatePolicyClient fetches the active branch protection policy for a repository branch from stravin-gate.
// Returning (nil, nil) means no branch protection policy matches the branch.
// Any non-nil error MUST be treated fail-closed by callers.
type GatePolicyClient interface {
	GetBranchPolicy(ctx context.Context, tenantID, repoID, branch, actorID string) (*GateBranchPolicy, error)
}

// HTTPGatePolicyClient queries stravin-gate's GET /v1/repos/{repo_id}/policies/{branch_pattern} endpoint.
type HTTPGatePolicyClient struct {
	baseURL string
	client  *http.Client
}

// NewHTTPGatePolicyClient constructs an HTTPGatePolicyClient targeting baseURL.
func NewHTTPGatePolicyClient(baseURL string, client *http.Client) *HTTPGatePolicyClient {
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	return &HTTPGatePolicyClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
	}
}

// GetBranchPolicy fetches the matching branch protection policy from stravin-gate.
// Returns (nil, nil) on 404 Not Found and fails closed on any other non-200 or transport error.
func (c *HTTPGatePolicyClient) GetBranchPolicy(ctx context.Context, tenantID, repoID, branch, actorID string) (*GateBranchPolicy, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("gate policy client baseURL is not configured")
	}
	tenantID = strings.TrimSpace(tenantID)
	repoID = strings.TrimSpace(repoID)
	normBranch := NormalizeBranch(branch)
	if tenantID == "" || repoID == "" || normBranch == "" {
		return nil, fmt.Errorf("tenant_id, repo_id, and branch are required")
	}

	endpoint := c.baseURL + "/v1/repos/" + url.PathEscape(repoID) + "/policies/" + url.PathEscape(normBranch)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //nolint:gosec // G704: baseURL is operator-configured stravin-gate URL
	if err != nil {
		return nil, fmt.Errorf("build gate policy request: %w", err)
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	if actor := strings.TrimSpace(actorID); actor != "" {
		req.Header.Set(rbac.ActorHeaderName, actor)
	}
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.client.Do(req) //nolint:gosec // operator-configured stravin-gate endpoint
	if err != nil {
		return nil, fmt.Errorf("call stravin-gate branch policy: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("stravin-gate branch policy returned HTTP %d", resp.StatusCode)
	}

	var policy GateBranchPolicy
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&policy); err != nil {
		return nil, fmt.Errorf("decode stravin-gate branch policy: %w", err)
	}
	return &policy, nil
}

func (s *Service) enforceMergePolicy(ctx context.Context, tenantID, repoID, targetBranch, actorID string, prs []*PullRequest) error {
	if s.gatePolicy == nil {
		return nil
	}
	policy, err := s.gatePolicy.GetBranchPolicy(ctx, tenantID, repoID, targetBranch, actorID)
	if err != nil {
		return fmt.Errorf("%w: failed to verify branch protection policy for %q: %w", ErrPolicyBlocked, targetBranch, err)
	}
	if policy == nil {
		return nil
	}
	if policy.MergeQueueEnabled {
		return fmt.Errorf("%w: branch %q requires merge queue; enqueue via stravin-gate instead of direct merge", ErrPolicyBlocked, targetBranch)
	}
	if len(policy.RequiredChecks) > 0 {
		return fmt.Errorf("%w: branch %q requires %d status check(s) that must be verified via stravin-gate", ErrPolicyBlocked, targetBranch, len(policy.RequiredChecks))
	}

	for _, pr := range prs {
		if err := s.enforcePRPolicy(ctx, tenantID, pr, policy); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) enforcePRPolicy(ctx context.Context, tenantID string, pr *PullRequest, policy *GateBranchPolicy) error {
	reviews, err := s.store.ListReviews(ctx, tenantID, pr.ID)
	if err != nil {
		return fmt.Errorf("%w: failed to read reviews for PR #%d: %w", ErrPolicyBlocked, pr.Number, err)
	}

	latestByReviewer := make(map[string]ReviewDecision)
	for _, rev := range reviews {
		if rev == nil || rev.IsDismissed() || strings.TrimSpace(rev.ReviewerID) == "" {
			continue
		}
		if rev.Decision == ReviewDecisionApproved || rev.Decision == ReviewDecisionChangesRequested {
			latestByReviewer[rev.ReviewerID] = rev.Decision
		}
	}

	var changesRequestedBy []string
	approvals := 0
	for reviewer, dec := range latestByReviewer {
		switch dec {
		case ReviewDecisionApproved:
			approvals++
		case ReviewDecisionChangesRequested:
			changesRequestedBy = append(changesRequestedBy, reviewer)
		}
	}
	if len(changesRequestedBy) > 0 {
		sort.Strings(changesRequestedBy)
		return fmt.Errorf("%w: PR #%d has changes requested by %s", ErrPolicyBlocked, pr.Number, strings.Join(changesRequestedBy, ", "))
	}
	if approvals < policy.RequiredApprovals {
		return fmt.Errorf("%w: PR #%d requires %d approval(s), got %d", ErrPolicyBlocked, pr.Number, policy.RequiredApprovals, approvals)
	}

	comments, err := s.store.ListInlineComments(ctx, tenantID, pr.ID)
	if err != nil {
		return fmt.Errorf("%w: failed to read inline comments for PR #%d: %w", ErrPolicyBlocked, pr.Number, err)
	}
	unresolvedThreads := make(map[string]struct{})
	for _, c := range comments {
		if c != nil && !c.Resolved && !c.Outdated {
			unresolvedThreads[c.ThreadID] = struct{}{}
		}
	}
	if len(unresolvedThreads) > 0 {
		return fmt.Errorf("%w: PR #%d has %d unresolved review thread(s)", ErrPolicyBlocked, pr.Number, len(unresolvedThreads))
	}

	if policy.RequireSignedCommits && !s.isPRHeadSignatureVerified(ctx, tenantID, pr) {
		return fmt.Errorf("%w: PR #%d requires a verified GPG/SSH commit signature", ErrPolicyBlocked, pr.Number)
	}
	return nil
}

func (s *Service) isPRHeadSignatureVerified(ctx context.Context, tenantID string, pr *PullRequest) bool {
	if pr.HeadSignatureStatus == SignatureStatusVerified {
		return true
	}
	if strings.TrimSpace(pr.HeadCommitOID) == "" {
		return false
	}
	sig, err := s.store.GetCommitSignature(ctx, tenantID, pr.RepoID, pr.HeadCommitOID)
	return err == nil && sig != nil && sig.Status == SignatureStatusVerified
}
