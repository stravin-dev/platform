package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
)

const (
	// MergeTokenIssuer is the canonical iss claim for Gate Merge Tokens (ADR-0007 §0.2).
	MergeTokenIssuer = "stravin-gate" //nolint:gosec // JWT issuer identifier, not a credential

	// MaxMergeTokenTTL caps Gate Merge Token validity at 60 seconds (ADR-0007 §0.2).
	MaxMergeTokenTTL = 60 * time.Second
)

// GateJWKDocument represents a public key entry in Gate's RFC 7517 JWKS endpoint.
type GateJWKDocument struct {
	Kty string `json:"kty"`
	Crv string `json:"crv,omitempty"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	X   string `json:"x,omitempty"`
	Pub string `json:"pub,omitempty"`
}

// GateJWKSDocument is the RFC 7517 JWKS response published by stravin-gate for Core verification.
type GateJWKSDocument struct {
	Keys []GateJWKDocument `json:"keys"`
}

// MergeSigningKey abstracts the signing algorithm for crypto-agile Gate Merge Tokens (Ed25519 default, PQC-ready).
type MergeSigningKey interface {
	KID() string
	Alg() string
	JWK() GateJWKDocument
	Sign(signingInput []byte) ([]byte, error)
	Verify(signingInput, sig []byte) bool
}

// Ed25519MergeSigningKey implements MergeSigningKey using Ed25519 (EdDSA).
type Ed25519MergeSigningKey struct {
	kid  string
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

// GenerateEd25519MergeSigningKey generates a fresh Ed25519 signing keypair with a deterministic fingerprint kid.
func GenerateEd25519MergeSigningKey() (*Ed25519MergeSigningKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 merge key: %w", err)
	}
	sum := sha256.Sum256(pub)
	return &Ed25519MergeSigningKey{
		kid:  "gate_k_" + hex.EncodeToString(sum[:8]),
		pub:  pub,
		priv: priv,
	}, nil
}

func (k *Ed25519MergeSigningKey) KID() string { return k.kid }
func (k *Ed25519MergeSigningKey) Alg() string { return "EdDSA" }

func (k *Ed25519MergeSigningKey) JWK() GateJWKDocument {
	return GateJWKDocument{
		Kty: "OKP",
		Crv: "Ed25519",
		Alg: "EdDSA",
		Use: "sig",
		Kid: k.kid,
		X:   base64.RawURLEncoding.EncodeToString(k.pub),
	}
}

func (k *Ed25519MergeSigningKey) Sign(signingInput []byte) ([]byte, error) {
	return ed25519.Sign(k.priv, signingInput), nil
}

func (k *Ed25519MergeSigningKey) Verify(signingInput, sig []byte) bool {
	return ed25519.Verify(k.pub, signingInput, sig)
}

// MergeTokenClaims is the JWT payload pinned to the exact Git transition Gate evaluated (ADR-0007 §0.2).
type MergeTokenClaims struct {
	Issuer                string `json:"iss"`
	TenantID              string `json:"tenant_id"`
	RepoID                string `json:"repo_id"`
	TargetRef             string `json:"target_ref"`
	ExpectedBaseOID       string `json:"expected_base_oid"`
	EvaluatedHeadOID      string `json:"evaluated_head_oid"`
	ResultOID             string `json:"result_oid"`
	DecisionID            string `json:"decision_id"`
	EvaluatedPolicyDigest string `json:"evaluated_policy_digest"`
	JTI                   string `json:"jti"`
	IssuedAt              int64  `json:"iat"`
	ExpiresAt             int64  `json:"exp"`
}

// MintMergeTokenRequest supplies the transition fields to bind into a short-lived single-use Gate Merge Token.
type MintMergeTokenRequest struct {
	TenantID              string
	RepoID                string
	TargetRef             string
	ExpectedBaseOID       string
	EvaluatedHeadOID      string
	ResultOID             string
	DecisionID            string
	EvaluatedPolicyDigest string
	TTL                   time.Duration
}

// MintedMergeToken returns the signed compact JWT and its parsed claims.
type MintedMergeToken struct {
	Token  string
	Claims MergeTokenClaims
}

// JWKSManager manages crypto-agile Gate merge signing keys with overlap-safe rotation and JWT minting.
type JWKSManager struct {
	issuer        string
	maxRetained   int
	now           func() time.Time
	mu            sync.RWMutex
	active        MergeSigningKey
	retainedOrder []MergeSigningKey
	byKID         map[string]MergeSigningKey
}

// NewJWKSManager creates a JWKSManager initialized with a fresh Ed25519 signing key.
func NewJWKSManager(issuer string, maxRetained int, nowFn func() time.Time) (*JWKSManager, error) {
	issuer = strings.TrimSpace(issuer)
	if issuer == "" {
		issuer = MergeTokenIssuer
	}
	if maxRetained < 2 {
		maxRetained = 3
	}
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	m := &JWKSManager{
		issuer:      issuer,
		maxRetained: maxRetained,
		now:         nowFn,
		byKID:       make(map[string]MergeSigningKey),
	}
	if _, err := m.Rotate(); err != nil {
		return nil, err
	}
	return m, nil
}

// Rotate generates a fresh Ed25519 keypair and promotes it while retaining prior keys up to maxRetained.
func (m *JWKSManager) Rotate() (string, error) {
	sk, err := GenerateEd25519MergeSigningKey()
	if err != nil {
		return "", err
	}
	return m.RotateWithKey(sk)
}

// RotateWithKey promotes a custom MergeSigningKey (supports mixed-algorithm / PQC rolling migrations).
func (m *JWKSManager) RotateWithKey(key MergeSigningKey) (string, error) {
	if key == nil {
		return "", fmt.Errorf("%w: signing key is required", ErrInvalidArgument)
	}
	kid := strings.TrimSpace(key.KID())
	alg := strings.TrimSpace(key.Alg())
	if kid == "" || alg == "" || strings.EqualFold(alg, "none") {
		return "", fmt.Errorf("%w: signing key requires non-empty kid and valid alg", ErrInvalidArgument)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.byKID[kid]; exists {
		return "", fmt.Errorf("%w: duplicate signing key kid %q", ErrInvalidArgument, kid)
	}
	m.active = key
	m.retainedOrder = append([]MergeSigningKey{key}, m.retainedOrder...)
	if len(m.retainedOrder) > m.maxRetained {
		m.retainedOrder = m.retainedOrder[:m.maxRetained]
	}
	m.byKID = make(map[string]MergeSigningKey, len(m.retainedOrder))
	for _, k := range m.retainedOrder {
		m.byKID[k.KID()] = k
	}
	return kid, nil
}

// Document returns the RFC 7517 JWKS containing active and retained public keys.
func (m *JWKSManager) Document() GateJWKSDocument {
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := make([]GateJWKDocument, 0, len(m.retainedOrder))
	for _, k := range m.retainedOrder {
		keys = append(keys, k.JWK())
	}
	return GateJWKSDocument{Keys: keys}
}

// ActiveKey returns the current active agile signing key (used for merge tokens and PolicyData envelopes).
func (m *JWKSManager) ActiveKey() (MergeSigningKey, error) {
	if m == nil {
		return nil, errors.New("gate JWKS manager is not configured")
	}
	m.mu.RLock()
	key := m.active
	m.mu.RUnlock()
	if key == nil {
		return nil, errors.New("no active gate signing key")
	}
	return key, nil
}

// KeyByID returns a retained signing key matching kid, if present.
func (m *JWKSManager) KeyByID(kid string) (MergeSigningKey, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	key, ok := m.byKID[strings.TrimSpace(kid)]
	m.mu.RUnlock()
	return key, ok
}

// MintMergeToken signs a short-lived (<= 60s), single-use Gate Merge Token (ADR-0007 §0.2).
func (m *JWKSManager) MintMergeToken(req MintMergeTokenRequest) (MintedMergeToken, error) {
	if m == nil {
		return MintedMergeToken{}, errors.New("gate JWKS manager is not configured")
	}
	if strings.TrimSpace(req.TenantID) == "" ||
		strings.TrimSpace(req.RepoID) == "" ||
		strings.TrimSpace(req.TargetRef) == "" ||
		strings.TrimSpace(req.ExpectedBaseOID) == "" ||
		strings.TrimSpace(req.ResultOID) == "" ||
		strings.TrimSpace(req.DecisionID) == "" {
		return MintedMergeToken{}, fmt.Errorf("%w: merge token requires tenant_id, repo_id, target_ref, expected_base_oid, result_oid, and decision_id", ErrInvalidArgument)
	}

	ttl := req.TTL
	if ttl <= 0 || ttl > MaxMergeTokenTTL {
		ttl = MaxMergeTokenTTL
	}
	now := m.now().UTC()
	rawJTI, err := id.NewID()
	if err != nil {
		return MintedMergeToken{}, fmt.Errorf("generate merge token jti: %w", err)
	}

	claims := MergeTokenClaims{
		Issuer:                m.issuer,
		TenantID:              strings.TrimSpace(req.TenantID),
		RepoID:                strings.TrimSpace(req.RepoID),
		TargetRef:             strings.TrimSpace(req.TargetRef),
		ExpectedBaseOID:       strings.TrimSpace(req.ExpectedBaseOID),
		EvaluatedHeadOID:      strings.TrimSpace(req.EvaluatedHeadOID),
		ResultOID:             strings.TrimSpace(req.ResultOID),
		DecisionID:            strings.TrimSpace(req.DecisionID),
		EvaluatedPolicyDigest: strings.TrimSpace(req.EvaluatedPolicyDigest),
		JTI:                   "jti_" + rawJTI,
		IssuedAt:              now.Unix(),
		ExpiresAt:             now.Add(ttl).Unix(),
	}

	m.mu.RLock()
	key := m.active
	m.mu.RUnlock()
	if key == nil {
		return MintedMergeToken{}, errors.New("no active gate merge signing key")
	}

	headerBytes, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}{
		Alg: key.Alg(),
		Typ: "JWT",
		Kid: key.KID(),
	})
	if err != nil {
		return MintedMergeToken{}, err
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return MintedMergeToken{}, err
	}

	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." +
		base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig, err := key.Sign([]byte(signingInput))
	if err != nil {
		return MintedMergeToken{}, fmt.Errorf("sign merge token: %w", err)
	}
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	return MintedMergeToken{
		Token:  token,
		Claims: claims,
	}, nil
}

// VerifyMergeToken verifies the JWT signature, kid, algorithm, issuer, and expiry against retained keys.
func (m *JWKSManager) VerifyMergeToken(token string) (*MergeTokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("%w: malformed merge token", ErrInvalidArgument)
	}
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid merge token header encoding", ErrInvalidArgument)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerRaw, &hdr); err != nil {
		return nil, fmt.Errorf("%w: invalid merge token header", ErrInvalidArgument)
	}
	m.mu.RLock()
	key := m.byKID[hdr.Kid]
	m.mu.RUnlock()
	if key == nil || key.Alg() != hdr.Alg {
		return nil, fmt.Errorf("%w: unknown or mismatched merge token key %q", ErrInvalidArgument, hdr.Kid)
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid merge token signature encoding", ErrInvalidArgument)
	}
	if !key.Verify([]byte(parts[0]+"."+parts[1]), sig) {
		return nil, fmt.Errorf("%w: invalid merge token signature", ErrInvalidArgument)
	}

	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid merge token payload encoding", ErrInvalidArgument)
	}
	var claims MergeTokenClaims
	if err := json.Unmarshal(payloadRaw, &claims); err != nil {
		return nil, fmt.Errorf("%w: invalid merge token claims", ErrInvalidArgument)
	}
	if claims.Issuer != m.issuer {
		return nil, fmt.Errorf("%w: unexpected merge token issuer %q", ErrInvalidArgument, claims.Issuer)
	}
	now := m.now().UTC().Unix()
	if claims.ExpiresAt < now || claims.ExpiresAt-claims.IssuedAt > int64(MaxMergeTokenTTL.Seconds()) {
		return nil, fmt.Errorf("%w: merge token expired or exceeds max TTL", ErrInvalidArgument)
	}
	return &claims, nil
}
