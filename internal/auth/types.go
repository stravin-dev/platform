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
	ErrNotFound          = errors.New("auth: not found")
	ErrConflict          = errors.New("auth: already exists")
	ErrUnauthorized      = errors.New("auth: unauthorized")
	ErrForbidden         = errors.New("auth: forbidden")
	ErrInvalidInput      = errors.New("auth: invalid input")
	ErrTokenRevoked      = errors.New("auth: token revoked")
	ErrTokenExpired      = errors.New("auth: token expired")
	ErrPrincipalInactive = errors.New("auth: principal inactive")
)

// Canonical PAT prefix, cookie name, and token TTL defaults.
const (
	PATPrefix         = "strv_pat_"
	SessionCookie     = "stravin_session"
	DefaultIssuer     = "https://auth.stravin.internal"
	DefaultAudience   = "stravin-edge"
	MaxGitTokenTTL    = 120 * time.Second
	MaxServiceJWT     = 5 * time.Minute
	DefaultSessionTTL = 24 * time.Hour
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
