package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

const (
	passkeyChallengeTTL = 5 * time.Minute
	tracerName          = "stravin.dev/platform/internal/auth"
)

type trackedJTI struct {
	jti       string
	expiresAt time.Time
}

// ServiceConfig wires dependencies for standalone stravin-auth.
type ServiceConfig struct {
	Store                Store
	Hasher               *PasswordHasher
	WebAuthn             *WebAuthnVerifier
	JWKS                 *JWKSManager
	Revocations          RevocationStore
	Events               events.Publisher
	EgressClient         *http.Client
	AvatarStore          AvatarObjectStore
	AvatarGenerator      AvatarGenerator
	RepoCollisionChecker RepoCollisionChecker
	Now                  func() time.Time
	MaxOrgDepth          int
}

// Service is the GoF Facade implementing standalone stravin-auth operations.
type Service struct {
	store                Store
	hasher               *PasswordHasher
	webauthn             *WebAuthnVerifier
	jwks                 *JWKSManager
	revocations          RevocationStore
	events               events.Publisher
	egressClient         *http.Client
	avatarStore          AvatarObjectStore
	avatarResolver       *AvatarResolver
	repoCollisionChecker RepoCollisionChecker
	now                  func() time.Time
	maxOrgDepth          int

	idpCacheMu   sync.RWMutex
	idpCache     map[tenantKey]IdentityProvider
	activeJTIsMu sync.Mutex
	activeJTIs   map[tenantKey][]trackedJTI

	tracer          trace.Tracer
	tokensMinted    metric.Int64Counter
	tokensRevoked   metric.Int64Counter
	loginAttempts   metric.Int64Counter
	rbacChecksTotal metric.Int64Counter
}

// NewService constructs a Service with sensible defaults for optional dependencies.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	if cfg.Hasher == nil {
		cfg.Hasher = NewPasswordHasher(DefaultArgon2Params())
	}
	if cfg.WebAuthn == nil {
		cfg.WebAuthn = NewWebAuthnVerifier(WebAuthnConfig{})
	}
	if cfg.JWKS == nil {
		var err error
		cfg.JWKS, err = NewJWKSManager(DefaultIssuer, 3, cfg.Now)
		if err != nil {
			return nil, err
		}
	}
	if cfg.Revocations == nil {
		cfg.Revocations = NewMemoryRevocationStore(cfg.Now)
	}
	if cfg.EgressClient == nil {
		cfg.EgressClient = NewSafeHTTPClient(defaultEgressTimeout)
	}
	if cfg.AvatarStore == nil {
		cfg.AvatarStore = NewMemoryAvatarObjectStore()
	}
	if cfg.AvatarGenerator == nil {
		cfg.AvatarGenerator = GradientMeshGenerator{}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	maxOrgDepth := cfg.MaxOrgDepth
	if maxOrgDepth <= 0 {
		maxOrgDepth = DefaultMaxOrgDepth
	}
	if maxOrgDepth > MaxConfigurableOrgDepth {
		maxOrgDepth = MaxConfigurableOrgDepth
	}

	meter := otel.Meter(tracerName)
	tokensMinted, _ := meter.Int64Counter("stravin_auth_tokens_minted_total")
	tokensRevoked, _ := meter.Int64Counter("stravin_auth_tokens_revoked_total")
	loginAttempts, _ := meter.Int64Counter("stravin_auth_login_attempts_total")
	rbacChecks, _ := meter.Int64Counter("stravin_auth_rbac_checks_total")

	return &Service{
		store:                cfg.Store,
		hasher:               cfg.Hasher,
		webauthn:             cfg.WebAuthn,
		jwks:                 cfg.JWKS,
		revocations:          cfg.Revocations,
		events:               cfg.Events,
		egressClient:         cfg.EgressClient,
		avatarStore:          cfg.AvatarStore,
		avatarResolver:       NewAvatarResolver(cfg.AvatarStore, cfg.AvatarGenerator),
		repoCollisionChecker: cfg.RepoCollisionChecker,
		now:                  cfg.Now,
		maxOrgDepth:          maxOrgDepth,
		idpCache:             make(map[tenantKey]IdentityProvider),
		activeJTIs:           make(map[tenantKey][]trackedJTI),
		tracer:               otel.Tracer(tracerName),
		tokensMinted:         tokensMinted,
		tokensRevoked:        tokensRevoked,
		loginAttempts:        loginAttempts,
		rbacChecksTotal:      rbacChecks,
	}, nil
}

// JWKS returns the service's Ed25519 JWKS manager.
func (s *Service) JWKS() *JWKSManager { return s.jwks }

// --- Principals & Local Password Authentication ---

// CreatePrincipalRequest creates a new local tenant-scoped principal.
type CreatePrincipalRequest struct {
	Username      string    `json:"username"`
	DisplayName   string    `json:"display_name,omitempty"`
	Email         string    `json:"email"`
	EmailVerified bool      `json:"email_verified"`
	ActorKind     ActorKind `json:"actor_kind,omitempty"`
	Password      string    `json:"password,omitempty"`
}

// CreatePrincipal creates a local principal, hashing any provided password with Argon2id,
// and automatically provisions the user's personal organization (is_personal = true, slug = username).
func (s *Service) CreatePrincipal(ctx context.Context, req CreatePrincipalRequest) (Principal, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Principal{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.CreatePrincipal", trace.WithAttributes(attribute.String("tenant_id", tenantID)))
	defer span.End()

	username := strings.TrimSpace(req.Username)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if username == "" || email == "" || !strings.Contains(email, "@") {
		return Principal{}, fmt.Errorf("%w: username and valid email are required", ErrInvalidInput)
	}
	actorKind, err := ParseActorKind(string(req.ActorKind))
	if err != nil {
		return Principal{}, err
	}
	personalSlug := strings.ToLower(username)
	if _, err := s.store.GetOrganizationBySlug(ctx, tenantID, personalSlug); err == nil {
		return Principal{}, fmt.Errorf("%w: username %q collides with an existing organization slug", ErrConflict, username)
	} else if !errors.Is(err, ErrNotFound) {
		return Principal{}, err
	}

	var pwHash string
	if req.Password != "" {
		pwHash, err = s.hasher.Hash(req.Password)
		if err != nil {
			return Principal{}, err
		}
	}

	rawID, err := id.NewID()
	if err != nil {
		return Principal{}, err
	}
	now := s.now().UTC()
	p := Principal{
		ID:            principalIDPrefix(actorKind) + rawID,
		TenantID:      tenantID,
		Username:      username,
		Email:         email,
		EmailVerified: req.EmailVerified,
		ActorKind:     actorKind,
		PasswordHash:  pwHash,
		Active:        true,
		RevEpoch:      0,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.CreatePrincipal(ctx, p); err != nil {
		return Principal{}, err
	}
	if err := s.provisionPersonalOrg(ctx, tenantID, p, req.DisplayName); err != nil {
		return Principal{}, err
	}
	return p, nil
}

// GetPrincipal fetches a principal strictly within the caller's tenant.
func (s *Service) GetPrincipal(ctx context.Context, principalID string) (Principal, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Principal{}, err
	}
	return s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID))
}

// LoginResult returns the authenticated principal, session metadata, and opaque session secret.
type LoginResult struct {
	Principal     Principal `json:"principal"`
	Session       Session   `json:"session"`
	SessionSecret string    `json:"session_secret"`
}

// LoginWithPassword verifies a local password using Argon2id in constant time and issues a session.
func (s *Service) LoginWithPassword(ctx context.Context, username, password string, ttl time.Duration) (LoginResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.LoginWithPassword", trace.WithAttributes(attribute.String("tenant_id", tenantID)))
	defer span.End()

	p, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "password"), attribute.String("outcome", "not_found")))
		return LoginResult{}, ErrUnauthorized
	}
	if !p.Active {
		s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "password"), attribute.String("outcome", "inactive")))
		return LoginResult{}, ErrPrincipalInactive
	}
	ok, err := s.hasher.Verify(password, p.PasswordHash)
	if err != nil || !ok {
		s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "password"), attribute.String("outcome", "invalid")))
		return LoginResult{}, ErrUnauthorized
	}
	s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "password"), attribute.String("outcome", "ok")))
	if c, cErr := otel.Meter(tracerName).Int64Counter("stravin_auth_logins_total"); cErr == nil {
		c.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "password"), attribute.String("outcome", "ok")))
	}
	return s.issueSession(ctx, tenantID, p, ttl)
}

func (s *Service) issueSession(ctx context.Context, tenantID string, p Principal, ttl time.Duration) (LoginResult, error) {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	rawID, err := id.NewID()
	if err != nil {
		return LoginResult{}, err
	}
	secret, hash, err := GenerateSessionSecret()
	if err != nil {
		return LoginResult{}, err
	}
	now := s.now().UTC()
	sess := Session{
		ID:          "ses_" + rawID,
		TenantID:    tenantID,
		PrincipalID: p.ID,
		TokenHash:   hash,
		ExpiresAt:   now.Add(ttl),
		CreatedAt:   now,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return LoginResult{}, err
	}
	return LoginResult{
		Principal:     p,
		Session:       sess,
		SessionSecret: secret,
	}, nil
}

// VerifySession validates an opaque session secret and returns its active session and principal.
func (s *Service) VerifySession(ctx context.Context, sessionSecret string) (Session, Principal, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Session{}, Principal{}, err
	}
	if strings.TrimSpace(sessionSecret) == "" {
		return Session{}, Principal{}, ErrUnauthorized
	}
	sess, err := s.store.GetSessionByHash(ctx, tenantID, HashSecret(sessionSecret))
	if err != nil {
		return Session{}, Principal{}, ErrUnauthorized
	}
	if sess.RevokedAt != nil {
		return Session{}, Principal{}, ErrTokenRevoked
	}
	if !s.now().UTC().Before(sess.ExpiresAt) {
		return Session{}, Principal{}, ErrTokenExpired
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, sess.PrincipalID)
	if err != nil {
		return Session{}, Principal{}, ErrUnauthorized
	}
	if !p.Active {
		return Session{}, Principal{}, ErrPrincipalInactive
	}
	return sess, p, nil
}

// RevokeSession revokes an active session by ID or opaque secret.
func (s *Service) RevokeSession(ctx context.Context, sessionID, sessionSecret string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if sessionID == "" && sessionSecret != "" {
		sess, err := s.store.GetSessionByHash(ctx, tenantID, HashSecret(sessionSecret))
		if err != nil {
			return err
		}
		sessionID = sess.ID
	}
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("%w: session_id or session_secret is required", ErrInvalidInput)
	}
	return s.store.RevokeSession(ctx, tenantID, sessionID, s.now().UTC())
}

// --- WebAuthn / Passkey Registration & Login ---

// PasskeyBeginResponse returns challenge options to pass to the browser WebAuthn API.
type PasskeyBeginResponse struct {
	Challenge string    `json:"challenge"`
	RPID      string    `json:"rp_id"`
	RPOrigin  string    `json:"rp_origin"`
	ExpiresAt time.Time `json:"expires_at"`
	AllowIDs  []string  `json:"allow_credential_ids,omitempty"`
}

// BeginPasskeyRegistration creates a single-use WebAuthn registration challenge.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, principalID string) (PasskeyBeginResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return PasskeyBeginResponse{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID))
	if err != nil {
		return PasskeyBeginResponse{}, err
	}
	if !p.Active {
		return PasskeyBeginResponse{}, ErrPrincipalInactive
	}
	return s.createPasskeyChallenge(ctx, tenantID, p.ID, PasskeyChallengeRegistration, nil)
}

// FinishPasskeyRegistration verifies attestation and persists the new PasskeyCredential.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, challenge string, payload RegistrationPayload) (PasskeyCredential, error) {
	return s.finishPasskeyRegistration(ctx, "", true, challenge, payload)
}

// FinishPasskeyRegistrationForCaller verifies attestation and ensures the registration challenge
// belongs to callerID unless isAdmin is true.
func (s *Service) FinishPasskeyRegistrationForCaller(ctx context.Context, callerID string, isAdmin bool, challenge string, payload RegistrationPayload) (PasskeyCredential, error) {
	return s.finishPasskeyRegistration(ctx, callerID, isAdmin, challenge, payload)
}

func (s *Service) finishPasskeyRegistration(ctx context.Context, callerID string, isAdmin bool, challenge string, payload RegistrationPayload) (PasskeyCredential, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return PasskeyCredential{}, err
	}
	ch, err := s.store.ConsumePasskeyChallenge(ctx, tenantID, strings.TrimSpace(challenge), PasskeyChallengeRegistration, s.now().UTC())
	if err != nil {
		return PasskeyCredential{}, err
	}
	if !isAdmin && strings.TrimSpace(callerID) != ch.PrincipalID {
		return PasskeyCredential{}, ErrForbidden
	}
	verified, err := s.webauthn.VerifyRegistration(ch.Challenge, payload)
	if err != nil {
		return PasskeyCredential{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return PasskeyCredential{}, err
	}
	name := strings.TrimSpace(payload.Name)
	if name == "" {
		name = "Passkey"
	}
	cred := PasskeyCredential{
		ID:            "pk_" + rawID,
		TenantID:      tenantID,
		PrincipalID:   ch.PrincipalID,
		CredentialID:  verified.CredentialID,
		PublicKeyCOSE: verified.PublicKeyCOSE,
		SignCount:     verified.SignCount,
		Name:          name,
		CreatedAt:     s.now().UTC(),
	}
	if err := s.store.CreatePasskeyCredential(ctx, cred); err != nil {
		return PasskeyCredential{}, err
	}
	return cred, nil
}

// BeginPasskeyLogin creates a single-use WebAuthn assertion challenge for username (or discoverable if empty).
func (s *Service) BeginPasskeyLogin(ctx context.Context, username string) (PasskeyBeginResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return PasskeyBeginResponse{}, err
	}
	var principalID string
	var allowIDs []string
	if u := strings.TrimSpace(username); u != "" {
		p, err := s.store.GetPrincipalByUsername(ctx, tenantID, u)
		if err != nil {
			return PasskeyBeginResponse{}, ErrUnauthorized
		}
		if !p.Active {
			return PasskeyBeginResponse{}, ErrPrincipalInactive
		}
		principalID = p.ID
		creds, err := s.store.ListPasskeyCredentials(ctx, tenantID, p.ID)
		if err != nil {
			return PasskeyBeginResponse{}, err
		}
		for _, c := range creds {
			allowIDs = append(allowIDs, c.CredentialID)
		}
	}
	return s.createPasskeyChallenge(ctx, tenantID, principalID, PasskeyChallengeAssertion, allowIDs)
}

// FinishPasskeyLogin verifies the WebAuthn assertion signature, updates signCount, and issues a session.
func (s *Service) FinishPasskeyLogin(ctx context.Context, challenge string, payload AssertionPayload, ttl time.Duration) (LoginResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	ch, err := s.store.ConsumePasskeyChallenge(ctx, tenantID, strings.TrimSpace(challenge), PasskeyChallengeAssertion, s.now().UTC())
	if err != nil {
		return LoginResult{}, ErrUnauthorized
	}
	cred, err := s.store.GetPasskeyCredentialByCredID(ctx, tenantID, strings.TrimSpace(payload.CredentialID))
	if err != nil {
		return LoginResult{}, ErrUnauthorized
	}
	if ch.PrincipalID != "" && ch.PrincipalID != cred.PrincipalID {
		return LoginResult{}, ErrUnauthorized
	}
	newSignCount, err := s.webauthn.VerifyAssertion(ch.Challenge, cred, payload)
	if err != nil {
		s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "passkey"), attribute.String("outcome", "invalid")))
		return LoginResult{}, err
	}
	if err := s.store.UpdatePasskeySignCount(ctx, tenantID, cred.ID, newSignCount); err != nil {
		return LoginResult{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, cred.PrincipalID)
	if err != nil {
		return LoginResult{}, ErrUnauthorized
	}
	if !p.Active {
		return LoginResult{}, ErrPrincipalInactive
	}
	s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "passkey"), attribute.String("outcome", "ok")))
	if c, cErr := otel.Meter(tracerName).Int64Counter("stravin_auth_logins_total"); cErr == nil {
		c.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "passkey"), attribute.String("outcome", "ok")))
	}
	return s.issueSession(ctx, tenantID, p, ttl)
}

func (s *Service) createPasskeyChallenge(
	ctx context.Context,
	tenantID, principalID string,
	kind PasskeyChallengeKind,
	allowIDs []string,
) (PasskeyBeginResponse, error) {
	rawID, err := id.NewID()
	if err != nil {
		return PasskeyBeginResponse{}, err
	}
	challenge, err := NewChallenge()
	if err != nil {
		return PasskeyBeginResponse{}, err
	}
	now := s.now().UTC()
	exp := now.Add(passkeyChallengeTTL)
	if err := s.store.CreatePasskeyChallenge(ctx, PasskeyChallenge{
		ID:          "chl_" + rawID,
		TenantID:    tenantID,
		PrincipalID: principalID,
		Challenge:   challenge,
		Kind:        kind,
		ExpiresAt:   exp,
		CreatedAt:   now,
	}); err != nil {
		return PasskeyBeginResponse{}, err
	}
	return PasskeyBeginResponse{
		Challenge: challenge,
		RPID:      s.webauthn.RPID(),
		RPOrigin:  s.webauthn.RPOrigin(),
		ExpiresAt: exp,
		AllowIDs:  allowIDs,
	}, nil
}

// --- SSH Public Keys ---

// RegisterSSHKey validates an OpenSSH public key, computes its SHA-256 fingerprint,
// and stores it with per-tenant uniqueness.
func (s *Service) RegisterSSHKey(ctx context.Context, principalID, title, publicKey string, signingEnabled bool) (SSHPublicKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SSHPublicKey{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID))
	if err != nil {
		return SSHPublicKey{}, err
	}
	if !p.Active {
		return SSHPublicKey{}, ErrPrincipalInactive
	}
	parsed, err := ParseSSHPublicKey(publicKey)
	if err != nil {
		return SSHPublicKey{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return SSHPublicKey{}, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = parsed.Algorithm
	}
	key := SSHPublicKey{
		ID:                "ssh_" + rawID,
		TenantID:          tenantID,
		PrincipalID:       p.ID,
		Title:             title,
		Algorithm:         parsed.Algorithm,
		Fingerprint:       parsed.Fingerprint,
		PublicKeyMaterial: parsed.Normalized,
		SigningEnabled:    signingEnabled,
		CreatedAt:         s.now().UTC(),
	}
	if err := s.store.CreateSSHKey(ctx, key); err != nil {
		return SSHPublicKey{}, err
	}
	return key, nil
}

// ListSSHKeys returns SSH public keys for the tenant (optionally filtered by principalID).
func (s *Service) ListSSHKeys(ctx context.Context, principalID string) ([]SSHPublicKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListSSHKeys(ctx, tenantID, strings.TrimSpace(principalID))
}

// ResolveSSHKey resolves an active principal and SSH key by SHA-256 fingerprint (cold-path API).
func (s *Service) ResolveSSHKey(ctx context.Context, fingerprint string) (SSHPublicKey, Principal, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SSHPublicKey{}, Principal{}, err
	}
	k, err := s.store.GetSSHKeyByFingerprint(ctx, tenantID, strings.TrimSpace(fingerprint))
	if err != nil {
		return SSHPublicKey{}, Principal{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, k.PrincipalID)
	if err != nil {
		return SSHPublicKey{}, Principal{}, err
	}
	if !p.Active {
		return SSHPublicKey{}, Principal{}, ErrPrincipalInactive
	}
	return k, p, nil
}

// GetSSHKeyByID fetches an SSH public key by ID within the caller's tenant.
func (s *Service) GetSSHKeyByID(ctx context.Context, keyID string) (SSHPublicKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SSHPublicKey{}, err
	}
	return s.store.GetSSHKeyByID(ctx, tenantID, strings.TrimSpace(keyID))
}

// DeleteSSHKey removes an SSH public key from the tenant and emits ssh_signing_key.revoked
// when the deleted key was enabled for commit/tag signing (ADR-0007 §5.3).
func (s *Service) DeleteSSHKey(ctx context.Context, keyID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	trimmedID := strings.TrimSpace(keyID)
	key, err := s.store.GetSSHKeyByID(ctx, tenantID, trimmedID)
	if err != nil {
		return err
	}
	if err := s.store.DeleteSSHKey(ctx, tenantID, trimmedID); err != nil {
		return err
	}
	if key.SigningEnabled {
		_ = s.publishAuthEvent(ctx, tenantID, key.PrincipalID, "ssh_signing_key.revoked", "auth.ssh_signing_key.revoked", map[string]any{
			"key_id":       key.ID,
			"principal_id": key.PrincipalID,
			"fingerprint":  key.Fingerprint,
			"algorithm":    key.Algorithm,
			"reason":       "ssh_signing_key_deleted",
		})
	}
	return nil
}

// --- GPG Public Keys ---

// RegisterGPGKey parses an armored OpenPGP public key and stores its fingerprint, key ID, and UID emails.
func (s *Service) RegisterGPGKey(ctx context.Context, principalID, armoredKey string) (GPGPublicKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return GPGPublicKey{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID))
	if err != nil {
		return GPGPublicKey{}, err
	}
	if !p.Active {
		return GPGPublicKey{}, ErrPrincipalInactive
	}
	parsed, err := ParseGPGPublicKey(armoredKey)
	if err != nil {
		return GPGPublicKey{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return GPGPublicKey{}, err
	}
	key := GPGPublicKey{
		ID:          "gpg_" + rawID,
		TenantID:    tenantID,
		PrincipalID: p.ID,
		KeyID:       parsed.KeyID,
		Fingerprint: parsed.Fingerprint,
		Algorithm:   parsed.Algorithm,
		Emails:      parsed.Emails,
		ArmoredKey:  parsed.ArmoredKey,
		CreatedAt:   s.now().UTC(),
	}
	if err := s.store.CreateGPGKey(ctx, key); err != nil {
		return GPGPublicKey{}, err
	}
	return key, nil
}

// ListGPGKeys returns GPG public keys for the tenant (optionally filtered by principalID).
func (s *Service) ListGPGKeys(ctx context.Context, principalID string) ([]GPGPublicKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListGPGKeys(ctx, tenantID, strings.TrimSpace(principalID))
}

// GetGPGKeyByID fetches a GPG public key by ID within the caller's tenant.
func (s *Service) GetGPGKeyByID(ctx context.Context, keyID string) (GPGPublicKey, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return GPGPublicKey{}, err
	}
	return s.store.GetGPGKeyByID(ctx, tenantID, strings.TrimSpace(keyID))
}

// DeleteGPGKey removes a GPG public key from the tenant and emits gpg_key.revoked
// for Core's in-process signing-key cache eviction (ADR-0007 §5.3).
func (s *Service) DeleteGPGKey(ctx context.Context, keyID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	trimmedID := strings.TrimSpace(keyID)
	key, err := s.store.GetGPGKeyByID(ctx, tenantID, trimmedID)
	if err != nil {
		return err
	}
	if err := s.store.DeleteGPGKey(ctx, tenantID, trimmedID); err != nil {
		return err
	}
	_ = s.publishAuthEvent(ctx, tenantID, key.PrincipalID, "gpg_key.revoked", "auth.gpg_key.revoked", map[string]any{
		"key_id":       key.ID,
		"gpg_key_id":   key.KeyID,
		"principal_id": key.PrincipalID,
		"fingerprint":  key.Fingerprint,
		"algorithm":    key.Algorithm,
		"reason":       "gpg_key_deleted",
	})
	return nil
}

// --- Personal Access Tokens (PATs) ---

// CreatePATResult returns the stored PAT metadata and the one-time plaintext secret.
type CreatePATResult struct {
	Token           PersonalAccessToken `json:"token"`
	PlaintextSecret string              `json:"plaintext_secret"`
}

// CreatePAT mints a high-entropy scoped PAT, storing only its SHA-256 hash.
func (s *Service) CreatePAT(ctx context.Context, principalID, name string, scopes []string, expiresAt *time.Time) (CreatePATResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return CreatePATResult{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID))
	if err != nil {
		return CreatePATResult{}, err
	}
	if !p.Active {
		return CreatePATResult{}, ErrPrincipalInactive
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return CreatePATResult{}, fmt.Errorf("%w: pat name is required", ErrInvalidInput)
	}
	validScopes, err := ValidatePATScopes(scopes)
	if err != nil {
		return CreatePATResult{}, err
	}
	if expiresAt != nil && !expiresAt.After(s.now().UTC()) {
		return CreatePATResult{}, fmt.Errorf("%w: expires_at must be in the future", ErrInvalidInput)
	}

	plaintext, prefix, hash, err := GeneratePAT()
	if err != nil {
		return CreatePATResult{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return CreatePATResult{}, err
	}
	tok := PersonalAccessToken{
		ID:          "pat_" + rawID,
		TenantID:    tenantID,
		PrincipalID: p.ID,
		Name:        name,
		TokenPrefix: prefix,
		TokenHash:   hash,
		Scopes:      validScopes,
		ExpiresAt:   expiresAt,
		CreatedAt:   s.now().UTC(),
	}
	if err := s.store.CreatePAT(ctx, tok); err != nil {
		return CreatePATResult{}, err
	}
	return CreatePATResult{
		Token:           tok,
		PlaintextSecret: plaintext,
	}, nil
}

// ListPATs lists PAT metadata (never hashes or plaintext) for a principal.
func (s *Service) ListPATs(ctx context.Context, principalID string) ([]PersonalAccessToken, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListPATs(ctx, tenantID, strings.TrimSpace(principalID))
}

// VerifyPAT validates a plaintext PAT against its SHA-256 hash, expiration, revocation,
// principal status, and optional required scope.
func (s *Service) VerifyPAT(ctx context.Context, plaintextSecret, requiredScope string) (PersonalAccessToken, Principal, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return PersonalAccessToken{}, Principal{}, err
	}
	if !strings.HasPrefix(plaintextSecret, PATPrefix) {
		return PersonalAccessToken{}, Principal{}, ErrUnauthorized
	}
	tok, err := s.store.GetPATByHash(ctx, tenantID, HashSecret(plaintextSecret))
	if err != nil {
		return PersonalAccessToken{}, Principal{}, ErrUnauthorized
	}
	if tok.RevokedAt != nil {
		return PersonalAccessToken{}, Principal{}, ErrTokenRevoked
	}
	if tok.ExpiresAt != nil && !s.now().UTC().Before(*tok.ExpiresAt) {
		return PersonalAccessToken{}, Principal{}, ErrTokenExpired
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, tok.PrincipalID)
	if err != nil {
		return PersonalAccessToken{}, Principal{}, ErrUnauthorized
	}
	if !p.Active {
		return PersonalAccessToken{}, Principal{}, ErrPrincipalInactive
	}
	if requiredScope != "" && !HasScope(tok.Scopes, requiredScope) {
		return PersonalAccessToken{}, Principal{}, ErrForbidden
	}
	return tok, p, nil
}

// GetPATByID fetches a PAT by ID within the caller's tenant.
func (s *Service) GetPATByID(ctx context.Context, tokenID string) (PersonalAccessToken, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return PersonalAccessToken{}, err
	}
	return s.store.GetPATByID(ctx, tenantID, strings.TrimSpace(tokenID))
}

// RevokePAT immediately revokes a PAT by ID.
func (s *Service) RevokePAT(ctx context.Context, tokenID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	return s.store.RevokePAT(ctx, tenantID, strings.TrimSpace(tokenID), s.now().UTC())
}

// --- Off-Hot-Path STS JWT Minting & Instant Valkey/NATS Revocation ---

// ExchangeTokenRequest requests a short-lived Ed25519 JWT verified locally by stravin-edge/stravin-node.
type ExchangeTokenRequest struct {
	PrincipalID   string   `json:"principal_id"`
	Audience      string   `json:"audience,omitempty"`
	RepoID        string   `json:"repo_id,omitempty"`
	CommitOID     string   `json:"commit_oid,omitempty"`
	RefGlobs      []string `json:"ref_globs,omitempty"`
	Scopes        []string `json:"scopes"`
	OnBehalfOf    string   `json:"on_behalf_of,omitempty"`
	IncludeClaims bool     `json:"include_claims,omitempty"`
	TTLSeconds    int64    `json:"ttl_seconds,omitempty"`
}

// ExchangeToken mints a short-lived Ed25519 JWT for an active principal.
// When on_behalf_of is supplied, it is permitted only for agent principals acting on behalf
// of an active human principal in the same tenant. When include_claims is true, verified
// per-scope principal claims are embedded and token TTL is capped at <= 60s.
func (s *Service) ExchangeToken(ctx context.Context, req ExchangeTokenRequest) (MintedToken, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return MintedToken{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.ExchangeToken", trace.WithAttributes(attribute.String("tenant_id", tenantID)))
	defer span.End()

	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(req.PrincipalID))
	if err != nil {
		return MintedToken{}, err
	}
	if !p.Active {
		return MintedToken{}, ErrPrincipalInactive
	}

	scopes, err := ValidatePATScopes(req.Scopes)
	if err != nil {
		return MintedToken{}, err
	}

	actorKind := inferActorKind(p.ID, p.ActorKind)
	onBehalfOf := strings.TrimSpace(req.OnBehalfOf)
	if onBehalfOf != "" {
		if actorKind != ActorKindAgent {
			return MintedToken{}, fmt.Errorf("%w: on_behalf_of is only valid for agent principals", ErrInvalidInput)
		}
		initiator, err := s.store.GetPrincipalByID(ctx, tenantID, onBehalfOf)
		if err != nil {
			return MintedToken{}, err
		}
		if !initiator.Active {
			return MintedToken{}, ErrPrincipalInactive
		}
		if inferActorKind(initiator.ID, initiator.ActorKind) != ActorKindHuman {
			return MintedToken{}, fmt.Errorf("%w: on_behalf_of must reference a human principal", ErrInvalidInput)
		}
		onBehalfOf = initiator.ID
	}

	var ttl time.Duration
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}

	mintReq := MintTokenRequest{
		TenantID:   tenantID,
		Subject:    p.ID,
		Audience:   req.Audience,
		RepoID:     req.RepoID,
		CommitOID:  req.CommitOID,
		RefGlobs:   req.RefGlobs,
		Scopes:     scopes,
		ActorKind:  actorKind,
		OnBehalfOf: onBehalfOf,
		RevEpoch:   p.RevEpoch,
		TTL:        ttl,
	}

	if req.IncludeClaims {
		if strings.TrimSpace(req.RepoID) == "" {
			return MintedToken{}, fmt.Errorf("%w: repo_id is required when include_claims is true", ErrInvalidInput)
		}
		resolved, err := s.ResolvePrincipalsForRepo(ctx, req.RepoID, []string{p.ID})
		if err != nil {
			return MintedToken{}, err
		}
		if len(resolved.Principals) > 0 {
			rp := resolved.Principals[0]
			mintReq.OrgRoles = rp.OrgRoles
			mintReq.RepoRole = rp.RepoRole
			mintReq.TeamIDs = rp.TeamIDs
			mintReq.TeamIDsTruncated = rp.TeamIDsTruncated
			mintReq.ClaimsEpoch = rp.ClaimsEpoch
		}
		mintReq.IncludePrincipalClaims = true
	}

	minted, err := s.jwks.MintToken(mintReq)
	if err != nil {
		return MintedToken{}, err
	}
	s.trackPrincipalJTI(tenantID, p.ID, minted.JTI, minted.ExpiresAt)
	s.tokensMinted.Add(ctx, 1, metric.WithAttributes(attribute.String("tenant_id", tenantID)))
	return minted, nil
}

// RevokeJTI writes auth:jti:revoked:{tenant_id}:{jti} to Valkey with remaining TTL
// and publishes an auth.principal.revoked event to STRAVIN_AUTH JetStream.
func (s *Service) RevokeJTI(ctx context.Context, jti, principalID, reason string, remainingTTL time.Duration) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	ctx, span := s.tracer.Start(ctx, "auth.RevokeJTI", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
		attribute.String("jti", jti),
	))
	defer span.End()

	jti = strings.TrimSpace(jti)
	if jti == "" {
		return fmt.Errorf("%w: jti is required", ErrInvalidInput)
	}
	if remainingTTL <= 0 {
		remainingTTL = MaxServiceJWT
	}
	if err := s.revocations.RevokeJTI(ctx, tenantID, jti, remainingTTL); err != nil {
		return fmt.Errorf("write valkey jti revocation: %w", err)
	}
	s.tokensRevoked.Add(ctx, 1, metric.WithAttributes(attribute.String("tenant_id", tenantID)))

	return s.publishAuthEvent(ctx, tenantID, principalID, "principal.revoked", "auth.principal.revoked", map[string]any{
		"principal_id": principalID,
		"reason":       nonEmpty(reason, "jti_revoked"),
		"revoked_jtis": []string{jti},
	})
}

// RevokePrincipal suspends or rotates a principal's revocation epoch, revokes all sessions and PATs,
// pushes revoked JTIs and rev_epoch to Valkey, and publishes stravin.auth.<tenant_id>.principal.revoked.
func (s *Service) RevokePrincipal(ctx context.Context, principalID, reason string, deactivate bool, activeJTIs []string) (int64, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return 0, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.RevokePrincipal", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
		attribute.String("principal_id", principalID),
	))
	defer span.End()

	now := s.now().UTC()
	epoch, err := s.store.IncrementRevEpoch(ctx, tenantID, principalID, deactivate)
	if err != nil {
		return 0, err
	}
	if err := s.store.RevokeAllPrincipalSessions(ctx, tenantID, principalID, now); err != nil {
		return 0, err
	}
	if err := s.store.RevokeAllPrincipalPATs(ctx, tenantID, principalID, now); err != nil {
		return 0, err
	}
	if err := s.revocations.SetRevocationEpoch(ctx, tenantID, principalID, epoch); err != nil {
		return 0, fmt.Errorf("write valkey rev_epoch: %w", err)
	}
	allJTIs := s.collectAndClearActiveJTIs(tenantID, principalID, activeJTIs)
	for _, item := range allJTIs {
		ttl := time.Until(item.expiresAt)
		if item.expiresAt.IsZero() || ttl <= 0 {
			ttl = MaxServiceJWT
		}
		if err := s.revocations.RevokeJTI(ctx, tenantID, item.jti, ttl); err != nil {
			return 0, fmt.Errorf("write valkey jti %s: %w", item.jti, err)
		}
	}
	revokedJTIStrings := make([]string, 0, len(allJTIs))
	for _, item := range allJTIs {
		revokedJTIStrings = append(revokedJTIStrings, item.jti)
	}
	s.tokensRevoked.Add(ctx, 1, metric.WithAttributes(attribute.String("tenant_id", tenantID)))

	if err := s.publishAuthEvent(ctx, tenantID, principalID, "principal.revoked", "auth.principal.revoked", map[string]any{
		"principal_id":     principalID,
		"reason":           nonEmpty(reason, "principal_revoked"),
		"revocation_epoch": epoch,
		"revoked_jtis":     revokedJTIStrings,
	}); err != nil {
		return epoch, err
	}
	return epoch, nil
}

func (s *Service) trackPrincipalJTI(tenantID, principalID, jti string, expiresAt time.Time) {
	if jti == "" {
		return
	}
	now := s.now().UTC()
	tk := tenantKey{tenantID, principalID}
	s.activeJTIsMu.Lock()
	defer s.activeJTIsMu.Unlock()
	existing := s.activeJTIs[tk]
	pruned := existing[:0]
	for _, item := range existing {
		if now.Before(item.expiresAt) {
			pruned = append(pruned, item)
		}
	}
	pruned = append(pruned, trackedJTI{jti: jti, expiresAt: expiresAt})
	s.activeJTIs[tk] = pruned
}

func (s *Service) collectAndClearActiveJTIs(tenantID, principalID string, explicit []string) []trackedJTI {
	now := s.now().UTC()
	tk := tenantKey{tenantID, principalID}
	s.activeJTIsMu.Lock()
	tracked := s.activeJTIs[tk]
	delete(s.activeJTIs, tk)
	s.activeJTIsMu.Unlock()

	seen := make(map[string]struct{}, len(tracked)+len(explicit))
	out := make([]trackedJTI, 0, len(tracked)+len(explicit))
	for _, item := range tracked {
		if now.Before(item.expiresAt) {
			if _, ok := seen[item.jti]; !ok {
				seen[item.jti] = struct{}{}
				out = append(out, item)
			}
		}
	}
	for _, jti := range explicit {
		if j := strings.TrimSpace(jti); j != "" {
			if _, ok := seen[j]; !ok {
				seen[j] = struct{}{}
				out = append(out, trackedJTI{jti: j, expiresAt: now.Add(MaxServiceJWT)})
			}
		}
	}
	return out
}

// RotateJWKS rotates the Ed25519 signing keypair and publishes stravin.auth.<tenant_id>.jwks.rotated.
func (s *Service) RotateJWKS(ctx context.Context) (string, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return "", err
	}
	kid, err := s.jwks.Rotate()
	if err != nil {
		return "", err
	}
	if err := s.publishAuthEvent(ctx, tenantID, "", "jwks.rotated", "auth.jwks.rotated", map[string]any{
		"kid": kid,
	}); err != nil {
		return kid, err
	}
	return kid, nil
}

// --- Coarse RBAC ---

// SetRoleBinding grants or updates a coarse role for (tenant_id, principal_id, repo_id).
func (s *Service) SetRoleBinding(ctx context.Context, principalID, repoID string, role Role) (RoleBinding, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return RoleBinding{}, err
	}
	parsedRole, err := ParseRole(string(role))
	if err != nil {
		return RoleBinding{}, err
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		repoID = OrgWildcardRepo
	}
	if _, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID)); err != nil {
		return RoleBinding{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return RoleBinding{}, err
	}
	binding := RoleBinding{
		ID:          "rb_" + rawID,
		TenantID:    tenantID,
		PrincipalID: strings.TrimSpace(principalID),
		RepoID:      repoID,
		Role:        parsedRole,
		CreatedAt:   s.now().UTC(),
	}
	if err := s.store.UpsertRoleBinding(ctx, binding); err != nil {
		return RoleBinding{}, err
	}
	_ = s.publishAuthEvent(ctx, tenantID, binding.PrincipalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"principal_id": binding.PrincipalID,
		"repo_id":      binding.RepoID,
		"role":         binding.Role,
	})
	return binding, nil
}

// DeleteRoleBinding removes a role binding for (tenant_id, principal_id, repo_id).
func (s *Service) DeleteRoleBinding(ctx context.Context, principalID, repoID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(repoID) == "" {
		repoID = OrgWildcardRepo
	}
	if err := s.store.DeleteRoleBinding(ctx, tenantID, strings.TrimSpace(principalID), strings.TrimSpace(repoID)); err != nil {
		return err
	}
	return s.publishAuthEvent(ctx, tenantID, principalID, "principal.role_changed", "auth.principal.role_changed", map[string]any{
		"principal_id": principalID,
		"repo_id":      repoID,
		"role":         "",
	})
}

// CheckPermission evaluates whether an active principal satisfies minimumRole on repoID.
func (s *Service) CheckPermission(ctx context.Context, principalID, repoID string, minimumRole Role) (bool, Role, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return false, RoleNone, err
	}
	minRole, err := ParseRole(string(minimumRole))
	if err != nil {
		return false, RoleNone, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			s.rbacChecksTotal.Add(ctx, 1, metric.WithAttributes(attribute.String("decision", "deny")))
			return false, RoleNone, nil
		}
		return false, RoleNone, err
	}
	if !p.Active {
		s.rbacChecksTotal.Add(ctx, 1, metric.WithAttributes(attribute.String("decision", "deny")))
		return false, RoleNone, nil
	}
	effective, err := s.store.GetEffectiveRole(ctx, tenantID, p.ID, strings.TrimSpace(repoID))
	if err != nil {
		return false, RoleNone, err
	}
	allowed := effective.Satisfies(minRole)
	decision := "deny"
	if allowed {
		decision = "allow"
	}
	s.rbacChecksTotal.Add(ctx, 1, metric.WithAttributes(attribute.String("decision", decision)))
	return allowed, effective, nil
}

// FilterPrincipals partitions principalIDs into allowed and denied lists for action on repoID
// per platform-auth.md §4.4 using a single batched monotonic RBAC evaluation.
func (s *Service) FilterPrincipals(ctx context.Context, repoID, action string, principalIDs []string) (allowed, denied []string, err error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	minRole, err := MinimumRoleForAction(action)
	if err != nil {
		return nil, nil, err
	}
	rolesByPrincipal, err := s.store.GetEffectiveRolesBatch(ctx, tenantID, principalIDs, strings.TrimSpace(repoID))
	if err != nil {
		return nil, nil, err
	}
	allowed = make([]string, 0, len(principalIDs))
	denied = make([]string, 0)
	for _, pid := range principalIDs {
		eff := rolesByPrincipal[pid]
		if eff.Satisfies(minRole) {
			s.rbacChecksTotal.Add(ctx, 1, metric.WithAttributes(attribute.String("decision", "allow")))
			allowed = append(allowed, pid)
		} else {
			s.rbacChecksTotal.Add(ctx, 1, metric.WithAttributes(attribute.String("decision", "deny")))
			denied = append(denied, pid)
		}
	}
	return allowed, denied, nil
}

// GetPermissionProvenance returns the monotonic effective role and all contributing grants
// (direct repo/org, inherited ancestor orgs, and cross-cutting team overlays) for a principal.
func (s *Service) GetPermissionProvenance(ctx context.Context, principalID, target string) (PermissionProvenance, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return PermissionProvenance{}, err
	}
	pid := strings.TrimSpace(principalID)
	tgt := strings.TrimSpace(target)
	if pid == "" || tgt == "" {
		return PermissionProvenance{}, fmt.Errorf("%w: principal_id and target are required", ErrInvalidInput)
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, pid)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return PermissionProvenance{
				PrincipalID:   pid,
				Target:        tgt,
				EffectiveRole: RoleNone,
				Entries:       []PermissionProvenanceEntry{},
			}, nil
		}
		return PermissionProvenance{}, err
	}
	if !p.Active {
		return PermissionProvenance{
			PrincipalID:   p.ID,
			Target:        tgt,
			EffectiveRole: RoleNone,
			Entries:       []PermissionProvenanceEntry{},
		}, nil
	}
	return s.store.GetPermissionProvenance(ctx, tenantID, p.ID, tgt)
}

func (s *Service) publishAuthEvent(ctx context.Context, tenantID, actorID, subjectSuffix, eventType string, payload map[string]any) error {
	s.bumpClaimsEpochForEvent(ctx, tenantID, subjectSuffix, payload)
	if s.events == nil {
		return nil
	}
	rawID, err := id.NewID()
	if err != nil {
		return err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal auth event payload: %w", err)
	}
	subject := fmt.Sprintf("stravin.auth.%s.%s", tenantID, subjectSuffix)
	return s.events.Publish(ctx, subject, events.Envelope{
		EventID:    "evt_" + rawID,
		EventType:  eventType,
		TenantID:   tenantID,
		ActorID:    actorID,
		OccurredAt: s.now().UTC(),
		Payload:    data,
	})
}

func nonEmpty(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}
