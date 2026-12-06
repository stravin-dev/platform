package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const maxUpstreamJSONBytes int64 = 1 << 20 // 1 MiB

// HTTPAuthClient implements AuthClient over HTTP against stravin-auth.
type HTTPAuthClient struct {
	baseURL *url.URL
	client  *http.Client
}

// NewHTTPAuthClient builds an HTTPAuthClient targeting baseURL.
func NewHTTPAuthClient(baseURL string, client *http.Client) (*HTTPAuthClient, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid auth upstream URL %q", ErrInvalidArgument, baseURL)
	}
	if client == nil {
		client = telemetry.NewHTTPClient(10 * time.Second)
	}
	return &HTTPAuthClient{baseURL: parsed, client: client}, nil
}

// VerifySession validates an opaque session secret via POST /v1/auth/sessions/verify.
func (c *HTTPAuthClient) VerifySession(ctx context.Context, tenantID, sessionSecret string) (*VerifiedSession, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(sessionSecret) == "" {
		return nil, ErrUnauthenticated
	}
	payload, err := json.Marshal(map[string]string{"session_secret": sessionSecret})
	if err != nil {
		return nil, err
	}
	req, err := c.newPOSTJSONRequest(ctx, "/v1/auth/sessions/verify", tenantID, payload)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req) //nolint:gosec // URL is constructed from operator-configured upstream baseURL
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ErrUnauthenticated
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: auth verify status %d", ErrUpstreamUnavailable, resp.StatusCode)
	}

	var out struct {
		Session   auth.Session   `json:"session"`
		Principal auth.Principal `json:"principal"`
		AvatarURL string         `json:"avatar_url,omitempty"`
		Role      string         `json:"role,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamJSONBytes)).Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: decode verify response: %w", ErrUpstreamUnavailable, err)
	}
	if out.Session.TenantID == "" || out.Principal.ID == "" {
		return nil, ErrUnauthenticated
	}
	avatarURL := out.AvatarURL
	if avatarURL == "" && out.Principal.Username != "" {
		avatarURL = auth.DefaultUserAvatarURL(out.Principal.Username)
	}
	return &VerifiedSession{
		SessionID: out.Session.ID,
		TenantID:  out.Session.TenantID,
		UserID:    out.Principal.ID,
		Username:  out.Principal.Username,
		Email:     out.Principal.Email,
		AvatarURL: avatarURL,
		Role:      out.Role,
		ExpiresAt: out.Session.ExpiresAt,
	}, nil
}

// VerifyPAT validates a personal access token and optional required scope via POST /v1/auth/pats/verify.
func (c *HTTPAuthClient) VerifyPAT(ctx context.Context, tenantID, token, requiredScope string) (*VerifiedSession, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(token) == "" {
		return nil, ErrUnauthenticated
	}
	payload, err := json.Marshal(map[string]string{
		"token":          token,
		"required_scope": requiredScope,
	})
	if err != nil {
		return nil, err
	}
	req, err := c.newPOSTJSONRequest(ctx, "/v1/auth/pats/verify", tenantID, payload)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req) //nolint:gosec // URL is constructed from operator-configured upstream baseURL
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthenticated
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, ErrForbidden
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: auth pat verify status %d", ErrUpstreamUnavailable, resp.StatusCode)
	}

	var out struct {
		Principal auth.Principal `json:"principal"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamJSONBytes)).Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: decode pat verify response: %w", ErrUpstreamUnavailable, err)
	}
	if out.Principal.ID == "" {
		return nil, ErrUnauthenticated
	}
	tid := strings.TrimSpace(out.Principal.TenantID)
	if tid == "" {
		tid = tenantID
	}
	return &VerifiedSession{
		TenantID: tid,
		UserID:   out.Principal.ID,
		Username: out.Principal.Username,
		Email:    out.Principal.Email,
	}, nil
}

// ExchangeCoreToken mints a short-lived Ed25519 JWT for stravin-edge via POST /v1/auth/sts/exchange.
func (c *HTTPAuthClient) ExchangeCoreToken(ctx context.Context, tenantID, bearerSecret, principalID, coreRepoID string, scopes []string) (string, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(bearerSecret) == "" || strings.TrimSpace(principalID) == "" {
		return "", ErrUnauthenticated
	}
	payload, err := json.Marshal(auth.ExchangeTokenRequest{
		PrincipalID: principalID,
		Audience:    auth.DefaultAudience,
		RepoID:      coreRepoID,
		Scopes:      scopes,
		TTLSeconds:  300,
	})
	if err != nil {
		return "", err
	}
	req, err := c.newPOSTJSONRequest(ctx, "/v1/auth/sts/exchange", tenantID, payload)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+bearerSecret)
	resp, err := c.client.Do(req) //nolint:gosec // URL is constructed from operator-configured upstream baseURL
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized {
		return "", ErrUnauthenticated
	}
	if resp.StatusCode == http.StatusForbidden {
		return "", ErrForbidden
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: auth sts exchange status %d", ErrUpstreamUnavailable, resp.StatusCode)
	}

	var minted auth.MintedToken
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamJSONBytes)).Decode(&minted); err != nil {
		return "", fmt.Errorf("%w: decode sts exchange response: %w", ErrUpstreamUnavailable, err)
	}
	if strings.TrimSpace(minted.AccessToken) == "" {
		return "", ErrUpstreamUnavailable
	}
	return minted.AccessToken, nil
}

// LoginWithPassword forwards a password login request to stravin-auth.
func (c *HTTPAuthClient) LoginWithPassword(ctx context.Context, tenantID string, rawBody []byte) (*LoginResponse, int, []byte, error) {
	return c.postLogin(ctx, "/v1/auth/login/password", tenantID, rawBody)
}

// FinishPasskeyLogin forwards a WebAuthn assertion finish request to stravin-auth.
func (c *HTTPAuthClient) FinishPasskeyLogin(ctx context.Context, tenantID string, rawBody []byte) (*LoginResponse, int, []byte, error) {
	return c.postLogin(ctx, "/v1/auth/passkeys/login/finish", tenantID, rawBody)
}

func (c *HTTPAuthClient) postLogin(ctx context.Context, path, tenantID string, rawBody []byte) (*LoginResponse, int, []byte, error) {
	req, err := c.newPOSTJSONRequest(ctx, path, tenantID, rawBody)
	if err != nil {
		return nil, http.StatusInternalServerError, nil, err
	}
	resp, err := c.client.Do(req) //nolint:gosec // URL is constructed from operator-configured upstream baseURL
	if err != nil {
		return nil, http.StatusBadGateway, nil, fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamJSONBytes))
	if err != nil {
		return nil, http.StatusBadGateway, nil, fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, body, nil
	}

	var login LoginResponse
	if err := json.Unmarshal(body, &login); err != nil {
		return nil, http.StatusBadGateway, nil, fmt.Errorf("%w: decode login response: %w", ErrUpstreamUnavailable, err)
	}
	return &login, resp.StatusCode, body, nil
}

// RevokeSession revokes an active session via POST /v1/auth/sessions/revoke.
func (c *HTTPAuthClient) RevokeSession(ctx context.Context, tenantID, sessionSecret string) error {
	if strings.TrimSpace(sessionSecret) == "" {
		return nil
	}
	payload, err := json.Marshal(map[string]string{"session_secret": sessionSecret})
	if err != nil {
		return err
	}
	req, err := c.newPOSTJSONRequest(ctx, "/v1/auth/sessions/revoke", tenantID, payload)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req) //nolint:gosec // URL is constructed from operator-configured upstream baseURL
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxUpstreamJSONBytes))
	if resp.StatusCode >= http.StatusInternalServerError {
		return fmt.Errorf("%w: auth revoke status %d", ErrUpstreamUnavailable, resp.StatusCode)
	}
	return nil
}

// CheckPermission queries POST /v1/auth/rbac/check to verify whether principalID holds at least minimumRole on repoID.
func (c *HTTPAuthClient) CheckPermission(ctx context.Context, tenantID, principalID, repoID string, minimumRole auth.Role) (bool, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(principalID) == "" || strings.TrimSpace(repoID) == "" {
		return false, nil
	}
	payload, err := json.Marshal(map[string]string{
		"principal_id": principalID,
		"repo_id":      repoID,
		"minimum_role": string(minimumRole),
	})
	if err != nil {
		return false, err
	}
	req, err := c.newPOSTJSONRequest(ctx, "/v1/auth/rbac/check", tenantID, payload)
	if err != nil {
		return false, err
	}
	resp, err := c.client.Do(req) //nolint:gosec // URL is constructed from operator-configured upstream baseURL
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxUpstreamJSONBytes))
		return false, fmt.Errorf("%w: auth rbac check status %d", ErrUpstreamUnavailable, resp.StatusCode)
	}
	var out struct {
		Allowed bool `json:"allowed"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamJSONBytes)).Decode(&out); err != nil {
		return false, fmt.Errorf("%w: decode rbac check: %w", ErrUpstreamUnavailable, err)
	}
	return out.Allowed, nil
}

// CheckAuditView checks server-side audit:view access via stravin-auth
// POST /v1/auth/principals/resolve-for-org (org scope) or /v1/auth/principals/resolve-for-repo (repo scope)
// (checking audit_view_scopes and admin/owner roles) with CheckPermission(RoleAdmin) fallback.
func (c *HTTPAuthClient) CheckAuditView(ctx context.Context, tenantID, principalID, scopeType, scopeID string) (bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	principalID = strings.TrimSpace(principalID)
	scopeID = strings.TrimSpace(scopeID)
	if tenantID == "" || principalID == "" || scopeID == "" {
		return false, nil
	}
	endpoint := "/v1/auth/principals/resolve-for-repo"
	reqBody := map[string]any{
		"repo_id":       scopeID,
		"principal_ids": []string{principalID},
	}
	if strings.EqualFold(strings.TrimSpace(scopeType), "org") {
		endpoint = "/v1/auth/principals/resolve-for-org"
		reqBody = map[string]any{
			"org_id":        scopeID,
			"principal_ids": []string{principalID},
		}
	}
	payload, err := json.Marshal(reqBody)
	if err == nil {
		if req, reqErr := c.newPOSTJSONRequest(ctx, endpoint, tenantID, payload); reqErr == nil {
			if resp, doErr := c.client.Do(req); doErr == nil { //nolint:gosec // operator-configured stravin-auth URL
				defer func() { _ = resp.Body.Close() }()
				if resp.StatusCode == http.StatusOK {
					var resolved struct {
						OrgAncestorIDs []string `json:"org_ancestor_ids"`
						Principals     []struct {
							PrincipalID     string   `json:"principal_id"`
							RepoRole        string   `json:"repo_role"`
							AuditViewScopes []string `json:"audit_view_scopes"`
							OrgRoles        []struct {
								OrgID string `json:"org_id"`
								Role  string `json:"role"`
							} `json:"org_roles"`
						} `json:"principals"`
					}
					if json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamJSONBytes)).Decode(&resolved) == nil {
						allowedScopes := map[string]struct{}{scopeID: {}}
						for _, anc := range resolved.OrgAncestorIDs {
							if a := strings.TrimSpace(anc); a != "" {
								allowedScopes[a] = struct{}{}
							}
						}
						for _, p := range resolved.Principals {
							if strings.TrimSpace(p.PrincipalID) != principalID {
								continue
							}
							for _, s := range p.AuditViewScopes {
								if _, ok := allowedScopes[strings.TrimSpace(s)]; ok {
									return true, nil
								}
							}
							if scopeType == "repo" && auth.Role(strings.ToLower(strings.TrimSpace(p.RepoRole))).Satisfies(auth.RoleAdmin) {
								return true, nil
							}
							for _, or := range p.OrgRoles {
								if _, ok := allowedScopes[strings.TrimSpace(or.OrgID)]; ok &&
									auth.Role(strings.ToLower(strings.TrimSpace(or.Role))).Satisfies(auth.RoleAdmin) {
									return true, nil
								}
							}
						}
					}
				} else {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxUpstreamJSONBytes))
				}
			}
		}
	}
	return c.CheckPermission(ctx, tenantID, principalID, scopeID, auth.RoleAdmin)
}

func (c *HTTPAuthClient) newPOSTJSONRequest(ctx context.Context, path, tenantID string, body []byte) (*http.Request, error) {
	u := *c.baseURL
	u.Path = strings.TrimRight(c.baseURL.Path, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body)) //nolint:gosec // G704: URL is built from operator-configured auth upstream baseURL
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	return req, nil
}

// HTTPReviewMetaFetcher implements ReviewMetaFetcher against stravin-review.
type HTTPReviewMetaFetcher struct {
	baseURL *url.URL
	client  *http.Client
}

// NewHTTPReviewMetaFetcher creates a metadata fetcher targeting stravin-review.
func NewHTTPReviewMetaFetcher(baseURL string, client *http.Client) (*HTTPReviewMetaFetcher, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid review upstream URL %q", ErrInvalidArgument, baseURL)
	}
	if client == nil {
		client = telemetry.NewHTTPClient(3 * time.Second)
	}
	return &HTTPReviewMetaFetcher{baseURL: parsed, client: client}, nil
}

// GetPRMetadata fetches lightweight pull request metadata for OpenGraph tag injection.
func (f *HTTPReviewMetaFetcher) GetPRMetadata(ctx context.Context, tenantID, actorID, repoID, prID string) (*PRMetadata, error) {
	u := *f.baseURL
	setUpstreamPath(&u, "/v1/repos/"+url.PathEscape(repoID)+"/pulls/"+url.PathEscape(prID))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil) //nolint:gosec // G704: URL is built from operator-configured review upstream baseURL with PathEscape
	if err != nil {
		return nil, err
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	if actorID != "" {
		req.Header.Set(ActorHeaderName, actorID)
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := f.client.Do(req) //nolint:gosec // URL is constructed from operator-configured upstream baseURL
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: review meta status %d", ErrUpstreamUnavailable, resp.StatusCode)
	}

	var envelope struct {
		PullRequest review.PullRequest `json:"pull_request"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamJSONBytes)).Decode(&envelope); err != nil {
		return nil, err
	}
	if envelope.PullRequest.Title == "" && envelope.PullRequest.ID == "" {
		return nil, ErrNotFound
	}
	return &PRMetadata{
		Title:       envelope.PullRequest.Title,
		Description: envelope.PullRequest.Description,
		Number:      envelope.PullRequest.Number,
		State:       string(envelope.PullRequest.State),
	}, nil
}

// GitDataBlobFetcher adapts review.GitDataClient to the web.BlobFetcher seam.
type GitDataBlobFetcher struct {
	client review.GitDataClient
}

// NewGitDataBlobFetcher wraps a Core GitDataClient as a BlobFetcher.
func NewGitDataBlobFetcher(client review.GitDataClient) *GitDataBlobFetcher {
	return &GitDataBlobFetcher{client: client}
}

// GetBlob streams raw blob bytes from Core GitData.GetBlob with mandatory tenant context.
func (f *GitDataBlobFetcher) GetBlob(ctx context.Context, tenantID, repoID, blobOID string, maxBytes uint64) ([]byte, error) {
	if f == nil || f.client == nil {
		return nil, ErrUpstreamUnavailable
	}
	data, err := f.client.GetBlob(tenant.WithTenant(ctx, tenantID), &review.GetBlobRequest{
		TenantID: tenantID,
		RepoID:   repoID,
		BlobOID:  blobOID,
		MaxBytes: maxBytes,
	})
	if err != nil {
		if errors.Is(err, review.ErrNotFound) {
			return nil, ErrNotFound
		}
		if errors.Is(err, review.ErrTenantMismatch) {
			return nil, ErrForbidden
		}
		return nil, fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
	return data, nil
}
