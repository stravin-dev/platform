package web

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

const (
	defaultTelemetryUpstreamTimeout = 5 * time.Second
	maxTelemetryUpstreamRespBytes   = 4 << 10
)

func (h *Handler) handleTelemetryTraces(w http.ResponseWriter, r *http.Request) {
	if !h.isAllowedTelemetryOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "telemetry: origin not allowed")
		return
	}

	mediaType, ok := parseAllowedTelemetryContentType(r.Header.Get("Content-Type"))
	if !ok {
		writeJSONError(w, http.StatusUnsupportedMediaType, "telemetry: unsupported content type")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxTelemetryBodyBytes)
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "telemetry: payload too large")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "telemetry: invalid request body")
		return
	}

	if h.otlpTracesUpstream == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	upReq, err := http.NewRequestWithContext(
		r.Context(),
		http.MethodPost,
		h.otlpTracesUpstream.String(),
		bytes.NewReader(payload),
	)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "telemetry: upstream unavailable")
		return
	}
	upReq.Header.Set("Content-Type", mediaType)

	resp, err := h.telemetryClient.Do(upReq) //nolint:gosec // upstream URL is operator-configured and validated at startup
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "telemetry: upstream unavailable")
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxTelemetryUpstreamRespBytes))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		writeJSONError(w, http.StatusBadGateway, "telemetry: upstream unavailable")
		return
	}

	if mediaType == "application/json" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write([]byte("{}"))
		return
	}
	w.WriteHeader(resp.StatusCode)
}

func (h *Handler) isAllowedTelemetryOrigin(r *http.Request) bool {
	if rawOrigin := strings.TrimSpace(r.Header.Get("Origin")); rawOrigin != "" {
		norm := parseOrigin(rawOrigin)
		return norm != "" && h.allowedOrigins[norm]
	}
	if rawReferer := strings.TrimSpace(r.Header.Get("Referer")); rawReferer != "" {
		norm := parseOrigin(rawReferer)
		return norm != "" && h.allowedOrigins[norm]
	}
	return true
}

func parseAllowedTelemetryContentType(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(mediaType) {
	case "application/json", "application/x-protobuf":
		return strings.ToLower(mediaType), true
	default:
		return "", false
	}
}
