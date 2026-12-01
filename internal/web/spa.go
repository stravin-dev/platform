package web

import (
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"stravin.dev/platform/pkg/tenant"
)

const fallbackIndexHTML = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>Stravin</title>
  </head>
  <body>
    <div id="root"></div>
  </body>
</html>`

func (h *Handler) handleSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	// Ensure browser SPA requests always have a CSRF cookie bootstrapped.
	ensureCSRFCookie(w, r, h.cfg.SecureCookies)

	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath != "" && cleanPath != "index.html" && h.staticFS != nil {
		if info, err := fs.Stat(h.staticFS, cleanPath); err == nil && !info.IsDir() {
			h.fileServer.ServeHTTP(w, r)
			return
		}
	}

	indexHTML := h.readIndexHTML()
	ogTitle := "Stravin"
	ogDesc := "Stravin — Git-native engineering platform"
	ogType := "website"

	if routeTenant, repoID, prID, ok := parsePRRoute(r.URL.Path); ok && h.reviewMeta != nil {
		// Only fetch private PR metadata when the caller has a verified session for the matching tenant.
		if sess, err := h.authenticateRequest(r); err == nil && tenant.Match(sess.TenantID, routeTenant) {
			if meta, mErr := h.reviewMeta.GetPRMetadata(r.Context(), sess.TenantID, sess.UserID, repoID, prID); mErr == nil && meta != nil {
				if meta.Number > 0 {
					ogTitle = fmt.Sprintf("%s (#%d) · %s/%s", meta.Title, meta.Number, routeTenant, repoID)
				} else {
					ogTitle = fmt.Sprintf("%s · %s/%s", meta.Title, routeTenant, repoID)
				}
				if strings.TrimSpace(meta.Description) != "" {
					ogDesc = meta.Description
				}
				ogType = "article"
			}
		}
	}

	rendered := injectOpenGraphMeta(indexHTML, ogTitle, ogDesc, ogType)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(rendered)) //nolint:gosec // all dynamic OpenGraph values are strictly html.EscapeString escaped
	}
}

func (h *Handler) readIndexHTML() string {
	if h.staticFS == nil {
		return fallbackIndexHTML
	}
	raw, err := fs.ReadFile(h.staticFS, "index.html")
	if err != nil || len(raw) == 0 {
		return fallbackIndexHTML
	}
	return string(raw)
}

func isPRTabSegment(seg string) bool {
	return seg == "overview" || seg == "commits" || seg == "checks" || seg == "files"
}

// parsePRRoute matches legacy /{tenant}/{repo}/pulls/{id}[/{tab}|/commits/{sha}],
// nested-org /{org_path}/{repo}/pulls/{id}[/{tab}|/commits/{sha}], and bounded nested-org
// /{org_path}/{repo}/-/pulls/{id}[/{tab}|/commits/{sha}] routes.
func parsePRRoute(urlPath string) (tenantID, repoID, prID string, ok bool) {
	trimmed := strings.Trim(path.Clean("/"+urlPath), "/")
	parts := strings.Split(trimmed, "/")
	for i, seg := range parts {
		if seg == "-" {
			// /{org_path...}/{repo}/-/pulls/{id}[/{tab}|/commits/{sha}]
			hasTab := len(parts) == i+4 && isPRTabSegment(parts[i+3])
			hasCommitScope := len(parts) == i+5 && parts[i+3] == "commits" && isSafePathSegment(parts[i+4])
			if i >= 2 && i <= 6 && (len(parts) == i+3 || hasTab || hasCommitScope) && parts[i+1] == "pulls" {
				for _, p := range parts[:i] {
					if !isSafePathSegment(p) {
						return "", "", "", false
					}
				}
				if !isSafePathSegment(parts[i+2]) {
					return "", "", "", false
				}
				return parts[0], parts[i-1], parts[i+2], true
			}
			return "", "", "", false
		}
	}
	effective := parts
	if len(parts) >= 6 && len(parts) <= 9 && parts[len(parts)-4] == "pulls" && parts[len(parts)-2] == "commits" && isSafePathSegment(parts[len(parts)-1]) {
		effective = parts[:len(parts)-2]
	} else if len(parts) >= 5 && len(parts) <= 8 && parts[len(parts)-3] == "pulls" && isPRTabSegment(parts[len(parts)-1]) {
		effective = parts[:len(parts)-1]
	}
	if len(effective) < 4 || len(effective) > 7 || effective[len(effective)-2] != "pulls" {
		return "", "", "", false
	}
	if len(effective) > 4 && (effective[2] == "tree" || effective[2] == "blob" || effective[2] == "commits") {
		return "", "", "", false
	}
	for _, p := range effective {
		if !isSafePathSegment(p) {
			return "", "", "", false
		}
	}
	return effective[0], effective[len(effective)-3], effective[len(effective)-1], true
}

func injectOpenGraphMeta(indexHTML, title, description, ogType string) string {
	escTitle := html.EscapeString(strings.TrimSpace(title))
	escDesc := html.EscapeString(strings.TrimSpace(description))
	escType := html.EscapeString(strings.TrimSpace(ogType))

	metaTags := fmt.Sprintf(
		"    <meta property=\"og:title\" content=\"%s\" />\n"+
			"    <meta property=\"og:description\" content=\"%s\" />\n"+
			"    <meta property=\"og:type\" content=\"%s\" />\n",
		escTitle,
		escDesc,
		escType,
	)

	out := replaceHTMLTitle(indexHTML, escTitle)
	idx := strings.Index(strings.ToLower(out), "</head>")
	if idx < 0 {
		return metaTags + out
	}
	return out[:idx] + metaTags + out[idx:]
}

func replaceHTMLTitle(doc, escapedTitle string) string {
	lower := strings.ToLower(doc)
	start := strings.Index(lower, "<title>")
	if start < 0 {
		return doc
	}
	end := strings.Index(lower[start:], "</title>")
	if end < 0 {
		return doc
	}
	return doc[:start] + "<title>" + escapedTitle + "</title>" + doc[start+end+len("</title>"):]
}
