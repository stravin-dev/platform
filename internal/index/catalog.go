package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

// CatalogRepo maps between Platform catalog identity (tenant_id, full_name) and Stravin Core keys.
type CatalogRepo struct {
	TenantID      string
	FullName      string
	CoreTenantID  string
	CoreRepoID    string
	DefaultBranch string
}

// CatalogResolver resolves Core keys to Platform catalog repos and enumerates catalog repos for backfill.
type CatalogResolver interface {
	ResolveByCoreKeys(ctx context.Context, coreTenantID, coreRepoID string) (CatalogRepo, error)
	ListRepositories(ctx context.Context, tenantID string) ([]CatalogRepo, error)
}

// HTTPReviewCatalogResolver queries stravin-review's catalog HTTP API.
type HTTPReviewCatalogResolver struct {
	BaseURL       string
	InternalToken string
	Client        *http.Client
}

// NewHTTPReviewCatalogResolver constructs a catalog resolver targeting baseURL.
func NewHTTPReviewCatalogResolver(baseURL, internalToken string, client *http.Client) *HTTPReviewCatalogResolver {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &HTTPReviewCatalogResolver{
		BaseURL:       strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		InternalToken: strings.TrimSpace(internalToken),
		Client:        client,
	}
}

type catalogRepoDTO struct {
	TenantID      string `json:"tenant_id"`
	OwnerSlug     string `json:"owner_slug"`
	Name          string `json:"name"`
	FullName      string `json:"full_name"`
	CoreTenantID  string `json:"core_tenant_id"`
	CoreRepoID    string `json:"core_repo_id"`
	DefaultBranch string `json:"default_branch"`
}

func (d catalogRepoDTO) toCatalogRepo(fallbackTenant, fallbackCoreTenant, fallbackCoreRepo string) CatalogRepo {
	tid := strings.TrimSpace(d.TenantID)
	if tid == "" {
		tid = fallbackTenant
	}
	fullName := strings.TrimSpace(d.FullName)
	if fullName == "" && d.OwnerSlug != "" && d.Name != "" {
		fullName = d.OwnerSlug + "/" + d.Name
	}
	ct := strings.TrimSpace(d.CoreTenantID)
	if ct == "" {
		if d.OwnerSlug != "" {
			ct = d.OwnerSlug
		} else {
			ct = fallbackCoreTenant
		}
	}
	cr := strings.TrimSpace(d.CoreRepoID)
	if cr == "" {
		if d.Name != "" {
			cr = d.Name
		} else {
			cr = fallbackCoreRepo
		}
	}
	defBranch := strings.TrimSpace(d.DefaultBranch)
	if defBranch == "" {
		defBranch = "main"
	}
	return CatalogRepo{
		TenantID:      tid,
		FullName:      fullName,
		CoreTenantID:  ct,
		CoreRepoID:    cr,
		DefaultBranch: defBranch,
	}
}

// ResolveByCoreKeys looks up a catalog repository by immutable Core (core_tenant_id, core_repo_id).
func (r *HTTPReviewCatalogResolver) ResolveByCoreKeys(ctx context.Context, coreTenantID, coreRepoID string) (CatalogRepo, error) {
	if r == nil || r.BaseURL == "" {
		return CatalogRepo{}, ErrNotFound
	}
	tenantsToTry := []string{coreTenantID}
	if coreTenantID != "default" {
		tenantsToTry = append(tenantsToTry, "default")
	}
	q := url.Values{}
	q.Set("core_tenant_id", coreTenantID)
	q.Set("core_repo_id", coreRepoID)
	endpoint := r.BaseURL + "/v1/catalog/repos/by-core?" + q.Encode()

	for _, tid := range tenantsToTry {
		if strings.TrimSpace(tid) == "" {
			continue
		}
		dto, err := r.fetchRepo(ctx, tid, endpoint)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return CatalogRepo{}, err
		}
		return dto.toCatalogRepo(tid, coreTenantID, coreRepoID), nil
	}
	return CatalogRepo{}, ErrNotFound
}

// ListRepositories enumerates all catalog repositories for tenantID via stravin-review's internal list endpoint.
func (r *HTTPReviewCatalogResolver) ListRepositories(ctx context.Context, tenantID string) ([]CatalogRepo, error) {
	if r == nil || r.BaseURL == "" {
		return nil, nil
	}
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		tid = "default"
	}

	const pageSize = 500
	var out []CatalogRepo
	for offset := 0; ; offset += pageSize {
		q := url.Values{}
		q.Set("limit", strconv.Itoa(pageSize))
		q.Set("offset", strconv.Itoa(offset))
		endpoint := r.BaseURL + "/v1/catalog/repos?" + q.Encode()

		page, err := r.fetchRepoPage(ctx, tid, endpoint)
		if err != nil {
			return nil, err
		}
		for _, dto := range page {
			repo := dto.toCatalogRepo(tid, "", "")
			if repo.FullName == "" || repo.CoreTenantID == "" || repo.CoreRepoID == "" {
				continue
			}
			out = append(out, repo)
		}
		if len(page) < pageSize {
			break
		}
	}
	return out, nil
}

func (r *HTTPReviewCatalogResolver) fetchRepo(ctx context.Context, tenantID, endpoint string) (catalogRepoDTO, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //#nosec G704 -- trusted internal stravin-review base URL
	if err != nil {
		return catalogRepoDTO{}, err
	}
	r.applyHeaders(req, tenantID)
	resp, err := r.Client.Do(req) //#nosec G704 -- trusted internal stravin-review base URL
	if err != nil {
		return catalogRepoDTO{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return catalogRepoDTO{}, ErrNotFound
	}
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return catalogRepoDTO{}, fmt.Errorf("review catalog lookup returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var dto catalogRepoDTO
	if err := json.NewDecoder(resp.Body).Decode(&dto); err != nil {
		return catalogRepoDTO{}, fmt.Errorf("decode review catalog repo: %w", err)
	}
	return dto, nil
}

func (r *HTTPReviewCatalogResolver) fetchRepoPage(ctx context.Context, tenantID, endpoint string) ([]catalogRepoDTO, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //#nosec G704 -- trusted internal stravin-review base URL
	if err != nil {
		return nil, err
	}
	r.applyHeaders(req, tenantID)
	resp, err := r.Client.Do(req) //#nosec G704 -- trusted internal stravin-review base URL
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("review catalog list returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var body struct {
		Repositories []catalogRepoDTO `json:"repositories"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode review catalog list: %w", err)
	}
	return body.Repositories, nil
}

func (r *HTTPReviewCatalogResolver) applyHeaders(req *http.Request, tenantID string) {
	req.Header.Set(tenant.HeaderName, tenantID)
	if r.InternalToken != "" {
		req.Header.Set("X-Stravin-Internal-Token", r.InternalToken)
	}
}
