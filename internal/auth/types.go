// Package auth implements standalone stravin-auth IAM, local authentication,
// SSH/GPG key management, Personal Access Tokens, Ed25519 JWKS/JWT minting,
// Valkey jti revocation, coarse RBAC, and Wave 4 SSO/DirectorySync seams.
package auth

import (
	"errors"
	"time"
)

// Domain sentinel errors returned by Service and Store operations.
var (
	ErrNotFound             = errors.New("auth: not found")
	ErrConflict             = errors.New("auth: already exists")
	ErrUnauthorized         = errors.New("auth: unauthorized")
	ErrForbidden            = errors.New("auth: forbidden")
	ErrInvalidInput         = errors.New("auth: invalid input")
	ErrTokenRevoked         = errors.New("auth: token revoked")
	ErrTokenExpired         = errors.New("auth: token expired")
	ErrPrincipalInactive    = errors.New("auth: principal inactive")
	ErrBlockedSSRF          = errors.New("auth: blocked ssrf target")
	ErrAccountLinkRequired  = errors.New("auth: ACCOUNT_LINK_REQUIRED")
	ErrLastOwnerProtected   = errors.New("auth: last_owner_protected")
	ErrPersonalOrgProtected = errors.New("auth: personal_org_protected")
	ErrConfirmationMismatch = errors.New("auth: confirmation_mismatch")
	ErrInvitationGone       = errors.New("auth: invitation expired or revoked")
	ErrMaxDepthExceeded     = errors.New("auth: max_org_depth_exceeded")
	ErrOrgCycle             = errors.New("auth: org_hierarchy_cycle")
	ErrPayloadTooLarge      = errors.New("auth: payload too large")
)

// Bounded organization hierarchy limits per ADR-0006.
const (
	DefaultMaxOrgDepth      = 3
	MaxConfigurableOrgDepth = 4
)

// Canonical PAT prefix, cookie name, and token TTL defaults.
const (
	PATPrefix                   = "strv_pat_"
	SCIMTokenPrefix             = "strv_scim_" //#nosec G101 -- public bearer token prefix, not a secret
	InvitationTokenPrefix       = "strv_inv_"  //#nosec G101 -- public invitation token prefix, not a secret
	SessionCookie               = "stravin_session"
	DefaultIssuer               = "https://auth.stravin.internal"
	DefaultAudience             = "stravin-edge"
	MaxGitTokenTTL              = 120 * time.Second
	MaxScopedCoreClaimsTokenTTL = 60 * time.Second
	MaxServiceJWT               = 5 * time.Minute
	DefaultSessionTTL           = 24 * time.Hour
	DefaultSSOStateTT           = 10 * time.Minute
	DefaultInvitationTTL        = 7 * 24 * time.Hour
	MaxClaimTeamIDs             = 128
)

// ActorKind classifies the identity type of a principal per ADR-0007.
type ActorKind string

const (
	ActorKindHuman   ActorKind = "human"
	ActorKindAgent   ActorKind = "agent"
	ActorKindApp     ActorKind = "app"
	ActorKindService ActorKind = "service"
)

// Principal represents a tenant-scoped local user, agent, app, or service identity.
type Principal struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	Username      string    `json:"username"`
	Email         string    `json:"email"`
	EmailVerified bool      `json:"email_verified"`
	ActorKind     ActorKind `json:"actor_kind,omitempty"`
	PasswordHash  string    `json:"-"`
	Active        bool      `json:"active"`
	RevEpoch      int64     `json:"rev_epoch"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Session represents an authenticated web/BFF session (token hash stored at rest).
type Session struct {
	ID          string     `json:"id"`
	TenantID    string     `json:"tenant_id"`
	PrincipalID string     `json:"principal_id"`
	TokenHash   string     `json:"-"`
	ExpiresAt   time.Time  `json:"expires_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// PasskeyCredential represents a registered WebAuthn credential for a principal.
type PasskeyCredential struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	PrincipalID   string    `json:"principal_id"`
	CredentialID  string    `json:"credential_id"`
	PublicKeyCOSE []byte    `json:"-"`
	SignCount     uint32    `json:"sign_count"`
	Name          string    `json:"name"`
	CreatedAt     time.Time `json:"created_at"`
}

// PasskeyChallengeKind distinguishes WebAuthn registration vs assertion challenges.
type PasskeyChallengeKind string

const (
	PasskeyChallengeRegistration PasskeyChallengeKind = "registration"
	PasskeyChallengeAssertion    PasskeyChallengeKind = "assertion"
)

// PasskeyChallenge tracks a single-use, expiring WebAuthn ceremony challenge.
type PasskeyChallenge struct {
	ID          string               `json:"id"`
	TenantID    string               `json:"tenant_id"`
	PrincipalID string               `json:"principal_id"`
	Challenge   string               `json:"challenge"`
	Kind        PasskeyChallengeKind `json:"kind"`
	ExpiresAt   time.Time            `json:"expires_at"`
	UsedAt      *time.Time           `json:"used_at,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
}

// SSHPublicKey represents a validated OpenSSH public key bound to a principal.
type SSHPublicKey struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id"`
	PrincipalID       string    `json:"principal_id"`
	Title             string    `json:"title"`
	Algorithm         string    `json:"algorithm"`
	Fingerprint       string    `json:"fingerprint"`
	PublicKeyMaterial string    `json:"public_key_material"`
	SigningEnabled    bool      `json:"signing_enabled"`
	CreatedAt         time.Time `json:"created_at"`
}

// DeployKey represents a validated OpenSSH public key scoped to a single repository.
type DeployKey struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id"`
	RepoID            string    `json:"repo_id"`
	Title             string    `json:"title"`
	Algorithm         string    `json:"algorithm"`
	Fingerprint       string    `json:"fingerprint"`
	PublicKeyMaterial string    `json:"public_key_material"`
	ReadOnly          bool      `json:"read_only"`
	CreatedBy         string    `json:"created_by,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// RepoCollaboratorBinding represents a direct user or team RBAC binding on a repository.
type RepoCollaboratorBinding struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // "user" | "team"
	RepoID      string    `json:"repo_id"`
	Role        Role      `json:"role"`
	PrincipalID string    `json:"principal_id,omitempty"`
	Username    string    `json:"username,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	TeamID      string    `json:"team_id,omitempty"`
	TeamSlug    string    `json:"team_slug,omitempty"`
	TeamName    string    `json:"team_name,omitempty"`
	OrgID       string    `json:"org_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// GPGPublicKey represents a parsed OpenPGP armored public key for commit verification.
type GPGPublicKey struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	PrincipalID string    `json:"principal_id"`
	KeyID       string    `json:"key_id"`
	Fingerprint string    `json:"fingerprint"`
	Algorithm   string    `json:"algorithm"`
	Emails      []string  `json:"emails"`
	ArmoredKey  string    `json:"armored_key"`
	CreatedAt   time.Time `json:"created_at"`
}

// PersonalAccessToken represents a scoped API/Git PAT (plaintext never stored).
type PersonalAccessToken struct {
	ID          string     `json:"id"`
	TenantID    string     `json:"tenant_id"`
	PrincipalID string     `json:"principal_id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	TokenHash   string     `json:"-"`
	Scopes      []string   `json:"scopes"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// RoleBinding grants a coarse RBAC role to a principal on a repository (or "*" for org-wide).
type RoleBinding struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	PrincipalID string    `json:"principal_id"`
	RepoID      string    `json:"repo_id"`
	Role        Role      `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

// SSOProvider configures a tenant-scoped external IdentityProvider (native OIDC, Google OIDC, or WorkOS).
type SSOProvider struct {
	ID                   string    `json:"id"`
	TenantID             string    `json:"tenant_id"`
	Protocol             string    `json:"protocol"` // "oidc" | "workos"
	DisplayName          string    `json:"display_name"`
	IssuerURL            string    `json:"issuer_url,omitempty"`
	ClientID             string    `json:"client_id,omitempty"`
	ClientSecret         string    `json:"-"`
	RedirectURI          string    `json:"redirect_uri,omitempty"`
	Scopes               []string  `json:"scopes,omitempty"`
	HostedDomain         string    `json:"hosted_domain,omitempty"`
	WorkOSConnectionID   string    `json:"workos_connection_id,omitempty"`
	WorkOSOrganizationID string    `json:"workos_organization_id,omitempty"`
	WorkOSAPIBaseURL     string    `json:"workos_api_base_url,omitempty"`
	WorkOSWebhookSecret  string    `json:"-"`
	AutoProvision        bool      `json:"auto_provision"`
	Enabled              bool      `json:"enabled"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// SSOAuthState tracks a single-use, short-lived OIDC/WorkOS login ceremony (PKCE + state + nonce).
type SSOAuthState struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenant_id"`
	ProviderID   string     `json:"provider_id"`
	State        string     `json:"state"`
	Nonce        string     `json:"nonce"`
	PKCEVerifier string     `json:"-"`
	RedirectURI  string     `json:"redirect_uri"`
	ExpiresAt    time.Time  `json:"expires_at"`
	UsedAt       *time.Time `json:"used_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// ExternalIdentity binds an immutable (tenant_id, idp_id, external_sub) tuple to a Stravin Principal.
type ExternalIdentity struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	IdPID       string    `json:"idp_id"`
	ExternalSub string    `json:"external_sub"`
	PrincipalID string    `json:"principal_id"`
	Email       string    `json:"email"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// SCIMToken represents a scoped per-tenant SCIM 2.0 bearer token (SHA-256 hashed at rest).
type SCIMToken struct {
	ID          string     `json:"id"`
	TenantID    string     `json:"tenant_id"`
	IdPID       string     `json:"idp_id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	TokenHash   string     `json:"-"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// DirectoryGroup stores a SCIM 2.0 / WorkOS synced group and its deterministic RBAC role mapping.
type DirectoryGroup struct {
	ID                 string    `json:"id"`
	TenantID           string    `json:"tenant_id"`
	IdPID              string    `json:"idp_id"`
	ExternalGroupID    string    `json:"external_group_id"`
	DisplayName        string    `json:"display_name"`
	MappedRepoID       string    `json:"mapped_repo_id"`
	MappedRole         Role      `json:"mapped_role,omitempty"`
	MemberPrincipalIDs []string  `json:"member_principal_ids"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// MembershipVisibility controls whether an organization membership is visible to external viewers.
type MembershipVisibility string

const (
	MembershipVisibilityPublic  MembershipVisibility = "public"
	MembershipVisibilityPrivate MembershipVisibility = "private"
)

// ContributionVisibility marks whether a contribution row belongs to a public or private repository.
type ContributionVisibility string

const (
	ContributionVisibilityPublic  ContributionVisibility = "public"
	ContributionVisibilityPrivate ContributionVisibility = "private"
)

// UserProfile stores mutable profile metadata for a principal.
type UserProfile struct {
	ID            string         `json:"id"`
	TenantID      string         `json:"tenant_id"`
	PrincipalID   string         `json:"principal_id"`
	DisplayName   string         `json:"display_name"`
	Bio           string         `json:"bio"`
	Company       string         `json:"company"`
	Location      string         `json:"location"`
	WebsiteURL    string         `json:"website_url"`
	AvatarURL     string         `json:"avatar_url"`
	PinnedRepoIDs []string       `json:"pinned_repo_ids"`
	Settings      map[string]any `json:"settings,omitempty"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// UserFollow represents a directed follower -> following relationship within a tenant.
type UserFollow struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	FollowerID  string    `json:"follower_id"`
	FollowingID string    `json:"following_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// Organization represents a tenant-scoped organization profile (root or bounded sub-org).
type Organization struct {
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
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// TeamTargetType classifies the target of a cross-cutting team role binding.
type TeamTargetType string

const (
	TeamTargetTypeRepo TeamTargetType = "repo"
	TeamTargetTypeOrg  TeamTargetType = "org"
)

// TeamRoleBinding grants a cross-cutting team a monotonic role on a repository or organization.
type TeamRoleBinding struct {
	ID         string         `json:"id"`
	TenantID   string         `json:"tenant_id"`
	TeamID     string         `json:"team_id"`
	TargetType TeamTargetType `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Role       Role           `json:"role"`
	CreatedAt  time.Time      `json:"created_at"`
}

// OrgRedirectAlias maps a previous organization full_path to its current organization ID.
type OrgRedirectAlias struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	OldFullPath string    `json:"old_full_path"`
	OrgID       string    `json:"org_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// PermissionProvenanceEntry explains a single grant contributing to an effective RBAC role.
type PermissionProvenanceEntry struct {
	Source      string `json:"source"`
	Role        Role   `json:"role"`
	Label       string `json:"label"`
	OrgID       string `json:"org_id,omitempty"`
	OrgFullPath string `json:"org_full_path,omitempty"`
	TeamID      string `json:"team_id,omitempty"`
	TeamName    string `json:"team_name,omitempty"`
}

// PermissionProvenance returns the monotonic effective role and all contributing grants.
type PermissionProvenance struct {
	PrincipalID   string                      `json:"principal_id"`
	Target        string                      `json:"target"`
	EffectiveRole Role                        `json:"effective_role"`
	Entries       []PermissionProvenanceEntry `json:"entries"`
}

// OrgInvitationStatus tracks the lifecycle state of an email-verified organization invitation.
type OrgInvitationStatus string

const (
	OrgInvitationStatusPending  OrgInvitationStatus = "pending"
	OrgInvitationStatusAccepted OrgInvitationStatus = "accepted"
	OrgInvitationStatusRevoked  OrgInvitationStatus = "revoked"
	OrgInvitationStatusExpired  OrgInvitationStatus = "expired"
)

// OrgInvitation represents a single-use, email-verified invitation to join a multi-member organization.
type OrgInvitation struct {
	ID         string              `json:"id"`
	TenantID   string              `json:"tenant_id"`
	OrgID      string              `json:"org_id"`
	Email      string              `json:"email"`
	Role       Role                `json:"role"`
	TokenHash  string              `json:"-"`
	InvitedBy  string              `json:"invited_by"`
	Status     OrgInvitationStatus `json:"status"`
	ExpiresAt  time.Time           `json:"expires_at"`
	CreatedAt  time.Time           `json:"created_at"`
	AcceptedAt *time.Time          `json:"accepted_at,omitempty"`
}

// OrgMembership binds a principal to an organization with a role and public/private visibility.
type OrgMembership struct {
	ID          string               `json:"id"`
	TenantID    string               `json:"tenant_id"`
	OrgID       string               `json:"org_id"`
	PrincipalID string               `json:"principal_id"`
	Role        Role                 `json:"role"`
	Visibility  MembershipVisibility `json:"visibility"`
	CreatedAt   time.Time            `json:"created_at"`
}

// OrgTeam represents a named team inside an organization.
type OrgTeam struct {
	ID          string         `json:"id"`
	TenantID    string         `json:"tenant_id"`
	OrgID       string         `json:"org_id"`
	Slug        string         `json:"slug"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Settings    map[string]any `json:"settings,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

// OrgTeamMember binds a principal to an organization team.
type OrgTeamMember struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	TeamID      string    `json:"team_id"`
	PrincipalID string    `json:"principal_id"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

// OrgScopeRole reports effective_org_role(principal, org) for one ancestor organization scope.
type OrgScopeRole struct {
	OrgID string `json:"org_id"`
	Role  Role   `json:"role"`
}

// ResolvedPrincipalForRepo carries per-scope org roles, repo_role, bounded ancestor team_ids,
// actor_kind, on_behalf_of, audit_view_scopes, and claims_epoch per ADR-0007 / platform-auth.md §4.10.
type ResolvedPrincipalForRepo struct {
	PrincipalID      string         `json:"principal_id"`
	ActorKind        ActorKind      `json:"actor_kind"`
	OnBehalfOf       string         `json:"on_behalf_of,omitempty"`
	RepoRole         Role           `json:"repo_role"`
	OrgRoles         []OrgScopeRole `json:"org_roles"`
	TeamIDs          []string       `json:"team_ids"`
	TeamIDsTruncated bool           `json:"team_ids_truncated"`
	AuditViewScopes  []string       `json:"audit_view_scopes"`
	ClaimsEpoch      int64          `json:"claims_epoch"`
}

// ResolvePrincipalsForRepoResponse is returned by POST /v1/auth/principals/resolve-for-repo.
type ResolvePrincipalsForRepoResponse struct {
	OrgAncestorIDs []string                   `json:"org_ancestor_ids"`
	Principals     []ResolvedPrincipalForRepo `json:"principals"`
}

// ExpandedTeamMember represents an active member of an organization team.
type ExpandedTeamMember struct {
	PrincipalID string    `json:"principal_id"`
	Username    string    `json:"username"`
	Email       string    `json:"email"`
	ActorKind   ActorKind `json:"actor_kind"`
	TeamRole    string    `json:"team_role"`
}

// ExpandedTeam holds a resolved team and its current active members.
type ExpandedTeam struct {
	TeamID  string               `json:"team_id"`
	OrgID   string               `json:"org_id"`
	Slug    string               `json:"slug"`
	Members []ExpandedTeamMember `json:"members"`
}

// ExpandTeamMembersResponse is returned by POST /v1/auth/teams/expand-members.
type ExpandTeamMembersResponse struct {
	Teams []ExpandedTeam `json:"teams"`
}

// ResolveSigningKeysRequest queries active GPG and SSH signing keys by fingerprint, email, or principal_id.
type ResolveSigningKeysRequest struct {
	Fingerprint string `json:"fingerprint,omitempty"`
	Email       string `json:"email,omitempty"`
	PrincipalID string `json:"principal_id,omitempty"`
}

// ResolvedSigningKey represents a signing-capable GPG or SSH public key belonging to an active principal.
type ResolvedSigningKey struct {
	ID                string    `json:"id"`
	Kind              string    `json:"kind"` // "gpg" | "ssh"
	PrincipalID       string    `json:"principal_id"`
	ActorKind         ActorKind `json:"actor_kind"`
	Fingerprint       string    `json:"fingerprint"`
	GPGKeyID          string    `json:"gpg_key_id,omitempty"`
	Algorithm         string    `json:"algorithm"`
	Emails            []string  `json:"emails,omitempty"`
	PublicKeyMaterial string    `json:"public_key_material"`
	KeyRevEpoch       int64     `json:"key_rev_epoch"`
	CreatedAt         time.Time `json:"created_at"`
}

// ResolveSigningKeysResponse is returned by POST /v1/auth/signing-keys/resolve.
type ResolveSigningKeysResponse struct {
	Keys []ResolvedSigningKey `json:"keys"`
}

// ContributionDaily tracks a principal's daily activity counts for a single repository.
type ContributionDaily struct {
	ID          string                 `json:"id"`
	TenantID    string                 `json:"tenant_id"`
	PrincipalID string                 `json:"principal_id"`
	Day         time.Time              `json:"day"`
	RepoID      string                 `json:"repo_id"`
	Visibility  ContributionVisibility `json:"visibility"`
	CommitCount int                    `json:"commit_count"`
	PRCount     int                    `json:"pr_count"`
	ReviewCount int                    `json:"review_count"`
	MergeCount  int                    `json:"merge_count"`
}
