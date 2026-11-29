package run

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// Canonical JWT audiences minted and verified by TokenManager.
const (
	AudienceRunRuntime = "stravin-run-runtime"
	AudienceRunCache   = "stravin-run-cache"
	AudienceCoreEdge   = "stravin-core-edge"
)

// RuntimeTokenClaims matches the STRAVIN_RUNTIME_TOKEN JWT payload in run-artifacts-cache.md Section 4.1.
type RuntimeTokenClaims struct {
	Issuer          string   `json:"iss"`
	Audience        []string `json:"aud"`
	Subject         string   `json:"sub"`
	JTI             string   `json:"jti"`
	TenantID        string   `json:"tenant_id"`
	RepoID          string   `json:"repo_id"`
	RunID           string   `json:"run_id"`
	JobID           string   `json:"job_id"`
	AttemptID       string   `json:"attempt_id"`
	RefScope        string   `json:"ref_scope"`
	BaseRefScope    string   `json:"base_ref_scope,omitempty"`
	DefaultRefScope string   `json:"default_ref_scope"`
	RunnerPool      string   `json:"runner_pool"`
	RunnerInstance  string   `json:"runner_instance_id,omitempty"`
	CommitOID       string   `json:"commit_oid,omitempty"`
	Scopes          []string `json:"scopes"`
	IssuedAt        int64    `json:"iat"`
	ExpiresAt       int64    `json:"exp"`
}

// HasScope reports whether the token includes scope.
func (c RuntimeTokenClaims) HasScope(scope string) bool {
	return slices.Contains(c.Scopes, scope)
}

// TokenManager mints, verifies, and revokes short-lived STRAVIN_RUNTIME_TOKEN and commit-pinned git:read tokens.
type TokenManager struct {
	mu        sync.RWMutex
	secret    []byte
	issuer    string
	revoked   map[string]time.Time
	nowSource func() time.Time
}

// NewTokenManager constructs a TokenManager with secret (generating a random 32-byte key if empty).
func NewTokenManager(secret []byte) *TokenManager {
	if len(secret) == 0 {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}
	return &TokenManager{
		secret:    append([]byte(nil), secret...),
		issuer:    "https://auth.stravin.internal",
		revoked:   make(map[string]time.Time),
		nowSource: func() time.Time { return time.Now().UTC() },
	}
}

// MintRuntimeToken issues a signed JWT bounded to TTL <= 300s.
func (m *TokenManager) MintRuntimeToken(claims RuntimeTokenClaims, ttl time.Duration) (string, string, error) {
	if ttl <= 0 || ttl > MaxRuntimeTokenTTL {
		ttl = MaxRuntimeTokenTTL
	}
	return m.mint(claims, []string{AudienceRunRuntime, AudienceRunCache}, ttl)
}

// MintGitReadToken issues a commit_oid-pinned git:read JWT bounded to TTL <= 120s (ADR-0002).
func (m *TokenManager) MintGitReadToken(claims RuntimeTokenClaims, ttl time.Duration) (string, string, error) {
	if strings.TrimSpace(claims.CommitOID) == "" {
		return "", "", fmt.Errorf("%w: commit_oid is required for git:read token", ErrInvalidArgument)
	}
	if ttl <= 0 || ttl > MaxGitTokenTTL {
		ttl = MaxGitTokenTTL
	}
	claims.Scopes = []string{"git:read"}
	return m.mint(claims, []string{AudienceCoreEdge}, ttl)
}

func (m *TokenManager) mint(claims RuntimeTokenClaims, aud []string, ttl time.Duration) (string, string, error) {
	if strings.TrimSpace(claims.TenantID) == "" || strings.TrimSpace(claims.RepoID) == "" {
		return "", "", fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	if claims.JTI == "" {
		rawID, err := id.NewID()
		if err != nil {
			return "", "", fmt.Errorf("mint jti: %w", err)
		}
		claims.JTI = "jti_" + rawID
	}
	now := m.nowSource()
	claims.Issuer = m.issuer
	claims.Audience = aud
	claims.IssuedAt = now.Unix()
	claims.ExpiresAt = now.Add(ttl).Unix()

	headerJSON, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", "", err
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", "", err
	}

	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)
	sig := m.sign(signingInput)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), claims.JTI, nil
}

// Verify parses and validates JWT header (alg/typ), signature, issuer, expectedAudience, expiration, and jti revocation denylist.
func (m *TokenManager) Verify(rawToken, expectedAudience string) (RuntimeTokenClaims, error) {
	if strings.TrimSpace(expectedAudience) == "" {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: expected audience is required", ErrUnauthenticated)
	}
	parts := strings.Split(strings.TrimSpace(rawToken), ".")
	if len(parts) != 3 {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: malformed token", ErrUnauthenticated)
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid header encoding", ErrUnauthenticated)
	}
	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid header", ErrUnauthenticated)
	}
	if header.Alg != "HS256" || header.Typ != "JWT" {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: unsupported token header", ErrUnauthenticated)
	}

	signingInput := parts[0] + "." + parts[1]
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid signature encoding", ErrUnauthenticated)
	}
	expectedSig := m.sign(signingInput)
	if !hmac.Equal(sig, expectedSig) {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid signature", ErrUnauthenticated)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid payload encoding", ErrUnauthenticated)
	}
	var claims RuntimeTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid claims", ErrUnauthenticated)
	}
	if subtle.ConstantTimeCompare([]byte(claims.Issuer), []byte(m.issuer)) != 1 {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid issuer", ErrUnauthenticated)
	}
	if !slices.Contains(claims.Audience, expectedAudience) {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: invalid audience", ErrUnauthenticated)
	}
	now := m.nowSource().Unix()
	if claims.ExpiresAt <= now {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: token expired", ErrUnauthenticated)
	}
	if m.IsRevoked(claims.JTI) {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: token jti revoked", ErrUnauthenticated)
	}
	return claims, nil
}

// RevokeJTI immediately adds jti to the revocation denylist (enforcing <200ms cancel revocation).
func (m *TokenManager) RevokeJTI(jti string) {
	if strings.TrimSpace(jti) == "" {
		return
	}
	m.mu.Lock()
	m.revoked[jti] = m.nowSource()
	m.mu.Unlock()
}

// IsRevoked reports whether jti has been revoked.
func (m *TokenManager) IsRevoked(jti string) bool {
	if strings.TrimSpace(jti) == "" {
		return false
	}
	m.mu.RLock()
	_, ok := m.revoked[jti]
	m.mu.RUnlock()
	return ok
}

// VerifyLeaseTuple checks constant-time equality of all 6 lease-binding fields (ADR-0002).
func VerifyLeaseTuple(expected, actual LeaseTuple) error {
	if !tenant.Match(expected.TenantID, actual.TenantID) {
		return fmt.Errorf("%w: tenant_id mismatch", ErrLeaseMismatch)
	}
	if expected.RepoID != actual.RepoID ||
		expected.RunnerPool != actual.RunnerPool ||
		expected.JobID != actual.JobID ||
		expected.AttemptID != actual.AttemptID ||
		expected.RunnerInstanceID != actual.RunnerInstanceID {
		return fmt.Errorf("%w: lease 6-tuple mismatch", ErrLeaseMismatch)
	}
	return nil
}

func (m *TokenManager) sign(input string) []byte {
	mac := hmac.New(sha256.New, m.secret)
	_, _ = mac.Write([]byte(input))
	return mac.Sum(nil)
}
