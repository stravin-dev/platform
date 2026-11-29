package auth

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	defaultReviewCheckTimeout = 5 * time.Second
	maxReviewCheckRespBytes   = 64 << 10
)

// RepoCollisionChecker verifies whether a repository already exists at ownerPath/repoName
// in stravin-review so sibling sub-organizations and repositories share one namespace.
type RepoCollisionChecker interface {
	RepoExists(ctx context.Context, tenantID, ownerPath, repoName string) (bool, error)
}

// HTTPRepoCollisionChecker queries stravin-review's internal catalog endpoint
// GET /v1/catalog/repos/{org}/{repo} (visibility-independent) and fails closed on non-404 errors.
type HTTPRepoCollisionChecker struct {
	BaseURL string
	Client  *http.Client
}

// RepoExists returns true if stravin-review reports a repository at ownerPath/repoName (200),
// false if 404, and an error on any transport failure or unexpected status code (fail-closed).
func (c *HTTPRepoCollisionChecker) RepoExists(ctx context.Context, tenantID, ownerPath, repoName string) (bool, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return false, fmt.Errorf("stravin-review base URL is not configured")
	}
	parsedBase, err := url.Parse(base)
	if err != nil || parsedBase.Scheme == "" || parsedBase.Host == "" {
		return false, fmt.Errorf("invalid stravin-review base URL %q", c.BaseURL)
	}
	client := c.Client
	if client == nil {
		client = telemetry.NewHTTPClient(defaultReviewCheckTimeout)
	}

	escapedPath := strings.TrimRight(parsedBase.Path, "/") +
		"/v1/catalog/repos/" + url.PathEscape(ownerPath) + "/" + url.PathEscape(repoName)
	target := *parsedBase
	if unescaped, uErr := url.PathUnescape(escapedPath); uErr == nil {
		target.Path = unescaped
		if unescaped != escapedPath {
			target.RawPath = escapedPath
		} else {
			target.RawPath = ""
		}
	} else {
		target.Path = escapedPath
		target.RawPath = ""
	}
	target.RawQuery = ""

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) //nolint:gosec // G704: service-configured stravin-review BaseURL with PathEscape
	if err != nil {
		return false, err
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := client.Do(req) //nolint:gosec // service-configured stravin-review BaseURL
	if err != nil {
		return false, fmt.Errorf("call stravin-review: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxReviewCheckRespBytes))

	if resp.StatusCode == http.StatusOK {
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	return false, fmt.Errorf("stravin-review catalog check returned status %d", resp.StatusCode)
}

func (s *Service) checkRepoCollisionForPath(ctx context.Context, tenantID, fullPath string) error {
	if s.repoCollisionChecker == nil {
		return nil
	}
	idx := strings.LastIndexByte(fullPath, '/')
	if idx <= 0 || idx >= len(fullPath)-1 {
		return nil
	}
	ownerPath := fullPath[:idx]
	repoName := fullPath[idx+1:]
	exists, err := s.repoCollisionChecker.RepoExists(ctx, tenantID, ownerPath, repoName)
	if err != nil {
		return fmt.Errorf("check repository collision for %q: %w", fullPath, err)
	}
	if exists {
		return fmt.Errorf("%w: organization path %q collides with an existing repository", ErrConflict, fullPath)
	}
	return nil
}
