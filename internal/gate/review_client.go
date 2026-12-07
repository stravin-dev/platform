package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

type actorContextKey struct{}

func withActorID(ctx context.Context, actorID string) context.Context {
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		return ctx
	}
	return context.WithValue(ctx, actorContextKey{}, actorID)
}

func actorIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(actorContextKey{}).(string); ok {
		return v
	}
	return ""
}

// EligibilityRequest identifies a pull request whose authoritative eligibility must be fetched server-side.
type EligibilityRequest struct {
	TenantID      string
	RepoID        string
	PullRequestID string
	HeadCommitOID string
	TargetBranch  string
	ActorID       string
}

// EligibilityProvider fetches authoritative PR eligibility state server-side from stravin-review / Core.
type EligibilityProvider interface {
	GetPREligibility(ctx context.Context, req EligibilityRequest) (*EligibilitySnapshot, error)
}

// HTTPReviewClient calls stravin-review over HTTP for authoritative PR eligibility and base retargeting.
type HTTPReviewClient struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPReviewClient creates an HTTP adapter for stravin-review.
func NewHTTPReviewClient(baseURL string) *HTTPReviewClient {
	return &HTTPReviewClient{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Client:  telemetry.NewHTTPClient(5 * time.Second),
	}
}

func (c *HTTPReviewClient) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return http.DefaultClient
}

// RetargetPRBase updates a child PR's target branch in stravin-review during BOTTOM_UP_CASCADE merges.
func (c *HTTPReviewClient) RetargetPRBase(ctx context.Context, req RetargetPRBaseRequest) error {
	payload, err := json.Marshal(map[string]string{
		"target_branch": req.NewBaseRef,
	})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/v1/repos/%s/pulls/%s",
		c.BaseURL,
		url.PathEscape(strings.TrimSpace(req.RepoID)),
		url.PathEscape(strings.TrimSpace(req.PullRequestID)),
	)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint, bytes.NewReader(payload)) //nolint:gosec // operator-configured stravin-review URL
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(tenant.HeaderName, req.TenantID)
	if actorID := actorIDFromContext(ctx); actorID != "" {
		httpReq.Header.Set(rbac.ActorHeaderName, actorID)
	}
	telemetry.InjectHTTP(ctx, httpReq)

	resp, err := c.httpClient().Do(httpReq) //nolint:gosec // operator-configured stravin-review endpoint
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("stravin-review retarget PR returned status %d", resp.StatusCode)
	}
	return nil
}

type reviewPRPayload struct {
	ID                  string `json:"id"`
	RepoID              string `json:"repo_id"`
	TargetBranch        string `json:"target_branch"`
	HeadCommitOID       string `json:"head_commit_oid"`
	State               string `json:"state"`
	HeadSignatureStatus string `json:"head_signature_status"`
}

type reviewDecisionPayload struct {
	ReviewerID string    `json:"reviewer_id"`
	Decision   string    `json:"decision"`
	CreatedAt  time.Time `json:"created_at"`
}

type reviewCommentPayload struct {
	ID       string `json:"id"`
	ThreadID string `json:"thread_id"`
	Resolved bool   `json:"resolved"`
	Outdated bool   `json:"outdated"`
}

// GetPREligibility fetches authoritative PR state, reviews, unresolved thread count, and commit signature
// verification status from stravin-review. Fails closed on any upstream error or state mismatch.
func (c *HTTPReviewClient) GetPREligibility(ctx context.Context, req EligibilityRequest) (*EligibilitySnapshot, error) {
	tenantID := strings.TrimSpace(req.TenantID)
	repoID := strings.TrimSpace(req.RepoID)
	prID := strings.TrimSpace(req.PullRequestID)
	if tenantID == "" || repoID == "" || prID == "" {
		return nil, fmt.Errorf("%w: tenant_id, repo_id, and pull_request_id are required", ErrInvalidArgument)
	}

	var prResp struct {
		PullRequest reviewPRPayload `json:"pull_request"`
	}
	prPath := fmt.Sprintf("/v1/repos/%s/pulls/%s", url.PathEscape(repoID), url.PathEscape(prID))
	if status, err := c.getJSON(ctx, tenantID, req.ActorID, prPath, &prResp); err != nil {
		if status == http.StatusNotFound {
			return nil, fmt.Errorf("%w: pull request %s", ErrNotFound, prID)
		}
		return nil, fmt.Errorf("fetch PR %s from stravin-review: %w", prID, err)
	}
	pr := prResp.PullRequest
	if pr.RepoID != "" && pr.RepoID != repoID {
		return nil, fmt.Errorf("%w: pull request %s belongs to repo %q, not %q", ErrPolicyIneligible, prID, pr.RepoID, repoID)
	}

	state := strings.ToUpper(strings.TrimSpace(pr.State))
	if state != "OPEN" && state != "DRAFT" {
		return nil, fmt.Errorf("%w: pull request %s is %s", ErrInvalidState, prID, pr.State)
	}
	if req.TargetBranch != "" && pr.TargetBranch != "" &&
		NormalizeBranchName(pr.TargetBranch) != NormalizeBranchName(req.TargetBranch) {
		return nil, fmt.Errorf("%w: pull request %s targets %q, not %q", ErrPolicyIneligible, prID, pr.TargetBranch, req.TargetBranch)
	}
	if req.HeadCommitOID != "" && pr.HeadCommitOID != "" && pr.HeadCommitOID != req.HeadCommitOID {
		return nil, fmt.Errorf("%w: pull request %s head_commit_oid is %s, not %s", ErrPolicyIneligible, prID, pr.HeadCommitOID, req.HeadCommitOID)
	}
	effectiveHeadOID := pr.HeadCommitOID
	if effectiveHeadOID == "" {
		effectiveHeadOID = req.HeadCommitOID
	}

	var revResp struct {
		Reviews []reviewDecisionPayload `json:"reviews"`
	}
	revPath := fmt.Sprintf("/v1/repos/%s/pulls/%s/reviews", url.PathEscape(repoID), url.PathEscape(prID))
	if _, err := c.getJSON(ctx, tenantID, req.ActorID, revPath, &revResp); err != nil {
		return nil, fmt.Errorf("fetch reviews for PR %s from stravin-review: %w", prID, err)
	}
	approvals, changesRequested := aggregateReviews(revResp.Reviews, effectiveHeadOID)

	var commentsResp struct {
		Comments []reviewCommentPayload `json:"comments"`
	}
	commentsPath := fmt.Sprintf("/v1/repos/%s/pulls/%s/comments", url.PathEscape(repoID), url.PathEscape(prID))
	if _, err := c.getJSON(ctx, tenantID, req.ActorID, commentsPath, &commentsResp); err != nil {
		return nil, fmt.Errorf("fetch comments for PR %s from stravin-review: %w", prID, err)
	}
	unresolvedThreads := countUnresolvedThreads(commentsResp.Comments)

	sigVerified, err := c.fetchSignatureVerified(ctx, tenantID, req.ActorID, repoID, effectiveHeadOID, pr.HeadSignatureStatus)
	if err != nil {
		return nil, err
	}

	// shortcut: stravin-review does not yet expose commit-graph linearity; fail closed (false) when
	// require_linear_history is enabled until Core/Review exposes authoritative linearity verification.
	return &EligibilitySnapshot{
		IsDraft:               state == "DRAFT",
		UnresolvedThreadCount: unresolvedThreads,
		Approvals:             approvals,
		ChangesRequestedBy:    changesRequested,
		SignatureVerified:     sigVerified,
		IsLinearHistory:       false,
		EvaluatedAt:           time.Now().UTC(),
	}, nil
}

func (c *HTTPReviewClient) fetchSignatureVerified(
	ctx context.Context,
	tenantID, actorID, repoID, commitOID, prHeadSigStatus string,
) (bool, error) {
	if strings.TrimSpace(commitOID) == "" {
		return false, nil
	}
	var sigResp struct {
		Status string `json:"status"`
	}
	sigPath := fmt.Sprintf("/v1/repos/%s/commits/%s/signature", url.PathEscape(repoID), url.PathEscape(commitOID))
	status, err := c.getJSON(ctx, tenantID, actorID, sigPath, &sigResp)
	if err != nil {
		if status == http.StatusNotFound {
			return strings.EqualFold(strings.TrimSpace(prHeadSigStatus), "VERIFIED"), nil
		}
		return false, fmt.Errorf("fetch commit signature %s from stravin-review: %w", commitOID, err)
	}
	return strings.EqualFold(strings.TrimSpace(sigResp.Status), "VERIFIED"), nil
}

// GetPRContent fetches the PR's effective new objects and commits from stravin-review without
// the push-time evaluation budget so Gate evaluates Push content rules and Branch A4 rules
// before landing (ADR-0007 §2.1 A4, §2.3, §5.4).
func (c *HTTPReviewClient) GetPRContent(
	ctx context.Context,
	tenantID, repoID, prID, baseOID, headOID, actorID string,
) (*PRContentFacts, error) {
	tenantID = strings.TrimSpace(tenantID)
	repoID = strings.TrimSpace(repoID)
	prID = strings.TrimSpace(prID)
	if tenantID == "" || repoID == "" || prID == "" {
		return nil, fmt.Errorf("%w: tenant_id, repo_id, and pr_id are required", ErrInvalidArgument)
	}

	var (
		commits []PRCommitFact
		files   []PRFileFact
		mu      sync.Mutex
	)
	g, gCtx := errgroup.WithContext(ctx)

	g.Go(func() error {
		type commitPayload struct {
			OID                string   `json:"oid"`
			ParentOIDs         []string `json:"parent_oids"`
			AuthorEmail        string   `json:"author_email"`
			CommitterEmail     string   `json:"committer_email"`
			Subject            string   `json:"subject"`
			Body               string   `json:"body"`
			Verified           bool     `json:"verified"`
			VerificationStatus string   `json:"verification_status"`
		}
		seenOIDs := make(map[string]struct{})
		seenCursors := make(map[string]struct{})
		var parsed []PRCommitFact
		cursor := ""
		for {
			commitsPath := fmt.Sprintf("/v1/repos/%s/pulls/%s/commits?limit=100", url.PathEscape(repoID), url.PathEscape(prID))
			if cursor != "" {
				commitsPath += "&cursor=" + url.QueryEscape(cursor)
			}
			var resp struct {
				Commits    []commitPayload `json:"commits"`
				HasMore    bool            `json:"has_more"`
				NextCursor string          `json:"next_cursor"`
			}
			if _, err := c.getJSON(gCtx, tenantID, actorID, commitsPath, &resp); err != nil {
				return fmt.Errorf("fetch PR %s commits from stravin-review: %w", prID, err)
			}
			for _, cm := range resp.Commits {
				oidKey := strings.ToLower(strings.TrimSpace(cm.OID))
				if oidKey != "" {
					if _, dup := seenOIDs[oidKey]; dup {
						continue
					}
					seenOIDs[oidKey] = struct{}{}
				}
				msg := cm.Subject
				if body := strings.TrimSpace(cm.Body); body != "" {
					if msg != "" {
						msg += "\n\n" + body
					} else {
						msg = body
					}
				}
				parsed = append(parsed, PRCommitFact{
					OID:               cm.OID,
					ParentOIDs:        cm.ParentOIDs,
					Message:           msg,
					AuthorEmail:       cm.AuthorEmail,
					CommitterEmail:    cm.CommitterEmail,
					SignatureVerified: cm.Verified || strings.EqualFold(strings.TrimSpace(cm.VerificationStatus), "VERIFIED"),
					SignatureStatus:   cm.VerificationStatus,
				})
			}
			if !resp.HasMore {
				break
			}
			next := strings.TrimSpace(resp.NextCursor)
			if next == "" {
				return fmt.Errorf("fetch PR %s commits from stravin-review: incomplete commit list (has_more=true without next_cursor)", prID)
			}
			nextKey := strings.ToLower(next)
			if _, seen := seenCursors[nextKey]; seen {
				return fmt.Errorf("fetch PR %s commits from stravin-review: pagination cycle detected at cursor %s", prID, next)
			}
			seenCursors[nextKey] = struct{}{}
			cursor = next
		}
		mu.Lock()
		commits = parsed
		mu.Unlock()
		return nil
	})

	g.Go(func() error {
		var resp struct {
			HeadOID string `json:"head_oid"`
			Files   []struct {
				Path         string `json:"path"`
				OldPath      string `json:"old_path"`
				ChangeKind   string `json:"change_kind"`
				NewBlobOID   string `json:"new_blob_oid"`
				NewSizeBytes uint64 `json:"new_size_bytes"`
			} `json:"files"`
		}
		// Always request the unscoped PR diff so stravin-review computes the three-dot diff
		// against the PR's merge base (supplying base_oid/head_oid triggers two-dot range diff).
		diffPath := fmt.Sprintf("/v1/repos/%s/pulls/%s/diff", url.PathEscape(repoID), url.PathEscape(prID))
		if _, err := c.getJSON(gCtx, tenantID, actorID, diffPath, &resp); err != nil {
			return fmt.Errorf("fetch PR %s diff from stravin-review: %w", prID, err)
		}
		if expHead := strings.TrimSpace(headOID); expHead != "" {
			if gotHead := strings.TrimSpace(resp.HeadOID); gotHead != "" && !strings.EqualFold(gotHead, expHead) {
				return fmt.Errorf("PR %s diff head_oid mismatch: got %s, expected %s", prID, gotHead, expHead)
			}
		}
		parsed := make([]PRFileFact, 0, len(resp.Files))
		for _, f := range resp.Files {
			parsed = append(parsed, PRFileFact{
				Path:       f.Path,
				OldPath:    f.OldPath,
				ChangeKind: f.ChangeKind,
				BlobOID:    f.NewBlobOID,
				SizeBytes:  int64(f.NewSizeBytes), //nolint:gosec // git blob sizes are bounded well below math.MaxInt64
			})
		}
		mu.Lock()
		files = parsed
		mu.Unlock()
		return nil
	})

	if err := g.Wait(); err != nil {
		return nil, err
	}
	return &PRContentFacts{
		Files:   files,
		Commits: commits,
	}, nil
}

func (c *HTTPReviewClient) getJSON(ctx context.Context, tenantID, actorID, path string, dst any) (int, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil) //nolint:gosec // operator-configured stravin-review URL
	if err != nil {
		return 0, err
	}
	httpReq.Header.Set(tenant.HeaderName, tenantID)
	if actorID = strings.TrimSpace(actorID); actorID != "" {
		httpReq.Header.Set(rbac.ActorHeaderName, actorID)
	}
	telemetry.InjectHTTP(ctx, httpReq)

	resp, err := c.httpClient().Do(httpReq) //nolint:gosec // operator-configured stravin-review endpoint
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, fmt.Errorf("stravin-review GET %s returned status %d", path, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst); err != nil {
		return resp.StatusCode, err
	}
	return resp.StatusCode, nil
}

func aggregateReviews(reviews []reviewDecisionPayload, commitOID string) ([]ApprovalRecord, []string) {
	ordered := append([]reviewDecisionPayload(nil), reviews...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].CreatedAt.IsZero() || ordered[j].CreatedAt.IsZero() {
			return false
		}
		return ordered[i].CreatedAt.Before(ordered[j].CreatedAt)
	})

	latest := make(map[string]string, len(ordered))
	for _, r := range ordered {
		reviewer := strings.TrimSpace(r.ReviewerID)
		if reviewer == "" {
			continue
		}
		dec := strings.ToUpper(strings.TrimSpace(r.Decision))
		if dec == "APPROVED" || dec == "CHANGES_REQUESTED" {
			latest[reviewer] = dec
		}
	}

	var approverIDs []string
	var changesReq []string
	for reviewer, dec := range latest {
		switch dec {
		case "APPROVED":
			approverIDs = append(approverIDs, reviewer)
		case "CHANGES_REQUESTED":
			changesReq = append(changesReq, reviewer)
		}
	}
	sort.Strings(approverIDs)
	sort.Strings(changesReq)

	approvals := make([]ApprovalRecord, 0, len(approverIDs))
	for _, id := range approverIDs {
		approvals = append(approvals, ApprovalRecord{
			ActorID:   id,
			CommitOID: commitOID,
		})
	}
	return approvals, changesReq
}

func countUnresolvedThreads(comments []reviewCommentPayload) int {
	unresolved := make(map[string]struct{})
	for _, c := range comments {
		if c.Resolved || c.Outdated {
			continue
		}
		key := strings.TrimSpace(c.ThreadID)
		if key == "" {
			key = strings.TrimSpace(c.ID)
		}
		if key != "" {
			unresolved[key] = struct{}{}
		}
	}
	return len(unresolved)
}
