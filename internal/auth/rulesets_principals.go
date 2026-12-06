package auth

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/tenant"
)

// ResolvePrincipalsForRepo resolves per-scope effective_org_role for each ancestor org,
// monotonic repo_role, bounded ancestor-owned team_ids (capped at 128 with team_ids_truncated),
// actor_kind, audit_view_scopes, and live claims_epoch per ADR-0007 / platform-auth.md §4.10.
func (s *Service) ResolvePrincipalsForRepo(ctx context.Context, repoID string, principalIDs []string) (ResolvePrincipalsForRepoResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return ResolvePrincipalsForRepoResponse{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.ResolvePrincipalsForRepo", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
		attribute.String("repo_id", strings.TrimSpace(repoID)),
	))
	defer span.End()

	trimmedRepo := strings.TrimSpace(repoID)
	if trimmedRepo == "" {
		return ResolvePrincipalsForRepoResponse{}, fmt.Errorf("%w: repo_id is required", ErrInvalidInput)
	}
	if len(principalIDs) == 0 {
		return ResolvePrincipalsForRepoResponse{}, fmt.Errorf("%w: principal_ids is required", ErrInvalidInput)
	}

	ancestors, principals, err := s.store.ResolvePrincipalsForRepo(ctx, tenantID, trimmedRepo, principalIDs)
	if err != nil {
		return ResolvePrincipalsForRepoResponse{}, err
	}
	if err := s.populateClaimsEpochs(ctx, tenantID, principals); err != nil {
		return ResolvePrincipalsForRepoResponse{}, err
	}

	return ResolvePrincipalsForRepoResponse{
		OrgAncestorIDs: ancestors,
		Principals:     principals,
	}, nil
}

// ResolvePrincipalsForOrg resolves per-scope effective_org_role, bounded ancestor-owned
// team_ids, actor_kind, audit_view_scopes, and live claims_epoch directly for an
// organization (by ID, slug, or full_path) without requiring a repository.
func (s *Service) ResolvePrincipalsForOrg(ctx context.Context, orgID string, principalIDs []string) (ResolvePrincipalsForRepoResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return ResolvePrincipalsForRepoResponse{}, err
	}
	trimmedOrg := strings.TrimSpace(orgID)
	ctx, span := s.tracer.Start(ctx, "auth.ResolvePrincipalsForOrg", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
		attribute.String("org_id", trimmedOrg),
	))
	defer span.End()

	if trimmedOrg == "" {
		return ResolvePrincipalsForRepoResponse{}, fmt.Errorf("%w: org_id is required", ErrInvalidInput)
	}
	if len(principalIDs) == 0 {
		return ResolvePrincipalsForRepoResponse{}, fmt.Errorf("%w: principal_ids is required", ErrInvalidInput)
	}

	ancestors, principals, err := s.store.ResolvePrincipalsForOrg(ctx, tenantID, trimmedOrg, principalIDs)
	if err != nil {
		return ResolvePrincipalsForRepoResponse{}, err
	}
	if err := s.populateClaimsEpochs(ctx, tenantID, principals); err != nil {
		return ResolvePrincipalsForRepoResponse{}, err
	}

	return ResolvePrincipalsForRepoResponse{
		OrgAncestorIDs: ancestors,
		Principals:     principals,
	}, nil
}

func (s *Service) populateClaimsEpochs(ctx context.Context, tenantID string, principals []ResolvedPrincipalForRepo) error {
	for i := range principals {
		if principals[i].PrincipalID == "" {
			continue
		}
		epoch, err := s.revocations.GetClaimsEpoch(ctx, tenantID, principals[i].PrincipalID)
		if err != nil {
			return fmt.Errorf("read claims_epoch for %s: %w", principals[i].PrincipalID, err)
		}
		principals[i].ClaimsEpoch = epoch
	}
	return nil
}

// ExpandTeamMembers resolves team IDs (or "@org/team-slug" references) to their current
// active members with actor_kind for CODEOWNERS and allowed_team_ids evaluation.
func (s *Service) ExpandTeamMembers(ctx context.Context, teamIDs []string) (ExpandTeamMembersResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return ExpandTeamMembersResponse{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.ExpandTeamMembers", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
	))
	defer span.End()

	if len(teamIDs) == 0 {
		return ExpandTeamMembersResponse{}, fmt.Errorf("%w: team_ids is required", ErrInvalidInput)
	}
	teams, err := s.store.ExpandTeamMembers(ctx, tenantID, teamIDs)
	if err != nil {
		return ExpandTeamMembersResponse{}, err
	}
	return ExpandTeamMembersResponse{Teams: teams}, nil
}

// ResolveSigningKeys resolves active GPG and signing-enabled SSH keys by fingerprint,
// committer email, or principal_id for Core's revocation-aware signing-key cache and Review.
func (s *Service) ResolveSigningKeys(ctx context.Context, req ResolveSigningKeysRequest) (ResolveSigningKeysResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return ResolveSigningKeysResponse{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.ResolveSigningKeys", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
	))
	defer span.End()

	if strings.TrimSpace(req.Fingerprint) == "" &&
		strings.TrimSpace(req.Email) == "" &&
		strings.TrimSpace(req.PrincipalID) == "" {
		return ResolveSigningKeysResponse{}, fmt.Errorf("%w: fingerprint, email, or principal_id is required", ErrInvalidInput)
	}
	keys, err := s.store.ResolveSigningKeys(ctx, tenantID, req)
	if err != nil {
		return ResolveSigningKeysResponse{}, err
	}
	return ResolveSigningKeysResponse{Keys: keys}, nil
}

// GetClaimsEpoch returns the current O(1) claims invalidation epoch for a principal.
func (s *Service) GetClaimsEpoch(ctx context.Context, principalID string) (int64, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return 0, err
	}
	return s.revocations.GetClaimsEpoch(ctx, tenantID, strings.TrimSpace(principalID))
}

func (s *Service) bumpClaimsEpochForEvent(ctx context.Context, tenantID, subjectSuffix string, payload map[string]any) {
	if s.revocations == nil {
		return
	}
	if subjectSuffix != "principal.revoked" && subjectSuffix != "principal.role_changed" {
		return
	}
	if pid, ok := payload["principal_id"].(string); ok && strings.TrimSpace(pid) != "" {
		_, _ = s.revocations.IncrementClaimsEpoch(ctx, tenantID, strings.TrimSpace(pid))
		return
	}
	if teamID, ok := payload["team_id"].(string); ok && strings.TrimSpace(teamID) != "" {
		s.bumpTeamClaimsEpoch(ctx, tenantID, strings.TrimSpace(teamID))
		return
	}
	if orgID, ok := payload["org_id"].(string); ok && strings.TrimSpace(orgID) != "" {
		s.bumpOrgClaimsEpoch(ctx, tenantID, strings.TrimSpace(orgID))
	}
}

func (s *Service) bumpTeamClaimsEpoch(ctx context.Context, tenantID, teamID string) {
	members, err := s.store.ListOrgTeamMembers(ctx, tenantID, teamID)
	if err != nil {
		return
	}
	seen := make(map[string]struct{}, len(members))
	for _, m := range members {
		if _, dup := seen[m.PrincipalID]; dup {
			continue
		}
		seen[m.PrincipalID] = struct{}{}
		_, _ = s.revocations.IncrementClaimsEpoch(ctx, tenantID, m.PrincipalID)
	}
}

func (s *Service) bumpOrgClaimsEpoch(ctx context.Context, tenantID, orgID string) {
	orgIDs := []string{orgID}
	if descendants, err := s.store.ListDescendantOrganizations(ctx, tenantID, orgID); err == nil {
		for _, d := range descendants {
			orgIDs = append(orgIDs, d.ID)
		}
	}
	seen := make(map[string]struct{})
	for _, oid := range orgIDs {
		members, err := s.store.ListOrgMembershipsByOrg(ctx, tenantID, oid)
		if err != nil {
			continue
		}
		for _, m := range members {
			if _, dup := seen[m.PrincipalID]; dup {
				continue
			}
			seen[m.PrincipalID] = struct{}{}
			_, _ = s.revocations.IncrementClaimsEpoch(ctx, tenantID, m.PrincipalID)
		}
	}
}
