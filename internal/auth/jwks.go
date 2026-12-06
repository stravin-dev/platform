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

// JWTClaims matches stravin-dev/core's stravin-edge JWKSAuthenticator and ADR-0007 claims contract.
type JWTClaims struct {
	Iss              string         `json:"iss"`
	Sub              string         `json:"sub"`
	Aud              string         `json:"aud"`
	JTI              string         `json:"jti"`
	TenantID         string         `json:"tenant_id"`
	RepoID           string         `json:"repo_id,omitempty"`
	CommitOID        string         `json:"commit_oid,omitempty"`
	RefGlobs         []string       `json:"ref_globs,omitempty"`
	Scopes           []string       `json:"scopes"`
	ActorKind        ActorKind      `json:"actor_kind,omitempty"`
	OnBehalfOf       string         `json:"on_behalf_of,omitempty"`
	OrgRoles         []OrgScopeRole `json:"org_roles,omitempty"`
	RepoRole         Role           `json:"repo_role,omitempty"`
	TeamIDs          []string       `json:"team_ids,omitempty"`
	TeamIDsTruncated bool           `json:"team_ids_truncated,omitempty"`
	ClaimsEpoch      int64          `json:"claims_epoch,omitempty"`
	RevEpoch         int64          `json:"rev_epoch"`
	Iat              int64          `json:"iat"`
	Nbf              int64          `json:"nbf"`
	Exp              int64          `json:"exp"`
}

// MintTokenRequest specifies parameters for minting a short-lived JWT.
type MintTokenRequest struct {
	TenantID               string
	Subject                string
	Audience               string
	RepoID                 string
	CommitOID              string
	RefGlobs               []string
	Scopes                 []string
	ActorKind              ActorKind
	OnBehalfOf             string
	OrgRoles               []OrgScopeRole
	RepoRole               Role
	TeamIDs                []string
	TeamIDsTruncated       bool
	ClaimsEpoch            int64
	IncludePrincipalClaims bool
	RevEpoch               int64
	TTL                    time.Duration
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

// SigningKey is a polymorphic JWT signing and verification key (e.g., Ed25519 OKP or RFC 9864 AKP).
type SigningKey interface {
	KID() string
	Alg() string
	JWK() JWKDocument
	Sign(message []byte) ([]byte, error)
	Verify(message, signature []byte) bool
}

// Ed25519SigningKey is the default EdDSA (OKP / Ed25519) SigningKey implementation.
type Ed25519SigningKey struct {
	kid  string
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

// GenerateEd25519SigningKey generates a fresh Ed25519 SigningKey with a unique kid.
func GenerateEd25519SigningKey() (*Ed25519SigningKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 jwk: %w", err)
	}
	rawID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	return &Ed25519SigningKey{
		kid:  "key_" + rawID,
		pub:  pub,
		priv: priv,
	}, nil
}

// KID returns this key's unique JWK key identifier.
func (k *Ed25519SigningKey) KID() string { return k.kid }

// Alg returns the JWS algorithm identifier ("EdDSA").
func (k *Ed25519SigningKey) Alg() string { return "EdDSA" }

// JWK returns the RFC 7517 OKP public JWK representation.
func (k *Ed25519SigningKey) JWK() JWKDocument {
	return JWKDocument{
		Kty: "OKP",
		Crv: "Ed25519",
		Use: "sig",
		Alg: k.Alg(),
		Kid: k.kid,
		X:   base64.RawURLEncoding.EncodeToString(k.pub),
	}
}

// Sign signs message using Ed25519.
func (k *Ed25519SigningKey) Sign(message []byte) ([]byte, error) {
	if len(k.priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("invalid ed25519 private key")
	}
	return ed25519.Sign(k.priv, message), nil
}

// Verify verifies an Ed25519 signature over message.
func (k *Ed25519SigningKey) Verify(message, signature []byte) bool {
	if len(signature) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(k.pub, message, signature)
}

// JWKDocument represents an RFC 7517 / RFC 9864 public JWK entry compatible with stravin-edge.
type JWKDocument struct {
	Kty string `json:"kty"`
	Crv string `json:"crv,omitempty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	Pub string `json:"pub,omitempty"`
}

// JWKSDocument is the RFC 7517 JSON Web Key Set served at GET /.well-known/jwks.json.
type JWKSDocument struct {
	Keys []JWKDocument `json:"keys"`
}

// JWKSManager manages polymorphic signing keys with overlap-safe rotation and JWT minting.
type JWKSManager struct {
	issuer        string
	maxRetained   int
	now           func() time.Time
	mu            sync.RWMutex
	active        SigningKey
	retainedOrder []SigningKey
	byKID         map[string]SigningKey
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
		byKID:       make(map[string]SigningKey),
	}
	if _, err := m.Rotate(); err != nil {
		return nil, err
	}
	return m, nil
}

// Issuer returns the JWT issuer URI configured on this manager.
func (m *JWKSManager) Issuer() string { return m.issuer }

// ActiveKeyID returns the kid of the currently active signing key.
func (m *JWKSManager) ActiveKeyID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active == nil {
		return ""
	}
	return m.active.KID()
}

// Rotate generates a new active Ed25519 keypair while retaining prior keys
// up to maxRetained so in-flight tokens continue verifying smoothly.
func (m *JWKSManager) Rotate() (string, error) {
	sk, err := GenerateEd25519SigningKey()
	if err != nil {
		return "", err
	}
	return m.RotateWithKey(sk)
}

// RotateWithKey promotes key to active while retaining prior keys up to maxRetained,
// supporting mixed-algorithm keysets during rolling migrations.
func (m *JWKSManager) RotateWithKey(key SigningKey) (string, error) {
	if key == nil {
		return "", fmt.Errorf("%w: signing key is required", ErrInvalidInput)
	}
	kid := strings.TrimSpace(key.KID())
	alg := strings.TrimSpace(key.Alg())
	if kid == "" || kid != key.KID() || alg == "" || alg != key.Alg() || strings.EqualFold(alg, "none") {
		return "", fmt.Errorf("%w: signing key requires non-empty kid and valid alg", ErrInvalidInput)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.byKID[kid]; exists {
		return "", fmt.Errorf("%w: duplicate signing key kid %q", ErrInvalidInput, kid)
	}

	m.active = key
	m.retainedOrder = append([]SigningKey{key}, m.retainedOrder...)
	if len(m.retainedOrder) > m.maxRetained {
		m.retainedOrder = m.retainedOrder[:m.maxRetained]
	}
	m.byKID = make(map[string]SigningKey, len(m.retainedOrder))
	for _, k := range m.retainedOrder {
		m.byKID[k.KID()] = k
	}
	return kid, nil
}

// Document builds the RFC 7517 JWKS response containing active and retained public keys.
func (m *JWKSManager) Document() JWKSDocument {
	m.mu.RLock()
	defer m.mu.RUnlock()

	keys := make([]JWKDocument, 0, len(m.retainedOrder))
	for _, k := range m.retainedOrder {
		keys = append(keys, k.JWK())
	}
	return JWKSDocument{Keys: keys}
}

// MintToken signs a compact JWT using the active SigningKey matching stravin-edge's contract.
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

	hasPrincipalClaims := req.IncludePrincipalClaims ||
		len(req.OrgRoles) > 0 ||
		req.RepoRole != RoleNone ||
		len(req.TeamIDs) > 0 ||
		req.TeamIDsTruncated ||
		req.ClaimsEpoch > 0

	ttl := req.TTL
	if ttl <= 0 {
		if hasPrincipalClaims {
			ttl = MaxScopedCoreClaimsTokenTTL
		} else {
			ttl = MaxGitTokenTTL
		}
	}
	if hasPrincipalClaims && ttl > MaxScopedCoreClaimsTokenTTL {
		ttl = MaxScopedCoreClaimsTokenTTL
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

	var orgRoles []OrgScopeRole
	if len(req.OrgRoles) > 0 {
		orgRoles = append([]OrgScopeRole(nil), req.OrgRoles...)
	}
	var teamIDs []string
	if len(req.TeamIDs) > 0 {
		teamIDs = append([]string(nil), req.TeamIDs...)
	}

	claims := JWTClaims{
		Iss:              m.issuer,
		Sub:              subject,
		Aud:              audience,
		JTI:              jti,
		TenantID:         tenantID,
		RepoID:           strings.TrimSpace(req.RepoID),
		CommitOID:        strings.TrimSpace(req.CommitOID),
		RefGlobs:         append([]string(nil), req.RefGlobs...),
		Scopes:           append([]string(nil), req.Scopes...),
		ActorKind:        req.ActorKind,
		OnBehalfOf:       strings.TrimSpace(req.OnBehalfOf),
		OrgRoles:         orgRoles,
		RepoRole:         req.RepoRole,
		TeamIDs:          teamIDs,
		TeamIDsTruncated: req.TeamIDsTruncated,
		ClaimsEpoch:      req.ClaimsEpoch,
		RevEpoch:         req.RevEpoch,
		Iat:              now.Unix(),
		Nbf:              now.Unix(),
		Exp:              exp.Unix(),
	}

	m.mu.RLock()
	active := m.active
	m.mu.RUnlock()
	if active == nil {
		return MintedToken{}, fmt.Errorf("no active signing key")
	}

	headerJSON, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}{
		Alg: active.Alg(),
		Typ: "JWT",
		Kid: active.KID(),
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
	sig, err := active.Sign([]byte(signingInput))
	if err != nil {
		return MintedToken{}, fmt.Errorf("sign jwt: %w", err)
	}
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	return MintedToken{
		AccessToken: token,
		TokenType:   "Bearer",
		JTI:         jti,
		ExpiresIn:   int64(ttl.Seconds()),
		ExpiresAt:   exp,
		KeyID:       active.KID(),
	}, nil
}

// VerifyToken validates a compact JWT against this manager's active/retained keys by kid and alg.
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
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg == "" || strings.EqualFold(hdr.Alg, "none") || hdr.Kid == "" {
		return JWTClaims{}, fmt.Errorf("%w: invalid jwt header", ErrUnauthorized)
	}

	m.mu.RLock()
	key, ok := m.byKID[hdr.Kid]
	m.mu.RUnlock()
	if !ok {
		return JWTClaims{}, fmt.Errorf("%w: unknown kid %q", ErrUnauthorized, hdr.Kid)
	}
	if subtle.ConstantTimeCompare([]byte(hdr.Alg), []byte(key.Alg())) != 1 {
		return JWTClaims{}, fmt.Errorf("%w: jwt algorithm mismatch for kid %q", ErrUnauthorized, hdr.Kid)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return JWTClaims{}, fmt.Errorf("%w: invalid jwt signature encoding", ErrUnauthorized)
	}
	if !key.Verify([]byte(parts[0]+"."+parts[1]), sigBytes) {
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
