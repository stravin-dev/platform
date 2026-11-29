// Package rbac provides a shared HTTP client and interface for verifying
// repository- and tenant-level RBAC permissions against stravin-auth.
package rbac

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

const (
	// ActorHeaderName is the canonical internal header carrying the BFF-verified actor ID.
	ActorHeaderName = "X-Stravin-Actor-ID"

	// RoleRead grants read-only access to a repository.
	RoleRead = "read"
	// RoleWrite grants read/write access (PRs, reviews, runs, queue mutations).
	RoleWrite = "write"
	// RoleMaintainer grants maintainer access.
	RoleMaintainer = "maintainer"
	// RoleAdmin grants administrative access (policies, webhooks, org/tenant settings).
	RoleAdmin = "admin"
	// RoleOwner grants owner access.
	RoleOwner = "owner"

	// OrgWildcardRepo represents a tenant-wide role binding applicable to every repo.
	OrgWildcardRepo = "*"
)

// Checker evaluates whether principalID holds at least minimumRole on repoID within tenantID.
type Checker interface {
	CheckPermission(ctx context.Context, tenantID, principalID, repoID, minimumRole string) (bool, error)
}

// HTTPChecker calls stravin-auth's POST /v1/auth/rbac/check endpoint.
// Fails closed on any transport, status, or decode error.
type HTTPChecker struct {
	baseURL string
	client  *http.Client
}

// NewHTTPChecker creates an HTTPChecker targeting baseURL.
func NewHTTPChecker(baseURL string, client *http.Client) *HTTPChecker {
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	return &HTTPChecker{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
	}
}

// CheckPermission queries stravin-auth POST /v1/auth/rbac/check.
func (c *HTTPChecker) CheckPermission(ctx context.Context, tenantID, principalID, repoID, minimumRole string) (bool, error) {
	if c == nil || c.baseURL == "" {
		return false, nil
	}
	tenantID = strings.TrimSpace(tenantID)
	principalID = strings.TrimSpace(principalID)
	repoID = strings.TrimSpace(repoID)
	minimumRole = strings.TrimSpace(minimumRole)
	if tenantID == "" || principalID == "" || repoID == "" || minimumRole == "" {
		return false, nil
	}

	payload, err := json.Marshal(map[string]string{
		"principal_id": principalID,
		"repo_id":      repoID,
		"minimum_role": minimumRole,
	})
	if err != nil {
		return false, fmt.Errorf("marshal rbac check: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/rbac/check", bytes.NewReader(payload)) //nolint:gosec // G704: baseURL is operator-configured stravin-auth URL
	if err != nil {
		return false, fmt.Errorf("build rbac check request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.client.Do(req) //nolint:gosec // operator-configured stravin-auth endpoint
	if err != nil {
		return false, fmt.Errorf("call stravin-auth rbac check: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("stravin-auth rbac check returned HTTP %d", resp.StatusCode)
	}

	var out struct {
		Allowed bool `json:"allowed"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return false, fmt.Errorf("decode rbac check response: %w", err)
	}
	return out.Allowed, nil
}

// ActorFromRequest extracts the verified actor ID from r.
func ActorFromRequest(r *http.Request) string {
	return strings.TrimSpace(r.Header.Get(ActorHeaderName))
}

// EnforceRequest verifies that the request carries a verified actor ID and satisfies minimumRole on repoID.
// Returns (statusCode, errorMessage, ok). When ok is false, the caller should respond with statusCode.
func EnforceRequest(r *http.Request, checker Checker, repoID, minimumRole string) (int, string, bool) {
	if checker == nil {
		return http.StatusOK, "", true
	}
	tenantID, err := tenant.FromContext(r.Context())
	if err != nil || strings.TrimSpace(tenantID) == "" {
		return http.StatusBadRequest, "missing tenant", false
	}
	actorID := ActorFromRequest(r)
	if actorID == "" {
		return http.StatusUnauthorized, "authentication required", false
	}
	allowed, err := checker.CheckPermission(r.Context(), tenantID, actorID, repoID, minimumRole)
	if err != nil || !allowed {
		return http.StatusForbidden, "forbidden", false
	}
	return http.StatusOK, "", true
}
