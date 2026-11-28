package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// Supported PAT scopes.
const (
	ScopeGitRead       = "git:read"
	ScopeGitWrite      = "git:write"
	ScopeGitBundleRead = "git:bundle:read"
	ScopeReviewRead    = "review:read"
	ScopeReviewWrite   = "review:write"
	ScopeAdmin         = "admin"
)

var allowedPATScopes = map[string]struct{}{
	ScopeGitRead:       {},
	ScopeGitWrite:      {},
	ScopeGitBundleRead: {},
	ScopeReviewRead:    {},
	ScopeReviewWrite:   {},
	ScopeAdmin:         {},
}

// GeneratePAT creates a high-entropy Personal Access Token with prefix "strv_pat_",
// returning the plaintext secret (shown once), display prefix, and SHA-256 hex digest.
func GeneratePAT() (plaintext, prefix, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", fmt.Errorf("generate pat entropy: %w", err)
	}
	plaintext = PATPrefix + base64.RawURLEncoding.EncodeToString(raw)
	prefix = plaintext[:len(PATPrefix)+6]
	hash = HashSecret(plaintext)
	return plaintext, prefix, hash, nil
}

// GenerateSessionSecret creates a high-entropy opaque session cookie secret and its SHA-256 hash.
func GenerateSessionSecret() (plaintext, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate session entropy: %w", err)
	}
	plaintext = "strv_ses_" + base64.RawURLEncoding.EncodeToString(raw)
	return plaintext, HashSecret(plaintext), nil
}

// GenerateInvitationToken creates a cryptographically random 32-byte single-use invitation token
// and returns its plaintext (sent only in the invite email event) and SHA-256 hex digest.
func GenerateInvitationToken() (plaintext, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate invitation entropy: %w", err)
	}
	plaintext = InvitationTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	return plaintext, HashSecret(plaintext), nil
}

// HashSecret computes the SHA-256 hex digest of a high-entropy bearer secret (PAT or session token).
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// ValidatePATScopes normalizes, deduplicates, and validates requested PAT scopes.
func ValidatePATScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		return nil, fmt.Errorf("%w: at least one scope is required", ErrInvalidInput)
	}
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if _, ok := allowedPATScopes[s]; !ok {
			return nil, fmt.Errorf("%w: unsupported scope %q", ErrInvalidInput, s)
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out, nil
}

// HasScope reports whether a token's granted scopes satisfy requiredScope (admin implies all).
func HasScope(granted []string, requiredScope string) bool {
	for _, s := range granted {
		if s == ScopeAdmin || s == requiredScope {
			return true
		}
	}
	return false
}
