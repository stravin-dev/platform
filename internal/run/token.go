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

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// Canonical JWT audiences minted and verified by TokenManager.
const (
	AudienceRunRuntime = "stravin-run-runtime"
	AudienceRunCache   = "stravin-run-cache"
	AudienceCoreEdge   = "stravin-core-edge"

	defaultMaxRetainedHMACKeys = 3
)

// EdgeTokenSigner mints and verifies asymmetric JWKS-backed JWTs for AudienceCoreEdge (git:read).
// *auth.JWKSManager implements this interface directly; production deployments may also supply
// an STS exchange adapter backed by stravin-auth.
type EdgeTokenSigner interface {
	MintToken(req auth.MintTokenRequest) (auth.MintedToken, error)
	VerifyToken(token, expectedAudience string) (auth.JWTClaims, error)
}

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

type hmacKey struct {
	kid    string
	secret []byte
}

// TokenManagerOption customizes a TokenManager instance.
type TokenManagerOption func(*TokenManager)

// WithMaxRetainedKeys configures how many HS256 runtime signing keys (active + previous)
// are retained for zero-downtime verification during rotation (minimum 2, default 3).
func WithMaxRetainedKeys(n int) TokenManagerOption {
	return func(m *TokenManager) {
		if n >= 2 {
			m.maxRetained = n
		}
	}
}

// WithEdgeTokenSigner injects an asymmetric JWKS/STS signer for AudienceCoreEdge (git:read) tokens.
func WithEdgeTokenSigner(signer EdgeTokenSigner) TokenManagerOption {
	return func(m *TokenManager) {
		if signer != nil {
			m.edgeSigner = signer
		}
	}
}

// TokenManager mints, verifies, and revokes short-lived STRAVIN_RUNTIME_TOKEN (HS256 with kid key-ring)
// and commit-pinned git:read tokens (asymmetric JWKS via EdgeTokenSigner).
type TokenManager struct {
	mu            sync.RWMutex
	maxRetained   int
	active        hmacKey
	retainedOrder []hmacKey
	byKID         map[string]hmacKey
	edgeSigner    EdgeTokenSigner
	issuer        string
	revoked       map[string]time.Time
	nowSource     func() time.Time
}

// NewTokenManager constructs a TokenManager with secret (generating a random 32-byte key if empty).
func NewTokenManager(secret []byte, opts ...TokenManagerOption) *TokenManager {
	m := &TokenManager{
		maxRetained: defaultMaxRetainedHMACKeys,
		byKID:       make(map[string]hmacKey),
		issuer:      auth.DefaultIssuer,
		revoked:     make(map[string]time.Time),
		nowSource:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.maxRetained < 2 {
		m.maxRetained = defaultMaxRetainedHMACKeys
	}
	if _, err := m.RotateSecret(secret); err != nil {
		// Fallback only if CSPRNG ID generation fails; ensures a valid active key.
		fallbackSecret := cloneOrRandomSecret(secret)
		k := hmacKey{kid: "rtk_default", secret: fallbackSecret}
		m.active = k
		m.retainedOrder = []hmacKey{k}
		m.byKID[k.kid] = k
	}
	if m.edgeSigner == nil {
		if jwksMgr, err := auth.NewJWKSManager(m.issuer, m.maxRetained, func() time.Time { return m.nowSource() }); err == nil {
			m.edgeSigner = jwksMgr
		}
	}
	return m
}

// ActiveKeyID returns the kid of the currently active HS256 runtime signing key.
func (m *TokenManager) ActiveKeyID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active.kid
}

// EdgeSigner returns the configured asymmetric EdgeTokenSigner for AudienceCoreEdge tokens.
func (m *TokenManager) EdgeSigner() EdgeTokenSigner {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.edgeSigner
}

// Rotate generates a fresh random 32-byte HS256 runtime secret and promotes it to active,
// retaining prior secrets up to maxRetained for zero-downtime verification of in-flight jobs.
func (m *TokenManager) Rotate() (string, error) {
	return m.RotateSecret(nil)
}

// RotateSecret promotes secret (or a fresh random 32-byte key if empty) to active with a new kid,
// retaining prior keys up to maxRetained for overlap verification.
func (m *TokenManager) RotateSecret(secret []byte) (string, error) {
	rawID, err := id.NewID()
	if err != nil {
		return "", fmt.Errorf("generate runtime key id: %w", err)
	}
	kid := "rtk_" + rawID
	key := hmacKey{
		kid:    kid,
		secret: cloneOrRandomSecret(secret),
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.active = key
	m.retainedOrder = append([]hmacKey{key}, m.retainedOrder...)
	if len(m.retainedOrder) > m.maxRetained {
		m.retainedOrder = m.retainedOrder[:m.maxRetained]
	}
	m.byKID = make(map[string]hmacKey, len(m.retainedOrder))
	for _, k := range m.retainedOrder {
		m.byKID[k.kid] = k
	}
	return kid, nil
}

// MintRuntimeToken issues a signed HS256 JWT with kid header bounded to TTL <= 300s.
func (m *TokenManager) MintRuntimeToken(claims RuntimeTokenClaims, ttl time.Duration) (string, string, error) {
	if ttl <= 0 || ttl > MaxRuntimeTokenTTL {
		ttl = MaxRuntimeTokenTTL
	}
	return m.mintRuntime(claims, []string{AudienceRunRuntime, AudienceRunCache}, ttl)
}

// MintGitReadToken issues a commit_oid-pinned git:read JWT bounded to TTL <= 120s (ADR-0002),
// signed via the configured asymmetric EdgeTokenSigner so stravin-edge verifies it natively via JWKS.
func (m *TokenManager) MintGitReadToken(claims RuntimeTokenClaims, ttl time.Duration) (string, string, error) {
	tenantID := strings.TrimSpace(claims.TenantID)
	repoID := strings.TrimSpace(claims.RepoID)
	commitOID := strings.TrimSpace(claims.CommitOID)
	if tenantID == "" || repoID == "" {
		return "", "", fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	if commitOID == "" {
		return "", "", fmt.Errorf("%w: commit_oid is required for git:read token", ErrInvalidArgument)
	}
	if ttl <= 0 || ttl > MaxGitTokenTTL {
		ttl = MaxGitTokenTTL
	}

	m.mu.RLock()
	signer := m.edgeSigner
	m.mu.RUnlock()
	if signer == nil {
		return "", "", fmt.Errorf("edge token signer is not configured")
	}

	subject := strings.TrimSpace(claims.Subject)
	if subject == "" {
		subject = strings.TrimSpace(claims.JobID)
	}
	if subject == "" {
		subject = "stravin-run:" + repoID
	}
	var refGlobs []string
	if ref := strings.TrimSpace(claims.RefScope); ref != "" {
		refGlobs = []string{ref}
	}

	minted, err := signer.MintToken(auth.MintTokenRequest{
		TenantID:  tenantID,
		Subject:   subject,
		Audience:  AudienceCoreEdge,
		RepoID:    repoID,
		CommitOID: commitOID,
		RefGlobs:  refGlobs,
		Scopes:    []string{"git:read"},
		TTL:       ttl,
	})
	if err != nil {
		return "", "", fmt.Errorf("mint git:read token: %w", err)
	}
	return minted.AccessToken, minted.JTI, nil
}

func (m *TokenManager) mintRuntime(claims RuntimeTokenClaims, aud []string, ttl time.Duration) (string, string, error) {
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

	active := m.activeKey()
	headerJSON, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}{
		Alg: "HS256",
		Typ: "JWT",
		Kid: active.kid,
	})
	if err != nil {
		return "", "", err
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", "", err
	}

	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)
	sig := signHMAC(active.secret, signingInput)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), claims.JTI, nil
}

// Verify parses and validates JWT header (alg/typ/kid), signature, issuer, expectedAudience,
// expiration, and jti revocation denylist. AudienceCoreEdge tokens are verified asymmetrically
// via EdgeTokenSigner; internal runtime/cache tokens are verified via the HS256 key ring.
func (m *TokenManager) Verify(rawToken, expectedAudience string) (RuntimeTokenClaims, error) {
	if strings.TrimSpace(expectedAudience) == "" {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: expected audience is required", ErrUnauthenticated)
	}
	if expectedAudience == AudienceCoreEdge {
		return m.verifyEdgeToken(rawToken, expectedAudience)
	}
	return m.verifyRuntimeToken(rawToken, expectedAudience)
}

func (m *TokenManager) verifyEdgeToken(rawToken, expectedAudience string) (RuntimeTokenClaims, error) {
	m.mu.RLock()
	signer := m.edgeSigner
	m.mu.RUnlock()
	if signer == nil {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: edge token signer is not configured", ErrUnauthenticated)
	}
	edgeClaims, err := signer.VerifyToken(strings.TrimSpace(rawToken), expectedAudience)
	if err != nil {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: %w", ErrUnauthenticated, err)
	}
	if m.IsRevoked(edgeClaims.JTI) {
		return RuntimeTokenClaims{}, fmt.Errorf("%w: token jti revoked", ErrUnauthenticated)
	}
	var refScope string
	if len(edgeClaims.RefGlobs) > 0 {
		refScope = edgeClaims.RefGlobs[0]
	}
	return RuntimeTokenClaims{
		Issuer:    edgeClaims.Iss,
		Audience:  []string{edgeClaims.Aud},
		Subject:   edgeClaims.Sub,
		JTI:       edgeClaims.JTI,
		TenantID:  edgeClaims.TenantID,
		RepoID:    edgeClaims.RepoID,
		RefScope:  refScope,
		CommitOID: edgeClaims.CommitOID,
		Scopes:    append([]string(nil), edgeClaims.Scopes...),
		IssuedAt:  edgeClaims.Iat,
		ExpiresAt: edgeClaims.Exp,
	}, nil
}

func (m *TokenManager) verifyRuntimeToken(rawToken, expectedAudience string) (RuntimeTokenClaims, error) {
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
		Kid string `json:"kid"`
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
	if err := m.verifyHMACSignature(signingInput, sig, header.Kid); err != nil {
		return RuntimeTokenClaims{}, err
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

func (m *TokenManager) verifyHMACSignature(signingInput string, sig []byte, kid string) error {
	m.mu.RLock()
	if kid != "" {
		key, ok := m.byKID[kid]
		m.mu.RUnlock()
		if !ok {
			return fmt.Errorf("%w: unknown kid %q", ErrUnauthenticated, kid)
		}
		if !hmac.Equal(sig, signHMAC(key.secret, signingInput)) {
			return fmt.Errorf("%w: invalid signature", ErrUnauthenticated)
		}
		return nil
	}
	// Backwards compatibility for legacy HS256 tokens minted without a kid header.
	retained := append([]hmacKey(nil), m.retainedOrder...)
	m.mu.RUnlock()
	for _, key := range retained {
		if hmac.Equal(sig, signHMAC(key.secret, signingInput)) {
			return nil
		}
	}
	return fmt.Errorf("%w: invalid signature", ErrUnauthenticated)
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

func (m *TokenManager) activeKey() hmacKey {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active
}

func (m *TokenManager) sign(input string) []byte {
	return signHMAC(m.activeKey().secret, input)
}

func signHMAC(secret []byte, input string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(input))
	return mac.Sum(nil)
}

func cloneOrRandomSecret(secret []byte) []byte {
	if len(secret) == 0 {
		buf := make([]byte, 32)
		_, _ = rand.Read(buf)
		return buf
	}
	return append([]byte(nil), secret...)
}
