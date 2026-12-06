// Package review implements the stravin-review service: Pull Request lifecycle,
// stacked PRs, inline diff comment threads, GPG/SSH commit signature verification,
// Core GitData gRPC integration, and NATS JetStream event handling.
package review

import (
	"errors"
	"strings"
	"time"
)

// PRState represents the lifecycle state of a Pull Request.
type PRState string

const (
	PRStateOpen   PRState = "OPEN"
	PRStateDraft  PRState = "DRAFT"
	PRStateMerged PRState = "MERGED"
	PRStateClosed PRState = "CLOSED"
)

// IsOpenLike reports whether a PR is currently active (OPEN or DRAFT).
func (s PRState) IsOpenLike() bool {
	return s == PRStateOpen || s == PRStateDraft
}

// StackMergeMode controls how stacked pull requests merge.
type StackMergeMode string

const (
	StackMergeModeFullStackAtomic StackMergeMode = "FULL_STACK_ATOMIC"
	StackMergeModeBottomUpCascade StackMergeMode = "BOTTOM_UP_CASCADE"
)

// IsValid reports whether m is a supported StackMergeMode.
func (m StackMergeMode) IsValid() bool {
	return m == StackMergeModeFullStackAtomic || m == StackMergeModeBottomUpCascade
}

// ReviewDecision represents a reviewer's verdict on a pull request.
type ReviewDecision string

const (
	ReviewDecisionApproved         ReviewDecision = "APPROVED"
	ReviewDecisionChangesRequested ReviewDecision = "CHANGES_REQUESTED"
	ReviewDecisionCommented        ReviewDecision = "COMMENTED"
)

// IsValid reports whether d is a supported ReviewDecision.
func (d ReviewDecision) IsValid() bool {
	return d == ReviewDecisionApproved ||
		d == ReviewDecisionChangesRequested ||
		d == ReviewDecisionCommented
}

// SignatureStatus represents the cryptographic verification verdict of a commit signature.
type SignatureStatus string

const (
	SignatureStatusVerified         SignatureStatus = "VERIFIED"
	SignatureStatusUnverified       SignatureStatus = "UNVERIFIED"
	SignatureStatusInvalidSignature SignatureStatus = "INVALID_SIGNATURE"
	SignatureStatusUnknownKey       SignatureStatus = "UNKNOWN_KEY"
	SignatureStatusKeyExpired       SignatureStatus = "KEY_EXPIRED"
	SignatureStatusEmailMismatch    SignatureStatus = "EMAIL_MISMATCH"
)

// ReviewerKind distinguishes user reviewers from team reviewers on a pull request.
type ReviewerKind string

const (
	ReviewerKindUser ReviewerKind = "user"
	ReviewerKindTeam ReviewerKind = "team"
)

// ActorKind identifies the principal type performing a PR or review action (ADR-0007).
type ActorKind string

const (
	ActorKindHuman   ActorKind = "human"
	ActorKindAgent   ActorKind = "agent"
	ActorKindApp     ActorKind = "app"
	ActorKindService ActorKind = "service"
)

// NormalizeActorKind validates and canonicalizes an ActorKind value.
// Empty input defaults to ActorKindHuman.
func NormalizeActorKind(raw string) (ActorKind, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return ActorKindHuman, true
	}
	switch ActorKind(trimmed) {
	case ActorKindHuman, ActorKindAgent, ActorKindApp, ActorKindService:
		return ActorKind(trimmed), true
	default:
		return "", false
	}
}

// PRReviewer represents a requested reviewer (user or team) on a pull request.
type PRReviewer struct {
	Kind        ReviewerKind `json:"kind"`
	ID          string       `json:"id"`
	Slug        string       `json:"slug"`
	DisplayName string       `json:"display_name,omitempty"`
	AvatarURL   string       `json:"avatar_url,omitempty"`
}

// PRAssignee represents a write-eligible user assigned to a pull request.
type PRAssignee struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

// RepoLabel represents a color-coded label attached to a pull request or repository.
type RepoLabel struct {
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description,omitempty"`
}

// Sentinel domain errors.
var (
	ErrNotFound              = errors.New("review: resource not found")
	ErrInvalidArgument       = errors.New("review: invalid argument")
	ErrInvalidState          = errors.New("review: invalid state transition")
	ErrStackCycle            = errors.New("review: cyclic stacked pull request branch dependency")
	ErrStackNeedsRebase      = errors.New("review: stacked pull request needs rebase before merge")
	ErrTenantMismatch        = errors.New("review: tenant mismatch")
	ErrUnauthorized          = errors.New("review: unauthorized")
	ErrForbidden             = errors.New("review: forbidden")
	ErrConflict              = errors.New("review: resource already exists")
	ErrPolicyBlocked         = errors.New("review: blocked by branch protection policy")
	ErrPolicyScopeRequired   = errors.New("review: policy scope admin permission required")
	ErrSelfApprovalForbidden = errors.New("review: pull request author or initiator cannot approve their own pull request")
	ErrHeadOIDMismatch       = errors.New("review: pull request head_commit_oid does not match requested head_oid")
	ErrGateUnavailable       = errors.New("review: merging is temporarily unavailable")
)

// PullRequest is the core domain entity for a Stravin pull request.
type PullRequest struct {
	ID                  string          `json:"id"`
	TenantID            string          `json:"tenant_id"`
	RepoID              string          `json:"repo_id"`
	Number              int64           `json:"number"`
	Title               string          `json:"title"`
	Description         string          `json:"description"`
	AuthorID            string          `json:"author_id"`
	AuthorUsername      string          `json:"author_username,omitempty"`
	InitiatorID         string          `json:"initiator_id,omitempty"`
	LastPusherID        string          `json:"last_pusher_id,omitempty"`
	ReviewStateRev      int64           `json:"review_state_rev"`
	SourceBranch        string          `json:"source_branch"`
	TargetBranch        string          `json:"target_branch"`
	HeadCommitOID       string          `json:"head_commit_oid"`
	BaseCommitOID       string          `json:"base_commit_oid"`
	MergeCommitOID      string          `json:"merge_commit_oid,omitempty"`
	ObjectFormat        string          `json:"object_format"`
	State               PRState         `json:"state"`
	StackID             string          `json:"stack_id,omitempty"`
	ParentPullRequestID string          `json:"parent_pull_request_id,omitempty"`
	StackPosition       int             `json:"stack_position,omitempty"`
	StackMergeMode      StackMergeMode  `json:"stack_merge_mode"`
	NeedsRebase         bool            `json:"needs_rebase"`
	HeadSignatureStatus SignatureStatus `json:"head_signature_status"`
	Reviewers           []PRReviewer    `json:"reviewers,omitempty"`
	Assignees           []PRAssignee    `json:"assignees,omitempty"`
	Labels              []RepoLabel     `json:"labels,omitempty"`
	CommentCount        int             `json:"comment_count,omitempty"`
	LastRefULID         string          `json:"last_ref_ulid,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

// RecentPullRequest enriches a PullRequest with repository catalog coordinates for dashboard feeds.
type RecentPullRequest struct {
	PullRequest
	RepoFullName string `json:"repo_full_name"`
	OwnerSlug    string `json:"owner_slug"`
	RepoName     string `json:"repo_name"`
}

// Review records a reviewer decision on a pull request.
type Review struct {
	ID               string         `json:"id"`
	TenantID         string         `json:"tenant_id"`
	PullRequestID    string         `json:"pull_request_id"`
	ReviewerID       string         `json:"reviewer_id"`
	ReviewerUsername string         `json:"reviewer_username,omitempty"`
	Decision         ReviewDecision `json:"decision"`
	Summary          string         `json:"summary"`
	CommitOID        string         `json:"commit_oid,omitempty"`
	TreeOID          string         `json:"tree_oid,omitempty"`
	ActorKind        ActorKind      `json:"actor_kind,omitempty"`
	DismissedBy      string         `json:"dismissed_by,omitempty"`
	DismissedAt      *time.Time     `json:"dismissed_at,omitempty"`
	DismissalReason  string         `json:"dismissal_reason,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
}

// IsDismissed reports whether the review has been manually dismissed.
func (r *Review) IsDismissed() bool {
	return r != nil && (r.DismissedAt != nil || strings.TrimSpace(r.DismissedBy) != "")
}

// InlineComment represents a PR comment: either an inline diff thread comment
// (non-empty FilePath) or a general PR conversation comment (empty FilePath, LineNumber 0).
type InlineComment struct {
	ID                 string     `json:"id"`
	TenantID           string     `json:"tenant_id"`
	PullRequestID      string     `json:"pull_request_id"`
	ThreadID           string     `json:"thread_id"`
	AuthorID           string     `json:"author_id"`
	AuthorUsername     string     `json:"author_username,omitempty"`
	FilePath           string     `json:"file_path"`
	LineNumber         int32      `json:"line_number"`
	CommitOID          string     `json:"commit_oid"`
	Body               string     `json:"body"`
	HiddenReason       string     `json:"hidden_reason,omitempty"`
	Resolved           bool       `json:"resolved"`
	ResolvedBy         string     `json:"resolved_by,omitempty"`
	ResolvedByUsername string     `json:"resolved_by_username,omitempty"`
	ResolvedAt         *time.Time `json:"resolved_at,omitempty"`
	Outdated           bool       `json:"outdated"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
}

// ThreadResolutionResult describes the updated resolution state of a PR comment thread.
type ThreadResolutionResult struct {
	ThreadID           string     `json:"thread_id"`
	Resolved           bool       `json:"resolved"`
	Updated            int        `json:"updated"`
	ResolvedBy         string     `json:"resolved_by,omitempty"`
	ResolvedByUsername string     `json:"resolved_by_username,omitempty"`
	ResolvedAt         *time.Time `json:"resolved_at,omitempty"`
}

// validCommentHiddenReasons maps lower-case reason inputs to their canonical display labels.
var validCommentHiddenReasons = map[string]string{
	"spam":        "Spam",
	"abuse":       "Abuse",
	"off-topic":   "Off-topic",
	"outdated":    "Outdated",
	"duplicate":   "Duplicate",
	"resolved":    "Resolved",
	"low quality": "Low quality",
}

// NormalizeCommentHiddenReason validates and canonicalizes a comment hide reason.
// An empty string clears the hidden state (unhide) and is valid.
func NormalizeCommentHiddenReason(reason string) (string, bool) {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return "", true
	}
	canonical, ok := validCommentHiddenReasons[strings.ToLower(trimmed)]
	return canonical, ok
}

// IsConversation reports whether the comment is a general PR conversation comment
// (not anchored to a specific diff file or line).
func (c *InlineComment) IsConversation() bool {
	return c != nil && strings.TrimSpace(c.FilePath) == ""
}

// CommitSignature stores cached commit signature verification status.
type CommitSignature struct {
	ID                string          `json:"id"`
	TenantID          string          `json:"tenant_id"`
	RepoID            string          `json:"repo_id"`
	CommitOID         string          `json:"commit_oid"`
	Status            SignatureStatus `json:"status"`
	SignerPrincipalID string          `json:"signer_principal_id,omitempty"`
	KeyFingerprint    string          `json:"key_fingerprint,omitempty"`
	VerifiedAt        time.Time       `json:"verified_at"`
}

// NormalizeBranch strips a leading "refs/heads/" prefix so branch comparisons are canonical.
func NormalizeBranch(branch string) string {
	b := strings.TrimSpace(branch)
	return strings.TrimPrefix(b, "refs/heads/")
}

// NormalizeTag strips a leading "refs/tags/" prefix so tag comparisons are canonical.
func NormalizeTag(tag string) string {
	t := strings.TrimSpace(tag)
	return strings.TrimPrefix(t, "refs/tags/")
}

// ValidObjectFormat reports whether format is "sha1" or "sha256".
func ValidObjectFormat(format string) bool {
	return format == "sha1" || format == "sha256"
}
