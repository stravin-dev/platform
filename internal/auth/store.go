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
	GetSSHKeyByFingerprint(ctx context.Context, tenantID, fingerprint string) (SSHPublicKey, error)
	DeleteSSHKey(ctx context.Context, tenantID, keyID string) error

	// GPG Public Keys
	CreateGPGKey(ctx context.Context, k GPGPublicKey) error
	ListGPGKeys(ctx context.Context, tenantID, principalID string) ([]GPGPublicKey, error)
	DeleteGPGKey(ctx context.Context, tenantID, keyID string) error

	// Personal Access Tokens
	CreatePAT(ctx context.Context, t PersonalAccessToken) error
	ListPATs(ctx context.Context, tenantID, principalID string) ([]PersonalAccessToken, error)
	GetPATByHash(ctx context.Context, tenantID, tokenHash string) (PersonalAccessToken, error)
	RevokePAT(ctx context.Context, tenantID, tokenID string, revokedAt time.Time) error
	RevokeAllPrincipalPATs(ctx context.Context, tenantID, principalID string, revokedAt time.Time) error

	// Coarse RBAC Role Bindings
	UpsertRoleBinding(ctx context.Context, b RoleBinding) error
	DeleteRoleBinding(ctx context.Context, tenantID, principalID, repoID string) error
	GetEffectiveRole(ctx context.Context, tenantID, principalID, repoID string) (Role, error)
}
