package webhooks

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/tenant"
)

const maxRequestBodyBytes = 1 << 20 // 1 MiB

// Handler exposes stravin-webhooks HTTP APIs with mandatory tenant.HTTPMiddleware and OTel tracing.
type Handler struct {
	svc        *Service
	reqCounter metric.Int64Counter
}

// NewHandler wires HTTP routes for stravin-webhooks.
func NewHandler(svc *Service) http.Handler {
	meter := otel.Meter("stravin-webhooks")
	counter, _ := meter.Int64Counter(
		"stravin.webhooks.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-webhooks"),
	)
	h := &Handler{
		svc:        svc,
		reqCounter: counter,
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

func (h *Handler) handleCreateEndpoint(w http.ResponseWriter, r *http.Request) {
	var in CreateEndpointInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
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
	writeJSON(w, http.StatusOK, ep)
}

func (h *Handler) handleUpdateEndpoint(w http.ResponseWriter, r *http.Request) {
	var in UpdateEndpointInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.EndpointID = r.PathValue("id")
	res, err := h.svc.UpdateEndpoint(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDeleteEndpoint(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteEndpoint(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (h *Handler) handlePingEndpoint(w http.ResponseWriter, r *http.Request) {
	delivery, err := h.svc.PingEndpoint(r.Context(), r.PathValue("id"))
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
	statusFilter := DeliveryStatus(r.URL.Query().Get("status"))
	limit := parseLimit(r.URL.Query().Get("limit"), 50)
	deliveries, err := h.svc.ListDeliveries(r.Context(), r.PathValue("id"), statusFilter, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": deliveries})
}

func (h *Handler) handleListDLQ(w http.ResponseWriter, r *http.Request) {
	endpointID := r.URL.Query().Get("endpoint_id")
	limit := parseLimit(r.URL.Query().Get("limit"), 50)
	entries, err := h.svc.ListDLQEntries(r.Context(), endpointID, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (h *Handler) handleReplayDLQ(w http.ResponseWriter, r *http.Request) {
	delivery, err := h.svc.ReplayDLQ(r.Context(), r.PathValue("id"))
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
