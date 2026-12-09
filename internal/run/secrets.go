package run

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// SecretScope identifies whether a workflow secret belongs to an organization or a repository.
type SecretScope string

const (
	// SecretScopeOrg scopes a secret to an organization.
	SecretScopeOrg SecretScope = "org"
	// SecretScopeRepo scopes a secret to a single repository.
	SecretScopeRepo SecretScope = "repo"

	// MaxSecretNameLength caps normalized secret names at 128 characters.
	MaxSecretNameLength = 128
	// MaxSecretValueBytes caps plaintext secret values at 64 KiB.
	MaxSecretValueBytes = 64 << 10
)

var validSecretNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)

// SecretMetadata is the write-only public metadata projection of a stored secret.
// Plaintext and ciphertext values are NEVER exposed on this struct.
type SecretMetadata struct {
	ID        string      `json:"id"`
	TenantID  string      `json:"tenant_id"`
	Scope     SecretScope `json:"scope"`
	ScopeID   string      `json:"scope_id"`
	Name      string      `json:"name"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// StoredSecret holds the persisted metadata and AES-256-GCM ciphertext of a secret.
// Ciphertext is explicitly tagged json:"-" so it cannot accidentally leak via JSON serialization.
type StoredSecret struct {
	SecretMetadata
	Ciphertext []byte `json:"-"`
}

// NormalizeSecretName trims, uppercases, and validates a workflow secret name.
func NormalizeSecretName(raw string) (string, error) {
	name := strings.ToUpper(strings.TrimSpace(raw))
	if name == "" {
		return "", fmt.Errorf("%w: secret name is required", ErrInvalidArgument)
	}
	if len(name) > MaxSecretNameLength {
		return "", fmt.Errorf("%w: secret name exceeds %d characters", ErrInvalidArgument, MaxSecretNameLength)
	}
	if !validSecretNameRe.MatchString(name) {
		return "", fmt.Errorf("%w: secret name %q must match ^[A-Z_][A-Z0-9_]*$", ErrInvalidArgument, name)
	}
	return name, nil
}

func validateSecretScope(scope SecretScope, scopeID string) (string, error) {
	if scope != SecretScopeOrg && scope != SecretScopeRepo {
		return "", fmt.Errorf("%w: invalid secret scope %q", ErrInvalidArgument, scope)
	}
	trimmed := strings.TrimSpace(scopeID)
	if trimmed == "" {
		return "", fmt.Errorf("%w: secret scope_id is required", ErrInvalidArgument)
	}
	return trimmed, nil
}

// UpsertSecret validates, encrypts at rest with AES-256-GCM + AAD, and stores an org or repo secret.
// Returns write-only SecretMetadata (never the plaintext or ciphertext).
func (s *Service) UpsertSecret(ctx context.Context, scope SecretScope, scopeID, name, plaintextValue string) (SecretMetadata, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SecretMetadata{}, err
	}
	scopeID, err = validateSecretScope(scope, scopeID)
	if err != nil {
		return SecretMetadata{}, err
	}
	normalizedName, err := NormalizeSecretName(name)
	if err != nil {
		return SecretMetadata{}, err
	}
	if strings.TrimSpace(plaintextValue) == "" {
		return SecretMetadata{}, fmt.Errorf("%w: secret value is required", ErrInvalidArgument)
	}
	if len(plaintextValue) > MaxSecretValueBytes {
		return SecretMetadata{}, fmt.Errorf("%w: secret value exceeds %d bytes", ErrPayloadTooLarge, MaxSecretValueBytes)
	}
	if s.secretCipher == nil {
		return SecretMetadata{}, fmt.Errorf("secret cipher is not configured")
	}

	aad := SecretAAD(tenantID, scope, scopeID, normalizedName)
	ciphertext, err := s.secretCipher.Encrypt([]byte(plaintextValue), aad)
	if err != nil {
		return SecretMetadata{}, fmt.Errorf("encrypt secret: %w", err)
	}

	secUUID, err := id.NewID()
	if err != nil {
		return SecretMetadata{}, fmt.Errorf("generate secret id: %w", err)
	}
	now := time.Now().UTC()
	stored := StoredSecret{
		SecretMetadata: SecretMetadata{
			ID:        "sec-" + secUUID,
			TenantID:  tenantID,
			Scope:     scope,
			ScopeID:   scopeID,
			Name:      normalizedName,
			CreatedAt: now,
			UpdatedAt: now,
		},
		Ciphertext: ciphertext,
	}
	return s.store.UpsertSecret(ctx, stored)
}

// ListSecrets returns write-only metadata for all secrets in the given org or repo scope.
func (s *Service) ListSecrets(ctx context.Context, scope SecretScope, scopeID string) ([]SecretMetadata, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	scopeID, err = validateSecretScope(scope, scopeID)
	if err != nil {
		return nil, err
	}
	items, err := s.store.ListSecrets(ctx, tenantID, scope, scopeID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []SecretMetadata{}
	}
	return items, nil
}

// DeleteSecret removes an org or repo secret by normalized name.
func (s *Service) DeleteSecret(ctx context.Context, scope SecretScope, scopeID, name string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	scopeID, err = validateSecretScope(scope, scopeID)
	if err != nil {
		return err
	}
	normalizedName, err := NormalizeSecretName(name)
	if err != nil {
		return err
	}
	return s.store.DeleteSecret(ctx, tenantID, scope, scopeID, normalizedName)
}

// ResolveSecretValue decrypts a stored secret for internal runner execution.
// This method is NEVER exposed on any public HTTP GET endpoint.
func (s *Service) ResolveSecretValue(ctx context.Context, scope SecretScope, scopeID, name string) (string, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return "", err
	}
	scopeID, err = validateSecretScope(scope, scopeID)
	if err != nil {
		return "", err
	}
	normalizedName, err := NormalizeSecretName(name)
	if err != nil {
		return "", err
	}
	if s.secretCipher == nil {
		return "", fmt.Errorf("secret cipher is not configured")
	}
	stored, err := s.store.GetSecret(ctx, tenantID, scope, scopeID, normalizedName)
	if err != nil {
		return "", err
	}
	aad := SecretAAD(tenantID, scope, scopeID, normalizedName)
	plaintext, err := s.secretCipher.Decrypt(stored.Ciphertext, aad)
	if err != nil {
		return "", fmt.Errorf("decrypt secret: %w", err)
	}
	return string(plaintext), nil
}
