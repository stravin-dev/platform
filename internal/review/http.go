package review

import (
	"crypto/subtle"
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

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

// HandlerOption customizes a review HTTP Handler.
type HandlerOption func(*Handler)

// WithRBACChecker wires a stravin-auth RBAC checker for defense-in-depth repo authorization.
func WithRBACChecker(checker rbac.Checker) HandlerOption {
	return func(h *Handler) {
		h.rbac = checker
	}
}

// WithInternalToken configures a shared token required for internal-only catalog endpoints.
func WithInternalToken(token string) HandlerOption {
	return func(h *Handler) {
		h.internalToken = strings.TrimSpace(token)
	}
}

// Handler exposes stravin-review HTTP API endpoints with mandatory tenant middleware and OTel instrumentation.
type Handler struct {
	svc           *Service
	rbac          rbac.Checker
	internalToken string
	reqCounter    metric.Int64Counter
}

// NewHandler creates an HTTP handler wired to svc.
func NewHandler(svc *Service, opts ...HandlerOption) http.Handler {
	meter := otel.Meter("stravin-review")
	counter, _ := meter.Int64Counter(
		"stravin.review.http.requests",
		metric.WithDescription("Total HTTP requests handled by stravin-review"),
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
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls", h.withRepoRBAC(rbac.RoleWrite, h.handleOpenPR))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls", h.withRepoRBAC(rbac.RoleRead, h.handleListPRs))
	api.HandleFunc("GET /v1/repos/{repo_id}/assignable", h.withRepoRBAC(rbac.RoleRead, h.handleListAssignable))
	api.HandleFunc("GET /v1/repos/{repo_id}/labels", h.withRepoRBAC(rbac.RoleRead, h.handleListRepoLabels))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls/{pr_id}", h.withRepoRBAC(rbac.RoleRead, h.handleGetPR))
	api.HandleFunc("PATCH /v1/repos/{repo_id}/pulls/{pr_id}", h.withRepoRBAC(rbac.RoleWrite, h.handleUpdatePR))
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/close", h.withRepoRBAC(rbac.RoleWrite, h.handleClosePR))
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/reopen", h.withRepoRBAC(rbac.RoleWrite, h.handleReopenPR))
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/merge", h.withRepoRBAC(rbac.RoleMaintainer, h.handleMergePR))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls/{pr_id}/stack", h.withRepoRBAC(rbac.RoleRead, h.handleGetStack))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls/{pr_id}/diff", h.withRepoRBAC(rbac.RoleRead, h.handleGetPRDiff))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls/{pr_id}/commits", h.withRepoRBAC(rbac.RoleRead, h.handleListPRCommits))
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/reviews", h.withRepoRBAC(rbac.RoleWrite, h.handleSubmitReview))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls/{pr_id}/reviews", h.withRepoRBAC(rbac.RoleRead, h.handleListReviews))
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/reviews/{review_id}/dismiss", h.withRepoRBAC(rbac.RoleWrite, h.handleDismissReview))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls/{pr_id}/eligibility", h.withRepoRBAC(rbac.RoleRead, h.handleGetRepoPREligibility))
	api.HandleFunc("GET /v1/prs/{pr_id}/eligibility", h.handleGetPREligibility)
	api.HandleFunc("POST /v1/prs/eligibility:batch", h.handleBatchPREligibility)
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/comments", h.withRepoRBAC(rbac.RoleWrite, h.handleCreateInlineComment))
	api.HandleFunc("GET /v1/repos/{repo_id}/pulls/{pr_id}/comments", h.withRepoRBAC(rbac.RoleRead, h.handleListInlineComments))
	api.HandleFunc("PATCH /v1/repos/{repo_id}/pulls/{pr_id}/comments/{comment_id}", h.withRepoRBAC(rbac.RoleWrite, h.handleUpdateConversationComment))
	api.HandleFunc("DELETE /v1/repos/{repo_id}/pulls/{pr_id}/comments/{comment_id}", h.withRepoRBAC(rbac.RoleWrite, h.handleDeleteConversationComment))
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/threads/{thread_id}/resolve", h.withRepoWriteOrPRAuthorRBAC(h.handleResolveThread(true)))
	api.HandleFunc("POST /v1/repos/{repo_id}/pulls/{pr_id}/threads/{thread_id}/unresolve", h.withRepoWriteOrPRAuthorRBAC(h.handleResolveThread(false)))
	api.HandleFunc("GET /v1/repos/{repo_id}/blobs/{blob_oid}", h.withRepoRBAC(rbac.RoleRead, h.handleGetBlob))
	api.HandleFunc("GET /v1/repos/{repo_id}/tree", h.withRepoRBAC(rbac.RoleRead, h.handleListTree))
	api.HandleFunc("DELETE /v1/repos/{repo_id}/branches/{branch...}", h.withRepoRBAC(rbac.RoleWrite, h.handleDeleteBranch))
	api.HandleFunc("DELETE /v1/repos/{repo_id}/tags/{tag...}", h.withRepoRBAC(rbac.RoleWrite, h.handleDeleteTag))
	api.HandleFunc("POST /v1/repos/{repo_id}/commits/{commit_oid}/verify-signature", h.withRepoRBAC(rbac.RoleWrite, h.handleVerifySignature))
	api.HandleFunc("GET /v1/repos/{repo_id}/commits/{commit_oid}/signature", h.withRepoRBAC(rbac.RoleRead, h.handleGetSignature))

	// Repository catalog & GitData code browser endpoints (Wave 5)
	api.HandleFunc("GET /v1/catalog/repos", h.handleListCatalogRepositories)
	api.HandleFunc("GET /v1/catalog/repos/public", h.handleListPublicRepositories)
	api.HandleFunc("GET /v1/catalog/repos/by-core", h.handleGetRepositoryByCoreKeys)
	api.HandleFunc("GET /v1/catalog/pulls/recent", h.handleListRecentPullRequests)
	api.HandleFunc("PUT /v1/catalog/repos/{org}/{repo}", h.withCatalogRepoRBAC(rbac.RoleAdmin, h.handleUpsertRepository))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}", h.handleGetRepository)
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/overview", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoOverview))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/refs", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleListRepoRefs))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/resolve-ref", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleResolveRepoRefPath))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/tree", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoTree))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/archive", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoArchive))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/blob", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoBlob))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/blame", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoBlame))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/readme", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoReadme))
	api.HandleFunc("GET /v1/catalog/repos/{org}/{repo}/commits", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoCommits))
	api.HandleFunc("GET /v1/users/{username}/repos", h.handleListOwnerRepos(RepoOwnerTypeUser, "username"))
	api.HandleFunc("GET /v1/orgs/{org}/repos", h.handleListOwnerRepos(RepoOwnerTypeOrg, "org"))
	api.HandleFunc("POST /v1/orgs/{org}/repos", h.handleCreateOrgRepo)
	api.HandleFunc("PATCH /v1/orgs/{org}/repos/{repo}", h.handleUpdateOrgRepo)
	api.HandleFunc("POST /v1/orgs/{org}/repos/{repo}/move", h.handleMoveOrgRepo)
	api.HandleFunc("DELETE /v1/orgs/{org}/repos", h.withOrgAdminRBAC(h.handleCascadeDeleteOrgRepos))
	api.HandleFunc("DELETE /v1/orgs/{org}/repos/{repo}", h.handleDeleteOrgRepo)

	// Governed org custom-property schemas & repository property values (ADR-0007 §1.3)
	api.HandleFunc("POST /v1/orgs/{org}/properties", h.handleCreateOrgPropertyDefinition)
	api.HandleFunc("GET /v1/orgs/{org}/properties", h.handleListOrgPropertyDefinitions)
	api.HandleFunc("GET /v1/orgs/{org}/properties/{name}", h.handleGetOrgPropertyDefinition)
	api.HandleFunc("PATCH /v1/orgs/{org}/properties/{name}", h.handleUpdateOrgPropertyDefinition)
	api.HandleFunc("DELETE /v1/orgs/{org}/properties/{name}", h.handleDeleteOrgPropertyDefinition)
	api.HandleFunc("GET /v1/orgs/{org}/repos/{repo}/properties", h.withCatalogRepoRBAC(rbac.RoleRead, h.handleGetRepoCustomProperties))
	api.HandleFunc("PATCH /v1/orgs/{org}/repos/{repo}/properties", h.handleUpdateRepoCustomProperties(false))
	api.HandleFunc("PUT /v1/orgs/{org}/repos/{repo}/properties", h.handleUpdateRepoCustomProperties(true))

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	})
	root.Handle("/v1/", h.otelMiddleware(tenant.HTTPMiddleware(api)))
	return root
}

func (h *Handler) otelMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("stravin-review")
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

func (h *Handler) withRepoRBAC(minRole string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.rbac != nil {
			repoID := strings.TrimSpace(r.PathValue("repo_id"))
			if minRole == rbac.RoleRead && h.isPublicRepo(r, repoID) {
				next(w, r)
				return
			}
			if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, minRole); !ok {
				writeJSON(w, status, map[string]string{"error": msg})
				return
			}
		}
		next(w, r)
	}
}

func (h *Handler) withRepoWriteOrPRAuthorRBAC(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.rbac != nil {
			repoID := strings.TrimSpace(r.PathValue("repo_id"))
			status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleWrite)
			if !ok {
				if status != http.StatusForbidden {
					writeJSON(w, status, map[string]string{"error": msg})
					return
				}
				actorID := rbac.ActorFromRequest(r)
				pr, err := h.svc.ResolvePullRequest(r.Context(), repoID, r.PathValue("pr_id"))
				if err != nil || pr == nil || actorID == "" || strings.TrimSpace(pr.AuthorID) != actorID {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": msg})
					return
				}
			}
		}
		next(w, r)
	}
}

func (h *Handler) withCatalogRepoRBAC(minRole string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.rbac != nil {
			org := strings.TrimSpace(r.PathValue("org"))
			repo := strings.TrimSpace(r.PathValue("repo"))
			repoID := org + "/" + repo
			if minRole == rbac.RoleRead && h.isPublicRepo(r, repoID) {
				next(w, r)
				return
			}
			if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, minRole); !ok {
				writeJSON(w, status, map[string]string{"error": msg})
				return
			}
		}
		next(w, r)
	}
}

func (h *Handler) withOrgAdminRBAC(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.rbac != nil {
			org := strings.TrimSpace(r.PathValue("org"))
			target := rbac.OrgWildcardRepo
			if org != "" {
				target = org + "/*"
			}
			if status, msg, ok := rbac.EnforceRequest(r, h.rbac, target, rbac.RoleAdmin); !ok {
				writeJSON(w, status, map[string]string{"error": msg})
				return
			}
		}
		next(w, r)
	}
}

func (h *Handler) isPublicRepo(r *http.Request, repoID string) bool {
	if idx := strings.LastIndex(repoID, "/"); idx > 0 && idx < len(repoID)-1 {
		repo, err := h.svc.GetRepository(r.Context(), repoID[:idx], repoID[idx+1:])
		if err == nil && repo.Visibility == RepoVisibilityPublic {
			return true
		}
	}
	return false
}

func (h *Handler) handleOpenPR(w http.ResponseWriter, r *http.Request) {
	var in OpenPRInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.RepoID = r.PathValue("repo_id")
	if strings.TrimSpace(in.InitiatorID) == "" && strings.TrimSpace(in.OnBehalfOf) == "" {
		if obo := strings.TrimSpace(r.Header.Get("X-Stravin-On-Behalf-Of")); obo != "" {
			in.InitiatorID = obo
		}
	}
	pr, err := h.svc.OpenPR(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, pr)
}

func (h *Handler) handleListPRs(w http.ResponseWriter, r *http.Request) {
	filter := ListPRFilter{
		RepoID: r.PathValue("repo_id"),
		State:  PRState(strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("state")))),
	}
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if n, err := strconv.Atoi(limitStr); err == nil && n > 0 {
			filter.Limit = n
		}
	}
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if n, err := strconv.Atoi(offsetStr); err == nil && n >= 0 {
			filter.Offset = n
		}
	}
	prs, err := h.svc.ListPRs(r.Context(), filter)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pull_requests": prs})
}

func (h *Handler) resolvePRID(r *http.Request) (string, error) {
	pr, err := h.svc.ResolvePullRequest(r.Context(), r.PathValue("repo_id"), r.PathValue("pr_id"))
	if err != nil {
		return "", err
	}
	return pr.ID, nil
}

func (h *Handler) handleGetPR(w http.ResponseWriter, r *http.Request) {
	pr, err := h.svc.ResolvePullRequest(r.Context(), r.PathValue("repo_id"), r.PathValue("pr_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	stack, err := h.svc.GetStack(r.Context(), pr.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pull_request":  pr,
		"stack_members": stack,
	})
}

func (h *Handler) handleUpdatePR(w http.ResponseWriter, r *http.Request) {
	var in UpdatePRInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	pr, err := h.svc.UpdatePR(r.Context(), prID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pr)
}

func (h *Handler) handleListAssignable(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.ListAssignable(r.Context(), r.PathValue("repo_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleListRepoLabels(w http.ResponseWriter, r *http.Request) {
	labels, err := h.svc.ListRepoLabels(r.Context(), r.PathValue("repo_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"labels": labels})
}

func (h *Handler) handleClosePR(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ActorID string `json:"actor_id"`
	}
	_ = decodeOptionalJSON(r, &body)
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	pr, err := h.svc.ClosePR(r.Context(), prID, body.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pr)
}

func (h *Handler) handleReopenPR(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ActorID string `json:"actor_id"`
	}
	_ = decodeOptionalJSON(r, &body)
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	pr, err := h.svc.ReopenPR(r.Context(), prID, body.ActorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pr)
}

func (h *Handler) handleMergePR(w http.ResponseWriter, r *http.Request) {
	var in MergePRInput
	_ = decodeOptionalJSON(r, &in)
	callerID, bearer := extractCallerIdentity(r)
	if actor := rbac.ActorFromRequest(r); actor != "" {
		in.ActorID = actor
	} else if in.ActorID == "" && callerID != "" {
		in.ActorID = callerID
	}
	in.CallerUsername = strings.TrimSpace(r.Header.Get("X-Stravin-Username"))
	in.CallerEmail = strings.TrimSpace(r.Header.Get("X-Stravin-Email"))
	in.BearerToken = bearer
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := h.svc.MergePR(r.Context(), prID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleGetStack(w http.ResponseWriter, r *http.Request) {
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	stack, err := h.svc.GetStack(r.Context(), prID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stack_members": stack})
}

func (h *Handler) handleGetPRDiff(w http.ResponseWriter, r *http.Request) {
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	q := r.URL.Query()
	diff, err := h.svc.GetPRDiffWithOptions(r.Context(), prID, PRDiffOptions{
		CommitOID: q.Get("commit"),
		BaseOID:   q.Get("base_oid"),
		HeadOID:   q.Get("head_oid"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, diff)
}

func (h *Handler) handleListPRCommits(w http.ResponseWriter, r *http.Request) {
	var limit uint32
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || n == 0 {
			writeError(w, ErrInvalidArgument)
			return
		}
		limit = uint32(n)
	}
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	resp, err := h.svc.ListPRCommitsWithCursor(r.Context(), prID, limit, cursor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleGetBlob(w http.ResponseWriter, r *http.Request) {
	var maxBytes uint64 = 10 << 20 // 10 MiB default bound
	if raw := r.URL.Query().Get("max_bytes"); raw != "" {
		if parsed, err := strconv.ParseUint(raw, 10, 64); err == nil && parsed > 0 {
			maxBytes = parsed
		}
	}
	data, err := h.svc.GetBlob(r.Context(), r.PathValue("repo_id"), r.PathValue("blob_oid"), maxBytes)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data) //nolint:gosec // raw git blob served as application/octet-stream with nosniff + strict CSP
}

func (h *Handler) handleListTree(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resp, err := h.svc.ListTree(r.Context(), &ListTreeRequest{
		RepoID:    r.PathValue("repo_id"),
		CommitOID: q.Get("commit_oid"),
		TreeOID:   q.Get("tree_oid"),
		Path:      q.Get("path"),
		Recursive: q.Get("recursive") == "true",
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleDeleteBranch(w http.ResponseWriter, r *http.Request) {
	actorID := rbac.ActorFromRequest(r)
	if actorID == "" {
		actorID, _ = extractCallerIdentity(r)
	}
	resp, err := h.svc.DeleteBranch(r.Context(), r.PathValue("repo_id"), r.PathValue("branch"), actorID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleDeleteTag(w http.ResponseWriter, r *http.Request) {
	resp, err := h.svc.DeleteTag(r.Context(), r.PathValue("repo_id"), r.PathValue("tag"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleSubmitReview(w http.ResponseWriter, r *http.Request) {
	var in SubmitReviewInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if strings.TrimSpace(in.ReviewerID) == "" {
		if actor := rbac.ActorFromRequest(r); actor != "" {
			in.ReviewerID = actor
		} else if callerID, _ := extractCallerIdentity(r); callerID != "" {
			in.ReviewerID = callerID
		}
	}
	if strings.TrimSpace(string(in.ActorKind)) == "" {
		if kindHeader := strings.TrimSpace(r.Header.Get("X-Stravin-Actor-Kind")); kindHeader != "" {
			in.ActorKind = ActorKind(kindHeader)
		}
	}
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	in.PullRequestID = prID
	rev, err := h.svc.SubmitReview(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rev)
}

func (h *Handler) handleDismissReview(w http.ResponseWriter, r *http.Request) {
	var in DismissReviewInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if actor := rbac.ActorFromRequest(r); actor != "" {
		in.ActorID = actor
	} else if strings.TrimSpace(in.ActorID) == "" {
		if callerID, _ := extractCallerIdentity(r); callerID != "" {
			in.ActorID = callerID
		}
	}
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	in.PullRequestID = prID
	in.ReviewID = r.PathValue("review_id")
	dismissed, err := h.svc.DismissReview(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dismissed)
}

func (h *Handler) handleGetRepoPREligibility(w http.ResponseWriter, r *http.Request) {
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	snap, err := h.svc.GetPREligibility(r.Context(), prID, r.URL.Query().Get("head_oid"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *Handler) enforceRepoRead(w http.ResponseWriter, r *http.Request, repoID string) bool {
	if h.rbac == nil || h.isPublicRepo(r, repoID) {
		return true
	}
	if status, msg, ok := rbac.EnforceRequest(r, h.rbac, repoID, rbac.RoleRead); !ok {
		writeJSON(w, status, map[string]string{"error": msg})
		return false
	}
	return true
}

func (h *Handler) handleGetPREligibility(w http.ResponseWriter, r *http.Request) {
	prID := strings.TrimSpace(r.PathValue("pr_id"))
	snap, err := h.svc.GetPREligibility(r.Context(), prID, r.URL.Query().Get("head_oid"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !h.enforceRepoRead(w, r, snap.RepoID) {
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *Handler) handleBatchPREligibility(w http.ResponseWriter, r *http.Request) {
	var req BatchEligibilityRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	reqRepo := strings.TrimSpace(req.RepoID)
	if reqRepo != "" && !h.enforceRepoRead(w, r, reqRepo) {
		return
	}
	resp, err := h.svc.GetPREligibilityBatch(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	if h.rbac != nil {
		checkedRepos := make(map[string]struct{})
		if reqRepo != "" {
			checkedRepos[reqRepo] = struct{}{}
		}
		for _, snap := range resp.Snapshots {
			if snap == nil {
				continue
			}
			repoID := strings.TrimSpace(snap.RepoID)
			if _, seen := checkedRepos[repoID]; seen {
				continue
			}
			checkedRepos[repoID] = struct{}{}
			if !h.enforceRepoRead(w, r, repoID) {
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleListReviews(w http.ResponseWriter, r *http.Request) {
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	reviews, err := h.svc.ListReviews(r.Context(), prID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reviews": reviews})
}

func (h *Handler) handleCreateInlineComment(w http.ResponseWriter, r *http.Request) {
	var in CreateInlineCommentInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if strings.TrimSpace(in.AuthorID) == "" {
		if actor := rbac.ActorFromRequest(r); actor != "" {
			in.AuthorID = actor
		} else if callerID, _ := extractCallerIdentity(r); callerID != "" {
			in.AuthorID = callerID
		}
	}
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	in.PullRequestID = prID
	comment, err := h.svc.CreateInlineComment(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, comment)
}

func (h *Handler) handleListInlineComments(w http.ResponseWriter, r *http.Request) {
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	comments, err := h.svc.ListInlineComments(r.Context(), prID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"comments": comments})
}

func (h *Handler) authorizeCommentMutation(r *http.Request, repoID string, comment *InlineComment) error {
	actorID := rbac.ActorFromRequest(r)
	if h.rbac == nil {
		if actorID == "" {
			actorID, _ = extractCallerIdentity(r)
		}
		if actorID != "" && actorID != comment.AuthorID {
			return ErrForbidden
		}
		return nil
	}
	if actorID == "" {
		return ErrUnauthorized
	}
	if actorID == comment.AuthorID {
		return nil
	}
	tenantID, err := tenant.FromContext(r.Context())
	if err != nil || strings.TrimSpace(tenantID) == "" {
		return ErrForbidden
	}
	allowed, err := h.rbac.CheckPermission(r.Context(), tenantID, actorID, repoID, rbac.RoleMaintainer)
	if err != nil {
		return ErrForbidden
	}
	if allowed {
		return nil
	}
	allowed, err = h.rbac.CheckPermission(r.Context(), tenantID, actorID, repoID, rbac.RoleAdmin)
	if err != nil || !allowed {
		return ErrForbidden
	}
	return nil
}

func (h *Handler) handleUpdateConversationComment(w http.ResponseWriter, r *http.Request) {
	var in UpdateConversationCommentInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	commentID := r.PathValue("comment_id")
	existing, err := h.svc.GetInlineComment(r.Context(), prID, commentID)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := h.authorizeCommentMutation(r, strings.TrimSpace(r.PathValue("repo_id")), existing); err != nil {
		writeError(w, err)
		return
	}
	in.PullRequestID = prID
	in.CommentID = commentID
	updated, err := h.svc.UpdateConversationComment(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) handleDeleteConversationComment(w http.ResponseWriter, r *http.Request) {
	prID, err := h.resolvePRID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	commentID := r.PathValue("comment_id")
	existing, err := h.svc.GetInlineComment(r.Context(), prID, commentID)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := h.authorizeCommentMutation(r, strings.TrimSpace(r.PathValue("repo_id")), existing); err != nil {
		writeError(w, err)
		return
	}
	if err := h.svc.DeleteConversationComment(r.Context(), prID, commentID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleResolveThread(resolved bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ActorID string `json:"actor_id"`
		}
		_ = decodeOptionalJSON(r, &body)

		actorID := rbac.ActorFromRequest(r)
		if actorID == "" {
			if callerID, _ := extractCallerIdentity(r); callerID != "" {
				actorID = callerID
			} else {
				actorID = strings.TrimSpace(body.ActorID)
			}
		}

		prID, err := h.resolvePRID(r)
		if err != nil {
			writeError(w, err)
			return
		}
		res, err := h.svc.SetThreadResolvedBy(r.Context(), prID, r.PathValue("thread_id"), resolved, actorID)
		if err != nil {
			writeError(w, err)
			return
		}
		if resolved && res.ResolvedByUsername == "" {
			if headerUser := strings.TrimSpace(r.Header.Get("X-Stravin-Username")); headerUser != "" {
				res.ResolvedByUsername = headerUser
			}
		}
		writeJSON(w, http.StatusOK, res)
	}
}

func (h *Handler) handleVerifySignature(w http.ResponseWriter, r *http.Request) {
	var in CommitVerificationInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.RepoID = r.PathValue("repo_id")
	in.CommitOID = r.PathValue("commit_oid")
	sig, err := h.svc.VerifyCommitSignature(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sig)
}

func (h *Handler) handleGetSignature(w http.ResponseWriter, r *http.Request) {
	sig, err := h.svc.GetCommitSignature(r.Context(), r.PathValue("repo_id"), r.PathValue("commit_oid"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sig)
}

func (h *Handler) handleListCatalogRepositories(w http.ResponseWriter, r *http.Request) {
	if h.internalToken != "" {
		provided := strings.TrimSpace(r.Header.Get("X-Stravin-Internal-Token"))
		if provided == "" {
			if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(authz, "Bearer ") {
				provided = strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
			}
		}
		if subtle.ConstantTimeCompare([]byte(provided), []byte(h.internalToken)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
	}
	q := r.URL.Query()
	limit := 500
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = n
		}
	}
	repos, err := h.svc.ListRepositories(r.Context(), ListReposFilter{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"repositories": repos})
}

func (h *Handler) handleListPublicRepositories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	repos, err := h.svc.ListPublicRepositories(r.Context(), q.Get("q"), limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"repositories": repos})
}

func (h *Handler) handleListRecentPullRequests(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 20
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	publicOnly := strings.EqualFold(strings.TrimSpace(q.Get("public_only")), "true")
	callerID, _ := extractCallerIdentity(r)
	if callerID == "" {
		// Fail-closed: anonymous callers may only view pull requests on public repositories.
		publicOnly = true
	}

	var repoIDs []string
	if rawIDs := strings.TrimSpace(q.Get("repo_ids")); rawIDs != "" {
		for _, part := range strings.Split(rawIDs, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				repoIDs = append(repoIDs, trimmed)
			}
		}
	}

	includeAllStates := strings.EqualFold(strings.TrimSpace(q.Get("include_all_states")), "true") ||
		strings.EqualFold(strings.TrimSpace(q.Get("state")), "all")

	prs, err := h.svc.ListRecentPullRequests(r.Context(), ListRecentPRsFilter{
		RepoIDs:          repoIDs,
		PublicOnly:       publicOnly,
		IncludeAllStates: includeAllStates,
		Limit:            limit,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pull_requests": prs})
}

func (h *Handler) handleUpsertRepository(w http.ResponseWriter, r *http.Request) {
	var in UpsertRepositoryInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.OwnerSlug = r.PathValue("org")
	in.Name = r.PathValue("repo")
	repo, err := h.svc.UpsertRepository(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repo)
}

func (h *Handler) handleGetRepository(w http.ResponseWriter, r *http.Request) {
	repo, err := h.svc.GetRepository(r.Context(), r.PathValue("org"), r.PathValue("repo"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repo)
}

func (h *Handler) handleGetRepositoryByCoreKeys(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	repo, err := h.svc.GetRepositoryByCoreKeys(r.Context(), q.Get("core_tenant_id"), q.Get("core_repo_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repo)
}

func (h *Handler) handleListOwnerRepos(ownerType RepoOwnerType, pathParam string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		includeSubOrgs := ownerType == RepoOwnerTypeOrg &&
			(strings.EqualFold(strings.TrimSpace(q.Get("include_suborgs")), "true") ||
				strings.EqualFold(strings.TrimSpace(q.Get("recursive")), "true"))
		filter := ListReposFilter{
			OwnerType:      ownerType,
			OwnerSlug:      r.PathValue(pathParam),
			IncludeSubOrgs: includeSubOrgs,
			Query:          q.Get("q"),
			Language:       q.Get("language"),
			Sort:           q.Get("sort"),
		}
		switch strings.ToLower(strings.TrimSpace(q.Get("type"))) {
		case "public":
			filter.Visibility = RepoVisibilityPublic
		case "private":
			filter.Visibility = RepoVisibilityPrivate
		}
		if limitStr := q.Get("limit"); limitStr != "" {
			if n, err := strconv.Atoi(limitStr); err == nil && n > 0 {
				filter.Limit = n
			}
		}
		if offsetStr := q.Get("offset"); offsetStr != "" {
			if n, err := strconv.Atoi(offsetStr); err == nil && n >= 0 {
				filter.Offset = n
			}
		}
		repos, err := h.svc.ListRepositories(r.Context(), filter)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"repositories": repos})
	}
}

func (h *Handler) handleGetRepoOverview(w http.ResponseWriter, r *http.Request) {
	resp, err := h.svc.GetRepoOverview(r.Context(), r.PathValue("org"), r.PathValue("repo"), r.URL.Query().Get("ref"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleListRepoRefs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var limit uint32
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.ParseUint(raw, 10, 32); err == nil {
			limit = uint32(n)
		}
	}
	resp, err := h.svc.ListRefs(r.Context(), r.PathValue("org"), r.PathValue("repo"), q.Get("prefix"), limit, q.Get("cursor"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleResolveRepoRefPath(w http.ResponseWriter, r *http.Request) {
	resp, err := h.svc.ResolveRepoRefPath(r.Context(), r.PathValue("org"), r.PathValue("repo"), r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleGetRepoTree(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	org := r.PathValue("org")
	repo := r.PathValue("repo")
	ref := q.Get("ref")
	repoPath := q.Get("path")
	if refPath := q.Get("ref_path"); refPath != "" {
		resolved, err := h.svc.ResolveRepoRefPath(r.Context(), org, repo, refPath)
		if err != nil {
			writeError(w, err)
			return
		}
		ref = resolved.Ref
		repoPath = resolved.Path
	}
	resp, err := h.svc.GetRepoTree(r.Context(), org, repo, ref, repoPath)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleGetRepoArchive(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	org := r.PathValue("org")
	repo := r.PathValue("repo")
	ref := q.Get("ref")
	repoPath := q.Get("path")
	if refPath := q.Get("ref_path"); refPath != "" {
		resolved, err := h.svc.ResolveRepoRefPath(r.Context(), org, repo, refPath)
		if err != nil {
			writeError(w, err)
			return
		}
		ref = resolved.Ref
		repoPath = resolved.Path
	}
	filename, zipBytes, err := h.svc.GetRepoDirectoryArchive(r.Context(), org, repo, ref, repoPath)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes) //nolint:gosec // sandboxed zip archive attachment with CSP default-src 'none'; sandbox + nosniff
}

func (h *Handler) handleGetRepoBlob(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	org := r.PathValue("org")
	repo := r.PathValue("repo")
	ref := q.Get("ref")
	repoPath := q.Get("path")
	if refPath := q.Get("ref_path"); refPath != "" {
		resolved, err := h.svc.ResolveRepoRefPath(r.Context(), org, repo, refPath)
		if err != nil {
			writeError(w, err)
			return
		}
		ref = resolved.Ref
		repoPath = resolved.Path
	}
	maxBytes := DefaultBlobPreviewMaxBytes
	if raw := q.Get("max_bytes"); raw != "" {
		if parsed, err := strconv.ParseUint(raw, 10, 64); err == nil && parsed > 0 {
			maxBytes = parsed
		}
	}
	meta, rawBytes, err := h.svc.GetRepoBlob(r.Context(), org, repo, ref, repoPath, maxBytes)
	if err != nil {
		writeError(w, err)
		return
	}
	if strings.EqualFold(q.Get("raw"), "true") {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment; filename=\""+strings.ReplaceAll(meta.Name, `"`, "")+"\"")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawBytes) //nolint:gosec // raw git blob served as sandboxed attachment with nosniff
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (h *Handler) handleGetRepoBlame(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	org := r.PathValue("org")
	repo := r.PathValue("repo")
	ref := q.Get("ref")
	repoPath := q.Get("path")
	if refPath := q.Get("ref_path"); refPath != "" {
		resolved, err := h.svc.ResolveRepoRefPath(r.Context(), org, repo, refPath)
		if err != nil {
			writeError(w, err)
			return
		}
		ref = resolved.Ref
		repoPath = resolved.Path
	}
	resp, err := h.svc.GetRepoBlame(r.Context(), org, repo, ref, repoPath)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleGetRepoReadme(w http.ResponseWriter, r *http.Request) {
	resp, err := h.svc.GetRepoReadme(r.Context(), r.PathValue("org"), r.PathValue("repo"), r.URL.Query().Get("ref"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleGetRepoCommits(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var limit uint32
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || n == 0 {
			writeError(w, ErrInvalidArgument)
			return
		}
		limit = uint32(n)
	}
	resp, err := h.svc.GetRepoCommits(r.Context(), r.PathValue("org"), r.PathValue("repo"), q.Get("ref"), q.Get("path"), limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleCreateOrgRepo(w http.ResponseWriter, r *http.Request) {
	var in CreateRepositoryInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	callerID, bearer := extractCallerIdentity(r)
	in.CallerUsername = strings.TrimSpace(r.Header.Get("X-Stravin-Username"))
	in.CallerEmail = strings.TrimSpace(r.Header.Get("X-Stravin-Email"))
	resp, err := h.svc.CreateRepository(r.Context(), r.PathValue("org"), callerID, bearer, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *Handler) handleUpdateOrgRepo(w http.ResponseWriter, r *http.Request) {
	var in UpdateRepositoryInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	callerID, bearer := extractCallerIdentity(r)
	repo, err := h.svc.UpdateRepository(r.Context(), r.PathValue("org"), r.PathValue("repo"), callerID, bearer, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repo)
}

func (h *Handler) handleMoveOrgRepo(w http.ResponseWriter, r *http.Request) {
	var in MoveRepositoryInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	callerID, bearer := extractCallerIdentity(r)
	repo, err := h.svc.MoveRepository(r.Context(), r.PathValue("org"), r.PathValue("repo"), callerID, bearer, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repo)
}

func (h *Handler) handleCreateOrgPropertyDefinition(w http.ResponseWriter, r *http.Request) {
	var in CreateOrgPropertyDefinitionInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	callerID, bearer := extractCallerIdentity(r)
	def, err := h.svc.CreateOrgPropertyDefinition(r.Context(), r.PathValue("org"), callerID, bearer, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, def)
}

func (h *Handler) handleListOrgPropertyDefinitions(w http.ResponseWriter, r *http.Request) {
	callerID, bearer := extractCallerIdentity(r)
	includeAncestors := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_ancestors")), "true")
	defs, err := h.svc.ListOrgPropertyDefinitions(r.Context(), r.PathValue("org"), callerID, bearer, includeAncestors)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"properties": defs})
}

func (h *Handler) handleGetOrgPropertyDefinition(w http.ResponseWriter, r *http.Request) {
	callerID, bearer := extractCallerIdentity(r)
	def, err := h.svc.GetOrgPropertyDefinition(r.Context(), r.PathValue("org"), r.PathValue("name"), callerID, bearer)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, def)
}

func (h *Handler) handleUpdateOrgPropertyDefinition(w http.ResponseWriter, r *http.Request) {
	var in UpdateOrgPropertyDefinitionInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	callerID, bearer := extractCallerIdentity(r)
	def, err := h.svc.UpdateOrgPropertyDefinition(r.Context(), r.PathValue("org"), r.PathValue("name"), callerID, bearer, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, def)
}

func (h *Handler) handleDeleteOrgPropertyDefinition(w http.ResponseWriter, r *http.Request) {
	callerID, bearer := extractCallerIdentity(r)
	if err := h.svc.DeleteOrgPropertyDefinition(r.Context(), r.PathValue("org"), r.PathValue("name"), callerID, bearer); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleGetRepoCustomProperties(w http.ResponseWriter, r *http.Request) {
	props, err := h.svc.GetRepoCustomProperties(r.Context(), r.PathValue("org"), r.PathValue("repo"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"properties": props})
}

func (h *Handler) handleUpdateRepoCustomProperties(replace bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in UpdateRepoCustomPropertiesInput
		if err := decodeJSON(r, &in); err != nil {
			writeError(w, err)
			return
		}
		in.Replace = replace
		callerID, bearer := extractCallerIdentity(r)
		repo, err := h.svc.UpdateRepoCustomProperties(r.Context(), r.PathValue("org"), r.PathValue("repo"), callerID, bearer, in)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"repo_id":    repo.ID,
			"full_name":  repo.FullName,
			"properties": repo.CustomProperties,
		})
	}
}

func (h *Handler) handleDeleteOrgRepo(w http.ResponseWriter, r *http.Request) {
	callerID, bearer := extractCallerIdentity(r)
	if err := h.svc.DeleteRepository(r.Context(), r.PathValue("org"), r.PathValue("repo"), callerID, bearer); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleCascadeDeleteOrgRepos(w http.ResponseWriter, r *http.Request) {
	tid, err := tenant.FromContext(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	orgSlug := r.PathValue("org")
	deleted, err := h.svc.CascadeDeleteOrgRepos(r.Context(), tid, orgSlug)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"org_slug":      strings.ToLower(strings.TrimSpace(orgSlug)),
		"deleted_count": deleted,
	})
}

func extractCallerIdentity(r *http.Request) (principalID, bearerToken string) {
	principalID = strings.TrimSpace(r.Header.Get("X-Stravin-Actor-ID"))
	if principalID == "" {
		principalID = strings.TrimSpace(r.Header.Get("X-Stravin-Principal-ID"))
	}
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		bearerToken = strings.TrimSpace(authz[7:])
	}
	return principalID, bearerToken
}

func decodeJSON(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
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

func writeError(w http.ResponseWriter, err error) {
	var scopeErr *PolicyScopeRequiredError
	if errors.As(err, &scopeErr) {
		body := map[string]any{
			"code":  scopeErr.Code,
			"error": scopeErr.Error(),
		}
		if len(scopeErr.DroppedRulesets) > 0 {
			body["dropped_rulesets"] = scopeErr.DroppedRulesets
		}
		writeJSON(w, http.StatusForbidden, body)
		return
	}
	if errors.Is(err, ErrPolicyScopeRequired) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"code":  codePolicyScopeRequire,
			"error": err.Error(),
		})
		return
	}
	if errors.Is(err, ErrGateUnavailable) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"code":  "GATE_UNAVAILABLE",
			"error": "Merging is temporarily unavailable",
		})
		return
	}
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrInvalidArgument), errors.Is(err, tenant.ErrMissingTenant):
		code = http.StatusBadRequest
	case errors.Is(err, ErrUnauthorized):
		code = http.StatusUnauthorized
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrTenantMismatch):
		code = http.StatusForbidden
	case errors.Is(err, ErrConflict), errors.Is(err, ErrInvalidState), errors.Is(err, ErrStackCycle), errors.Is(err, ErrStackNeedsRebase), errors.Is(err, ErrHeadOIDMismatch):
		code = http.StatusConflict
	case errors.Is(err, ErrPolicyBlocked), errors.Is(err, ErrSelfApprovalForbidden):
		code = http.StatusUnprocessableEntity
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
