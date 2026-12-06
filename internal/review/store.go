package review

import (
	"context"
	"time"
)

// ListPRFilter filters pull requests within a tenant and repository.
type ListPRFilter struct {
	RepoID string
	State  PRState
	Limit  int
	Offset int
}

// ListRecentPRsFilter filters recent pull requests across repositories within a tenant.
type ListRecentPRsFilter struct {
	RepoIDs          []string
	PublicOnly       bool
	IncludeAllStates bool
	Limit            int
}

// CommitSignatureKey identifies a single commit signature lookup within a tenant.
type CommitSignatureKey struct {
	RepoID    string
	CommitOID string
}

// Store defines the Geo-Ready persistence contract for stravin-review.
// Every operation requires a non-empty tenantID and enforces strict tenant isolation.
type Store interface {
	CreatePullRequest(ctx context.Context, pr *PullRequest) error
	GetPullRequest(ctx context.Context, tenantID, prID string) (*PullRequest, error)
	GetPullRequestsByIDs(ctx context.Context, tenantID string, prIDs []string) ([]*PullRequest, error)
	GetPullRequestByNumber(ctx context.Context, tenantID, repoID string, number int64) (*PullRequest, error)
	ListPullRequests(ctx context.Context, tenantID string, filter ListPRFilter) ([]*PullRequest, error)
	ListRecentPullRequests(ctx context.Context, tenantID string, filter ListRecentPRsFilter) ([]*RecentPullRequest, error)
	ListOpenByRepo(ctx context.Context, tenantID, repoID string) ([]*PullRequest, error)
	ListByStack(ctx context.Context, tenantID, stackID string) ([]*PullRequest, error)
	UpdatePullRequest(ctx context.Context, pr *PullRequest) error
	IncrementReviewStateRev(ctx context.Context, tenantID, prID string) (int64, error)
	NextPRNumber(ctx context.Context, tenantID, repoID string) (int64, error)

	CreateReview(ctx context.Context, rev *Review) error
	GetReview(ctx context.Context, tenantID, prID, reviewID string) (*Review, error)
	ListReviews(ctx context.Context, tenantID, prID string) ([]*Review, error)
	ListReviewsByPRIDs(ctx context.Context, tenantID string, prIDs []string) (map[string][]*Review, error)
	DismissReview(ctx context.Context, tenantID, prID, reviewID, dismissedBy, reason string, dismissedAt time.Time) (*Review, error)

	CreateInlineComment(ctx context.Context, comment *InlineComment) error
	GetInlineComment(ctx context.Context, tenantID, prID, commentID string) (*InlineComment, error)
	UpdateInlineComment(ctx context.Context, comment *InlineComment) error
	DeleteInlineComment(ctx context.Context, tenantID, prID, commentID string) error
	ListInlineComments(ctx context.Context, tenantID, prID string) ([]*InlineComment, error)
	ListInlineCommentsByPRIDs(ctx context.Context, tenantID string, prIDs []string) (map[string][]*InlineComment, error)
	SetThreadResolved(ctx context.Context, tenantID, prID, threadID string, resolved bool, resolvedBy string, resolvedAt *time.Time) (int, error)
	MarkCommentsOutdated(ctx context.Context, tenantID, prID, activeCommitOID string) (int, error)

	UpsertCommitSignature(ctx context.Context, sig *CommitSignature) error
	GetCommitSignature(ctx context.Context, tenantID, repoID, commitOID string) (*CommitSignature, error)
	GetCommitSignaturesByCommits(ctx context.Context, tenantID string, keys []CommitSignatureKey) (map[CommitSignatureKey]*CommitSignature, error)

	UpsertRepository(ctx context.Context, repo *Repository) error
	CreateRepository(ctx context.Context, repo *Repository) error
	UpdateRepository(ctx context.Context, tenantID, oldOwnerSlug, oldName string, repo *Repository) error
	GetRepositoryByOwnerName(ctx context.Context, tenantID, ownerSlug, name string) (*Repository, error)
	GetRepositoryByCoreKeys(ctx context.Context, tenantID, coreTenantID, coreRepoID string) (*Repository, error)
	ListRepositories(ctx context.Context, tenantID string, filter ListReposFilter) ([]*Repository, error)
	ListRepositoriesNeedingLanguageBackfill(ctx context.Context, limit int) ([]*Repository, error)
	UpdateRepositoryLanguages(ctx context.Context, tenantID, repoID string, languages map[string]int64, updatedAt time.Time) error
	DeleteRepository(ctx context.Context, tenantID, ownerSlug, name string) error
	DeleteRepositoriesByOrg(ctx context.Context, tenantID, orgSlug string) (int, error)
	MoveRepositoriesByOrg(ctx context.Context, tenantID, oldOrgPath, newOrgPath string) ([]*Repository, error)

	CreateOrgPropertyDefinition(ctx context.Context, def *OrgPropertyDefinition) error
	GetOrgPropertyDefinition(ctx context.Context, tenantID, orgID, name string) (*OrgPropertyDefinition, error)
	ListOrgPropertyDefinitions(ctx context.Context, tenantID string, orgIDs []string) ([]*OrgPropertyDefinition, error)
	UpdateOrgPropertyDefinition(ctx context.Context, def *OrgPropertyDefinition) error
	DeleteOrgPropertyDefinition(ctx context.Context, tenantID, orgID, name string) error
	UpdateRepositoryCustomProperties(ctx context.Context, tenantID, ownerSlug, name string, props map[string]string, updatedAt time.Time) error
}
