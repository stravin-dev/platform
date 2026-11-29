package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// HandlerOption customizes an index HTTP Handler.
type HandlerOption func(*Handler)

// WithRBACChecker wires a stravin-auth RBAC checker for defense-in-depth repo authorization.
func WithRBACChecker(checker rbac.Checker) HandlerOption {
	return func(h *Handler) {
		h.rbac = checker
	}
}

// ErrorEnvelope is the canonical platform error response payload.
type ErrorEnvelope struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	TraceID   string `json:"trace_id,omitempty"`
}

// Handler exposes stravin-index's HTTP API with mandatory pkg/tenant.HTTPMiddleware isolation.
type Handler struct {
	engine     *Engine
	rbac       rbac.Checker
	reqCounter metric.Int64Counter
}

// NewHandler wires all stravin-index HTTP routes.
func NewHandler(engine *Engine, opts ...HandlerOption) http.Handler {
	meter := otel.Meter("stravin-index")
	counter, _ := meter.Int64Counter(
		"stravin.index.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-index"),
	)
	h := &Handler{
		engine:     engine,
		reqCounter: counter,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}

	tenanted := http.NewServeMux()
	tenanted.HandleFunc("POST /v1/index/repos/{repo}/reindex", h.handleReindex)
	tenanted.HandleFunc("GET /v1/index/repos/{repo}/status", h.handleStatus)
	tenanted.HandleFunc("GET /v1/index/search", h.handleSearch)
	tenanted.HandleFunc("GET /v1/index/hover", h.handleHover)
	tenanted.HandleFunc("GET /v1/index/definition", h.handleDefinition)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "stravin-index"})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "service": "stravin-index"})
	})
	root.Handle("/v1/", h.otelMiddleware(tenant.HTTPMiddleware(tenanted)))
	return root
}

func (h *Handler) otelMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("stravin-index")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(ctx, r.Method+" "+r.URL.Path)
		defer span.End()

		if h.reqCounter != nil {
			h.reqCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("http.method", r.Method)))
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *Handler) handleReindex(w http.ResponseWriter, r *http.Request) {
	var req ReindexRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, fmt.Errorf("%w: invalid json body: %w", ErrInvalidArgument, err))
		return
	}
	if repo := strings.TrimSpace(r.PathValue("repo")); repo != "" {
		req.RepoID = repo
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, req.RepoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	status, err := h.engine.Reindex(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.PathValue("repo"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repo, rbac.RoleRead); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	refName := strings.TrimSpace(r.URL.Query().Get("ref"))
	status, err := h.engine.GetStatus(r.Context(), repo, refName)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var repoIDs []string
	for _, raw := range q["repo_id"] {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				repoIDs = append(repoIDs, trimmed)
			}
		}
	}
	if h.rbac != nil {
		for _, rid := range repoIDs {
			if status, msg, ok := rbac.EnforceRequest(r, h.rbac, rid, rbac.RoleRead); !ok {
				writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
				return
			}
		}
	}
	limit := 0
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 0 {
			writeError(w, r, fmt.Errorf("%w: invalid limit", ErrInvalidArgument))
			return
		}
		limit = n
	}

	req := SearchRequest{
		Query:         q.Get("q"),
		RepoIDs:       repoIDs,
		RefName:       q.Get("ref"),
		PathGlob:      q.Get("path_glob"),
		Language:      q.Get("language"),
		CaseSensitive: parseBoolQuery(q.Get("case_sensitive")),
		Regex:         parseBoolQuery(q.Get("regex")),
		Limit:         limit,
	}
	res, err := h.engine.Search(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if h.rbac != nil {
		tenantID, _ := tenant.FromContext(r.Context())
		actorID := rbac.ActorFromRequest(r)
		if actorID == "" {
			writeJSON(w, http.StatusUnauthorized, ErrorEnvelope{Code: "UNAUTHENTICATED", Message: "authentication required"})
			return
		}
		allowedCache := make(map[string]bool)
		filtered := make([]CodeSearchHit, 0, len(res.Hits))
		for _, hit := range res.Hits {
			allowed, cached := allowedCache[hit.RepoID]
			if !cached {
				ok, checkErr := h.rbac.CheckPermission(r.Context(), tenantID, actorID, hit.RepoID, rbac.RoleRead)
				allowed = checkErr == nil && ok
				allowedCache[hit.RepoID] = allowed
			}
			if allowed {
				filtered = append(filtered, hit)
			}
		}
		res.Hits = filtered
		res.TotalMatchCount = len(filtered)
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleHover(w http.ResponseWriter, r *http.Request) {
	req, err := parseSymbolPositionQuery(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, req.RepoID, rbac.RoleRead); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	res, err := h.engine.Hover(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDefinition(w http.ResponseWriter, r *http.Request) {
	req, err := parseSymbolPositionQuery(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, req.RepoID, rbac.RoleRead); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	res, err := h.engine.GotoDefinition(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func parseSymbolPositionQuery(r *http.Request) (SymbolPositionRequest, error) {
	q := r.URL.Query()
	var line, col uint64
	if rawLine := strings.TrimSpace(q.Get("line")); rawLine != "" {
		v, err := strconv.ParseUint(rawLine, 10, 32)
		if err != nil {
			return SymbolPositionRequest{}, fmt.Errorf("%w: invalid line", ErrInvalidArgument)
		}
		line = v
	}
	if rawCol := strings.TrimSpace(q.Get("col")); rawCol != "" {
		v, err := strconv.ParseUint(rawCol, 10, 32)
		if err != nil {
			return SymbolPositionRequest{}, fmt.Errorf("%w: invalid col", ErrInvalidArgument)
		}
		col = v
	}
	return SymbolPositionRequest{
		RepoID:            strings.TrimSpace(q.Get("repo_id")),
		RefName:           strings.TrimSpace(q.Get("ref")),
		CommitOID:         strings.TrimSpace(q.Get("commit_oid")),
		FallbackCommitOID: strings.TrimSpace(q.Get("fallback_commit_oid")),
		Path:              strings.TrimSpace(q.Get("path")),
		Line:              uint32(line),
		Col:               uint32(col),
		Symbol:            strings.TrimSpace(q.Get("symbol")),
	}, nil
}

func parseBoolQuery(v string) bool {
	b, _ := strconv.ParseBool(strings.TrimSpace(v))
	return b
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	code := "INTERNAL_ERROR"
	switch {
	case errors.Is(err, ErrInvalidArgument):
		status = http.StatusBadRequest
		code = "INVALID_ARGUMENT"
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
		code = "NOT_FOUND"
	case errors.Is(err, ErrPermissionDenied):
		status = http.StatusForbidden
		code = "PERMISSION_DENIED"
	}
	var traceID string
	if sc := trace.SpanFromContext(r.Context()).SpanContext(); sc.IsValid() {
		traceID = sc.TraceID().String()
	}
	writeJSON(w, status, ErrorEnvelope{
		Code:    code,
		Message: err.Error(),
		TraceID: traceID,
	})
}
