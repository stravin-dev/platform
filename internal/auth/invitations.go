package auth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// UpdateOrgMemberRequest carries role/visibility updates for PATCH /v1/orgs/{org}/members/{username}.
type UpdateOrgMemberRequest struct {
	Role       Role                  `json:"role"`
	Visibility *MembershipVisibility `json:"visibility,omitempty"`
}

// CreateOrgInvitationRequest creates a pending email-verified organization invitation.
type CreateOrgInvitationRequest struct {
	Email string `json:"email"`
	Role  Role   `json:"role"`
}

// AcceptOrgInvitationResult is returned by POST /v1/invitations/{token}/accept.
type AcceptOrgInvitationResult struct {
	Invitation OrgInvitation `json:"invitation"`
	Membership OrgMembership `json:"membership"`
}

// provisionPersonalOrg automatically creates a user's implicit personal organization
// (is_personal = true, slug = lowercase username) with the user as its sole owner.
func (s *Service) provisionPersonalOrg(ctx context.Context, tenantID string, p Principal, displayName string) error {
	slug := strings.ToLower(strings.TrimSpace(p.Username))
	if slug == "" {
		return fmt.Errorf("%w: cannot provision personal org for empty username", ErrInvalidInput)
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = p.Username
	}
	orgID, err := id.NewID()
	if err != nil {
		return err
	}
	memID, err := id.NewID()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	org := Organization{
		ID:            orgID,
		TenantID:      tenantID,
		Depth:         0,
		FullPath:      slug,
		AncestorIDs:   []string{},
		Slug:          slug,
		DisplayName:   name,
		PinnedRepoIDs: []string{},
		IsPersonal:    true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	owner := OrgMembership{
		ID:          "mem_" + memID,
		TenantID:    tenantID,
		OrgID:       org.ID,
		PrincipalID: p.ID,
		Role:        RoleOwner,
		Visibility:  MembershipVisibilityPrivate,
		CreatedAt:   now,
	}
	return s.store.CreateOrganizationWithOwner(ctx, org, owner)
}

func (s *Service) requireOrgOwner(ctx context.Context, tenantID, orgID, callerPrincipalID string) error {
	eff, err := s.effectiveOrgRole(ctx, tenantID, orgID, callerPrincipalID)
	if err != nil {
		return err
	}
	if eff != RoleOwner {
		return ErrForbidden
	}
	return nil
}

// UpdateOrgMemberRole updates a member's RBAC role (and optional visibility) inside a multi-member
// organization with atomic last-owner protection (PATCH /v1/orgs/{org}/members/{username}).
func (s *Service) UpdateOrgMemberRole(
	ctx context.Context,
	callerPrincipalID, orgSlug, targetUsername string,
	req UpdateOrgMemberRequest,
) (OrgMembership, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrgMembership{}, err
	}
	if callerPrincipalID == "" {
		return OrgMembership{}, ErrUnauthorized
	}
	org, err := s.store.GetOrganizationBySlug(ctx, tenantID, strings.ToLower(strings.TrimSpace(orgSlug)))
	if err != nil {
		return OrgMembership{}, err
	}
	if org.IsPersonal {
		return OrgMembership{}, fmt.Errorf("%w: cannot modify members of a personal organization", ErrPersonalOrgProtected)
	}
	parsedRole, err := ParseRole(string(req.Role))
	if err != nil {
		return OrgMembership{}, err
	}
	var parsedVis *MembershipVisibility
	if req.Visibility != nil {
		v, err := ParseMembershipVisibility(string(*req.Visibility))
		if err != nil {
			return OrgMembership{}, err
		}
		parsedVis = &v
	}

	callerMem, err := s.store.GetOrgMembership(ctx, tenantID, org.ID, callerPrincipalID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return OrgMembership{}, ErrForbidden
		}
		return OrgMembership{}, err
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(targetUsername))
	if err != nil {
		return OrgMembership{}, err
	}
	targetMem, err := s.store.GetOrgMembership(ctx, tenantID, org.ID, target.ID)
	if err != nil {
		return OrgMembership{}, err
	}

	if callerPrincipalID == target.ID {
		// Self-update: caller cannot self-promote above their current role.
		if !callerMem.Role.Satisfies(parsedRole) {
			return OrgMembership{}, ErrForbidden
		}
	} else {
		if !callerMem.Role.Satisfies(RoleAdmin) {
			return OrgMembership{}, ErrForbidden
		}
		if (parsedRole == RoleOwner || targetMem.Role == RoleOwner) && callerMem.Role != RoleOwner {
			return OrgMembership{}, ErrForbidden
		}
	}

	updated, err := s.store.UpdateOrgMembershipAtomic(ctx, tenantID, org.ID, target.ID, parsedRole, parsedVis)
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
}

// DeleteOrganization deletes a multi-member organization and any descendant sub-organizations
// (owner-only, double-verified via exact confirm_org_slug or full_path match) and publishes
// auth.org.deleted for downstream repository cascade.
func (s *Service) DeleteOrganization(ctx context.Context, callerPrincipalID, orgSlug, confirmOrgSlug string) error {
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
	if err := s.requireOrgOwner(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return err
	}
	if org.IsPersonal {
		return fmt.Errorf("%w: personal organizations cannot be deleted", ErrPersonalOrgProtected)
	}
	orgPath := orgFullPath(org)
	if confirmOrgSlug == "" || (confirmOrgSlug != org.Slug && confirmOrgSlug != orgPath) {
		return fmt.Errorf("%w: confirm_org_slug must exactly match %q", ErrConfirmationMismatch, orgPath)
	}
	deletedOrgs, err := s.store.DeleteOrganizationCascade(ctx, tenantID, org.ID)
	if err != nil {
		return err
	}
	deletedIDs := make([]string, 0, len(deletedOrgs))
	deletedPaths := make([]string, 0, len(deletedOrgs))
	for _, d := range deletedOrgs {
		deletedIDs = append(deletedIDs, d.ID)
		deletedPaths = append(deletedPaths, orgFullPath(d))
	}
	for _, d := range deletedOrgs {
		if err := s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "org.deleted", "auth.org.deleted", map[string]any{
			"tenant_id":         tenantID,
			"org_id":            d.ID,
			"org_slug":          d.Slug,
			"org_full_path":     orgFullPath(d),
			"deleted_org_ids":   deletedIDs,
			"deleted_org_paths": deletedPaths,
			"deleted_by":        callerPrincipalID,
		}); err != nil {
			return err
		}
	}
	return nil
}

// CreateOrgInvitation creates a pending, email-verified organization invitation without adding the
// invitee to org_memberships, and emits auth.org.invite_created for stravin-notify.
func (s *Service) CreateOrgInvitation(
	ctx context.Context,
	callerPrincipalID, orgSlug string,
	req CreateOrgInvitationRequest,
) (OrgInvitation, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrgInvitation{}, err
	}
	if callerPrincipalID == "" {
		return OrgInvitation{}, ErrUnauthorized
	}
	org, err := s.store.GetOrganizationBySlug(ctx, tenantID, strings.ToLower(strings.TrimSpace(orgSlug)))
	if err != nil {
		return OrgInvitation{}, err
	}
	if org.IsPersonal {
		return OrgInvitation{}, fmt.Errorf("%w: cannot invite members to a personal organization", ErrPersonalOrgProtected)
	}
	callerMem, err := s.store.GetOrgMembership(ctx, tenantID, org.ID, callerPrincipalID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return OrgInvitation{}, ErrForbidden
		}
		return OrgInvitation{}, err
	}
	if !callerMem.Role.Satisfies(RoleAdmin) {
		return OrgInvitation{}, ErrForbidden
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n") {
		return OrgInvitation{}, fmt.Errorf("%w: valid email is required", ErrInvalidInput)
	}
	parsedRole, err := ParseRole(string(req.Role))
	if err != nil {
		return OrgInvitation{}, err
	}
	if parsedRole == RoleOwner && callerMem.Role != RoleOwner {
		return OrgInvitation{}, ErrForbidden
	}

	rawToken, tokenHash, err := GenerateInvitationToken()
	if err != nil {
		return OrgInvitation{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return OrgInvitation{}, err
	}
	now := s.now().UTC()
	inv := OrgInvitation{
		ID:        "inv_" + rawID,
		TenantID:  tenantID,
		OrgID:     org.ID,
		Email:     email,
		Role:      parsedRole,
		TokenHash: tokenHash,
		InvitedBy: callerPrincipalID,
		Status:    OrgInvitationStatusPending,
		ExpiresAt: now.Add(DefaultInvitationTTL),
		CreatedAt: now,
	}
	if err := s.store.CreateOrgInvitation(ctx, inv); err != nil {
		return OrgInvitation{}, err
	}

	inviterName := callerPrincipalID
	if inviter, err := s.store.GetPrincipalByID(ctx, tenantID, callerPrincipalID); err == nil && inviter.Username != "" {
		inviterName = inviter.Username
	}
	if err := s.publishAuthEvent(ctx, tenantID, callerPrincipalID, "org.invite_created", "auth.org.invite_created", map[string]any{
		"tenant_id":        tenantID,
		"org_id":           org.ID,
		"org_slug":         org.Slug,
		"org_display_name": org.DisplayName,
		"invite_id":        inv.ID,
		"email":            inv.Email,
		"role":             inv.Role,
		"invited_by":       inviterName,
		"token":            rawToken,
		"expires_at":       inv.ExpiresAt.Format(time.RFC3339),
	}); err != nil {
		return OrgInvitation{}, err
	}
	return inv, nil
}

// ListOrgInvitations returns pending invitations for an organization (requires org Admin/Owner).
func (s *Service) ListOrgInvitations(ctx context.Context, callerPrincipalID, orgSlug string) ([]OrgInvitation, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if callerPrincipalID == "" {
		return nil, ErrUnauthorized
	}
	org, err := s.store.GetOrganizationBySlug(ctx, tenantID, strings.ToLower(strings.TrimSpace(orgSlug)))
	if err != nil {
		return nil, err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return nil, err
	}
	invs, err := s.store.ListPendingOrgInvitations(ctx, tenantID, org.ID, s.now().UTC())
	if err != nil {
		return nil, err
	}
	sort.Slice(invs, func(i, j int) bool { return invs[i].CreatedAt.Before(invs[j].CreatedAt) })
	if invs == nil {
		invs = []OrgInvitation{}
	}
	return invs, nil
}

// RevokeOrgInvitation revokes a pending organization invitation (requires org Admin/Owner).
func (s *Service) RevokeOrgInvitation(ctx context.Context, callerPrincipalID, orgSlug, inviteID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if callerPrincipalID == "" {
		return ErrUnauthorized
	}
	org, err := s.store.GetOrganizationBySlug(ctx, tenantID, strings.ToLower(strings.TrimSpace(orgSlug)))
	if err != nil {
		return err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return err
	}
	if strings.TrimSpace(inviteID) == "" {
		return fmt.Errorf("%w: invite id is required", ErrInvalidInput)
	}
	return s.store.RevokeOrgInvitation(ctx, tenantID, org.ID, strings.TrimSpace(inviteID))
}

// AcceptOrgInvitation verifies the single-use token, expiry, and caller's verified email match,
// then atomically marks the invitation accepted and inserts the caller into org_memberships.
func (s *Service) AcceptOrgInvitation(ctx context.Context, callerPrincipalID, rawToken string) (AcceptOrgInvitationResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return AcceptOrgInvitationResult{}, err
	}
	if callerPrincipalID == "" {
		return AcceptOrgInvitationResult{}, ErrUnauthorized
	}
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return AcceptOrgInvitationResult{}, fmt.Errorf("%w: invitation token is required", ErrInvalidInput)
	}
	caller, err := s.store.GetPrincipalByID(ctx, tenantID, callerPrincipalID)
	if err != nil {
		return AcceptOrgInvitationResult{}, err
	}
	if !caller.Active {
		return AcceptOrgInvitationResult{}, ErrPrincipalInactive
	}
	if !caller.EmailVerified {
		return AcceptOrgInvitationResult{}, fmt.Errorf("%w: verified email is required to accept an organization invitation", ErrForbidden)
	}

	memID, err := id.NewID()
	if err != nil {
		return AcceptOrgInvitationResult{}, err
	}
	inv, mem, err := s.store.AcceptOrgInvitationAtomic(
		ctx,
		tenantID,
		HashSecret(tok),
		caller.ID,
		caller.Email,
		"mem_"+memID,
		s.now().UTC(),
	)
	if err != nil {
		return AcceptOrgInvitationResult{}, err
	}
	_ = s.publishAuthEvent(ctx, tenantID, caller.ID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"principal_id": caller.ID,
		"org_id":       inv.OrgID,
		"role":         mem.Role,
	})
	return AcceptOrgInvitationResult{
		Invitation: inv,
		Membership: mem,
	}, nil
}
