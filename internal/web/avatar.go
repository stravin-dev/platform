package web

import (
	"io"
	"net/http"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/pkg/tenant"
)

const maxAvatarProxyUploadBytes int64 = auth.MaxAvatarUploadBytes + (64 << 10)

// handlePublicAvatarProxy proxies public avatar GET requests to stravin-auth without requiring
// authentication, preserving ETag, If-None-Match -> 304, Cache-Control, Content-Type, nosniff,
// and replacing the default page CSP with the strict scriptless sandbox CSP.
func (h *Handler) handlePublicAvatarProxy(kind, pathParam string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.authUpstream == nil || h.upstreamClient == nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		targetRef := strings.TrimSpace(r.PathValue(pathParam))
		valid := isSafePathSegment(targetRef)
		if kind == "orgs" {
			valid = isSafeOrgPath(targetRef)
		}
		if !valid {
			writeJSONError(w, http.StatusBadRequest, "invalid avatar target")
			return
		}

		tid := h.resolveLoginTenant(r)
		upURL := *h.authUpstream
		escapedRef := url.PathEscape(targetRef)
		upURL.Path = strings.TrimRight(upURL.Path, "/") + "/v1/avatars/" + kind + "/" + targetRef
		upURL.RawPath = strings.TrimRight(h.authUpstream.Path, "/") + "/v1/avatars/" + kind + "/" + escapedRef
		upURL.RawQuery = r.URL.RawQuery

		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upURL.String(), nil)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		upReq.Header.Set(tenant.HeaderName, tid)
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
			upReq.Header.Set("If-None-Match", inm)
		}
		otel.GetTextMapPropagator().Inject(r.Context(), propagation.HeaderCarrier(upReq.Header))

		resp, err := h.upstreamClient.Do(upReq) //nolint:gosec // upstream URL constructed from validated config and safe segment
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		defer func() { _ = resp.Body.Close() }()

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", SandboxBlobCSP)
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		if etag := resp.Header.Get("ETag"); etag != "" {
			w.Header().Set("ETag", etag)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "" {
			w.Header().Set("Cache-Control", cc)
		}

		if resp.StatusCode == http.StatusNotModified {
			w.WriteHeader(http.StatusNotModified)
			return
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, auth.MaxAvatarUploadBytes+1))
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		if len(body) > auth.MaxAvatarUploadBytes {
			writeJSONError(w, http.StatusBadGateway, "upstream avatar exceeds size limit")
			return
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body) //nolint:gosec // sanitized avatar asset served with sandbox CSP and nosniff
	}
}

// handleAvatarUploadProxy enforces session authentication and a bounded 1 MiB (+ multipart framing)
// body cap before forwarding PUT /api/v1/{users|orgs}/{ref}/avatar to stravin-auth.
func (h *Handler) handleAvatarUploadProxy(w http.ResponseWriter, r *http.Request) {
	if h.profileAuthProxy == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}
	c, _ := r.Cookie(SessionCookieName)
	secret := ""
	if c != nil {
		secret = strings.TrimSpace(c.Value)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAvatarProxyUploadBytes)
	ctx := WithSession(tenant.WithTenant(r.Context(), sess.TenantID), sess)
	ctx = withSessionSecret(ctx, secret)
	h.profileAuthProxy.ServeHTTP(w, r.WithContext(ctx))
}
