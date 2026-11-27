package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
)

// JWTClaims matches stravin-dev/core's stravin-edge JWKSAuthenticator claims contract.
type JWTClaims struct {
	Iss       string   `json:"iss"`
	Sub       string   `json:"sub"`
	Aud       string   `json:"aud"`
	JTI       string   `json:"jti"`
	TenantID  string   `json:"tenant_id"`
	RepoID    string   `json:"repo_id,omitempty"`
	CommitOID string   `json:"commit_oid,omitempty"`
	RefGlobs  []string `json:"ref_globs,omitempty"`
	Scopes    []string `json:"scopes"`
	RevEpoch  int64    `json:"rev_epoch"`
	Iat       int64    `json:"iat"`
	Nbf       int64    `json:"nbf"`
	Exp       int64    `json:"exp"`
}

// MintTokenRequest specifies parameters for minting a short-lived Ed25519 JWT.
type MintTokenRequest struct {
	TenantID  string
	Subject   string
	Audience  string
	RepoID    string
	CommitOID string
	RefGlobs  []string
	Scopes    []string
	RevEpoch  int64
	TTL       time.Duration
}

// MintedToken holds the signed compact JWS and its metadata.
type MintedToken struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	JTI         string    `json:"jti"`
	ExpiresIn   int64     `json:"expires_in"`
	ExpiresAt   time.Time `json:"expires_at"`
	KeyID       string    `json:"kid"`
}

type signingKey struct {
	kid       string
	pub       ed25519.PublicKey
	priv      ed25519.PrivateKey
	createdAt time.Time
}

// JWKDocument represents an RFC 7517 Ed25519 public JWK entry compatible with stravin-edge.
type JWKDocument struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	X   string `json:"x"`
}

// JWKSDocument is the RFC 7517 JSON Web Key Set served at GET /.well-known/jwks.json.
type JWKSDocument struct {
	Keys []JWKDocument `json:"keys"`
}

// JWKSManager manages Ed25519 signing keys with overlap-safe rotation and JWT minting.
type JWKSManager struct {
	issuer        string
	maxRetained   int
	now           func() time.Time
	mu            sync.RWMutex
	active        signingKey
	retainedOrder []signingKey
	byKID         map[string]ed25519.PublicKey
}

// NewJWKSManager creates a JWKSManager initialized with a fresh Ed25519 signing keypair.
func NewJWKSManager(issuer string, maxRetained int, nowFn func() time.Time) (*JWKSManager, error) {
	issuer = strings.TrimSpace(issuer)
	if issuer == "" {
		issuer = DefaultIssuer
	}
	if maxRetained < 2 {
		maxRetained = 3
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	m := &JWKSManager{
		issuer:      issuer,
		maxRetained: maxRetained,
		now:         nowFn,
		byKID:       make(map[string]ed25519.PublicKey),
	}
	if _, err := m.Rotate(); err != nil {
		return nil, err
	}
	return m, nil
}

// Issuer returns the JWT issuer URI configured on this manager.
func (m *JWKSManager) Issuer() string { return m.issuer }

// ActiveKeyID returns the kid of the currently active Ed25519 signing key.
func (m *JWKSManager) ActiveKeyID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active.kid
}

// Rotate generates a new active Ed25519 keypair while retaining prior public keys
// up to maxRetained so in-flight tokens continue verifying smoothly.
func (m *JWKSManager) Rotate() (string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", fmt.Errorf("generate ed25519 jwk: %w", err)
	}
	rawID, err := id.NewID()
	if err != nil {
		return "", err
	}
	sk := signingKey{
		kid:       "key_" + rawID,
		pub:       pub,
		priv:      priv,
		createdAt: m.now().UTC(),
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.active = sk
	m.retainedOrder = append([]signingKey{sk}, m.retainedOrder...)
	if len(m.retainedOrder) > m.maxRetained {
		m.retainedOrder = m.retainedOrder[:m.maxRetained]
	}
	m.byKID = make(map[string]ed25519.PublicKey, len(m.retainedOrder))
	for _, k := range m.retainedOrder {
		m.byKID[k.kid] = k.pub
	}
	return sk.kid, nil
}

// Document builds the RFC 7517 JWKS response containing active and retained public keys.
func (m *JWKSManager) Document() JWKSDocument {
	m.mu.RLock()
	defer m.mu.RUnlock()

	keys := make([]JWKDocument, 0, len(m.retainedOrder))
	for _, k := range m.retainedOrder {
		keys = append(keys, JWKDocument{
			Kty: "OKP",
			Crv: "Ed25519",
			Use: "sig",
			Alg: "EdDSA",
			Kid: k.kid,
			X:   base64.RawURLEncoding.EncodeToString(k.pub),
		})
	}
	return JWKSDocument{Keys: keys}
}

// MintToken signs a compact EdDSA JWT matching stravin-edge's JWKSAuthenticator contract.
func (m *JWKSManager) MintToken(req MintTokenRequest) (MintedToken, error) {
	tenantID := strings.TrimSpace(req.TenantID)
	subject := strings.TrimSpace(req.Subject)
	audience := strings.TrimSpace(req.Audience)
	if tenantID == "" || subject == "" {
		return MintedToken{}, fmt.Errorf("%w: tenant_id and subject are required", ErrInvalidInput)
	}
	if audience == "" {
		audience = DefaultAudience
	}
	if len(req.Scopes) == 0 {
		return MintedToken{}, fmt.Errorf("%w: scopes are required", ErrInvalidInput)
	}
	if req.CommitOID != "" && !isValidHexOID(req.CommitOID) {
		return MintedToken{}, fmt.Errorf("%w: invalid commit_oid", ErrInvalidInput)
	}

	ttl := req.TTL
	if ttl <= 0 {
		ttl = MaxGitTokenTTL
	}
	if req.CommitOID != "" && ttl > MaxGitTokenTTL {
		ttl = MaxGitTokenTTL
	}
	if ttl > MaxServiceJWT {
		ttl = MaxServiceJWT
	}

	rawJTI, err := id.NewID()
	if err != nil {
		return MintedToken{}, err
	}
	jti := "jti_" + rawJTI
	now := m.now().UTC()
	exp := now.Add(ttl)

	claims := JWTClaims{
		Iss:       m.issuer,
		Sub:       subject,
		Aud:       audience,
		JTI:       jti,
		TenantID:  tenantID,
		RepoID:    strings.TrimSpace(req.RepoID),
		CommitOID: strings.TrimSpace(req.CommitOID),
		RefGlobs:  append([]string(nil), req.RefGlobs...),
		Scopes:    append([]string(nil), req.Scopes...),
		RevEpoch:  req.RevEpoch,
		Iat:       now.Unix(),
		Nbf:       now.Unix(),
		Exp:       exp.Unix(),
	}

	m.mu.RLock()
	active := m.active
	m.mu.RUnlock()

	headerJSON, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}{
		Alg: "EdDSA",
		Typ: "JWT",
		Kid: active.kid,
	})
	if err != nil {
		return MintedToken{}, fmt.Errorf("marshal jwt header: %w", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return MintedToken{}, fmt.Errorf("marshal jwt claims: %w", err)
	}

	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)
	sig := ed25519.Sign(active.priv, []byte(signingInput))
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	return MintedToken{
		AccessToken: token,
		TokenType:   "Bearer",
		JTI:         jti,
		ExpiresIn:   int64(ttl.Seconds()),
		ExpiresAt:   exp,
		KeyID:       active.kid,
	}, nil
}

// VerifyToken validates a compact EdDSA JWT against this manager's active/retained public keys.
func (m *JWKSManager) VerifyToken(token, expectedAudience string) (JWTClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return JWTClaims{}, fmt.Errorf("%w: malformed jwt", ErrUnauthorized)
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return JWTClaims{}, fmt.Errorf("%w: decode jwt header", ErrUnauthorized)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "EdDSA" || hdr.Kid == "" {
		return JWTClaims{}, fmt.Errorf("%w: invalid jwt header", ErrUnauthorized)
	}

	m.mu.RLock()
	pub, ok := m.byKID[hdr.Kid]
	m.mu.RUnlock()
	if !ok {
		return JWTClaims{}, fmt.Errorf("%w: unknown kid %q", ErrUnauthorized, hdr.Kid)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return JWTClaims{}, fmt.Errorf("%w: invalid jwt signature encoding", ErrUnauthorized)
	}
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sigBytes) {
		return JWTClaims{}, fmt.Errorf("%w: jwt signature verification failed", ErrUnauthorized)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return JWTClaims{}, fmt.Errorf("%w: decode jwt claims", ErrUnauthorized)
	}
	var claims JWTClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return JWTClaims{}, fmt.Errorf("%w: parse jwt claims", ErrUnauthorized)
	}

	if subtle.ConstantTimeCompare([]byte(claims.Iss), []byte(m.issuer)) != 1 {
		return JWTClaims{}, fmt.Errorf("%w: issuer mismatch", ErrUnauthorized)
	}
	if expectedAudience != "" && subtle.ConstantTimeCompare([]byte(claims.Aud), []byte(expectedAudience)) != 1 {
		return JWTClaims{}, fmt.Errorf("%w: audience mismatch", ErrUnauthorized)
	}
	now := m.now().UTC().Unix()
	if claims.Exp <= now {
		return JWTClaims{}, ErrTokenExpired
	}
	if claims.Nbf > now {
		return JWTClaims{}, fmt.Errorf("%w: token not yet valid", ErrUnauthorized)
	}
	return claims, nil
}

func isValidHexOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	for i := range len(oid) {
		c := oid[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
