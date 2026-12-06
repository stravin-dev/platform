package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	GoogleOIDCIssuer = "https://accounts.google.com"

	maxOIDCResponseBytes  = 1 << 20 // 1 MiB
	oidcClockSkew         = 30 * time.Second
	oidcDiscoveryTTL      = 10 * time.Minute
	oidcJWKSCacheTTL      = 5 * time.Minute
	minOIDCRSAModulusBits = 2048
)

// OIDCProviderConfig configures a NativeOIDCProvider (generic OIDC or Google OIDC preset).
type OIDCProviderConfig struct {
	TenantID             string
	ProviderID           string
	IssuerURL            string
	ClientID             string
	ClientSecret         string
	RedirectURI          string
	Scopes               []string
	HostedDomain         string // Optional Google Workspace "hd" claim restriction
	RequireVerifiedEmail bool
	HTTPClient           *http.Client
	Now                  func() time.Time
}

// GoogleOIDCConfig builds a first-class Google OIDC preset configuration with
// issuer https://accounts.google.com, scopes "openid email profile", mandatory
// email_verified=true, and optional Workspace hosted-domain (hd) lock.
func GoogleOIDCConfig(tenantID, providerID, clientID, clientSecret, redirectURI, hostedDomain string) OIDCProviderConfig {
	return OIDCProviderConfig{
		TenantID:             strings.TrimSpace(tenantID),
		ProviderID:           strings.TrimSpace(providerID),
		IssuerURL:            GoogleOIDCIssuer,
		ClientID:             strings.TrimSpace(clientID),
		ClientSecret:         clientSecret,
		RedirectURI:          strings.TrimSpace(redirectURI),
		Scopes:               []string{"openid", "email", "profile"},
		HostedDomain:         strings.ToLower(strings.TrimSpace(hostedDomain)),
		RequireVerifiedEmail: true,
	}
}

type oidcDiscoveryDocument struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type oidcJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	X   string `json:"x"`
	Y   string `json:"y"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type oidcJWKS struct {
	Keys []oidcJWK `json:"keys"`
}

// NativeOIDCProvider implements IdentityProvider using OIDC Authorization Code + PKCE (S256),
// SSRF-hardened discovery/JWKS fetching, and EdDSA/RS256/ES256 ID token signature verification.
type NativeOIDCProvider struct {
	cfg    OIDCProviderConfig
	client *http.Client
	now    func() time.Time

	mu           sync.RWMutex
	discovery    *oidcDiscoveryDocument
	discoveryExp time.Time
	jwks         map[string]oidcJWK
	jwksList     []oidcJWK
	jwksExp      time.Time
}

var _ IdentityProvider = (*NativeOIDCProvider)(nil)

// NewNativeOIDCProvider constructs a validated NativeOIDCProvider.
func NewNativeOIDCProvider(cfg OIDCProviderConfig) (*NativeOIDCProvider, error) {
	cfg.IssuerURL = strings.TrimRight(strings.TrimSpace(cfg.IssuerURL), "/")
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.RedirectURI = strings.TrimSpace(cfg.RedirectURI)
	cfg.HostedDomain = strings.ToLower(strings.TrimSpace(cfg.HostedDomain))
	if cfg.IssuerURL == "" || cfg.ClientID == "" {
		return nil, fmt.Errorf("%w: oidc issuer_url and client_id are required", ErrInvalidInput)
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "email", "profile"}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = NewSafeHTTPClient(defaultEgressTimeout)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &NativeOIDCProvider{
		cfg:    cfg,
		client: client,
		now:    nowFn,
		jwks:   make(map[string]oidcJWK),
	}, nil
}

// Protocol returns "oidc".
func (p *NativeOIDCProvider) Protocol() string { return "oidc" }

// BeginAuth builds the OIDC Authorization Code + PKCE (S256) redirect URL.
func (p *NativeOIDCProvider) BeginAuth(ctx context.Context, req BeginAuthRequest) (string, error) {
	if strings.TrimSpace(req.State) == "" || strings.TrimSpace(req.Nonce) == "" || strings.TrimSpace(req.PKCEChallenge) == "" {
		return "", fmt.Errorf("%w: state, nonce, and pkce_challenge are required", ErrInvalidInput)
	}
	disc, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	authURL, err := url.Parse(disc.AuthorizationEndpoint)
	if err != nil || authURL.Host == "" {
		return "", fmt.Errorf("%w: invalid authorization_endpoint", ErrInvalidInput)
	}
	redirectURI := strings.TrimSpace(req.RedirectURI)
	if redirectURI == "" {
		redirectURI = p.cfg.RedirectURI
	}
	if redirectURI == "" {
		return "", fmt.Errorf("%w: redirect_uri is required", ErrInvalidInput)
	}

	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(p.cfg.Scopes, " "))
	q.Set("state", req.State)
	q.Set("nonce", req.Nonce)
	q.Set("code_challenge", req.PKCEChallenge)
	q.Set("code_challenge_method", "S256")
	if p.cfg.HostedDomain != "" {
		q.Set("hd", p.cfg.HostedDomain)
	}
	authURL.RawQuery = q.Encode()
	return authURL.String(), nil
}

// CompleteAuth exchanges the authorization code with PKCE verifier and validates the ID token
// signature and claims against the pinned issuer and provider JWKS.
func (p *NativeOIDCProvider) CompleteAuth(ctx context.Context, req CallbackRequest) (ExternalIdentityAssertion, error) {
	if strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.PKCEVerifier) == "" {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: code and pkce_verifier are required", ErrInvalidInput)
	}
	disc, err := p.discover(ctx)
	if err != nil {
		return ExternalIdentityAssertion{}, err
	}
	redirectURI := strings.TrimSpace(req.RedirectURI)
	if redirectURI == "" {
		redirectURI = p.cfg.RedirectURI
	}

	idToken, err := p.exchangeCode(ctx, disc.TokenEndpoint, req.Code, req.PKCEVerifier, redirectURI)
	if err != nil {
		return ExternalIdentityAssertion{}, err
	}
	return p.verifyIDToken(ctx, disc.JWKSURI, req.TenantID, req.IdPID, idToken, req.Nonce)
}

func (p *NativeOIDCProvider) discover(ctx context.Context) (oidcDiscoveryDocument, error) {
	now := p.now().UTC()
	p.mu.RLock()
	if p.discovery != nil && now.Before(p.discoveryExp) {
		d := *p.discovery
		p.mu.RUnlock()
		return d, nil
	}
	p.mu.RUnlock()

	discURL := p.cfg.IssuerURL + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discURL, http.NoBody)
	if err != nil {
		return oidcDiscoveryDocument{}, fmt.Errorf("build oidc discovery request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return oidcDiscoveryDocument{}, fmt.Errorf("fetch oidc discovery: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return oidcDiscoveryDocument{}, fmt.Errorf("%w: oidc discovery status %d", ErrUnauthorized, resp.StatusCode)
	}

	var doc oidcDiscoveryDocument
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCResponseBytes)).Decode(&doc); err != nil {
		return oidcDiscoveryDocument{}, fmt.Errorf("decode oidc discovery: %w", err)
	}
	docIssuer := strings.TrimRight(strings.TrimSpace(doc.Issuer), "/")
	if subtle.ConstantTimeCompare([]byte(docIssuer), []byte(p.cfg.IssuerURL)) != 1 {
		return oidcDiscoveryDocument{}, fmt.Errorf("%w: oidc discovery issuer mismatch", ErrUnauthorized)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return oidcDiscoveryDocument{}, fmt.Errorf("%w: incomplete oidc discovery document", ErrUnauthorized)
	}

	p.mu.Lock()
	p.discovery = &doc
	p.discoveryExp = now.Add(oidcDiscoveryTTL)
	p.mu.Unlock()
	return doc, nil
}

func (p *NativeOIDCProvider) exchangeCode(ctx context.Context, tokenEndpoint, code, verifier, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", p.cfg.ClientID)
	if p.cfg.ClientSecret != "" {
		form.Set("client_secret", p.cfg.ClientSecret)
	}
	if redirectURI != "" {
		form.Set("redirect_uri", redirectURI)
	}
	form.Set("code_verifier", verifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build oidc token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("exchange oidc code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: oidc token endpoint status %d", ErrUnauthorized, resp.StatusCode)
	}

	var tokResp struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCResponseBytes)).Decode(&tokResp); err != nil {
		return "", fmt.Errorf("decode oidc token response: %w", err)
	}
	if strings.TrimSpace(tokResp.IDToken) == "" {
		return "", fmt.Errorf("%w: oidc token response missing id_token", ErrUnauthorized)
	}
	return tokResp.IDToken, nil
}

func (p *NativeOIDCProvider) fetchJWKS(ctx context.Context, jwksURI string, forceRefresh bool) error {
	now := p.now().UTC()
	if !forceRefresh {
		p.mu.RLock()
		valid := len(p.jwksList) > 0 && now.Before(p.jwksExp)
		p.mu.RUnlock()
		if valid {
			return nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, http.NoBody)
	if err != nil {
		return fmt.Errorf("build oidc jwks request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch oidc jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: oidc jwks status %d", ErrUnauthorized, resp.StatusCode)
	}

	var doc oidcJWKS
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCResponseBytes)).Decode(&doc); err != nil {
		return fmt.Errorf("decode oidc jwks: %w", err)
	}
	byKID := make(map[string]oidcJWK, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kid != "" {
			byKID[k.Kid] = k
		}
	}

	p.mu.Lock()
	p.jwks = byKID
	p.jwksList = doc.Keys
	p.jwksExp = now.Add(oidcJWKSCacheTTL)
	p.mu.Unlock()
	return nil
}

func (p *NativeOIDCProvider) lookupJWK(ctx context.Context, jwksURI, kid string) (oidcJWK, error) {
	if err := p.fetchJWKS(ctx, jwksURI, false); err != nil {
		return oidcJWK{}, err
	}
	if k, ok := p.findCachedJWK(kid); ok {
		return k, nil
	}
	// Single refresh on unknown kid (handles key rotation).
	if err := p.fetchJWKS(ctx, jwksURI, true); err != nil {
		return oidcJWK{}, err
	}
	if k, ok := p.findCachedJWK(kid); ok {
		return k, nil
	}
	return oidcJWK{}, fmt.Errorf("%w: oidc jwks missing key %q", ErrUnauthorized, kid)
}

func (p *NativeOIDCProvider) findCachedJWK(kid string) (oidcJWK, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if kid != "" {
		k, ok := p.jwks[kid]
		return k, ok
	}
	if len(p.jwksList) == 1 {
		return p.jwksList[0], true
	}
	return oidcJWK{}, false
}

type oidcIDTokenClaims struct {
	Iss           string          `json:"iss"`
	Sub           string          `json:"sub"`
	Aud           json.RawMessage `json:"aud"`
	Exp           int64           `json:"exp"`
	Nbf           int64           `json:"nbf"`
	Iat           int64           `json:"iat"`
	Nonce         string          `json:"nonce"`
	Email         string          `json:"email"`
	EmailVerified bool            `json:"email_verified"`
	HD            string          `json:"hd"`
	Groups        []string        `json:"groups"`
}

func (p *NativeOIDCProvider) verifyIDToken(ctx context.Context, jwksURI, tenantID, idpID, rawToken, expectedNonce string) (ExternalIdentityAssertion, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: malformed id_token", ErrUnauthorized)
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: decode id_token header", ErrUnauthorized)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg == "" {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: invalid id_token header", ErrUnauthorized)
	}

	jwk, err := p.lookupJWK(ctx, jwksURI, hdr.Kid)
	if err != nil {
		return ExternalIdentityAssertion{}, err
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: decode id_token signature", ErrUnauthorized)
	}
	if err := verifyJWKSignature(hdr.Alg, jwk, []byte(parts[0]+"."+parts[1]), sigBytes); err != nil {
		return ExternalIdentityAssertion{}, err
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: decode id_token claims", ErrUnauthorized)
	}
	var claims oidcIDTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: parse id_token claims", ErrUnauthorized)
	}

	if err := p.validateIDTokenClaims(claims, expectedNonce); err != nil {
		return ExternalIdentityAssertion{}, err
	}

	if tenantID == "" {
		tenantID = p.cfg.TenantID
	}
	if idpID == "" {
		idpID = p.cfg.ProviderID
	}
	return ExternalIdentityAssertion{
		TenantID:      tenantID,
		IdPID:         idpID,
		ExternalSub:   strings.TrimSpace(claims.Sub),
		Email:         strings.ToLower(strings.TrimSpace(claims.Email)),
		EmailVerified: claims.EmailVerified,
		Groups:        append([]string(nil), claims.Groups...),
	}, nil
}

func (p *NativeOIDCProvider) validateIDTokenClaims(claims oidcIDTokenClaims, expectedNonce string) error {
	iss := strings.TrimRight(strings.TrimSpace(claims.Iss), "/")
	if subtle.ConstantTimeCompare([]byte(iss), []byte(p.cfg.IssuerURL)) != 1 {
		return fmt.Errorf("%w: id_token issuer mismatch", ErrUnauthorized)
	}
	if !audienceMatches(claims.Aud, p.cfg.ClientID) {
		return fmt.Errorf("%w: id_token audience mismatch", ErrUnauthorized)
	}
	now := p.now().UTC().Unix()
	if claims.Exp == 0 || claims.Exp <= now-int64(oidcClockSkew.Seconds()) {
		return ErrTokenExpired
	}
	if claims.Nbf > now+int64(oidcClockSkew.Seconds()) {
		return fmt.Errorf("%w: id_token not yet valid", ErrUnauthorized)
	}
	if expectedNonce != "" && subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return fmt.Errorf("%w: id_token nonce mismatch", ErrUnauthorized)
	}
	if strings.TrimSpace(claims.Sub) == "" {
		return fmt.Errorf("%w: id_token missing sub", ErrUnauthorized)
	}
	if strings.TrimSpace(claims.Email) == "" {
		return fmt.Errorf("%w: id_token missing email", ErrUnauthorized)
	}
	if p.cfg.RequireVerifiedEmail && !claims.EmailVerified {
		return fmt.Errorf("%w: id_token email not verified", ErrAccountLinkRequired)
	}
	if p.cfg.HostedDomain != "" && !strings.EqualFold(strings.TrimSpace(claims.HD), p.cfg.HostedDomain) {
		return fmt.Errorf("%w: hosted domain %q not allowed", ErrForbidden, claims.HD)
	}
	return nil
}

func audienceMatches(raw json.RawMessage, expected string) bool {
	if len(raw) == 0 || expected == "" {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return subtle.ConstantTimeCompare([]byte(single), []byte(expected)) == 1
	}
	var multi []string
	if err := json.Unmarshal(raw, &multi); err == nil {
		for _, a := range multi {
			if subtle.ConstantTimeCompare([]byte(a), []byte(expected)) == 1 {
				return true
			}
		}
	}
	return false
}

func verifyJWKSignature(alg string, jwk oidcJWK, signingInput, sig []byte) error {
	switch alg {
	case "EdDSA":
		if jwk.Kty != "OKP" || jwk.Crv != "Ed25519" {
			return fmt.Errorf("%w: jwk mismatch for EdDSA", ErrUnauthorized)
		}
		pubBytes, err := base64.RawURLEncoding.DecodeString(jwk.X)
		if err != nil || len(pubBytes) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
			return fmt.Errorf("%w: invalid EdDSA key or signature", ErrUnauthorized)
		}
		if !ed25519.Verify(ed25519.PublicKey(pubBytes), signingInput, sig) {
			return fmt.Errorf("%w: EdDSA signature verification failed", ErrUnauthorized)
		}
		return nil

	case "RS256":
		if jwk.Kty != "RSA" {
			return fmt.Errorf("%w: jwk mismatch for RS256", ErrUnauthorized)
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil || len(nBytes) == 0 {
			return fmt.Errorf("%w: invalid RSA modulus", ErrUnauthorized)
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil || len(eBytes) == 0 || len(eBytes) > 8 {
			return fmt.Errorf("%w: invalid RSA exponent", ErrUnauthorized)
		}
		n := new(big.Int).SetBytes(nBytes)
		if n.BitLen() < minOIDCRSAModulusBits {
			return fmt.Errorf("%w: RSA key too small (%d bits < %d)", ErrUnauthorized, n.BitLen(), minOIDCRSAModulusBits)
		}
		eBig := new(big.Int).SetBytes(eBytes)
		if !eBig.IsInt64() {
			return fmt.Errorf("%w: RSA exponent overflow", ErrUnauthorized)
		}
		eVal := int(eBig.Int64())
		if eVal < 3 || eVal%2 == 0 {
			return fmt.Errorf("%w: invalid RSA exponent value", ErrUnauthorized)
		}
		pub := &rsa.PublicKey{N: n, E: eVal}
		digest := sha256.Sum256(signingInput)
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
			return fmt.Errorf("%w: RS256 signature verification failed", ErrUnauthorized)
		}
		return nil

	case "ES256":
		if jwk.Kty != "EC" || jwk.Crv != "P-256" {
			return fmt.Errorf("%w: jwk mismatch for ES256", ErrUnauthorized)
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(jwk.X)
		if err != nil || len(xBytes) == 0 {
			return fmt.Errorf("%w: invalid EC x coordinate", ErrUnauthorized)
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(jwk.Y)
		if err != nil || len(yBytes) == 0 {
			return fmt.Errorf("%w: invalid EC y coordinate", ErrUnauthorized)
		}
		if len(xBytes) > 32 || len(yBytes) > 32 {
			return fmt.Errorf("%w: invalid EC coordinate length", ErrUnauthorized)
		}
		if len(sig) != 64 {
			return fmt.Errorf("%w: invalid ES256 signature length", ErrUnauthorized)
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1+32-len(xBytes):33], xBytes)
		copy(uncompressed[33+32-len(yBytes):65], yBytes)
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), uncompressed)
		if err != nil {
			return fmt.Errorf("%w: invalid ES256 public key", ErrUnauthorized)
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		digest := sha256.Sum256(signingInput)
		if !ecdsa.Verify(pub, digest[:], r, s) {
			return fmt.Errorf("%w: ES256 signature verification failed", ErrUnauthorized)
		}
		return nil

	default:
		return fmt.Errorf("%w: unsupported id_token alg %q", ErrUnauthorized, alg)
	}
}

// GenerateRandomToken returns a URL-safe base64 string of n random bytes (for state/nonce/PKCE).
func GenerateRandomToken(n int) (string, error) {
	if n < 16 {
		n = 32
	}
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// PKCEChallengeS256 derives an RFC 7636 S256 code_challenge from code_verifier.
func PKCEChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
