package run

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// InternalTokenHeaderName is the canonical internal service-to-service auth header.
const InternalTokenHeaderName = "X-Stravin-Internal-Token" //nolint:gosec // G101: HTTP header name, not a credential

// HandlerOption customizes a run HTTP Handler.
type HandlerOption func(*Handler)

// WithRBACChecker wires a stravin-auth RBAC checker for defense-in-depth repo authorization.
func WithRBACChecker(checker rbac.Checker) HandlerOption {
	return func(h *Handler) {
		h.rbac = checker
	}
}

// WithInternalToken configures the shared secret used to authenticate internal service callers
// permitted to ingest trusted stravin-run / protected-pool / target-branch check verdicts.
func WithInternalToken(token string) HandlerOption {
	return func(h *Handler) {
		h.internalToken = strings.TrimSpace(token)
	}
}

// ErrorEnvelope is the canonical platform error payload (run-artifacts-cache.md Section 9.1).
type ErrorEnvelope struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	TraceID   string `json:"trace_id,omitempty"`
}

// Handler exposes stravin-run's HTTP API with mandatory tenant middleware and OTel instrumentation.
type Handler struct {
	svc           *Service
	rbac          rbac.Checker
	internalToken string
	reqCounter    metric.Int64Counter
}

// NewHandler wires all stravin-run HTTP routes (runs, job-leases, SSE logs, artifacts, cache, loopback blobs).
func NewHandler(svc *Service, opts ...HandlerOption) http.Handler {
	meter := otel.Meter("stravin-run")
	counter, _ := meter.Int64Counter(
		"stravin.run.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-run"),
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

	// Routes requiring X-Stravin-Tenant-ID via pkg/tenant.HTTPMiddleware.
	tenanted := http.NewServeMux()
	tenanted.HandleFunc("POST /v1/runs", h.handleCreateRun)
	tenanted.HandleFunc("GET /v1/runs", h.handleListRuns)
	tenanted.HandleFunc("GET /v1/runs/{run_id}", h.handleGetRun)
	tenanted.HandleFunc("POST /v1/runs/{run_id}/cancel", h.handleCancelRun)
	tenanted.HandleFunc("POST /v1/runs/{run_id}/rerun", h.handleRerunRun)

	// Commit check conclusions, provenance, PR target-branch triggers & fork trusted approval (ADR-0007).
	tenanted.HandleFunc("GET /v1/repos/{repo_id}/commits/{commit_oid}/checks", h.handleGetCommitChecks)
	tenanted.HandleFunc("POST /v1/repos/{repo_id}/commits/{commit_oid}/checks", h.handleRecordCommitCheck)
	tenanted.HandleFunc("POST /v1/repos/{repo_id}/commits/{commit_oid}/approve-trusted-checks", h.handleApproveTrustedPRChecks)
	tenanted.HandleFunc("POST /v1/repos/{repo_id}/pulls/workflows/trigger", h.handleTriggerPRWorkflows)

	// Encrypted organization and repository workflow secrets (write-only values, admin/owner RBAC).
	tenanted.HandleFunc("GET /v1/orgs/{org_id}/secrets", h.handleListOrgSecrets)
	tenanted.HandleFunc("PUT /v1/orgs/{org_id}/secrets/{name}", h.handleUpsertOrgSecret)
	tenanted.HandleFunc("DELETE /v1/orgs/{org_id}/secrets/{name}", h.handleDeleteOrgSecret)
	tenanted.HandleFunc("GET /v1/repos/{repo_id}/secrets", h.handleListRepoSecrets)
	tenanted.HandleFunc("PUT /v1/repos/{repo_id}/secrets/{name}", h.handleUpsertRepoSecret)
	tenanted.HandleFunc("DELETE /v1/repos/{repo_id}/secrets/{name}", h.handleDeleteRepoSecret)

	// Phase 1 Pull Job-Lease API (ADR-0002 / ADR-0005).
	tenanted.HandleFunc("POST /v1/runner/leases", h.handleClaimLease)
	tenanted.HandleFunc("POST /v1/runner/leases/{lease_id}/heartbeat", h.handleHeartbeatLease)
	tenanted.HandleFunc("POST /v1/runner/leases/{lease_id}/result", h.handleReportResult)
	tenanted.HandleFunc("POST /v1/runner/leases/{lease_id}/logs", h.handleAppendLogs)
	tenanted.HandleFunc("GET /v1/run/jobs/{job_id}/logs/stream", h.handleStreamJobLogs)

	// Artifacts & Cache Wire API (authenticated via Bearer STRAVIN_RUNTIME_TOKEN,
	// with tenant_id injected from verified token claims if X-Stravin-Tenant-ID header is omitted).
	tokenAPI := http.NewServeMux()
	tokenAPI.HandleFunc("POST /v1/artifacts", h.handleCreateArtifact)
	tokenAPI.HandleFunc("POST /v1/artifacts/{id}/parts", h.handleMintArtifactParts)
	tokenAPI.HandleFunc("POST /v1/artifacts/{id}/finalize", h.handleFinalizeArtifact)
	tokenAPI.HandleFunc("GET /v1/runs/{run_id}/artifacts", h.handleListArtifacts)
	tokenAPI.HandleFunc("GET /v1/artifacts/{id}/download", h.handleDownloadArtifact)

	tokenAPI.HandleFunc("POST /v1/cache/lookup", h.handleLookupCache)
	tokenAPI.HandleFunc("POST /v1/cache/reserve", h.handleReserveCache)
	tokenAPI.HandleFunc("POST /v1/cache/{id}/parts", h.handleMintCacheParts)
	tokenAPI.HandleFunc("POST /v1/cache/{id}/commit", h.handleCommitCache)

	// Content-addressed (CAS) build cache endpoints (stravin-dev/platform#462).
	tokenAPI.HandleFunc("POST /v1/cache/cas/blobs/missing", h.handleFindMissingCASBlobs)
	tokenAPI.HandleFunc("POST /v1/cache/cas/blobs/{digest}/upload", h.handlePresignCASBlobUpload)
	tokenAPI.HandleFunc("POST /v1/cache/cas/blobs/{digest}/commit", h.handleCommitCASBlob)
	tokenAPI.HandleFunc("GET /v1/cache/cas/blobs/{digest}", h.handleGetCASBlobDownload)
	tokenAPI.HandleFunc("GET /v1/cache/cas/actions/{action_digest}", h.handleGetCASActionResult)
	tokenAPI.HandleFunc("PUT /v1/cache/cas/actions/{action_digest}", h.handlePutCASActionResult)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "stravin-run"})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "service": "stravin-run"})
	})

	// Local loopback blob data plane (no bearer token, matches S3 presigned URL semantics).
	if localBlobs, ok := svc.Blobs().(*LocalBlobStorage); ok {
		root.HandleFunc("PUT /v1/blobs/upload/{upload_id}/{part_number}", localBlobs.HandleUploadPart)
		root.HandleFunc("PUT /v1/blobs/object", localBlobs.HandleUploadObject)
		root.HandleFunc("GET /v1/blobs/download", localBlobs.HandleDownload)
	}

	// Mount Artifacts & Cache routes before generic /v1/ catch-all.
	root.Handle("/v1/artifacts", h.otelMiddleware(tokenAPI))
	root.Handle("/v1/artifacts/", h.otelMiddleware(tokenAPI))
	root.Handle("/v1/cache/", h.otelMiddleware(tokenAPI))
	root.Handle("GET /v1/runs/{run_id}/artifacts", h.otelMiddleware(tokenAPI))

	root.Handle("/v1/", h.otelMiddleware(tenant.HTTPMiddleware(tenanted)))
	return root
}

func (h *Handler) otelMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("stravin-run")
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

func (h *Handler) handleCreateRun(w http.ResponseWriter, r *http.Request) {
	var in CreateRunInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, in.RepoID, rbac.RoleWrite); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	wfRun, jobs, err := h.svc.CreateWorkflowRun(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"run": wfRun, "jobs": jobs})
}

func (h *Handler) handleListRuns(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	target := repoID
	if target == "" {
		target = rbac.OrgWildcardRepo
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, target, rbac.RoleRead); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	filter := ListRunsFilter{
		RepoID: repoID,
		Status: RunStatus(strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))),
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			filter.Limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			filter.Offset = n
		}
	}
	runs, err := h.svc.ListWorkflowRuns(r.Context(), filter)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *Handler) handleGetRun(w http.ResponseWriter, r *http.Request) {
	wfRun, jobs, err := h.svc.GetWorkflowRun(r.Context(), r.PathValue("run_id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, wfRun.RepoID, rbac.RoleRead); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": wfRun, "jobs": jobs})
}

func (h *Handler) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")
	if h.rbac != nil {
		wfRun, _, err := h.svc.GetWorkflowRun(r.Context(), runID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if status, msg, ok := rbac.EnforceRequest(r, h.rbac, wfRun.RepoID, rbac.RoleWrite); !ok {
			writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
			return
		}
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &body)
	wfRun, err := h.svc.CancelWorkflowRun(r.Context(), runID, body.Reason)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": wfRun})
}

func (h *Handler) handleRerunRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")
	if h.rbac != nil {
		wfRun, _, err := h.svc.GetWorkflowRun(r.Context(), runID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if status, msg, ok := rbac.EnforceRequest(r, h.rbac, wfRun.RepoID, rbac.RoleWrite); !ok {
			writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
			return
		}
	}
	var body struct {
		FailedOnly bool   `json:"failed_only"`
		ActorID    string `json:"actor_id,omitempty"`
		ActorName  string `json:"actor_name,omitempty"`
	}
	_ = decodeJSON(r, &body)

	actorID := strings.TrimSpace(r.Header.Get(rbac.ActorHeaderName))
	if actorID == "" {
		actorID = strings.TrimSpace(body.ActorID)
	}
	actorName := strings.TrimSpace(r.Header.Get("X-Stravin-Username"))
	if actorName == "" {
		actorName = strings.TrimSpace(body.ActorName)
	}

	wfRun, jobs, err := h.svc.RerunWorkflowRun(r.Context(), runID, RerunRunInput{
		ActorID:    actorID,
		ActorName:  actorName,
		FailedOnly: body.FailedOnly,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"run": wfRun, "jobs": jobs})
}

func (h *Handler) handleGetCommitChecks(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	commitOID := strings.TrimSpace(r.PathValue("commit_oid"))
	if !h.isInternalServiceRequest(r) {
		if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleRead); !ok {
			writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
			return
		}
	}
	res, err := h.svc.GetCommitChecks(r.Context(), repoID, commitOID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) isInternalServiceRequest(r *http.Request) bool {
	if h.internalToken == "" {
		return false
	}
	provided := strings.TrimSpace(r.Header.Get(InternalTokenHeaderName))
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(h.internalToken)) == 1
}

// enforceExternalCheckProvenance prevents external/human callers from forging reserved internal
// provenance (app_id=stravin-run, protected/gate pools, or non-pr_head workflow_source)
// and binds app_id to the authenticated caller identity.
func enforceExternalCheckProvenance(in *RecordCheckVerdictInput, actorID string) error {
	appID := strings.TrimSpace(in.AppID)
	if appID == "" || strings.EqualFold(appID, DefaultAppID) {
		return fmt.Errorf("%w: external callers must specify a non-reserved app_id", ErrPermissionDenied)
	}
	if actorID != "" && appID != actorID {
		return fmt.Errorf("%w: app_id must match authenticated caller identity", ErrPermissionDenied)
	}
	if IsProtectedPool(in.RunnerPool) {
		return fmt.Errorf("%w: external callers cannot assert protected or gate runner pools", ErrPermissionDenied)
	}
	wfSource := WorkflowSourceKind(strings.ToLower(strings.TrimSpace(string(in.WorkflowSource))))
	if wfSource != "" && wfSource != WorkflowSourcePRHead {
		return fmt.Errorf("%w: external callers may only assert workflow_source %q, got %q", ErrPermissionDenied, WorkflowSourcePRHead, wfSource)
	}
	in.WorkflowSource = WorkflowSourcePRHead
	if actorID != "" {
		in.AppID = actorID
	}
	return nil
}

func (h *Handler) handleRecordCommitCheck(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	commitOID := strings.TrimSpace(r.PathValue("commit_oid"))
	isInternal := h.isInternalServiceRequest(r)
	if !isInternal {
		if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleWrite); !ok {
			writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
			return
		}
	}
	var in RecordCheckVerdictInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	in.RepoID = repoID
	in.CommitOID = commitOID
	hdrActor := rbac.ActorFromRequest(r)
	if hdrActor != "" || h.rbac != nil {
		in.ActorID = hdrActor
	}
	if !isInternal {
		if err := enforceExternalCheckProvenance(&in, hdrActor); err != nil {
			writeError(w, r, err)
			return
		}
	}
	verdict, rev, err := h.svc.RecordCheckVerdict(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"verdict":          verdict,
		"checks_state_rev": rev,
	})
}

func (h *Handler) handleTriggerPRWorkflows(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleWrite); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	var in TriggerPRWorkflowsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	in.RepoID = repoID
	if hdrActor := strings.TrimSpace(r.Header.Get(rbac.ActorHeaderName)); hdrActor != "" || h.rbac != nil {
		in.ActorID = hdrActor
	}
	res, err := h.svc.TriggerPRWorkflows(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) handleApproveTrustedPRChecks(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	commitOID := strings.TrimSpace(r.PathValue("commit_oid"))
	// Server-side RBAC: only maintainers (or higher) may approve fork PRs for the protected pool.
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleMaintainer); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	var in ApproveTrustedPRChecksInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	in.RepoID = repoID
	in.HeadCommitOID = commitOID
	if hdrActor := strings.TrimSpace(r.Header.Get(rbac.ActorHeaderName)); hdrActor != "" || h.rbac != nil {
		in.ActorID = hdrActor
	}
	res, err := h.svc.ApproveTrustedPRChecks(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) handleClaimLease(w http.ResponseWriter, r *http.Request) {
	var in ClaimLeaseInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.ClaimJobLease(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) handleHeartbeatLease(w http.ResponseWriter, r *http.Request) {
	var in HeartbeatInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	in.LeaseID = r.PathValue("lease_id")
	res, err := h.svc.HeartbeatJobLease(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleReportResult(w http.ResponseWriter, r *http.Request) {
	var in ReportResultInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	in.LeaseID = r.PathValue("lease_id")
	job, err := h.svc.ReportJobResult(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}

func (h *Handler) handleAppendLogs(w http.ResponseWriter, r *http.Request) {
	var in AppendLogsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	in.LeaseID = r.PathValue("lease_id")
	lastSeq, err := h.svc.AppendJobLogs(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"last_sequence": lastSeq})
}

func (h *Handler) handleStreamJobLogs(w http.ResponseWriter, r *http.Request) {
	tenantID, err := tenant.FromContext(r.Context())
	if err != nil {
		writeError(w, r, fmt.Errorf("%w: %w", ErrInvalidArgument, err))
		return
	}
	jobID := r.PathValue("job_id")
	job, jobErr := h.svc.store.GetJob(r.Context(), tenantID, jobID)
	if jobErr != nil {
		writeError(w, r, jobErr)
		return
	}
	if h.rbac != nil {
		wfRun, _, runErr := h.svc.GetWorkflowRun(r.Context(), job.RunID)
		if runErr != nil {
			writeError(w, r, runErr)
			return
		}
		if status, msg, ok := rbac.EnforceRequest(r, h.rbac, wfRun.RepoID, rbac.RoleRead); !ok {
			writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	seen := make(map[int64]struct{})
	writeChunk := func(c LogChunk) error {
		if c.Sequence > 0 {
			if _, dup := seen[c.Sequence]; dup {
				return nil
			}
			seen[c.Sequence] = struct{}{}
		}
		raw, mErr := json.Marshal(c)
		if mErr != nil {
			return mErr
		}
		if _, wErr := fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", c.Sequence, raw); wErr != nil {
			return wErr
		}
		if canFlush {
			flusher.Flush()
		}
		return nil
	}
	writeEOF := func() {
		_, _ = fmt.Fprintf(w, "event: eof\ndata: {}\n\n")
		if canFlush {
			flusher.Flush()
		}
	}

	// Archived logs in S3/BlobStorage are authoritative once persisted.
	if job.LogObjectKey != "" {
		archived, aErr := h.svc.LoadArchivedJobLogs(r.Context(), job.LogObjectKey)
		if aErr != nil && !errors.Is(aErr, ErrNotFound) {
			slog.WarnContext(r.Context(), "failed to load archived job logs", "job_id", jobID, "key", job.LogObjectKey, "err", aErr)
		}
		for _, c := range archived {
			if err := writeChunk(c); err != nil {
				return
			}
		}
		writeEOF()
		return
	}

	// Terminal job without archived object (e.g. legacy run or crash before archival):
	// replay any remaining JetStream/broker snapshot and close immediately so SSE never hangs.
	if job.Status == JobStatusCompleted || job.Status == JobStatusCancelled {
		chunks, snapErr := h.svc.Logs().Snapshot(r.Context(), tenantID, jobID)
		if snapErr != nil {
			slog.WarnContext(r.Context(), "failed to snapshot terminal job logs", "job_id", jobID, "err", snapErr)
		}
		for _, c := range chunks {
			if err := writeChunk(c); err != nil {
				return
			}
		}
		writeEOF()
		return
	}

	snapshot, ch, unsub := h.svc.Logs().Subscribe(r.Context(), tenantID, jobID)
	defer unsub()

	for _, c := range snapshot {
		if err := writeChunk(c); err != nil {
			return
		}
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case c, ok := <-ch:
			if !ok {
				writeEOF()
				return
			}
			if err := writeChunk(c); err != nil {
				return
			}
		}
	}
}

func (h *Handler) authenticateRuntimeToken(r *http.Request, expectedAudience string) (RuntimeTokenClaims, *http.Request, error) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	raw, ok := strings.CutPrefix(authz, "Bearer ")
	if !ok || strings.TrimSpace(raw) == "" {
		return RuntimeTokenClaims{}, r, fmt.Errorf("%w: bearer token required", ErrUnauthenticated)
	}
	claims, err := h.svc.Tokens().Verify(raw, expectedAudience)
	if err != nil {
		return RuntimeTokenClaims{}, r, err
	}
	hdrTenant := strings.TrimSpace(r.Header.Get(tenant.HeaderName))
	if hdrTenant != "" {
		if !tenant.Match(hdrTenant, claims.TenantID) {
			return RuntimeTokenClaims{}, r, fmt.Errorf("%w: tenant header mismatch", ErrTenantMismatch)
		}
	}
	ctx := tenant.WithTenant(r.Context(), claims.TenantID)
	return claims, r.WithContext(ctx), nil
}

func (h *Handler) handleCreateArtifact(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunRuntime)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in CreateArtifactInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.CreateArtifact(r.Context(), claims, in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) handleMintArtifactParts(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunRuntime)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in struct {
		UploadID        string `json:"upload_id"`
		StartPartNumber int    `json:"start_part_number"`
		Count           int    `json:"count"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	artID := r.PathValue("id")
	parts, err := h.svc.MintArtifactParts(r.Context(), claims, artID, in.UploadID, in.StartPartNumber, in.Count)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifact_id": artID, "parts": parts})
}

func (h *Handler) handleFinalizeArtifact(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunRuntime)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in FinalizeArtifactInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	art, err := h.svc.FinalizeArtifact(r.Context(), claims, r.PathValue("id"), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, art)
}

func (h *Handler) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunRuntime)
	if err != nil {
		writeError(w, r, err)
		return
	}
	arts, err := h.svc.ListArtifacts(r.Context(), claims, r.PathValue("run_id"), r.URL.Query().Get("name"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": arts, "next_page_token": ""})
}

func (h *Handler) handleDownloadArtifact(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunRuntime)
	if err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.GetArtifactDownloadURL(r.Context(), claims, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleLookupCache(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in LookupCacheInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.LookupCache(r.Context(), claims, in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleReserveCache(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in ReserveCacheInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.ReserveCache(r.Context(), claims, in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) handleMintCacheParts(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in struct {
		UploadID        string `json:"upload_id"`
		StartPartNumber int    `json:"start_part_number"`
		Count           int    `json:"count"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	cacheID := r.PathValue("id")
	parts, err := h.svc.MintCacheParts(r.Context(), claims, cacheID, in.UploadID, in.StartPartNumber, in.Count)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cache_id": cacheID, "parts": parts})
}

func (h *Handler) handleCommitCache(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in CommitCacheInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	entry, err := h.svc.CommitCache(r.Context(), claims, r.PathValue("id"), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cache_id":    entry.ID,
		"primary_key": entry.PrimaryKey,
		"ref_scope":   entry.RefScope,
		"status":      entry.Status,
		"total_bytes": entry.TotalBytes,
	})
}

func (h *Handler) handleFindMissingCASBlobs(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in FindMissingCASBlobsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.FindMissingCASBlobs(r.Context(), claims, in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handlePresignCASBlobUpload(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in PresignCASBlobUploadInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.PresignCASBlobUpload(r.Context(), claims, r.PathValue("digest"), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	status := http.StatusCreated
	if res.AlreadyExists {
		status = http.StatusOK
	}
	writeJSON(w, status, res)
}

func (h *Handler) handleCommitCASBlob(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in CommitCASBlobInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	blob, err := h.svc.CommitCASBlob(r.Context(), claims, r.PathValue("digest"), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"blob_id":    blob.ID,
		"digest":     blob.Digest,
		"ref_scope":  blob.RefScope,
		"status":     blob.Status,
		"size_bytes": blob.SizeBytes,
	})
}

func (h *Handler) handleGetCASBlobDownload(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.GetCASBlobDownloadURL(r.Context(), claims, r.PathValue("digest"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleGetCASActionResult(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.GetCASActionResult(r.Context(), claims, r.PathValue("action_digest"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handlePutCASActionResult(w http.ResponseWriter, r *http.Request) {
	claims, r, err := h.authenticateRuntimeToken(r, AudienceRunCache)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var in PutCASActionResultInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	res, err := h.svc.PutCASActionResult(r.Context(), claims, r.PathValue("action_digest"), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleListOrgSecrets(w http.ResponseWriter, r *http.Request) {
	orgID := strings.TrimSpace(r.PathValue("org_id"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, orgID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	secrets, err := h.svc.ListSecrets(r.Context(), SecretScopeOrg, orgID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secrets": secrets})
}

func (h *Handler) handleUpsertOrgSecret(w http.ResponseWriter, r *http.Request) {
	orgID := strings.TrimSpace(r.PathValue("org_id"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, orgID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	meta, err := h.svc.UpsertSecret(r.Context(), SecretScopeOrg, orgID, r.PathValue("name"), body.Value)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secret": meta})
}

func (h *Handler) handleDeleteOrgSecret(w http.ResponseWriter, r *http.Request) {
	orgID := strings.TrimSpace(r.PathValue("org_id"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, orgID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	if err := h.svc.DeleteSecret(r.Context(), SecretScopeOrg, orgID, r.PathValue("name")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleListRepoSecrets(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	secrets, err := h.svc.ListSecrets(r.Context(), SecretScopeRepo, repoID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secrets": secrets})
}

func (h *Handler) handleUpsertRepoSecret(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	meta, err := h.svc.UpsertSecret(r.Context(), SecretScopeRepo, repoID, r.PathValue("name"), body.Value)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secret": meta})
}

func (h *Handler) handleDeleteRepoSecret(w http.ResponseWriter, r *http.Request) {
	repoID := strings.TrimSpace(r.PathValue("repo_id"))
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleAdmin); !ok {
		writeJSON(w, status, ErrorEnvelope{Code: "PERMISSION_DENIED", Message: msg})
		return
	}
	if err := h.svc.DeleteSecret(r.Context(), SecretScopeRepo, repoID, r.PathValue("name")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeJSON(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	code := "INTERNAL"
	switch {
	case errors.Is(err, ErrInvalidArgument):
		status, code = http.StatusBadRequest, "INVALID_ARGUMENT"
	case errors.Is(err, ErrUnauthenticated):
		status, code = http.StatusUnauthorized, "UNAUTHENTICATED"
	case errors.Is(err, ErrPermissionDenied), errors.Is(err, ErrTenantMismatch),
		errors.Is(err, ErrPoolIsolationViolation), errors.Is(err, ErrResidencyViolation),
		errors.Is(err, ErrLeaseMismatch):
		status, code = http.StatusForbidden, "PERMISSION_DENIED"
	case errors.Is(err, ErrNotFound):
		status, code = http.StatusNotFound, "NOT_FOUND"
	case errors.Is(err, ErrArtifactAlreadyExists):
		status, code = http.StatusConflict, "ARTIFACT_ALREADY_EXISTS"
	case errors.Is(err, ErrCacheAlreadyExists):
		status, code = http.StatusConflict, "CACHE_ALREADY_EXISTS"
	case errors.Is(err, ErrCacheReservationInFlight):
		status, code = http.StatusConflict, "CACHE_RESERVATION_IN_FLIGHT"
	case errors.Is(err, ErrConflict):
		status, code = http.StatusConflict, "CONFLICT"
	case errors.Is(err, ErrPayloadTooLarge):
		status, code = http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE"
	}

	traceID := ""
	if sc := trace.SpanContextFromContext(r.Context()); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	writeJSON(w, status, ErrorEnvelope{
		Code:      code,
		Message:   err.Error(),
		Retryable: false,
		TraceID:   traceID,
	})
}
