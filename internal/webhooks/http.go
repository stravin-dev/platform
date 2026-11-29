package webhooks

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

const maxRequestBodyBytes = 1 << 20 // 1 MiB

// HandlerOption customizes a webhooks HTTP Handler.
type HandlerOption func(*Handler)

// WithRBACChecker wires a stravin-auth RBAC checker for defense-in-depth repo admin authorization.
func WithRBACChecker(checker rbac.Checker) HandlerOption {
	return func(h *Handler) {
		h.rbac = checker
	}
}

// Handler exposes stravin-webhooks HTTP APIs with mandatory tenant.HTTPMiddleware and OTel tracing.
type Handler struct {
	svc        *Service
	rbac       rbac.Checker
	reqCounter metric.Int64Counter
}

// NewHandler wires HTTP routes for stravin-webhooks.
func NewHandler(svc *Service, opts ...HandlerOption) http.Handler {
	meter := otel.Meter("stravin-webhooks")
	counter, _ := meter.Int64Counter(
		"stravin.webhooks.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-webhooks"),
	)
	h := &Handler{
		svc:        svc,
		reqCounter: counter,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}

	api := http.NewServeMux()
	api.HandleFunc("POST /v1/webhooks/endpoints", h.handleCreateEndpoint)
	api.HandleFunc("GET /v1/webhooks/endpoints", h.handleListEndpoints)
	api.HandleFunc("GET /v1/webhooks/endpoints/{id}", h.handleGetEndpoint)
	api.HandleFunc("PATCH /v1/webhooks/endpoints/{id}", h.handleUpdateEndpoint)
	api.HandleFunc("DELETE /v1/webhooks/endpoints/{id}", h.handleDeleteEndpoint)
	api.HandleFunc("POST /v1/webhooks/endpoints/{id}/ping", h.handlePingEndpoint)
	api.HandleFunc("GET /v1/webhooks/endpoints/{id}/deliveries", h.handleListDeliveries)

	api.HandleFunc("GET /v1/webhooks/dlq", h.handleListDLQ)
	api.HandleFunc("GET /v1/webhooks/dlq/{id}", h.handleGetDLQ)
	api.HandleFunc("POST /v1/webhooks/dlq/{id}/replay", h.handleReplayDLQ)
	api.HandleFunc("POST /v1/webhooks/deliveries/{id}/replay", h.handleReplayDLQ)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "stravin-webhooks",
		})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ready",
			"service": "stravin-webhooks",
		})
	})
	root.Handle("/v1/", h.otelMiddleware(tenant.HTTPMiddleware(api)))
	return root
}

func (h *Handler) otelMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("stravin-webhooks")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(ctx, r.Method+" "+r.URL.Path)
		defer span.End()

		if h.reqCounter != nil {
			h.reqCounter.Add(ctx, 1, metric.WithAttributes(
				attribute.String("http.method", r.Method),
			))
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *Handler) enforceRepoAdmin(w http.ResponseWriter, r *http.Request, repoID string) bool {
	if h.rbac == nil {
		return true
	}
	target := repoID
	if target == "" {
		target = rbac.OrgWildcardRepo
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, target, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return false
	}
	return true
}

func (h *Handler) enforceEndpointAdmin(w http.ResponseWriter, r *http.Request, endpointID string) bool {
	if h.rbac == nil {
		return true
	}
	ep, err := h.svc.GetEndpoint(r.Context(), endpointID)
	if err != nil {
		writeError(w, err)
		return false
	}
	return h.enforceRepoAdmin(w, r, ep.RepoID)
}

func (h *Handler) handleCreateEndpoint(w http.ResponseWriter, r *http.Request) {
	var in CreateEndpointInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if !h.enforceRepoAdmin(w, r, in.RepoID) {
		return
	}
	res, err := h.svc.CreateEndpoint(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) handleListEndpoints(w http.ResponseWriter, r *http.Request) {
	repoID := r.URL.Query().Get("repo_id")
	if !h.enforceRepoAdmin(w, r, repoID) {
		return
	}
	endpoints, err := h.svc.ListEndpoints(r.Context(), repoID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"endpoints": endpoints})
}

func (h *Handler) handleGetEndpoint(w http.ResponseWriter, r *http.Request) {
	ep, err := h.svc.GetEndpoint(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !h.enforceRepoAdmin(w, r, ep.RepoID) {
		return
	}
	writeJSON(w, http.StatusOK, ep)
}

func (h *Handler) handleUpdateEndpoint(w http.ResponseWriter, r *http.Request) {
	endpointID := r.PathValue("id")
	if !h.enforceEndpointAdmin(w, r, endpointID) {
		return
	}
	var in UpdateEndpointInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.EndpointID = endpointID
	res, err := h.svc.UpdateEndpoint(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDeleteEndpoint(w http.ResponseWriter, r *http.Request) {
	endpointID := r.PathValue("id")
	if !h.enforceEndpointAdmin(w, r, endpointID) {
		return
	}
	if err := h.svc.DeleteEndpoint(r.Context(), endpointID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (h *Handler) handlePingEndpoint(w http.ResponseWriter, r *http.Request) {
	endpointID := r.PathValue("id")
	if !h.enforceEndpointAdmin(w, r, endpointID) {
		return
	}
	delivery, err := h.svc.PingEndpoint(r.Context(), endpointID)
	if err != nil {
		if delivery.ID != "" {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"delivery": delivery,
				"error":    err.Error(),
			})
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, delivery)
}

func (h *Handler) handleListDeliveries(w http.ResponseWriter, r *http.Request) {
	endpointID := r.PathValue("id")
	if !h.enforceEndpointAdmin(w, r, endpointID) {
		return
	}
	statusFilter := DeliveryStatus(r.URL.Query().Get("status"))
	limit := parseLimit(r.URL.Query().Get("limit"), 50)
	deliveries, err := h.svc.ListDeliveries(r.Context(), endpointID, statusFilter, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": deliveries})
}

type dlqEntryResponse struct {
	DLQEntry
	RepoID string `json:"repo_id"`
}

func (h *Handler) authorizeDLQEntry(w http.ResponseWriter, r *http.Request, dlqOrDeliveryID string) (DLQEntry, Endpoint, bool) {
	entry, err := h.svc.GetDLQEntry(r.Context(), dlqOrDeliveryID)
	if err != nil {
		writeError(w, err)
		return DLQEntry{}, Endpoint{}, false
	}
	ep, err := h.svc.GetEndpoint(r.Context(), entry.EndpointID)
	if err != nil {
		writeError(w, err)
		return DLQEntry{}, Endpoint{}, false
	}
	if !h.enforceRepoAdmin(w, r, ep.RepoID) {
		return DLQEntry{}, Endpoint{}, false
	}
	if reqRepoID := strings.TrimSpace(r.URL.Query().Get("repo_id")); reqRepoID != "" && reqRepoID != rbac.OrgWildcardRepo && ep.RepoID != reqRepoID {
		writeError(w, ErrNotFound)
		return DLQEntry{}, Endpoint{}, false
	}
	return entry, ep, true
}

func (h *Handler) handleGetDLQ(w http.ResponseWriter, r *http.Request) {
	entry, ep, ok := h.authorizeDLQEntry(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, dlqEntryResponse{
		DLQEntry: entry,
		RepoID:   ep.RepoID,
	})
}

func (h *Handler) handleListDLQ(w http.ResponseWriter, r *http.Request) {
	endpointID := strings.TrimSpace(r.URL.Query().Get("endpoint_id"))
	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	if endpointID != "" {
		ep, err := h.svc.GetEndpoint(r.Context(), endpointID)
		if err != nil {
			writeError(w, err)
			return
		}
		if !h.enforceRepoAdmin(w, r, ep.RepoID) {
			return
		}
		if repoID != "" && repoID != rbac.OrgWildcardRepo && ep.RepoID != repoID {
			writeError(w, ErrNotFound)
			return
		}
		repoID = strings.TrimSpace(ep.RepoID)
		if repoID == "" {
			repoID = rbac.OrgWildcardRepo
		}
	} else {
		if repoID == "" {
			repoID = rbac.OrgWildcardRepo
		}
		if !h.enforceRepoAdmin(w, r, repoID) {
			return
		}
	}
	limit := parseLimit(r.URL.Query().Get("limit"), 50)
	entries, err := h.svc.ListDLQEntries(r.Context(), repoID, endpointID, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (h *Handler) handleReplayDLQ(w http.ResponseWriter, r *http.Request) {
	dlqID := r.PathValue("id")
	if _, _, ok := h.authorizeDLQEntry(w, r, dlqID); !ok {
		return
	}
	delivery, err := h.svc.ReplayDLQ(r.Context(), dlqID)
	if err != nil {
		if delivery.ID != "" {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"delivery": delivery,
				"error":    err.Error(),
			})
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, delivery)
}

func parseLimit(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	if v > 500 {
		return 500
	}
	return v
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return ErrInvalidArgument
	}
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxRequestBodyBytes))
	if err := dec.Decode(dst); err != nil {
		return errors.Join(ErrInvalidArgument, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrInvalidArgument), errors.Is(err, tenant.ErrMissingTenant),
		errors.Is(err, ErrInsecureScheme), errors.Is(err, ErrSSRFBlocked):
		code = http.StatusBadRequest
	case errors.Is(err, ErrTenantMismatch):
		code = http.StatusForbidden
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
