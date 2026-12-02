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

const (
	// MaxPRAssignees caps the number of assignees on a single pull request.
	MaxPRAssignees = 10
	// MaxPRReviewers caps the number of requested reviewers on a single pull request.
	MaxPRReviewers = 100
	// MaxPRLabels caps the number of labels attached to a single pull request.
	MaxPRLabels = 50
)

// AssignableUser represents a write-eligible user returned by stravin-auth for a repository.
type AssignableUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	Role        string `json:"role"`
}

// AssignableTeam represents a write-eligible team returned by stravin-auth for a repository.
type AssignableTeam struct {
	ID          string `json:"id"`
	OrgID       string `json:"org_id"`
	OrgFullPath string `json:"org_full_path,omitempty"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Role        string `json:"role"`
}

// AssignableResponse contains the write-eligible users and teams for a repository.
type AssignableResponse struct {
	Users []AssignableUser `json:"users"`
	Teams []AssignableTeam `json:"teams"`
}

// AssignableResolver queries stravin-auth for users and teams meeting minRole on repoID.
type AssignableResolver interface {
	ListAssignable(ctx context.Context, tenantID, repoID, minRole string) (*AssignableResponse, error)
}

// WithAssignableResolver attaches an AssignableResolver used to list and validate
// write-eligible reviewers and assignees for a repository.
func WithAssignableResolver(r AssignableResolver) ServiceOption {
	return func(s *Service) { s.assignableResolver = r }
}

func (s *Service) effectiveAssignableResolver() AssignableResolver {
	if s.assignableResolver != nil {
		return s.assignableResolver
	}
	if r, ok := s.orgAuthorizer.(AssignableResolver); ok {
		return r
	}
	return nil
}

// ListAssignable queries stravin-auth GET /v1/auth/rbac/assignable for users and teams
// with at least minRole on repoID.
func (a *HTTPOrgAuthorizer) ListAssignable(ctx context.Context, tenantID, repoID, minRole string) (*AssignableResponse, error) {
	if a == nil || strings.TrimSpace(a.BaseURL) == "" {
		return nil, ErrForbidden
	}
	client := a.Client
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	q := url.Values{}
	q.Set("repo_id", strings.TrimSpace(repoID))
	if trimmed := strings.TrimSpace(minRole); trimmed != "" {
		q.Set("min_role", trimmed)
	}
	endpoint := strings.TrimRight(a.BaseURL, "/") + "/v1/auth/rbac/assignable?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //nolint:gosec // operator-configured stravin-auth URL
	if err != nil {
		return nil, fmt.Errorf("build assignable request: %w", err)
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := client.Do(req) //nolint:gosec // operator-configured stravin-auth URL
	if err != nil {
		return nil, fmt.Errorf("call stravin-auth assignable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("stravin-auth assignable returned HTTP %d", resp.StatusCode)
	}

	var out AssignableResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode assignable response: %w", err)
	}
	if out.Users == nil {
		out.Users = []AssignableUser{}
	}
	if out.Teams == nil {
		out.Teams = []AssignableTeam{}
	}
	return &out, nil
}

// DefaultRepoLabels returns the built-in repository labels available when no custom labels exist yet.
func DefaultRepoLabels() []RepoLabel {
	return []RepoLabel{
		{Name: "accessibility", Color: "#ec4899", Description: "Barrier affecting people with disabilities"},
		{Name: "bug", Color: "#d73a4a", Description: "Something isn't working"},
		{Name: "dependencies", Color: "#6e7681", Description: "Pull requests that update a dependency file"},
		{Name: "documentation", Color: "#0075ca", Description: "Improvements or additions to documentation"},
		{Name: "duplicate", Color: "#cfd3d7", Description: "This issue or pull request already exists"},
		{Name: "enhancement", Color: "#a2eeef", Description: "New feature or request"},
	}
}

// ListAssignable returns write-eligible users and teams for repoID within the caller's tenant.
func (s *Service) ListAssignable(ctx context.Context, repoID string) (*AssignableResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	trimmedRepo := strings.TrimSpace(repoID)
	if trimmedRepo == "" {
		return nil, fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	resolver := s.effectiveAssignableResolver()
	if resolver == nil {
		return &AssignableResponse{
			Users: []AssignableUser{},
			Teams: []AssignableTeam{},
		}, nil
	}
	res, err := resolver.ListAssignable(ctx, tenantID, trimmedRepo, rbac.RoleWrite)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return &AssignableResponse{Users: []AssignableUser{}, Teams: []AssignableTeam{}}, nil
	}
	if res.Users == nil {
		res.Users = []AssignableUser{}
	}
	if res.Teams == nil {
		res.Teams = []AssignableTeam{}
	}
	return res, nil
}

// ListRepoLabels returns available labels for repoID, merging built-in defaults with any custom
// labels already present on pull requests in the repository.
func (s *Service) ListRepoLabels(ctx context.Context, repoID string) ([]RepoLabel, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	trimmedRepo := strings.TrimSpace(repoID)
	if trimmedRepo == "" {
		return nil, fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}

	byKey := make(map[string]RepoLabel)
	for _, def := range DefaultRepoLabels() {
		byKey[strings.ToLower(def.Name)] = def
	}

	prs, err := s.store.ListPullRequests(ctx, tenantID, ListPRFilter{RepoID: trimmedRepo, Limit: 200})
	if err == nil {
		for _, pr := range prs {
			for _, lbl := range pr.Labels {
				key := strings.ToLower(strings.TrimSpace(lbl.Name))
				if key == "" {
					continue
				}
				if _, exists := byKey[key]; !exists {
					byKey[key] = lbl
				}
			}
		}
	}

	out := make([]RepoLabel, 0, len(byKey))
	for _, lbl := range byKey {
		out = append(out, lbl)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func validateHexColor(raw string) (string, bool) {
	c := strings.TrimSpace(raw)
	if len(c) != 7 || c[0] != '#' {
		return "", false
	}
	for i := 1; i < 7; i++ {
		ch := c[i]
		isHex := (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
		if !isHex {
			return "", false
		}
	}
	return strings.ToLower(c), true
}

func validateAndNormalizeLabels(in []RepoLabel) ([]RepoLabel, error) {
	if len(in) > MaxPRLabels {
		return nil, fmt.Errorf("%w: at most %d labels are allowed", ErrInvalidArgument, MaxPRLabels)
	}
	defaults := make(map[string]RepoLabel)
	for _, def := range DefaultRepoLabels() {
		defaults[strings.ToLower(def.Name)] = def
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]RepoLabel, 0, len(in))
	for _, raw := range in {
		name := strings.TrimSpace(raw.Name)
		if name == "" || len(name) > 50 {
			return nil, fmt.Errorf("%w: label name must be 1-50 characters", ErrInvalidArgument)
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		color := strings.TrimSpace(raw.Color)
		desc := strings.TrimSpace(raw.Description)
		if def, isDef := defaults[key]; isDef {
			if color == "" {
				color = def.Color
			}
			if desc == "" {
				desc = def.Description
			}
		}
		if color == "" {
			color = "#6e7681"
		}
		validColor, ok := validateHexColor(color)
		if !ok {
			return nil, fmt.Errorf("%w: invalid label color %q (expected #rrggbb)", ErrInvalidArgument, raw.Color)
		}
		out = append(out, RepoLabel{
			Name:        name,
			Color:       validColor,
			Description: desc,
		})
	}
	return out, nil
}

func validateAndNormalizeReviewers(in []PRReviewer, assignable *AssignableResponse) ([]PRReviewer, error) {
	if len(in) > MaxPRReviewers {
		return nil, fmt.Errorf("%w: at most %d reviewers are allowed", ErrInvalidArgument, MaxPRReviewers)
	}

	var usersByID, usersBySlug map[string]AssignableUser
	var teamsByID, teamsBySlug map[string]AssignableTeam
	if assignable != nil {
		usersByID = make(map[string]AssignableUser, len(assignable.Users))
		usersBySlug = make(map[string]AssignableUser, len(assignable.Users))
		for _, u := range assignable.Users {
			usersByID[u.ID] = u
			usersBySlug[strings.ToLower(u.Username)] = u
		}
		teamsByID = make(map[string]AssignableTeam, len(assignable.Teams))
		teamsBySlug = make(map[string]AssignableTeam, len(assignable.Teams))
		for _, tm := range assignable.Teams {
			teamsByID[tm.ID] = tm
			teamsBySlug[strings.ToLower(tm.Slug)] = tm
			if tm.OrgFullPath != "" {
				teamsBySlug[strings.ToLower(tm.OrgFullPath+"/"+tm.Slug)] = tm
			}
		}
	}

	seen := make(map[string]struct{}, len(in))
	out := make([]PRReviewer, 0, len(in))
	for _, raw := range in {
		kind := ReviewerKind(strings.ToLower(strings.TrimSpace(string(raw.Kind))))
		if kind == "" {
			kind = ReviewerKindUser
		}
		if kind != ReviewerKindUser && kind != ReviewerKindTeam {
			return nil, fmt.Errorf("%w: unsupported reviewer kind %q", ErrInvalidArgument, raw.Kind)
		}
		rid := strings.TrimSpace(raw.ID)
		slug := strings.TrimSpace(raw.Slug)
		if rid == "" && slug == "" {
			return nil, fmt.Errorf("%w: reviewer id or slug is required", ErrInvalidArgument)
		}

		norm := PRReviewer{
			Kind:        kind,
			ID:          rid,
			Slug:        slug,
			DisplayName: strings.TrimSpace(raw.DisplayName),
			AvatarURL:   strings.TrimSpace(raw.AvatarURL),
		}

		if assignable != nil {
			switch kind {
			case ReviewerKindUser:
				u, ok := usersByID[rid]
				if !ok && slug != "" {
					u, ok = usersBySlug[strings.ToLower(slug)]
				}
				if !ok {
					return nil, fmt.Errorf("%w: reviewer %q does not have write access to repository", ErrInvalidArgument, firstNonEmpty(slug, rid))
				}
				norm.ID = u.ID
				norm.Slug = u.Username
				norm.DisplayName = u.DisplayName
				norm.AvatarURL = u.AvatarURL
			case ReviewerKindTeam:
				tm, ok := teamsByID[rid]
				if !ok && slug != "" {
					tm, ok = teamsBySlug[strings.ToLower(slug)]
				}
				if !ok {
					return nil, fmt.Errorf("%w: team reviewer %q does not have write access to repository", ErrInvalidArgument, firstNonEmpty(slug, rid))
				}
				norm.ID = tm.ID
				if tm.OrgFullPath != "" {
					norm.Slug = tm.OrgFullPath + "/" + tm.Slug
				} else {
					norm.Slug = tm.Slug
				}
				norm.DisplayName = tm.Name
				norm.AvatarURL = ""
			}
		}

		dedupKey := string(norm.Kind) + ":" + strings.ToLower(firstNonEmpty(norm.ID, norm.Slug))
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

func validateAndNormalizeAssignees(in []PRAssignee, assignable *AssignableResponse) ([]PRAssignee, error) {
	if len(in) > MaxPRAssignees {
		return nil, fmt.Errorf("%w: at most %d assignees are allowed", ErrInvalidArgument, MaxPRAssignees)
	}

	var usersByID, usersByUsername map[string]AssignableUser
	if assignable != nil {
		usersByID = make(map[string]AssignableUser, len(assignable.Users))
		usersByUsername = make(map[string]AssignableUser, len(assignable.Users))
		for _, u := range assignable.Users {
			usersByID[u.ID] = u
			usersByUsername[strings.ToLower(u.Username)] = u
		}
	}

	seen := make(map[string]struct{}, len(in))
	out := make([]PRAssignee, 0, len(in))
	for _, raw := range in {
		aid := strings.TrimSpace(raw.ID)
		uname := strings.TrimSpace(raw.Username)
		if aid == "" && uname == "" {
			return nil, fmt.Errorf("%w: assignee id or username is required", ErrInvalidArgument)
		}
		norm := PRAssignee{
			ID:          aid,
			Username:    uname,
			DisplayName: strings.TrimSpace(raw.DisplayName),
			AvatarURL:   strings.TrimSpace(raw.AvatarURL),
		}
		if assignable != nil {
			u, ok := usersByID[aid]
			if !ok && uname != "" {
				u, ok = usersByUsername[strings.ToLower(uname)]
			}
			if !ok {
				return nil, fmt.Errorf("%w: assignee %q does not have write access to repository", ErrInvalidArgument, firstNonEmpty(uname, aid))
			}
			norm.ID = u.ID
			norm.Username = u.Username
			norm.DisplayName = u.DisplayName
			norm.AvatarURL = u.AvatarURL
		}
		dedupKey := strings.ToLower(firstNonEmpty(norm.ID, norm.Username))
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}
