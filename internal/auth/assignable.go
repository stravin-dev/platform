package auth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"stravin.dev/platform/pkg/tenant"
)

// AssignableUser represents a user principal who meets the minimum RBAC role for a repository.
type AssignableUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	Role        Role   `json:"role"`
}

// AssignableTeam represents an organization team whose binding grants at least the minimum RBAC role for a repository.
type AssignableTeam struct {
	ID          string `json:"id"`
	OrgID       string `json:"org_id"`
	OrgFullPath string `json:"org_full_path,omitempty"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Role        Role   `json:"role"`
}

// AssignableResult lists write-eligible (or minRole-eligible) users and teams for a repository.
type AssignableResult struct {
	Users []AssignableUser `json:"users"`
	Teams []AssignableTeam `json:"teams"`
}

// ListAssignableForRepo returns all active users and organization teams that hold at least
// minRole (defaulting to RoleWrite) on repoID within the caller's tenant.
// Read-only users, inactive users, and read-only teams are strictly excluded when minRole >= RoleWrite.
func (s *Service) ListAssignableForRepo(ctx context.Context, repoID string, minRole Role) (AssignableResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return AssignableResult{}, err
	}
	trimmedRepo := strings.TrimSpace(repoID)
	if trimmedRepo == "" {
		return AssignableResult{}, fmt.Errorf("%w: repo_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(string(minRole)) == "" {
		minRole = RoleWrite
	}
	parsedMin, err := ParseRole(string(minRole))
	if err != nil {
		return AssignableResult{}, err
	}

	users, err := s.listAssignableUsers(ctx, tenantID, trimmedRepo, parsedMin)
	if err != nil {
		return AssignableResult{}, err
	}
	teams, err := s.listAssignableTeams(ctx, tenantID, trimmedRepo, parsedMin)
	if err != nil {
		return AssignableResult{}, err
	}

	return AssignableResult{
		Users: users,
		Teams: teams,
	}, nil
}

func (s *Service) listAssignableUsers(ctx context.Context, tenantID, repoID string, minRole Role) ([]AssignableUser, error) {
	principals, err := s.store.ListPrincipals(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	activeIDs := make([]string, 0, len(principals))
	byID := make(map[string]Principal, len(principals))
	for _, p := range principals {
		if !p.Active {
			continue
		}
		activeIDs = append(activeIDs, p.ID)
		byID[p.ID] = p
	}
	if len(activeIDs) == 0 {
		return []AssignableUser{}, nil
	}

	rolesByID, err := s.store.GetEffectiveRolesBatch(ctx, tenantID, activeIDs, repoID)
	if err != nil {
		return nil, err
	}

	users := make([]AssignableUser, 0)
	for _, pid := range activeIDs {
		eff := rolesByID[pid]
		if !eff.Satisfies(minRole) {
			continue
		}
		p := byID[pid]
		displayName := ""
		avatarURL := ""
		if prof, profErr := s.store.GetUserProfile(ctx, tenantID, p.ID); profErr == nil {
			displayName = strings.TrimSpace(prof.DisplayName)
			avatarURL = strings.TrimSpace(prof.AvatarURL)
		}
		if avatarURL == "" && p.Username != "" {
			avatarURL = DefaultUserAvatarURL(p.Username)
		}
		users = append(users, AssignableUser{
			ID:          p.ID,
			Username:    p.Username,
			DisplayName: displayName,
			AvatarURL:   avatarURL,
			Role:        eff,
		})
	}

	sort.Slice(users, func(i, j int) bool {
		li := strings.ToLower(users[i].Username)
		lj := strings.ToLower(users[j].Username)
		if li != lj {
			return li < lj
		}
		return users[i].ID < users[j].ID
	})
	return users, nil
}

func (s *Service) listAssignableTeams(ctx context.Context, tenantID, repoID string, minRole Role) ([]AssignableTeam, error) {
	orgPrefix, hasPrefix := extractRepoOrgPath(repoID)
	if !hasPrefix {
		return []AssignableTeam{}, nil
	}

	targetOrg, err := s.store.GetOrganizationByFullPath(ctx, tenantID, orgPrefix)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return []AssignableTeam{}, nil
		}
		return nil, err
	}

	candidateOrgIDs := make([]string, 0, 1+len(targetOrg.AncestorIDs))
	orgByID := make(map[string]Organization, 1+len(targetOrg.AncestorIDs))
	candidateOrgIDs = append(candidateOrgIDs, targetOrg.ID)
	orgByID[targetOrg.ID] = targetOrg
	for _, ancID := range targetOrg.AncestorIDs {
		if _, seen := orgByID[ancID]; seen {
			continue
		}
		candidateOrgIDs = append(candidateOrgIDs, ancID)
		if ancOrg, ancErr := s.store.GetOrganizationByID(ctx, tenantID, ancID); ancErr == nil {
			orgByID[ancID] = ancOrg
		}
	}

	teamsOut := make([]AssignableTeam, 0)
	for _, orgID := range candidateOrgIDs {
		orgTeams, listErr := s.store.ListOrgTeams(ctx, tenantID, orgID)
		if listErr != nil {
			return nil, listErr
		}
		for _, team := range orgTeams {
			bestRole, roleErr := s.effectiveTeamRoleOnRepo(ctx, tenantID, team, targetOrg, repoID)
			if roleErr != nil {
				return nil, roleErr
			}
			if !bestRole.Satisfies(minRole) {
				continue
			}
			owningPath := ""
			if ownerOrg, ok := orgByID[team.OrgID]; ok {
				owningPath = orgFullPath(ownerOrg)
			}
			teamsOut = append(teamsOut, AssignableTeam{
				ID:          team.ID,
				OrgID:       team.OrgID,
				OrgFullPath: owningPath,
				Slug:        team.Slug,
				Name:        team.Name,
				Description: team.Description,
				Role:        bestRole,
			})
		}
	}

	sort.Slice(teamsOut, func(i, j int) bool {
		pi := strings.ToLower(teamsOut[i].OrgFullPath)
		pj := strings.ToLower(teamsOut[j].OrgFullPath)
		if pi != pj {
			return pi < pj
		}
		si := strings.ToLower(teamsOut[i].Slug)
		sj := strings.ToLower(teamsOut[j].Slug)
		if si != sj {
			return si < sj
		}
		return teamsOut[i].ID < teamsOut[j].ID
	})
	return teamsOut, nil
}

func (s *Service) effectiveTeamRoleOnRepo(ctx context.Context, tenantID string, team OrgTeam, targetOrg Organization, repoID string) (Role, error) {
	bindings, err := s.store.ListTeamRoleBindings(ctx, tenantID, team.ID)
	if err != nil {
		return RoleNone, err
	}
	bestRole := RoleNone
	for _, b := range bindings {
		if b.TargetID == "" || b.TargetID == OrgWildcardRepo {
			continue
		}
		matched := false
		switch b.TargetType {
		case TeamTargetTypeRepo:
			if strings.EqualFold(b.TargetID, repoID) && isOrgWithinHierarchy(targetOrg, team.OrgID) {
				matched = true
			}
		case TeamTargetTypeOrg:
			boundOrg, ok := s.resolveOrgByIDOrPath(ctx, tenantID, b.TargetID)
			if ok && isOrgWithinHierarchy(boundOrg, team.OrgID) &&
				isOrgWithinHierarchy(targetOrg, team.OrgID) &&
				isOrgWithinHierarchy(targetOrg, boundOrg.ID) {
				matched = true
			}
		}
		if !matched {
			continue
		}
		if r, parseErr := ParseRole(string(b.Role)); parseErr == nil {
			bestRole = HigherRole(bestRole, r)
		}
	}
	return bestRole, nil
}

func (s *Service) resolveOrgByIDOrPath(ctx context.Context, tenantID, ref string) (Organization, bool) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == OrgWildcardRepo {
		return Organization{}, false
	}
	if org, err := s.store.GetOrganizationByID(ctx, tenantID, trimmed); err == nil {
		return org, true
	}
	if org, err := s.store.GetOrganizationByFullPath(ctx, tenantID, strings.ToLower(trimmed)); err == nil {
		return org, true
	}
	return Organization{}, false
}
