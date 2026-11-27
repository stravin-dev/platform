package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultWorkOSAPIBaseURL = "https://api.workos.com"
	workOSMaxReplaySkew     = 5 * time.Minute
)

// WorkOSSSOConfig configures the optional WorkOS SSO IdentityProvider adapter.
type WorkOSSSOConfig struct {
	TenantID       string
	ProviderID     string
	ClientID       string
	APIKey         string
	ConnectionID   string
	OrganizationID string
	RedirectURI    string
	APIBaseURL     string
	HTTPClient     *http.Client
}

// WorkOSSSOAdapter is the optional managed-SaaS WorkOS SSO broker implementing IdentityProvider.
// Per ADR-0003, WorkOS only authenticates the human and emits ExternalIdentityAssertion;
// stravin-auth remains the sole JWT/session issuer.
type WorkOSSSOAdapter struct {
	cfg    WorkOSSSOConfig
	client *http.Client
}

var _ IdentityProvider = (*WorkOSSSOAdapter)(nil)

// NewWorkOSSSOAdapter constructs a validated WorkOSSSOAdapter.
func NewWorkOSSSOAdapter(cfg WorkOSSSOConfig) (*WorkOSSSOAdapter, error) {
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.ConnectionID = strings.TrimSpace(cfg.ConnectionID)
	cfg.OrganizationID = strings.TrimSpace(cfg.OrganizationID)
	cfg.RedirectURI = strings.TrimSpace(cfg.RedirectURI)
	cfg.APIBaseURL = strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = DefaultWorkOSAPIBaseURL
	}
	if cfg.ClientID == "" || cfg.APIKey == "" {
		return nil, fmt.Errorf("%w: workos client_id and api_key are required", ErrInvalidInput)
	}
	if cfg.ConnectionID == "" && cfg.OrganizationID == "" {
		return nil, fmt.Errorf("%w: workos connection_id or organization_id is required", ErrInvalidInput)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = NewSafeHTTPClient(defaultEgressTimeout)
	}
	return &WorkOSSSOAdapter{cfg: cfg, client: client}, nil
}

// Protocol returns "workos".
func (w *WorkOSSSOAdapter) Protocol() string { return "workos" }

// BeginAuth builds the WorkOS SSO authorize redirect URL.
func (w *WorkOSSSOAdapter) BeginAuth(_ context.Context, req BeginAuthRequest) (string, error) {
	if strings.TrimSpace(req.State) == "" {
		return "", fmt.Errorf("%w: state is required", ErrInvalidInput)
	}
	redirectURI := strings.TrimSpace(req.RedirectURI)
	if redirectURI == "" {
		redirectURI = w.cfg.RedirectURI
	}
	if redirectURI == "" {
		return "", fmt.Errorf("%w: redirect_uri is required", ErrInvalidInput)
	}

	authURL, err := url.Parse(w.cfg.APIBaseURL + "/sso/authorize")
	if err != nil {
		return "", fmt.Errorf("parse workos authorize url: %w", err)
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", w.cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", req.State)
	if w.cfg.ConnectionID != "" {
		q.Set("connection", w.cfg.ConnectionID)
	}
	if w.cfg.OrganizationID != "" {
		q.Set("organization", w.cfg.OrganizationID)
	}
	if req.PKCEChallenge != "" {
		q.Set("code_challenge", req.PKCEChallenge)
		q.Set("code_challenge_method", "S256")
	}
	authURL.RawQuery = q.Encode()
	return authURL.String(), nil
}

// CompleteAuth exchanges a WorkOS authorization code for the user profile and normalizes
// it into the canonical ExternalIdentityAssertion.
func (w *WorkOSSSOAdapter) CompleteAuth(ctx context.Context, req CallbackRequest) (ExternalIdentityAssertion, error) {
	if strings.TrimSpace(req.Code) == "" {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: authorization code is required", ErrInvalidInput)
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", w.cfg.ClientID)
	form.Set("client_secret", w.cfg.APIKey)
	form.Set("code", req.Code)
	if req.PKCEVerifier != "" {
		form.Set("code_verifier", req.PKCEVerifier)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.APIBaseURL+"/sso/token", strings.NewReader(form.Encode()))
	if err != nil {
		return ExternalIdentityAssertion{}, fmt.Errorf("build workos token request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := w.client.Do(httpReq)
	if err != nil {
		return ExternalIdentityAssertion{}, fmt.Errorf("exchange workos code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: workos token endpoint status %d", ErrUnauthorized, resp.StatusCode)
	}

	var tokenResp struct {
		Profile struct {
			ID            string   `json:"id"`
			IdPID         string   `json:"idp_id"`
			Email         string   `json:"email"`
			EmailVerified *bool    `json:"email_verified,omitempty"`
			Groups        []string `json:"groups,omitempty"`
		} `json:"profile"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCResponseBytes)).Decode(&tokenResp); err != nil {
		return ExternalIdentityAssertion{}, fmt.Errorf("decode workos profile: %w", err)
	}

	sub := strings.TrimSpace(tokenResp.Profile.IdPID)
	if sub == "" {
		sub = strings.TrimSpace(tokenResp.Profile.ID)
	}
	email := strings.ToLower(strings.TrimSpace(tokenResp.Profile.Email))
	if sub == "" || email == "" {
		return ExternalIdentityAssertion{}, fmt.Errorf("%w: workos profile missing sub or email", ErrUnauthorized)
	}

	emailVerified := true
	if tokenResp.Profile.EmailVerified != nil {
		emailVerified = *tokenResp.Profile.EmailVerified
	}

	tenantID := req.TenantID
	if tenantID == "" {
		tenantID = w.cfg.TenantID
	}
	idpID := req.IdPID
	if idpID == "" {
		idpID = w.cfg.ProviderID
	}
	return ExternalIdentityAssertion{
		TenantID:      tenantID,
		IdPID:         idpID,
		ExternalSub:   sub,
		Email:         email,
		EmailVerified: emailVerified,
		Groups:        append([]string(nil), tokenResp.Profile.Groups...),
	}, nil
}

// WorkOSDirectorySyncAdapter normalizes HMAC-SHA256 signed WorkOS Directory Sync webhooks
// into canonical DirectorySyncEvents per platform-auth.md §4.6.
type WorkOSDirectorySyncAdapter struct {
	signingSecret string
	now           func() time.Time
}

var _ DirectorySyncAdapter = (*WorkOSDirectorySyncAdapter)(nil)

// NewWorkOSDirectorySyncAdapter constructs a WorkOSDirectorySyncAdapter with a per-tenant webhook secret.
func NewWorkOSDirectorySyncAdapter(signingSecret string, nowFn func() time.Time) (*WorkOSDirectorySyncAdapter, error) {
	signingSecret = strings.TrimSpace(signingSecret)
	if signingSecret == "" {
		return nil, fmt.Errorf("%w: workos webhook signing secret is required", ErrInvalidInput)
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &WorkOSDirectorySyncAdapter{
		signingSecret: signingSecret,
		now:           nowFn,
	}, nil
}

// Source returns "workos".
func (a *WorkOSDirectorySyncAdapter) Source() string { return "workos" }

// SignWorkOSWebhook produces a WorkOS-Signature header value ("t=<unix>, v1=<hmac-sha256-hex>").
func SignWorkOSWebhook(secret string, ts time.Time, payload []byte) string {
	tStr := strconv.FormatInt(ts.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(tStr))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	return fmt.Sprintf("t=%s, v1=%s", tStr, hex.EncodeToString(mac.Sum(nil)))
}

// ParseAndVerify verifies WorkOS-Signature HMAC-SHA256 + 5-minute replay window and normalizes
// dsync.user.* and dsync.group.* events into DirectorySyncEvents.
func (a *WorkOSDirectorySyncAdapter) ParseAndVerify(_ context.Context, req InboundSyncRequest) ([]DirectorySyncEvent, error) {
	sigHeader := headerLookupCaseInsensitive(req.Headers, "WorkOS-Signature")
	if err := a.verifySignature(sigHeader, req.Body); err != nil {
		return nil, err
	}

	var payload struct {
		ID    string          `json:"id"`
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(req.Body, &payload); err != nil {
		return nil, fmt.Errorf("%w: invalid workos webhook json", ErrInvalidInput)
	}
	if strings.TrimSpace(payload.Event) == "" {
		return nil, fmt.Errorf("%w: missing workos event type", ErrInvalidInput)
	}

	switch payload.Event {
	case "dsync.user.created", "dsync.user.updated":
		var u struct {
			ID     string `json:"id"`
			IdPID  string `json:"idp_id"`
			State  string `json:"state"`
			Emails []struct {
				Value   string `json:"value"`
				Primary bool   `json:"primary"`
			} `json:"emails"`
			Email string `json:"email"`
		}
		if err := json.Unmarshal(payload.Data, &u); err != nil {
			return nil, fmt.Errorf("%w: invalid workos user payload", ErrInvalidInput)
		}
		sub := nonEmpty(u.IdPID, u.ID)
		if sub == "" {
			return nil, fmt.Errorf("%w: workos user missing id", ErrInvalidInput)
		}
		if strings.EqualFold(u.State, "suspended") || strings.EqualFold(u.State, "inactive") {
			return []DirectorySyncEvent{{
				Kind:        DirSyncDeactivateUser,
				TenantID:    req.TenantID,
				IdPID:       req.IdPID,
				EventID:     payload.ID,
				ExternalSub: sub,
				Reason:      "workos_dsync_suspended",
			}}, nil
		}
		email := strings.ToLower(strings.TrimSpace(u.Email))
		for _, e := range u.Emails {
			if e.Primary && strings.TrimSpace(e.Value) != "" {
				email = strings.ToLower(strings.TrimSpace(e.Value))
				break
			}
			if email == "" && strings.TrimSpace(e.Value) != "" {
				email = strings.ToLower(strings.TrimSpace(e.Value))
			}
		}
		return []DirectorySyncEvent{{
			Kind:          DirSyncUpsertUser,
			TenantID:      req.TenantID,
			IdPID:         req.IdPID,
			EventID:       payload.ID,
			ExternalSub:   sub,
			Email:         email,
			EmailVerified: true,
		}}, nil

	case "dsync.user.deleted":
		var u struct {
			ID    string `json:"id"`
			IdPID string `json:"idp_id"`
		}
		if err := json.Unmarshal(payload.Data, &u); err != nil {
			return nil, fmt.Errorf("%w: invalid workos user delete payload", ErrInvalidInput)
		}
		sub := nonEmpty(u.IdPID, u.ID)
		if sub == "" {
			return nil, fmt.Errorf("%w: workos user delete missing id", ErrInvalidInput)
		}
		return []DirectorySyncEvent{{
			Kind:        DirSyncDeactivateUser,
			TenantID:    req.TenantID,
			IdPID:       req.IdPID,
			EventID:     payload.ID,
			ExternalSub: sub,
			Reason:      "workos_dsync_deleted",
		}}, nil

	case "dsync.group.created", "dsync.group.updated":
		var g struct {
			ID    string `json:"id"`
			IdPID string `json:"idp_id"`
			Name  string `json:"name"`
		}
		if err := json.Unmarshal(payload.Data, &g); err != nil {
			return nil, fmt.Errorf("%w: invalid workos group payload", ErrInvalidInput)
		}
		groupID := nonEmpty(g.IdPID, g.ID)
		if groupID == "" || strings.TrimSpace(g.Name) == "" {
			return nil, fmt.Errorf("%w: workos group missing id or name", ErrInvalidInput)
		}
		return []DirectorySyncEvent{{
			Kind:      DirSyncSyncGroup,
			TenantID:  req.TenantID,
			IdPID:     req.IdPID,
			EventID:   payload.ID,
			GroupID:   groupID,
			GroupName: strings.TrimSpace(g.Name),
		}}, nil

	case "dsync.group.user_added", "dsync.group.user_removed":
		var m struct {
			User struct {
				ID    string `json:"id"`
				IdPID string `json:"idp_id"`
			} `json:"user"`
			Group struct {
				ID    string `json:"id"`
				IdPID string `json:"idp_id"`
				Name  string `json:"name"`
			} `json:"group"`
		}
		if err := json.Unmarshal(payload.Data, &m); err != nil {
			return nil, fmt.Errorf("%w: invalid workos group membership payload", ErrInvalidInput)
		}
		userSub := nonEmpty(m.User.IdPID, m.User.ID)
		groupID := nonEmpty(m.Group.IdPID, m.Group.ID)
		if userSub == "" || groupID == "" {
			return nil, fmt.Errorf("%w: workos group membership missing user or group id", ErrInvalidInput)
		}
		if payload.Event == "dsync.group.user_removed" {
			return []DirectorySyncEvent{{
				Kind:        DirSyncRemoveGroupMember,
				TenantID:    req.TenantID,
				IdPID:       req.IdPID,
				EventID:     payload.ID,
				ExternalSub: userSub,
				GroupID:     groupID,
				GroupName:   strings.TrimSpace(m.Group.Name),
			}}, nil
		}
		return []DirectorySyncEvent{{
			Kind:       DirSyncSyncGroup,
			TenantID:   req.TenantID,
			IdPID:      req.IdPID,
			EventID:    payload.ID,
			GroupID:    groupID,
			GroupName:  strings.TrimSpace(m.Group.Name),
			MemberSubs: []string{userSub},
		}}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported workos dsync event %q", ErrInvalidInput, payload.Event)
	}
}

func (a *WorkOSDirectorySyncAdapter) verifySignature(header string, body []byte) error {
	header = strings.TrimSpace(header)
	if header == "" {
		return fmt.Errorf("%w: missing WorkOS-Signature header", ErrUnauthorized)
	}
	var tsStr, v1Hex string
	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch strings.TrimSpace(kv[0]) {
		case "t":
			tsStr = strings.TrimSpace(kv[1])
		case "v1":
			v1Hex = strings.TrimSpace(kv[1])
		}
	}
	if tsStr == "" || v1Hex == "" {
		return fmt.Errorf("%w: malformed WorkOS-Signature header", ErrUnauthorized)
	}
	tsSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid WorkOS-Signature timestamp", ErrUnauthorized)
	}
	now := a.now().UTC()
	skew := now.Sub(time.Unix(tsSec, 0).UTC())
	if skew < 0 {
		skew = -skew
	}
	if skew > workOSMaxReplaySkew {
		return fmt.Errorf("%w: stale WorkOS-Signature timestamp", ErrUnauthorized)
	}

	gotMAC, err := hex.DecodeString(v1Hex)
	if err != nil {
		return fmt.Errorf("%w: invalid WorkOS-Signature hex digest", ErrUnauthorized)
	}
	mac := hmac.New(sha256.New, []byte(a.signingSecret))
	_, _ = mac.Write([]byte(tsStr))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(body)
	expectedMAC := mac.Sum(nil)
	if !hmac.Equal(gotMAC, expectedMAC) {
		return fmt.Errorf("%w: invalid WorkOS-Signature digest", ErrUnauthorized)
	}
	return nil
}

func headerLookupCaseInsensitive(headers map[string]string, target string) string {
	for k, v := range headers {
		if strings.EqualFold(k, target) {
			return v
		}
	}
	return ""
}
