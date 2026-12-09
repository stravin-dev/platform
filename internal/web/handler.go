package web

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/pkg/telemetry"
)

// DefaultAllowedOrigins permits local Docker Compose and Vite dev origins by default.
var DefaultAllowedOrigins = []string{
	"http://localhost:8080",
	"http://127.0.0.1:8080",
	"http://localhost:5173",
	"http://127.0.0.1:5173",
}

// Handler is the root HTTP handler for the stravin-web Go BFF.
type Handler struct {
	cfg                Config
	authClient         AuthClient
	blobFetcher        BlobFetcher
	reviewMeta         ReviewMetaFetcher
	authProxy          *httputil.ReverseProxy
	profileAuthProxy   *httputil.ReverseProxy
	reviewProxy        *httputil.ReverseProxy
	runProxy           *httputil.ReverseProxy
	gateProxy          *httputil.ReverseProxy
	webhooksProxy      *httputil.ReverseProxy
	notifyProxy        *httputil.ReverseProxy
	indexProxy         *httputil.ReverseProxy
	coreEdgeProxy      *httputil.ReverseProxy
	authUpstream       *url.URL
	reviewUpstream     *url.URL
	runUpstream        *url.URL
	gateUpstream       *url.URL
	webhooksUpstream   *url.URL
	notifyUpstream     *url.URL
	indexUpstream      *url.URL
	coreEdgeUpstream   *url.URL
	otlpTracesUpstream *url.URL
	allowedOrigins     map[string]bool
	upstreamClient     *http.Client
	telemetryClient    *http.Client
	sseClient          *http.Client
	staticFS           fs.FS
	fileServer         http.Handler
}

// NewHandler constructs the fully wired stravin-web BFF http.Handler.
func NewHandler(cfg Config) (http.Handler, error) {
	if cfg.MaxProxyBodyBytes <= 0 {
		cfg.MaxProxyBodyBytes = DefaultMaxProxyBodyBytes
	}
	if cfg.MaxTelemetryBodyBytes <= 0 {
		cfg.MaxTelemetryBodyBytes = DefaultMaxTelemetryBodyBytes
	}
	if cfg.MaxBlobBytes == 0 {
		cfg.MaxBlobBytes = DefaultMaxBlobBytes
	}
	if strings.TrimSpace(cfg.DefaultTenantID) == "" {
		cfg.DefaultTenantID = DefaultTenantID
	}
	if len(cfg.AllowedOrigins) == 0 {
		cfg.AllowedOrigins = append([]string(nil), DefaultAllowedOrigins...)
	}

	h := &Handler{
		cfg:            cfg,
		authClient:     cfg.AuthClient,
		blobFetcher:    cfg.BlobFetcher,
		reviewMeta:     cfg.ReviewMetaFetcher,
		allowedOrigins: normalizeOrigins(cfg.AllowedOrigins),
		staticFS:       cfg.StaticFS,
	}
	if h.staticFS != nil {
		h.fileServer = http.FileServerFS(h.staticFS)
	}

	if strings.TrimSpace(cfg.AuthUpstreamURL) != "" {
		authURL, err := parseUpstreamURL(cfg.AuthUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("auth upstream: %w", err)
		}
		h.authUpstream = authURL
		h.authProxy = h.newUpstreamProxy(authURL, func(inPath string) string {
			return strings.TrimPrefix(inPath, "/api")
		})
		h.profileAuthProxy = h.newProfileAuthProxy(authURL)
		if h.authClient == nil {
			client, err := NewHTTPAuthClient(cfg.AuthUpstreamURL, cfg.HTTPClient)
			if err != nil {
				return nil, err
			}
			h.authClient = client
		}
	}

	if strings.TrimSpace(cfg.ReviewUpstreamURL) != "" {
		reviewURL, err := parseUpstreamURL(cfg.ReviewUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("review upstream: %w", err)
		}
		h.reviewUpstream = reviewURL
		h.reviewProxy = h.newUpstreamProxy(reviewURL, func(inPath string) string {
			return rewritePrefixedV1Path(inPath, "/api/v1/review")
		})
		if h.reviewMeta == nil {
			meta, err := NewHTTPReviewMetaFetcher(cfg.ReviewUpstreamURL, cfg.HTTPClient)
			if err != nil {
				return nil, err
			}
			h.reviewMeta = meta
		}
	}

	if cfg.HTTPClient != nil {
		h.upstreamClient = cfg.HTTPClient
		h.telemetryClient = cfg.HTTPClient
	} else {
		h.upstreamClient = telemetry.NewHTTPClient(defaultUpstreamTimeout)
		h.telemetryClient = &http.Client{Timeout: defaultTelemetryUpstreamTimeout}
	}

	var sseTransport http.RoundTripper
	if cfg.HTTPClient != nil {
		sseTransport = cfg.HTTPClient.Transport
	}
	h.sseClient = &http.Client{
		Transport: telemetry.NewTracingTransport(sseTransport),
		Timeout:   0, // SSE streams stay open until EOF or client disconnect.
	}

	if strings.TrimSpace(cfg.RunUpstreamURL) != "" {
		runURL, err := parseUpstreamURL(cfg.RunUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("run upstream: %w", err)
		}
		h.runUpstream = runURL
		h.runProxy = h.newUpstreamProxy(runURL, func(inPath string) string {
			return rewritePrefixedV1Path(inPath, "/api/v1/run")
		})
	}

	if strings.TrimSpace(cfg.GateUpstreamURL) != "" {
		gateURL, err := parseUpstreamURL(cfg.GateUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("gate upstream: %w", err)
		}
		h.gateUpstream = gateURL
		h.gateProxy = h.newUpstreamProxy(gateURL, func(inPath string) string {
			return rewritePrefixedV1Path(inPath, "/api/v1/gate")
		})
	}

	if strings.TrimSpace(cfg.WebhooksUpstreamURL) != "" {
		webhooksURL, err := parseUpstreamURL(cfg.WebhooksUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("webhooks upstream: %w", err)
		}
		h.webhooksUpstream = webhooksURL
		h.webhooksProxy = h.newUpstreamProxy(webhooksURL, func(inPath string) string {
			return strings.TrimPrefix(inPath, "/api")
		})
	}

	if strings.TrimSpace(cfg.NotifyUpstreamURL) != "" {
		notifyURL, err := parseUpstreamURL(cfg.NotifyUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("notify upstream: %w", err)
		}
		h.notifyUpstream = notifyURL
		h.notifyProxy = h.newUpstreamProxy(notifyURL, func(inPath string) string {
			return strings.TrimPrefix(inPath, "/api")
		})
	}

	if strings.TrimSpace(cfg.IndexUpstreamURL) != "" {
		indexURL, err := parseUpstreamURL(cfg.IndexUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("index upstream: %w", err)
		}
		h.indexUpstream = indexURL
		h.indexProxy = h.newUpstreamProxy(indexURL, func(inPath string) string {
			return strings.TrimPrefix(inPath, "/api")
		})
	}

	if strings.TrimSpace(cfg.CoreEdgeUpstreamURL) != "" {
		edgeURL, err := parseUpstreamURL(cfg.CoreEdgeUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("core edge upstream: %w", err)
		}
		h.coreEdgeUpstream = edgeURL
		h.coreEdgeProxy = h.newCoreEdgeProxy(edgeURL, sseTransport)
	}

	if strings.TrimSpace(cfg.OTLPTracesUpstreamURL) != "" {
		otlpURL, err := parseUpstreamURL(cfg.OTLPTracesUpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("otlp traces upstream: %w", err)
		}
		h.otlpTracesUpstream = otlpURL
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", writeTextOK("ok"))
	mux.HandleFunc("GET /readyz", writeTextOK("ready"))

	// Bounded browser OTLP/HTTP trace ingest proxy
	mux.HandleFunc("POST "+TelemetryTracesPath, h.handleTelemetryTraces)

	// Session bootstrap & BFF-terminated auth flows
	mux.HandleFunc("GET /api/v1/me", h.handleMe)
	mux.HandleFunc("GET /api/v1/dashboard", h.handleDashboard)
	mux.HandleFunc("GET /api/v1/search", h.handleUnifiedSearch)
	mux.HandleFunc("POST /api/v1/auth/login/password", h.handlePasswordLogin)
	mux.HandleFunc("POST /api/v1/auth/passkeys/login/finish", h.handlePasskeyLoginFinish)
	mux.HandleFunc("POST /api/v1/auth/logout", h.handleLogout)
	mux.HandleFunc("POST /api/v1/auth/sessions/revoke", h.handleLogout)

	// Sandboxed authenticated blob proxy
	mux.HandleFunc("GET /api/v1/repos/{tenant}/{repo}/blobs/{oid}", h.handleGetBlob)

	// Public Avatar serving proxies (no auth required; strict sandbox CSP + ETag/304 preserved)
	mux.HandleFunc("GET /api/v1/avatars/users/{username}", h.handlePublicAvatarProxy("users", "username"))
	mux.HandleFunc("GET /api/v1/avatars/orgs/{org}", h.handlePublicAvatarProxy("orgs", "org"))

	// User & Organization Profile BFF proxies (stravin-auth + RBAC-filtered stravin-review repos)
	mux.HandleFunc("GET /api/v1/users/{username}", h.handleOptionalAuthProfileProxy)
	mux.HandleFunc("PATCH /api/v1/users/{username}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("PUT /api/v1/users/{username}/avatar", h.handleAvatarUploadProxy)
	mux.HandleFunc("DELETE /api/v1/users/{username}/avatar", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/users/{username}/orgs", h.handleOptionalAuthProfileProxy)
	mux.HandleFunc("POST /api/v1/users/{username}/follow", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("DELETE /api/v1/users/{username}/follow", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/users/{username}/contributions", h.handleOptionalAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/users/{username}/repos", h.handleListOwnerRepos("user", "username"))

	mux.HandleFunc("POST /api/v1/orgs", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/orgs/resolve", h.handleOptionalAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/resolve", h.handleResolvePath)
	mux.HandleFunc("GET /api/v1/orgs/{org}", h.handleOptionalAuthProfileProxy)
	mux.HandleFunc("PUT /api/v1/orgs/{org}/avatar", h.handleAvatarUploadProxy)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}/avatar", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/orgs/{org}/children", h.handleListOrgChildren)
	mux.HandleFunc("PATCH /api/v1/orgs/{org}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("PATCH /api/v1/orgs/{org}/move", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}", h.handleDeleteOrg)
	mux.HandleFunc("GET /api/v1/orgs/{org}/members", h.handleOptionalAuthProfileProxy)
	mux.HandleFunc("PATCH /api/v1/orgs/{org}/members/{username}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}/members/{username}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/orgs/{org}/teams", h.handleOptionalAuthProfileProxy)
	mux.HandleFunc("POST /api/v1/orgs/{org}/teams", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("PATCH /api/v1/orgs/{org}/teams/{team}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}/teams/{team}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/orgs/{org}/teams/{team}/members", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("PUT /api/v1/orgs/{org}/teams/{team}/members/{username}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}/teams/{team}/members/{username}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/orgs/{org}/teams/{team}/bindings", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("POST /api/v1/orgs/{org}/teams/{team}/bindings", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}/teams/{team}/bindings/{id}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/orgs/{org}/repos", h.handleListOwnerRepos("org", "org"))
	mux.HandleFunc("GET /api/v1/orgs/{org}/pulls", h.handleListOrgPulls)
	mux.HandleFunc("POST /api/v1/orgs/{org}/repos", h.handleCreateOrgRepo)
	mux.HandleFunc("PATCH /api/v1/orgs/{org}/repos/{repo}", h.handleUpdateOrgRepo)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}/repos/{repo}", h.handleDeleteOrgRepo)
	mux.HandleFunc("POST /api/v1/orgs/{org}/invitations", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/orgs/{org}/invitations", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("DELETE /api/v1/orgs/{org}/invitations/{id}", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("POST /api/v1/invitations/{token}/accept", h.handleRequiredAuthProfileProxy)
	mux.HandleFunc("GET /api/v1/rbac/provenance", h.handleRequiredAuthProfileProxy)

	// Repository Overview & GitData Code Browser BFF endpoints (RBAC-enforced)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/overview", h.handleRepoOverview)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/refs", h.handleRepoRefs)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/resolve-ref", h.handleRepoResolveRef)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/tree", h.handleRepoTree)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/tree/{ref}/{path...}", h.handleRepoTree)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/archive", h.handleRepoArchive)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/blob", h.handleRepoBlob)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/blob/{ref}/{path...}", h.handleRepoBlob)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/blame", h.handleRepoBlame)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/blame/{ref}/{path...}", h.handleRepoBlame)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/readme", h.handleRepoReadme)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/readme/{ref}", h.handleRepoReadme)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/commits", h.handleRepoCommits)
	mux.HandleFunc("GET /api/v1/repos/{org}/{repo}/commits/{ref}", h.handleRepoCommits)
	mux.HandleFunc("POST /api/v1/repos/{repo_id}/rulesets/migrate-legacy", h.handleMigrateLegacyRulesets)

	// Repository Deploy Keys & Direct Collaborator/Team RBAC Bindings (stravin-auth, repo admin+ RBAC)
	mux.HandleFunc("GET /api/v1/repos/{repo_id}/deploy-keys", h.handleRepoAdminAuthProxy)
	mux.HandleFunc("POST /api/v1/repos/{repo_id}/deploy-keys", h.handleRepoAdminAuthProxy)
	mux.HandleFunc("DELETE /api/v1/repos/{repo_id}/deploy-keys/{id}", h.handleRepoAdminAuthProxy)
	mux.HandleFunc("GET /api/v1/repos/{repo_id}/collaborators", h.handleRepoAdminAuthProxy)
	mux.HandleFunc("PUT /api/v1/repos/{repo_id}/collaborators", h.handleRepoAdminAuthProxy)
	mux.HandleFunc("DELETE /api/v1/repos/{repo_id}/collaborators/{kind}/{handle}", h.handleRepoAdminAuthProxy)

	// Authenticated SSE streaming proxies (registered before prefix proxies)
	mux.HandleFunc("GET /api/v1/run/jobs/{job_id}/logs/stream", h.handleRunLogStream)
	mux.HandleFunc("GET /api/v1/notify/stream", h.handleNotifyStream)

	// Public-or-authenticated repo pulls read (anonymous allowed strictly for public repos)
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/pulls", h.handlePublicOrAuthRepoPulls)
	mux.HandleFunc("GET /api/v1/review/v1/repos/{repo_id}/pulls", h.handlePublicOrAuthRepoPulls)

	// Explicit allowlisted stravin-auth browser routes (blocks internal control-plane endpoints)
	mux.HandleFunc("POST /api/v1/auth/principals", h.handlePublicAuthProxy)
	mux.HandleFunc("GET /api/v1/auth/public/directory", h.handlePublicAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/passkeys/login/begin", h.handlePublicAuthProxy)
	mux.HandleFunc("GET /api/v1/auth/sso/providers", h.handlePublicAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/sso/{provider_id}/begin", h.handlePublicAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/sso/{provider_id}/callback", h.handlePublicAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/passkeys/register/begin", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/passkeys/register/finish", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("GET /api/v1/auth/ssh-keys", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/ssh-keys", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("DELETE /api/v1/auth/ssh-keys/{id}", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("GET /api/v1/auth/gpg-keys", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/gpg-keys", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("DELETE /api/v1/auth/gpg-keys/{id}", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("GET /api/v1/auth/pats", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/pats", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("DELETE /api/v1/auth/pats/{id}", h.handleAuthenticatedAuthProxy)
	mux.HandleFunc("PUT /api/v1/auth/sso/providers", h.handleAdminAuthProxy)
	mux.HandleFunc("DELETE /api/v1/auth/sso/providers/{provider_id}", h.handleAdminAuthProxy)
	mux.HandleFunc("GET /api/v1/auth/scim/tokens", h.handleAdminAuthProxy)
	mux.HandleFunc("POST /api/v1/auth/scim/tokens", h.handleAdminAuthProxy)
	mux.HandleFunc("DELETE /api/v1/auth/scim/tokens/{id}", h.handleAdminAuthProxy)
	mux.HandleFunc("/api/v1/auth/", h.handleBlockedProxyRoute)

	// Explicit allowlisted stravin-review browser routes with repository RBAC
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/assignable", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/labels", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/pulls/{pr_id}", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("PATCH /api/v1/review/repos/{repo_id}/pulls/{pr_id}", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls/{pr_id}/close", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls/{pr_id}/reopen", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls/{pr_id}/merge", h.handleReviewRepoProxy(auth.RoleMaintainer))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/pulls/{pr_id}/stack", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/pulls/{pr_id}/diff", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/pulls/{pr_id}/commits", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls/{pr_id}/reviews", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/pulls/{pr_id}/reviews", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls/{pr_id}/comments", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/pulls/{pr_id}/comments", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("PATCH /api/v1/review/repos/{repo_id}/pulls/{pr_id}/comments/{comment_id}", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("DELETE /api/v1/review/repos/{repo_id}/pulls/{pr_id}/comments/{comment_id}", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls/{pr_id}/threads/{thread_id}/resolve", h.handleReviewPRAuthorOrWriteProxy)
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/pulls/{pr_id}/threads/{thread_id}/unresolve", h.handleReviewPRAuthorOrWriteProxy)
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/tree", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("DELETE /api/v1/review/repos/{repo_id}/branches/{branch...}", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("DELETE /api/v1/review/repos/{repo_id}/tags/{tag...}", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("POST /api/v1/review/repos/{repo_id}/commits/{commit_oid}/verify-signature", h.handleReviewRepoProxy(auth.RoleWrite))
	mux.HandleFunc("GET /api/v1/review/repos/{repo_id}/commits/{commit_oid}/signature", h.handleReviewRepoProxy(auth.RoleRead))
	mux.HandleFunc("/api/v1/review/", h.handleBlockedProxyRoute)

	// Explicit allowlisted stravin-run browser routes with repository RBAC
	mux.HandleFunc("GET /api/v1/run/runs", h.handleRunListProxy)
	mux.HandleFunc("POST /api/v1/run/runs", h.handleRunCreateProxy)
	mux.HandleFunc("GET /api/v1/run/runs/{run_id}", h.handleRunByIDProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/run/runs/{run_id}/cancel", h.handleRunByIDProxy(auth.RoleWrite))
	mux.HandleFunc("POST /api/v1/run/runs/{run_id}/rerun", h.handleRunByIDProxy(auth.RoleWrite))
	mux.HandleFunc("GET /api/v1/run/runs/{run_id}/artifacts", h.handleRunByIDProxy(auth.RoleRead))
	mux.HandleFunc("GET /api/v1/run/orgs/{org_id}/secrets", h.handleRunOrgProxy(auth.RoleAdmin))
	mux.HandleFunc("PUT /api/v1/run/orgs/{org_id}/secrets/{name}", h.handleRunOrgProxy(auth.RoleAdmin))
	mux.HandleFunc("DELETE /api/v1/run/orgs/{org_id}/secrets/{name}", h.handleRunOrgProxy(auth.RoleAdmin))
	mux.HandleFunc("GET /api/v1/run/repos/{repo_id}/secrets", h.handleRunRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("PUT /api/v1/run/repos/{repo_id}/secrets/{name}", h.handleRunRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("DELETE /api/v1/run/repos/{repo_id}/secrets/{name}", h.handleRunRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("/api/v1/run/blobs", h.handleNotFoundProxyRoute)
	mux.HandleFunc("/api/v1/run/blobs/", h.handleNotFoundProxyRoute)
	mux.HandleFunc("/api/v1/run/", h.handleBlockedProxyRoute)

	// Explicit allowlisted stravin-gate browser routes with repository RBAC
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/queues/{target_branch}", h.handleGateRepoProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/gate/repos/{repo_id}/queues/{target_branch}/resume", h.handleGateRepoProxy(auth.RoleWrite))
	mux.HandleFunc("POST /api/v1/gate/queues/entries", h.handleGateEnqueueProxy)
	mux.HandleFunc("DELETE /api/v1/gate/queues/entries/{queue_entry_id}", h.handleGateEvictProxy)
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/policies", h.handleGateRepoProxy(auth.RoleRead))
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/policies/{branch_pattern}", h.handleGateRepoProxy(auth.RoleRead))
	mux.HandleFunc("PUT /api/v1/gate/repos/{repo_id}/policies", h.handleGateRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("POST /api/v1/gate/policies/evaluate", h.handleGateEvaluateProxy)
	mux.HandleFunc("POST /api/v1/gate/merges", h.handleGateMergeProxy)
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/rule-insights", h.handleGateRuleInsightsProxy("repo"))
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/rule-insights/export", h.handleGateRuleInsightsProxy("repo"))
	mux.HandleFunc("GET /api/v1/gate/orgs/{org_id}/rule-insights", h.handleGateRuleInsightsProxy("org"))
	mux.HandleFunc("GET /api/v1/gate/orgs/{org_id}/rule-insights/export", h.handleGateRuleInsightsProxy("org"))

	// Org-scoped and repo-scoped rulesets CRUD, effective rules, cutover, and shadow-impact (ADR-0007 §7.1)
	mux.HandleFunc("GET /api/v1/gate/orgs/{org_id}/rulesets", h.handleGateOrgProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/gate/orgs/{org_id}/rulesets", h.handleGateOrgProxy(auth.RoleAdmin))
	mux.HandleFunc("GET /api/v1/gate/orgs/{org_id}/rulesets/{ruleset_id}", h.handleGateOrgProxy(auth.RoleRead))
	mux.HandleFunc("PATCH /api/v1/gate/orgs/{org_id}/rulesets/{ruleset_id}", h.handleGateOrgProxy(auth.RoleAdmin))
	mux.HandleFunc("DELETE /api/v1/gate/orgs/{org_id}/rulesets/{ruleset_id}", h.handleGateOrgProxy(auth.RoleAdmin))
	mux.HandleFunc("GET /api/v1/gate/orgs/{org_id}/rulesets/{ruleset_id}/shadow-impact", h.handleGateOrgProxy(auth.RoleRead))

	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/rulesets", h.handleGateRepoProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/gate/repos/{repo_id}/rulesets", h.handleGateRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/rulesets/effective", h.handleGateRepoProxy(auth.RoleRead))
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/rulesets/cutover", h.handleGateRepoProxy(auth.RoleRead))
	mux.HandleFunc("POST /api/v1/gate/repos/{repo_id}/rulesets/cutover", h.handleGateRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("POST /api/v1/gate/repos/{repo_id}/rulesets/cutover/rollback", h.handleGateRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("POST /api/v1/gate/repos/{repo_id}/rulesets/migrate-legacy", h.handleMigrateLegacyRulesets)
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/rulesets/{ruleset_id}", h.handleGateRepoProxy(auth.RoleRead))
	mux.HandleFunc("PATCH /api/v1/gate/repos/{repo_id}/rulesets/{ruleset_id}", h.handleGateRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("DELETE /api/v1/gate/repos/{repo_id}/rulesets/{ruleset_id}", h.handleGateRepoProxy(auth.RoleAdmin))
	mux.HandleFunc("GET /api/v1/gate/repos/{repo_id}/rulesets/{ruleset_id}/shadow-impact", h.handleGateRepoProxy(auth.RoleRead))

	mux.HandleFunc("/api/v1/gate/", h.handleBlockedProxyRoute)

	// Explicit allowlisted stravin-webhooks browser routes with repository admin RBAC
	mux.HandleFunc("GET /api/v1/webhooks/endpoints", h.handleWebhooksListProxy)
	mux.HandleFunc("POST /api/v1/webhooks/endpoints", h.handleWebhooksCreateProxy)
	mux.HandleFunc("GET /api/v1/webhooks/endpoints/{id}", h.handleWebhooksEndpointByIDProxy)
	mux.HandleFunc("PATCH /api/v1/webhooks/endpoints/{id}", h.handleWebhooksEndpointByIDProxy)
	mux.HandleFunc("DELETE /api/v1/webhooks/endpoints/{id}", h.handleWebhooksEndpointByIDProxy)
	mux.HandleFunc("POST /api/v1/webhooks/endpoints/{id}/ping", h.handleWebhooksEndpointByIDProxy)
	mux.HandleFunc("GET /api/v1/webhooks/endpoints/{id}/deliveries", h.handleWebhooksEndpointByIDProxy)
	mux.HandleFunc("GET /api/v1/webhooks/dlq", h.handleWebhooksDLQProxy)
	mux.HandleFunc("POST /api/v1/webhooks/dlq/{id}/replay", h.handleWebhooksDLQReplayProxy)
	mux.HandleFunc("POST /api/v1/webhooks/deliveries/{id}/replay", h.handleWebhooksDLQReplayProxy)
	mux.HandleFunc("/api/v1/webhooks/", h.handleBlockedProxyRoute)

	// Notifications proxy
	mux.HandleFunc("/api/v1/notify/", h.handleNotifyProxy)

	// Explicit allowlisted stravin-index browser routes with repository RBAC & search scoping
	mux.HandleFunc("GET /api/v1/index/search", h.handleIndexSearchProxy)
	mux.HandleFunc("GET /api/v1/index/hover", h.handleIndexSymbolProxy)
	mux.HandleFunc("GET /api/v1/index/definition", h.handleIndexSymbolProxy)
	mux.HandleFunc("GET /api/v1/index/repos/{repo}/status", h.handleIndexStatusProxy)
	mux.HandleFunc("/api/v1/index/", h.handleBlockedProxyRoute)

	// Static React 19 SPA + thin Go OpenGraph / SEO meta injection
	mux.HandleFunc("/", h.handleSPA)

	meter := otel.Meter("stravin-web")
	counter, _ := meter.Int64Counter(
		"stravin.web.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-web"),
	)

	var root http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isGitSmartHTTPPath(requestRawPath(r)) || isGitSmartHTTPPath(r.URL.Path) {
			h.handleGitSmartHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
	root = CSRFMiddleware(cfg.AllowedOrigins, cfg.SecureCookies)(root)
	root = SecurityHeadersMiddleware(cfg.SecureCookies)(root)
	root = TraceMiddleware(counter)(root)
	return root, nil
}

func parseUpstreamURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid upstream URL %q", ErrInvalidArgument, raw)
	}
	return u, nil
}

func writeTextOK(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}
}
