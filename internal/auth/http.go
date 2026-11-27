package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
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

	// Coarse RBAC
	api.HandleFunc("PUT /v1/auth/rbac/bindings", h.handleSetRoleBinding)
	api.HandleFunc("DELETE /v1/auth/rbac/bindings", h.handleDeleteRoleBinding)
	api.HandleFunc("POST /v1/auth/rbac/check", h.handleCheckPermission)
	api.HandleFunc("POST /v1/auth/rbac/filter", h.handleFilterPrincipals)

	root.Handle("/v1/auth/", tenant.HTTPMiddleware(api))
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
		"session":   sess,
		"principal": p,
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
	res, err := h.svc.BeginPasskeyRegistration(r.Context(), req.PrincipalID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Challenge string `json:"challenge"`
		RegistrationPayload
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	cred, err := h.svc.FinishPasskeyRegistration(r.Context(), req.Challenge, req.RegistrationPayload)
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
	key, err := h.svc.RegisterSSHKey(r.Context(), req.PrincipalID, req.Title, req.PublicKeyMaterial, req.SigningEnabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, key)
}

func (h *HTTPHandler) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.svc.ListSSHKeys(r.Context(), r.URL.Query().Get("principal_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (h *HTTPHandler) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteSSHKey(r.Context(), r.PathValue("id")); err != nil {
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

func (h *HTTPHandler) handleRegisterGPGKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrincipalID string `json:"principal_id"`
		ArmoredKey  string `json:"armored_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	key, err := h.svc.RegisterGPGKey(r.Context(), req.PrincipalID, req.ArmoredKey)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, key)
}

func (h *HTTPHandler) handleListGPGKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.svc.ListGPGKeys(r.Context(), r.URL.Query().Get("principal_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (h *HTTPHandler) handleDeleteGPGKey(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteGPGKey(r.Context(), r.PathValue("id")); err != nil {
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
	res, err := h.svc.CreatePAT(r.Context(), req.PrincipalID, req.Name, req.Scopes, req.ExpiresAt)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *HTTPHandler) handleListPATs(w http.ResponseWriter, r *http.Request) {
	pats, err := h.svc.ListPATs(r.Context(), r.URL.Query().Get("principal_id"))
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
	if err := h.svc.RevokePAT(r.Context(), r.PathValue("id")); err != nil {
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
	minted, err := h.svc.ExchangeToken(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, minted)
}

func (h *HTTPHandler) handleRevokeJTI(w http.ResponseWriter, r *http.Request) {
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
	kid, err := h.svc.RotateJWKS(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"kid": kid})
}

func (h *HTTPHandler) handleSetRoleBinding(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeTextOK(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}
}
