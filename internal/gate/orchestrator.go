package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

// GateBuildRequest is the synchronous Gate -> Run speculative build contract (run-gate.md §4.1).
type GateBuildRequest struct {
	IdempotencyKey    string          `json:"idempotency_key"`
	TenantID          string          `json:"tenant_id"`
	RepoID            string          `json:"repo_id"`
	QueueEntryID      string          `json:"queue_entry_id"`
	TargetRef         string          `json:"target_ref"`
	SpeculativeRef    string          `json:"speculative_ref"`
	CommitOID         string          `json:"commit_oid"`
	TreeOID           string          `json:"tree_oid"`
	PolicyVersion     string          `json:"policy_version"`
	RequiredChecks    []RequiredCheck `json:"required_checks"`
	Priority          QueuePriority   `json:"priority"`
	AllowTreeOIDReuse bool            `json:"allow_tree_oid_reuse"`
	TimeoutSeconds    int             `json:"timeout_seconds"`
}

// GateBuildResponse is returned by stravin-run on POST /v1/gate-builds.
type GateBuildResponse struct {
	BatchRunID      string   `json:"batch_run_id"`
	ReusedChecks    []string `json:"reused_checks,omitempty"`
	ScheduledChecks []string `json:"scheduled_checks,omitempty"`
}

// CancelGateBuildRequest is the Gate -> Run fast-cancel payload (run-gate.md §4.2, <200ms SLA).
type CancelGateBuildRequest struct {
	TenantID             string `json:"tenant_id"`
	RepoID               string `json:"repo_id"`
	BatchRunID           string `json:"batch_run_id"`
	QueueEntryID         string `json:"queue_entry_id"`
	Reason               string `json:"reason"`
	SupersededByCommitID string `json:"superseded_by_commit_oid,omitempty"`
}

// GateBuildStatus is returned by stravin-run reconciliation pull GET /v1/gate-builds/{batch_run_id}.
type GateBuildStatus struct {
	BatchRunID     string            `json:"batch_run_id"`
	OverallVerdict VerdictConclusion `json:"overall_verdict"`
	Verdicts       []*GateVerdict    `json:"verdicts,omitempty"`
}

// RunClient is the mockable seam between Stravin Gate and Stravin Run.
type RunClient interface {
	TriggerGateBuild(ctx context.Context, req GateBuildRequest) (*GateBuildResponse, error)
	CancelGateBuild(ctx context.Context, req CancelGateBuildRequest) error
	GetGateBuild(ctx context.Context, tenantID, batchRunID string) (*GateBuildStatus, error)
}

// ComputeMergeTreeRequest mirrors stravin.core.v1.GateOps.ComputeMergeTree (core-gate.md §4.3).
type ComputeMergeTreeRequest struct {
	TenantID      string   `json:"tenant_id"`
	RepoID        string   `json:"repo_id"`
	BaseOID       string   `json:"base_oid"`
	HeadOIDs      []string `json:"head_oids"`
	Strategy      string   `json:"strategy"`
	TargetRef     string   `json:"target_ref"`
	CommitMessage string   `json:"commit_message,omitempty"`
}

// ComputeMergeTreeResponse holds the computed speculative commit and tree OIDs.
type ComputeMergeTreeResponse struct {
	Conflict       bool     `json:"conflict"`
	ConflictPaths  []string `json:"conflict_paths,omitempty"`
	MergeCommitOID string   `json:"merge_commit_oid"`
	MergeTreeOID   string   `json:"merge_tree_oid"`
}

// RefTransition represents a single atomic ref CAS transition.
type RefTransition struct {
	RefName string `json:"ref_name"`
	OldOID  string `json:"old_oid"`
	NewOID  string `json:"new_oid"`
}

// AtomicRefCASRequest mirrors stravin.core.v1.GateOps.AtomicRefCAS (max 45 refs).
type AtomicRefCASRequest struct {
	TenantID       string          `json:"tenant_id"`
	RepoID         string          `json:"repo_id"`
	ExpectedEpoch  uint64          `json:"expected_epoch"`
	IdempotencyKey string          `json:"idempotency_key"`
	Updates        []RefTransition `json:"updates"`
	MergeToken     string          `json:"merge_token,omitempty"`
}

// AtomicRefCASResponse reports the committed OID after an atomic branch advance.
type AtomicRefCASResponse struct {
	CommittedOID string `json:"committed_oid"`
	FastForward  bool   `json:"fast_forward"`
}

// CoreClient is the mockable seam between Stravin Gate and Stravin Core (GateOps).
type CoreClient interface {
	GetBranchHead(ctx context.Context, tenantID, repoID, targetBranch string) (headOID string, epoch uint64, err error)
	ComputeMergeTree(ctx context.Context, req ComputeMergeTreeRequest) (*ComputeMergeTreeResponse, error)
	AtomicRefCAS(ctx context.Context, req AtomicRefCASRequest) (*AtomicRefCASResponse, error)
}

// RetargetPRBaseRequest notifies Stravin Review to retarget a child PR in BOTTOM_UP_CASCADE mode.
type RetargetPRBaseRequest struct {
	TenantID              string `json:"tenant_id"`
	RepoID                string `json:"repo_id"`
	PullRequestID         string `json:"pull_request_id"`
	StackID               string `json:"stack_id"`
	PreviousBaseRef       string `json:"previous_base_ref"`
	NewBaseRef            string `json:"new_base_ref"`
	ParentMergedCommitOID string `json:"parent_merged_commit_oid"`
}

// ReviewClient is the optional seam for BOTTOM_UP_CASCADE base retargeting notifications.
type ReviewClient interface {
	RetargetPRBase(ctx context.Context, req RetargetPRBaseRequest) error
}

// QueueWorkflowKey uniquely identifies a per-(tenant, repo, target_branch) Temporal merge-queue workflow.
type QueueWorkflowKey struct {
	TenantID     string
	RepoID       string
	TargetBranch string
}

// WorkflowID returns the deterministic Temporal workflow ID for this queue.
func (k QueueWorkflowKey) WorkflowID() string {
	return fmt.Sprintf("gate-mq:%s:%s:%s", k.TenantID, k.RepoID, NormalizeBranchName(k.TargetBranch))
}

// QueueSignalType classifies signals sent to the Temporal merge-queue workflow.
type QueueSignalType string

const (
	SignalEnqueue      QueueSignalType = "ENQUEUE"
	SignalEvict        QueueSignalType = "EVICT"
	SignalVerdict      QueueSignalType = "VERDICT"
	SignalRefDrift     QueueSignalType = "REF_DRIFT"
	SignalQueueResumed QueueSignalType = "QUEUE_RESUMED"
)

// QueueSignal carries an idempotent signal into the queue orchestrator.
type QueueSignal struct {
	Type         QueueSignalType         `json:"type"`
	QueueEntryID string                  `json:"queue_entry_id,omitempty"`
	Reason       string                  `json:"reason,omitempty"`
	BatchPlan    *SpeculativeBatchPlan   `json:"batch_plan,omitempty"`
	CancelReq    *CancelGateBuildRequest `json:"cancel_req,omitempty"`
	Verdict      *GateVerdict            `json:"verdict,omitempty"`
	MergeInput   *MergeExecutionInput    `json:"merge_input,omitempty"`
	NewBaseOID   string                  `json:"new_base_oid,omitempty"`
}

// SpeculativeBatchPlan is the input to the speculative batch execution activity.
type SpeculativeBatchPlan struct {
	WorkflowID     string
	Policy         *BranchPolicy
	Entry          *MergeQueueEntry
	BaseCommitOID  string
	HeadOIDs       []string
	ReusedChecks   []string
	ChecksToRun    []RequiredCheck
	SpeculativeRef string
}

// SpeculativeBatchResult is the output of building and triggering a speculative batch.
type SpeculativeBatchResult struct {
	Conflict             bool
	ConflictPaths        []string
	SpeculativeCommitOID string
	SpeculativeTreeOID   string
	BatchRunID           string
	ReusedChecks         []string
	ScheduledChecks      []string
}

// MergeExecutionInput is the input to the atomic merge activity.
type MergeExecutionInput struct {
	TenantID       string
	RepoID         string
	TargetBranch   string
	BaseCommitOID  string
	TargetOID      string
	ExpectedEpoch  uint64
	IdempotencyKey string
	FastForward    bool
	MergeToken     string
}

// QueueOrchestrator abstracts Temporal merge-queue workflow and activity orchestration
// (GoF Bridge/Strategy) so deterministic unit tests and Temporal SDK workers share one contract.
type QueueOrchestrator interface {
	SignalQueue(ctx context.Context, key QueueWorkflowKey, sig QueueSignal) (string, error)
	ExecuteSpeculativeBatch(ctx context.Context, plan SpeculativeBatchPlan) (*SpeculativeBatchResult, error)
	CancelSpeculativeBatch(ctx context.Context, req CancelGateBuildRequest) error
	ExecuteAtomicMerge(ctx context.Context, in MergeExecutionInput) (*AtomicRefCASResponse, error)
}

// TemporalQueueOrchestrator implements QueueOrchestrator with a deterministic workflow/activity
// state machine backed by CoreClient and RunClient.
type TemporalQueueOrchestrator struct {
	core CoreClient
	run  RunClient

	mu      sync.Mutex
	signals map[string][]QueueSignal
}

// NewTemporalQueueOrchestrator constructs a deterministic queue orchestrator.
func NewTemporalQueueOrchestrator(core CoreClient, run RunClient) *TemporalQueueOrchestrator {
	if core == nil {
		core = NewLocalCoreClient()
	}
	if run == nil {
		run = NewLocalRunClient()
	}
	return &TemporalQueueOrchestrator{
		core:    core,
		run:     run,
		signals: make(map[string][]QueueSignal),
	}
}

// SignalQueue records a deterministic workflow signal and returns the Temporal workflow ID.
func (o *TemporalQueueOrchestrator) SignalQueue(_ context.Context, key QueueWorkflowKey, sig QueueSignal) (string, error) {
	wfID := key.WorkflowID()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.signals[wfID] = append(o.signals[wfID], sig)
	return wfID, nil
}

// RecordedSignals returns a copy of signals delivered to a workflow (useful for observability/tests).
func (o *TemporalQueueOrchestrator) RecordedSignals(key QueueWorkflowKey) []QueueSignal {
	o.mu.Lock()
	defer o.mu.Unlock()
	src := o.signals[key.WorkflowID()]
	return append([]QueueSignal(nil), src...)
}

// ExecuteSpeculativeBatch runs the ComputeMergeTree activity and, if checks remain, triggers stravin-run.
func (o *TemporalQueueOrchestrator) ExecuteSpeculativeBatch(ctx context.Context, plan SpeculativeBatchPlan) (*SpeculativeBatchResult, error) {
	mergeResp, err := o.core.ComputeMergeTree(ctx, ComputeMergeTreeRequest{
		TenantID:  plan.Entry.TenantID,
		RepoID:    plan.Entry.RepoID,
		BaseOID:   plan.BaseCommitOID,
		HeadOIDs:  plan.HeadOIDs,
		Strategy:  "merge",
		TargetRef: plan.SpeculativeRef,
	})
	if err != nil {
		return nil, fmt.Errorf("compute speculative merge tree: %w", err)
	}
	if mergeResp.Conflict {
		return &SpeculativeBatchResult{
			Conflict:      true,
			ConflictPaths: mergeResp.ConflictPaths,
		}, nil
	}

	res := &SpeculativeBatchResult{
		SpeculativeCommitOID: mergeResp.MergeCommitOID,
		SpeculativeTreeOID:   mergeResp.MergeTreeOID,
		ReusedChecks:         append([]string(nil), plan.ReusedChecks...),
	}

	if len(plan.ChecksToRun) == 0 {
		return res, nil
	}

	idempKey := fmt.Sprintf("%s:%s:%s:%s", plan.Entry.TenantID, plan.Entry.RepoID, plan.Entry.ID, mergeResp.MergeCommitOID)
	runResp, err := o.run.TriggerGateBuild(ctx, GateBuildRequest{
		IdempotencyKey:    idempKey,
		TenantID:          plan.Entry.TenantID,
		RepoID:            plan.Entry.RepoID,
		QueueEntryID:      plan.Entry.ID,
		TargetRef:         "refs/heads/" + NormalizeBranchName(plan.Entry.TargetBranch),
		SpeculativeRef:    plan.SpeculativeRef,
		CommitOID:         mergeResp.MergeCommitOID,
		TreeOID:           mergeResp.MergeTreeOID,
		PolicyVersion:     plan.Policy.PolicyVersion,
		RequiredChecks:    plan.ChecksToRun,
		Priority:          plan.Entry.Priority,
		AllowTreeOIDReuse: plan.Policy.AllowTreeOIDReuse,
		TimeoutSeconds:    plan.Policy.TimeoutSeconds,
	})
	if err != nil {
		return nil, fmt.Errorf("trigger stravin-run gate build: %w", err)
	}
	res.BatchRunID = runResp.BatchRunID
	res.ReusedChecks = append(res.ReusedChecks, runResp.ReusedChecks...)
	res.ScheduledChecks = append([]string(nil), runResp.ScheduledChecks...)
	return res, nil
}

// CancelSpeculativeBatch invokes stravin-run's fast-cancel endpoint bounded by FastCancelTimeout (<200ms).
func (o *TemporalQueueOrchestrator) CancelSpeculativeBatch(ctx context.Context, req CancelGateBuildRequest) error {
	if strings.TrimSpace(req.BatchRunID) == "" {
		return nil
	}
	cancelCtx, cancel := context.WithTimeout(ctx, FastCancelTimeout)
	defer cancel()
	return o.run.CancelGateBuild(cancelCtx, req)
}

// ExecuteAtomicMerge lands the verified commit onto target_branch via Core AtomicRefCAS.
func (o *TemporalQueueOrchestrator) ExecuteAtomicMerge(ctx context.Context, in MergeExecutionInput) (*AtomicRefCASResponse, error) {
	updates := []RefTransition{
		{
			RefName: "refs/heads/" + NormalizeBranchName(in.TargetBranch),
			OldOID:  in.BaseCommitOID,
			NewOID:  in.TargetOID,
		},
	}
	if len(updates) > MaxAtomicRefUpdates {
		return nil, ErrAtomicLimitExceed
	}
	return o.core.AtomicRefCAS(ctx, AtomicRefCASRequest{
		TenantID:       in.TenantID,
		RepoID:         in.RepoID,
		ExpectedEpoch:  in.ExpectedEpoch,
		IdempotencyKey: in.IdempotencyKey,
		Updates:        updates,
	})
}

// LocalCoreClient is a deterministic in-memory CoreClient for local dev and unit tests.
type LocalCoreClient struct {
	mu    sync.RWMutex
	heads map[string]string
	epoch uint64
}

// NewLocalCoreClient constructs a LocalCoreClient starting at epoch 1.
func NewLocalCoreClient() *LocalCoreClient {
	return &LocalCoreClient{
		heads: make(map[string]string),
		epoch: 1,
	}
}

func branchKey(tenantID, repoID, branch string) string {
	return tenantID + "\x00" + repoID + "\x00" + NormalizeBranchName(branch)
}

// SetBranchHead seeds a target branch head OID in local mode.
func (c *LocalCoreClient) SetBranchHead(tenantID, repoID, branch, headOID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.heads[branchKey(tenantID, repoID, branch)] = headOID
}

func (c *LocalCoreClient) GetBranchHead(_ context.Context, tenantID, repoID, targetBranch string) (string, uint64, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	key := branchKey(tenantID, repoID, targetBranch)
	if oid, ok := c.heads[key]; ok {
		return oid, c.epoch, nil
	}
	sum := sha256.Sum256([]byte("base:" + key))
	return hex.EncodeToString(sum[:20]), c.epoch, nil
}

func (c *LocalCoreClient) ComputeMergeTree(_ context.Context, req ComputeMergeTreeRequest) (*ComputeMergeTreeResponse, error) {
	commitSum := sha256.Sum256([]byte("commit:" + req.BaseOID + ":" + strings.Join(req.HeadOIDs, ",")))
	treeSum := sha256.Sum256([]byte("tree:" + req.BaseOID + ":" + strings.Join(req.HeadOIDs, ",")))
	return &ComputeMergeTreeResponse{
		MergeCommitOID: hex.EncodeToString(commitSum[:20]),
		MergeTreeOID:   hex.EncodeToString(treeSum[:20]),
	}, nil
}

func (c *LocalCoreClient) AtomicRefCAS(_ context.Context, req AtomicRefCASRequest) (*AtomicRefCASResponse, error) {
	if len(req.Updates) == 0 {
		return nil, fmt.Errorf("%w: no ref updates provided", ErrInvalidArgument)
	}
	if len(req.Updates) > MaxAtomicRefUpdates {
		return nil, ErrAtomicLimitExceed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.ExpectedEpoch != 0 && req.ExpectedEpoch != c.epoch {
		return nil, ErrEpochConflict
	}
	for _, u := range req.Updates {
		key := branchKey(req.TenantID, req.RepoID, u.RefName)
		if cur, ok := c.heads[key]; ok && u.OldOID != "" && cur != u.OldOID {
			return nil, fmt.Errorf("%w: %s expected %s got %s", ErrRefConflict, u.RefName, u.OldOID, cur)
		}
		c.heads[key] = u.NewOID
	}
	return &AtomicRefCASResponse{
		CommittedOID: req.Updates[0].NewOID,
		FastForward:  true,
	}, nil
}

// LocalRunClient is a deterministic in-memory RunClient for local dev and tests.
type LocalRunClient struct {
	mu      sync.Mutex
	builds  map[string]GateBuildRequest
	cancels []CancelGateBuildRequest
}

// NewLocalRunClient constructs a LocalRunClient.
func NewLocalRunClient() *LocalRunClient {
	return &LocalRunClient{
		builds: make(map[string]GateBuildRequest),
	}
}

func (c *LocalRunClient) TriggerGateBuild(_ context.Context, req GateBuildRequest) (*GateBuildResponse, error) {
	batchRunID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.builds[batchRunID] = req
	c.mu.Unlock()

	scheduled := make([]string, 0, len(req.RequiredChecks))
	for _, rc := range req.RequiredChecks {
		scheduled = append(scheduled, rc.CheckName)
	}
	return &GateBuildResponse{
		BatchRunID:      "br_" + batchRunID,
		ScheduledChecks: scheduled,
	}, nil
}

func (c *LocalRunClient) CancelGateBuild(_ context.Context, req CancelGateBuildRequest) error {
	c.mu.Lock()
	c.cancels = append(c.cancels, req)
	c.mu.Unlock()
	return nil
}

func (c *LocalRunClient) GetGateBuild(_ context.Context, _, batchRunID string) (*GateBuildStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.builds[strings.TrimPrefix(batchRunID, "br_")]; !ok {
		return nil, ErrNotFound
	}
	return &GateBuildStatus{BatchRunID: batchRunID}, nil
}

// GetCommitChecks implements CommitChecksProvider for local in-memory tests.
func (c *LocalRunClient) GetCommitChecks(_ context.Context, _, _, _ string) ([]CommitCheckFact, int64, error) {
	return nil, 0, nil
}

const internalTokenHeaderName = "X-Stravin-Internal-Token" //nolint:gosec // G101: HTTP header name, not a credential

// HTTPRunClient calls stravin-run over HTTP with mandatory X-Stravin-Tenant-ID propagation.
type HTTPRunClient struct {
	BaseURL       string
	Client        *http.Client
	InternalToken string
}

// NewHTTPRunClient creates an HTTP adapter for stravin-run.
func NewHTTPRunClient(baseURL string) *HTTPRunClient {
	return &HTTPRunClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  telemetry.NewHTTPClient(5 * time.Second),
	}
}

func (c *HTTPRunClient) TriggerGateBuild(ctx context.Context, req GateBuildRequest) (*GateBuildResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/gate-builds", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(tenant.HeaderName, req.TenantID)
	httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	telemetry.InjectHTTP(ctx, httpReq)

	resp, err := c.Client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("stravin-run trigger gate build returned status %d", resp.StatusCode)
	}
	var out GateBuildResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *HTTPRunClient) CancelGateBuild(ctx context.Context, req CancelGateBuildRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/v1/gate-builds/%s/cancel", c.BaseURL, req.BatchRunID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(tenant.HeaderName, req.TenantID)
	telemetry.InjectHTTP(ctx, httpReq)

	resp, err := c.Client.Do(httpReq)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("stravin-run cancel gate build returned status %d", resp.StatusCode)
	}
	return nil
}

func (c *HTTPRunClient) GetGateBuild(ctx context.Context, tenantID, batchRunID string) (*GateBuildStatus, error) {
	url := fmt.Sprintf("%s/v1/gate-builds/%s", c.BaseURL, batchRunID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set(tenant.HeaderName, tenantID)
	if actorID := actorIDFromContext(ctx); actorID != "" {
		httpReq.Header.Set(rbac.ActorHeaderName, actorID)
	}
	if tok := strings.TrimSpace(c.InternalToken); tok != "" {
		httpReq.Header.Set(internalTokenHeaderName, tok)
	}
	telemetry.InjectHTTP(ctx, httpReq)

	resp, err := c.Client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("stravin-run get gate build returned status %d", resp.StatusCode)
	}
	var out GateBuildStatus
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetCommitChecks queries stravin-run GET /v1/repos/{repo_id}/commits/{commit_oid}/checks (ADR-0007 / P2.2).
func (c *HTTPRunClient) GetCommitChecks(ctx context.Context, tenantID, repoID, commitOID string) ([]CommitCheckFact, int64, error) {
	endpoint := fmt.Sprintf("%s/v1/repos/%s/commits/%s/checks",
		c.BaseURL,
		url.PathEscape(strings.TrimSpace(repoID)),
		url.PathEscape(strings.TrimSpace(commitOID)),
	)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //nolint:gosec // operator-configured stravin-run URL
	if err != nil {
		return nil, 0, err
	}
	httpReq.Header.Set(tenant.HeaderName, tenantID)
	if actorID := actorIDFromContext(ctx); actorID != "" {
		httpReq.Header.Set(rbac.ActorHeaderName, actorID)
	}
	if tok := strings.TrimSpace(c.InternalToken); tok != "" {
		httpReq.Header.Set(internalTokenHeaderName, tok)
	}
	telemetry.InjectHTTP(ctx, httpReq)

	resp, err := c.Client.Do(httpReq) //nolint:gosec // operator-configured stravin-run endpoint
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, 0, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, 0, fmt.Errorf("stravin-run get commit checks returned status %d", resp.StatusCode)
	}
	var body struct {
		ChecksStateRev int64             `json:"checks_state_rev"`
		Checks         []CommitCheckFact `json:"checks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, 0, err
	}
	return body.Checks, body.ChecksStateRev, nil
}
