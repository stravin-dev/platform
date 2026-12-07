package review

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// RepoVisibility classifies repository read access.
type RepoVisibility string

const (
	RepoVisibilityPublic   RepoVisibility = "public"
	RepoVisibilityPrivate  RepoVisibility = "private"
	RepoVisibilityInternal RepoVisibility = "internal"
)

// RepoOwnerType classifies whether a repository is owned by a user or an organization.
type RepoOwnerType string

const (
	RepoOwnerTypeUser RepoOwnerType = "user"
	RepoOwnerTypeOrg  RepoOwnerType = "org"
)

// RepoCIStatus reflects the latest Stravin Run pipeline status for repository cards.
type RepoCIStatus string

const (
	RepoCIStatusPassing RepoCIStatus = "passing"
	RepoCIStatusRunning RepoCIStatus = "running"
	RepoCIStatusFailing RepoCIStatus = "failing"
	RepoCIStatusNone    RepoCIStatus = "none"
)

const (
	// DefaultBlobPreviewMaxBytes caps inline UTF-8 blob previews to 512 KiB.
	DefaultBlobPreviewMaxBytes uint64 = 512 << 10
	// DefaultReadmeMaxBytes caps README blob fetches to 1 MiB.
	DefaultReadmeMaxBytes uint64 = 1 << 20
	// DefaultCommitLogLimit is the default page size for repository commit history.
	DefaultCommitLogLimit uint32 = 30
	// MaxCommitLogLimit caps commit log page size per request.
	MaxCommitLogLimit uint32 = 100
	// MaxDirCompactionDepth bounds recursive single-child directory compaction in tree listings.
	MaxDirCompactionDepth = 10
	// MaxArchiveDepth caps recursive directory traversal when building directory zip archives.
	MaxArchiveDepth = 32
	// MaxArchiveFiles caps the number of files written into a directory zip archive.
	MaxArchiveFiles = 2000
	// MaxArchiveTotalBytes caps the total uncompressed bytes included in a directory zip archive (16 MiB).
	MaxArchiveTotalBytes uint64 = 16 << 20
	// MaxArchiveSingleBlobBytes caps a single blob read when building a directory zip archive (8 MiB).
	MaxArchiveSingleBlobBytes uint64 = 8 << 20
)

var reRepoSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$`)

// Repository stores catalog metadata for a repository in review.repositories.
type Repository struct {
	ID                       string            `json:"id"`
	TenantID                 string            `json:"tenant_id"`
	OwnerType                RepoOwnerType     `json:"owner_type"`
	OwnerSlug                string            `json:"owner_slug"`
	Name                     string            `json:"name"`
	FullName                 string            `json:"full_name"`
	CoreTenantID             string            `json:"core_tenant_id,omitempty"`
	CoreRepoID               string            `json:"core_repo_id,omitempty"`
	Description              string            `json:"description"`
	Topics                   []string          `json:"topics"`
	LicenseSPDX              string            `json:"license_spdx"`
	HomepageURL              string            `json:"homepage_url"`
	Visibility               RepoVisibility    `json:"visibility"`
	DefaultBranch            string            `json:"default_branch"`
	Languages                map[string]int64  `json:"languages"`
	Settings                 map[string]any    `json:"settings,omitempty"`
	CustomProperties         map[string]string `json:"custom_properties,omitempty"`
	LatestReleaseTag         string            `json:"latest_release_tag,omitempty"`
	LatestReleasePublishedAt *time.Time        `json:"latest_release_published_at,omitempty"`
	ReleaseCount             int               `json:"release_count"`
	StarCount                int               `json:"star_count"`
	WatchCount               int               `json:"watch_count"`
	OpenPRCount              int               `json:"open_pr_count"`
	CIStatus                 RepoCIStatus      `json:"ci_status"`
	UpdatedAt                time.Time         `json:"updated_at"`
	CreatedAt                time.Time         `json:"created_at"`
}

// CoreKeys returns the immutable (root_tenant_id, repo_id) storage keys for stravin-core
// when populated, falling back cleanly to legacy (owner_slug, name) for pre-ADR-0006 repos.
func (r *Repository) CoreKeys() (coreTenant, coreRepo string) {
	if r == nil {
		return "", ""
	}
	if strings.TrimSpace(r.CoreTenantID) != "" && strings.TrimSpace(r.CoreRepoID) != "" {
		return r.CoreTenantID, r.CoreRepoID
	}
	return r.OwnerSlug, r.Name
}

// LanguageBreakdown represents one language's byte share in a repository.
type LanguageBreakdown struct {
	Name       string  `json:"name"`
	Bytes      int64   `json:"bytes"`
	Percentage float64 `json:"percentage"`
}

// LanguagePercentages computes sorted language shares rounded to 1 decimal place.
func (r *Repository) LanguagePercentages() []LanguageBreakdown {
	if r == nil || len(r.Languages) == 0 {
		return []LanguageBreakdown{}
	}
	var total int64
	for _, n := range r.Languages {
		if n > 0 {
			total += n
		}
	}
	if total == 0 {
		return []LanguageBreakdown{}
	}
	out := make([]LanguageBreakdown, 0, len(r.Languages))
	for name, n := range r.Languages {
		if n <= 0 {
			continue
		}
		pct := math.Round((float64(n)*1000)/float64(total)) / 10
		out = append(out, LanguageBreakdown{
			Name:       name,
			Bytes:      n,
			Percentage: pct,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// PrimaryLanguage returns the language with the highest byte count, or empty string.
func (r *Repository) PrimaryLanguage() string {
	langs := r.LanguagePercentages()
	if len(langs) == 0 {
		return ""
	}
	return langs[0].Name
}

// ListReposFilter filters repository catalog listings for users and organizations.
type ListReposFilter struct {
	OwnerType      RepoOwnerType
	OwnerSlug      string
	IncludeSubOrgs bool
	Query          string
	Language       string
	Visibility     RepoVisibility // "" for all, "public", or "private"
	Sort           string         // "updated" (default), "name", "stars"
	Limit          int
	Offset         int
}

// UpsertRepositoryInput creates or updates a repository catalog record.
type UpsertRepositoryInput struct {
	OwnerType                RepoOwnerType    `json:"owner_type"`
	OwnerSlug                string           `json:"owner_slug"`
	Name                     string           `json:"name"`
	Description              string           `json:"description"`
	Topics                   []string         `json:"topics"`
	LicenseSPDX              string           `json:"license_spdx"`
	HomepageURL              string           `json:"homepage_url"`
	Visibility               RepoVisibility   `json:"visibility"`
	DefaultBranch            string           `json:"default_branch"`
	Languages                map[string]int64 `json:"languages"`
	Settings                 map[string]any   `json:"settings,omitempty"`
	LatestReleaseTag         string           `json:"latest_release_tag,omitempty"`
	LatestReleasePublishedAt *time.Time       `json:"latest_release_published_at,omitempty"`
	ReleaseCount             int              `json:"release_count"`
	StarCount                int              `json:"star_count"`
	WatchCount               int              `json:"watch_count"`
	OpenPRCount              int              `json:"open_pr_count"`
	CIStatus                 RepoCIStatus     `json:"ci_status"`
}

// VerifiedCommit pairs a Core GitData CommitEntry with cryptographic verification status.
type VerifiedCommit struct {
	OID                string          `json:"oid"`
	ShortOID           string          `json:"short_oid"`
	TreeOID            string          `json:"tree_oid"`
	ParentOIDs         []string        `json:"parent_oids"`
	AuthorName         string          `json:"author_name"`
	AuthorEmail        string          `json:"author_email"`
	AuthorTime         string          `json:"author_time"`
	CommitterName      string          `json:"committer_name"`
	CommitterEmail     string          `json:"committer_email"`
	CommitterTime      string          `json:"committer_time"`
	Subject            string          `json:"subject"`
	Body               string          `json:"body,omitempty"`
	Verified           bool            `json:"verified"`
	VerificationStatus SignatureStatus `json:"verification_status"`
	VerificationReason string          `json:"verification_reason"`
	SignerPrincipalID  string          `json:"signer_principal_id,omitempty"`
	KeyFingerprint     string          `json:"key_fingerprint,omitempty"`
	KeyType            string          `json:"key_type,omitempty"`
}

// TreeEntryWithCommit joins a Git tree entry with its latest touching commit summary.
type TreeEntryWithCommit struct {
	Name       string         `json:"name"`
	Path       string         `json:"path"`
	Mode       string         `json:"mode"`
	Type       string         `json:"type"`
	OID        string         `json:"oid"`
	SizeBytes  uint64         `json:"size_bytes"`
	LastCommit *CommitSummary `json:"last_commit,omitempty"`
}

// ReadmeHint summarizes README availability on a repository overview response.
type ReadmeHint struct {
	Present   bool   `json:"present"`
	Path      string `json:"path,omitempty"`
	OID       string `json:"oid,omitempty"`
	SizeBytes uint64 `json:"size_bytes,omitempty"`
}

// RepoOverviewResponse aggregates catalog metadata, refs, latest verified commit, root tree, languages, and README hint.
type RepoOverviewResponse struct {
	Repository    *Repository           `json:"repository"`
	Ref           string                `json:"ref"`
	DefaultBranch string                `json:"default_branch"`
	HeadOID       string                `json:"head_oid,omitempty"`
	BranchCount   uint32                `json:"branch_count"`
	TagCount      uint32                `json:"tag_count"`
	Refs          []RefEntry            `json:"refs"`
	TotalCommits  uint64                `json:"total_commits"`
	LatestCommit  *VerifiedCommit       `json:"latest_commit,omitempty"`
	Entries       []TreeEntryWithCommit `json:"entries"`
	Languages     []LanguageBreakdown   `json:"languages"`
	Readme        ReadmeHint            `json:"readme"`
}

// RepoTreeResponse returns a directory listing with per-path last commits and latest commit for the path.
type RepoTreeResponse struct {
	Ref          string                `json:"ref"`
	Path         string                `json:"path"`
	TreeOID      string                `json:"tree_oid,omitempty"`
	LatestCommit *VerifiedCommit       `json:"latest_commit,omitempty"`
	Entries      []TreeEntryWithCommit `json:"entries"`
}

// RepoBlobResponse returns file blob metadata and a bounded UTF-8 text preview (omitted for binary files).
type RepoBlobResponse struct {
	Ref         string `json:"ref"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	OID         string `json:"oid"`
	SizeBytes   uint64 `json:"size_bytes"`
	IsBinary    bool   `json:"is_binary"`
	IsSVG       bool   `json:"is_svg"`
	Truncated   bool   `json:"truncated"`
	ContentType string `json:"content_type"`
	Content     string `json:"content,omitempty"`
}

// RepoReadmeResponse returns raw Markdown metadata alongside strictly XSS-sanitized HTML.
type RepoReadmeResponse struct {
	Ref           string `json:"ref"`
	Path          string `json:"path"`
	OID           string `json:"oid"`
	SizeBytes     uint64 `json:"size_bytes"`
	RawMarkdown   string `json:"raw_markdown"`
	SanitizedHTML string `json:"sanitized_html"`
}

// RepoCommitsResponse returns verified commit history for a repository ref and optional path.
type RepoCommitsResponse struct {
	Ref          string           `json:"ref"`
	Path         string           `json:"path,omitempty"`
	TotalCommits uint64           `json:"total_commits"`
	Commits      []VerifiedCommit `json:"commits"`
	HasMore      bool             `json:"has_more"`
	NextCursor   string           `json:"next_cursor,omitempty"`
}

// ValidateRepoPath strictly rejects path traversal (".."), NUL bytes, backslashes, and leading "-".
func ValidateRepoPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrInvalidArgument)
	}
	if strings.Contains(raw, "\\") {
		return "", fmt.Errorf("%w: path contains backslash", ErrInvalidArgument)
	}
	trimmed := strings.TrimPrefix(raw, "/")
	trimmed = strings.TrimSuffix(trimmed, "/")
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: path must not start with '-'", ErrInvalidArgument)
	}
	segments := strings.Split(trimmed, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid path segment %q", ErrInvalidArgument, seg)
		}
		if strings.HasPrefix(seg, "-") {
			return "", fmt.Errorf("%w: path segment must not start with '-'", ErrInvalidArgument)
		}
	}
	return strings.Join(segments, "/"), nil
}

// ValidateRefName strictly rejects NUL bytes, path traversal (".."), whitespace, and leading "-".
func ValidateRefName(raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return "", nil
	}
	if strings.ContainsRune(ref, '\x00') || strings.ContainsAny(ref, " \t\r\n\\") {
		return "", fmt.Errorf("%w: invalid ref %q", ErrInvalidArgument, raw)
	}
	if strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") {
		return "", fmt.Errorf("%w: invalid ref %q", ErrInvalidArgument, raw)
	}
	return ref, nil
}

func validateSlugPart(field, raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !reRepoSlug.MatchString(s) || s == "." || s == ".." {
		return "", fmt.Errorf("%w: invalid %s %q", ErrInvalidArgument, field, raw)
	}
	return s, nil
}

func validateOptionalURL(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (!strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http")) || u.Host == "" {
		return "", fmt.Errorf("%w: %s must be a valid http(s) URL", ErrInvalidArgument, field)
	}
	return trimmed, nil
}

func normalizeRepoVisibility(v RepoVisibility) (RepoVisibility, error) {
	switch RepoVisibility(strings.ToLower(strings.TrimSpace(string(v)))) {
	case "", RepoVisibilityPrivate:
		return RepoVisibilityPrivate, nil
	case RepoVisibilityPublic:
		return RepoVisibilityPublic, nil
	case RepoVisibilityInternal:
		return RepoVisibilityInternal, nil
	default:
		return "", fmt.Errorf("%w: visibility must be public, private, or internal", ErrInvalidArgument)
	}
}

func normalizeOwnerType(t RepoOwnerType) (RepoOwnerType, error) {
	switch RepoOwnerType(strings.ToLower(strings.TrimSpace(string(t)))) {
	case "", RepoOwnerTypeOrg:
		return RepoOwnerTypeOrg, nil
	case RepoOwnerTypeUser:
		return RepoOwnerTypeUser, nil
	default:
		return "", fmt.Errorf("%w: owner_type must be user or org", ErrInvalidArgument)
	}
}

func normalizeCIStatus(s RepoCIStatus) (RepoCIStatus, error) {
	switch RepoCIStatus(strings.ToLower(strings.TrimSpace(string(s)))) {
	case "", RepoCIStatusNone:
		return RepoCIStatusNone, nil
	case RepoCIStatusPassing:
		return RepoCIStatusPassing, nil
	case RepoCIStatusRunning:
		return RepoCIStatusRunning, nil
	case RepoCIStatusFailing:
		return RepoCIStatusFailing, nil
	default:
		return "", fmt.Errorf("%w: invalid ci_status %q", ErrInvalidArgument, s)
	}
}

func cloneRepository(r *Repository) *Repository {
	if r == nil {
		return nil
	}
	cp := *r
	if r.Topics != nil {
		cp.Topics = append([]string(nil), r.Topics...)
	} else {
		cp.Topics = []string{}
	}
	if r.Languages != nil {
		cp.Languages = make(map[string]int64, len(r.Languages))
		for k, v := range r.Languages {
			cp.Languages[k] = v
		}
	} else {
		cp.Languages = map[string]int64{}
	}
	cp.Settings = cloneSettingsMap(r.Settings)
	cp.CustomProperties = cloneStringMap(r.CustomProperties)
	if r.LatestReleasePublishedAt != nil {
		t := *r.LatestReleasePublishedAt
		cp.LatestReleasePublishedAt = &t
	}
	if cp.FullName == "" && cp.OwnerSlug != "" && cp.Name != "" {
		cp.FullName = cp.OwnerSlug + "/" + cp.Name
	}
	return &cp
}

func cloneSettingsMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// UpsertRepository creates or updates a repository catalog record in the caller's tenant.
func (s *Service) UpsertRepository(ctx context.Context, in UpsertRepositoryInput) (*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	ownerType, err := normalizeOwnerType(in.OwnerType)
	if err != nil {
		return nil, err
	}
	ownerSlug, err := ValidateOrgPath(in.OwnerSlug)
	if err != nil {
		return nil, err
	}
	name, err := validateSlugPart("name", in.Name)
	if err != nil {
		return nil, err
	}
	vis, err := normalizeRepoVisibility(in.Visibility)
	if err != nil {
		return nil, err
	}
	ciStatus, err := normalizeCIStatus(in.CIStatus)
	if err != nil {
		return nil, err
	}
	homepage, err := validateOptionalURL("homepage_url", in.HomepageURL)
	if err != nil {
		return nil, err
	}
	defaultBranch := strings.TrimSpace(in.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	now := s.now()
	repoID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	createdAt := now
	if existing, getErr := s.store.GetRepositoryByOwnerName(ctx, tenantID, ownerSlug, name); getErr == nil {
		repoID = existing.ID
		createdAt = existing.CreatedAt
	}

	topics := make([]string, 0, len(in.Topics))
	seenTopics := make(map[string]struct{}, len(in.Topics))
	for _, t := range in.Topics {
		norm := strings.ToLower(strings.TrimSpace(t))
		if norm == "" {
			continue
		}
		if _, dup := seenTopics[norm]; dup {
			continue
		}
		seenTopics[norm] = struct{}{}
		topics = append(topics, norm)
	}

	langs := make(map[string]int64, len(in.Languages))
	for k, v := range in.Languages {
		k = strings.TrimSpace(k)
		if k != "" && v >= 0 {
			langs[k] = v
		}
	}

	repo := &Repository{
		ID:                       repoID,
		TenantID:                 tenantID,
		OwnerType:                ownerType,
		OwnerSlug:                ownerSlug,
		Name:                     name,
		FullName:                 ownerSlug + "/" + name,
		Description:              strings.TrimSpace(in.Description),
		Topics:                   topics,
		LicenseSPDX:              strings.TrimSpace(in.LicenseSPDX),
		HomepageURL:              homepage,
		Visibility:               vis,
		DefaultBranch:            defaultBranch,
		Languages:                langs,
		LatestReleaseTag:         strings.TrimSpace(in.LatestReleaseTag),
		LatestReleasePublishedAt: in.LatestReleasePublishedAt,
		ReleaseCount:             in.ReleaseCount,
		StarCount:                in.StarCount,
		WatchCount:               in.WatchCount,
		OpenPRCount:              in.OpenPRCount,
		CIStatus:                 ciStatus,
		UpdatedAt:                now,
		CreatedAt:                createdAt,
	}

	if err := s.store.UpsertRepository(ctx, repo); err != nil {
		return nil, err
	}
	return s.store.GetRepositoryByOwnerName(ctx, tenantID, ownerSlug, name)
}

// GetRepository returns repository catalog metadata by owner_slug and name.
func (s *Service) GetRepository(ctx context.Context, ownerSlug, name string) (*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	owner, err := ValidateOrgPath(ownerSlug)
	if err != nil {
		return nil, err
	}
	repoName, err := validateSlugPart("name", name)
	if err != nil {
		return nil, err
	}
	return s.store.GetRepositoryByOwnerName(ctx, tenantID, owner, repoName)
}

// GetRepositoryByCoreKeys resolves a catalog repository from its immutable Stravin Core (core_tenant_id, core_repo_id).
func (s *Service) GetRepositoryByCoreKeys(ctx context.Context, coreTenantID, coreRepoID string) (*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	ct := strings.TrimSpace(coreTenantID)
	cr := strings.TrimSpace(coreRepoID)
	if ct == "" || cr == "" {
		return nil, fmt.Errorf("%w: core_tenant_id and core_repo_id are required", ErrInvalidArgument)
	}
	return s.store.GetRepositoryByCoreKeys(ctx, tenantID, ct, cr)
}

// ListRepositories returns repositories matching filter within the caller's tenant.
func (s *Service) ListRepositories(ctx context.Context, filter ListReposFilter) ([]*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	filter.OwnerSlug = strings.ToLower(strings.TrimSpace(filter.OwnerSlug))
	filter.Query = strings.TrimSpace(filter.Query)
	filter.Language = strings.TrimSpace(filter.Language)
	filter.Sort = strings.ToLower(strings.TrimSpace(filter.Sort))
	return s.store.ListRepositories(ctx, tenantID, filter)
}

// ListPublicRepositories returns strictly public repositories ordered by updated_at DESC.
func (s *Service) ListPublicRepositories(ctx context.Context, query string, limit int) ([]*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	return s.store.ListRepositories(ctx, tenantID, ListReposFilter{
		Query:      strings.TrimSpace(query),
		Visibility: RepoVisibilityPublic,
		Sort:       "updated",
		Limit:      limit,
	})
}

// ListRecentPullRequests returns recent pull requests enriched with repository coordinates.
func (s *Service) ListRecentPullRequests(ctx context.Context, filter ListRecentPRsFilter) ([]*RecentPullRequest, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if filter.Limit <= 0 {
		filter.Limit = 20
	}
	if filter.Limit > 500 {
		filter.Limit = 500
	}
	prs, err := s.store.ListRecentPullRequests(ctx, tenantID, filter)
	if err != nil {
		return nil, err
	}
	s.enrichRecentPullRequests(ctx, tenantID, prs)
	return prs, nil
}

// ListRefs queries Core GitData.ListRefs for a repository.
func (s *Service) ListRefs(ctx context.Context, ownerSlug, name, prefix string, limit uint32, cursor string) (*ListRefsResponse, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, err
	}
	coreTenant, coreRepo, _, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}
	coreCtx := tenant.WithTenant(ctx, coreTenant)
	return s.gitData.ListRefs(coreCtx, &ListRefsRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Prefix:   strings.TrimSpace(prefix),
		Limit:    limit,
		Cursor:   strings.TrimSpace(cursor),
	})
}

// GetCommitLog queries Core GitData.GetCommitLog for a repository.
func (s *Service) GetCommitLog(ctx context.Context, ownerSlug, name, ref, repoPath string, limit uint32, includePathLastCommits bool) (*GetCommitLogResponse, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, err
	}
	coreTenant, coreRepo, _, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return nil, err
	}
	cleanPath, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, err
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}
	coreCtx := tenant.WithTenant(ctx, coreTenant)
	return s.gitData.GetCommitLog(coreCtx, &GetCommitLogRequest{
		TenantID:               coreTenant,
		RepoID:                 coreRepo,
		Ref:                    cleanRef,
		Path:                   cleanPath,
		Limit:                  limit,
		IncludePathLastCommits: includePathLastCommits,
	})
}

// GetRepoCommits returns verified commit history for a repository ref and optional path.
func (s *Service) GetRepoCommits(ctx context.Context, ownerSlug, name, ref, repoPath string, limit uint32) (*RepoCommitsResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return nil, err
	}
	cleanPath, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, err
	}
	coreTenant, coreRepo, defaultBranch, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}
	if cleanRef == "" {
		cleanRef = defaultBranch
	}
	if limit == 0 {
		limit = DefaultCommitLogLimit
	}
	if limit > MaxCommitLogLimit {
		limit = MaxCommitLogLimit
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}

	logResp, err := s.GetCommitLog(ctx, ownerSlug, name, cleanRef, cleanPath, limit, false)
	if err != nil {
		return nil, err
	}

	commits := make([]VerifiedCommit, 0)
	var total uint64
	if logResp != nil {
		total = logResp.TotalCommits
		repoFullName := coreTenant + "/" + coreRepo
		commits = make([]VerifiedCommit, 0, len(logResp.Commits))
		for i := range logResp.Commits {
			c := logResp.Commits[i]
			vc := s.verifyCommitEntry(ctx, tenantID, repoFullName, &c)
			if vc != nil {
				commits = append(commits, *vc)
			}
		}
	}
	hasMore := total > uint64(len(commits))
	return &RepoCommitsResponse{
		Ref:          cleanRef,
		Path:         cleanPath,
		TotalCommits: total,
		Commits:      commits,
		HasMore:      hasMore,
	}, nil
}

// GetRepoOverview aggregates catalog metadata, refs, latest verified commit, root tree, languages, and README hint.
func (s *Service) GetRepoOverview(ctx context.Context, ownerSlug, name, ref string) (*RepoOverviewResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return nil, err
	}
	repo, err := s.GetRepository(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}

	out := &RepoOverviewResponse{
		Repository:    repo,
		Ref:           cleanRef,
		DefaultBranch: repo.DefaultBranch,
		Refs:          []RefEntry{},
		Entries:       []TreeEntryWithCommit{},
		Languages:     repo.LanguagePercentages(),
	}
	if out.Ref == "" {
		out.Ref = repo.DefaultBranch
	}

	if s.gitData == nil {
		return out, nil
	}

	coreTenant, coreRepo := repo.CoreKeys()
	coreCtx := tenant.WithTenant(ctx, coreTenant)
	refsResp, err := s.gitData.ListRefs(coreCtx, &ListRefsRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
	})
	if err != nil {
		return nil, err
	}
	if refsResp != nil {
		if refsResp.DefaultBranch != "" {
			out.DefaultBranch = refsResp.DefaultBranch
		}
		out.HeadOID = refsResp.HeadOID
		out.BranchCount = refsResp.BranchCount
		out.TagCount = refsResp.TagCount
		if refsResp.Refs != nil {
			out.Refs = refsResp.Refs
		}
		if cleanRef == "" && out.DefaultBranch != "" {
			out.Ref = out.DefaultBranch
		}
	}

	commitLog, err := s.gitData.GetCommitLog(coreCtx, &GetCommitLogRequest{
		TenantID:               coreTenant,
		RepoID:                 coreRepo,
		Ref:                    out.Ref,
		Limit:                  1,
		IncludePathLastCommits: true,
	})
	if err != nil {
		return nil, err
	}

	var commitOID string
	var pathCommits map[string]CommitSummary
	if commitLog != nil {
		out.TotalCommits = commitLog.TotalCommits
		pathCommits = commitLog.TreePathCommits
		if len(commitLog.Commits) > 0 {
			latest := commitLog.Commits[0]
			commitOID = latest.OID
			out.HeadOID = latest.OID
			out.LatestCommit = s.verifyCommitEntry(ctx, tenantID, repo.FullName, &latest)
		}
	}

	if commitOID == "" {
		commitOID = out.HeadOID
	}

	treeResp, err := s.gitData.ListTree(coreCtx, &ListTreeRequest{
		TenantID:  coreTenant,
		RepoID:    coreRepo,
		CommitOID: commitOID,
	})
	if err != nil {
		return nil, err
	}
	if treeResp != nil {
		out.Entries = s.compactAndJoinTreeEntries(coreCtx, coreTenant, coreRepo, commitOID, "", treeResp.Entries, pathCommits)
		if readmeEntry := findReadmeEntry(treeResp.Entries); readmeEntry != nil {
			out.Readme = ReadmeHint{
				Present:   true,
				Path:      readmeEntry.Path,
				OID:       readmeEntry.OID,
				SizeBytes: readmeEntry.SizeBytes,
			}
		}
	}
	return out, nil
}

// GetRepoTree returns a directory listing joined with per-path last commits and latest commit for path.
func (s *Service) GetRepoTree(ctx context.Context, ownerSlug, name, ref, repoPath string) (*RepoTreeResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return nil, err
	}
	cleanPath, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, err
	}
	coreTenant, coreRepo, defaultBranch, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}
	if cleanRef == "" {
		cleanRef = defaultBranch
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	commitLog, err := s.gitData.GetCommitLog(coreCtx, &GetCommitLogRequest{
		TenantID:               coreTenant,
		RepoID:                 coreRepo,
		Ref:                    cleanRef,
		Path:                   cleanPath,
		Limit:                  1,
		IncludePathLastCommits: true,
	})
	if err != nil {
		return nil, err
	}

	var commitOID string
	var latestVerified *VerifiedCommit
	var pathCommits map[string]CommitSummary
	if commitLog != nil {
		pathCommits = commitLog.TreePathCommits
		if len(commitLog.Commits) > 0 {
			latest := commitLog.Commits[0]
			commitOID = latest.OID
			latestVerified = s.verifyCommitEntry(ctx, tenantID, coreTenant+"/"+coreRepo, &latest)
		}
	}
	if commitOID == "" {
		commitOID = cleanRef
	}

	treeResp, err := s.gitData.ListTree(coreCtx, &ListTreeRequest{
		TenantID:  coreTenant,
		RepoID:    coreRepo,
		CommitOID: commitOID,
		Path:      cleanPath,
	})
	if err != nil {
		return nil, err
	}
	entries := []TreeEntryWithCommit{}
	treeOID := ""
	if treeResp != nil {
		treeOID = treeResp.TreeOID
		entries = s.compactAndJoinTreeEntries(coreCtx, coreTenant, coreRepo, commitOID, cleanPath, treeResp.Entries, pathCommits)
	}
	return &RepoTreeResponse{
		Ref:          cleanRef,
		Path:         cleanPath,
		TreeOID:      treeOID,
		LatestCommit: latestVerified,
		Entries:      entries,
	}, nil
}

// GetRepoBlob resolves a file path at ref via ListTree and fetches its bytes via GetBlob.
func (s *Service) GetRepoBlob(ctx context.Context, ownerSlug, name, ref, repoPath string, maxBytes uint64) (*RepoBlobResponse, []byte, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return nil, nil, err
	}
	cleanPath, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, nil, err
	}
	if cleanPath == "" {
		return nil, nil, fmt.Errorf("%w: blob path is required", ErrInvalidArgument)
	}
	coreTenant, coreRepo, defaultBranch, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, nil, err
	}
	if cleanRef == "" {
		cleanRef = defaultBranch
	}
	if s.gitData == nil {
		return nil, nil, fmt.Errorf("core gitdata client is not configured")
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	commitOID := s.resolveRefCommitOID(coreCtx, coreTenant, coreRepo, cleanRef)
	parentDir := path.Dir(cleanPath)
	if parentDir == "." {
		parentDir = ""
	}
	baseName := path.Base(cleanPath)

	treeResp, err := s.gitData.ListTree(coreCtx, &ListTreeRequest{
		TenantID:  coreTenant,
		RepoID:    coreRepo,
		CommitOID: commitOID,
		Path:      parentDir,
	})
	if err != nil {
		return nil, nil, err
	}

	var matched *TreeEntry
	if treeResp != nil {
		for i := range treeResp.Entries {
			e := &treeResp.Entries[i]
			if e.Type == "blob" && (e.Path == cleanPath || e.Name == baseName) {
				matched = e
				break
			}
		}
	}
	if matched == nil {
		return nil, nil, ErrNotFound
	}

	if maxBytes == 0 {
		maxBytes = DefaultBlobPreviewMaxBytes
	}
	raw, err := s.gitData.GetBlob(coreCtx, &GetBlobRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		BlobOID:  matched.OID,
		MaxBytes: maxBytes,
	})
	if err != nil {
		return nil, nil, err
	}

	isSVG := isSVGContent(cleanPath, raw)
	isBinary := !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0
	ct := http.DetectContentType(raw)
	if isSVG {
		ct = "image/svg+xml"
	}

	sizeBytes := matched.SizeBytes
	if sizeBytes == 0 {
		sizeBytes = uint64(len(raw))
	}
	truncated := sizeBytes > uint64(len(raw))

	meta := &RepoBlobResponse{
		Ref:         cleanRef,
		Path:        cleanPath,
		Name:        matched.Name,
		OID:         matched.OID,
		SizeBytes:   sizeBytes,
		IsBinary:    isBinary,
		IsSVG:       isSVG,
		Truncated:   truncated,
		ContentType: ct,
	}
	if !isBinary {
		meta.Content = string(raw)
	}
	return meta, raw, nil
}

// GetRepoDirectoryArchive walks the tree at (ref, repoPath) and packs all files under it
// into a safe zip archive with path-traversal protection and bounded file/size limits.
func (s *Service) GetRepoDirectoryArchive(ctx context.Context, ownerSlug, name, ref, repoPath string) (string, []byte, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return "", nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return "", nil, err
	}
	cleanPath, err := ValidateRepoPath(repoPath)
	if err != nil {
		return "", nil, err
	}
	coreTenant, coreRepo, defaultBranch, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return "", nil, err
	}
	if cleanRef == "" {
		cleanRef = defaultBranch
	}
	if s.gitData == nil {
		return "", nil, fmt.Errorf("core gitdata client is not configured")
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	commitOID := s.resolveRefCommitOID(coreCtx, coreTenant, coreRepo, cleanRef)

	rootTree, err := s.gitData.ListTree(coreCtx, &ListTreeRequest{
		TenantID:  coreTenant,
		RepoID:    coreRepo,
		CommitOID: commitOID,
		Path:      cleanPath,
	})
	if err != nil {
		return "", nil, err
	}
	if cleanPath != "" && (rootTree == nil || (rootTree.TreeOID == "" && len(rootTree.Entries) == 0)) {
		return "", nil, ErrNotFound
	}

	dirBase := name
	if cleanPath != "" {
		dirBase = path.Base(cleanPath)
	}
	dirBase = sanitizeArchiveFilename(dirBase)
	if dirBase == "" {
		dirBase = "archive"
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	type walkItem struct {
		treePath string
		depth    int
		entries  []TreeEntry
	}
	var rootEntries []TreeEntry
	if rootTree != nil {
		rootEntries = rootTree.Entries
	}
	stack := []walkItem{{treePath: cleanPath, depth: 0, entries: rootEntries}}

	fileCount := 0
	var totalBytes uint64

	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		for _, entry := range cur.entries {
			entryPath := entry.Path
			if entryPath == "" {
				if cur.treePath == "" {
					entryPath = entry.Name
				} else {
					entryPath = cur.treePath + "/" + entry.Name
				}
			}
			validEntryPath, pathErr := ValidateRepoPath(entryPath)
			if pathErr != nil || validEntryPath == "" {
				continue
			}

			if entry.Type == "tree" {
				if cur.depth+1 > MaxArchiveDepth {
					continue
				}
				subTree, subErr := s.gitData.ListTree(coreCtx, &ListTreeRequest{
					TenantID:  coreTenant,
					RepoID:    coreRepo,
					CommitOID: commitOID,
					Path:      validEntryPath,
				})
				if subErr != nil {
					_ = zw.Close()
					return "", nil, subErr
				}
				if subTree != nil && len(subTree.Entries) > 0 {
					stack = append(stack, walkItem{
						treePath: validEntryPath,
						depth:    cur.depth + 1,
						entries:  subTree.Entries,
					})
				}
				continue
			}

			if entry.Type != "blob" {
				continue
			}
			if fileCount >= MaxArchiveFiles {
				_ = zw.Close()
				return "", nil, fmt.Errorf("%w: directory exceeds maximum archive file count (%d)", ErrInvalidArgument, MaxArchiveFiles)
			}

			relPath := validEntryPath
			if cleanPath != "" {
				prefix := cleanPath + "/"
				if !strings.HasPrefix(validEntryPath, prefix) {
					continue
				}
				relPath = strings.TrimPrefix(validEntryPath, prefix)
			}
			cleanRel, relErr := ValidateRepoPath(relPath)
			if relErr != nil || cleanRel == "" {
				continue
			}

			raw, blobErr := s.gitData.GetBlob(coreCtx, &GetBlobRequest{
				TenantID: coreTenant,
				RepoID:   coreRepo,
				BlobOID:  entry.OID,
				MaxBytes: MaxArchiveSingleBlobBytes,
			})
			if blobErr != nil {
				_ = zw.Close()
				return "", nil, blobErr
			}

			totalBytes += uint64(len(raw))
			if totalBytes > MaxArchiveTotalBytes {
				_ = zw.Close()
				return "", nil, fmt.Errorf("%w: directory exceeds maximum archive size (%d bytes)", ErrInvalidArgument, MaxArchiveTotalBytes)
			}

			fw, createErr := zw.Create(dirBase + "/" + cleanRel)
			if createErr != nil {
				_ = zw.Close()
				return "", nil, createErr
			}
			if _, writeErr := fw.Write(raw); writeErr != nil {
				_ = zw.Close()
				return "", nil, writeErr
			}
			fileCount++
		}
	}

	if err := zw.Close(); err != nil {
		return "", nil, err
	}
	return dirBase + ".zip", buf.Bytes(), nil
}

func sanitizeArchiveFilename(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '"' || r == ';' {
			return -1
		}
		return r
	}, cleaned)
	cleaned = strings.Trim(cleaned, ".")
	return cleaned
}

// GetRepoReadme locates README.md/README.MD/readme.md at ref, fetches it via GitData.GetBlob,
// and returns strictly XSS-sanitized HTML alongside raw Markdown metadata.
func (s *Service) GetRepoReadme(ctx context.Context, ownerSlug, name, ref string) (*RepoReadmeResponse, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return nil, err
	}
	coreTenant, coreRepo, defaultBranch, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}
	if cleanRef == "" {
		cleanRef = defaultBranch
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	commitOID := s.resolveRefCommitOID(coreCtx, coreTenant, coreRepo, cleanRef)
	treeResp, err := s.gitData.ListTree(coreCtx, &ListTreeRequest{
		TenantID:  coreTenant,
		RepoID:    coreRepo,
		CommitOID: commitOID,
	})
	if err != nil {
		return nil, err
	}
	var readmeEntry *TreeEntry
	if treeResp != nil {
		readmeEntry = findReadmeEntry(treeResp.Entries)
	}
	if readmeEntry == nil {
		return nil, ErrNotFound
	}

	raw, err := s.gitData.GetBlob(coreCtx, &GetBlobRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		BlobOID:  readmeEntry.OID,
		MaxBytes: DefaultReadmeMaxBytes,
	})
	if err != nil {
		return nil, err
	}

	rawMD := string(raw)
	return &RepoReadmeResponse{
		Ref:           cleanRef,
		Path:          readmeEntry.Path,
		OID:           readmeEntry.OID,
		SizeBytes:     uint64(len(raw)),
		RawMarkdown:   rawMD,
		SanitizedHTML: RenderSanitizedMarkdown(rawMD),
	}, nil
}

func (s *Service) resolveCoreRepoKeyAndBranch(ctx context.Context, ownerSlug, name string) (coreTenant, coreRepo, defaultBranch string, err error) {
	owner, err := ValidateOrgPath(ownerSlug)
	if err != nil {
		return "", "", "", err
	}
	repoName, err := validateSlugPart("name", name)
	if err != nil {
		return "", "", "", err
	}
	defaultBranch = "main"
	coreTenant, coreRepo = owner, repoName
	if tenantID, tErr := tenant.FromContext(ctx); tErr == nil {
		if repo, rErr := s.store.GetRepositoryByOwnerName(ctx, tenantID, owner, repoName); rErr == nil && repo != nil {
			if repo.DefaultBranch != "" {
				defaultBranch = repo.DefaultBranch
			}
			coreTenant, coreRepo = repo.CoreKeys()
		}
	}
	return coreTenant, coreRepo, defaultBranch, nil
}

func (s *Service) resolveRefCommitOID(ctx context.Context, coreTenant, coreRepo, ref string) string {
	logResp, err := s.gitData.GetCommitLog(ctx, &GetCommitLogRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Ref:      ref,
		Limit:    1,
	})
	if err == nil && logResp != nil && len(logResp.Commits) > 0 && logResp.Commits[0].OID != "" {
		return logResp.Commits[0].OID
	}
	return ref
}

func (s *Service) verifyCommitEntry(ctx context.Context, tenantID, repoID string, c *CommitEntry) *VerifiedCommit {
	if c == nil {
		return nil
	}
	out := &VerifiedCommit{
		OID:                c.OID,
		ShortOID:           c.ShortOID,
		TreeOID:            c.TreeOID,
		ParentOIDs:         c.ParentOIDs,
		AuthorName:         c.AuthorName,
		AuthorEmail:        c.AuthorEmail,
		AuthorTime:         c.AuthorTime,
		CommitterName:      c.CommitterName,
		CommitterEmail:     c.CommitterEmail,
		CommitterTime:      c.CommitterTime,
		Subject:            c.Subject,
		Body:               c.Body,
		Verified:           false,
		VerificationStatus: SignatureStatusUnverified,
		VerificationReason: verificationReasonForStatus(SignatureStatusUnverified),
	}
	if out.ShortOID == "" && len(out.OID) >= 7 {
		out.ShortOID = out.OID[:7]
	}
	if strings.TrimSpace(c.RawSignature) == "" {
		return out
	}
	if s.verifier == nil {
		out.VerificationStatus = SignatureStatusUnknownKey
		out.VerificationReason = verificationReasonForStatus(SignatureStatusUnknownKey)
		return out
	}
	res, err := s.verifier.Verify(ctx, CommitVerificationInput{
		TenantID:       tenantID,
		RepoID:         repoID,
		CommitOID:      c.OID,
		SignedPayload:  c.SignedPayload,
		Signature:      c.RawSignature,
		AuthorEmail:    c.AuthorEmail,
		CommitterEmail: c.CommitterEmail,
	})
	if err != nil {
		out.VerificationStatus = SignatureStatusUnverified
		out.VerificationReason = "verification_error"
		return out
	}
	out.VerificationStatus = res.Status
	out.Verified = res.Status == SignatureStatusVerified
	out.VerificationReason = verificationReasonForStatus(res.Status)
	out.SignerPrincipalID = res.SignerPrincipalID
	out.KeyFingerprint = res.KeyFingerprint
	out.KeyType = res.KeyType
	return out
}

func verificationReasonForStatus(st SignatureStatus) string {
	switch st {
	case SignatureStatusVerified:
		return "valid"
	case SignatureStatusUnverified:
		return "unsigned"
	case SignatureStatusInvalidSignature:
		return "invalid_signature"
	case SignatureStatusUnknownKey:
		return "unknown_key"
	case SignatureStatusKeyExpired:
		return "key_expired"
	case SignatureStatusEmailMismatch:
		return "email_mismatch"
	default:
		return "unverified"
	}
}

func isTreeEntryDir(e TreeEntry) bool {
	switch strings.ToLower(strings.TrimSpace(e.Type)) {
	case "tree", "dir":
		return true
	default:
		return false
	}
}

func (s *Service) compactSingleChildDir(coreCtx context.Context, coreTenant, coreRepo, commitOID, parentPath string, entry TreeEntry) TreeEntry {
	if !isTreeEntryDir(entry) || s.gitData == nil {
		return entry
	}
	curPath := joinTreeEntryPath(parentPath, entry.Path, entry.Name)
	curName := strings.Trim(strings.TrimSpace(entry.Name), "/")
	if curName == "" && curPath != "" {
		curName = path.Base(curPath)
	}
	if curPath == "" || curName == "" {
		return entry
	}
	cur := entry
	cur.Name = curName
	cur.Path = curPath

	for depth := 0; depth < MaxDirCompactionDepth; depth++ {
		childResp, err := s.gitData.ListTree(coreCtx, &ListTreeRequest{
			TenantID:  coreTenant,
			RepoID:    coreRepo,
			CommitOID: commitOID,
			Path:      cur.Path,
		})
		if err != nil || childResp == nil || len(childResp.Entries) != 1 {
			break
		}
		only := childResp.Entries[0]
		if !isTreeEntryDir(only) {
			break
		}
		nextPath := joinTreeEntryPath(cur.Path, only.Path, only.Name)
		nextName := strings.Trim(strings.TrimSpace(only.Name), "/")
		if nextName == "" && nextPath != "" {
			nextName = path.Base(nextPath)
		}
		if nextPath == "" || nextName == "" || nextPath == cur.Path {
			break
		}
		cur.Name = cur.Name + "/" + nextName
		cur.Path = nextPath
		cur.OID = only.OID
		if only.Mode != "" {
			cur.Mode = only.Mode
		}
		if only.Type != "" {
			cur.Type = only.Type
		}
	}
	return cur
}

func (s *Service) compactAndJoinTreeEntries(coreCtx context.Context, coreTenant, coreRepo, commitOID, parentPath string, entries []TreeEntry, pathCommits map[string]CommitSummary) []TreeEntryWithCommit {
	out := make([]TreeEntryWithCommit, 0, len(entries))
	for _, orig := range entries {
		compacted := s.compactSingleChildDir(coreCtx, coreTenant, coreRepo, commitOID, parentPath, orig)
		item := TreeEntryWithCommit{
			Name:      compacted.Name,
			Path:      compacted.Path,
			Mode:      compacted.Mode,
			Type:      compacted.Type,
			OID:       compacted.OID,
			SizeBytes: compacted.SizeBytes,
		}
		if pathCommits != nil {
			if summary, ok := pathCommits[compacted.Path]; ok {
				cp := summary
				item.LastCommit = &cp
			} else if summary, ok := pathCommits[orig.Path]; ok {
				cp := summary
				item.LastCommit = &cp
			} else if summary, ok := pathCommits[orig.Name]; ok {
				cp := summary
				item.LastCommit = &cp
			}
		}
		out = append(out, item)
	}
	// Directories ("tree") first, then files ("blob"), sorted alphabetically by name.
	sort.Slice(out, func(i, j int) bool {
		iDir := out[i].Type == "tree" || out[i].Type == "dir"
		jDir := out[j].Type == "tree" || out[j].Type == "dir"
		if iDir != jDir {
			return iDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func findReadmeEntry(entries []TreeEntry) *TreeEntry {
	for _, candidate := range []string{"README.md", "README.MD", "readme.md"} {
		for i := range entries {
			if entries[i].Type == "blob" && entries[i].Name == candidate {
				return &entries[i]
			}
		}
	}
	for i := range entries {
		if entries[i].Type == "blob" && strings.EqualFold(entries[i].Name, "readme.md") {
			return &entries[i]
		}
	}
	return nil
}

func isSVGContent(filePath string, data []byte) bool {
	if strings.HasSuffix(strings.ToLower(filePath), ".svg") {
		return true
	}
	sample := data
	if len(sample) > 512 {
		sample = sample[:512]
	}
	return bytes.Contains(bytes.ToLower(bytes.TrimSpace(sample)), []byte("<svg"))
}

// SeedDevRepositories idempotently seeds the canonical stravin-dev repositories when STRAVIN_DEV_SEED=true.
func (s *Service) SeedDevRepositories(ctx context.Context) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	relTime := now.Add(-48 * time.Hour)

	seeds := []UpsertRepositoryInput{
		{
			OwnerType:                RepoOwnerTypeOrg,
			OwnerSlug:                "stravin-dev",
			Name:                     "core",
			Description:              "High-throughput distributed Git storage engine with S3 packfiles, Valkey leases, and GitData gRPC.",
			Topics:                   []string{"git", "go", "distributed-systems", "grpc", "storage"},
			LicenseSPDX:              "Apache-2.0",
			HomepageURL:              "https://stravin.dev/docs/core",
			Visibility:               RepoVisibilityPublic,
			DefaultBranch:            "main",
			Languages:                map[string]int64{"Go": 188400, "Shell": 12400, "Makefile": 4800, "Dockerfile": 2900},
			LatestReleaseTag:         "v1.0.0",
			LatestReleasePublishedAt: &relTime,
			ReleaseCount:             4,
			StarCount:                342,
			WatchCount:               28,
			OpenPRCount:              3,
			CIStatus:                 RepoCIStatusPassing,
		},
		{
			OwnerType:                RepoOwnerTypeOrg,
			OwnerSlug:                "stravin-dev",
			Name:                     "platform",
			Description:              "Stravin Platform services: Auth, Review, Run, Gate, Webhooks, Notify, Index, and React 19 BFF.",
			Topics:                   []string{"go", "react", "typescript", "temporal", "postgresql"},
			LicenseSPDX:              "Apache-2.0",
			HomepageURL:              "https://stravin.dev/docs/platform",
			Visibility:               RepoVisibilityPublic,
			DefaultBranch:            "main",
			Languages:                map[string]int64{"Go": 242000, "TypeScript": 96400, "SQL": 18200, "CSS": 9600},
			LatestReleaseTag:         "v0.5.0",
			LatestReleasePublishedAt: &relTime,
			ReleaseCount:             5,
			StarCount:                218,
			WatchCount:               19,
			OpenPRCount:              2,
			CIStatus:                 RepoCIStatusPassing,
		},
		{
			OwnerType:                RepoOwnerTypeOrg,
			OwnerSlug:                "stravin-dev",
			Name:                     "architecture",
			Description:              "Architecture Decision Records (ADRs), product interface contracts, and UI specifications.",
			Topics:                   []string{"architecture", "adr", "documentation", "design-system"},
			LicenseSPDX:              "Apache-2.0",
			HomepageURL:              "https://architecture.stravin.dev",
			Visibility:               RepoVisibilityPublic,
			DefaultBranch:            "main",
			Languages:                map[string]int64{"Markdown": 146000, "YAML": 4200},
			LatestReleaseTag:         "v1.2.0",
			LatestReleasePublishedAt: &relTime,
			ReleaseCount:             2,
			StarCount:                94,
			WatchCount:               14,
			OpenPRCount:              0,
			CIStatus:                 RepoCIStatusPassing,
		},
		{
			OwnerType:                RepoOwnerTypeOrg,
			OwnerSlug:                "stravin-dev",
			Name:                     "actions",
			Description:              "Reusable CI/CD workflow actions and runner templates for Stravin Run.",
			Topics:                   []string{"ci-cd", "actions", "workflows", "automation"},
			LicenseSPDX:              "Apache-2.0",
			HomepageURL:              "https://stravin.dev/docs/run",
			Visibility:               RepoVisibilityPublic,
			DefaultBranch:            "main",
			Languages:                map[string]int64{"Go": 44200, "YAML": 18600, "Shell": 6200},
			LatestReleaseTag:         "v0.3.1",
			LatestReleasePublishedAt: &relTime,
			ReleaseCount:             3,
			StarCount:                67,
			WatchCount:               9,
			OpenPRCount:              1,
			CIStatus:                 RepoCIStatusRunning,
		},
		{
			OwnerType:     RepoOwnerTypeOrg,
			OwnerSlug:     "stravin-dev",
			Name:          "assets",
			Description:   "Brand identity, StravinMark vector artwork, and design tokens.",
			Topics:        []string{"brand", "design-tokens", "svg"},
			LicenseSPDX:   "CC-BY-4.0",
			HomepageURL:   "https://stravin.dev",
			Visibility:    RepoVisibilityPublic,
			DefaultBranch: "main",
			Languages:     map[string]int64{"SVG": 32000, "CSS": 8400},
			StarCount:     41,
			WatchCount:    6,
			OpenPRCount:   0,
			CIStatus:      RepoCIStatusNone,
		},
		{
			OwnerType:     RepoOwnerTypeOrg,
			OwnerSlug:     "stravin-dev",
			Name:          "website",
			Description:   "Public marketing site and interactive documentation portal for stravin.dev.",
			Topics:        []string{"website", "typescript", "astro", "tailwind"},
			LicenseSPDX:   "MIT",
			HomepageURL:   "https://stravin.dev",
			Visibility:    RepoVisibilityPublic,
			DefaultBranch: "main",
			Languages:     map[string]int64{"TypeScript": 64000, "CSS": 14800, "HTML": 6400},
			StarCount:     53,
			WatchCount:    8,
			OpenPRCount:   1,
			CIStatus:      RepoCIStatusPassing,
		},
	}

	for _, seed := range seeds {
		if _, err := s.store.GetRepositoryByOwnerName(ctx, tenantID, seed.OwnerSlug, seed.Name); err == nil {
			continue
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if _, err := s.UpsertRepository(ctx, seed); err != nil {
			return err
		}
	}
	return nil
}
