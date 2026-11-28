package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

// AccessChecker enforces per-recipient RBAC visibility filtering via stravin-auth
// so revoked or unauthorized users never receive leaked PR titles, comments, or mentions.
type AccessChecker interface {
	FilterAuthorized(ctx context.Context, tenantID, repoID, action string, principalIDs []string) ([]string, error)
}

// DenyAllAccessChecker is the fail-closed default when no AccessChecker is configured.
type DenyAllAccessChecker struct{}

// FilterAuthorized denies all principals by default (fail-closed).
func (DenyAllAccessChecker) FilterAuthorized(_ context.Context, _, _, _ string, _ []string) ([]string, error) {
	return nil, nil
}

// HTTPAuthAccessChecker calls stravin-auth's batch POST /v1/auth/rbac/filter endpoint.
type HTTPAuthAccessChecker struct {
	baseURL string
	client  *http.Client
}

// NewHTTPAuthAccessChecker creates an AccessChecker talking to stravin-auth.
func NewHTTPAuthAccessChecker(baseURL string, client *http.Client) *HTTPAuthAccessChecker {
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	return &HTTPAuthAccessChecker{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
	}
}

type rbacFilterRequest struct {
	RepoID       string   `json:"repo_id"`
	Action       string   `json:"action"`
	PrincipalIDs []string `json:"principal_ids"`
}

type rbacFilterResponse struct {
	AllowedPrincipalIDs []string `json:"allowed_principal_ids"`
	DeniedPrincipalIDs  []string `json:"denied_principal_ids"`
}

// FilterAuthorized queries stravin-auth POST /v1/auth/rbac/filter and returns only allowed principals.
// Fails closed on any transport or non-200 error.
func (c *HTTPAuthAccessChecker) FilterAuthorized(
	ctx context.Context,
	tenantID, repoID, action string,
	principalIDs []string,
) ([]string, error) {
	if len(principalIDs) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(rbacFilterRequest{
		RepoID:       repoID,
		Action:       action,
		PrincipalIDs: principalIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal rbac filter request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/rbac/filter", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build rbac filter request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call stravin-auth rbac filter: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("stravin-auth rbac filter returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var parsed rbacFilterResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode rbac filter response: %w", err)
	}
	return parsed.AllowedPrincipalIDs, nil
}
