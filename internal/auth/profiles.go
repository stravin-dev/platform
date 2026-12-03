package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

const (
	maxBioRunes            = 500
	maxOrgDescriptionRunes = 10000
	maxShortFieldRunes     = 120
	maxPinnedRepos         = 6
	contributionWindowDays = 364 // 365 days inclusive (52 weeks + 1 day)
)

var reSlug = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

// UserOrgSummary summarizes a user's visible membership in an organization.
type UserOrgSummary struct {
	OrgID          string               `json:"org_id"`
	Slug           string               `json:"slug"`
	FullPath       string               `json:"full_path"`
	DisplayName    string               `json:"display_name"`
	AvatarURL      string               `json:"avatar_url,omitempty"`
	VerifiedDomain string               `json:"verified_domain,omitempty"`
	DomainVerified bool                 `json:"domain_verified"`
	Role           Role                 `json:"role,omitempty"`
	Visibility     MembershipVisibility `json:"visibility"`
}

// UserProfileView is the API response for GET/PATCH /v1/users/{username}.
type UserProfileView struct {
	PrincipalID         string           `json:"principal_id"`
	TenantID            string           `json:"tenant_id"`
	Username            string           `json:"username"`
	DisplayName         string           `json:"display_name"`
	Bio                 string           `json:"bio"`
	Company             string           `json:"company"`
	Location            string           `json:"location"`
	WebsiteURL          string           `json:"website_url"`
	AvatarURL           string           `json:"avatar_url"`
	PinnedRepoIDs       []string         `json:"pinned_repo_ids"`
	Settings            map[string]any   `json:"settings,omitempty"`
	FollowerCount       int64            `json:"follower_count"`
	FollowingCount      int64            `json:"following_count"`
	IsFollowing         bool             `json:"is_following"`
	SSHSigningVerified  bool             `json:"ssh_signing_verified"`
	GPGSigningVerified  bool             `json:"gpg_signing_verified"`
	CommitSigningActive bool             `json:"commit_signing_verified"`
	Organizations       []UserOrgSummary `json:"organizations"`
	UpdatedAt           time.Time        `json:"updated_at"`
}

// UpdateUserProfileRequest carries partial-update fields for PATCH /v1/users/{username}.
type UpdateUserProfileRequest struct {
	DisplayName   *string        `json:"display_name,omitempty"`
	Bio           *string        `json:"bio,omitempty"`
	Company       *string        `json:"company,omitempty"`
	Location      *string        `json:"location,omitempty"`
	WebsiteURL    *string        `json:"website_url,omitempty"`
	AvatarURL     *string        `json:"avatar_url,omitempty"`
	PinnedRepoIDs *[]string      `json:"pinned_repo_ids,omitempty"`
	Settings      map[string]any `json:"settings,omitempty"`
}

// FollowResult is returned by follow/unfollow operations.
type FollowResult struct {
	Following     bool  `json:"following"`
	FollowerCount int64 `json:"follower_count"`
}

// ContributionDayView represents aggregated daily contribution counts for the 52-week heatmap.
type ContributionDayView struct {
	Day         string `json:"day"`
	CommitCount int    `json:"commit_count"`
	PRCount     int    `json:"pr_count"`
	ReviewCount int    `json:"review_count"`
	MergeCount  int    `json:"merge_count"`
	TotalCount  int    `json:"total_count"`
}

// UserContributionsView is returned by GET /v1/users/{username}/contributions.
type UserContributionsView struct {
	Username           string                `json:"username"`
	From               string                `json:"from"`
	To                 string                `json:"to"`
	TotalContributions int64                 `json:"total_contributions"`
	Days               []ContributionDayView `json:"days"`
}

// RecordContributionRequest records daily activity counts for a principal and repository.
type RecordContributionRequest struct {
	PrincipalID string                 `json:"principal_id"`
	Day         time.Time              `json:"day"`
	RepoID      string                 `json:"repo_id"`
	Visibility  ContributionVisibility `json:"visibility"`
	CommitCount int                    `json:"commit_count"`
	PRCount     int                    `json:"pr_count"`
	ReviewCount int                    `json:"review_count"`
	MergeCount  int                    `json:"merge_count"`
}

// OrganizationView is returned by GET/PATCH /v1/orgs/{org}.
type OrganizationView struct {
	ID             string         `json:"id"`
	TenantID       string         `json:"tenant_id"`
	ParentID       string         `json:"parent_id,omitempty"`
	Depth          int            `json:"depth"`
	FullPath       string         `json:"full_path"`
	AncestorIDs    []string       `json:"ancestor_ids"`
	Slug           string         `json:"slug"`
	DisplayName    string         `json:"display_name"`
	Description    string         `json:"description"`
	VerifiedDomain string         `json:"verified_domain"`
	DomainVerified bool           `json:"domain_verified"`
	Location       string         `json:"location"`
	WebsiteURL     string         `json:"website_url"`
	AvatarURL      string         `json:"avatar_url"`
	PinnedRepoIDs  []string       `json:"pinned_repo_ids"`
	Settings       map[string]any `json:"settings,omitempty"`
	IsPersonal     bool           `json:"is_personal"`
	ViewerRole     Role           `json:"viewer_role,omitempty"`
	MemberCount    int64          `json:"member_count"`
	TeamCount      int64          `json:"team_count"`
	RepoCount      int            `json:"repo_count"`
	LastCommitAt   *time.Time     `json:"last_commit_at,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// CreateOrganizationRequest creates a new tenant-scoped organization or bounded sub-organization.
type CreateOrganizationRequest struct {
	Slug           string   `json:"slug"`
	ParentID       string   `json:"parent_id,omitempty"`
	ParentPath     string   `json:"parent_path,omitempty"`
	DisplayName    string   `json:"display_name"`
	Description    string   `json:"description,omitempty"`
	VerifiedDomain string   `json:"verified_domain,omitempty"`
	DomainVerified bool     `json:"domain_verified,omitempty"`
	Location       string   `json:"location,omitempty"`
	WebsiteURL     string   `json:"website_url,omitempty"`
	AvatarURL      string   `json:"avatar_url,omitempty"`
	PinnedRepoIDs  []string `json:"pinned_repo_ids,omitempty"`
}

// MoveOrganizationRequest moves and/or renames a non-personal organization within the bounded tree.
type MoveOrganizationRequest struct {
	ParentID   *string `json:"parent_id,omitempty"`
	ParentPath *string `json:"parent_path,omitempty"`
	Slug       *string `json:"slug,omitempty"`
}

// OrgResolveResult is returned by GET /v1/orgs/resolve?path=...
type OrgResolveResult struct {
	Organization  OrganizationView `json:"organization"`
	Redirect      bool             `json:"redirect"`
	CanonicalPath string           `json:"canonical_path"`
	RequestedPath string           `json:"requested_path"`
}

// CreateTeamRoleBindingRequest binds a cross-cutting team to a repository or organization with a role.
type CreateTeamRoleBindingRequest struct {
	TargetType TeamTargetType `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Role       Role           `json:"role"`
}

// UpdateOrganizationRequest carries partial-update fields for PATCH /v1/orgs/{org}.
type UpdateOrganizationRequest struct {
	DisplayName    *string        `json:"display_name,omitempty"`
	Description    *string        `json:"description,omitempty"`
	VerifiedDomain *string        `json:"verified_domain,omitempty"`
	DomainVerified *bool          `json:"domain_verified,omitempty"`
	Location       *string        `json:"location,omitempty"`
	WebsiteURL     *string        `json:"website_url,omitempty"`
	AvatarURL      *string        `json:"avatar_url,omitempty"`
	PinnedRepoIDs  *[]string      `json:"pinned_repo_ids,omitempty"`
	Settings       map[string]any `json:"settings,omitempty"`
}

// OrgTeamMemberView represents a member of an organization team.
type OrgTeamMemberView struct {
	TeamID      string    `json:"team_id"`
	PrincipalID string    `json:"principal_id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	AvatarURL   string    `json:"avatar_url,omitempty"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

// UpdateOrgTeamRequest carries partial-update fields for PATCH /v1/orgs/{org}/teams/{team}.
type UpdateOrgTeamRequest struct {
	Name        *string        `json:"name,omitempty"`
	Description *string        `json:"description,omitempty"`
	Settings    map[string]any `json:"settings,omitempty"`
}

// OrgMemberView represents an organization member returned by GET /v1/orgs/{org}/members.
type OrgMemberView struct {
	OrgID       string               `json:"org_id"`
	PrincipalID string               `json:"principal_id"`
	Username    string               `json:"username"`
	DisplayName string               `json:"display_name"`
	AvatarURL   string               `json:"avatar_url,omitempty"`
	Role        Role                 `json:"role,omitempty"`
	Visibility  MembershipVisibility `json:"visibility"`
	CreatedAt   time.Time            `json:"created_at"`
}

// OrgTeamView represents a team returned by GET /v1/orgs/{org}/teams.
type OrgTeamView struct {
	ID          string         `json:"id"`
	OrgID       string         `json:"org_id"`
	Slug        string         `json:"slug"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Settings    map[string]any `json:"settings,omitempty"`
	MemberCount int64          `json:"member_count"`
	CreatedAt   time.Time      `json:"created_at"`
}

// CreateOrgTeamRequest creates a new team inside an organization.
type CreateOrgTeamRequest struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// PublicOrganizationSummary is the public-safe projection of a non-personal organization.
type PublicOrganizationSummary struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	FullPath    string `json:"full_path"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

// PublicUserSummary is the public-safe projection of a user profile (strictly no emails or secrets).
type PublicUserSummary struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Bio         string `json:"bio"`
	AvatarURL   string `json:"avatar_url,omitempty"`
}

// PublicDirectoryResponse is returned by GET /v1/auth/public/directory.
type PublicDirectoryResponse struct {
	Organizations []PublicOrganizationSummary `json:"organizations"`
	Users         []PublicUserSummary         `json:"users"`
}

// GetPublicDirectory returns bounded lists of public non-personal organizations and public user profiles.
// Private fields such as email addresses and password hashes are never included.
func (s *Service) GetPublicDirectory(ctx context.Context, limit int) (PublicDirectoryResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return PublicDirectoryResponse{}, err
	}
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}

	orgs, err := s.store.ListPublicOrganizations(ctx, tenantID, limit)
	if err != nil {
		return PublicDirectoryResponse{}, err
	}
	pubOrgs := make([]PublicOrganizationSummary, 0, len(orgs))
	for _, org := range orgs {
		if org.IsPersonal {
			continue
		}
		pubOrgs = append(pubOrgs, PublicOrganizationSummary{
			ID:          org.ID,
			Slug:        org.Slug,
			FullPath:    orgFullPath(org),
			DisplayName: org.DisplayName,
			Description: org.Description,
			AvatarURL:   resolveOrgAvatarURL(orgFullPath(org), org.AvatarURL),
		})
	}

	users, err := s.store.ListPublicUsers(ctx, tenantID, limit)
	if err != nil {
		return PublicDirectoryResponse{}, err
	}
	if users == nil {
		users = []PublicUserSummary{}
	}
	for i := range users {
		users[i].AvatarURL = resolveUserAvatarURL(users[i].Username, users[i].AvatarURL)
	}

	return PublicDirectoryResponse{
		Organizations: pubOrgs,
		Users:         users,
	}, nil
}

// --- Validation Helpers ---

// ParseMembershipVisibility validates and normalizes a membership visibility value.
func ParseMembershipVisibility(raw string) (MembershipVisibility, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(MembershipVisibilityPublic):
		return MembershipVisibilityPublic, nil
	case string(MembershipVisibilityPrivate):
		return MembershipVisibilityPrivate, nil
	default:
		return "", fmt.Errorf("%w: visibility must be public or private", ErrInvalidInput)
	}
}

func validateHTTPSURL(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", fmt.Errorf("%w: %s must not contain whitespace", ErrInvalidInput, field)
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return "", fmt.Errorf("%w: %s must use https:// scheme with a valid host", ErrInvalidInput, field)
	}
	return trimmed, nil
}

func validatePinnedRepos(repos []string) ([]string, error) {
	if len(repos) > maxPinnedRepos {
		return nil, fmt.Errorf("%w: at most %d pinned repositories allowed", ErrInvalidInput, maxPinnedRepos)
	}
	seen := make(map[string]struct{}, len(repos))
	out := make([]string, 0, len(repos))
	for _, r := range repos {
		r = strings.TrimSpace(r)
		if r == "" {
			return nil, fmt.Errorf("%w: pinned repository ID cannot be empty", ErrInvalidInput)
		}
		if _, dup := seen[r]; dup {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	return out, nil
}

func validateMaxRunes(field, raw string, maxRunes int) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", fmt.Errorf("%w: %s must be at most %d characters", ErrInvalidInput, field, maxRunes)
	}
	return trimmed, nil
}

func validateLongText(field, raw string) (string, error) {
	return validateMaxRunes(field, raw, maxBioRunes)
}

func validateOrgDescription(raw string) (string, error) {
	return validateMaxRunes("description", raw, maxOrgDescriptionRunes)
}

func validateShortText(field, raw string) (string, error) {
	return validateMaxRunes(field, raw, maxShortFieldRunes)
}

func validateOrgDisplayName(raw string) (string, error) {
	v, err := validateShortText("display_name", raw)
	if err != nil {
		return "", err
	}
	if strings.Contains(v, "/") {
		return "", fmt.Errorf("%w: display_name cannot contain '/'", ErrInvalidInput)
	}
	return v, nil
}

func validateSlug(field, raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if !reSlug.MatchString(slug) {
		return "", fmt.Errorf("%w: invalid %s %q", ErrInvalidInput, field, raw)
	}
	return slug, nil
}

func validateDomain(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" {
		return "", nil
	}
	if strings.Contains(d, "://") || strings.ContainsAny(d, "/ \t\r\n") || !strings.Contains(d, ".") {
		return "", fmt.Errorf("%w: invalid verified_domain %q", ErrInvalidInput, raw)
	}
	return d, nil
}

// --- User Profile Service Methods ---

// GetUserProfile returns the RBAC-filtered user profile for username.
func (s *Service) GetUserProfile(ctx context.Context, username, callerPrincipalID string) (UserProfileView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return UserProfileView{}, err
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return UserProfileView{}, err
	}

	profile, err := s.store.GetUserProfile(ctx, tenantID, target.ID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return UserProfileView{}, err
		}
		profile = UserProfile{
			TenantID:      tenantID,
			PrincipalID:   target.ID,
			DisplayName:   target.Username,
			PinnedRepoIDs: []string{},
			UpdatedAt:     target.UpdatedAt,
		}
	}
	if profile.PinnedRepoIDs == nil {
		profile.PinnedRepoIDs = []string{}
	}

	followers, err := s.store.CountFollowers(ctx, tenantID, target.ID)
	if err != nil {
		return UserProfileView{}, err
	}
	following, err := s.store.CountFollowing(ctx, tenantID, target.ID)
	if err != nil {
		return UserProfileView{}, err
	}
	var isFollowing bool
	if callerPrincipalID != "" && callerPrincipalID != target.ID {
		isFollowing, err = s.store.IsFollowing(ctx, tenantID, callerPrincipalID, target.ID)
		if err != nil {
			return UserProfileView{}, err
		}
	}

	sshVerified, gpgVerified, err := s.signingStatus(ctx, tenantID, target.ID)
	if err != nil {
		return UserProfileView{}, err
	}

	orgs, err := s.visibleUserOrgs(ctx, tenantID, target.ID, callerPrincipalID)
	if err != nil {
		return UserProfileView{}, err
	}

	var visibleSettings map[string]any
	if callerPrincipalID != "" && callerPrincipalID == target.ID {
		visibleSettings = cloneSettingsMap(profile.Settings)
	}

	return UserProfileView{
		PrincipalID:         target.ID,
		TenantID:            tenantID,
		Username:            target.Username,
		DisplayName:         profile.DisplayName,
		Bio:                 profile.Bio,
		Company:             profile.Company,
		Location:            profile.Location,
		WebsiteURL:          profile.WebsiteURL,
		AvatarURL:           resolveUserAvatarURL(target.Username, profile.AvatarURL),
		PinnedRepoIDs:       profile.PinnedRepoIDs,
		Settings:            visibleSettings,
		FollowerCount:       followers,
		FollowingCount:      following,
		IsFollowing:         isFollowing,
		SSHSigningVerified:  sshVerified,
		GPGSigningVerified:  gpgVerified,
		CommitSigningActive: sshVerified || gpgVerified,
		Organizations:       orgs,
		UpdatedAt:           profile.UpdatedAt,
	}, nil
}

// GetUserOrganizations returns the RBAC-filtered organization memberships for username.
func (s *Service) GetUserOrganizations(ctx context.Context, username, callerPrincipalID string) ([]UserOrgSummary, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return nil, err
	}
	return s.visibleUserOrgs(ctx, tenantID, target.ID, callerPrincipalID)
}

func (s *Service) signingStatus(ctx context.Context, tenantID, principalID string) (sshVerified, gpgVerified bool, err error) {
	sshKeys, err := s.store.ListSSHKeys(ctx, tenantID, principalID)
	if err != nil {
		return false, false, err
	}
	for _, k := range sshKeys {
		if k.SigningEnabled {
			sshVerified = true
			break
		}
	}
	gpgKeys, err := s.store.ListGPGKeys(ctx, tenantID, principalID)
	if err != nil {
		return false, false, err
	}
	gpgVerified = len(gpgKeys) > 0
	return sshVerified, gpgVerified, nil
}

func (s *Service) visibleUserOrgs(ctx context.Context, tenantID, targetPrincipalID, callerPrincipalID string) ([]UserOrgSummary, error) {
	memberships, err := s.store.ListOrgMembershipsByPrincipal(ctx, tenantID, targetPrincipalID)
	if err != nil {
		return nil, err
	}
	out := make([]UserOrgSummary, 0, len(memberships))
	for _, m := range memberships {
		if m.Visibility != MembershipVisibilityPublic {
			if callerPrincipalID == "" {
				continue
			}
			if callerPrincipalID != targetPrincipalID {
				if _, err := s.store.GetOrgMembership(ctx, tenantID, m.OrgID, callerPrincipalID); err != nil {
					if errors.Is(err, ErrNotFound) {
						continue
					}
					return nil, err
				}
			}
		}
		org, err := s.store.GetOrganizationByID(ctx, tenantID, m.OrgID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		if org.IsPersonal {
			continue
		}
		role := m.Role
		if callerPrincipalID == "" || (callerPrincipalID != targetPrincipalID && !s.isOrgMember(ctx, tenantID, m.OrgID, callerPrincipalID)) {
			role = RoleNone
		}
		out = append(out, UserOrgSummary{
			OrgID:          org.ID,
			Slug:           org.Slug,
			FullPath:       orgFullPath(org),
			DisplayName:    org.DisplayName,
			AvatarURL:      resolveOrgAvatarURL(orgFullPath(org), org.AvatarURL),
			VerifiedDomain: org.VerifiedDomain,
			DomainVerified: org.DomainVerified,
			Role:           role,
			Visibility:     m.Visibility,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *Service) isOrgMember(ctx context.Context, tenantID, orgID, principalID string) bool {
	if principalID == "" {
		return false
	}
	_, err := s.store.GetOrgMembership(ctx, tenantID, orgID, principalID)
	return err == nil
}

// UpdateUserProfile updates a user's own profile metadata with strict input validation.
func (s *Service) UpdateUserProfile(ctx context.Context, username, callerPrincipalID string, req UpdateUserProfileRequest) (UserProfileView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return UserProfileView{}, err
	}
	if callerPrincipalID == "" {
		return UserProfileView{}, ErrUnauthorized
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return UserProfileView{}, err
	}
	if callerPrincipalID != target.ID {
		return UserProfileView{}, ErrForbidden
	}

	profile, err := s.store.GetUserProfile(ctx, tenantID, target.ID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return UserProfileView{}, err
		}
		rawID, idErr := id.NewID()
		if idErr != nil {
			return UserProfileView{}, idErr
		}
		profile = UserProfile{
			ID:            "prf_" + rawID,
			TenantID:      tenantID,
			PrincipalID:   target.ID,
			DisplayName:   target.Username,
			PinnedRepoIDs: []string{},
		}
	}

	if req.DisplayName != nil {
		v, err := validateShortText("display_name", *req.DisplayName)
		if err != nil {
			return UserProfileView{}, err
		}
		profile.DisplayName = v
	}
	if req.Bio != nil {
		v, err := validateLongText("bio", *req.Bio)
		if err != nil {
			return UserProfileView{}, err
		}
		profile.Bio = v
	}
	if req.Company != nil {
		v, err := validateShortText("company", *req.Company)
		if err != nil {
			return UserProfileView{}, err
		}
		profile.Company = v
	}
	if req.Location != nil {
		v, err := validateShortText("location", *req.Location)
		if err != nil {
			return UserProfileView{}, err
		}
		profile.Location = v
	}
	if req.WebsiteURL != nil {
		v, err := validateHTTPSURL("website_url", *req.WebsiteURL)
		if err != nil {
			return UserProfileView{}, err
		}
		profile.WebsiteURL = v
	}
	if req.AvatarURL != nil {
		v, err := validateHTTPSURL("avatar_url", *req.AvatarURL)
		if err != nil {
			return UserProfileView{}, err
		}
		profile.AvatarURL = v
	}
	if req.PinnedRepoIDs != nil {
		v, err := validatePinnedRepos(*req.PinnedRepoIDs)
		if err != nil {
			return UserProfileView{}, err
		}
		profile.PinnedRepoIDs = v
	}
	if req.Settings != nil {
		profile.Settings = mergeSettingsMap(profile.Settings, req.Settings)
	}
	profile.UpdatedAt = s.now().UTC()

	if err := s.store.UpsertUserProfile(ctx, profile); err != nil {
		return UserProfileView{}, err
	}
	return s.GetUserProfile(ctx, target.Username, callerPrincipalID)
}

// FollowUser creates a follow relationship from callerPrincipalID to username.
func (s *Service) FollowUser(ctx context.Context, username, callerPrincipalID string) (FollowResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return FollowResult{}, err
	}
	if callerPrincipalID == "" {
		return FollowResult{}, ErrUnauthorized
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return FollowResult{}, err
	}
	if callerPrincipalID == target.ID {
		return FollowResult{}, fmt.Errorf("%w: cannot follow yourself", ErrInvalidInput)
	}
	rawID, err := id.NewID()
	if err != nil {
		return FollowResult{}, err
	}
	if err := s.store.CreateUserFollow(ctx, UserFollow{
		ID:          "flw_" + rawID,
		TenantID:    tenantID,
		FollowerID:  callerPrincipalID,
		FollowingID: target.ID,
		CreatedAt:   s.now().UTC(),
	}); err != nil {
		return FollowResult{}, err
	}
	count, err := s.store.CountFollowers(ctx, tenantID, target.ID)
	if err != nil {
		return FollowResult{}, err
	}
	return FollowResult{Following: true, FollowerCount: count}, nil
}

// UnfollowUser removes a follow relationship from callerPrincipalID to username.
func (s *Service) UnfollowUser(ctx context.Context, username, callerPrincipalID string) (FollowResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return FollowResult{}, err
	}
	if callerPrincipalID == "" {
		return FollowResult{}, ErrUnauthorized
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return FollowResult{}, err
	}
	if err := s.store.DeleteUserFollow(ctx, tenantID, callerPrincipalID, target.ID); err != nil {
		return FollowResult{}, err
	}
	count, err := s.store.CountFollowers(ctx, tenantID, target.ID)
	if err != nil {
		return FollowResult{}, err
	}
	return FollowResult{Following: false, FollowerCount: count}, nil
}

// --- Contribution Heatmap Service Methods ---

// RecordContribution increments daily contribution counters for a principal and repository.
func (s *Service) RecordContribution(ctx context.Context, req RecordContributionRequest) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(req.PrincipalID) == "" || strings.TrimSpace(req.RepoID) == "" {
		return fmt.Errorf("%w: principal_id and repo_id are required", ErrInvalidInput)
	}
	if req.CommitCount < 0 || req.PRCount < 0 || req.ReviewCount < 0 || req.MergeCount < 0 {
		return fmt.Errorf("%w: contribution counts must be non-negative", ErrInvalidInput)
	}
	vis := ContributionVisibility(strings.ToLower(strings.TrimSpace(string(req.Visibility))))
	if vis == "" {
		vis = ContributionVisibilityPrivate
	}
	if vis != ContributionVisibilityPublic && vis != ContributionVisibilityPrivate {
		return fmt.Errorf("%w: visibility must be public or private", ErrInvalidInput)
	}
	day := req.Day
	if day.IsZero() {
		day = s.now().UTC()
	}
	rawID, err := id.NewID()
	if err != nil {
		return err
	}
	return s.store.UpsertContributionDaily(ctx, ContributionDaily{
		ID:          "ctr_" + rawID,
		TenantID:    tenantID,
		PrincipalID: strings.TrimSpace(req.PrincipalID),
		Day:         time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC),
		RepoID:      strings.TrimSpace(req.RepoID),
		Visibility:  vis,
		CommitCount: req.CommitCount,
		PRCount:     req.PRCount,
		ReviewCount: req.ReviewCount,
		MergeCount:  req.MergeCount,
	})
}

// GetUserContributions returns 52-week daily heatmap counts strictly filtered by RBAC visibility.
func (s *Service) GetUserContributions(ctx context.Context, username, callerPrincipalID string) (UserContributionsView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return UserContributionsView{}, err
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return UserContributionsView{}, err
	}

	nowUTC := s.now().UTC()
	until := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	since := until.AddDate(0, 0, -contributionWindowDays)

	rows, err := s.store.ListContributionsDaily(ctx, tenantID, target.ID, since, until)
	if err != nil {
		return UserContributionsView{}, err
	}

	repoReadCache := make(map[string]bool)
	byDay := make(map[string]*ContributionDayView)
	var total int64

	for _, row := range rows {
		if row.Visibility != ContributionVisibilityPublic {
			if callerPrincipalID == "" {
				continue
			}
			if callerPrincipalID != target.ID {
				allowed, cached := repoReadCache[row.RepoID]
				if !cached {
					eff, err := s.store.GetEffectiveRole(ctx, tenantID, callerPrincipalID, row.RepoID)
					if err != nil {
						return UserContributionsView{}, err
					}
					allowed = eff.Satisfies(RoleRead)
					repoReadCache[row.RepoID] = allowed
				}
				if !allowed {
					continue
				}
			}
		}

		dayKey := row.Day.UTC().Format("2006-01-02")
		agg, ok := byDay[dayKey]
		if !ok {
			agg = &ContributionDayView{Day: dayKey}
			byDay[dayKey] = agg
		}
		agg.CommitCount += row.CommitCount
		agg.PRCount += row.PRCount
		agg.ReviewCount += row.ReviewCount
		agg.MergeCount += row.MergeCount
		rowTotal := row.CommitCount + row.PRCount + row.ReviewCount + row.MergeCount
		agg.TotalCount += rowTotal
		total += int64(rowTotal)
	}

	days := make([]ContributionDayView, 0, len(byDay))
	for _, agg := range byDay {
		days = append(days, *agg)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })

	return UserContributionsView{
		Username:           target.Username,
		From:               since.Format("2006-01-02"),
		To:                 until.Format("2006-01-02"),
		TotalContributions: total,
		Days:               days,
	}, nil
}

// --- Organization Profile, Membership & Team Service Methods ---

func (s *Service) resolveOrganization(ctx context.Context, tenantID, ref string) (Organization, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return Organization{}, fmt.Errorf("%w: organization identifier is required", ErrInvalidInput)
	}
	if strings.Contains(trimmed, "/") {
		cleanPath, err := NormalizeOrgPath(trimmed)
		if err != nil {
			return Organization{}, err
		}
		return s.store.GetOrganizationByFullPath(ctx, tenantID, cleanPath)
	}
	if org, err := s.store.GetOrganizationBySlug(ctx, tenantID, strings.ToLower(trimmed)); err == nil {
		return org, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Organization{}, err
	}
	return s.store.GetOrganizationByID(ctx, tenantID, trimmed)
}

func (s *Service) effectiveOrgRole(ctx context.Context, tenantID, orgID, principalID string) (Role, error) {
	if principalID == "" {
		return RoleNone, nil
	}
	return s.store.GetEffectiveRole(ctx, tenantID, principalID, orgID)
}

// CreateOrganization creates a root or bounded sub-organization and assigns callerPrincipalID as owner.
func (s *Service) CreateOrganization(ctx context.Context, callerPrincipalID string, req CreateOrganizationRequest) (OrganizationView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrganizationView{}, err
	}
	if callerPrincipalID == "" {
		return OrganizationView{}, ErrUnauthorized
	}
	slug, err := validateSlug("org slug", req.Slug)
	if err != nil {
		return OrganizationView{}, err
	}

	var (
		parentID    string
		depth       int
		fullPath    = slug
		ancestorIDs = []string{}
	)
	parentRef := strings.TrimSpace(req.ParentID)
	if parentRef == "" {
		parentRef = strings.TrimSpace(req.ParentPath)
	}
	if parentRef != "" {
		parent, err := s.resolveOrganization(ctx, tenantID, parentRef)
		if err != nil {
			return OrganizationView{}, err
		}
		if parent.IsPersonal {
			return OrganizationView{}, fmt.Errorf("%w: cannot create sub-organization under personal organization", ErrPersonalOrgProtected)
		}
		if err := s.requireOrgAdmin(ctx, tenantID, parent.ID, callerPrincipalID); err != nil {
			return OrganizationView{}, err
		}
		if parent.Depth+1 > s.maxOrgDepth {
			return OrganizationView{}, fmt.Errorf("%w: maximum organization nesting depth is %d", ErrMaxDepthExceeded, s.maxOrgDepth)
		}
		parentID = parent.ID
		depth = parent.Depth + 1
		fullPath = orgFullPath(parent) + "/" + slug
		ancestorIDs = append(append([]string(nil), parent.AncestorIDs...), parent.ID)
		if err := s.checkRepoCollisionForPath(ctx, tenantID, fullPath); err != nil {
			return OrganizationView{}, err
		}
	} else {
		if _, err := s.store.GetPrincipalByUsername(ctx, tenantID, slug); err == nil {
			return OrganizationView{}, fmt.Errorf("%w: org slug %q collides with an existing username", ErrConflict, slug)
		} else if !errors.Is(err, ErrNotFound) {
			return OrganizationView{}, err
		}
	}

	displayName, err := validateOrgDisplayName(req.DisplayName)
	if err != nil {
		return OrganizationView{}, err
	}
	if displayName == "" {
		displayName = slug
	}
	desc, err := validateOrgDescription(req.Description)
	if err != nil {
		return OrganizationView{}, err
	}
	domain, err := validateDomain(req.VerifiedDomain)
	if err != nil {
		return OrganizationView{}, err
	}
	location, err := validateShortText("location", req.Location)
	if err != nil {
		return OrganizationView{}, err
	}
	website, err := validateHTTPSURL("website_url", req.WebsiteURL)
	if err != nil {
		return OrganizationView{}, err
	}
	avatar, err := validateHTTPSURL("avatar_url", req.AvatarURL)
	if err != nil {
		return OrganizationView{}, err
	}
	pinned, err := validatePinnedRepos(req.PinnedRepoIDs)
	if err != nil {
		return OrganizationView{}, err
	}

	orgID, err := id.NewID()
	if err != nil {
		return OrganizationView{}, err
	}
	memID, err := id.NewID()
	if err != nil {
		return OrganizationView{}, err
	}
	now := s.now().UTC()
	org := Organization{
		ID:             orgID,
		TenantID:       tenantID,
		ParentID:       parentID,
		Depth:          depth,
		FullPath:       fullPath,
		AncestorIDs:    ancestorIDs,
		Slug:           slug,
		DisplayName:    displayName,
		Description:    desc,
		VerifiedDomain: domain,
		DomainVerified: req.DomainVerified && domain != "",
		Location:       location,
		WebsiteURL:     website,
		AvatarURL:      avatar,
		PinnedRepoIDs:  pinned,
		IsPersonal:     false,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	ownerMembership := OrgMembership{
		ID:          "mem_" + memID,
		TenantID:    tenantID,
		OrgID:       org.ID,
		PrincipalID: callerPrincipalID,
		Role:        RoleOwner,
		Visibility:  MembershipVisibilityPublic,
		CreatedAt:   now,
	}
	if err := s.store.CreateOrganizationWithOwner(ctx, org, ownerMembership); err != nil {
		return OrganizationView{}, err
	}
	return s.GetOrganization(ctx, org.FullPath, callerPrincipalID)
}

// GetOrganization returns an organization profile with RBAC-scoped member and team counts.
func (s *Service) GetOrganization(ctx context.Context, slug, callerPrincipalID string) (OrganizationView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrganizationView{}, err
	}
	org, err := s.resolveOrganization(ctx, tenantID, slug)
	if err != nil {
		return OrganizationView{}, err
	}
	return s.buildOrganizationView(ctx, tenantID, org, callerPrincipalID)
}

func (s *Service) buildOrganizationView(ctx context.Context, tenantID string, org Organization, callerPrincipalID string) (OrganizationView, error) {
	org = cloneOrg(org)
	effRole, _ := s.effectiveOrgRole(ctx, tenantID, org.ID, callerPrincipalID)
	isMember := effRole.Satisfies(RoleRead)
	members, err := s.store.ListOrgMembershipsByOrg(ctx, tenantID, org.ID)
	if err != nil {
		return OrganizationView{}, err
	}
	var memberCount int64
	if isMember {
		memberCount = int64(len(members))
	} else {
		for _, m := range members {
			if m.Visibility == MembershipVisibilityPublic {
				memberCount++
			}
		}
	}

	var teamCount int64
	if isMember {
		teams, err := s.store.ListOrgTeams(ctx, tenantID, org.ID)
		if err != nil {
			return OrganizationView{}, err
		}
		teamCount = int64(len(teams))
	}

	avatarURL := resolveOrgAvatarURL(orgFullPath(org), org.AvatarURL)
	if org.IsPersonal {
		if owner, err := s.resolvePersonalOrgOwner(ctx, tenantID, org); err == nil {
			var userAvatar string
			if prof, profErr := s.store.GetUserProfile(ctx, tenantID, owner.ID); profErr == nil {
				userAvatar = prof.AvatarURL
			}
			avatarURL = resolveUserAvatarURL(owner.Username, userAvatar)
		} else {
			avatarURL = DefaultUserAvatarURL(org.Slug)
		}
	}

	var visibleOrgSettings map[string]any
	if isMember {
		visibleOrgSettings = cloneSettingsMap(org.Settings)
	}

	return OrganizationView{
		ID:             org.ID,
		TenantID:       org.TenantID,
		ParentID:       org.ParentID,
		Depth:          org.Depth,
		FullPath:       org.FullPath,
		AncestorIDs:    org.AncestorIDs,
		Slug:           org.Slug,
		DisplayName:    org.DisplayName,
		Description:    org.Description,
		VerifiedDomain: org.VerifiedDomain,
		DomainVerified: org.DomainVerified,
		Location:       org.Location,
		WebsiteURL:     org.WebsiteURL,
		AvatarURL:      avatarURL,
		PinnedRepoIDs:  org.PinnedRepoIDs,
		Settings:       visibleOrgSettings,
		IsPersonal:     org.IsPersonal,
		ViewerRole:     effRole,
		MemberCount:    memberCount,
		TeamCount:      teamCount,
		CreatedAt:      org.CreatedAt,
		UpdatedAt:      org.UpdatedAt,
	}, nil
}

// ListChildOrganizations returns direct sub-organizations under orgRef.
func (s *Service) ListChildOrganizations(ctx context.Context, orgRef, callerPrincipalID string) ([]OrganizationView, error) {
	return s.listSubOrganizations(ctx, orgRef, callerPrincipalID, false)
}

// ListDescendantOrganizations returns all recursive descendant sub-organizations under orgRef.
func (s *Service) ListDescendantOrganizations(ctx context.Context, orgRef, callerPrincipalID string) ([]OrganizationView, error) {
	return s.listSubOrganizations(ctx, orgRef, callerPrincipalID, true)
}

func (s *Service) listSubOrganizations(ctx context.Context, orgRef, callerPrincipalID string, recursive bool) ([]OrganizationView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return nil, err
	}
	var children []Organization
	if recursive {
		children, err = s.store.ListDescendantOrganizations(ctx, tenantID, org.ID)
	} else {
		children, err = s.store.ListChildOrganizations(ctx, tenantID, org.ID)
	}
	if err != nil {
		return nil, err
	}
	views := make([]OrganizationView, 0, len(children))
	for _, child := range children {
		v, err := s.buildOrganizationView(ctx, tenantID, child, callerPrincipalID)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// MoveOrganization reparents and/or renames a non-personal organization atomically, recording
// redirect aliases for changed paths and publishing auth.org.moved + auth.principal.role_changed.
func (s *Service) MoveOrganization(ctx context.Context, callerPrincipalID, orgRef string, req MoveOrganizationRequest) (OrganizationView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrganizationView{}, err
	}
	if callerPrincipalID == "" {
		return OrganizationView{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return OrganizationView{}, err
	}
	if org.IsPersonal {
		return OrganizationView{}, fmt.Errorf("%w: personal organizations cannot be moved or renamed", ErrPersonalOrgProtected)
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return OrganizationView{}, err
	}

	newParentID := org.ParentID
	var newParentFullPath string
	if org.ParentID != "" {
		if idx := strings.LastIndexByte(orgFullPath(org), '/'); idx > 0 {
			newParentFullPath = orgFullPath(org)[:idx]
		}
	}
	switch {
	case req.ParentID != nil:
		trimmed := strings.TrimSpace(*req.ParentID)
		if trimmed == "" {
			newParentID = ""
			newParentFullPath = ""
		} else {
			parent, err := s.resolveOrganization(ctx, tenantID, trimmed)
			if err != nil {
				return OrganizationView{}, err
			}
			if parent.IsPersonal {
				return OrganizationView{}, fmt.Errorf("%w: cannot move organization under personal organization", ErrPersonalOrgProtected)
			}
			if err := s.requireOrgAdmin(ctx, tenantID, parent.ID, callerPrincipalID); err != nil {
				return OrganizationView{}, err
			}
			newParentID = parent.ID
			newParentFullPath = orgFullPath(parent)
		}
	case req.ParentPath != nil:
		trimmed := strings.TrimSpace(*req.ParentPath)
		if trimmed == "" {
			newParentID = ""
			newParentFullPath = ""
		} else {
			parent, err := s.resolveOrganization(ctx, tenantID, trimmed)
			if err != nil {
				return OrganizationView{}, err
			}
			if parent.IsPersonal {
				return OrganizationView{}, fmt.Errorf("%w: cannot move organization under personal organization", ErrPersonalOrgProtected)
			}
			if err := s.requireOrgAdmin(ctx, tenantID, parent.ID, callerPrincipalID); err != nil {
				return OrganizationView{}, err
			}
			newParentID = parent.ID
			newParentFullPath = orgFullPath(parent)
		}
	}

	newSlug := ""
	if req.Slug != nil {
		parsed, err := validateSlug("org slug", *req.Slug)
		if err != nil {
			return OrganizationView{}, err
		}
		newSlug = parsed
	}
	targetSlug := org.Slug
	if newSlug != "" {
		targetSlug = newSlug
	}
	if newParentID == "" {
		if _, err := s.store.GetPrincipalByUsername(ctx, tenantID, targetSlug); err == nil {
			return OrganizationView{}, fmt.Errorf("%w: org slug %q collides with an existing username", ErrConflict, targetSlug)
		} else if !errors.Is(err, ErrNotFound) {
			return OrganizationView{}, err
		}
	}

	oldFullPath := orgFullPath(org)
	targetFullPath := targetSlug
	if newParentID != "" {
		targetFullPath = newParentFullPath + "/" + targetSlug
	}
	if targetFullPath != oldFullPath && s.repoCollisionChecker != nil {
		if err := s.checkRepoCollisionForPath(ctx, tenantID, targetFullPath); err != nil {
			return OrganizationView{}, err
		}
		existingDescendants, err := s.store.ListDescendantOrganizations(ctx, tenantID, org.ID)
		if err != nil {
			return OrganizationView{}, err
		}
		for _, desc := range existingDescendants {
			descOldPath := orgFullPath(desc)
			suffix := strings.TrimPrefix(descOldPath, oldFullPath)
			if err := s.checkRepoCollisionForPath(ctx, tenantID, targetFullPath+suffix); err != nil {
				return OrganizationView{}, err
			}
		}
	}
	updated, descendants, aliases, err := s.store.MoveOrganizationAtomic(ctx, tenantID, org.ID, newParentID, newSlug, s.maxOrgDepth, s.now().UTC())
	if err != nil {
		return OrganizationView{}, err
	}

	affectedPaths := make([]string, 0, 1+len(descendants))
	affectedPaths = append(affectedPaths, updated.FullPath)
	for _, d := range descendants {
		affectedPaths = append(affectedPaths, d.FullPath)
	}
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "org.moved", "auth.org.moved", map[string]any{
		"tenant_id":      tenantID,
		"org_id":         updated.ID,
		"old_full_path":  oldFullPath,
		"new_full_path":  updated.FullPath,
		"parent_id":      updated.ParentID,
		"affected_paths": affectedPaths,
		"alias_count":    len(aliases),
	})
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"org_id":        updated.ID,
		"org_full_path": updated.FullPath,
		"reason":        "org_moved",
	})
	return s.buildOrganizationView(ctx, tenantID, updated, callerPrincipalID)
}

// ResolveOrganizationPath resolves a current organization full_path or historical redirect alias.
func (s *Service) ResolveOrganizationPath(ctx context.Context, rawPath, callerPrincipalID string) (OrgResolveResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrgResolveResult{}, err
	}
	cleanPath, err := NormalizeOrgPath(rawPath)
	if err != nil {
		return OrgResolveResult{}, err
	}
	if org, err := s.store.GetOrganizationByFullPath(ctx, tenantID, cleanPath); err == nil {
		view, err := s.buildOrganizationView(ctx, tenantID, org, callerPrincipalID)
		if err != nil {
			return OrgResolveResult{}, err
		}
		return OrgResolveResult{
			Organization:  view,
			Redirect:      false,
			CanonicalPath: view.FullPath,
			RequestedPath: cleanPath,
		}, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OrgResolveResult{}, err
	}

	alias, err := s.store.GetOrgRedirectAlias(ctx, tenantID, cleanPath)
	if err != nil {
		return OrgResolveResult{}, err
	}
	org, err := s.store.GetOrganizationByID(ctx, tenantID, alias.OrgID)
	if err != nil {
		return OrgResolveResult{}, err
	}
	view, err := s.buildOrganizationView(ctx, tenantID, org, callerPrincipalID)
	if err != nil {
		return OrgResolveResult{}, err
	}
	return OrgResolveResult{
		Organization:  view,
		Redirect:      true,
		CanonicalPath: view.FullPath,
		RequestedPath: cleanPath,
	}, nil
}

// UpdateOrganization updates organization metadata; requires org Admin or Owner role.
func (s *Service) UpdateOrganization(ctx context.Context, orgRef, callerPrincipalID string, req UpdateOrganizationRequest) (OrganizationView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrganizationView{}, err
	}
	if callerPrincipalID == "" {
		return OrganizationView{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return OrganizationView{}, err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return OrganizationView{}, err
	}

	if req.DisplayName != nil {
		v, err := validateOrgDisplayName(*req.DisplayName)
		if err != nil {
			return OrganizationView{}, err
		}
		if v == "" {
			return OrganizationView{}, fmt.Errorf("%w: display_name cannot be empty", ErrInvalidInput)
		}
		org.DisplayName = v
	}
	if req.Description != nil {
		v, err := validateOrgDescription(*req.Description)
		if err != nil {
			return OrganizationView{}, err
		}
		org.Description = v
	}
	if req.VerifiedDomain != nil {
		v, err := validateDomain(*req.VerifiedDomain)
		if err != nil {
			return OrganizationView{}, err
		}
		if v != org.VerifiedDomain {
			org.DomainVerified = false
		}
		org.VerifiedDomain = v
	}
	if req.DomainVerified != nil {
		org.DomainVerified = *req.DomainVerified && org.VerifiedDomain != ""
	}
	if req.Location != nil {
		v, err := validateShortText("location", *req.Location)
		if err != nil {
			return OrganizationView{}, err
		}
		org.Location = v
	}
	if req.WebsiteURL != nil {
		v, err := validateHTTPSURL("website_url", *req.WebsiteURL)
		if err != nil {
			return OrganizationView{}, err
		}
		org.WebsiteURL = v
	}
	if req.AvatarURL != nil {
		v, err := validateHTTPSURL("avatar_url", *req.AvatarURL)
		if err != nil {
			return OrganizationView{}, err
		}
		org.AvatarURL = v
	}
	if req.PinnedRepoIDs != nil {
		v, err := validatePinnedRepos(*req.PinnedRepoIDs)
		if err != nil {
			return OrganizationView{}, err
		}
		org.PinnedRepoIDs = v
	}
	if req.Settings != nil {
		org.Settings = mergeSettingsMap(org.Settings, req.Settings)
	}
	org.UpdatedAt = s.now().UTC()

	if err := s.store.UpdateOrganization(ctx, org); err != nil {
		return OrganizationView{}, err
	}
	return s.buildOrganizationView(ctx, tenantID, org, callerPrincipalID)
}

func (s *Service) requireOrgAdmin(ctx context.Context, tenantID, orgID, callerPrincipalID string) error {
	eff, err := s.effectiveOrgRole(ctx, tenantID, orgID, callerPrincipalID)
	if err != nil {
		return err
	}
	if !eff.Satisfies(RoleAdmin) {
		return ErrForbidden
	}
	return nil
}

// UpsertOrgMembership adds or updates an organization member (requires org Admin/Owner).
func (s *Service) UpsertOrgMembership(
	ctx context.Context,
	callerPrincipalID, orgSlug, targetUsername string,
	role Role,
	visibility MembershipVisibility,
) (OrgMembership, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrgMembership{}, err
	}
	if callerPrincipalID == "" {
		return OrgMembership{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return OrgMembership{}, err
	}
	if org.IsPersonal {
		return OrgMembership{}, fmt.Errorf("%w: cannot add or modify members of a personal organization", ErrPersonalOrgProtected)
	}
	callerMem, err := s.store.GetOrgMembership(ctx, tenantID, org.ID, callerPrincipalID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return OrgMembership{}, ErrForbidden
		}
		return OrgMembership{}, err
	}
	if !callerMem.Role.Satisfies(RoleAdmin) {
		return OrgMembership{}, ErrForbidden
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(targetUsername))
	if err != nil {
		return OrgMembership{}, err
	}
	parsedRole, err := ParseRole(string(role))
	if err != nil {
		return OrgMembership{}, err
	}
	parsedVis, err := ParseMembershipVisibility(string(visibility))
	if err != nil {
		return OrgMembership{}, err
	}
	if parsedRole == RoleOwner && callerMem.Role != RoleOwner {
		return OrgMembership{}, ErrForbidden
	}
	if existing, err := s.store.GetOrgMembership(ctx, tenantID, org.ID, target.ID); err == nil {
		if existing.Role == RoleOwner && callerMem.Role != RoleOwner {
			return OrgMembership{}, ErrForbidden
		}
		updated, err := s.store.UpdateOrgMembershipAtomic(ctx, tenantID, org.ID, target.ID, parsedRole, &parsedVis)
		if err != nil {
			return OrgMembership{}, err
		}
		_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
			"principal_id": target.ID,
			"org_id":       org.ID,
			"org_slug":     org.Slug,
			"role":         updated.Role,
		})
		return updated, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OrgMembership{}, err
	}

	rawID, err := id.NewID()
	if err != nil {
		return OrgMembership{}, err
	}
	m := OrgMembership{
		ID:          "mem_" + rawID,
		TenantID:    tenantID,
		OrgID:       org.ID,
		PrincipalID: target.ID,
		Role:        parsedRole,
		Visibility:  parsedVis,
		CreatedAt:   s.now().UTC(),
	}
	if err := s.store.UpsertOrgMembership(ctx, m); err != nil {
		return OrgMembership{}, err
	}
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"principal_id": target.ID,
		"org_id":       org.ID,
		"org_slug":     org.Slug,
		"role":         m.Role,
	})
	return m, nil
}

// RemoveOrgMembership removes a member from an organization (allowed for org Admin/Owner or self),
// enforcing atomic last-owner protection and blocking personal-org mutations.
func (s *Service) RemoveOrgMembership(ctx context.Context, callerPrincipalID, orgSlug, targetUsername string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if callerPrincipalID == "" {
		return ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return err
	}
	if org.IsPersonal {
		return fmt.Errorf("%w: cannot remove members from a personal organization", ErrPersonalOrgProtected)
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(targetUsername))
	if err != nil {
		return err
	}
	if callerPrincipalID != target.ID {
		callerMem, err := s.store.GetOrgMembership(ctx, tenantID, org.ID, callerPrincipalID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrForbidden
			}
			return err
		}
		if !callerMem.Role.Satisfies(RoleAdmin) {
			return ErrForbidden
		}
		if targetMem, err := s.store.GetOrgMembership(ctx, tenantID, org.ID, target.ID); err == nil {
			if targetMem.Role == RoleOwner && callerMem.Role != RoleOwner {
				return ErrForbidden
			}
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	if err := s.store.RemoveOrgMembershipAtomic(ctx, tenantID, org.ID, target.ID); err != nil {
		return err
	}
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"principal_id": target.ID,
		"org_id":       org.ID,
		"org_slug":     org.Slug,
		"role":         "",
	})
	return nil
}

// ListOrganizationMembers returns public members to external callers and all members (with roles) to org members.
func (s *Service) ListOrganizationMembers(ctx context.Context, slug, callerPrincipalID string) ([]OrgMemberView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	org, err := s.resolveOrganization(ctx, tenantID, slug)
	if err != nil {
		return nil, err
	}
	isMember := s.isOrgMember(ctx, tenantID, org.ID, callerPrincipalID)
	memberships, err := s.store.ListOrgMembershipsByOrg(ctx, tenantID, org.ID)
	if err != nil {
		return nil, err
	}
	out := make([]OrgMemberView, 0, len(memberships))
	for _, m := range memberships {
		if !isMember && m.Visibility != MembershipVisibilityPublic {
			continue
		}
		p, err := s.store.GetPrincipalByID(ctx, tenantID, m.PrincipalID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		displayName := p.Username
		var avatarURL string
		if prof, err := s.store.GetUserProfile(ctx, tenantID, p.ID); err == nil {
			if prof.DisplayName != "" {
				displayName = prof.DisplayName
			}
			avatarURL = prof.AvatarURL
		}
		role := RoleNone
		if isMember {
			role = m.Role
		}
		out = append(out, OrgMemberView{
			OrgID:       org.ID,
			PrincipalID: p.ID,
			Username:    p.Username,
			DisplayName: displayName,
			AvatarURL:   resolveUserAvatarURL(p.Username, avatarURL),
			Role:        role,
			Visibility:  m.Visibility,
			CreatedAt:   m.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

// CreateOrgTeam creates a team inside an organization (requires org Admin/Owner).
func (s *Service) CreateOrgTeam(ctx context.Context, callerPrincipalID, orgSlug string, req CreateOrgTeamRequest) (OrgTeamView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrgTeamView{}, err
	}
	if callerPrincipalID == "" {
		return OrgTeamView{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return OrgTeamView{}, err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return OrgTeamView{}, err
	}
	slug, err := validateSlug("team slug", req.Slug)
	if err != nil {
		return OrgTeamView{}, err
	}
	name, err := validateShortText("name", req.Name)
	if err != nil {
		return OrgTeamView{}, err
	}
	if name == "" {
		return OrgTeamView{}, fmt.Errorf("%w: team name is required", ErrInvalidInput)
	}
	desc, err := validateLongText("description", req.Description)
	if err != nil {
		return OrgTeamView{}, err
	}
	teamID, err := id.NewID()
	if err != nil {
		return OrgTeamView{}, err
	}
	team := OrgTeam{
		ID:          teamID,
		TenantID:    tenantID,
		OrgID:       org.ID,
		Slug:        slug,
		Name:        name,
		Description: desc,
		CreatedAt:   s.now().UTC(),
	}
	if err := s.store.CreateOrgTeam(ctx, team); err != nil {
		return OrgTeamView{}, err
	}
	return OrgTeamView{
		ID:          team.ID,
		OrgID:       team.OrgID,
		Slug:        team.Slug,
		Name:        team.Name,
		Description: team.Description,
		MemberCount: 0,
		CreatedAt:   team.CreatedAt,
	}, nil
}

func mergeSettingsMap(existing, patch map[string]any) map[string]any {
	merged := cloneSettingsMap(existing)
	if merged == nil {
		merged = make(map[string]any, len(patch))
	}
	for k, v := range patch {
		merged[k] = v
	}
	return cloneSettingsMap(merged)
}

func normalizeTeamMemberRole(raw string) (string, error) {
	role := strings.ToLower(strings.TrimSpace(raw))
	if role == "" {
		return "member", nil
	}
	if role != "member" && role != "maintainer" {
		return "", fmt.Errorf("%w: team member role must be member or maintainer", ErrInvalidInput)
	}
	return role, nil
}

// UpdateOrgTeam updates team name, description, and merged settings JSONB (requires org Admin/Owner).
func (s *Service) UpdateOrgTeam(ctx context.Context, callerPrincipalID, orgSlug, teamSlug string, req UpdateOrgTeamRequest) (OrgTeamView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrgTeamView{}, err
	}
	if callerPrincipalID == "" {
		return OrgTeamView{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return OrgTeamView{}, err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return OrgTeamView{}, err
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return OrgTeamView{}, err
	}
	if req.Name != nil {
		name, nameErr := validateShortText("name", *req.Name)
		if nameErr != nil {
			return OrgTeamView{}, nameErr
		}
		if name == "" {
			return OrgTeamView{}, fmt.Errorf("%w: team name is required", ErrInvalidInput)
		}
		team.Name = name
	}
	if req.Description != nil {
		desc, descErr := validateLongText("description", *req.Description)
		if descErr != nil {
			return OrgTeamView{}, descErr
		}
		team.Description = desc
	}
	if req.Settings != nil {
		team.Settings = mergeSettingsMap(team.Settings, req.Settings)
	}
	if err := s.store.UpdateOrgTeam(ctx, team); err != nil {
		return OrgTeamView{}, err
	}
	members, err := s.store.ListOrgTeamMembers(ctx, tenantID, team.ID)
	if err != nil {
		return OrgTeamView{}, err
	}
	return OrgTeamView{
		ID:          team.ID,
		OrgID:       team.OrgID,
		Slug:        team.Slug,
		Name:        team.Name,
		Description: team.Description,
		Settings:    cloneSettingsMap(team.Settings),
		MemberCount: int64(len(members)),
		CreatedAt:   team.CreatedAt,
	}, nil
}

// DeleteOrgTeam permanently removes a team from an organization (requires org Admin/Owner).
func (s *Service) DeleteOrgTeam(ctx context.Context, callerPrincipalID, orgSlug, teamSlug string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if callerPrincipalID == "" {
		return ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return err
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return err
	}
	return s.store.DeleteOrgTeam(ctx, tenantID, org.ID, team.ID)
}

// ListOrgTeamMembers returns members of a team, gated to org members.
func (s *Service) ListOrgTeamMembers(ctx context.Context, callerPrincipalID, orgSlug, teamSlug string) ([]OrgTeamMemberView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if callerPrincipalID == "" {
		return nil, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return nil, err
	}
	if !s.isOrgMember(ctx, tenantID, org.ID, callerPrincipalID) {
		return nil, ErrForbidden
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return nil, err
	}
	members, err := s.store.ListOrgTeamMembers(ctx, tenantID, team.ID)
	if err != nil {
		return nil, err
	}
	out := make([]OrgTeamMemberView, 0, len(members))
	for _, m := range members {
		principal, pErr := s.store.GetPrincipalByID(ctx, tenantID, m.PrincipalID)
		if pErr != nil {
			continue
		}
		displayName := principal.Username
		var avatarRaw string
		if prof, profErr := s.store.GetUserProfile(ctx, tenantID, m.PrincipalID); profErr == nil {
			if strings.TrimSpace(prof.DisplayName) != "" {
				displayName = prof.DisplayName
			}
			avatarRaw = prof.AvatarURL
		}
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "member"
		}
		out = append(out, OrgTeamMemberView{
			TeamID:      m.TeamID,
			PrincipalID: m.PrincipalID,
			Username:    principal.Username,
			DisplayName: displayName,
			AvatarURL:   resolveUserAvatarURL(principal.Username, avatarRaw),
			Role:        role,
			CreatedAt:   m.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

// AddOrgTeamMember adds an existing org member to an org team with default "member" role.
func (s *Service) AddOrgTeamMember(ctx context.Context, callerPrincipalID, orgSlug, teamSlug, targetUsername string) error {
	return s.UpsertOrgTeamMember(ctx, callerPrincipalID, orgSlug, teamSlug, targetUsername, "member")
}

// UpsertOrgTeamMember adds or updates an existing org member's role in an org team (requires org Admin/Owner).
func (s *Service) UpsertOrgTeamMember(ctx context.Context, callerPrincipalID, orgSlug, teamSlug, targetUsername, rawRole string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if callerPrincipalID == "" {
		return ErrUnauthorized
	}
	role, err := normalizeTeamMemberRole(rawRole)
	if err != nil {
		return err
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return err
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return err
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(targetUsername))
	if err != nil {
		return err
	}
	targetRole, err := s.effectiveOrgRole(ctx, tenantID, org.ID, target.ID)
	if err != nil {
		return err
	}
	if !targetRole.Satisfies(RoleRead) {
		return fmt.Errorf("%w: user must be an organization member first", ErrInvalidInput)
	}
	rawID, err := id.NewID()
	if err != nil {
		return err
	}
	if err := s.store.AddOrgTeamMember(ctx, OrgTeamMember{
		ID:          "tmm_" + rawID,
		TenantID:    tenantID,
		TeamID:      team.ID,
		PrincipalID: target.ID,
		Role:        role,
		CreatedAt:   s.now().UTC(),
	}); err != nil {
		return err
	}
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"principal_id": target.ID,
		"org_id":       org.ID,
		"team_id":      team.ID,
		"action":       "team_member_added",
	})
	return nil
}

// RemoveOrgTeamMember removes a principal from an org team (self-leave or org Admin/Owner)
// and emits auth.principal.role_changed.
func (s *Service) RemoveOrgTeamMember(ctx context.Context, callerPrincipalID, orgSlug, teamSlug, targetUsername string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if callerPrincipalID == "" {
		return ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgSlug)
	if err != nil {
		return err
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return err
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(targetUsername))
	if err != nil {
		return err
	}
	if callerPrincipalID != target.ID {
		if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
			return err
		}
	}
	if err := s.store.RemoveOrgTeamMember(ctx, tenantID, team.ID, target.ID); err != nil {
		return err
	}
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"principal_id": target.ID,
		"org_id":       org.ID,
		"team_id":      team.ID,
		"action":       "team_member_removed",
	})
	return nil
}

// isOrgWithinHierarchy reports whether target is rootOrgID itself or a descendant sub-organization.
func isOrgWithinHierarchy(target Organization, rootOrgID string) bool {
	return rootOrgID != "" && (target.ID == rootOrgID || slices.Contains(target.AncestorIDs, rootOrgID))
}

func parseTeamRepoTarget(raw string) (orgPath, repoName string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == OrgWildcardRepo || strings.Contains(trimmed, "*") {
		return "", "", fmt.Errorf("%w: invalid repository target_id", ErrInvalidInput)
	}
	if strings.Contains(trimmed, "\\") {
		return "", "", fmt.Errorf("%w: invalid repository target_id", ErrInvalidInput)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", "", fmt.Errorf("%w: invalid repository target_id", ErrInvalidInput)
		}
	}
	idx := strings.LastIndex(trimmed, "/")
	if idx <= 0 || idx == len(trimmed)-1 {
		return "", "", fmt.Errorf("%w: repository target_id must have form <org>/<repo>", ErrInvalidInput)
	}
	normOrg, err := NormalizeOrgPath(trimmed[:idx])
	if err != nil {
		return "", "", err
	}
	repoName = strings.TrimSpace(trimmed[idx+1:])
	if repoName == "" || repoName == "." || repoName == ".." || repoName == OrgWildcardRepo {
		return "", "", fmt.Errorf("%w: invalid repository name in target_id", ErrInvalidInput)
	}
	return normOrg, repoName, nil
}

// AddTeamRoleBinding binds a team to a target repository or organization within the team's org hierarchy.
func (s *Service) AddTeamRoleBinding(
	ctx context.Context,
	callerPrincipalID, orgRef, teamSlug string,
	req CreateTeamRoleBindingRequest,
) (TeamRoleBinding, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return TeamRoleBinding{}, err
	}
	if callerPrincipalID == "" {
		return TeamRoleBinding{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return TeamRoleBinding{}, err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return TeamRoleBinding{}, err
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return TeamRoleBinding{}, err
	}
	targetType, err := ParseTeamTargetType(string(req.TargetType))
	if err != nil {
		return TeamRoleBinding{}, err
	}
	targetID := strings.TrimSpace(req.TargetID)
	if targetID == "" {
		return TeamRoleBinding{}, fmt.Errorf("%w: target_id is required", ErrInvalidInput)
	}
	if targetID == OrgWildcardRepo || strings.Contains(targetID, "*") {
		return TeamRoleBinding{}, fmt.Errorf("%w: wildcard target_id is not allowed for team role bindings", ErrInvalidInput)
	}
	role, err := ParseRole(string(req.Role))
	if err != nil {
		return TeamRoleBinding{}, err
	}

	switch targetType {
	case TeamTargetTypeOrg:
		targetOrg, err := s.resolveOrganization(ctx, tenantID, targetID)
		if err != nil {
			return TeamRoleBinding{}, err
		}
		if !isOrgWithinHierarchy(targetOrg, team.OrgID) {
			return TeamRoleBinding{}, ErrForbidden
		}
		targetID = targetOrg.ID
	case TeamTargetTypeRepo:
		orgPath, repoName, err := parseTeamRepoTarget(targetID)
		if err != nil {
			return TeamRoleBinding{}, err
		}
		targetOrg, err := s.resolveOrganization(ctx, tenantID, orgPath)
		if err != nil {
			return TeamRoleBinding{}, err
		}
		if !isOrgWithinHierarchy(targetOrg, team.OrgID) {
			return TeamRoleBinding{}, ErrForbidden
		}
		targetID = orgFullPath(targetOrg) + "/" + repoName
	}

	callerRole, err := s.store.GetEffectiveRole(ctx, tenantID, callerPrincipalID, targetID)
	if err != nil {
		return TeamRoleBinding{}, err
	}
	if !callerRole.Satisfies(RoleAdmin) || !callerRole.Satisfies(role) {
		return TeamRoleBinding{}, ErrForbidden
	}

	rawID, err := id.NewID()
	if err != nil {
		return TeamRoleBinding{}, err
	}
	b := TeamRoleBinding{
		ID:         "trb_" + rawID,
		TenantID:   tenantID,
		TeamID:     team.ID,
		TargetType: targetType,
		TargetID:   targetID,
		Role:       role,
		CreatedAt:  s.now().UTC(),
	}
	if err := s.store.UpsertTeamRoleBinding(ctx, b); err != nil {
		return TeamRoleBinding{}, err
	}
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"org_id":      org.ID,
		"team_id":     team.ID,
		"binding_id":  b.ID,
		"target_type": b.TargetType,
		"target_id":   b.TargetID,
		"role":        b.Role,
	})
	return b, nil
}

// ListTeamRoleBindings lists cross-cutting role bindings for a team (requires org read/membership).
func (s *Service) ListTeamRoleBindings(ctx context.Context, callerPrincipalID, orgRef, teamSlug string) ([]TeamRoleBinding, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if callerPrincipalID == "" {
		return nil, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return nil, err
	}
	eff, err := s.effectiveOrgRole(ctx, tenantID, org.ID, callerPrincipalID)
	if err != nil {
		return nil, err
	}
	if !eff.Satisfies(RoleRead) {
		return nil, ErrForbidden
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return nil, err
	}
	bindings, err := s.store.ListTeamRoleBindings(ctx, tenantID, team.ID)
	if err != nil {
		return nil, err
	}
	if bindings == nil {
		bindings = []TeamRoleBinding{}
	}
	return bindings, nil
}

// DeleteTeamRoleBinding deletes a cross-cutting team role binding and emits auth.principal.role_changed.
func (s *Service) DeleteTeamRoleBinding(ctx context.Context, callerPrincipalID, orgRef, teamSlug, bindingID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if callerPrincipalID == "" {
		return ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return err
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, org.ID, strings.ToLower(strings.TrimSpace(teamSlug)))
	if err != nil {
		return err
	}
	if err := s.store.DeleteTeamRoleBinding(ctx, tenantID, team.ID, strings.TrimSpace(bindingID)); err != nil {
		return err
	}
	_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"org_id":     org.ID,
		"team_id":    team.ID,
		"binding_id": strings.TrimSpace(bindingID),
		"role":       "",
	})
	return nil
}

// ListOrganizationTeams returns teams in an organization, strictly gated to org members.
func (s *Service) ListOrganizationTeams(ctx context.Context, slug, callerPrincipalID string) ([]OrgTeamView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if callerPrincipalID == "" {
		return nil, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, slug)
	if err != nil {
		return nil, err
	}
	if !s.isOrgMember(ctx, tenantID, org.ID, callerPrincipalID) {
		return nil, ErrForbidden
	}
	teams, err := s.store.ListOrgTeams(ctx, tenantID, org.ID)
	if err != nil {
		return nil, err
	}
	out := make([]OrgTeamView, 0, len(teams))
	for _, t := range teams {
		members, err := s.store.ListOrgTeamMembers(ctx, tenantID, t.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, OrgTeamView{
			ID:          t.ID,
			OrgID:       t.OrgID,
			Slug:        t.Slug,
			Name:        t.Name,
			Description: t.Description,
			Settings:    cloneSettingsMap(t.Settings),
			MemberCount: int64(len(members)),
			CreatedAt:   t.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

// SeedDevProfiles idempotently populates demo user/org profiles for local dev when STRAVIN_DEV_SEED=true.
func (s *Service) SeedDevProfiles(ctx context.Context) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	devUser, err := s.store.GetPrincipalByUsername(ctx, tenantID, "stravin-dev")
	if errors.Is(err, ErrNotFound) {
		devUser, err = s.CreatePrincipal(ctx, CreatePrincipalRequest{
			Username:      "stravin-dev",
			Email:         "dev@stravin.dev",
			EmailVerified: true,
		})
	}
	if err != nil {
		return err
	}

	displayName := "Stravin Developer"
	bio := "Building the Stravin Git platform."
	company := "@stravin-dev"
	location := "San Francisco, CA"
	website := "https://stravin.dev"
	pinned := []string{"stravin-dev/core", "stravin-dev/platform"}
	if _, err := s.UpdateUserProfile(ctx, devUser.Username, devUser.ID, UpdateUserProfileRequest{
		DisplayName:   &displayName,
		Bio:           &bio,
		Company:       &company,
		Location:      &location,
		WebsiteURL:    &website,
		PinnedRepoIDs: &pinned,
	}); err != nil {
		return err
	}

	if _, err := s.store.GetOrganizationBySlug(ctx, tenantID, "stravin"); errors.Is(err, ErrNotFound) {
		if _, err := s.CreateOrganization(ctx, devUser.ID, CreateOrganizationRequest{
			Slug:           "stravin",
			DisplayName:    "Stravin",
			Description:    "High-throughput Git forge and platform stack.",
			VerifiedDomain: "stravin.dev",
			DomainVerified: true,
			Location:       "San Francisco, CA",
			WebsiteURL:     "https://stravin.dev",
			PinnedRepoIDs:  []string{"stravin-dev/core", "stravin-dev/platform", "stravin-dev/architecture"},
		}); err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
		if _, err := s.CreateOrgTeam(ctx, devUser.ID, "stravin", CreateOrgTeamRequest{
			Slug:        "platform-eng",
			Name:        "Platform Engineering",
			Description: "Core auth, review, run, and gate maintainers.",
		}); err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
		_ = s.AddOrgTeamMember(ctx, devUser.ID, "stravin", "platform-eng", devUser.Username)
	}
	return nil
}
