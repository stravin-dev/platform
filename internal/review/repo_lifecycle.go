package review

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	maxRepoNameLen        = 100
	maxRepoDescriptionLen = 500
	maxLicenseSPDXLen     = 64
	defaultHTTPSCloneBase = "https://stravin.local"
	defaultSSHCloneBase   = "git@stravin.local"
	maxAuthRespBytes      = 1 << 20
)

// OrgAccessInfo captures the target organization's type and the caller's role in it.
type OrgAccessInfo struct {
	OrgID             string
	OrgSlug           string
	FullPath          string
	AncestorIDs       []string
	IsPersonal        bool
	CallerRole        string // "owner", "admin", "maintainer", "write", "read", or ""
	CallerUsername    string
	CallerDisplayName string
	CallerEmail       string
}

// PrincipalIdentity carries resolved caller username and email from stravin-auth.
type PrincipalIdentity struct {
	Username string
	Email    string
}

// PrincipalResolver is an optional interface implemented by authorizers that can
// look up a principal's username and email from stravin-auth on direct API calls.
type PrincipalResolver interface {
	ResolvePrincipal(ctx context.Context, tenantID, principalID, bearerToken string) (PrincipalIdentity, error)
}

// OrgAuthorizer resolves an organization's metadata and the caller's membership role from stravin-auth.
type OrgAuthorizer interface {
	ResolveOrgAccess(ctx context.Context, tenantID, orgSlug, callerPrincipalID, bearerToken string) (OrgAccessInfo, error)
}

// OrgPathChecker checks whether an organization or redirect alias already exists at fullPath.
type OrgPathChecker interface {
	OrgPathExists(ctx context.Context, tenantID, fullPath, bearerToken string) (bool, error)
}

// InMemoryOrgAuthorizer is a thread-safe in-memory OrgAuthorizer for unit tests.
type InMemoryOrgAuthorizer struct {
	mu   sync.RWMutex
	orgs map[string]inMemOrg // key: tenantID + ":" + orgSlug
}

type inMemOrg struct {
	id         string
	slug       string
	isPersonal bool
	roles      map[string]string // principalID -> role
}

// NewInMemoryOrgAuthorizer creates an empty InMemoryOrgAuthorizer.
func NewInMemoryOrgAuthorizer() *InMemoryOrgAuthorizer {
	return &InMemoryOrgAuthorizer{
		orgs: make(map[string]inMemOrg),
	}
}

// SetOrg registers an organization and its member roles for testing.
func (a *InMemoryOrgAuthorizer) SetOrg(tenantID, orgSlug string, isPersonal bool, roles map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := make(map[string]string, len(roles))
	for k, v := range roles {
		cp[k] = strings.ToLower(strings.TrimSpace(v))
	}
	slug := strings.ToLower(strings.TrimSpace(orgSlug))
	a.orgs[tenantID+":"+slug] = inMemOrg{
		id:         "org_" + slug,
		slug:       slug,
		isPersonal: isPersonal,
		roles:      cp,
	}
}

// ResolveOrgAccess returns the stored organization type and caller's role.
func (a *InMemoryOrgAuthorizer) ResolveOrgAccess(_ context.Context, tenantID, orgSlug, callerPrincipalID, _ string) (OrgAccessInfo, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	slug := strings.ToLower(strings.TrimSpace(orgSlug))
	o, ok := a.orgs[tenantID+":"+slug]
	if !ok {
		return OrgAccessInfo{}, ErrNotFound
	}
	var ancestorIDs []string
	if paths := orgAncestryPaths(slug); len(paths) > 1 {
		for _, parentPath := range paths[:len(paths)-1] {
			if parentOrg, ok := a.orgs[tenantID+":"+parentPath]; ok {
				ancestorIDs = append(ancestorIDs, parentOrg.id)
			}
		}
	}
	return OrgAccessInfo{
		OrgID:       o.id,
		OrgSlug:     o.slug,
		FullPath:    o.slug,
		AncestorIDs: ancestorIDs,
		IsPersonal:  o.isPersonal,
		CallerRole:  o.roles[callerPrincipalID],
	}, nil
}

// OrgPathExists reports whether an organization is registered at fullPath for tenantID.
func (a *InMemoryOrgAuthorizer) OrgPathExists(_ context.Context, tenantID, fullPath, _ string) (bool, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	normalized := strings.ToLower(strings.Trim(strings.TrimSpace(fullPath), "/"))
	_, ok := a.orgs[tenantID+":"+normalized]
	return ok, nil
}

// HTTPOrgAuthorizer resolves organization metadata and caller membership role from stravin-auth over HTTP.
type HTTPOrgAuthorizer struct {
	BaseURL string
	Client  *http.Client
}

// ResolveOrgAccess queries GET /v1/orgs/{org} and GET /v1/orgs/{org}/members on stravin-auth.
func (a *HTTPOrgAuthorizer) ResolveOrgAccess(ctx context.Context, tenantID, orgSlug, callerPrincipalID, bearerToken string) (OrgAccessInfo, error) {
	client := a.Client
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	base := strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	if base == "" {
		return OrgAccessInfo{}, ErrForbidden
	}

	orgURL := base + "/v1/orgs/" + url.PathEscape(orgSlug)
	orgBody, status, err := doAuthGet(ctx, client, orgURL, tenantID, bearerToken)
	if err != nil {
		return OrgAccessInfo{}, err
	}
	if status == http.StatusNotFound {
		return OrgAccessInfo{}, ErrNotFound
	}
	if status == http.StatusUnauthorized {
		return OrgAccessInfo{}, ErrUnauthorized
	}
	if status != http.StatusOK {
		return OrgAccessInfo{}, fmt.Errorf("stravin-auth get org returned status %d", status)
	}

	var orgView struct {
		ID          string   `json:"id"`
		Slug        string   `json:"slug"`
		FullPath    string   `json:"full_path"`
		AncestorIDs []string `json:"ancestor_ids"`
		IsPersonal  bool     `json:"is_personal"`
	}
	if err := json.Unmarshal(orgBody, &orgView); err != nil {
		return OrgAccessInfo{}, fmt.Errorf("decode org view: %w", err)
	}

	membersURL := base + "/v1/orgs/" + url.PathEscape(orgSlug) + "/members"
	memBody, status, err := doAuthGet(ctx, client, membersURL, tenantID, bearerToken)
	if err != nil {
		return OrgAccessInfo{}, err
	}
	if status == http.StatusNotFound {
		return OrgAccessInfo{}, ErrNotFound
	}
	if status == http.StatusUnauthorized {
		return OrgAccessInfo{}, ErrUnauthorized
	}
	if status != http.StatusOK {
		return OrgAccessInfo{}, fmt.Errorf("stravin-auth list org members returned status %d", status)
	}

	var membersResp struct {
		Members []struct {
			PrincipalID string `json:"principal_id"`
			Username    string `json:"username"`
			DisplayName string `json:"display_name"`
			Role        string `json:"role"`
		} `json:"members"`
	}
	if err := json.Unmarshal(memBody, &membersResp); err != nil {
		return OrgAccessInfo{}, fmt.Errorf("decode org members: %w", err)
	}

	var callerRole, callerUsername, callerDisplayName string
	for _, m := range membersResp.Members {
		if m.PrincipalID == callerPrincipalID {
			callerRole = strings.ToLower(strings.TrimSpace(m.Role))
			callerUsername = strings.TrimSpace(m.Username)
			callerDisplayName = strings.TrimSpace(m.DisplayName)
			break
		}
	}
	fullPath := strings.TrimSpace(orgView.FullPath)
	if fullPath == "" {
		fullPath = orgSlug
	}
	return OrgAccessInfo{
		OrgID:             orgView.ID,
		OrgSlug:           orgView.Slug,
		FullPath:          fullPath,
		AncestorIDs:       orgView.AncestorIDs,
		IsPersonal:        orgView.IsPersonal,
		CallerRole:        callerRole,
		CallerUsername:    callerUsername,
		CallerDisplayName: callerDisplayName,
	}, nil
}

// ResolvePrincipal fetches a principal's username and email from GET /v1/auth/principals/{id}.
func (a *HTTPOrgAuthorizer) ResolvePrincipal(ctx context.Context, tenantID, principalID, bearerToken string) (PrincipalIdentity, error) {
	client := a.Client
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	base := strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	if base == "" || strings.TrimSpace(principalID) == "" {
		return PrincipalIdentity{}, ErrNotFound
	}
	principalURL := base + "/v1/auth/principals/" + url.PathEscape(principalID)
	body, status, err := doAuthGet(ctx, client, principalURL, tenantID, bearerToken)
	if err != nil {
		return PrincipalIdentity{}, err
	}
	if status != http.StatusOK {
		return PrincipalIdentity{}, fmt.Errorf("stravin-auth get principal returned status %d", status)
	}
	var p struct {
		Username string `json:"username"`
		Email    string `json:"email"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return PrincipalIdentity{}, fmt.Errorf("decode principal: %w", err)
	}
	return PrincipalIdentity{
		Username: strings.TrimSpace(p.Username),
		Email:    strings.TrimSpace(p.Email),
	}, nil
}

// OrgPathExists queries GET /v1/orgs/resolve?path=... on stravin-auth to check whether an
// organization or redirect alias already occupies fullPath. Fails closed on non-404 errors.
func (a *HTTPOrgAuthorizer) OrgPathExists(ctx context.Context, tenantID, fullPath, bearerToken string) (bool, error) {
	client := a.Client
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	base := strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	if base == "" {
		return false, fmt.Errorf("stravin-auth base URL is not configured")
	}
	resolveURL := base + "/v1/orgs/resolve?path=" + url.QueryEscape(strings.Trim(strings.TrimSpace(fullPath), "/"))
	_, statusCode, err := doAuthGet(ctx, client, resolveURL, tenantID, bearerToken)
	if err != nil {
		return false, err
	}
	if statusCode == http.StatusOK {
		return true, nil
	}
	if statusCode == http.StatusNotFound {
		return false, nil
	}
	return false, fmt.Errorf("stravin-auth resolve org returned status %d", statusCode)
}

func doAuthGet(ctx context.Context, client *http.Client, endpoint, tenantID, bearerToken string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //nolint:gosec // G704: endpoint built from service-configured stravin-auth BaseURL with PathEscape
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := client.Do(req) //nolint:gosec // service-configured stravin-auth BaseURL
	if err != nil {
		return nil, 0, fmt.Errorf("call stravin-auth: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthRespBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("read stravin-auth response: %w", err)
	}
	return body, resp.StatusCode, nil
}

// CreateRepositoryInput carries fields for POST /v1/orgs/{org}/repos.
type CreateRepositoryInput struct {
	Name          string         `json:"name"`
	Description   string         `json:"description,omitempty"`
	Visibility    RepoVisibility `json:"visibility,omitempty"`
	DefaultBranch string         `json:"default_branch,omitempty"`
	LicenseSPDX   string         `json:"license_spdx,omitempty"`
	InitReadme    bool           `json:"init_readme,omitempty"`

	// Trusted caller identity populated from verified internal headers (never JSON body).
	CallerUsername string `json:"-"`
	CallerEmail    string `json:"-"`
}

// CloneURLs carries canonical HTTPS and SSH Git clone endpoints for a repository.
type CloneURLs struct {
	HTTPS string `json:"https"`
	SSH   string `json:"ssh"`
}

// CreateRepositoryResponse returns the created Repository alongside its Git clone URLs.
type CreateRepositoryResponse struct {
	*Repository
	CloneURLs CloneURLs `json:"clone_urls"`
}

// ValidateRepoName validates a repository name: alphanumeric, '-', '_', '.';
// no leading '.', no '..', max 100 chars.
func ValidateRepoName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" || len(name) > maxRepoNameLen {
		return "", fmt.Errorf("%w: repository name must be 1..%d characters", ErrInvalidArgument, maxRepoNameLen)
	}
	if strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return "", fmt.Errorf("%w: repository name %q must not start with '.' or contain '..'", ErrInvalidArgument, raw)
	}
	if !reRepoSlug.MatchString(name) {
		return "", fmt.Errorf("%w: invalid repository name %q", ErrInvalidArgument, raw)
	}
	return name, nil
}

func canCreateRepoInOrg(access OrgAccessInfo) bool {
	if access.IsPersonal {
		return access.CallerRole == "owner"
	}
	switch access.CallerRole {
	case "owner", "admin", "maintainer":
		return true
	default:
		return false
	}
}

func canUpdateRepoInOrg(access OrgAccessInfo) bool {
	if access.IsPersonal {
		return access.CallerRole == "owner"
	}
	return access.CallerRole == "owner" || access.CallerRole == "admin"
}

func canDeleteRepoInOrg(access OrgAccessInfo) bool {
	if access.IsPersonal {
		return access.CallerRole == "owner"
	}
	return access.CallerRole == "owner" || access.CallerRole == "admin"
}

// UpdateRepositoryInput carries partial-update fields for PATCH /v1/orgs/{org}/repos/{repo}.
type UpdateRepositoryInput struct {
	Name          *string         `json:"name,omitempty"`
	Description   *string         `json:"description,omitempty"`
	Visibility    *RepoVisibility `json:"visibility,omitempty"`
	DefaultBranch *string         `json:"default_branch,omitempty"`
	HomepageURL   *string         `json:"homepage_url,omitempty"`
	Topics        *[]string       `json:"topics,omitempty"`
	Settings      map[string]any  `json:"settings,omitempty"`
}

// UpdateRepository applies partial updates (rename, description, visibility, default branch,
// topics, homepage_url, and merged settings JSONB) after verifying caller org authorization.
func (s *Service) UpdateRepository(
	ctx context.Context,
	orgSlug, repoName, callerPrincipalID, bearerToken string,
	in UpdateRepositoryInput,
) (*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgSlug)
	if err != nil {
		return nil, err
	}
	cleanName, err := ValidateRepoName(repoName)
	if err != nil {
		return nil, err
	}
	if s.orgAuthorizer == nil {
		return nil, ErrForbidden
	}
	access, err := s.orgAuthorizer.ResolveOrgAccess(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	if !canUpdateRepoInOrg(access) {
		return nil, ErrForbidden
	}

	existing, err := s.store.GetRepositoryByOwnerName(ctx, tenantID, cleanOrg, cleanName)
	if err != nil {
		return nil, err
	}
	updated := cloneRepository(existing)
	renamed := false
	defaultBranchChanged := false

	if in.Name != nil {
		nextName, nameErr := ValidateRepoName(*in.Name)
		if nameErr != nil {
			return nil, nameErr
		}
		if nextName != cleanName {
			targetFullPath := cleanOrg + "/" + nextName
			if checker, ok := s.orgAuthorizer.(OrgPathChecker); ok {
				exists, checkErr := checker.OrgPathExists(ctx, tenantID, targetFullPath, bearerToken)
				if checkErr != nil {
					return nil, fmt.Errorf("check sub-organization collision for %q: %w", targetFullPath, checkErr)
				}
				if exists {
					return nil, fmt.Errorf("%w: repository name collides with existing sub-organization", ErrConflict)
				}
			}
			updated.Name = nextName
			updated.FullName = targetFullPath
			renamed = true
		}
	}
	if in.Description != nil {
		desc := strings.TrimSpace(*in.Description)
		if utf8.RuneCountInString(desc) > maxRepoDescriptionLen {
			return nil, fmt.Errorf("%w: description exceeds %d characters", ErrInvalidArgument, maxRepoDescriptionLen)
		}
		updated.Description = desc
	}
	if in.Visibility != nil {
		vis, visErr := normalizeRepoVisibility(*in.Visibility)
		if visErr != nil {
			return nil, visErr
		}
		updated.Visibility = vis
	}
	if in.DefaultBranch != nil {
		branch := NormalizeBranch(*in.DefaultBranch)
		if branch == "" {
			return nil, fmt.Errorf("%w: default_branch must not be empty", ErrInvalidArgument)
		}
		if _, refErr := ValidateRefName(branch); refErr != nil {
			return nil, refErr
		}
		if branch != existing.DefaultBranch {
			defaultBranchChanged = true
		}
		updated.DefaultBranch = branch
	}
	if in.HomepageURL != nil {
		updated.HomepageURL = strings.TrimSpace(*in.HomepageURL)
	}
	if in.Topics != nil {
		topics := make([]string, 0, len(*in.Topics))
		for _, t := range *in.Topics {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				topics = append(topics, trimmed)
			}
		}
		updated.Topics = topics
	}
	if in.Settings != nil {
		merged := cloneSettingsMap(updated.Settings)
		if merged == nil {
			merged = make(map[string]any, len(in.Settings))
		}
		for k, v := range in.Settings {
			merged[k] = v
		}
		updated.Settings = cloneSettingsMap(merged)
	}
	var renameImpact, defaultBranchImpact *RulesetImpactResponse
	if renamed {
		var impErr error
		renameImpact, impErr = s.checkRulesetImpact(ctx, RulesetImpactRequest{
			TenantID:     tenantID,
			RepoID:       existing.ID,
			OrgPath:      cleanOrg,
			MutationKind: PolicyMutationRepoRename,
			ActorID:      callerPrincipalID,
			OldFullName:  existing.FullName,
			NewFullName:  updated.FullName,
		})
		if impErr != nil {
			return nil, impErr
		}
	}
	if defaultBranchChanged {
		var impErr error
		defaultBranchImpact, impErr = s.checkRulesetImpact(ctx, RulesetImpactRequest{
			TenantID:         tenantID,
			RepoID:           existing.ID,
			OrgPath:          cleanOrg,
			MutationKind:     PolicyMutationDefaultBranchChange,
			ActorID:          callerPrincipalID,
			OldFullName:      existing.FullName,
			NewFullName:      updated.FullName,
			OldDefaultBranch: existing.DefaultBranch,
			NewDefaultBranch: updated.DefaultBranch,
		})
		if impErr != nil {
			return nil, impErr
		}
	}

	updated.UpdatedAt = s.now().UTC()

	if err := s.store.UpdateRepository(ctx, tenantID, cleanOrg, cleanName, updated); err != nil {
		return nil, err
	}
	if renamed && s.routeMap != nil {
		coreTenant, coreRepo := updated.CoreKeys()
		if routeErr := s.routeMap.PublishRepoRoute(ctx, updated.FullName, coreTenant, coreRepo); routeErr != nil {
			return nil, fmt.Errorf("publish renamed repository route map: %w", routeErr)
		}
		_ = s.routeMap.DeleteRepoRoute(ctx, cleanOrg+"/"+cleanName)
	}
	if renamed {
		s.recordPolicyMutationAudit(ctx, PolicyMutationAuditEvent{
			EventID:          fmt.Sprintf("review:%s:%s:%s:%d", PolicyMutationRepoRename, tenantID, existing.ID, updated.UpdatedAt.UnixNano()),
			TenantID:         tenantID,
			RepoID:           existing.ID,
			OrgPath:          cleanOrg,
			MutationKind:     PolicyMutationRepoRename,
			ActorID:          callerPrincipalID,
			BeforeRulesetIDs: renameImpact.BeforeRulesetIDs,
			AfterRulesetIDs:  renameImpact.AfterRulesetIDs,
			Metadata: map[string]any{
				"old_full_name": existing.FullName,
				"new_full_name": updated.FullName,
			},
			OccurredAt: updated.UpdatedAt,
		})
	}
	if defaultBranchChanged {
		s.recordPolicyMutationAudit(ctx, PolicyMutationAuditEvent{
			EventID:          fmt.Sprintf("review:%s:%s:%s:%d", PolicyMutationDefaultBranchChange, tenantID, existing.ID, updated.UpdatedAt.UnixNano()),
			TenantID:         tenantID,
			RepoID:           existing.ID,
			OrgPath:          cleanOrg,
			MutationKind:     PolicyMutationDefaultBranchChange,
			ActorID:          callerPrincipalID,
			BeforeRulesetIDs: defaultBranchImpact.BeforeRulesetIDs,
			AfterRulesetIDs:  defaultBranchImpact.AfterRulesetIDs,
			Metadata: map[string]any{
				"old_default_branch": existing.DefaultBranch,
				"new_default_branch": updated.DefaultBranch,
			},
			OccurredAt: updated.UpdatedAt,
		})
	}
	return s.store.GetRepositoryByOwnerName(ctx, tenantID, cleanOrg, updated.Name)
}

// MoveRepositoryInput carries fields for POST /v1/orgs/{org}/repos/{repo}/move.
type MoveRepositoryInput struct {
	DestinationOrg string `json:"destination_org"`
}

// MoveRepository transfers a repository to another organization after verifying caller admin/owner
// authority on both source and destination orgs and checking Gate ruleset impact (ADR-0007 §1.3).
func (s *Service) MoveRepository(
	ctx context.Context,
	orgSlug, repoName, callerPrincipalID, bearerToken string,
	in MoveRepositoryInput,
) (*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanSrcOrg, err := ValidateOrgPath(orgSlug)
	if err != nil {
		return nil, err
	}
	cleanName, err := ValidateRepoName(repoName)
	if err != nil {
		return nil, err
	}
	cleanDstOrg, err := ValidateOrgPath(in.DestinationOrg)
	if err != nil {
		return nil, err
	}
	if s.orgAuthorizer == nil {
		return nil, ErrForbidden
	}

	srcAccess, err := s.orgAuthorizer.ResolveOrgAccess(ctx, tenantID, cleanSrcOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	if !canUpdateRepoInOrg(srcAccess) {
		return nil, ErrForbidden
	}
	dstAccess, err := s.orgAuthorizer.ResolveOrgAccess(ctx, tenantID, cleanDstOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	if !canUpdateRepoInOrg(dstAccess) {
		return nil, ErrForbidden
	}

	existing, err := s.store.GetRepositoryByOwnerName(ctx, tenantID, cleanSrcOrg, cleanName)
	if err != nil {
		return nil, err
	}
	if cleanSrcOrg == cleanDstOrg {
		return cloneRepository(existing), nil
	}

	targetFullPath := cleanDstOrg + "/" + cleanName
	if checker, ok := s.orgAuthorizer.(OrgPathChecker); ok {
		exists, checkErr := checker.OrgPathExists(ctx, tenantID, targetFullPath, bearerToken)
		if checkErr != nil {
			return nil, fmt.Errorf("check sub-organization collision for %q: %w", targetFullPath, checkErr)
		}
		if exists {
			return nil, fmt.Errorf("%w: destination path collides with existing sub-organization", ErrConflict)
		}
	}

	moveImpact, err := s.checkRulesetImpact(ctx, RulesetImpactRequest{
		TenantID:     tenantID,
		RepoID:       existing.ID,
		OrgPath:      cleanSrcOrg,
		MutationKind: PolicyMutationRepoMove,
		ActorID:      callerPrincipalID,
		OldFullName:  existing.FullName,
		NewFullName:  targetFullPath,
		OldOrgPath:   cleanSrcOrg,
		NewOrgPath:   cleanDstOrg,
	})
	if err != nil {
		return nil, err
	}

	updated := cloneRepository(existing)
	updated.OwnerSlug = cleanDstOrg
	updated.FullName = targetFullPath
	if dstAccess.IsPersonal {
		updated.OwnerType = RepoOwnerTypeUser
	} else {
		updated.OwnerType = RepoOwnerTypeOrg
	}
	updated.UpdatedAt = s.now().UTC()

	if err := s.store.UpdateRepository(ctx, tenantID, cleanSrcOrg, cleanName, updated); err != nil {
		return nil, err
	}
	if s.routeMap != nil {
		coreTenant, coreRepo := updated.CoreKeys()
		if routeErr := s.routeMap.PublishRepoRoute(ctx, updated.FullName, coreTenant, coreRepo); routeErr != nil {
			return nil, fmt.Errorf("publish moved repository route map: %w", routeErr)
		}
		_ = s.routeMap.DeleteRepoRoute(ctx, existing.FullName)
	}
	s.recordPolicyMutationAudit(ctx, PolicyMutationAuditEvent{
		EventID:          fmt.Sprintf("review:%s:%s:%s:%d", PolicyMutationRepoMove, tenantID, existing.ID, updated.UpdatedAt.UnixNano()),
		TenantID:         tenantID,
		RepoID:           existing.ID,
		OrgPath:          cleanDstOrg,
		MutationKind:     PolicyMutationRepoMove,
		ActorID:          callerPrincipalID,
		BeforeRulesetIDs: moveImpact.BeforeRulesetIDs,
		AfterRulesetIDs:  moveImpact.AfterRulesetIDs,
		Metadata: map[string]any{
			"old_org_path":  cleanSrcOrg,
			"new_org_path":  cleanDstOrg,
			"old_full_name": existing.FullName,
			"new_full_name": updated.FullName,
		},
		OccurredAt: updated.UpdatedAt,
	})
	return s.store.GetRepositoryByOwnerName(ctx, tenantID, cleanDstOrg, cleanName)
}

// CreateRepository creates a new repository under a personal or multi-member organization
// after verifying caller authorization against stravin-auth.
func (s *Service) CreateRepository(
	ctx context.Context,
	orgSlug, callerPrincipalID, bearerToken string,
	in CreateRepositoryInput,
) (*CreateRepositoryResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgSlug)
	if err != nil {
		return nil, err
	}
	cleanName, err := ValidateRepoName(in.Name)
	if err != nil {
		return nil, err
	}
	vis, err := normalizeRepoVisibility(in.Visibility)
	if err != nil {
		return nil, err
	}
	desc := strings.TrimSpace(in.Description)
	if utf8.RuneCountInString(desc) > maxRepoDescriptionLen {
		return nil, fmt.Errorf("%w: description exceeds %d characters", ErrInvalidArgument, maxRepoDescriptionLen)
	}
	licenseSPDX := strings.TrimSpace(in.LicenseSPDX)
	if utf8.RuneCountInString(licenseSPDX) > maxLicenseSPDXLen {
		return nil, fmt.Errorf("%w: license_spdx exceeds %d characters", ErrInvalidArgument, maxLicenseSPDXLen)
	}
	defaultBranch := strings.TrimSpace(in.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if _, err := ValidateRefName(defaultBranch); err != nil {
		return nil, err
	}

	if s.orgAuthorizer == nil {
		return nil, ErrForbidden
	}
	access, err := s.orgAuthorizer.ResolveOrgAccess(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	if !canCreateRepoInOrg(access) {
		return nil, ErrForbidden
	}

	targetFullPath := cleanOrg + "/" + cleanName
	if checker, ok := s.orgAuthorizer.(OrgPathChecker); ok {
		exists, checkErr := checker.OrgPathExists(ctx, tenantID, targetFullPath, bearerToken)
		if checkErr != nil {
			return nil, fmt.Errorf("check sub-organization collision for %q: %w", targetFullPath, checkErr)
		}
		if exists {
			return nil, fmt.Errorf("%w: repository name collides with existing sub-organization", ErrConflict)
		}
	}

	ownerType := RepoOwnerTypeOrg
	if access.IsPersonal {
		ownerType = RepoOwnerTypeUser
	}

	repoID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	repo := &Repository{
		ID:            repoID,
		TenantID:      tenantID,
		OwnerType:     ownerType,
		OwnerSlug:     cleanOrg,
		Name:          cleanName,
		FullName:      cleanOrg + "/" + cleanName,
		CoreTenantID:  tenantID,
		CoreRepoID:    repoID,
		Description:   desc,
		Topics:        []string{},
		LicenseSPDX:   licenseSPDX,
		Visibility:    vis,
		DefaultBranch: defaultBranch,
		Languages:     map[string]int64{},
		CIStatus:      RepoCIStatusNone,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.CreateRepository(ctx, repo); err != nil {
		return nil, err
	}
	if c, cErr := otel.Meter("stravin-review").Int64Counter("stravin_review_repos_created_total"); cErr == nil {
		c.Add(ctx, 1, metric.WithAttributes(attribute.String("visibility", string(vis))))
	}
	coreTenant, coreRepo := repo.CoreKeys()
	if (in.InitReadme || licenseSPDX != "") && s.gitData != nil {
		initFiles := buildInitRepoFiles(cleanName, desc, licenseSPDX, in.InitReadme)
		if (strings.TrimSpace(in.CallerUsername) == "" || strings.TrimSpace(in.CallerEmail) == "") && s.orgAuthorizer != nil {
			if resolver, ok := s.orgAuthorizer.(PrincipalResolver); ok {
				if resolved, resErr := resolver.ResolvePrincipal(ctx, tenantID, callerPrincipalID, bearerToken); resErr == nil {
					if access.CallerUsername == "" {
						access.CallerUsername = resolved.Username
					}
					if access.CallerEmail == "" {
						access.CallerEmail = resolved.Email
					}
				}
			}
		}
		authorName, authorEmail := initAuthorIdentity(access, cleanOrg, in.CallerUsername, in.CallerEmail)
		coreCtx := tenant.WithTenant(ctx, coreTenant)
		_, initErr := s.gitData.InitRepo(coreCtx, &InitRepoRequest{
			TenantID:      coreTenant,
			RepoID:        coreRepo,
			DefaultBranch: defaultBranch,
			AuthorName:    authorName,
			AuthorEmail:   authorEmail,
			CommitMessage: "Initial commit",
			Files:         initFiles,
		})
		if initErr != nil && status.Code(initErr) != codes.AlreadyExists {
			_ = s.store.DeleteRepository(ctx, tenantID, cleanOrg, cleanName)
			return nil, fmt.Errorf("initialize repository in core: %w", initErr)
		}
	}
	if s.routeMap != nil {
		if routeErr := s.routeMap.PublishRepoRoute(ctx, repo.FullName, coreTenant, coreRepo); routeErr != nil {
			_ = s.store.DeleteRepository(ctx, tenantID, cleanOrg, cleanName)
			return nil, fmt.Errorf("publish repository route map: %w", routeErr)
		}
	}
	created, err := s.store.GetRepositoryByOwnerName(ctx, tenantID, cleanOrg, cleanName)
	if err != nil {
		return nil, err
	}
	return &CreateRepositoryResponse{
		Repository: created,
		CloneURLs: CloneURLs{
			HTTPS: s.httpsCloneBase + "/" + created.FullName + ".git",
			SSH:   s.sshCloneBase + ":" + created.FullName + ".git",
		},
	}, nil
}

func buildInitRepoFiles(repoName, description, licenseSPDX string, initReadme bool) []InitFile {
	var files []InitFile
	if initReadme {
		readme := "# " + repoName + "\n"
		if description != "" {
			readme += "\n" + description + "\n"
		}
		files = append(files, InitFile{
			Path:    "README.md",
			Content: []byte(readme),
		})
	}
	if licenseSPDX != "" {
		files = append(files, InitFile{
			Path:    "LICENSE",
			Content: []byte(fmt.Sprintf("SPDX-License-Identifier: %s\n", licenseSPDX)),
		})
	}
	return files
}

func initAuthorIdentity(access OrgAccessInfo, orgSlug, callerUsername, callerEmail string) (name, email string) {
	displayName := strings.TrimSpace(access.CallerDisplayName)
	username := firstNonEmpty(callerUsername, access.CallerUsername)
	email = firstNonEmpty(callerEmail, access.CallerEmail)

	switch {
	case displayName != "":
		name = displayName
	case username != "":
		name = username
	case access.IsPersonal && orgSlug != "":
		name = orgSlug
	default:
		name = "Stravin"
	}

	if email == "" {
		localPart := "stravin"
		switch {
		case username != "":
			localPart = username
		case access.IsPersonal && orgSlug != "":
			localPart = orgSlug
		}
		email = localPart + "@users.noreply.stravin.local"
	}
	return name, email
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// DeleteRepository deletes a single repository after verifying caller holds owner/admin permission.
func (s *Service) DeleteRepository(ctx context.Context, orgSlug, repoName, callerPrincipalID, bearerToken string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgSlug)
	if err != nil {
		return err
	}
	cleanName, err := ValidateRepoName(repoName)
	if err != nil {
		return err
	}
	if s.orgAuthorizer == nil {
		return ErrForbidden
	}
	access, err := s.orgAuthorizer.ResolveOrgAccess(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return err
	}
	if !canDeleteRepoInOrg(access) {
		return ErrForbidden
	}
	if err := s.store.DeleteRepository(ctx, tenantID, cleanOrg, cleanName); err != nil {
		return err
	}
	if s.routeMap != nil {
		_ = s.routeMap.DeleteRepoRoute(ctx, cleanOrg+"/"+cleanName)
	}
	return nil
}

// ValidateOrgPath validates a single-segment org slug or bounded nested org path (e.g. "acme/eng/payments").
func ValidateOrgPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" || strings.Contains(trimmed, "\\") {
		return "", fmt.Errorf("%w: invalid org %q", ErrInvalidArgument, raw)
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) > 5 {
		return "", fmt.Errorf("%w: org path %q exceeds maximum nesting depth", ErrInvalidArgument, raw)
	}
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "-" {
			return "", fmt.Errorf("%w: reserved org segment %q", ErrInvalidArgument, p)
		}
		seg, err := validateSlugPart("org", p)
		if err != nil {
			return "", err
		}
		clean = append(clean, seg)
	}
	return strings.Join(clean, "/"), nil
}

// CascadeDeleteOrgRepos atomically deletes all repositories owned by orgSlug (or nested org full_path) within tenantID.
func (s *Service) CascadeDeleteOrgRepos(ctx context.Context, tenantID, orgSlug string) (int, error) {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		var err error
		tid, err = tenant.FromContext(ctx)
		if err != nil {
			return 0, err
		}
	}
	cleanOrg, err := ValidateOrgPath(orgSlug)
	if err != nil {
		return 0, err
	}
	if s.routeMap != nil {
		if repos, listErr := s.store.ListRepositories(ctx, tid, ListReposFilter{OwnerSlug: cleanOrg}); listErr == nil {
			for _, r := range repos {
				_ = s.routeMap.DeleteRepoRoute(ctx, r.FullName)
			}
		}
	}
	return s.store.DeleteRepositoriesByOrg(ctx, tid, cleanOrg)
}

// MoveOrgRepos updates repository owner_slug/full_name prefixes after an org move/rename
// and republishes Valkey route:repo:{full_path} entries pointing to the same immutable Core keys.
func (s *Service) MoveOrgRepos(ctx context.Context, tenantID, oldOrgPath, newOrgPath string) (int, error) {
	return s.MoveOrgReposWithActor(ctx, tenantID, oldOrgPath, newOrgPath, "")
}

// MoveOrgReposWithActor checks Gate ruleset impact (ADR-0007 §1.3), updates repository owner_slug/full_name
// prefixes after an org move, republishes route map entries, and records a Phase 3 audit hook event.
func (s *Service) MoveOrgReposWithActor(ctx context.Context, tenantID, oldOrgPath, newOrgPath, actorID string) (int, error) {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		var err error
		tid, err = tenant.FromContext(ctx)
		if err != nil {
			return 0, err
		}
	}
	cleanOld, err := ValidateOrgPath(oldOrgPath)
	if err != nil {
		return 0, err
	}
	cleanNew, err := ValidateOrgPath(newOrgPath)
	if err != nil {
		return 0, err
	}
	impactResp, err := s.checkRulesetImpact(ctx, RulesetImpactRequest{
		TenantID:     tid,
		OrgPath:      cleanOld,
		MutationKind: PolicyMutationOrgMove,
		ActorID:      strings.TrimSpace(actorID),
		OldOrgPath:   cleanOld,
		NewOrgPath:   cleanNew,
	})
	if err != nil {
		return 0, err
	}
	moved, err := s.store.MoveRepositoriesByOrg(ctx, tid, cleanOld, cleanNew)
	if err != nil {
		return 0, err
	}
	if s.routeMap != nil {
		for _, r := range moved {
			coreTenant, coreRepo := r.CoreKeys()
			if err := s.routeMap.PublishRepoRoute(ctx, r.FullName, coreTenant, coreRepo); err != nil {
				return len(moved), fmt.Errorf("publish moved repo route %s: %w", r.FullName, err)
			}
		}
	}
	now := s.now().UTC()
	s.recordPolicyMutationAudit(ctx, PolicyMutationAuditEvent{
		EventID:          fmt.Sprintf("review:%s:%s:%s:%d", PolicyMutationOrgMove, tid, cleanOld, now.UnixNano()),
		TenantID:         tid,
		OrgPath:          cleanNew,
		MutationKind:     PolicyMutationOrgMove,
		ActorID:          strings.TrimSpace(actorID),
		BeforeRulesetIDs: impactResp.BeforeRulesetIDs,
		AfterRulesetIDs:  impactResp.AfterRulesetIDs,
		Metadata: map[string]any{
			"old_org_path": cleanOld,
			"new_org_path": cleanNew,
			"moved_count":  len(moved),
		},
		OccurredAt: now,
	})
	return len(moved), nil
}
