package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

// GateMergeStackItem identifies one PR in a FULL_STACK_ATOMIC group forwarded to Gate POST /v1/merges.
type GateMergeStackItem struct {
	PullRequestID string `json:"pr_id"`
	HeadOID       string `json:"head_oid,omitempty"`
}

// GateMergeRequest mirrors Gate POST /v1/merges (review-gate.md §4.2).
type GateMergeRequest struct {
	TenantID              string               `json:"tenant_id"`
	RepoID                string               `json:"repo_id"`
	PullRequestID         string               `json:"pr_id"`
	StackItems            []GateMergeStackItem `json:"stack_items,omitempty"`
	TargetRef             string               `json:"target_ref"`
	HeadOID               string               `json:"head_oid"`
	MergeMethod           string               `json:"merge_method,omitempty"`
	CommitMessage         string               `json:"commit_message,omitempty"`
	ActorID               string               `json:"actor_id,omitempty"`
	IdempotencyKey        string               `json:"idempotency_key,omitempty"`
	BypassRuleIDs         []string             `json:"bypass_rule_ids,omitempty"`
	BypassAllFailing      bool                 `json:"bypass_all_failing,omitempty"`
	AcknowledgedRuleIDs   []string             `json:"acknowledged_rule_ids,omitempty"`
	BypassReason          string               `json:"bypass_reason,omitempty"`
	EvaluatedPolicyDigest string               `json:"evaluated_policy_digest,omitempty"`
}

// GateMergeResponse mirrors Gate POST /v1/merges 200 OK response (review-gate.md §4.2).
type GateMergeResponse struct {
	DecisionID            string   `json:"decision_id"`
	MergedCommitOID       string   `json:"merged_commit_oid"`
	EnforcedResult        string   `json:"enforced_result"`
	ShadowResult          string   `json:"shadow_result,omitempty"`
	BypassedRuleIDs       []string `json:"bypassed_rule_ids,omitempty"`
	EvaluatedPolicyDigest string   `json:"evaluated_policy_digest,omitempty"`
}

// GateMergeExecutor routes protected-ref direct merges through stravin-gate POST /v1/merges (ADR-0007 §0.2).
type GateMergeExecutor interface {
	HasActiveProtectedRules(ctx context.Context, tenantID, repoID, branch, actorID string) (bool, error)
	ExecuteGateMerge(ctx context.Context, tenantID string, req GateMergeRequest) (*GateMergeResponse, error)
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

// HasActiveProtectedRules queries stravin-gate's GET /v1/repos/{repo_id}/rulesets/effective?ref=...
// to determine whether targetBranch is covered by any active PR ruleset. Fails closed on transport or 5xx errors.
func (c *HTTPGatePolicyClient) HasActiveProtectedRules(ctx context.Context, tenantID, repoID, branch, actorID string) (bool, error) {
	if c == nil || c.baseURL == "" {
		return false, fmt.Errorf("%w: gate policy client baseURL is not configured", ErrGateUnavailable)
	}
	normBranch := NormalizeBranch(branch)
	ref := "refs/heads/" + normBranch
	endpoint := c.baseURL + "/v1/repos/" + url.PathEscape(strings.TrimSpace(repoID)) + "/rulesets/effective?ref=" + url.QueryEscape(ref)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //nolint:gosec // operator-configured stravin-gate URL
	if err != nil {
		return false, fmt.Errorf("%w: build effective rules request: %w", ErrGateUnavailable, err)
	}
	req.Header.Set(tenant.HeaderName, strings.TrimSpace(tenantID))
	if actor := strings.TrimSpace(actorID); actor != "" {
		req.Header.Set(rbac.ActorHeaderName, actor)
	}
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.client.Do(req) //nolint:gosec // operator-configured stravin-gate endpoint
	if err != nil {
		return false, fmt.Errorf("%w: call stravin-gate effective rules: %w", ErrGateUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("%w: stravin-gate effective rules returned HTTP %d", ErrGateUnavailable, resp.StatusCode)
	}
	var out struct {
		MatchedRulesets []struct {
			Enforcement string `json:"enforcement"`
		} `json:"matched_rulesets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return false, fmt.Errorf("%w: decode stravin-gate effective rules: %w", ErrGateUnavailable, err)
	}
	for _, rs := range out.MatchedRulesets {
		if strings.EqualFold(strings.TrimSpace(rs.Enforcement), "active") {
			return true, nil
		}
	}
	return false, nil
}

// ExecuteGateMerge forwards a protected-ref merge to stravin-gate POST /v1/merges (ADR-0007 §0.2).
// Fails closed on transport or 5xx errors with ErrGateUnavailable.
func (c *HTTPGatePolicyClient) ExecuteGateMerge(ctx context.Context, tenantID string, in GateMergeRequest) (*GateMergeResponse, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("%w: gate merge client baseURL is not configured", ErrGateUnavailable)
	}
	in.TenantID = strings.TrimSpace(tenantID)
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal gate merge request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/merges", bytes.NewReader(payload)) //nolint:gosec // operator-configured stravin-gate URL
	if err != nil {
		return nil, fmt.Errorf("%w: build gate merge request: %w", ErrGateUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, in.TenantID)
	if actor := strings.TrimSpace(in.ActorID); actor != "" {
		req.Header.Set(rbac.ActorHeaderName, actor)
	}
	if idem := strings.TrimSpace(in.IdempotencyKey); idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.client.Do(req) //nolint:gosec // operator-configured stravin-gate endpoint
	if err != nil {
		return nil, fmt.Errorf("%w: call stravin-gate POST /v1/merges: %w", ErrGateUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusOK {
		var out GateMergeResponse
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
			return nil, fmt.Errorf("%w: decode gate merge response: %w", ErrGateUnavailable, err)
		}
		return &out, nil
	}

	var errBody struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&errBody)
	msg := strings.TrimSpace(errBody.Error)
	if msg == "" {
		msg = fmt.Sprintf("stravin-gate returned HTTP %d", resp.StatusCode)
	}
	switch resp.StatusCode {
	case http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("%w: %s", ErrPolicyBlocked, msg)
	case http.StatusConflict:
		return nil, fmt.Errorf("%w: %s", ErrConflict, msg)
	case http.StatusForbidden:
		return nil, fmt.Errorf("%w: %s", ErrForbidden, msg)
	default:
		return nil, fmt.Errorf("%w: %s", ErrGateUnavailable, msg)
	}
}

func (s *Service) isProtectedTargetBranch(ctx context.Context, tenantID, repoID, targetBranch, actorID string) (bool, *GateBranchPolicy, error) {
	if s.gateMerge != nil {
		active, err := s.gateMerge.HasActiveProtectedRules(ctx, tenantID, repoID, targetBranch, actorID)
		if err != nil {
			return false, nil, fmt.Errorf("%w: %w", ErrGateUnavailable, err)
		}
		if active {
			return true, nil, nil
		}
	}
	if s.gatePolicy == nil {
		return false, nil, nil
	}
	policy, err := s.gatePolicy.GetBranchPolicy(ctx, tenantID, repoID, targetBranch, actorID)
	if err != nil {
		if errors.Is(err, ErrGateUnavailable) {
			return false, nil, err
		}
		return false, nil, fmt.Errorf("%w: %w: failed to verify branch protection policy for %q: %w", ErrGateUnavailable, ErrPolicyBlocked, targetBranch, err)
	}
	return policy != nil, policy, nil
}

func (s *Service) executeMergeViaGateOrCore(
	ctx context.Context,
	tenantID string,
	tip *PullRequest,
	targetBranch, sourceBranch, strategy string,
	in MergePRInput,
	prs []*PullRequest,
) (string, error) {
	protected, legacyPolicy, err := s.isProtectedTargetBranch(ctx, tenantID, tip.RepoID, targetBranch, in.ActorID)
	if err != nil {
		return "", err
	}
	if protected {
		// Protected ref cutover (ADR-0007 §0.2 / platform#435): route through Gate POST /v1/merges, never Core MergeRefs.
		if s.gateMerge != nil {
			stackItems := make([]GateMergeStackItem, 0, len(prs))
			for _, p := range prs {
				stackItems = append(stackItems, GateMergeStackItem{
					PullRequestID: p.ID,
					HeadOID:       p.HeadCommitOID,
				})
			}
			headOID := strings.TrimSpace(in.ExpectedHeadOID)
			if headOID == "" {
				headOID = tip.HeadCommitOID
			}
			commitMsg := strings.TrimSpace(in.CommitMessage)
			if commitMsg == "" {
				commitMsg = fmt.Sprintf("Merge pull request #%d from %s\n\n%s", tip.Number, NormalizeBranch(sourceBranch), tip.Title)
			}
			res, mergeErr := s.gateMerge.ExecuteGateMerge(ctx, tenantID, GateMergeRequest{
				TenantID:              tenantID,
				RepoID:                tip.RepoID,
				PullRequestID:         tip.ID,
				StackItems:            stackItems,
				TargetRef:             "refs/heads/" + NormalizeBranch(targetBranch),
				HeadOID:               headOID,
				MergeMethod:           strategy,
				CommitMessage:         commitMsg,
				ActorID:               in.ActorID,
				IdempotencyKey:        fmt.Sprintf("%s:%s:merge:%s:%s", tenantID, tip.RepoID, tip.ID, headOID),
				BypassRuleIDs:         in.BypassRuleIDs,
				BypassAllFailing:      in.BypassAllFailing,
				AcknowledgedRuleIDs:   in.AcknowledgedRuleIDs,
				BypassReason:          in.BypassReason,
				EvaluatedPolicyDigest: in.EvaluatedPolicyDigest,
			})
			if mergeErr != nil {
				return "", mergeErr
			}
			if res == nil {
				return "", nil
			}
			return strings.TrimSpace(res.MergedCommitOID), nil
		}
		// Legacy unit-test fallback when only a stub GatePolicyClient (without GateMergeExecutor) is wired.
		if err := s.enforceLegacyPolicy(ctx, tenantID, targetBranch, legacyPolicy, prs); err != nil {
			return "", err
		}
	}
	return s.executeCoreMerge(ctx, tenantID, tip, targetBranch, sourceBranch, strategy, in)
}

func (s *Service) enforceLegacyPolicy(ctx context.Context, tenantID, targetBranch string, policy *GateBranchPolicy, prs []*PullRequest) error {
	if policy == nil {
		return nil
	}
	if policy.MergeQueueEnabled {
		return fmt.Errorf("%w: branch %q requires merge queue; enqueue via stravin-gate instead of direct merge", ErrPolicyBlocked, targetBranch)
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
