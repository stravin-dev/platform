package gate

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// WithScopeAuthorizerHandler wires a server-side ScopeAuthorizer for /v1/{scope}/rulesets RBAC.
func WithScopeAuthorizerHandler(auth ScopeAuthorizer) HandlerOption {
	return func(h *Handler) {
		h.scopeAuth = auth
	}
}

func (h *Handler) registerRulesetRoutes(api *http.ServeMux) {
	// Compatibility shim: PUT /v1/repos/{repo_id}/policies/{branch_pattern}
	api.HandleFunc("PUT /v1/repos/{repo_id}/policies/{branch_pattern}", h.handleSetBranchPolicyByPattern)

	// Org-scoped rulesets CRUD + shadow-impact
	api.HandleFunc("GET /v1/orgs/{org_id}/rulesets", h.handleListOrgRulesets)
	api.HandleFunc("POST /v1/orgs/{org_id}/rulesets", h.handleCreateOrgRuleset)
	api.HandleFunc("GET /v1/orgs/{org_id}/rulesets/{ruleset_id}", h.handleGetOrgRuleset)
	api.HandleFunc("PATCH /v1/orgs/{org_id}/rulesets/{ruleset_id}", h.handleUpdateOrgRuleset)
	api.HandleFunc("DELETE /v1/orgs/{org_id}/rulesets/{ruleset_id}", h.handleDeleteOrgRuleset)
	api.HandleFunc("GET /v1/orgs/{org_id}/rulesets/{ruleset_id}/shadow-impact", h.handleGetOrgRulesetShadowImpact)

	// Repo-scoped rulesets CRUD + effective view + cutover + shadow-impact
	api.HandleFunc("GET /v1/repos/{repo_id}/rulesets", h.handleListRepoRulesets)
	api.HandleFunc("POST /v1/repos/{repo_id}/rulesets", h.handleCreateRepoRuleset)
	api.HandleFunc("GET /v1/repos/{repo_id}/rulesets/effective", h.handleGetEffectiveRules)
	api.HandleFunc("GET /v1/repos/{repo_id}/rulesets/cutover", h.handleGetRepoCutoverStatus)
	api.HandleFunc("POST /v1/repos/{repo_id}/rulesets/cutover", h.handleCutoverRepo)
	api.HandleFunc("POST /v1/repos/{repo_id}/rulesets/cutover/rollback", h.handleRollbackRepoCutover)
	api.HandleFunc("POST /v1/repos/{repo_id}/rulesets/migrate-legacy", h.handleMigrateLegacyRulesets)
	api.HandleFunc("GET /v1/repos/{repo_id}/rulesets/{ruleset_id}", h.handleGetRepoRuleset)
	api.HandleFunc("PATCH /v1/repos/{repo_id}/rulesets/{ruleset_id}", h.handleUpdateRepoRuleset)
	api.HandleFunc("DELETE /v1/repos/{repo_id}/rulesets/{ruleset_id}", h.handleDeleteRepoRuleset)
	api.HandleFunc("GET /v1/repos/{repo_id}/rulesets/{ruleset_id}/shadow-impact", h.handleGetRepoRulesetShadowImpact)

	// Policy-relevant mutation impact check (ADR-0007 §1.3, §7.1)
	api.HandleFunc("POST /v1/rulesets/impact", h.handleCheckRulesetImpact)
}

func (h *Handler) effectiveScopeAuthorizer() ScopeAuthorizer {
	if h.scopeAuth != nil {
		return h.scopeAuth
	}
	if h.rbac != nil {
		return NewRBACScopeAuthorizer(h.rbac)
	}
	return nil
}

// enforceScopeRBAC verifies the caller's role server-side (never trusting client-supplied roles).
func (h *Handler) enforceScopeRBAC(r *http.Request, scopeType RulesetScopeType, scopeID, minRole string) (int, string, bool) {
	auth := h.effectiveScopeAuthorizer()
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
	var allowed bool
	if scopeType == RulesetScopeOrg {
		allowed, err = auth.CheckOrgRole(r.Context(), tenantID, actorID, scopeID, minRole)
	} else {
		allowed, err = auth.CheckRepoRole(r.Context(), tenantID, actorID, scopeID, minRole)
	}
	if err != nil || !allowed {
		return http.StatusForbidden, "forbidden", false
	}
	return http.StatusOK, "", true
}

func parseIfMatchPolicyVersion(r *http.Request) (int64, error) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		return 0, fmt.Errorf("%w: If-Match header with integer policy_version is required", ErrPreconditionFailed)
	}
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.Trim(raw, `"`)
	ver, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ver < 1 {
		return 0, fmt.Errorf("%w: invalid If-Match policy_version %q", ErrPreconditionFailed, r.Header.Get("If-Match"))
	}
	return ver, nil
}

func setPolicyVersionETag(w http.ResponseWriter, version int64) {
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, version))
}

func (h *Handler) handleSetBranchPolicyByPattern(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	var in SetBranchPolicyInput
	if err := decodeJSON(r, &in); err != nil {
		writeRulesetError(w, err)
		return
	}
	in.RepoID = repoID
	if strings.TrimSpace(in.BranchPattern) == "" {
		in.BranchPattern = r.PathValue("branch_pattern")
	}
	policy, err := h.svc.SetBranchPolicy(r.Context(), in)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (h *Handler) handleListOrgRulesets(w http.ResponseWriter, r *http.Request) {
	h.handleListRulesets(w, r, RulesetScopeOrg, r.PathValue("org_id"))
}

func (h *Handler) handleListRepoRulesets(w http.ResponseWriter, r *http.Request) {
	h.handleListRulesets(w, r, RulesetScopeRepo, r.PathValue("repo_id"))
}

func (h *Handler) handleListRulesets(w http.ResponseWriter, r *http.Request, scopeType RulesetScopeType, scopeID string) {
	if status, msg, ok := h.enforceScopeRBAC(r, scopeType, scopeID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	rulesets, err := h.svc.ListRulesets(r.Context(), scopeType, scopeID)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	if rulesets == nil {
		rulesets = []*Ruleset{}
	}
	resp := map[string]any{"rulesets": rulesets}
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_inherited")), "true") {
		inherited, inhErr := h.svc.ListInheritedRulesets(r.Context(), scopeType, scopeID)
		if inhErr != nil {
			writeRulesetError(w, inhErr)
			return
		}
		if inherited == nil {
			inherited = []*Ruleset{}
		}
		resp["inherited_rulesets"] = inherited
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleCreateOrgRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleCreateRuleset(w, r, RulesetScopeOrg, r.PathValue("org_id"))
}

func (h *Handler) handleCreateRepoRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleCreateRuleset(w, r, RulesetScopeRepo, r.PathValue("repo_id"))
}

func (h *Handler) handleCreateRuleset(w http.ResponseWriter, r *http.Request, scopeType RulesetScopeType, scopeID string) {
	if status, msg, ok := h.enforceScopeRBAC(r, scopeType, scopeID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	var in CreateRulesetInput
	if err := decodeJSON(r, &in); err != nil {
		writeRulesetError(w, err)
		return
	}
	in.ScopeType = scopeType
	in.ScopeID = scopeID
	in.ActorID = rbac.ActorFromRequest(r)

	res, err := h.svc.CreateRuleset(r.Context(), in)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	setPolicyVersionETag(w, res.Ruleset.PolicyVersion)
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) handleGetOrgRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleGetRuleset(w, r, RulesetScopeOrg, r.PathValue("org_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleGetRepoRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleGetRuleset(w, r, RulesetScopeRepo, r.PathValue("repo_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleGetRuleset(w http.ResponseWriter, r *http.Request, scopeType RulesetScopeType, scopeID, rulesetID string) {
	if status, msg, ok := h.enforceScopeRBAC(r, scopeType, scopeID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	rs, err := h.svc.GetRuleset(r.Context(), scopeType, scopeID, rulesetID)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	setPolicyVersionETag(w, rs.PolicyVersion)
	writeJSON(w, http.StatusOK, rs)
}

func (h *Handler) handleUpdateOrgRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleUpdateRuleset(w, r, RulesetScopeOrg, r.PathValue("org_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleUpdateRepoRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleUpdateRuleset(w, r, RulesetScopeRepo, r.PathValue("repo_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleUpdateRuleset(w http.ResponseWriter, r *http.Request, scopeType RulesetScopeType, scopeID, rulesetID string) {
	if status, msg, ok := h.enforceScopeRBAC(r, scopeType, scopeID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	expectedVersion, err := parseIfMatchPolicyVersion(r)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	var in UpdateRulesetInput
	if err := decodeJSON(r, &in); err != nil {
		writeRulesetError(w, err)
		return
	}
	in.ScopeType = scopeType
	in.ScopeID = scopeID
	in.RulesetID = rulesetID
	in.ExpectedVersion = expectedVersion
	in.ActorID = rbac.ActorFromRequest(r)

	res, err := h.svc.UpdateRuleset(r.Context(), in)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	setPolicyVersionETag(w, res.Ruleset.PolicyVersion)
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDeleteOrgRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleDeleteRuleset(w, r, RulesetScopeOrg, r.PathValue("org_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleDeleteRepoRuleset(w http.ResponseWriter, r *http.Request) {
	h.handleDeleteRuleset(w, r, RulesetScopeRepo, r.PathValue("repo_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleDeleteRuleset(w http.ResponseWriter, r *http.Request, scopeType RulesetScopeType, scopeID, rulesetID string) {
	if status, msg, ok := h.enforceScopeRBAC(r, scopeType, scopeID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	expectedVersion, err := parseIfMatchPolicyVersion(r)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	if err := h.svc.DeleteRuleset(r.Context(), scopeType, scopeID, rulesetID, expectedVersion); err != nil {
		writeRulesetError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleGetEffectiveRules(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := h.enforceScopeRBAC(r, RulesetScopeRepo, repoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	ref := r.URL.Query().Get("ref")
	res, err := h.svc.GetEffectiveRules(r.Context(), repoID, ref)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleGetOrgRulesetShadowImpact(w http.ResponseWriter, r *http.Request) {
	h.handleGetRulesetShadowImpact(w, r, RulesetScopeOrg, r.PathValue("org_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleGetRepoRulesetShadowImpact(w http.ResponseWriter, r *http.Request) {
	h.handleGetRulesetShadowImpact(w, r, RulesetScopeRepo, r.PathValue("repo_id"), r.PathValue("ruleset_id"))
}

func (h *Handler) handleGetRulesetShadowImpact(w http.ResponseWriter, r *http.Request, scopeType RulesetScopeType, scopeID, rulesetID string) {
	if status, msg, ok := h.enforceScopeRBAC(r, scopeType, scopeID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	last := DefaultRuleInsightsLimit
	if rawLast := strings.TrimSpace(r.URL.Query().Get("last")); rawLast != "" {
		parsed, err := strconv.Atoi(rawLast)
		if err != nil || parsed < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "last must be a positive integer"})
			return
		}
		last = parsed
	}
	res, err := h.svc.GetRulesetShadowImpact(r.Context(), scopeType, scopeID, rulesetID, last)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleGetRepoCutoverStatus(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := h.enforceScopeRBAC(r, RulesetScopeRepo, repoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	res, err := h.svc.GetRepoCutoverStatus(r.Context(), repoID)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleCutoverRepo(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := h.enforceScopeRBAC(r, RulesetScopeRepo, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	res, err := h.svc.CutoverRepo(r.Context(), repoID, rbac.ActorFromRequest(r))
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleRollbackRepoCutover(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := h.enforceScopeRBAC(r, RulesetScopeRepo, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &body)
	res, err := h.svc.RollbackRepoCutover(r.Context(), repoID, rbac.ActorFromRequest(r), body.Reason)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleMigrateLegacyRulesets(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := h.enforceScopeRBAC(r, RulesetScopeRepo, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	var in MigrateLegacyRulesetsInput
	if err := decodeOptionalJSON(r, &in); err != nil && !errors.Is(err, io.EOF) {
		writeRulesetError(w, errors.Join(ErrInvalidArgument, err))
		return
	}
	in.RepoID = repoID
	in.ActorID = rbac.ActorFromRequest(r)

	res, err := h.svc.MigrateLegacyRulesets(r.Context(), in)
	if err != nil {
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleCheckRulesetImpact(w http.ResponseWriter, r *http.Request) {
	if h.effectiveScopeAuthorizer() != nil && rbac.ActorFromRequest(r) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	var req RulesetImpactRequest
	if err := decodeJSON(r, &req); err != nil {
		writeRulesetError(w, err)
		return
	}
	// Always bind actor from the verified header when present (never let body spoof actor_id).
	if headerActor := rbac.ActorFromRequest(r); headerActor != "" {
		req.ActorID = headerActor
	}
	res, err := h.svc.CheckRulesetImpact(r.Context(), req)
	if err != nil {
		var scopeErr *PolicyScopeRequiredError
		if errors.As(err, &scopeErr) && scopeErr.Response != nil {
			writeJSON(w, http.StatusForbidden, scopeErr.Response)
			return
		}
		writeRulesetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeRulesetError(w http.ResponseWriter, err error) {
	var conflictErr *RulesetConflictError
	if errors.As(err, &conflictErr) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":                   conflictErr.Message,
			"code":                    conflictErr.Code,
			"conflicting_ruleset_ids": conflictErr.ConflictingRulesetIDs,
		})
		return
	}
	writeError(w, err)
}
