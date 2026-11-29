package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	// DefaultCSP enforces zero unsafe-inline scripts, no framing, no plugins, and self base-uri.
	DefaultCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'"
	// SandboxBlobCSP isolates untrusted repository blobs in a fully sandboxed origin.
	SandboxBlobCSP = "default-src 'none'; sandbox"
	// DefaultHSTSHeader is emitted only when TLS / SecureCookies mode is enabled.
	DefaultHSTSHeader = "max-age=63072000; includeSubDomains"
)

// SecurityHeadersMiddleware attaches strict browser security headers to every response.
func SecurityHeadersMiddleware(secure bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", DefaultCSP)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			if secure {
				h.Set("Strict-Transport-Security", DefaultHSTSHeader)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CSRFMiddleware enforces Origin/Referer allowlisting and constant-time double-submit
// CSRF token verification on all state-changing HTTP methods (POST, PUT, PATCH, DELETE).
func CSRFMiddleware(allowedOrigins []string, _ bool) func(http.Handler) http.Handler {
	allowed := normalizeOrigins(allowedOrigins)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !isStateChangingMethod(r.Method) || r.URL.Path == TelemetryTracesPath || isGitSmartHTTPPostPath(r.Method, requestRawPath(r)) {
				next.ServeHTTP(w, r)
				return
			}

			origin := extractRequestOrigin(r)
			if origin == "" || !allowed[origin] {
				writeJSONError(w, http.StatusForbidden, "csrf: origin not allowed")
				return
			}

			csrfCookie, err := r.Cookie(CSRFCookieName)
			headerToken := strings.TrimSpace(r.Header.Get(CSRFHeaderName))
			if err != nil || csrfCookie.Value == "" || headerToken == "" {
				writeJSONError(w, http.StatusForbidden, "csrf: missing token")
				return
			}
			if subtle.ConstantTimeCompare([]byte(csrfCookie.Value), []byte(headerToken)) != 1 {
				writeJSONError(w, http.StatusForbidden, "csrf: token mismatch")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// TraceMiddleware extracts incoming W3C traceparent context, records an OTel span,
// and increments the stravin.web.http.requests counter.
func TraceMiddleware(counter metric.Int64Counter) func(http.Handler) http.Handler {
	tracer := otel.Tracer(tracerName)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
			ctx, span := tracer.Start(ctx, r.Method+" "+r.URL.Path, trace.WithAttributes(
				attribute.String("http.method", r.Method),
				attribute.String("http.route", r.URL.Path),
			))
			defer span.End()

			if counter != nil {
				counter.Add(ctx, 1, metric.WithAttributes(attribute.String("http.method", r.Method)))
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func normalizeOrigins(origins []string) map[string]bool {
	out := make(map[string]bool, len(origins))
	for _, raw := range origins {
		if norm := parseOrigin(raw); norm != "" {
			out[norm] = true
		}
	}
	return out
}

func extractRequestOrigin(r *http.Request) string {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return parseOrigin(origin)
	}
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		return parseOrigin(referer)
	}
	return ""
}

func parseOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func generateCSRFToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func setCSRFCookie(w http.ResponseWriter, token string, secure bool) {
	http.SetCookie(w, &http.Cookie{ //#nosec G124 -- Secure flag is explicitly configured per deployment (true in prod, configurable for local HTTP dev)
		Name:     CSRFCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: false, // Intentionally readable by React 19 SPA for double-submit X-CSRF-Token header.
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func ensureCSRFCookie(w http.ResponseWriter, r *http.Request, secure bool) string {
	if c, err := r.Cookie(CSRFCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return c.Value
	}
	token, err := generateCSRFToken()
	if err != nil {
		return ""
	}
	setCSRFCookie(w, token, secure)
	return token
}
