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
	ErrNotFound            = errors.New("auth: not found")
	ErrConflict            = errors.New("auth: already exists")
	ErrUnauthorized        = errors.New("auth: unauthorized")
	ErrForbidden           = errors.New("auth: forbidden")
	ErrInvalidInput        = errors.New("auth: invalid input")
	ErrTokenRevoked        = errors.New("auth: token revoked")
	ErrTokenExpired        = errors.New("auth: token expired")
	ErrPrincipalInactive   = errors.New("auth: principal inactive")
	ErrBlockedSSRF         = errors.New("auth: blocked ssrf target")
	ErrAccountLinkRequired = errors.New("auth: ACCOUNT_LINK_REQUIRED")
)

// Canonical PAT prefix, cookie name, and token TTL defaults.
const (
	PATPrefix         = "strv_pat_"
	SCIMTokenPrefix   = "strv_scim_" //#nosec G101 -- public bearer token prefix, not a secret
	SessionCookie     = "stravin_session"
	DefaultIssuer     = "https://auth.stravin.internal"
	DefaultAudience   = "stravin-edge"
	MaxGitTokenTTL    = 120 * time.Second
	MaxServiceJWT     = 5 * time.Minute
	DefaultSessionTTL = 24 * time.Hour
	DefaultSSOStateTT = 10 * time.Minute
)

// Principal represents a tenant-scoped local user or service identity.
type Principal struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	Username      string    `json:"username"`
	Email         string    `json:"email"`
	EmailVerified bool      `json:"email_verified"`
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
