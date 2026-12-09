package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// UpsertSSOProviderRequest configures a tenant's OIDC, Google OIDC preset, or WorkOS SSO provider.
type UpsertSSOProviderRequest struct {
	ID                   string   `json:"id,omitempty"`
	Protocol             string   `json:"protocol"`         // "oidc" | "workos"
	Preset               string   `json:"preset,omitempty"` // optional: "google"
	DisplayName          string   `json:"display_name"`
	IssuerURL            string   `json:"issuer_url,omitempty"`
	ClientID             string   `json:"client_id"`
	ClientSecret         string   `json:"client_secret,omitempty"`
	RedirectURI          string   `json:"redirect_uri,omitempty"`
	Scopes               []string `json:"scopes,omitempty"`
	HostedDomain         string   `json:"hosted_domain,omitempty"`
	WorkOSConnectionID   string   `json:"workos_connection_id,omitempty"`
	WorkOSOrganizationID string   `json:"workos_organization_id,omitempty"`
	WorkOSAPIBaseURL     string   `json:"workos_api_base_url,omitempty"`
	WorkOSWebhookSecret  string   `json:"workos_webhook_secret,omitempty"`
	AutoProvision        *bool    `json:"auto_provision,omitempty"`
	Enabled              *bool    `json:"enabled,omitempty"`
}

// UpsertSSOProvider creates or updates a tenant-scoped IdentityProvider configuration.
func (s *Service) UpsertSSOProvider(ctx context.Context, req UpsertSSOProviderRequest) (SSOProvider, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SSOProvider{}, err
	}
	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	preset := strings.ToLower(strings.TrimSpace(req.Preset))
	if preset == "google" {
		protocol = "oidc"
		if strings.TrimSpace(req.IssuerURL) == "" {
			req.IssuerURL = GoogleOIDCIssuer
		}
		if len(req.Scopes) == 0 {
			req.Scopes = []string{"openid", "email", "profile"}
		}
		if strings.TrimSpace(req.DisplayName) == "" {
			req.DisplayName = "Google Workspace"
		}
	}
	if protocol != "oidc" && protocol != "workos" {
		return SSOProvider{}, fmt.Errorf("%w: unsupported sso protocol %q", ErrInvalidInput, req.Protocol)
	}
	providerID := strings.TrimSpace(req.ID)
	if providerID == "" {
		rawID, err := id.NewID()
		if err != nil {
			return SSOProvider{}, err
		}
		providerID = "idp_" + rawID
	}
	autoProvision := true
	if req.AutoProvision != nil {
		autoProvision = *req.AutoProvision
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	now := s.now().UTC()
	p := SSOProvider{
		ID:                   providerID,
		TenantID:             tenantID,
		Protocol:             protocol,
		DisplayName:          nonEmpty(req.DisplayName, strings.ToUpper(protocol)),
		IssuerURL:            strings.TrimRight(strings.TrimSpace(req.IssuerURL), "/"),
		ClientID:             strings.TrimSpace(req.ClientID),
		ClientSecret:         req.ClientSecret,
		RedirectURI:          strings.TrimSpace(req.RedirectURI),
		Scopes:               append([]string(nil), req.Scopes...),
		HostedDomain:         strings.ToLower(strings.TrimSpace(req.HostedDomain)),
		WorkOSConnectionID:   strings.TrimSpace(req.WorkOSConnectionID),
		WorkOSOrganizationID: strings.TrimSpace(req.WorkOSOrganizationID),
		WorkOSAPIBaseURL:     strings.TrimRight(strings.TrimSpace(req.WorkOSAPIBaseURL), "/"),
		WorkOSWebhookSecret:  strings.TrimSpace(req.WorkOSWebhookSecret),
		AutoProvision:        autoProvision,
		Enabled:              enabled,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if _, err := s.buildIdentityProvider(p); err != nil {
		return SSOProvider{}, err
	}
	if err := s.store.UpsertSSOProvider(ctx, p); err != nil {
		return SSOProvider{}, err
	}
	s.invalidateIDPCache(tenantID, p.ID)
	return p, nil
}

// ListSSOProviders returns all SSO providers configured for the caller's tenant.
func (s *Service) ListSSOProviders(ctx context.Context) ([]SSOProvider, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListSSOProviders(ctx, tenantID)
}

// GetSSOProvider fetches a single SSO provider strictly within the caller's tenant.
func (s *Service) GetSSOProvider(ctx context.Context, providerID string) (SSOProvider, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SSOProvider{}, err
	}
	return s.store.GetSSOProvider(ctx, tenantID, strings.TrimSpace(providerID))
}

// DeleteSSOProvider removes an SSO provider configuration from the caller's tenant.
func (s *Service) DeleteSSOProvider(ctx context.Context, providerID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	providerID = strings.TrimSpace(providerID)
	if err := s.store.DeleteSSOProvider(ctx, tenantID, providerID); err != nil {
		return err
	}
	s.invalidateIDPCache(tenantID, providerID)
	return nil
}

// LinkExternalIdentity explicitly links a verified external (idp_id, external_sub) identity
// to an existing local principal in the same tenant.
func (s *Service) LinkExternalIdentity(ctx context.Context, idpID, externalSub, principalID string) (ExternalIdentity, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return ExternalIdentity{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(principalID))
	if err != nil {
		return ExternalIdentity{}, err
	}
	if !p.Active {
		return ExternalIdentity{}, ErrPrincipalInactive
	}
	idpID = strings.TrimSpace(idpID)
	externalSub = strings.TrimSpace(externalSub)
	if idpID == "" || externalSub == "" {
		return ExternalIdentity{}, fmt.Errorf("%w: idp_id and external_sub are required", ErrInvalidInput)
	}
	rawID, err := id.NewID()
	if err != nil {
		return ExternalIdentity{}, err
	}
	now := s.now().UTC()
	ext := ExternalIdentity{
		ID:          "ext_" + rawID,
		TenantID:    tenantID,
		IdPID:       idpID,
		ExternalSub: externalSub,
		PrincipalID: p.ID,
		Email:       p.Email,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.store.UpsertExternalIdentity(ctx, ext); err != nil {
		return ExternalIdentity{}, err
	}
	return ext, nil
}

// SSOBeginResult carries the external IdP redirect URL and single-use state metadata.
type SSOBeginResult struct {
	ProviderID  string    `json:"provider_id"`
	RedirectURL string    `json:"redirect_url"`
	State       string    `json:"state"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// BeginSSOLogin initiates an OIDC/WorkOS authorization redirect with cryptographic state,
// nonce, and PKCE S256 challenge persisted for single-use callback verification.
func (s *Service) BeginSSOLogin(ctx context.Context, providerID, redirectURI string) (SSOBeginResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SSOBeginResult{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.BeginSSOLogin", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
		attribute.String("provider_id", providerID),
	))
	defer span.End()

	provCfg, idp, err := s.resolveIdentityProvider(ctx, tenantID, strings.TrimSpace(providerID))
	if err != nil {
		return SSOBeginResult{}, err
	}
	if !provCfg.Enabled {
		return SSOBeginResult{}, ErrForbidden
	}

	state, err := GenerateRandomToken(32)
	if err != nil {
		return SSOBeginResult{}, err
	}
	nonce, err := GenerateRandomToken(32)
	if err != nil {
		return SSOBeginResult{}, err
	}
	verifier, err := GenerateRandomToken(32)
	if err != nil {
		return SSOBeginResult{}, err
	}
	challenge := PKCEChallengeS256(verifier)

	effectiveRedirect := strings.TrimSpace(redirectURI)
	if effectiveRedirect == "" {
		effectiveRedirect = provCfg.RedirectURI
	}

	authURL, err := idp.BeginAuth(ctx, BeginAuthRequest{
		TenantID:      tenantID,
		IdPID:         provCfg.ID,
		RedirectURI:   effectiveRedirect,
		State:         state,
		Nonce:         nonce,
		PKCEChallenge: challenge,
	})
	if err != nil {
		return SSOBeginResult{}, err
	}

	rawID, err := id.NewID()
	if err != nil {
		return SSOBeginResult{}, err
	}
	now := s.now().UTC()
	exp := now.Add(DefaultSSOStateTT)
	if err := s.store.CreateSSOAuthState(ctx, SSOAuthState{
		ID:           "sst_" + rawID,
		TenantID:     tenantID,
		ProviderID:   provCfg.ID,
		State:        state,
		Nonce:        nonce,
		PKCEVerifier: verifier,
		RedirectURI:  effectiveRedirect,
		ExpiresAt:    exp,
		CreatedAt:    now,
	}); err != nil {
		return SSOBeginResult{}, err
	}

	return SSOBeginResult{
		ProviderID:  provCfg.ID,
		RedirectURL: authURL,
		State:       state,
		ExpiresAt:   exp,
	}, nil
}

// SSOLoginResult returns the Stravin-minted session and Ed25519 JWT after external IdP login.
// Upstream IdP tokens are never forwarded downstream (ADR-0003 Sole Token Issuer Invariant).
type SSOLoginResult struct {
	Principal     Principal   `json:"principal"`
	Session       Session     `json:"session"`
	SessionSecret string      `json:"session_secret"`
	Token         MintedToken `json:"token"`
	ProviderID    string      `json:"provider_id"`
}

// CompleteSSOLogin validates the one-time state/PKCE/nonce, verifies the external IdP assertion,
// enforces no-auto-link on unverified/existing local accounts, and mints a Stravin session & JWT.
func (s *Service) CompleteSSOLogin(ctx context.Context, providerID, code, state string, sessionTTL time.Duration) (SSOLoginResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SSOLoginResult{}, err
	}
	ctx, span := s.tracer.Start(ctx, "auth.CompleteSSOLogin", trace.WithAttributes(
		attribute.String("tenant_id", tenantID),
		attribute.String("provider_id", providerID),
	))
	defer span.End()

	providerID = strings.TrimSpace(providerID)
	state = strings.TrimSpace(state)
	code = strings.TrimSpace(code)
	if providerID == "" || state == "" || code == "" {
		return SSOLoginResult{}, fmt.Errorf("%w: provider_id, code, and state are required", ErrInvalidInput)
	}

	authState, err := s.store.ConsumeSSOAuthState(ctx, tenantID, state, s.now().UTC())
	if err != nil {
		s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "sso"), attribute.String("outcome", "invalid_state")))
		if errors.Is(err, ErrTokenExpired) {
			return SSOLoginResult{}, ErrTokenExpired
		}
		return SSOLoginResult{}, ErrUnauthorized
	}
	if subtle.ConstantTimeCompare([]byte(authState.ProviderID), []byte(providerID)) != 1 {
		return SSOLoginResult{}, ErrUnauthorized
	}

	provCfg, idp, err := s.resolveIdentityProvider(ctx, tenantID, providerID)
	if err != nil {
		return SSOLoginResult{}, err
	}
	if !provCfg.Enabled {
		return SSOLoginResult{}, ErrForbidden
	}

	assertion, err := idp.CompleteAuth(ctx, CallbackRequest{
		TenantID:     tenantID,
		IdPID:        provCfg.ID,
		Code:         code,
		State:        state,
		Nonce:        authState.Nonce,
		PKCEVerifier: authState.PKCEVerifier,
		RedirectURI:  authState.RedirectURI,
	})
	if err != nil {
		s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "sso"), attribute.String("outcome", "idp_error")))
		return SSOLoginResult{}, err
	}

	p, err := s.resolveSSOPrincipal(ctx, tenantID, provCfg, assertion)
	if err != nil {
		s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "sso"), attribute.String("outcome", "denied")))
		return SSOLoginResult{}, err
	}

	sessRes, err := s.issueSession(ctx, tenantID, p, sessionTTL)
	if err != nil {
		return SSOLoginResult{}, err
	}

	// Sole Token Issuer Invariant: stravin-auth ALWAYS mints its own Ed25519 JWT.
	minted, err := s.jwks.MintToken(MintTokenRequest{
		TenantID: tenantID,
		Subject:  p.ID,
		Audience: DefaultAudience,
		Scopes:   []string{ScopeGitRead, ScopeReviewRead},
		RevEpoch: p.RevEpoch,
		TTL:      MaxServiceJWT,
	})
	if err != nil {
		return SSOLoginResult{}, err
	}
	s.trackPrincipalJTI(tenantID, p.ID, minted.JTI, minted.ExpiresAt)
	s.tokensMinted.Add(ctx, 1, metric.WithAttributes(attribute.String("tenant_id", tenantID)))
	s.loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("method", "sso"), attribute.String("outcome", "ok")))

	return SSOLoginResult{
		Principal:     sessRes.Principal,
		Session:       sessRes.Session,
		SessionSecret: sessRes.SessionSecret,
		Token:         minted,
		ProviderID:    provCfg.ID,
	}, nil
}

func (s *Service) resolveSSOPrincipal(ctx context.Context, tenantID string, prov SSOProvider, assertion ExternalIdentityAssertion) (Principal, error) {
	// 1. Existing immutable (tenant_id, idp_id, external_sub) link.
	ext, err := s.store.GetExternalIdentityBySub(ctx, tenantID, prov.ID, assertion.ExternalSub)
	if err == nil {
		p, pErr := s.store.GetPrincipalByID(ctx, tenantID, ext.PrincipalID)
		if pErr != nil {
			return Principal{}, pErr
		}
		if !p.Active {
			return Principal{}, ErrPrincipalInactive
		}
		return p, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Principal{}, err
	}

	// 2. No existing link: enforce ADR-0003 Account Takeover Prevention invariant.
	if !assertion.EmailVerified {
		return Principal{}, ErrAccountLinkRequired
	}
	if _, err := s.store.GetPrincipalByEmail(ctx, tenantID, assertion.Email); err == nil {
		// Pre-existing local account without explicit (tenant_id, idp_id, external_sub) link.
		return Principal{}, ErrAccountLinkRequired
	} else if !errors.Is(err, ErrNotFound) {
		return Principal{}, err
	}

	if !prov.AutoProvision {
		return Principal{}, ErrForbidden
	}

	return s.provisionExternalPrincipal(ctx, tenantID, prov.ID, assertion.ExternalSub, assertion.Email, assertion.EmailVerified)
}

func (s *Service) provisionExternalPrincipal(ctx context.Context, tenantID, idpID, externalSub, email string, emailVerified bool) (Principal, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return Principal{}, fmt.Errorf("%w: valid email is required for provisioning", ErrInvalidInput)
	}
	rawID, err := id.NewID()
	if err != nil {
		return Principal{}, err
	}
	baseUser := strings.SplitN(email, "@", 2)[0]
	username := baseUser
	if _, err := s.store.GetPrincipalByUsername(ctx, tenantID, username); err == nil {
		username = baseUser + "-" + strings.ToLower(rawID[:6])
	}
	now := s.now().UTC()
	p := Principal{
		ID:            "usr_" + rawID,
		TenantID:      tenantID,
		Username:      username,
		Email:         email,
		EmailVerified: emailVerified,
		Active:        true,
		RevEpoch:      0,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.CreatePrincipal(ctx, p); err != nil {
		return Principal{}, err
	}
	_ = s.provisionPersonalOrg(ctx, tenantID, p, "")
	extID, err := id.NewID()
	if err != nil {
		return Principal{}, err
	}
	if err := s.store.UpsertExternalIdentity(ctx, ExternalIdentity{
		ID:          "ext_" + extID,
		TenantID:    tenantID,
		IdPID:       idpID,
		ExternalSub: externalSub,
		PrincipalID: p.ID,
		Email:       p.Email,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		return Principal{}, err
	}
	return p, nil
}

func (s *Service) resolveIdentityProvider(ctx context.Context, tenantID, providerID string) (SSOProvider, IdentityProvider, error) {
	provCfg, err := s.store.GetSSOProvider(ctx, tenantID, providerID)
	if err != nil {
		return SSOProvider{}, nil, err
	}
	tk := tenantKey{tenantID, providerID}
	s.idpCacheMu.RLock()
	cached, ok := s.idpCache[tk]
	s.idpCacheMu.RUnlock()
	if ok {
		return provCfg, cached, nil
	}
	idp, err := s.buildIdentityProvider(provCfg)
	if err != nil {
		return SSOProvider{}, nil, err
	}
	s.idpCacheMu.Lock()
	s.idpCache[tk] = idp
	s.idpCacheMu.Unlock()
	return provCfg, idp, nil
}

func (s *Service) buildIdentityProvider(p SSOProvider) (IdentityProvider, error) {
	switch p.Protocol {
	case "oidc":
		return NewNativeOIDCProvider(OIDCProviderConfig{
			TenantID:             p.TenantID,
			ProviderID:           p.ID,
			IssuerURL:            p.IssuerURL,
			ClientID:             p.ClientID,
			ClientSecret:         p.ClientSecret,
			RedirectURI:          p.RedirectURI,
			Scopes:               p.Scopes,
			HostedDomain:         p.HostedDomain,
			RequireVerifiedEmail: true,
			HTTPClient:           s.egressClient,
			Now:                  s.now,
		})
	case "workos":
		return NewWorkOSSSOAdapter(WorkOSSSOConfig{
			TenantID:       p.TenantID,
			ProviderID:     p.ID,
			ClientID:       p.ClientID,
			APIKey:         p.ClientSecret,
			ConnectionID:   p.WorkOSConnectionID,
			OrganizationID: p.WorkOSOrganizationID,
			RedirectURI:    p.RedirectURI,
			APIBaseURL:     p.WorkOSAPIBaseURL,
			HTTPClient:     s.egressClient,
		})
	default:
		return nil, fmt.Errorf("%w: unsupported sso protocol %q", ErrInvalidInput, p.Protocol)
	}
}

func (s *Service) invalidateIDPCache(tenantID, providerID string) {
	s.idpCacheMu.Lock()
	delete(s.idpCache, tenantKey{tenantID, providerID})
	s.idpCacheMu.Unlock()
}

// --- SCIM 2.0 Bearer Tokens & Unified DirectorySync Pipeline ---

// CreateSCIMTokenResult returns the stored SCIM token metadata and one-time plaintext secret.
type CreateSCIMTokenResult struct {
	Token           SCIMToken `json:"token"`
	PlaintextSecret string    `json:"plaintext_secret"`
}

// CreateSCIMToken mints a scoped per-tenant SCIM 2.0 bearer token (SHA-256 hashed at rest).
func (s *Service) CreateSCIMToken(ctx context.Context, idpID, name string) (CreateSCIMTokenResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return CreateSCIMTokenResult{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return CreateSCIMTokenResult{}, fmt.Errorf("%w: scim token name is required", ErrInvalidInput)
	}
	idpID = nonEmpty(idpID, "scim_default")
	plaintext, prefix, hash, err := GenerateSCIMToken()
	if err != nil {
		return CreateSCIMTokenResult{}, err
	}
	rawID, err := id.NewID()
	if err != nil {
		return CreateSCIMTokenResult{}, err
	}
	tok := SCIMToken{
		ID:          "scim_" + rawID,
		TenantID:    tenantID,
		IdPID:       idpID,
		Name:        name,
		TokenPrefix: prefix,
		TokenHash:   hash,
		CreatedAt:   s.now().UTC(),
	}
	if err := s.store.CreateSCIMToken(ctx, tok); err != nil {
		return CreateSCIMTokenResult{}, err
	}
	return CreateSCIMTokenResult{
		Token:           tok,
		PlaintextSecret: plaintext,
	}, nil
}

// ListSCIMTokens returns SCIM 2.0 bearer token metadata for the caller's tenant.
// Secret hashes are cleared and never serialized.
func (s *Service) ListSCIMTokens(ctx context.Context) ([]SCIMToken, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	tokens, err := s.store.ListSCIMTokens(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if tokens == nil {
		return []SCIMToken{}, nil
	}
	for i := range tokens {
		tokens[i].TokenHash = ""
	}
	return tokens, nil
}

// VerifySCIMToken validates a SCIM bearer token strictly within the caller's tenant using
// SHA-256 lookup and constant-time hash comparison.
func (s *Service) VerifySCIMToken(ctx context.Context, bearerToken string) (SCIMToken, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SCIMToken{}, err
	}
	if !strings.HasPrefix(bearerToken, SCIMTokenPrefix) {
		return SCIMToken{}, ErrUnauthorized
	}
	computedHash := HashSecret(bearerToken)
	tok, err := s.store.GetSCIMTokenByHash(ctx, tenantID, computedHash)
	if err != nil {
		return SCIMToken{}, ErrUnauthorized
	}
	if subtle.ConstantTimeCompare([]byte(tok.TokenHash), []byte(computedHash)) != 1 {
		return SCIMToken{}, ErrUnauthorized
	}
	if tok.RevokedAt != nil {
		return SCIMToken{}, ErrTokenRevoked
	}
	return tok, nil
}

// RevokeSCIMToken revokes a tenant SCIM bearer token.
func (s *Service) RevokeSCIMToken(ctx context.Context, tokenID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	return s.store.RevokeSCIMToken(ctx, tenantID, strings.TrimSpace(tokenID), s.now().UTC())
}

// ApplyDirectorySyncEvents executes normalized DirectorySyncEvents from either native SCIM 2.0
// or optional WorkOS Directory Sync through the identical provisioning and instant-revocation pipeline.
func (s *Service) ApplyDirectorySyncEvents(ctx context.Context, evts []DirectorySyncEvent) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	for _, ev := range evts {
		if ev.TenantID != "" && subtle.ConstantTimeCompare([]byte(ev.TenantID), []byte(tenantID)) != 1 {
			return ErrForbidden
		}
		idpID := nonEmpty(ev.IdPID, "scim_default")
		switch ev.Kind {
		case DirSyncUpsertUser:
			if _, err := s.dirSyncUpsertUser(ctx, tenantID, idpID, ev); err != nil {
				return err
			}
		case DirSyncDeactivateUser:
			if err := s.dirSyncDeactivateUser(ctx, tenantID, idpID, ev); err != nil {
				return err
			}
		case DirSyncSyncGroup:
			if _, err := s.dirSyncUpsertGroup(ctx, tenantID, idpID, ev, "", RoleNone); err != nil {
				return err
			}
		case DirSyncRemoveGroupMember:
			if err := s.dirSyncRemoveGroupMember(ctx, tenantID, idpID, ev); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: unsupported directory sync event %q", ErrInvalidInput, ev.Kind)
		}
	}
	return nil
}

func (s *Service) dirSyncUpsertUser(ctx context.Context, tenantID, idpID string, ev DirectorySyncEvent) (Principal, error) {
	if ext, err := s.store.GetExternalIdentityBySub(ctx, tenantID, idpID, ev.ExternalSub); err == nil {
		p, err := s.store.GetPrincipalByID(ctx, tenantID, ext.PrincipalID)
		if err != nil {
			return Principal{}, err
		}
		changed := false
		if ev.Email != "" && !strings.EqualFold(p.Email, ev.Email) {
			p.Email = strings.ToLower(strings.TrimSpace(ev.Email))
			changed = true
		}
		if !p.Active {
			p.Active = true
			changed = true
		}
		if changed {
			p.UpdatedAt = s.now().UTC()
			if err := s.store.UpdatePrincipal(ctx, p); err != nil {
				return Principal{}, err
			}
		}
		return p, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Principal{}, err
	}

	// If ExternalSub is already a principal ID in this tenant, update it.
	if p, err := s.store.GetPrincipalByID(ctx, tenantID, ev.ExternalSub); err == nil {
		if ev.Email != "" {
			p.Email = strings.ToLower(strings.TrimSpace(ev.Email))
		}
		p.Active = true
		p.UpdatedAt = s.now().UTC()
		if err := s.store.UpdatePrincipal(ctx, p); err != nil {
			return Principal{}, err
		}
		return p, nil
	}

	return s.provisionExternalPrincipal(ctx, tenantID, idpID, ev.ExternalSub, ev.Email, ev.EmailVerified)
}

func (s *Service) dirSyncDeactivateUser(ctx context.Context, tenantID, idpID string, ev DirectorySyncEvent) error {
	principalID, err := s.resolveDirectoryPrincipalID(ctx, tenantID, idpID, ev.ExternalSub)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil // Idempotent deactivation
		}
		return err
	}
	_, err = s.RevokePrincipal(ctx, principalID, nonEmpty(ev.Reason, "scim_deactivated"), true, nil)
	return err
}

func (s *Service) resolveDirectoryPrincipalID(ctx context.Context, tenantID, idpID, externalSubOrID string) (string, error) {
	externalSubOrID = strings.TrimSpace(externalSubOrID)
	if externalSubOrID == "" {
		return "", ErrNotFound
	}
	if ext, err := s.store.GetExternalIdentityBySub(ctx, tenantID, idpID, externalSubOrID); err == nil {
		return ext.PrincipalID, nil
	}
	if p, err := s.store.GetPrincipalByID(ctx, tenantID, externalSubOrID); err == nil {
		return p.ID, nil
	}
	return "", ErrNotFound
}

func (s *Service) dirSyncUpsertGroup(
	ctx context.Context,
	tenantID, idpID string,
	ev DirectorySyncEvent,
	mappedRepoID string,
	mappedRole Role,
) (DirectoryGroup, error) {
	now := s.now().UTC()
	existing, err := s.store.GetDirectoryGroupByExternalID(ctx, tenantID, idpID, ev.GroupID)
	if err != nil && errors.Is(err, ErrNotFound) {
		existing, err = s.store.GetDirectoryGroupByID(ctx, tenantID, ev.GroupID)
	}
	isNew := errors.Is(err, ErrNotFound)
	if err != nil && !isNew {
		return DirectoryGroup{}, err
	}

	var prevMembers []string
	var g DirectoryGroup
	if isNew {
		rawID, err := id.NewID()
		if err != nil {
			return DirectoryGroup{}, err
		}
		g = DirectoryGroup{
			ID:              "grp_" + rawID,
			TenantID:        tenantID,
			IdPID:           idpID,
			ExternalGroupID: ev.GroupID,
			DisplayName:     nonEmpty(ev.GroupName, ev.GroupID),
			MappedRepoID:    nonEmpty(mappedRepoID, OrgWildcardRepo),
			MappedRole:      mappedRole,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
	} else {
		g = existing
		prevMembers = append([]string(nil), existing.MemberPrincipalIDs...)
		if ev.GroupName != "" {
			g.DisplayName = ev.GroupName
		}
		if mappedRepoID != "" {
			g.MappedRepoID = mappedRepoID
		}
		if mappedRole != RoleNone {
			g.MappedRole = mappedRole
		}
		g.UpdatedAt = now
	}

	if g.MappedRole == RoleNone {
		g.MappedRole = inferRoleFromGroupName(g.DisplayName)
	}
	if g.MappedRepoID == "" {
		g.MappedRepoID = OrgWildcardRepo
	}

	resolvedMembers := make([]string, 0, len(ev.MemberSubs))
	if len(ev.MemberSubs) > 0 {
		for _, sub := range ev.MemberSubs {
			pid, rErr := s.resolveDirectoryPrincipalID(ctx, tenantID, idpID, sub)
			if rErr != nil {
				continue
			}
			if !slices.Contains(resolvedMembers, pid) {
				resolvedMembers = append(resolvedMembers, pid)
			}
		}
		// For delta WorkOS user_added events, merge with existing members; for SCIM PUT/POST, replace.
		if strings.HasPrefix(ev.EventID, "event_") || (len(ev.MemberSubs) == 1 && !isNew && len(prevMembers) > 0 && ev.EventID != "") {
			for _, existingPID := range prevMembers {
				if !slices.Contains(resolvedMembers, existingPID) {
					resolvedMembers = append(resolvedMembers, existingPID)
				}
			}
		}
		g.MemberPrincipalIDs = resolvedMembers
	}

	if err := s.store.UpsertDirectoryGroup(ctx, g); err != nil {
		return DirectoryGroup{}, err
	}

	if g.MappedRole != RoleNone {
		for _, pid := range g.MemberPrincipalIDs {
			if _, err := s.SetRoleBinding(ctx, pid, g.MappedRepoID, g.MappedRole); err != nil {
				return DirectoryGroup{}, err
			}
		}
		for _, oldPID := range prevMembers {
			if !slices.Contains(g.MemberPrincipalIDs, oldPID) {
				if err := s.recomputeGroupRoleBinding(ctx, tenantID, oldPID, g.MappedRepoID); err != nil {
					return DirectoryGroup{}, err
				}
			}
		}
	}
	return g, nil
}

func (s *Service) dirSyncRemoveGroupMember(ctx context.Context, tenantID, idpID string, ev DirectorySyncEvent) error {
	g, err := s.store.GetDirectoryGroupByExternalID(ctx, tenantID, idpID, ev.GroupID)
	if err != nil && errors.Is(err, ErrNotFound) {
		g, err = s.store.GetDirectoryGroupByID(ctx, tenantID, ev.GroupID)
	}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	pid, err := s.resolveDirectoryPrincipalID(ctx, tenantID, idpID, ev.ExternalSub)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	filtered := make([]string, 0, len(g.MemberPrincipalIDs))
	for _, m := range g.MemberPrincipalIDs {
		if m != pid {
			filtered = append(filtered, m)
		}
	}
	g.MemberPrincipalIDs = filtered
	g.UpdatedAt = s.now().UTC()
	if err := s.store.UpsertDirectoryGroup(ctx, g); err != nil {
		return err
	}
	if g.MappedRole != RoleNone {
		return s.recomputeGroupRoleBinding(ctx, tenantID, pid, g.MappedRepoID)
	}
	return nil
}

func (s *Service) recomputeGroupRoleBinding(ctx context.Context, tenantID, principalID, repoID string) error {
	groups, err := s.store.ListDirectoryGroups(ctx, tenantID)
	if err != nil {
		return err
	}
	var best Role
	for _, g := range groups {
		if g.MappedRepoID == repoID && g.MappedRole != RoleNone && slices.Contains(g.MemberPrincipalIDs, principalID) {
			best = HigherRole(best, g.MappedRole)
		}
	}
	if best != RoleNone {
		_, err := s.SetRoleBinding(ctx, principalID, repoID, best)
		return err
	}
	err = s.DeleteRoleBinding(ctx, principalID, repoID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func inferRoleFromGroupName(name string) Role {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(lower, "owner"):
		return RoleOwner
	case strings.Contains(lower, "admin"):
		return RoleAdmin
	case strings.Contains(lower, "maintainer"):
		return RoleMaintainer
	case strings.Contains(lower, "write") || strings.Contains(lower, "dev") || strings.Contains(lower, "engineer"):
		return RoleWrite
	case strings.Contains(lower, "read") || strings.Contains(lower, "viewer"):
		return RoleRead
	default:
		return RoleNone
	}
}

// --- Native SCIM 2.0 Service Operations ---

// SCIMListUsers returns all tenant principals formatted as RFC 7644 SCIM ListResponse.
func (s *Service) SCIMListUsers(ctx context.Context) (SCIMListResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SCIMListResponse{}, err
	}
	principals, err := s.store.ListPrincipals(ctx, tenantID)
	if err != nil {
		return SCIMListResponse{}, err
	}
	resources := make([]SCIMUser, 0, len(principals))
	for _, p := range principals {
		resources = append(resources, principalToSCIMUser(p))
	}
	return SCIMListResponse{
		Schemas:      []string{SCIMSchemaListResponse},
		TotalResults: len(resources),
		StartIndex:   1,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}, nil
}

// SCIMGetUser returns a single tenant principal as a SCIM 2.0 User resource.
func (s *Service) SCIMGetUser(ctx context.Context, userID string) (SCIMUser, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SCIMUser{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, strings.TrimSpace(userID))
	if err != nil {
		return SCIMUser{}, err
	}
	return principalToSCIMUser(p), nil
}

// SCIMMutateUser processes POST/PUT/PATCH/DELETE /v1/auth/scim/v2/Users through SCIM2DirectorySyncAdapter
// and ApplyDirectorySyncEvents.
func (s *Service) SCIMMutateUser(ctx context.Context, idpID, method, path string, body []byte) (SCIMUser, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SCIMUser{}, err
	}
	adapter := NewSCIM2DirectorySyncAdapter()
	evts, err := adapter.ParseAndVerify(ctx, InboundSyncRequest{
		TenantID: tenantID,
		IdPID:    nonEmpty(idpID, "scim_default"),
		Method:   method,
		Path:     path,
		Body:     body,
	})
	if err != nil {
		return SCIMUser{}, err
	}
	if err := s.ApplyDirectorySyncEvents(ctx, evts); err != nil {
		return SCIMUser{}, err
	}
	if method == http.MethodDelete || len(evts) == 0 {
		return SCIMUser{}, nil
	}
	pid, err := s.resolveDirectoryPrincipalID(ctx, tenantID, nonEmpty(idpID, "scim_default"), evts[0].ExternalSub)
	if err != nil {
		return SCIMUser{}, err
	}
	p, err := s.store.GetPrincipalByID(ctx, tenantID, pid)
	if err != nil {
		return SCIMUser{}, err
	}
	return principalToSCIMUser(p), nil
}

// SCIMListGroups returns all tenant directory groups formatted as RFC 7644 SCIM ListResponse.
func (s *Service) SCIMListGroups(ctx context.Context) (SCIMListResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SCIMListResponse{}, err
	}
	groups, err := s.store.ListDirectoryGroups(ctx, tenantID)
	if err != nil {
		return SCIMListResponse{}, err
	}
	resources := make([]SCIMGroup, 0, len(groups))
	for _, g := range groups {
		resources = append(resources, directoryGroupToSCIM(g))
	}
	return SCIMListResponse{
		Schemas:      []string{SCIMSchemaListResponse},
		TotalResults: len(resources),
		StartIndex:   1,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}, nil
}

// SCIMGetGroup returns a single SCIM 2.0 Group resource.
func (s *Service) SCIMGetGroup(ctx context.Context, groupID string) (SCIMGroup, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SCIMGroup{}, err
	}
	g, err := s.store.GetDirectoryGroupByID(ctx, tenantID, strings.TrimSpace(groupID))
	if err != nil {
		return SCIMGroup{}, err
	}
	return directoryGroupToSCIM(g), nil
}

// SCIMMutateGroup processes POST/PUT/PATCH/DELETE /v1/auth/scim/v2/Groups.
func (s *Service) SCIMMutateGroup(ctx context.Context, idpID, method, path string, body []byte) (SCIMGroup, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SCIMGroup{}, err
	}
	idpID = nonEmpty(idpID, "scim_default")
	if method == http.MethodDelete {
		groupID := extractSCIMResourceID(path, "/Groups")
		g, err := s.store.GetDirectoryGroupByID(ctx, tenantID, groupID)
		if err != nil {
			return SCIMGroup{}, err
		}
		if err := s.store.DeleteDirectoryGroup(ctx, tenantID, groupID); err != nil {
			return SCIMGroup{}, err
		}
		if g.MappedRole != RoleNone {
			for _, pid := range g.MemberPrincipalIDs {
				if err := s.recomputeGroupRoleBinding(ctx, tenantID, pid, g.MappedRepoID); err != nil {
					return SCIMGroup{}, err
				}
			}
		}
		return SCIMGroup{}, nil
	}

	var optionalExt struct {
		MappedRepoID string `json:"mappedRepoId,omitempty"`
		MappedRole   Role   `json:"mappedRole,omitempty"`
	}
	_ = json.Unmarshal(body, &optionalExt)

	adapter := NewSCIM2DirectorySyncAdapter()
	evts, err := adapter.ParseAndVerify(ctx, InboundSyncRequest{
		TenantID: tenantID,
		IdPID:    idpID,
		Method:   method,
		Path:     path,
		Body:     body,
	})
	if err != nil {
		return SCIMGroup{}, err
	}

	var lastGroup DirectoryGroup
	for _, ev := range evts {
		switch ev.Kind {
		case DirSyncSyncGroup:
			g, err := s.dirSyncUpsertGroup(ctx, tenantID, idpID, ev, optionalExt.MappedRepoID, optionalExt.MappedRole)
			if err != nil {
				return SCIMGroup{}, err
			}
			lastGroup = g
		case DirSyncRemoveGroupMember:
			if err := s.dirSyncRemoveGroupMember(ctx, tenantID, idpID, ev); err != nil {
				return SCIMGroup{}, err
			}
		}
	}
	if lastGroup.ID == "" {
		groupID := extractSCIMResourceID(path, "/Groups")
		g, err := s.store.GetDirectoryGroupByID(ctx, tenantID, groupID)
		if err != nil {
			return SCIMGroup{}, err
		}
		lastGroup = g
	}
	return directoryGroupToSCIM(lastGroup), nil
}

// ProcessWorkOSDirectoryWebhook verifies a WorkOS-Signature webhook against the tenant's
// configured WorkOS provider secret and applies the normalized DirectorySyncEvents.
func (s *Service) ProcessWorkOSDirectoryWebhook(ctx context.Context, providerID string, headers map[string]string, body []byte) ([]DirectorySyncEvent, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	prov, err := s.store.GetSSOProvider(ctx, tenantID, strings.TrimSpace(providerID))
	if err != nil {
		return nil, err
	}
	adapter, err := NewWorkOSDirectorySyncAdapter(prov.WorkOSWebhookSecret, s.now)
	if err != nil {
		return nil, err
	}
	evts, err := adapter.ParseAndVerify(ctx, InboundSyncRequest{
		TenantID: tenantID,
		IdPID:    prov.ID,
		Method:   http.MethodPost,
		Path:     "/v1/auth/dsync/workos/webhooks",
		Headers:  headers,
		Body:     body,
	})
	if err != nil {
		return nil, err
	}
	if err := s.ApplyDirectorySyncEvents(ctx, evts); err != nil {
		return nil, err
	}
	return evts, nil
}

func principalToSCIMUser(p Principal) SCIMUser {
	active := p.Active
	return SCIMUser{
		Schemas:  []string{SCIMSchemaUser},
		ID:       p.ID,
		UserName: p.Email,
		Active:   &active,
		Emails:   []SCIMEmail{{Value: p.Email, Primary: true}},
	}
}

func directoryGroupToSCIM(g DirectoryGroup) SCIMGroup {
	members := make([]SCIMGroupMember, 0, len(g.MemberPrincipalIDs))
	for _, pid := range g.MemberPrincipalIDs {
		members = append(members, SCIMGroupMember{Value: pid})
	}
	return SCIMGroup{
		Schemas:      []string{SCIMSchemaGroup},
		ID:           g.ID,
		ExternalID:   g.ExternalGroupID,
		DisplayName:  g.DisplayName,
		Members:      members,
		MappedRepoID: g.MappedRepoID,
		MappedRole:   g.MappedRole,
	}
}
