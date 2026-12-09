package auth

import (
	"context"
	"time"
)

// Store is the Geo-Ready repository interface for stravin-auth.
// Every operation is explicitly scoped to tenantID to guarantee strict tenant isolation.
type Store interface {
	// Principals
	CreatePrincipal(ctx context.Context, p Principal) error
	GetPrincipalByID(ctx context.Context, tenantID, principalID string) (Principal, error)
	GetPrincipalByUsername(ctx context.Context, tenantID, username string) (Principal, error)
	GetPrincipalByEmail(ctx context.Context, tenantID, email string) (Principal, error)
	UpdatePrincipal(ctx context.Context, p Principal) error
	ListPrincipals(ctx context.Context, tenantID string) ([]Principal, error)
	IncrementRevEpoch(ctx context.Context, tenantID, principalID string, deactivate bool) (int64, error)

	// Sessions
	CreateSession(ctx context.Context, s Session) error
	GetSessionByHash(ctx context.Context, tenantID, tokenHash string) (Session, error)
	RevokeSession(ctx context.Context, tenantID, sessionID string, revokedAt time.Time) error
	RevokeAllPrincipalSessions(ctx context.Context, tenantID, principalID string, revokedAt time.Time) error

	// WebAuthn Passkeys
	CreatePasskeyChallenge(ctx context.Context, c PasskeyChallenge) error
	ConsumePasskeyChallenge(ctx context.Context, tenantID, challenge string, kind PasskeyChallengeKind, now time.Time) (PasskeyChallenge, error)
	CreatePasskeyCredential(ctx context.Context, cred PasskeyCredential) error
	GetPasskeyCredentialByCredID(ctx context.Context, tenantID, credentialID string) (PasskeyCredential, error)
	ListPasskeyCredentials(ctx context.Context, tenantID, principalID string) ([]PasskeyCredential, error)
	UpdatePasskeySignCount(ctx context.Context, tenantID, id string, signCount uint32) error

	// SSH Public Keys
	CreateSSHKey(ctx context.Context, k SSHPublicKey) error
	ListSSHKeys(ctx context.Context, tenantID, principalID string) ([]SSHPublicKey, error)
	GetSSHKeyByID(ctx context.Context, tenantID, keyID string) (SSHPublicKey, error)
	GetSSHKeyByFingerprint(ctx context.Context, tenantID, fingerprint string) (SSHPublicKey, error)
	DeleteSSHKey(ctx context.Context, tenantID, keyID string) error

	// Repository Deploy Keys
	CreateDeployKey(ctx context.Context, k DeployKey) error
	ListDeployKeys(ctx context.Context, tenantID, repoID string) ([]DeployKey, error)
	GetDeployKeyByID(ctx context.Context, tenantID, repoID, keyID string) (DeployKey, error)
	DeleteDeployKey(ctx context.Context, tenantID, repoID, keyID string) error

	// GPG Public Keys
	CreateGPGKey(ctx context.Context, k GPGPublicKey) error
	ListGPGKeys(ctx context.Context, tenantID, principalID string) ([]GPGPublicKey, error)
	GetGPGKeyByID(ctx context.Context, tenantID, keyID string) (GPGPublicKey, error)
	DeleteGPGKey(ctx context.Context, tenantID, keyID string) error

	// Personal Access Tokens
	CreatePAT(ctx context.Context, t PersonalAccessToken) error
	ListPATs(ctx context.Context, tenantID, principalID string) ([]PersonalAccessToken, error)
	GetPATByID(ctx context.Context, tenantID, tokenID string) (PersonalAccessToken, error)
	GetPATByHash(ctx context.Context, tenantID, tokenHash string) (PersonalAccessToken, error)
	RevokePAT(ctx context.Context, tenantID, tokenID string, revokedAt time.Time) error
	RevokeAllPrincipalPATs(ctx context.Context, tenantID, principalID string, revokedAt time.Time) error

	// Coarse RBAC Role Bindings & Ruleset Principal Context (ADR-0007)
	UpsertRoleBinding(ctx context.Context, b RoleBinding) error
	DeleteRoleBinding(ctx context.Context, tenantID, principalID, repoID string) error
	ListRoleBindingsByRepo(ctx context.Context, tenantID, repoID string) ([]RoleBinding, error)
	GetEffectiveRole(ctx context.Context, tenantID, principalID, repoID string) (Role, error)
	GetEffectiveRolesBatch(ctx context.Context, tenantID string, principalIDs []string, repoID string) (map[string]Role, error)
	GetPermissionProvenance(ctx context.Context, tenantID, principalID, target string) (PermissionProvenance, error)
	ResolvePrincipalsForRepo(ctx context.Context, tenantID, repoID string, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error)
	ResolvePrincipalsForOrg(ctx context.Context, tenantID, orgID string, principalIDs []string) ([]string, []ResolvedPrincipalForRepo, error)
	ExpandTeamMembers(ctx context.Context, tenantID string, teamIDs []string) ([]ExpandedTeam, error)
	ResolveSigningKeys(ctx context.Context, tenantID string, req ResolveSigningKeysRequest) ([]ResolvedSigningKey, error)

	// Enterprise SSO Providers, Auth States & External Identities
	UpsertSSOProvider(ctx context.Context, p SSOProvider) error
	GetSSOProvider(ctx context.Context, tenantID, providerID string) (SSOProvider, error)
	ListSSOProviders(ctx context.Context, tenantID string) ([]SSOProvider, error)
	DeleteSSOProvider(ctx context.Context, tenantID, providerID string) error
	CreateSSOAuthState(ctx context.Context, st SSOAuthState) error
	ConsumeSSOAuthState(ctx context.Context, tenantID, state string, now time.Time) (SSOAuthState, error)
	UpsertExternalIdentity(ctx context.Context, ext ExternalIdentity) error
	GetExternalIdentityBySub(ctx context.Context, tenantID, idpID, externalSub string) (ExternalIdentity, error)

	// SCIM 2.0 Bearer Tokens & Directory Groups
	CreateSCIMToken(ctx context.Context, t SCIMToken) error
	ListSCIMTokens(ctx context.Context, tenantID string) ([]SCIMToken, error)
	GetSCIMTokenByHash(ctx context.Context, tenantID, tokenHash string) (SCIMToken, error)
	RevokeSCIMToken(ctx context.Context, tenantID, tokenID string, revokedAt time.Time) error
	UpsertDirectoryGroup(ctx context.Context, g DirectoryGroup) error
	GetDirectoryGroupByID(ctx context.Context, tenantID, groupID string) (DirectoryGroup, error)
	GetDirectoryGroupByExternalID(ctx context.Context, tenantID, idpID, externalGroupID string) (DirectoryGroup, error)
	ListDirectoryGroups(ctx context.Context, tenantID string) ([]DirectoryGroup, error)
	DeleteDirectoryGroup(ctx context.Context, tenantID, groupID string) error

	// User Profiles & Follows
	UpsertUserProfile(ctx context.Context, p UserProfile) error
	GetUserProfile(ctx context.Context, tenantID, principalID string) (UserProfile, error)
	CreateUserFollow(ctx context.Context, f UserFollow) error
	DeleteUserFollow(ctx context.Context, tenantID, followerID, followingID string) error
	IsFollowing(ctx context.Context, tenantID, followerID, followingID string) (bool, error)
	CountFollowers(ctx context.Context, tenantID, principalID string) (int64, error)
	CountFollowing(ctx context.Context, tenantID, principalID string) (int64, error)

	// Organizations, Memberships, Teams & Invitations
	CreateOrganization(ctx context.Context, org Organization) error
	CreateOrganizationWithOwner(ctx context.Context, org Organization, owner OrgMembership) error
	GetOrganizationBySlug(ctx context.Context, tenantID, slug string) (Organization, error)
	GetOrganizationByFullPath(ctx context.Context, tenantID, fullPath string) (Organization, error)
	GetOrganizationByID(ctx context.Context, tenantID, orgID string) (Organization, error)
	ListChildOrganizations(ctx context.Context, tenantID, parentID string) ([]Organization, error)
	ListDescendantOrganizations(ctx context.Context, tenantID, orgID string) ([]Organization, error)
	ListPublicOrganizations(ctx context.Context, tenantID string, limit int) ([]Organization, error)
	ListPublicUsers(ctx context.Context, tenantID string, limit int) ([]PublicUserSummary, error)
	UpdateOrganization(ctx context.Context, org Organization) error
	MoveOrganizationAtomic(ctx context.Context, tenantID, orgID, newParentID, newSlug string, maxDepth int, now time.Time) (Organization, []Organization, []OrgRedirectAlias, error)
	DeleteOrganization(ctx context.Context, tenantID, orgID string) error
	DeleteOrganizationCascade(ctx context.Context, tenantID, orgID string) ([]Organization, error)
	UpsertOrgRedirectAlias(ctx context.Context, alias OrgRedirectAlias) error
	GetOrgRedirectAlias(ctx context.Context, tenantID, oldFullPath string) (OrgRedirectAlias, error)
	DeleteOrgRedirectAliasByPath(ctx context.Context, tenantID, oldFullPath string) error
	UpsertOrgMembership(ctx context.Context, m OrgMembership) error
	UpdateOrgMembershipAtomic(ctx context.Context, tenantID, orgID, principalID string, newRole Role, visibility *MembershipVisibility) (OrgMembership, error)
	DeleteOrgMembership(ctx context.Context, tenantID, orgID, principalID string) error
	RemoveOrgMembershipAtomic(ctx context.Context, tenantID, orgID, principalID string) error
	GetOrgMembership(ctx context.Context, tenantID, orgID, principalID string) (OrgMembership, error)
	ListOrgMembershipsByOrg(ctx context.Context, tenantID, orgID string) ([]OrgMembership, error)
	ListOrgMembershipsByPrincipal(ctx context.Context, tenantID, principalID string) ([]OrgMembership, error)
	CreateOrgTeam(ctx context.Context, team OrgTeam) error
	UpdateOrgTeam(ctx context.Context, team OrgTeam) error
	DeleteOrgTeam(ctx context.Context, tenantID, orgID, teamID string) error
	GetOrgTeamByID(ctx context.Context, tenantID, teamID string) (OrgTeam, error)
	GetOrgTeamBySlug(ctx context.Context, tenantID, orgID, slug string) (OrgTeam, error)
	ListOrgTeams(ctx context.Context, tenantID, orgID string) ([]OrgTeam, error)
	AddOrgTeamMember(ctx context.Context, tm OrgTeamMember) error
	RemoveOrgTeamMember(ctx context.Context, tenantID, teamID, principalID string) error
	ListOrgTeamMembers(ctx context.Context, tenantID, teamID string) ([]OrgTeamMember, error)
	UpsertTeamRoleBinding(ctx context.Context, b TeamRoleBinding) error
	ListTeamRoleBindings(ctx context.Context, tenantID, teamID string) ([]TeamRoleBinding, error)
	ListTeamRoleBindingsByRepo(ctx context.Context, tenantID, repoID string) ([]TeamRoleBinding, error)
	DeleteTeamRoleBinding(ctx context.Context, tenantID, teamID, bindingID string) error
	CreateOrgInvitation(ctx context.Context, inv OrgInvitation) error
	GetOrgInvitationByID(ctx context.Context, tenantID, inviteID string) (OrgInvitation, error)
	GetOrgInvitationByTokenHash(ctx context.Context, tenantID, tokenHash string) (OrgInvitation, error)
	ListPendingOrgInvitations(ctx context.Context, tenantID, orgID string, now time.Time) ([]OrgInvitation, error)
	RevokeOrgInvitation(ctx context.Context, tenantID, orgID, inviteID string) error
	AcceptOrgInvitationAtomic(ctx context.Context, tenantID, tokenHash, principalID, principalEmail, membershipID string, now time.Time) (OrgInvitation, OrgMembership, error)

	// Daily Contributions
	UpsertContributionDaily(ctx context.Context, c ContributionDaily) error
	ListContributionsDaily(ctx context.Context, tenantID, principalID string, since, until time.Time) ([]ContributionDaily, error)
}
