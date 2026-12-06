package gate

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// HandlerOption customizes a gate HTTP Handler.
type HandlerOption func(*Handler)

// WithRBACChecker wires a stravin-auth RBAC checker for defense-in-depth repo authorization.
func WithRBACChecker(checker rbac.Checker) HandlerOption {
	return func(h *Handler) {
		h.rbac = checker
	}
}

// Handler exposes stravin-gate HTTP API endpoints with mandatory tenant.HTTPMiddleware and OTel tracing.
type Handler struct {
	svc        *Service
	rbac       rbac.Checker
	scopeAuth  ScopeAuthorizer
	auditAuth  AuditViewAuthorizer
	reqCounter metric.Int64Counter
}

// NewHandler creates an HTTP handler wired to svc.
func NewHandler(svc *Service, opts ...HandlerOption) http.Handler {
	meter := otel.Meter("stravin-gate")
	counter, _ := meter.Int64Counter(
		"stravin.gate.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-gate"),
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
	api.HandleFunc("PUT /v1/repos/{repo_id}/policies", h.handleSetBranchPolicy)
	api.HandleFunc("GET /v1/repos/{repo_id}/policies", h.handleListBranchPolicies)
	api.HandleFunc("GET /v1/repos/{repo_id}/policies/{branch_pattern}", h.handleGetBranchPolicy)
	api.HandleFunc("POST /v1/policies/evaluate", h.handleEvaluatePolicy)
	api.HandleFunc("POST /v1/merges", h.handleExecuteMerge)

	api.HandleFunc("POST /v1/queues/entries", h.handleEnqueuePR)
	api.HandleFunc("GET /v1/repos/{repo_id}/queues/{target_branch}", h.handleGetQueue)
	api.HandleFunc("POST /v1/repos/{repo_id}/queues/{target_branch}/resume", h.handleResumeQueue)
	api.HandleFunc("GET /v1/queues/entries/{queue_entry_id}", h.handleGetQueueEntry)
	api.HandleFunc("DELETE /v1/queues/entries/{queue_entry_id}", h.handleEvictEntry)

	api.HandleFunc("GET /v1/batches/{batch_id}", h.handleGetSpeculativeBatch)
	api.HandleFunc("POST /v1/verdicts", h.handleRecordVerdict)

	h.registerRulesetRoutes(api)
	h.registerRuleInsightsRoutes(api)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "stravin-gate",
		})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ready",
			"service": "stravin-gate",
		})
	})
	root.HandleFunc("GET /.well-known/jwks.json", h.handleJWKS)
	root.HandleFunc("GET /v1/jwks.json", h.handleJWKS)
	root.Handle("/v1/", h.otelMiddleware(tenant.HTTPMiddleware(api)))
	return root
}

func (h *Handler) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	if h.svc == nil || h.svc.JWKS() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "JWKS unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, h.svc.JWKS().Document())
}

func (h *Handler) otelMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("stravin-gate")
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

func (h *Handler) handleSetBranchPolicy(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	var in SetBranchPolicyInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.RepoID = repoID
	policy, err := h.svc.SetBranchPolicy(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (h *Handler) handleListBranchPolicies(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	policies, err := h.svc.ListBranchPolicies(r.Context(), repoID)
	if err != nil {
		writeError(w, err)
		return
	}
	if policies == nil {
		policies = []*BranchPolicy{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": policies})
}

func (h *Handler) handleGetBranchPolicy(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	policy, err := h.svc.GetBranchPolicy(r.Context(), repoID, r.PathValue("branch_pattern"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (h *Handler) handleEvaluatePolicy(w http.ResponseWriter, r *http.Request) {
	var raw struct {
		EvaluatePolicyInput
		PullRequestID  string `json:"pr_id"`
		TargetRef      string `json:"target_ref"`
		BaseOID        string `json:"base_oid"`
		HeadOID        string `json:"head_oid"`
		ReviewStateRev int64  `json:"review_state_rev"`
		MergeMethod    string `json:"merge_method"`
		ViewerID       string `json:"viewer_id"`
		IsQueueLand    bool   `json:"is_queue_land"`
	}
	if err := decodeJSON(r, &raw); err != nil {
		writeError(w, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, raw.RepoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	if strings.TrimSpace(raw.PullRequestID) != "" {
		targetRef := strings.TrimSpace(raw.TargetRef)
		if targetRef == "" {
			targetRef = raw.TargetBranch
		}
		headOID := strings.TrimSpace(raw.HeadOID)
		if headOID == "" {
			headOID = raw.CommitOID
		}
		// Never trust client-supplied viewer identity when authenticated header is present.
		ctx := r.Context()
		viewerID := strings.TrimSpace(raw.ViewerID)
		if actorID := rbac.ActorFromRequest(r); actorID != "" {
			viewerID = actorID
			ctx = withActorID(ctx, actorID)
		}
		out, err := h.svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
			RepoID:         raw.RepoID,
			PullRequestID:  raw.PullRequestID,
			TargetRef:      targetRef,
			BaseOID:        raw.BaseOID,
			HeadOID:        headOID,
			ReviewStateRev: raw.ReviewStateRev,
			MergeMethod:    raw.MergeMethod,
			ViewerID:       viewerID,
			IsQueueLand:    raw.IsQueueLand,
		})
		if err != nil {
			writeError(w, err)
			return
		}
		code := http.StatusOK
		if !out.Mergeable {
			code = http.StatusUnprocessableEntity
		}
		writeJSON(w, code, out)
		return
	}
	res, err := h.svc.EvaluatePolicy(r.Context(), raw.EvaluatePolicyInput)
	if err != nil {
		writeError(w, err)
		return
	}
	code := http.StatusOK
	if !res.Eligible {
		code = http.StatusUnprocessableEntity
	}
	writeJSON(w, code, res)
}

func (h *Handler) handleExecuteMerge(w http.ResponseWriter, r *http.Request) {
	var in DecideAndLandInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	// Server-side RBAC: never trust client-supplied roles.
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, in.RepoID, rbac.RoleMaintainer); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	ctx := r.Context()
	if actorID := rbac.ActorFromRequest(r); actorID != "" {
		ctx = withActorID(ctx, actorID)
		in.ActorID = actorID
	}
	if idem := strings.TrimSpace(r.Header.Get("Idempotency-Key")); idem != "" && in.IdempotencyKey == "" {
		in.IdempotencyKey = idem
	}
	res, err := h.svc.DecideAndLand(ctx, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleEnqueuePR(w http.ResponseWriter, r *http.Request) {
	var in EnqueuePRInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.Priority = QueuePriority(strings.ToLower(strings.TrimSpace(string(in.Priority))))
	minRole := rbac.RoleMaintainer
	if in.Priority == PriorityEmergency {
		minRole = rbac.RoleAdmin
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, in.RepoID, minRole); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	// Never trust client-supplied eligibility snapshots on the HTTP API.
	in.Eligibility = EligibilitySnapshot{}
	for i := range in.StackItems {
		in.StackItems[i].Eligibility = EligibilitySnapshot{}
	}
	if !h.svc.HasEligibilityProvider() {
		writeError(w, ErrEligibilityUnavailable)
		return
	}
	ctx := r.Context()
	if strings.TrimSpace(in.TargetBranch) == "" && strings.TrimSpace(in.TargetRef) != "" {
		in.TargetBranch = NormalizeBranchName(in.TargetRef)
	}
	if strings.TrimSpace(in.EnqueuedBy) == "" && strings.TrimSpace(in.ActorID) != "" {
		in.EnqueuedBy = strings.TrimSpace(in.ActorID)
	}
	if actorID := rbac.ActorFromRequest(r); actorID != "" {
		ctx = withActorID(ctx, actorID)
		in.EnqueuedBy = actorID
		in.ActorID = actorID
	}
	entry, err := h.svc.EnqueuePR(ctx, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

func (h *Handler) handleGetQueue(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	status, err := h.svc.GetQueue(r.Context(), repoID, r.PathValue("target_branch"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) handleResumeQueue(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("repo_id")
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleWrite); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	if err := h.svc.ResumeQueue(r.Context(), repoID, r.PathValue("target_branch")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "resumed"})
}

func (h *Handler) handleGetQueueEntry(w http.ResponseWriter, r *http.Request) {
	entry, err := h.svc.GetQueueEntry(r.Context(), r.PathValue("queue_entry_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, entry.RepoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *Handler) handleEvictEntry(w http.ResponseWriter, r *http.Request) {
	entryID := r.PathValue("queue_entry_id")
	if h.rbac != nil {
		existing, err := h.svc.GetQueueEntry(r.Context(), entryID)
		if err != nil {
			writeError(w, err)
			return
		}
		if status, msg, ok := rbac.EnforceRequest(r, h.rbac, existing.RepoID, rbac.RoleWrite); !ok {
			writeJSON(w, status, map[string]string{"error": msg})
			return
		}
	}
	var in EvictEntryInput
	_ = decodeOptionalJSON(r, &in)
	in.QueueEntryID = entryID
	entry, err := h.svc.EvictEntry(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *Handler) handleGetSpeculativeBatch(w http.ResponseWriter, r *http.Request) {
	batch, verdicts, err := h.svc.GetSpeculativeBatch(r.Context(), r.PathValue("batch_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, batch.RepoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"batch":    batch,
		"verdicts": verdicts,
	})
}

func (h *Handler) handleRecordVerdict(w http.ResponseWriter, r *http.Request) {
	var in RecordVerdictInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, rbac.OrgWildcardRepo, rbac.RoleAdmin); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	res, err := h.svc.RecordVerdict(r.Context(), in)
	if err != nil {
		if res != nil {
			code := errorHTTPStatus(err)
			writeJSON(w, code, res)
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func decodeJSON(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		return errors.Join(ErrInvalidArgument, err)
	}
	return nil
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	defer func() { _ = r.Body.Close() }()
	return json.NewDecoder(r.Body).Decode(dst)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func errorHTTPStatus(err error) int {
	switch {
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrInvalidArgument), errors.Is(err, tenant.ErrMissingTenant):
		return http.StatusBadRequest
	case errors.Is(err, ErrTenantMismatch), errors.Is(err, ErrPolicyScopeRequired):
		return http.StatusForbidden
	case errors.Is(err, ErrPreconditionFailed):
		return http.StatusPreconditionFailed
	case errors.Is(err, ErrPolicyIneligible), errors.Is(err, ErrVerdictRejected),
		errors.Is(err, ErrRulesetConflict), errors.Is(err, ErrMergeQueueOwnedByAncestor),
		errors.Is(err, ErrUnsupportedRuleType), errors.Is(err, ErrInvalidActorScope),
		errors.Is(err, ErrBypassNotAuthorized),
		errors.Is(err, ErrBypassReasonRequired), errors.Is(err, ErrBypassDisallowedAuthor):
		return http.StatusUnprocessableEntity
	case errors.Is(err, ErrAlreadyQueued), errors.Is(err, ErrInvalidState),
		errors.Is(err, ErrMergeConflict), errors.Is(err, ErrRefConflict),
		errors.Is(err, ErrEpochConflict), errors.Is(err, ErrQueuePaused),
		errors.Is(err, ErrDuplicateRulesetName), errors.Is(err, ErrPolicyDigestStale),
		errors.Is(err, ErrMergeAbortedConcurrent):
		return http.StatusConflict
	case errors.Is(err, ErrEligibilityUnavailable), errors.Is(err, ErrGateUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func writeError(w http.ResponseWriter, err error) {
	var mergeErr *MergeAPIError
	if errors.As(err, &mergeErr) {
		status := mergeErr.HTTPStatus
		if status == 0 {
			status = errorHTTPStatus(err)
		}
		writeJSON(w, status, mergeErr)
		return
	}
	writeJSON(w, errorHTTPStatus(err), map[string]string{"error": err.Error()})
}
