// Package web implements the stravin-web Go Backend-for-Frontend (BFF):
// HttpOnly/Secure/SameSite=Lax cookie session termination backed by stravin-auth,
// strict CSRF and browser security headers, ConnectRPC/HTTP proxying with mandatory
// tenant_id and actor_id propagation, sandboxed authenticated blob streaming, and
// static React 19 SPA delivery with escaped OpenGraph/SEO metadata injection.
package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"stravin.dev/platform/internal/auth"
)

const (
	// SessionCookieName matches stravin-auth's canonical HttpOnly session cookie.
	SessionCookieName = auth.SessionCookie
	// TenantCookieName stores the HttpOnly tenant identifier bound at login time.
	TenantCookieName = "stravin_tenant"
	// CSRFCookieName stores the double-submit CSRF token readable by the SPA.
	CSRFCookieName = "stravin_csrf"
	// CSRFHeaderName is the request header carrying the double-submit CSRF token.
	CSRFHeaderName = "X-CSRF-Token"

	// ActorHeaderName is the canonical internal header carrying the verified actor ID.
	ActorHeaderName = "X-Stravin-Actor-ID"
	// RoleHeaderName is the canonical internal header carrying the verified actor role.
	RoleHeaderName = "X-Stravin-Role"
	// PrincipalHeaderName is a legacy/internal principal header stripped from client requests.
	PrincipalHeaderName = "X-Stravin-Principal-ID"
	// UsernameHeaderName is the canonical internal header carrying the verified actor username.
	UsernameHeaderName = "X-Stravin-Username"
	// EmailHeaderName is the canonical internal header carrying the verified actor email.
	EmailHeaderName = "X-Stravin-Email"

	// DefaultMaxProxyBodyBytes bounds upstream proxied request payloads (4 MiB).
	DefaultMaxProxyBodyBytes int64 = 4 << 20
	// DefaultMaxTelemetryBodyBytes bounds browser OTLP trace ingest payloads (256 KiB).
	DefaultMaxTelemetryBodyBytes int64 = 256 << 10
	// DefaultMaxBlobBytes bounds streamed Git blob responses (10 MiB).
	DefaultMaxBlobBytes uint64 = 10 << 20
	// DefaultTenantID is the fallback tenant used when no tenant cookie or header is present on unauthenticated flows.
	DefaultTenantID = "default"
	// TelemetryTracesPath is the BFF OTLP/HTTP trace ingest endpoint for browser telemetry.
	TelemetryTracesPath = "/api/v1/telemetry/traces"

	tracerName = "stravin.dev/platform/internal/web"
)

// Domain sentinel errors for stravin-web.
var (
	ErrUnauthenticated     = errors.New("web: unauthenticated")
	ErrForbidden           = errors.New("web: forbidden")
	ErrInvalidArgument     = errors.New("web: invalid argument")
	ErrNotFound            = errors.New("web: not found")
	ErrUpstreamUnavailable = errors.New("web: upstream unavailable")
)

// VerifiedSession holds the authoritative identity returned by stravin-auth.
type VerifiedSession struct {
	SessionID string    `json:"session_id"`
	TenantID  string    `json:"tenant_id"`
	UserID    string    `json:"user_id"`
	Username  string    `json:"username"`
	Email     string    `json:"email"`
	AvatarURL string    `json:"avatar_url,omitempty"`
	Role      string    `json:"role,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// LoginResponse captures the raw upstream login response before BFF secret stripping.
type LoginResponse struct {
	Principal     auth.Principal `json:"principal"`
	Session       auth.Session   `json:"session"`
	SessionSecret string         `json:"session_secret"`
}

// PRMetadata holds lightweight pull request fields used for OpenGraph/SEO meta injection.
type PRMetadata struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Number      int64  `json:"number"`
	State       string `json:"state"`
}

// AuthClient abstracts session verification, login, revocation, PAT verification, STS exchange, and RBAC checks against stravin-auth.
type AuthClient interface {
	VerifySession(ctx context.Context, tenantID, sessionSecret string) (*VerifiedSession, error)
	VerifyPAT(ctx context.Context, tenantID, token, requiredScope string) (*VerifiedSession, error)
	ExchangeCoreToken(ctx context.Context, tenantID, bearerSecret, principalID, coreRepoID string, scopes []string) (string, error)
	LoginWithPassword(ctx context.Context, tenantID string, rawBody []byte) (*LoginResponse, int, []byte, error)
	FinishPasskeyLogin(ctx context.Context, tenantID string, rawBody []byte) (*LoginResponse, int, []byte, error)
	RevokeSession(ctx context.Context, tenantID, sessionSecret string) error
	CheckPermission(ctx context.Context, tenantID, principalID, repoID string, minimumRole auth.Role) (bool, error)
}

// AuditViewChecker optionally checks server-side audit:view authorization (ADR-0007 §4, platform-auth.md §4.10)
// so auditors with audit:view team bindings can access Rule Insights without Settings/admin write access.
type AuditViewChecker interface {
	CheckAuditView(ctx context.Context, tenantID, principalID, scopeType, scopeID string) (bool, error)
}

// BlobFetcher abstracts bounded Git blob retrieval from Stravin Core GitData.GetBlob.
type BlobFetcher interface {
	GetBlob(ctx context.Context, tenantID, repoID, blobOID string, maxBytes uint64) ([]byte, error)
}

// ReviewMetaFetcher abstracts lightweight pull request metadata lookup for OpenGraph injection.
type ReviewMetaFetcher interface {
	GetPRMetadata(ctx context.Context, tenantID, actorID, repoID, prID string) (*PRMetadata, error)
}

// Config configures the stravin-web Go BFF HTTP handler.
type Config struct {
	AuthUpstreamURL       string
	ReviewUpstreamURL     string
	RunUpstreamURL        string
	GateUpstreamURL       string
	WebhooksUpstreamURL   string
	NotifyUpstreamURL     string
	IndexUpstreamURL      string
	CoreEdgeUpstreamURL   string
	CoreEdgeToken         string
	OTLPTracesUpstreamURL string
	AllowedOrigins        []string
	SecureCookies         bool
	DefaultTenantID       string
	MaxProxyBodyBytes     int64
	MaxTelemetryBodyBytes int64
	MaxBlobBytes          uint64
	StaticFS              fs.FS
	HTTPClient            *http.Client

	AuthClient        AuthClient
	BlobFetcher       BlobFetcher
	ReviewMetaFetcher ReviewMetaFetcher
}

type sessionContextKey struct{}

// WithSession binds a verified session to ctx.
func WithSession(ctx context.Context, sess *VerifiedSession) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, sess)
}

// SessionFromContext extracts a verified session from ctx if present.
func SessionFromContext(ctx context.Context) (*VerifiedSession, bool) {
	sess, ok := ctx.Value(sessionContextKey{}).(*VerifiedSession)
	return sess, ok && sess != nil
}
