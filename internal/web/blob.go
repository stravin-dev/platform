package web

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/pkg/tenant"
)

// safeInlineImageMIME restricts inline blob rendering strictly to safe raster image formats.
// image/svg+xml is explicitly excluded and always forced to Content-Disposition: attachment.
var safeInlineImageMIME = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

func (h *Handler) handleGetBlob(w http.ResponseWriter, r *http.Request) {
	sess, err := h.authenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, ErrUnauthenticated.Error())
		return
	}

	pathTenant := strings.TrimSpace(r.PathValue("tenant"))
	if !tenant.Match(sess.TenantID, pathTenant) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}

	repoID := strings.TrimSpace(r.PathValue("repo"))
	if !isSafeRepoIdentifier(repoID) {
		writeJSONError(w, http.StatusBadRequest, "invalid repository identifier")
		return
	}

	oid := strings.TrimSpace(r.PathValue("oid"))
	if !isValidHexOID(oid) {
		writeJSONError(w, http.StatusBadRequest, "invalid blob oid: expected 40 or 64 hex characters")
		return
	}

	if !h.canAccessRepo(r.Context(), sess.TenantID, sess, repoID, auth.RoleRead) {
		writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		return
	}

	if h.blobFetcher == nil {
		writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		return
	}

	maxBytes := h.cfg.MaxBlobBytes
	if raw := strings.TrimSpace(r.URL.Query().Get("max_bytes")); raw != "" {
		parsed, parseErr := strconv.ParseUint(raw, 10, 64)
		if parseErr != nil || parsed == 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid max_bytes parameter")
			return
		}
		if parsed < maxBytes {
			maxBytes = parsed
		}
	}

	data, err := h.blobFetcher.GetBlob(r.Context(), sess.TenantID, repoID, strings.ToLower(oid), maxBytes)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSONError(w, http.StatusNotFound, ErrNotFound.Error())
		case errors.Is(err, ErrForbidden):
			writeJSONError(w, http.StatusForbidden, ErrForbidden.Error())
		default:
			writeJSONError(w, http.StatusBadGateway, ErrUpstreamUnavailable.Error())
		}
		return
	}

	mimeType, disposition := classifyBlobResponse(data, strings.ToLower(oid))

	hdr := w.Header()
	hdr.Set("Content-Security-Policy", SandboxBlobCSP)
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("X-Frame-Options", "DENY")
	hdr.Set("Content-Type", mimeType)
	hdr.Set("Content-Disposition", disposition)
	hdr.Set("Cache-Control", "private, max-age=3600, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data) //nolint:gosec // sandboxed blob response with CSP default-src 'none'; sandbox + nosniff + attachment for non-raster types
}

func classifyBlobResponse(data []byte, oid string) (mimeType, disposition string) {
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
	if safeInlineImageMIME[detected] && !looksLikeSVG(data) {
		return detected, "inline"
	}
	return "application/octet-stream", fmt.Sprintf("attachment; filename=%q", oid)
}

func looksLikeSVG(data []byte) bool {
	sample := data
	if len(sample) > 512 {
		sample = sample[:512]
	}
	lower := bytes.ToLower(bytes.TrimSpace(sample))
	return bytes.Contains(lower, []byte("<svg"))
}

func isValidHexOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	for i := 0; i < len(oid); i++ {
		c := oid[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func isSafePathSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	return !strings.ContainsAny(seg, "/\\\x00")
}

// isSafeRepoIdentifier validates bare repo names ("bar") and org-qualified repo
// paths ("hello/bar", "hello/world/bar") up to 5 org segments + 1 repo name.
func isSafeRepoIdentifier(repoID string) bool {
	trimmed := strings.TrimSpace(repoID)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return false
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) > 6 {
		return false
	}
	for _, p := range parts {
		if p == "-" || !isSafePathSegment(p) {
			return false
		}
	}
	return true
}
