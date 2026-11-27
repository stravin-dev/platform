package notify

import (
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
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/tenant"
)

const maxRequestBodyBytes = 1 << 20 // 1 MiB

// Handler exposes stravin-notify HTTP and live SSE endpoints with mandatory tenant isolation.
type Handler struct {
	svc        *Service
	reqCounter metric.Int64Counter
}

// NewHandler wires HTTP routes for stravin-notify.
func NewHandler(svc *Service) http.Handler {
	meter := otel.Meter("stravin-notify")
	counter, _ := meter.Int64Counter(
		"stravin.notify.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-notify"),
	)
	h := &Handler{
		svc:        svc,
		reqCounter: counter,
	}

	api := http.NewServeMux()
	api.HandleFunc("GET /v1/notify/preferences", h.handleGetPreferences)
	api.HandleFunc("PUT /v1/notify/preferences", h.handleUpdatePreferences)

	api.HandleFunc("GET /v1/notify/inbox", h.handleListInbox)
	api.HandleFunc("POST /v1/notify/inbox/mark-all-read", h.handleMarkAllRead)
	api.HandleFunc("POST /v1/notify/inbox/{id}/read", h.handleMarkInboxRead)
	api.HandleFunc("POST /v1/notify/inbox/{id}/archive", h.handleArchiveInbox)

	api.HandleFunc("GET /v1/notify/stream", h.handleSSEStream)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "stravin-notify",
		})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ready",
			"service": "stravin-notify",
		})
	})
	root.Handle("/v1/", h.otelMiddleware(tenant.HTTPMiddleware(api)))
	return root
}

func (h *Handler) otelMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("stravin-notify")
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

func principalFromRequest(r *http.Request) (string, error) {
	p := strings.TrimSpace(r.Header.Get(PrincipalHeaderName))
	if p == "" {
		return "", ErrMissingPrincipal
	}
	return p, nil
}

func (h *Handler) handleGetPreferences(w http.ResponseWriter, r *http.Request) {
	principalID, err := principalFromRequest(r)
	if err != nil {
		writeError(w, err)
		return
	}
	prefs, err := h.svc.GetPreferences(r.Context(), principalID, r.URL.Query().Get("repo_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}

func (h *Handler) handleUpdatePreferences(w http.ResponseWriter, r *http.Request) {
	principalID, err := principalFromRequest(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var in Preferences
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	updated, err := h.svc.UpdatePreferences(r.Context(), principalID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) handleListInbox(w http.ResponseWriter, r *http.Request) {
	principalID, err := principalFromRequest(r)
	if err != nil {
		writeError(w, err)
		return
	}
	stateFilter := InboxItemState(r.URL.Query().Get("state"))
	limit := parseLimit(r.URL.Query().Get("limit"), 50)
	items, unread, err := h.svc.ListInbox(r.Context(), principalID, stateFilter, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":        items,
		"unread_count": unread,
	})
}

func (h *Handler) handleMarkInboxRead(w http.ResponseWriter, r *http.Request) {
	principalID, err := principalFromRequest(r)
	if err != nil {
		writeError(w, err)
		return
	}
	item, err := h.svc.MarkInboxRead(r.Context(), principalID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) handleMarkAllRead(w http.ResponseWriter, r *http.Request) {
	principalID, err := principalFromRequest(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		BeforeTimestamp time.Time `json:"before_timestamp"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = decodeJSON(r, &req)
	}
	count, err := h.svc.MarkAllInboxRead(r.Context(), principalID, req.BeforeTimestamp)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"updated_count": count})
}

func (h *Handler) handleArchiveInbox(w http.ResponseWriter, r *http.Request) {
	principalID, err := principalFromRequest(r)
	if err != nil {
		writeError(w, err)
		return
	}
	item, err := h.svc.ArchiveInboxItem(r.Context(), principalID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) handleSSEStream(w http.ResponseWriter, r *http.Request) {
	tenantID, err := tenant.FromContext(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	principalID, err := principalFromRequest(r)
	if err != nil {
		writeError(w, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, fmt.Errorf("%w: streaming unsupported", ErrInvalidArgument))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch, unsubscribe := h.svc.Hub().Subscribe(tenantID, principalID)
	defer unsubscribe()

	// Emit initial connected event so clients immediately observe stream readiness.
	connectedPayload, _ := json.Marshal(map[string]string{
		"tenant_id":    tenantID,
		"principal_id": principalID,
	})
	_, _ = w.Write([]byte("event: connected\ndata: "))
	_, _ = w.Write(connectedPayload)
	_, _ = w.Write([]byte("\n\n"))
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-ch:
			if !open {
				return // Principal revoked or hub shut down.
			}
			if ev.ID != "" {
				_, _ = fmt.Fprintf(w, "id: %s\n", ev.ID)
			}
			if ev.Event != "" {
				_, _ = fmt.Fprintf(w, "event: %s\n", ev.Event)
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", string(ev.Data))
			flusher.Flush()
		}
	}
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
	case errors.Is(err, ErrInvalidArgument), errors.Is(err, ErrMissingPrincipal), errors.Is(err, tenant.ErrMissingTenant):
		code = http.StatusBadRequest
	case errors.Is(err, ErrTenantMismatch):
		code = http.StatusForbidden
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
