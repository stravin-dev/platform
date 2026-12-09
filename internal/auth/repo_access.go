package auth

import (
	"context"
	"fmt"
	"strings"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

func validateRepoTargetID(raw string) (string, error) {
	repoID := strings.TrimSpace(raw)
	if repoID == "" {
		return "", fmt.Errorf("%w: repo_id is required", ErrInvalidInput)
	}
	if repoID == OrgWildcardRepo || strings.Contains(repoID, "*") {
		return "", fmt.Errorf("%w: wildcard repo_id is not allowed", ErrInvalidInput)
	}
	return repoID, nil
}

func (s *Service) requireRepoAdmin(ctx context.Context, callerPrincipalID, repoID string) (Role, error) {
	if strings.TrimSpace(callerPrincipalID) == "" {
		return RoleNone, ErrUnauthorized
	}
	allowed, effective, err := s.CheckPermission(ctx, callerPrincipalID, repoID, RoleAdmin)
	if err != nil {
		return RoleNone, err
	}
	if !allowed {
		return RoleNone, ErrForbidden
	}
	return effective, nil
}

// --- Repository Deploy Keys (platform#477) ---

// RegisterDeployKey validates a real OpenSSH public key, computes its SHA-256 fingerprint,
// enforces repo admin+ RBAC, and persists it scoped to repoID.
func (s *Service) RegisterDeployKey(ctx context.Context, callerPrincipalID, repoID, title, publicKey string, readOnly bool) (DeployKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return DeployKey{}, err
	}
	cleanRepoID, err := validateRepoTargetID(repoID)
	if err != nil {
		return DeployKey{}, err
	}
	if _, err := s.requireRepoAdmin(ctx, callerPrincipalID, cleanRepoID); err != nil {
		return DeployKey{}, err
	}
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		return DeployKey{}, fmt.Errorf("%w: deploy key title is required", ErrInvalidInput)
	}
	parsed, err := ParseSSHPublicKey(publicKey)
	if err != nil {
		return DeployKey{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return DeployKey{}, err
	}
	key := DeployKey{
		ID:                "dk_" + rawID,
		TenantID:          tenantID,
		RepoID:            cleanRepoID,
		Title:             cleanTitle,
		Algorithm:         parsed.Algorithm,
		Fingerprint:       parsed.Fingerprint,
		PublicKeyMaterial: parsed.Normalized,
		ReadOnly:          readOnly,
		CreatedBy:         strings.TrimSpace(callerPrincipalID),
		CreatedAt:         s.now().UTC(),
	}
	if err := s.store.CreateDeployKey(ctx, key); err != nil {
		return DeployKey{}, err
	}
	return key, nil
}

// ListDeployKeys returns all deploy keys registered for repoID (requires repo admin+).
func (s *Service) ListDeployKeys(ctx context.Context, callerPrincipalID, repoID string) ([]DeployKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	cleanRepoID, err := validateRepoTargetID(repoID)
	if err != nil {
		return nil, err
	}
	if _, err := s.requireRepoAdmin(ctx, callerPrincipalID, cleanRepoID); err != nil {
		return nil, err
	}
	keys, err := s.store.ListDeployKeys(ctx, tenantID, cleanRepoID)
	if err != nil {
		return nil, err
	}
	if keys == nil {
		keys = []DeployKey{}
	}
	return keys, nil
}

// DeleteDeployKey removes a deploy key scoped to repoID (requires repo admin+).
func (s *Service) DeleteDeployKey(ctx context.Context, callerPrincipalID, repoID, keyID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	cleanRepoID, err := validateRepoTargetID(repoID)
	if err != nil {
		return err
	}
	if _, err := s.requireRepoAdmin(ctx, callerPrincipalID, cleanRepoID); err != nil {
		return err
	}
	trimmedID := strings.TrimSpace(keyID)
	if trimmedID == "" {
		return fmt.Errorf("%w: deploy key id is required", ErrInvalidInput)
	}
	return s.store.DeleteDeployKey(ctx, tenantID, cleanRepoID, trimmedID)
}

// --- Repository Collaborators & Team RBAC Bindings (platform#478) ---

// ListRepoCollaborators lists all direct user role bindings and team repo role bindings
// on repoID (requires repo admin+).
func (s *Service) ListRepoCollaborators(ctx context.Context, callerPrincipalID, repoID string) ([]RepoCollaboratorBinding, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	cleanRepoID, err := validateRepoTargetID(repoID)
	if err != nil {
		return nil, err
	}
	if _, err := s.requireRepoAdmin(ctx, callerPrincipalID, cleanRepoID); err != nil {
		return nil, err
	}

	userBindings, err := s.store.ListRoleBindingsByRepo(ctx, tenantID, cleanRepoID)
	if err != nil {
		return nil, err
	}
	teamBindings, err := s.store.ListTeamRoleBindingsByRepo(ctx, tenantID, cleanRepoID)
	if err != nil {
		return nil, err
	}

	out := make([]RepoCollaboratorBinding, 0, len(userBindings)+len(teamBindings))
	for _, b := range userBindings {
		entry := RepoCollaboratorBinding{
			ID:          b.ID,
			Kind:        "user",
			RepoID:      b.RepoID,
			Role:        b.Role,
			PrincipalID: b.PrincipalID,
			CreatedAt:   b.CreatedAt,
		}
		if p, pErr := s.store.GetPrincipalByID(ctx, tenantID, b.PrincipalID); pErr == nil {
			entry.Username = p.Username
		}
		if prof, profErr := s.store.GetUserProfile(ctx, tenantID, b.PrincipalID); profErr == nil {
			entry.DisplayName = prof.DisplayName
		}
		out = append(out, entry)
	}
	for _, b := range teamBindings {
		entry := RepoCollaboratorBinding{
			ID:        b.ID,
			Kind:      "team",
			RepoID:    b.TargetID,
			Role:      b.Role,
			TeamID:    b.TeamID,
			CreatedAt: b.CreatedAt,
		}
		if team, tErr := s.store.GetOrgTeamByID(ctx, tenantID, b.TeamID); tErr == nil {
			entry.TeamSlug = team.Slug
			entry.TeamName = team.Name
			entry.OrgID = team.OrgID
		}
		out = append(out, entry)
	}
	return out, nil
}

// UpsertRepoCollaborator grants or updates a direct user or team RBAC binding on repoID.
// Enforces repo admin+ RBAC and prevents privilege escalation above the caller's effective role.
func (s *Service) UpsertRepoCollaborator(ctx context.Context, callerPrincipalID, repoID, kind, handle string, role Role) (RepoCollaboratorBinding, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return RepoCollaboratorBinding{}, err
	}
	cleanRepoID, err := validateRepoTargetID(repoID)
	if err != nil {
		return RepoCollaboratorBinding{}, err
	}
	parsedRole, err := ParseRole(string(role))
	if err != nil {
		return RepoCollaboratorBinding{}, err
	}
	callerRole, err := s.requireRepoAdmin(ctx, callerPrincipalID, cleanRepoID)
	if err != nil {
		return RepoCollaboratorBinding{}, err
	}
	if !callerRole.Satisfies(parsedRole) {
		return RepoCollaboratorBinding{}, ErrForbidden
	}

	cleanHandle := strings.TrimSpace(handle)
	if cleanHandle == "" {
		return RepoCollaboratorBinding{}, fmt.Errorf("%w: collaborator handle is required", ErrInvalidInput)
	}

	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "user":
		p, err := s.resolvePrincipalByHandle(ctx, tenantID, cleanHandle)
		if err != nil {
			return RepoCollaboratorBinding{}, err
		}
		if !p.Active {
			return RepoCollaboratorBinding{}, ErrPrincipalInactive
		}
		rawID, err := id.NewID()
		if err != nil {
			return RepoCollaboratorBinding{}, err
		}
		binding := RoleBinding{
			ID:          "rb_" + rawID,
			TenantID:    tenantID,
			PrincipalID: p.ID,
			RepoID:      cleanRepoID,
			Role:        parsedRole,
			CreatedAt:   s.now().UTC(),
		}
		if err := s.store.UpsertRoleBinding(ctx, binding); err != nil {
			return RepoCollaboratorBinding{}, err
		}
		_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
			"principal_id": binding.PrincipalID,
			"repo_id":      binding.RepoID,
			"role":         binding.Role,
		})
		entry := RepoCollaboratorBinding{
			ID:          binding.ID,
			Kind:        "user",
			RepoID:      binding.RepoID,
			Role:        binding.Role,
			PrincipalID: p.ID,
			Username:    p.Username,
			CreatedAt:   binding.CreatedAt,
		}
		if prof, profErr := s.store.GetUserProfile(ctx, tenantID, p.ID); profErr == nil {
			entry.DisplayName = prof.DisplayName
		}
		return entry, nil

	case "team":
		team, canonicalRepoID, err := s.resolveTeamForRepo(ctx, tenantID, cleanRepoID, cleanHandle)
		if err != nil {
			return RepoCollaboratorBinding{}, err
		}
		rawID, err := id.NewID()
		if err != nil {
			return RepoCollaboratorBinding{}, err
		}
		b := TeamRoleBinding{
			ID:         "trb_" + rawID,
			TenantID:   tenantID,
			TeamID:     team.ID,
			TargetType: TeamTargetTypeRepo,
			TargetID:   canonicalRepoID,
			Role:       parsedRole,
			CreatedAt:  s.now().UTC(),
		}
		if err := s.store.UpsertTeamRoleBinding(ctx, b); err != nil {
			return RepoCollaboratorBinding{}, err
		}
		_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
			"org_id":      team.OrgID,
			"team_id":     team.ID,
			"binding_id":  b.ID,
			"target_type": b.TargetType,
			"target_id":   b.TargetID,
			"role":        b.Role,
		})
		return RepoCollaboratorBinding{
			ID:        b.ID,
			Kind:      "team",
			RepoID:    b.TargetID,
			Role:      b.Role,
			TeamID:    team.ID,
			TeamSlug:  team.Slug,
			TeamName:  team.Name,
			OrgID:     team.OrgID,
			CreatedAt: b.CreatedAt,
		}, nil

	default:
		return RepoCollaboratorBinding{}, fmt.Errorf("%w: collaborator kind must be user or team", ErrInvalidInput)
	}
}

// DeleteRepoCollaborator revokes a direct user or team RBAC binding on repoID (requires repo admin+).
func (s *Service) DeleteRepoCollaborator(ctx context.Context, callerPrincipalID, repoID, kind, handle string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	cleanRepoID, err := validateRepoTargetID(repoID)
	if err != nil {
		return err
	}
	if _, err := s.requireRepoAdmin(ctx, callerPrincipalID, cleanRepoID); err != nil {
		return err
	}
	cleanHandle := strings.TrimSpace(handle)
	if cleanHandle == "" {
		return fmt.Errorf("%w: collaborator handle is required", ErrInvalidInput)
	}

	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "user":
		p, err := s.resolvePrincipalByHandle(ctx, tenantID, cleanHandle)
		if err != nil {
			return err
		}
		bindings, err := s.store.ListRoleBindingsByRepo(ctx, tenantID, cleanRepoID)
		if err != nil {
			return err
		}
		targetRepoID := cleanRepoID
		found := false
		for _, b := range bindings {
			if b.PrincipalID == p.ID {
				targetRepoID = b.RepoID
				found = true
				break
			}
		}
		if !found {
			return ErrNotFound
		}
		if err := s.store.DeleteRoleBinding(ctx, tenantID, p.ID, targetRepoID); err != nil {
			return err
		}
		_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
			"principal_id": p.ID,
			"repo_id":      targetRepoID,
			"role":         "",
		})
		return nil

	case "team":
		team, _, err := s.resolveTeamForRepo(ctx, tenantID, cleanRepoID, cleanHandle)
		if err != nil {
			return err
		}
		bindings, err := s.store.ListTeamRoleBindingsByRepo(ctx, tenantID, cleanRepoID)
		if err != nil {
			return err
		}
		var bindingID string
		for _, b := range bindings {
			if b.TeamID == team.ID {
				bindingID = b.ID
				break
			}
		}
		if bindingID == "" {
			return ErrNotFound
		}
		if err := s.store.DeleteTeamRoleBinding(ctx, tenantID, team.ID, bindingID); err != nil {
			return err
		}
		_ = s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
			"org_id":     team.OrgID,
			"team_id":    team.ID,
			"binding_id": bindingID,
			"role":       "",
		})
		return nil

	default:
		return fmt.Errorf("%w: collaborator kind must be user or team", ErrInvalidInput)
	}
}

func (s *Service) resolvePrincipalByHandle(ctx context.Context, tenantID, handle string) (Principal, error) {
	if p, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.ToLower(handle)); err == nil {
		return p, nil
	}
	return s.store.GetPrincipalByID(ctx, tenantID, handle)
}

func (s *Service) resolveTeamForRepo(ctx context.Context, tenantID, repoID, handle string) (OrgTeam, string, error) {
	orgPath, repoName, err := parseTeamRepoTarget(repoID)
	if err != nil {
		return OrgTeam{}, "", err
	}
	targetOrg, err := s.resolveOrganization(ctx, tenantID, orgPath)
	if err != nil {
		return OrgTeam{}, "", err
	}
	canonicalRepoID := orgFullPath(targetOrg) + "/" + repoName

	if team, err := s.store.GetOrgTeamByID(ctx, tenantID, handle); err == nil {
		if !isOrgWithinHierarchy(targetOrg, team.OrgID) {
			return OrgTeam{}, "", ErrForbidden
		}
		return team, canonicalRepoID, nil
	}

	teamOrg := targetOrg
	teamSlug := strings.ToLower(strings.TrimPrefix(handle, "@"))
	if refOrgPath, refSlug, ok := parseTeamSlugRef(handle); ok {
		resolvedOrg, err := s.resolveOrganization(ctx, tenantID, refOrgPath)
		if err != nil {
			return OrgTeam{}, "", err
		}
		teamOrg = resolvedOrg
		teamSlug = refSlug
	}
	team, err := s.store.GetOrgTeamBySlug(ctx, tenantID, teamOrg.ID, teamSlug)
	if err != nil {
		return OrgTeam{}, "", err
	}
	if !isOrgWithinHierarchy(targetOrg, team.OrgID) {
		return OrgTeam{}, "", ErrForbidden
	}
	return team, canonicalRepoID, nil
}
