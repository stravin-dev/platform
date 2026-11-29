package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

// ResolvePathResponse is returned by GET /api/v1/resolve?path=... to disambiguate
// bare 1-to-5 segment URLs into a user profile, an organization (with redirect metadata), or a repository.
type ResolvePathResponse struct {
	Kind          string `json:"kind"`
	Username      string `json:"username,omitempty"`
	Org           string `json:"org,omitempty"`
	Repo          string `json:"repo,omitempty"`
	Redirect      bool   `json:"redirect,omitempty"`
	CanonicalPath string `json:"canonical_path,omitempty"`
}

func parseResolvableBarePath(raw string) ([]string, string, bool) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" || strings.Contains(trimmed, "\\") {
		return nil, "", false
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) < 1 || len(parts) > 5 {
		return nil, "", false
	}
	for _, seg := range parts {
		if seg == "-" || !isSafePathSegment(seg) {
			return nil, "", false
		}
	}
	return parts, strings.Join(parts, "/"), true
}

func (h *Handler) handleResolvePath(w http.ResponseWriter, r *http.Request) {
	segments, cleanPath, ok := parseResolvableBarePath(r.URL.Query().Get("path"))
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid path")
		return
	}

	sess, secret, tid, err := h.resolveOptionalCaller(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}

	if h.authUpstream == nil && h.reviewUpstream == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}

	if h.authUpstream != nil {
		orgRes, found, upErr := h.resolveOrgFromAuth(r.Context(), tid, sess, secret, cleanPath)
		if upErr != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		if found {
			canonical := strings.TrimSpace(orgRes.CanonicalPath)
			if canonical == "" {
				canonical = strings.TrimSpace(orgRes.Organization.FullPath)
			}
			if canonical == "" {
				canonical = cleanPath
			}
			if len(segments) == 1 && orgRes.Organization.IsPersonal {
				writeJSON(w, http.StatusOK, ResolvePathResponse{
					Kind:          "user",
					Username:      canonical,
					CanonicalPath: canonical,
				})
				return
			}
			writeJSON(w, http.StatusOK, ResolvePathResponse{
				Kind:          "org",
				Org:           canonical,
				Redirect:      orgRes.Redirect,
				CanonicalPath: canonical,
			})
			return
		}
		if len(segments) == 1 {
			userView, userFound, userErr := h.resolveUserFromAuth(r.Context(), tid, sess, secret, cleanPath)
			if userErr != nil {
				writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
				return
			}
			if userFound {
				canonicalUser := strings.TrimSpace(userView.Username)
				if canonicalUser == "" {
					canonicalUser = cleanPath
				}
				writeJSON(w, http.StatusOK, ResolvePathResponse{
					Kind:          "user",
					Username:      canonicalUser,
					CanonicalPath: canonicalUser,
				})
				return
			}
			writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
			return
		}
	}

	if len(segments) >= 2 && h.reviewUpstream != nil {
		owner := strings.Join(segments[:len(segments)-1], "/")
		repoName := segments[len(segments)-1]
		metaPath := "/v1/catalog/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repoName)
		body, status, _, upErr := h.callReviewUpstream(r.Context(), tid, sess, metaPath, "")
		if upErr != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		if status == http.StatusNotFound {
			writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
			return
		}
		if status != http.StatusOK {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		var repoMeta review.Repository
		if err := json.Unmarshal(body, &repoMeta); err != nil {
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
			return
		}
		if !h.canReadRepository(r.Context(), tid, sess, &repoMeta) {
			// Return 404 so unauthorized callers cannot enumerate private repositories.
			writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
			return
		}
		writeJSON(w, http.StatusOK, ResolvePathResponse{
			Kind: "repo",
			Org:  owner,
			Repo: repoName,
		})
		return
	}

	writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
}

func (h *Handler) resolveOrgFromAuth(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	sessionSecret string,
	cleanPath string,
) (auth.OrgResolveResult, bool, error) {
	target := *h.authUpstream
	setUpstreamPath(&target, "/v1/orgs/resolve")
	q := url.Values{}
	q.Set("path", cleanPath)
	target.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) //nolint:gosec // G704: operator-configured authUpstream
	if err != nil {
		return auth.OrgResolveResult{}, false, err
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	if sess != nil {
		req.Header.Set(ActorHeaderName, sess.UserID)
		req.Header.Set(PrincipalHeaderName, sess.UserID)
		if sess.Role != "" {
			req.Header.Set(RoleHeaderName, sess.Role)
		}
		if sessionSecret != "" {
			req.Header.Set("Authorization", "Bearer "+sessionSecret)
		}
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := h.upstreamClient.Do(req) //nolint:gosec // operator-configured authUpstream
	if err != nil {
		return auth.OrgResolveResult{}, false, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamJSONBytes))
	if err != nil {
		return auth.OrgResolveResult{}, false, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return auth.OrgResolveResult{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return auth.OrgResolveResult{}, false, ErrUpstreamUnavailable
	}
	var out auth.OrgResolveResult
	if err := json.Unmarshal(body, &out); err != nil {
		return auth.OrgResolveResult{}, false, err
	}
	return out, true, nil
}

func (h *Handler) resolveUserFromAuth(
	ctx context.Context,
	tenantID string,
	sess *VerifiedSession,
	sessionSecret string,
	username string,
) (auth.UserProfileView, bool, error) {
	target := *h.authUpstream
	setUpstreamPath(&target, "/v1/users/"+url.PathEscape(username))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) //nolint:gosec // G704: operator-configured authUpstream
	if err != nil {
		return auth.UserProfileView{}, false, err
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	if sess != nil {
		req.Header.Set(ActorHeaderName, sess.UserID)
		req.Header.Set(PrincipalHeaderName, sess.UserID)
		if sess.Role != "" {
			req.Header.Set(RoleHeaderName, sess.Role)
		}
		if sessionSecret != "" {
			req.Header.Set("Authorization", "Bearer "+sessionSecret)
		}
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := h.upstreamClient.Do(req) //nolint:gosec // operator-configured authUpstream
	if err != nil {
		return auth.UserProfileView{}, false, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamJSONBytes))
	if err != nil {
		return auth.UserProfileView{}, false, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return auth.UserProfileView{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return auth.UserProfileView{}, false, ErrUpstreamUnavailable
	}
	var out auth.UserProfileView
	if err := json.Unmarshal(body, &out); err != nil {
		return auth.UserProfileView{}, false, err
	}
	return out, true, nil
}
