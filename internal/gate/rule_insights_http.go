package gate

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// WithAuditViewAuthorizer wires a server-side AuditViewAuthorizer for Rule Insights endpoints.
func WithAuditViewAuthorizer(auth AuditViewAuthorizer) HandlerOption {
	return func(h *Handler) {
		h.auditAuth = auth
	}
}

func (h *Handler) registerRuleInsightsRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /v1/repos/{repo_id}/rule-insights", h.handleRepoRuleInsights)
	api.HandleFunc("GET /v1/repos/{repo_id}/rule-insights/export", h.handleRepoRuleInsightsExport)
	api.HandleFunc("GET /v1/orgs/{org_id}/rule-insights", h.handleOrgRuleInsights)
	api.HandleFunc("GET /v1/orgs/{org_id}/rule-insights/export", h.handleOrgRuleInsightsExport)
}

func (h *Handler) effectiveAuditViewAuthorizer() AuditViewAuthorizer {
	if h.auditAuth != nil {
		return h.auditAuth
	}
	scopeAuth := h.effectiveScopeAuthorizer()
	var principals PrincipalFactProvider
	var repoDir RepoDirectory
	if h.svc != nil {
		principals = h.svc.principalFacts
		repoDir = h.svc.repoDir
	}
	if principals != nil || scopeAuth != nil {
		return NewPrincipalFactAuditAuthorizer(principals, scopeAuth, repoDir)
	}
	return nil
}

// enforceAuditViewRBAC enforces server-side audit:view (admins/owners or team bindings with audit:view).
// Never trusts client-supplied role headers.
func (h *Handler) enforceAuditViewRBAC(r *http.Request, scopeType RulesetScopeType, scopeID string) (int, string, bool) {
	auth := h.effectiveAuditViewAuthorizer()
	if auth == nil {
		return http.StatusOK, "", true
	}
	tenantID, err := tenant.FromContext(r.Context())
	if err != nil || strings.TrimSpace(tenantID) == "" {
		return http.StatusBadRequest, "missing tenant", false
	}
	actorID := rbac.ActorFromRequest(r)
	if actorID == "" {
		return http.StatusUnauthorized, "authentication required", false
	}
	allowed, err := auth.CheckAuditView(r.Context(), tenantID, actorID, scopeType, scopeID)
	if err != nil || !allowed {
		return http.StatusForbidden, "audit:view permission required", false
	}
	return http.StatusOK, "", true
}

func (h *Handler) handleRepoRuleInsights(w http.ResponseWriter, r *http.Request) {
	h.serveRuleInsights(w, r, RulesetScopeRepo, r.PathValue("repo_id"), false)
}

func (h *Handler) handleRepoRuleInsightsExport(w http.ResponseWriter, r *http.Request) {
	h.serveRuleInsights(w, r, RulesetScopeRepo, r.PathValue("repo_id"), true)
}

func (h *Handler) handleOrgRuleInsights(w http.ResponseWriter, r *http.Request) {
	h.serveRuleInsights(w, r, RulesetScopeOrg, r.PathValue("org_id"), false)
}

func (h *Handler) handleOrgRuleInsightsExport(w http.ResponseWriter, r *http.Request) {
	h.serveRuleInsights(w, r, RulesetScopeOrg, r.PathValue("org_id"), true)
}

func (h *Handler) serveRuleInsights(w http.ResponseWriter, r *http.Request, scopeType RulesetScopeType, scopeID string, forceExport bool) {
	if status, msg, ok := h.enforceAuditViewRBAC(r, scopeType, scopeID); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}

	in, format, isExport, err := parseRuleInsightsQuery(r, scopeType, scopeID, forceExport)
	if err != nil {
		writeError(w, err)
		return
	}

	if isExport {
		payload, contentType, verification, err := h.svc.ExportRuleInsights(r.Context(), in, format)
		if err != nil {
			writeError(w, err)
			return
		}
		if verification != nil {
			w.Header().Set("X-Stravin-Audit-Verification-Status", verification.Status)
			if verification.CheckpointID != "" {
				w.Header().Set("X-Stravin-Audit-Checkpoint-Id", verification.CheckpointID)
			}
			if verification.LastVerifiedAt != nil {
				w.Header().Set("X-Stravin-Audit-Verified-At", verification.LastVerifiedAt.UTC().Format(time.RFC3339))
			}
			if verification.MerkleRoot != "" {
				w.Header().Set("X-Stravin-Audit-Merkle-Root", verification.MerkleRoot)
			}
		}
		safeScope := strings.NewReplacer("/", "_", " ", "_", "\"", "", "\r", "", "\n", "").Replace(scopeID)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="rule-insights-%s.%s"`, safeScope, format))
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload) //nolint:gosec // G705: explicit attachment download with text/csv or application/json + nosniff
		return
	}

	resp, err := h.svc.QueryRuleInsights(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func parseRuleInsightsQuery(r *http.Request, scopeType RulesetScopeType, scopeID string, forceExport bool) (RuleInsightsInput, string, bool, error) {
	q := r.URL.Query()
	in := RuleInsightsInput{
		ScopeType: scopeType,
		ScopeID:   strings.TrimSpace(scopeID),
		View:      strings.TrimSpace(q.Get("view")),
		TargetRef: firstQueryParam(q, "ref", "target_ref"),
		RulesetID: strings.TrimSpace(q.Get("ruleset_id")),
		ActorID:   firstQueryParam(q, "actor", "actor_id"),
		Query:     strings.TrimSpace(q.Get("q")),
		Cursor:    strings.TrimSpace(q.Get("cursor")),
	}

	if cat := firstQueryParam(q, "category", "target_category"); cat != "" {
		c := RulesetCategory(strings.ToLower(cat))
		if c != RulesetCategoryBranch && c != RulesetCategoryTag && c != RulesetCategoryPush {
			return in, "", false, fmt.Errorf("%w: invalid category %q", ErrInvalidArgument, cat)
		}
		in.TargetCategory = c
	}

	if ek := strings.TrimSpace(q.Get("event_kind")); ek != "" {
		in.EventKind = AuditEventKind(strings.ToLower(ek))
	}

	if er := strings.TrimSpace(q.Get("enforced_result")); er != "" {
		in.EnforcedResult = AuditEnforcedResult(strings.ToUpper(er))
	}

	if sr := strings.TrimSpace(q.Get("shadow_result")); sr != "" {
		in.ShadowResult = ShadowResult(strings.ToUpper(sr))
	}

	if ak := strings.TrimSpace(q.Get("actor_kind")); ak != "" {
		in.ActorKind = NormalizeActorKind(ak)
	}

	if raw := strings.TrimSpace(q.Get("bypass_used")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return in, "", false, fmt.Errorf("%w: invalid bypass_used %q", ErrInvalidArgument, raw)
		}
		in.BypassUsed = &b
	}

	if raw := strings.TrimSpace(q.Get("exempt_used")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return in, "", false, fmt.Errorf("%w: invalid exempt_used %q", ErrInvalidArgument, raw)
		}
		in.ExemptUsed = &b
	}

	if raw := firstQueryParam(q, "since", "from"); raw != "" {
		ts, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return in, "", false, fmt.Errorf("%w: invalid since timestamp %q (expected RFC3339)", ErrInvalidArgument, raw)
		}
		t := ts.UTC()
		in.Since = &t
	}

	if raw := firstQueryParam(q, "until", "to"); raw != "" {
		ts, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return in, "", false, fmt.Errorf("%w: invalid until timestamp %q (expected RFC3339)", ErrInvalidArgument, raw)
		}
		t := ts.UTC()
		in.Until = &t
	}

	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return in, "", false, fmt.Errorf("%w: invalid limit %q", ErrInvalidArgument, raw)
		}
		in.Limit = n
	}

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	exportParam := strings.EqualFold(strings.TrimSpace(q.Get("export")), "true")
	isExport := forceExport || exportParam || format == "csv"
	if isExport && format == "" {
		format = "json"
	}
	if format != "" && format != "json" && format != "csv" {
		return in, "", false, fmt.Errorf("%w: unsupported format %q", ErrInvalidArgument, format)
	}
	return in, format, isExport, nil
}

func firstQueryParam(q map[string][]string, keys ...string) string {
	for _, k := range keys {
		if vals := q[k]; len(vals) > 0 {
			if v := strings.TrimSpace(vals[0]); v != "" {
				return v
			}
		}
	}
	return ""
}
