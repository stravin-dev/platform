package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/tenant"
)

const maxJSONBodyBytes = 1 << 20 // 1 MiB

// HTTPHandler exposes the standalone stravin-auth HTTP API with mandatory tenant isolation
// and OpenTelemetry request tracing.
type HTTPHandler struct {
	svc    *Service
	secure bool
}

// NewHTTPHandler builds the root http.Handler for stravin-auth.
// Public endpoints (/healthz, /readyz, /.well-known/jwks.json) require no tenant header;
// all /v1/auth/* routes enforce pkg/tenant.HTTPMiddleware.
func NewHTTPHandler(svc *Service, secureCookies bool) http.Handler {
	h := &HTTPHandler{svc: svc, secure: secureCookies}

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", writeTextOK("ok"))
	root.HandleFunc("GET /readyz", writeTextOK("ready"))
	root.HandleFunc("GET /.well-known/jwks.json", h.handleJWKS)

	api := http.NewServeMux()
	// Local principals & password sessions
	api.HandleFunc("GET /v1/auth/public/directory", h.handlePublicDirectory)
	api.HandleFunc("POST /v1/auth/principals", h.handleCreatePrincipal)
	api.HandleFunc("GET /v1/auth/principals/{id}", h.handleGetPrincipal)
	api.HandleFunc("POST /v1/auth/login/password", h.handlePasswordLogin)
	api.HandleFunc("POST /v1/auth/sessions/verify", h.handleVerifySession)
	api.HandleFunc("POST /v1/auth/sessions/revoke", h.handleRevokeSession)

	// WebAuthn / Passkeys
	api.HandleFunc("POST /v1/auth/passkeys/register/begin", h.handlePasskeyRegisterBegin)
	api.HandleFunc("POST /v1/auth/passkeys/register/finish", h.handlePasskeyRegisterFinish)
	api.HandleFunc("POST /v1/auth/passkeys/login/begin", h.handlePasskeyLoginBegin)
	api.HandleFunc("POST /v1/auth/passkeys/login/finish", h.handlePasskeyLoginFinish)

	// SSH & GPG Public Keys
	api.HandleFunc("POST /v1/auth/ssh-keys", h.handleRegisterSSHKey)
	api.HandleFunc("GET /v1/auth/ssh-keys", h.handleListSSHKeys)
	api.HandleFunc("DELETE /v1/auth/ssh-keys/{id}", h.handleDeleteSSHKey)
	api.HandleFunc("POST /v1/auth/ssh/resolve", h.handleResolveSSHKey)
	api.HandleFunc("POST /v1/auth/gpg-keys", h.handleRegisterGPGKey)
	api.HandleFunc("GET /v1/auth/gpg-keys", h.handleListGPGKeys)
	api.HandleFunc("DELETE /v1/auth/gpg-keys/{id}", h.handleDeleteGPGKey)
	api.HandleFunc("POST /v1/auth/signing-keys/resolve", h.handleResolveSigningKeys)

	// Repository Deploy Keys & Direct Collaborator/Team RBAC Bindings (platform#477, #478)
	api.HandleFunc("GET /v1/repos/{repo_id}/deploy-keys", h.handleListDeployKeys)
	api.HandleFunc("POST /v1/repos/{repo_id}/deploy-keys", h.handleCreateDeployKey)
	api.HandleFunc("DELETE /v1/repos/{repo_id}/deploy-keys/{id}", h.handleDeleteDeployKey)
	api.HandleFunc("GET /v1/repos/{repo_id}/collaborators", h.handleListRepoCollaborators)
	api.HandleFunc("PUT /v1/repos/{repo_id}/collaborators", h.handleUpsertRepoCollaborator)
	api.HandleFunc("DELETE /v1/repos/{repo_id}/collaborators/{kind}/{handle}", h.handleDeleteRepoCollaborator)

	// Personal Access Tokens (PATs)
	api.HandleFunc("POST /v1/auth/pats", h.handleCreatePAT)
	api.HandleFunc("GET /v1/auth/pats", h.handleListPATs)
	api.HandleFunc("POST /v1/auth/pats/verify", h.handleVerifyPAT)
	api.HandleFunc("DELETE /v1/auth/pats/{id}", h.handleRevokePAT)

	// Off-Hot-Path STS JWT, Valkey jti Revocation, JWKS Rotation
	api.HandleFunc("POST /v1/auth/sts/exchange", h.handleSTSExchange)
	api.HandleFunc("POST /v1/auth/tokens/revoke", h.handleRevokeJTI)
	api.HandleFunc("POST /v1/auth/principals/{id}/revoke", h.handleRevokePrincipal)
	api.HandleFunc("POST /v1/auth/jwks/rotate", h.handleRotateJWKS)

	// Coarse RBAC & Ruleset Principal Context (ADR-0007)
	api.HandleFunc("PUT /v1/auth/rbac/bindings", h.handleSetRoleBinding)
	api.HandleFunc("DELETE /v1/auth/rbac/bindings", h.handleDeleteRoleBinding)
	api.HandleFunc("POST /v1/auth/rbac/check", h.handleCheckPermission)
	api.HandleFunc("POST /v1/auth/rbac/filter", h.handleFilterPrincipals)
	api.HandleFunc("GET /v1/auth/rbac/assignable", h.handleListAssignable)
	api.HandleFunc("GET /v1/auth/rbac/provenance", h.handleGetPermissionProvenance)
	api.HandleFunc("GET /v1/rbac/provenance", h.handleGetPermissionProvenance)
	api.HandleFunc("POST /v1/auth/principals/resolve-for-repo", h.handleResolvePrincipalsForRepo)
	api.HandleFunc("POST /v1/auth/principals/resolve-for-org", h.handleResolvePrincipalsForOrg)
	api.HandleFunc("POST /v1/auth/teams/expand-members", h.handleExpandTeamMembers)

	// Enterprise SSO (OIDC, Google OIDC Preset, optional WorkOS SSO)
	api.HandleFunc("GET /v1/auth/sso/providers", h.handleListSSOProviders)
	api.HandleFunc("PUT /v1/auth/sso/providers", h.handleUpsertSSOProvider)
	api.HandleFunc("DELETE /v1/auth/sso/providers/{provider_id}", h.handleDeleteSSOProvider)
	api.HandleFunc("POST /v1/auth/sso/{provider_id}/begin", h.handleBeginSSOLogin)
	api.HandleFunc("POST /v1/auth/sso/{provider_id}/callback", h.handleCompleteSSOLogin)

	// SCIM 2.0 Token Management & Directory Sync Endpoints
	api.HandleFunc("GET /v1/auth/scim/tokens", h.handleListSCIMTokens)
	api.HandleFunc("POST /v1/auth/scim/tokens", h.handleCreateSCIMToken)
	api.HandleFunc("DELETE /v1/auth/scim/tokens/{id}", h.handleRevokeSCIMToken)
	api.HandleFunc("GET /v1/auth/scim/v2/Users", h.handleSCIMListUsers)
	api.HandleFunc("POST /v1/auth/scim/v2/Users", h.handleSCIMMutateUser)
	api.HandleFunc("GET /v1/auth/scim/v2/Users/{id}", h.handleSCIMGetUser)
	api.HandleFunc("PUT /v1/auth/scim/v2/Users/{id}", h.handleSCIMMutateUser)
	api.HandleFunc("PATCH /v1/auth/scim/v2/Users/{id}", h.handleSCIMMutateUser)
	api.HandleFunc("DELETE /v1/auth/scim/v2/Users/{id}", h.handleSCIMMutateUser)
	api.HandleFunc("GET /v1/auth/scim/v2/Groups", h.handleSCIMListGroups)
	api.HandleFunc("POST /v1/auth/scim/v2/Groups", h.handleSCIMMutateGroup)
	api.HandleFunc("GET /v1/auth/scim/v2/Groups/{id}", h.handleSCIMGetGroup)
	api.HandleFunc("PUT /v1/auth/scim/v2/Groups/{id}", h.handleSCIMMutateGroup)
	api.HandleFunc("PATCH /v1/auth/scim/v2/Groups/{id}", h.handleSCIMMutateGroup)
	api.HandleFunc("DELETE /v1/auth/scim/v2/Groups/{id}", h.handleSCIMMutateGroup)

	// Optional WorkOS Directory Sync Webhook
	api.HandleFunc("POST /v1/auth/dsync/workos/webhooks", h.handleWorkOSDirectoryWebhook)

	// User Profiles, Follows & Contributions
	api.HandleFunc("GET /v1/users/{username}", h.handleGetUserProfile)
	api.HandleFunc("PATCH /v1/users/{username}", h.handleUpdateUserProfile)
	api.HandleFunc("PUT /v1/users/{username}/avatar", h.handleUploadUserAvatar)
	api.HandleFunc("DELETE /v1/users/{username}/avatar", h.handleDeleteUserAvatar)
	api.HandleFunc("GET /v1/users/{username}/orgs", h.handleGetUserOrgs)
	api.HandleFunc("POST /v1/users/{username}/follow", h.handleFollowUser)
	api.HandleFunc("DELETE /v1/users/{username}/follow", h.handleUnfollowUser)
	api.HandleFunc("GET /v1/users/{username}/contributions", h.handleGetUserContributions)
	api.HandleFunc("POST /v1/users/{username}/contributions", h.handleRecordContribution)

	// Public Avatar Serving (custom S3/store -> deterministic gradient-mesh SVG)
	api.HandleFunc("GET /v1/avatars/users/{username}", h.handleGetUserAvatar)
	api.HandleFunc("GET /v1/avatars/orgs/{org}", h.handleGetOrgAvatar)

	// Organizations, Members, Teams & Invitations
	api.HandleFunc("POST /v1/orgs", h.handleCreateOrg)
	api.HandleFunc("GET /v1/orgs/resolve", h.handleResolveOrgPath)
	api.HandleFunc("GET /v1/orgs/{org}", h.handleGetOrg)
	api.HandleFunc("PUT /v1/orgs/{org}/avatar", h.handleUploadOrgAvatar)
	api.HandleFunc("DELETE /v1/orgs/{org}/avatar", h.handleDeleteOrgAvatar)
	api.HandleFunc("GET /v1/orgs/{org}/children", h.handleListOrgChildren)
	api.HandleFunc("PATCH /v1/orgs/{org}", h.handleUpdateOrg)
	api.HandleFunc("PATCH /v1/orgs/{org}/move", h.handleMoveOrg)
	api.HandleFunc("DELETE /v1/orgs/{org}", h.handleDeleteOrg)
	api.HandleFunc("GET /v1/orgs/{org}/members", h.handleListOrgMembers)
	api.HandleFunc("PUT /v1/orgs/{org}/members/{username}", h.handleUpsertOrgMember)
	api.HandleFunc("PATCH /v1/orgs/{org}/members/{username}", h.handlePatchOrgMember)
	api.HandleFunc("DELETE /v1/orgs/{org}/members/{username}", h.handleRemoveOrgMember)
	api.HandleFunc("GET /v1/orgs/{org}/teams", h.handleListOrgTeams)
	api.HandleFunc("POST /v1/orgs/{org}/teams", h.handleCreateOrgTeam)
	api.HandleFunc("PATCH /v1/orgs/{org}/teams/{team}", h.handleUpdateOrgTeam)
	api.HandleFunc("DELETE /v1/orgs/{org}/teams/{team}", h.handleDeleteOrgTeam)
	api.HandleFunc("GET /v1/orgs/{org}/teams/{team}/members", h.handleListOrgTeamMembers)
	api.HandleFunc("PUT /v1/orgs/{org}/teams/{team}/members/{username}", h.handleAddOrgTeamMember)
	api.HandleFunc("DELETE /v1/orgs/{org}/teams/{team}/members/{username}", h.handleRemoveOrgTeamMember)
	api.HandleFunc("POST /v1/orgs/{org}/teams/{team}/bindings", h.handleAddTeamRoleBinding)
	api.HandleFunc("GET /v1/orgs/{org}/teams/{team}/bindings", h.handleListTeamRoleBindings)
	api.HandleFunc("DELETE /v1/orgs/{org}/teams/{team}/bindings/{id}", h.handleDeleteTeamRoleBinding)
	api.HandleFunc("POST /v1/orgs/{org}/invitations", h.handleCreateOrgInvitation)
	api.HandleFunc("GET /v1/orgs/{org}/invitations", h.handleListOrgInvitations)
	api.HandleFunc("DELETE /v1/orgs/{org}/invitations/{id}", h.handleRevokeOrgInvitation)
	api.HandleFunc("POST /v1/invitations/{token}/accept", h.handleAcceptOrgInvitation)

	tenantAPI := tenant.HTTPMiddleware(api)
	root.Handle("/v1/auth/", tenantAPI)
	root.Handle("/v1/avatars/", tenantAPI)
	root.Handle("/v1/rbac/", tenantAPI)
	root.Handle("/v1/users/", tenantAPI)
	root.Handle("/v1/orgs/", tenantAPI)
	root.Handle("/v1/orgs", tenantAPI)
	root.Handle("/v1/repos/", tenantAPI)
	root.Handle("/v1/invitations/", tenantAPI)
	return traceMiddleware(root)
}

func traceMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer(tracerName)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(ctx, r.Method+" "+r.URL.Path, trace.WithAttributes(
			attribute.String("http.method", r.Method),
			attribute.String("http.route", r.URL.Path),
		))
		defer span.End()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *HTTPHandler) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, h.svc.JWKS().Document())
}

func (h *HTTPHandler) handleCreatePrincipal(w http.ResponseWriter, r *http.Request) {
	var req CreatePrincipalRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	// Never trust self-asserted email verification or non-human actor kinds on public HTTP self-registration.
	req.EmailVerified = false
	req.ActorKind = ActorKindHuman
	p, err := h.svc.CreatePrincipal(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (h *HTTPHandler) handleGetPrincipal(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.GetPrincipal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *HTTPHandler) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		TTLSeconds int64  `json:"ttl_seconds,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.LoginWithPassword(r.Context(), req.Username, req.Password, time.Duration(req.TTLSeconds)*time.Second)
	if err != nil {
		writeError(w, err)
		return
	}
	h.setSessionCookie(w, res.SessionSecret, res.Session.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleVerifySession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionSecret string `json:"session_secret"`
	}
	_ = decodeJSON(r, &req)
	secret := strings.TrimSpace(req.SessionSecret)
	if secret == "" {
		if c, err := r.Cookie(SessionCookie); err == nil {
			secret = c.Value
		}
	}
	sess, p, err := h.svc.VerifySession(r.Context(), secret)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session":    sess,
		"principal":  p,
		"avatar_url": h.svc.UserAvatarURLForPrincipal(r.Context(), p),
	})
}

func (h *HTTPHandler) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID     string `json:"session_id"`
		SessionSecret string `json:"session_secret"`
	}
	_ = decodeJSON(r, &req)
	secret := strings.TrimSpace(req.SessionSecret)
	if secret == "" && req.SessionID == "" {
		if c, err := r.Cookie(SessionCookie); err == nil {
			secret = c.Value
		}
	}
	if err := h.svc.RevokeSession(r.Context(), req.SessionID, secret); err != nil {
		writeError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{ //#nosec G124 -- Secure flag is explicitly configured per deployment (true in prod, configurable for local HTTP dev)
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.secure,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (h *HTTPHandler) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrincipalID string `json:"principal_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	targetID, err := h.resolveSelfOrAdminPrincipal(r, req.PrincipalID)
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.BeginPasskeyRegistration(r.Context(), targetID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	isAdmin, err := h.isTenantAdmin(r.Context(), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Challenge string `json:"challenge"`
		RegistrationPayload
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	cred, err := h.svc.FinishPasskeyRegistrationForCaller(r.Context(), caller.ID, isAdmin, req.Challenge, req.RegistrationPayload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, cred)
}

func (h *HTTPHandler) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
	}
	_ = decodeJSON(r, &req)
	res, err := h.svc.BeginPasskeyLogin(r.Context(), req.Username)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Challenge  string `json:"challenge"`
		TTLSeconds int64  `json:"ttl_seconds,omitempty"`
		AssertionPayload
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.FinishPasskeyLogin(r.Context(), req.Challenge, req.AssertionPayload, time.Duration(req.TTLSeconds)*time.Second)
	if err != nil {
		writeError(w, err)
		return
	}
	h.setSessionCookie(w, res.SessionSecret, res.Session.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleRegisterSSHKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrincipalID       string `json:"principal_id"`
		Title             string `json:"title"`
		PublicKeyMaterial string `json:"public_key_material"`
		SigningEnabled    bool   `json:"signing_enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	targetID, err := h.resolveSelfOrAdminPrincipal(r, req.PrincipalID)
	if err != nil {
		writeError(w, err)
		return
	}
	key, err := h.svc.RegisterSSHKey(r.Context(), targetID, req.Title, req.PublicKeyMaterial, req.SigningEnabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, key)
}

func (h *HTTPHandler) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	targetID, err := h.resolveSelfOrAdminPrincipal(r, r.URL.Query().Get("principal_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	keys, err := h.svc.ListSSHKeys(r.Context(), targetID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (h *HTTPHandler) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	keyID := r.PathValue("id")
	key, err := h.svc.GetSSHKeyByID(r.Context(), keyID)
	if err != nil {
		writeError(w, err)
		return
	}
	if key.PrincipalID != caller.ID {
		isAdmin, adminErr := h.isTenantAdmin(r.Context(), caller.ID)
		if adminErr != nil {
			writeError(w, adminErr)
			return
		}
		if !isAdmin {
			writeError(w, ErrForbidden)
			return
		}
	}
	if err := h.svc.DeleteSSHKey(r.Context(), keyID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleResolveSSHKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FingerprintSHA256 string `json:"fingerprint_sha256"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	k, p, err := h.svc.ResolveSSHKey(r.Context(), req.FingerprintSHA256)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"key":       k,
		"principal": p,
	})
}

func (h *HTTPHandler) handleListDeployKeys(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	keys, err := h.svc.ListDeployKeys(r.Context(), caller.ID, r.PathValue("repo_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deploy_keys": keys})
}

func (h *HTTPHandler) handleCreateDeployKey(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Title             string `json:"title"`
		PublicKeyMaterial string `json:"public_key_material"`
		ReadOnly          *bool  `json:"read_only"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	readOnly := true
	if req.ReadOnly != nil {
		readOnly = *req.ReadOnly
	}
	key, err := h.svc.RegisterDeployKey(r.Context(), caller.ID, r.PathValue("repo_id"), req.Title, req.PublicKeyMaterial, readOnly)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, key)
}

func (h *HTTPHandler) handleDeleteDeployKey(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := h.svc.DeleteDeployKey(r.Context(), caller.ID, r.PathValue("repo_id"), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleListRepoCollaborators(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	collabs, err := h.svc.ListRepoCollaborators(r.Context(), caller.ID, r.PathValue("repo_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"collaborators": collabs})
}

func (h *HTTPHandler) handleUpsertRepoCollaborator(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Kind   string `json:"kind"`
		Handle string `json:"handle"`
		Role   Role   `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	entry, err := h.svc.UpsertRepoCollaborator(r.Context(), caller.ID, r.PathValue("repo_id"), req.Kind, req.Handle, req.Role)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *HTTPHandler) handleDeleteRepoCollaborator(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := h.svc.DeleteRepoCollaborator(r.Context(), caller.ID, r.PathValue("repo_id"), r.PathValue("kind"), r.PathValue("handle")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleRegisterGPGKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrincipalID string `json:"principal_id"`
		ArmoredKey  string `json:"armored_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	targetID, err := h.resolveSelfOrAdminPrincipal(r, req.PrincipalID)
	if err != nil {
		writeError(w, err)
		return
	}
	key, err := h.svc.RegisterGPGKey(r.Context(), targetID, req.ArmoredKey)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, key)
}

func (h *HTTPHandler) handleListGPGKeys(w http.ResponseWriter, r *http.Request) {
	targetID, err := h.resolveSelfOrAdminPrincipal(r, r.URL.Query().Get("principal_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	keys, err := h.svc.ListGPGKeys(r.Context(), targetID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (h *HTTPHandler) handleDeleteGPGKey(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	keyID := r.PathValue("id")
	key, err := h.svc.GetGPGKeyByID(r.Context(), keyID)
	if err != nil {
		writeError(w, err)
		return
	}
	if key.PrincipalID != caller.ID {
		isAdmin, adminErr := h.isTenantAdmin(r.Context(), caller.ID)
		if adminErr != nil {
			writeError(w, adminErr)
			return
		}
		if !isAdmin {
			writeError(w, ErrForbidden)
			return
		}
	}
	if err := h.svc.DeleteGPGKey(r.Context(), keyID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleCreatePAT(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrincipalID string     `json:"principal_id"`
		Name        string     `json:"name"`
		Scopes      []string   `json:"scopes"`
		ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	targetID, err := h.resolveSelfOrAdminPrincipal(r, req.PrincipalID)
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.CreatePAT(r.Context(), targetID, req.Name, req.Scopes, req.ExpiresAt)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *HTTPHandler) handleListPATs(w http.ResponseWriter, r *http.Request) {
	targetID, err := h.resolveSelfOrAdminPrincipal(r, r.URL.Query().Get("principal_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	pats, err := h.svc.ListPATs(r.Context(), targetID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": pats})
}

func (h *HTTPHandler) handleVerifyPAT(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token         string `json:"token"`
		RequiredScope string `json:"required_scope,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	tok, p, err := h.svc.VerifyPAT(r.Context(), req.Token, req.RequiredScope)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":     tok,
		"principal": p,
	})
}

func (h *HTTPHandler) handleRevokePAT(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	tokenID := r.PathValue("id")
	pat, err := h.svc.GetPATByID(r.Context(), tokenID)
	if err != nil {
		writeError(w, err)
		return
	}
	if pat.PrincipalID != caller.ID {
		isAdmin, adminErr := h.isTenantAdmin(r.Context(), caller.ID)
		if adminErr != nil {
			writeError(w, adminErr)
			return
		}
		if !isAdmin {
			writeError(w, ErrForbidden)
			return
		}
	}
	if err := h.svc.RevokePAT(r.Context(), tokenID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (h *HTTPHandler) handleSTSExchange(w http.ResponseWriter, r *http.Request) {
	var req ExchangeTokenRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	targetID, err := h.resolveSelfOrAdminPrincipal(r, req.PrincipalID)
	if err != nil {
		writeError(w, err)
		return
	}
	req.PrincipalID = targetID
	scopes, err := ValidatePATScopes(req.Scopes)
	if err != nil {
		writeError(w, err)
		return
	}
	minRole := minimumRoleForSTSScopes(scopes)
	repoTarget := strings.TrimSpace(req.RepoID)
	if repoTarget == "" {
		repoTarget = OrgWildcardRepo
	}
	allowed, _, err := h.svc.CheckPermission(r.Context(), targetID, repoTarget, minRole)
	if err != nil {
		writeError(w, err)
		return
	}
	if !allowed {
		writeError(w, ErrForbidden)
		return
	}
	minted, err := h.svc.ExchangeToken(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, minted)
}

func (h *HTTPHandler) handleRevokeJTI(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		JTI                 string `json:"jti"`
		PrincipalID         string `json:"principal_id,omitempty"`
		Reason              string `json:"reason,omitempty"`
		RemainingTTLSeconds int64  `json:"remaining_ttl_seconds,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	err := h.svc.RevokeJTI(
		r.Context(),
		req.JTI,
		req.PrincipalID,
		req.Reason,
		time.Duration(req.RemainingTTLSeconds)*time.Second,
	)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (h *HTTPHandler) handleRevokePrincipal(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Reason     string   `json:"reason,omitempty"`
		Deactivate bool     `json:"deactivate"`
		ActiveJTIs []string `json:"active_jtis,omitempty"`
	}
	_ = decodeJSON(r, &req)
	epoch, err := h.svc.RevokePrincipal(r.Context(), r.PathValue("id"), req.Reason, req.Deactivate, req.ActiveJTIs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"revoked":          true,
		"revocation_epoch": epoch,
	})
}

func (h *HTTPHandler) handleRotateJWKS(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	kid, err := h.svc.RotateJWKS(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"kid": kid})
}

func (h *HTTPHandler) handleSetRoleBinding(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		PrincipalID string `json:"principal_id"`
		RepoID      string `json:"repo_id"`
		Role        Role   `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	b, err := h.svc.SetRoleBinding(r.Context(), req.PrincipalID, req.RepoID, req.Role)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (h *HTTPHandler) handleDeleteRoleBinding(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		PrincipalID string `json:"principal_id"`
		RepoID      string `json:"repo_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if err := h.svc.DeleteRoleBinding(r.Context(), req.PrincipalID, req.RepoID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleCheckPermission(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrincipalID string `json:"principal_id"`
		RepoID      string `json:"repo_id"`
		MinimumRole Role   `json:"minimum_role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	allowed, effective, err := h.svc.CheckPermission(r.Context(), req.PrincipalID, req.RepoID, req.MinimumRole)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"allowed":        allowed,
		"effective_role": effective,
	})
}

func (h *HTTPHandler) handleFilterPrincipals(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepoID       string   `json:"repo_id"`
		Action       string   `json:"action"`
		PrincipalIDs []string `json:"principal_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	allowed, denied, err := h.svc.FilterPrincipals(r.Context(), req.RepoID, req.Action, req.PrincipalIDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"allowed_principal_ids": allowed,
		"denied_principal_ids":  denied,
	})
}

func (h *HTTPHandler) handleListAssignable(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	minRole := Role(strings.TrimSpace(r.URL.Query().Get("min_role")))
	res, err := h.svc.ListAssignableForRepo(r.Context(), repoID, minRole)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleResolvePrincipalsForRepo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepoID       string   `json:"repo_id"`
		PrincipalIDs []string `json:"principal_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.ResolvePrincipalsForRepo(r.Context(), req.RepoID, req.PrincipalIDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleResolvePrincipalsForOrg(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OrgID        string   `json:"org_id"`
		PrincipalIDs []string `json:"principal_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.ResolvePrincipalsForOrg(r.Context(), req.OrgID, req.PrincipalIDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleExpandTeamMembers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamIDs []string `json:"team_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.ExpandTeamMembers(r.Context(), req.TeamIDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleResolveSigningKeys(w http.ResponseWriter, r *http.Request) {
	var req ResolveSigningKeysRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.ResolveSigningKeys(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) setSessionCookie(w http.ResponseWriter, secret string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{ //#nosec G124 -- Secure flag is explicitly configured per deployment (true in prod, configurable for local HTTP dev)
		Name:     SessionCookie,
		Value:    secret,
		Path:     "/",
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   h.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return ErrInvalidInput
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes))
	if err := dec.Decode(dst); err != nil {
		return errors.Join(ErrInvalidInput, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrConfirmationMismatch), errors.Is(err, tenant.ErrMissingTenant):
		status = http.StatusBadRequest
	case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrTokenExpired), errors.Is(err, ErrTokenRevoked):
		status = http.StatusUnauthorized
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrPrincipalInactive), errors.Is(err, ErrBlockedSSRF):
		status = http.StatusForbidden
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrConflict), errors.Is(err, ErrAccountLinkRequired), errors.Is(err, ErrLastOwnerProtected), errors.Is(err, ErrPersonalOrgProtected), errors.Is(err, ErrMaxDepthExceeded), errors.Is(err, ErrOrgCycle):
		status = http.StatusConflict
	case errors.Is(err, ErrInvitationGone):
		status = http.StatusGone
	case errors.Is(err, ErrPayloadTooLarge):
		status = http.StatusRequestEntityTooLarge
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// --- Enterprise SSO & SCIM 2.0 HTTP Handlers ---

func (h *HTTPHandler) handleListSSOProviders(w http.ResponseWriter, r *http.Request) {
	providers, err := h.svc.ListSSOProviders(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": providers})
}

func (h *HTTPHandler) handleUpsertSSOProvider(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	var req UpsertSSOProviderRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	p, err := h.svc.UpsertSSOProvider(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *HTTPHandler) handleDeleteSSOProvider(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	if err := h.svc.DeleteSSOProvider(r.Context(), r.PathValue("provider_id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleBeginSSOLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURI string `json:"redirect_uri,omitempty"`
	}
	_ = decodeJSON(r, &req)
	res, err := h.svc.BeginSSOLogin(r.Context(), r.PathValue("provider_id"), req.RedirectURI)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleCompleteSSOLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code       string `json:"code"`
		State      string `json:"state"`
		TTLSeconds int64  `json:"ttl_seconds,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.CompleteSSOLogin(r.Context(), r.PathValue("provider_id"), req.Code, req.State, time.Duration(req.TTLSeconds)*time.Second)
	if err != nil {
		writeError(w, err)
		return
	}
	h.setSessionCookie(w, res.SessionSecret, res.Session.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleListSCIMTokens(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	tokens, err := h.svc.ListSCIMTokens(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (h *HTTPHandler) handleCreateSCIMToken(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		IdPID string `json:"idp_id,omitempty"`
		Name  string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.CreateSCIMToken(r.Context(), req.IdPID, req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *HTTPHandler) handleRevokeSCIMToken(w http.ResponseWriter, r *http.Request) {
	if err := h.requireTenantAdmin(r); err != nil {
		writeError(w, err)
		return
	}
	if err := h.svc.RevokeSCIMToken(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (h *HTTPHandler) authenticateSCIM(r *http.Request) (SCIMToken, error) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) < 7 || !strings.EqualFold(authz[:7], "Bearer ") {
		return SCIMToken{}, ErrUnauthorized
	}
	return h.svc.VerifySCIMToken(r.Context(), strings.TrimSpace(authz[7:]))
}

func (h *HTTPHandler) handleSCIMListUsers(w http.ResponseWriter, r *http.Request) {
	if _, err := h.authenticateSCIM(r); err != nil {
		writeSCIMError(w, err)
		return
	}
	res, err := h.svc.SCIMListUsers(r.Context())
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleSCIMGetUser(w http.ResponseWriter, r *http.Request) {
	if _, err := h.authenticateSCIM(r); err != nil {
		writeSCIMError(w, err)
		return
	}
	u, err := h.svc.SCIMGetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, u)
}

func (h *HTTPHandler) handleSCIMMutateUser(w http.ResponseWriter, r *http.Request) {
	tok, err := h.authenticateSCIM(r)
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes))
		if err != nil {
			writeSCIMError(w, ErrInvalidInput)
			return
		}
	}
	u, err := h.svc.SCIMMutateUser(r.Context(), tok.IdPID, r.Method, r.URL.Path, body)
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	writeSCIMJSON(w, status, u)
}

func (h *HTTPHandler) handleSCIMListGroups(w http.ResponseWriter, r *http.Request) {
	if _, err := h.authenticateSCIM(r); err != nil {
		writeSCIMError(w, err)
		return
	}
	res, err := h.svc.SCIMListGroups(r.Context())
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleSCIMGetGroup(w http.ResponseWriter, r *http.Request) {
	if _, err := h.authenticateSCIM(r); err != nil {
		writeSCIMError(w, err)
		return
	}
	g, err := h.svc.SCIMGetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, g)
}

func (h *HTTPHandler) handleSCIMMutateGroup(w http.ResponseWriter, r *http.Request) {
	tok, err := h.authenticateSCIM(r)
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes))
		if err != nil {
			writeSCIMError(w, ErrInvalidInput)
			return
		}
	}
	g, err := h.svc.SCIMMutateGroup(r.Context(), tok.IdPID, r.Method, r.URL.Path, body)
	if err != nil {
		writeSCIMError(w, err)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	writeSCIMJSON(w, status, g)
}

func (h *HTTPHandler) handleWorkOSDirectoryWebhook(w http.ResponseWriter, r *http.Request) {
	providerID := strings.TrimSpace(r.URL.Query().Get("provider_id"))
	if providerID == "" {
		providerID = strings.TrimSpace(r.Header.Get("X-Stravin-Provider-ID"))
	}
	if providerID == "" {
		writeError(w, fmt.Errorf("%w: provider_id query parameter or X-Stravin-Provider-ID header is required", ErrInvalidInput))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes))
	if err != nil {
		writeError(w, ErrInvalidInput)
		return
	}
	headers := make(map[string]string, len(r.Header))
	for k, vals := range r.Header {
		if len(vals) > 0 {
			headers[k] = vals[0]
		}
	}
	evts, err := h.svc.ProcessWorkOSDirectoryWebhook(r.Context(), providerID, headers, body)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"processed": len(evts)})
}

func writeSCIMJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeSCIMError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrInvalidInput), errors.Is(err, tenant.ErrMissingTenant):
		status = http.StatusBadRequest
	case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrTokenExpired), errors.Is(err, ErrTokenRevoked):
		status = http.StatusUnauthorized
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrPrincipalInactive):
		status = http.StatusForbidden
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrConflict):
		status = http.StatusConflict
	}
	writeSCIMJSON(w, status, map[string]any{
		"schemas": []string{SCIMSchemaError},
		"status":  status,
		"detail":  err.Error(),
	})
}

func writeTextOK(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}
}

// --- User Profile & Organization HTTP Handlers ---

// authenticateCaller resolves an optional authenticated principal from Authorization: Bearer
// (PAT or session secret) or the HttpOnly stravin_session cookie.
// Returns (principal, true, nil) when authenticated, (zero, false, nil) when anonymous,
// or an error when explicit credentials are invalid/expired/revoked.
func (h *HTTPHandler) authenticateCaller(r *http.Request) (Principal, bool, error) {
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		if len(authz) < 7 || !strings.EqualFold(authz[:7], "Bearer ") {
			return Principal{}, false, ErrUnauthorized
		}
		tok := strings.TrimSpace(authz[7:])
		if tok == "" {
			return Principal{}, false, ErrUnauthorized
		}
		if strings.HasPrefix(tok, PATPrefix) {
			_, p, err := h.svc.VerifyPAT(r.Context(), tok, "")
			if err != nil {
				return Principal{}, false, err
			}
			return p, true, nil
		}
		_, p, err := h.svc.VerifySession(r.Context(), tok)
		if err != nil {
			return Principal{}, false, err
		}
		return p, true, nil
	}
	if c, err := r.Cookie(SessionCookie); err == nil && strings.TrimSpace(c.Value) != "" {
		_, p, err := h.svc.VerifySession(r.Context(), c.Value)
		if err != nil {
			return Principal{}, false, err
		}
		return p, true, nil
	}
	return Principal{}, false, nil
}

func (h *HTTPHandler) requireCaller(r *http.Request) (Principal, error) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		return Principal{}, err
	}
	if !ok {
		return Principal{}, ErrUnauthorized
	}
	return caller, nil
}

func (h *HTTPHandler) isTenantAdmin(ctx context.Context, principalID string) (bool, error) {
	allowed, _, err := h.svc.CheckPermission(ctx, principalID, OrgWildcardRepo, RoleAdmin)
	return allowed, err
}

func (h *HTTPHandler) requireTenantAdmin(r *http.Request) error {
	caller, err := h.requireCaller(r)
	if err != nil {
		return err
	}
	allowed, err := h.isTenantAdmin(r.Context(), caller.ID)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

func (h *HTTPHandler) resolveSelfOrAdminPrincipal(r *http.Request, requestedID string) (string, error) {
	caller, err := h.requireCaller(r)
	if err != nil {
		return "", err
	}
	targetID := strings.TrimSpace(requestedID)
	if targetID == "" || targetID == caller.ID {
		return caller.ID, nil
	}
	allowed, err := h.isTenantAdmin(r.Context(), caller.ID)
	if err != nil {
		return "", err
	}
	if !allowed {
		return "", ErrForbidden
	}
	return targetID, nil
}

func minimumRoleForSTSScopes(scopes []string) Role {
	minRole := RoleRead
	for _, s := range scopes {
		switch s {
		case ScopeAdmin:
			return RoleAdmin
		case ScopeGitWrite, ScopeReviewWrite:
			minRole = HigherRole(minRole, RoleWrite)
		case ScopeGitRead, ScopeGitBundleRead, ScopeReviewRead:
			minRole = HigherRole(minRole, RoleRead)
		}
	}
	return minRole
}

func (h *HTTPHandler) handleGetUserProfile(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := h.svc.GetUserProfile(r.Context(), r.PathValue("username"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleUpdateUserProfile(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req UpdateUserProfileRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	view, err := h.svc.UpdateUserProfile(r.Context(), r.PathValue("username"), caller.ID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleGetUserOrgs(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	orgs, err := h.svc.GetUserOrganizations(r.Context(), r.PathValue("username"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"organizations": orgs})
}

func (h *HTTPHandler) handleFollowUser(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	res, err := h.svc.FollowUser(r.Context(), r.PathValue("username"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleUnfollowUser(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	res, err := h.svc.UnfollowUser(r.Context(), r.PathValue("username"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleGetUserContributions(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := h.svc.GetUserContributions(r.Context(), r.PathValue("username"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleRecordContribution(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	if !strings.EqualFold(caller.Username, strings.TrimSpace(r.PathValue("username"))) {
		writeError(w, ErrForbidden)
		return
	}
	var req RecordContributionRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	req.PrincipalID = caller.ID
	if err := h.svc.RecordContribution(r.Context(), req); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleCreateOrg(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req CreateOrganizationRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	// Never trust self-asserted domain verification on public HTTP organization creation.
	req.DomainVerified = false
	view, err := h.svc.CreateOrganization(r.Context(), caller.ID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (h *HTTPHandler) handleGetOrg(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := h.svc.GetOrganization(r.Context(), r.PathValue("org"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleListOrgChildren(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	q := r.URL.Query()
	recursive := strings.EqualFold(strings.TrimSpace(q.Get("recursive")), "true") ||
		strings.EqualFold(strings.TrimSpace(q.Get("include_descendants")), "true")
	var children []OrganizationView
	if recursive {
		children, err = h.svc.ListDescendantOrganizations(r.Context(), r.PathValue("org"), caller.ID)
	} else {
		children, err = h.svc.ListChildOrganizations(r.Context(), r.PathValue("org"), caller.ID)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"organizations": children})
}

func (h *HTTPHandler) handleUpdateOrg(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req UpdateOrganizationRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	// Never trust self-asserted domain verification on public HTTP organization updates.
	if req.DomainVerified != nil && *req.DomainVerified {
		req.DomainVerified = nil
	}
	view, err := h.svc.UpdateOrganization(r.Context(), r.PathValue("org"), caller.ID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleListOrgMembers(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	members, err := h.svc.ListOrganizationMembers(r.Context(), r.PathValue("org"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

func (h *HTTPHandler) handleUpsertOrgMember(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req struct {
		Role       Role                 `json:"role"`
		Visibility MembershipVisibility `json:"visibility"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	m, err := h.svc.UpsertOrgMembership(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("username"), req.Role, req.Visibility)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *HTTPHandler) handleRemoveOrgMember(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	if err := h.svc.RemoveOrgMembership(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("username")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handlePatchOrgMember(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req UpdateOrgMemberRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	m, err := h.svc.UpdateOrgMemberRole(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("username"), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *HTTPHandler) handleDeleteOrg(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req struct {
		ConfirmOrgSlug string `json:"confirm_org_slug"`
		ConfirmOrgPath string `json:"confirm_org_path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	confirm := req.ConfirmOrgSlug
	if confirm == "" {
		confirm = req.ConfirmOrgPath
	}
	if err := h.svc.DeleteOrganization(r.Context(), caller.ID, r.PathValue("org"), confirm); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleCreateOrgInvitation(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req CreateOrgInvitationRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	inv, err := h.svc.CreateOrgInvitation(r.Context(), caller.ID, r.PathValue("org"), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, inv)
}

func (h *HTTPHandler) handleListOrgInvitations(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	invs, err := h.svc.ListOrgInvitations(r.Context(), caller.ID, r.PathValue("org"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": invs})
}

func (h *HTTPHandler) handleRevokeOrgInvitation(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	if err := h.svc.RevokeOrgInvitation(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleAcceptOrgInvitation(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	res, err := h.svc.AcceptOrgInvitation(r.Context(), caller.ID, r.PathValue("token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleListOrgTeams(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	teams, err := h.svc.ListOrganizationTeams(r.Context(), r.PathValue("org"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": teams})
}

func (h *HTTPHandler) handleCreateOrgTeam(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req CreateOrgTeamRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	team, err := h.svc.CreateOrgTeam(r.Context(), caller.ID, r.PathValue("org"), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, team)
}

func (h *HTTPHandler) handleUpdateOrgTeam(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req UpdateOrgTeamRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	team, err := h.svc.UpdateOrgTeam(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team"), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, team)
}

func (h *HTTPHandler) handleDeleteOrgTeam(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	if err := h.svc.DeleteOrgTeam(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleListOrgTeamMembers(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	members, err := h.svc.ListOrgTeamMembers(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

func (h *HTTPHandler) handleAddOrgTeamMember(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req struct {
		Role string `json:"role,omitempty"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, err)
			return
		}
	}
	if err := h.svc.UpsertOrgTeamMember(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team"), r.PathValue("username"), req.Role); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleRemoveOrgTeamMember(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	if err := h.svc.RemoveOrgTeamMember(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team"), r.PathValue("username")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleMoveOrg(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req MoveOrganizationRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	view, err := h.svc.MoveOrganization(r.Context(), caller.ID, r.PathValue("org"), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleResolveOrgPath(w http.ResponseWriter, r *http.Request) {
	caller, _, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.ResolveOrganizationPath(r.Context(), r.URL.Query().Get("path"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleAddTeamRoleBinding(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	var req CreateTeamRoleBindingRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	b, err := h.svc.AddTeamRoleBinding(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team"), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, b)
}

func (h *HTTPHandler) handleListTeamRoleBindings(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	bindings, err := h.svc.ListTeamRoleBindings(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": bindings})
}

func (h *HTTPHandler) handleDeleteTeamRoleBinding(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	if err := h.svc.DeleteTeamRoleBinding(r.Context(), caller.ID, r.PathValue("org"), r.PathValue("team"), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) handleGetPermissionProvenance(w http.ResponseWriter, r *http.Request) {
	caller, err := h.requireCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	principalID := strings.TrimSpace(r.URL.Query().Get("principal_id"))
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if principalID == "" || target == "" {
		writeError(w, fmt.Errorf("%w: principal_id and target are required", ErrInvalidInput))
		return
	}
	requiredRole := RoleAdmin
	if principalID == caller.ID {
		requiredRole = RoleRead
	}
	allowed, _, err := h.svc.CheckPermission(r.Context(), caller.ID, target, requiredRole)
	if err != nil {
		writeError(w, err)
		return
	}
	if !allowed {
		writeError(w, ErrForbidden)
		return
	}
	prov, err := h.svc.GetPermissionProvenance(r.Context(), principalID, target)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prov)
}

func (h *HTTPHandler) handlePublicDirectory(w http.ResponseWriter, r *http.Request) {
	limit := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	dir, err := h.svc.GetPublicDirectory(r.Context(), limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dir)
}

// --- Avatar Serving, Upload & Delete HTTP Handlers ---

const maxAvatarMultipartOverheadBytes = 64 << 10

func (h *HTTPHandler) handleGetUserAvatar(w http.ResponseWriter, r *http.Request) {
	asset, err := h.svc.GetUserAvatar(r.Context(), r.PathValue("username"))
	if err != nil {
		writeError(w, err)
		return
	}
	WriteAvatarResponse(w, r, asset)
}

func (h *HTTPHandler) handleGetOrgAvatar(w http.ResponseWriter, r *http.Request) {
	asset, err := h.svc.GetOrgAvatar(r.Context(), r.PathValue("org"))
	if err != nil {
		writeError(w, err)
		return
	}
	WriteAvatarResponse(w, r, asset)
}

func (h *HTTPHandler) handleUploadUserAvatar(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	payload, err := readAvatarUploadPayload(w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := h.svc.UploadUserAvatar(r.Context(), r.PathValue("username"), caller.ID, payload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleDeleteUserAvatar(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	view, err := h.svc.DeleteUserAvatar(r.Context(), r.PathValue("username"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleUploadOrgAvatar(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	payload, err := readAvatarUploadPayload(w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := h.svc.UploadOrgAvatar(r.Context(), r.PathValue("org"), caller.ID, payload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *HTTPHandler) handleDeleteOrgAvatar(w http.ResponseWriter, r *http.Request) {
	caller, ok, err := h.authenticateCaller(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, ErrUnauthorized)
		return
	}
	view, err := h.svc.DeleteOrgAvatar(r.Context(), r.PathValue("org"), caller.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func readAvatarUploadPayload(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, fmt.Errorf("%w: avatar image payload is required", ErrInvalidInput)
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, MaxAvatarUploadBytes+maxAvatarMultipartOverheadBytes)
		mr, err := r.MultipartReader()
		if err != nil {
			return nil, fmt.Errorf("%w: invalid multipart avatar upload", ErrInvalidInput)
		}
		for {
			part, nextErr := mr.NextPart()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			if nextErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(nextErr, &maxErr) {
					return nil, fmt.Errorf("%w: avatar image exceeds 1 MiB limit", ErrPayloadTooLarge)
				}
				return nil, fmt.Errorf("%w: invalid multipart avatar upload", ErrInvalidInput)
			}
			name := part.FormName()
			if name != "file" && name != "avatar" {
				_ = part.Close()
				continue
			}
			data, readErr := io.ReadAll(io.LimitReader(part, MaxAvatarUploadBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					return nil, fmt.Errorf("%w: avatar image exceeds 1 MiB limit", ErrPayloadTooLarge)
				}
				return nil, fmt.Errorf("%w: failed to read avatar upload", ErrInvalidInput)
			}
			if len(data) > MaxAvatarUploadBytes {
				return nil, fmt.Errorf("%w: avatar image exceeds 1 MiB limit", ErrPayloadTooLarge)
			}
			return data, nil
		}
		return nil, fmt.Errorf("%w: multipart upload requires a 'file' or 'avatar' field", ErrInvalidInput)
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxAvatarUploadBytes)
	data, err := io.ReadAll(io.LimitReader(r.Body, MaxAvatarUploadBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, fmt.Errorf("%w: avatar image exceeds 1 MiB limit", ErrPayloadTooLarge)
		}
		return nil, fmt.Errorf("%w: failed to read avatar upload", ErrInvalidInput)
	}
	if len(data) > MaxAvatarUploadBytes {
		return nil, fmt.Errorf("%w: avatar image exceeds 1 MiB limit", ErrPayloadTooLarge)
	}
	return data, nil
}
