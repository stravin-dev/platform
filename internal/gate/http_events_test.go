package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

type stubEligibilityProvider struct {
	fn func(ctx context.Context, req EligibilityRequest) (*EligibilitySnapshot, error)
}

func (s *stubEligibilityProvider) GetPREligibility(ctx context.Context, req EligibilityRequest) (*EligibilitySnapshot, error) {
	return s.fn(ctx, req)
}

func TestHTTPHandler_EndToEndAndTenantMiddleware(t *testing.T) {
	pubSpy := &spyPublisher{}
	elig := &stubEligibilityProvider{
		fn: func(_ context.Context, req EligibilityRequest) (*EligibilitySnapshot, error) {
			snap := approvedEligibility(req.HeadCommitOID)
			return &snap, nil
		},
	}
	svc := NewService(NewMemoryStore(), WithEventPublisher(pubSpy), WithEligibilityProvider(elig))
	handler := NewHandler(svc)

	// Health checks do not require tenant header.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status=%d, want 200", rec.Code)
	}

	// Missing X-Stravin-Tenant-ID rejected by tenant.HTTPMiddleware.
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/monorepo/policies", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing tenant header status=%d, want 400", rec.Code)
	}

	doJSON := func(method, path, tenantID string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		r := httptest.NewRequest(method, path, &buf)
		if tenantID != "" {
			r.Header.Set(tenant.HeaderName, tenantID)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// 1. Set branch policy.
	w := doJSON(http.MethodPut, "/v1/repos/monorepo/policies", "acme", SetBranchPolicyInput{
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "ci", AppID: RunSourceID}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT policy status=%d body=%s", w.Code, w.Body.String())
	}
	var policy BranchPolicy
	if err := json.NewDecoder(w.Body).Decode(&policy); err != nil {
		t.Fatalf("decode policy: %v", err)
	}

	// 2. Evaluate policy (ineligible -> 422).
	w = doJSON(http.MethodPost, "/v1/policies/evaluate", "acme", EvaluatePolicyInput{
		RepoID:       "monorepo",
		TargetBranch: "main",
		CommitOID:    "oid_1",
		Eligibility:  EligibilitySnapshot{IsDraft: true},
	})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST evaluate (draft) status=%d, want 422", w.Code)
	}

	// 3. Enqueue PR -> 201 Created.
	w = doJSON(http.MethodPost, "/v1/queues/entries", "acme", EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_http_1",
		HeadCommitOID: "oid_http_1",
		EnqueuedBy:    "usr_alice",
		Eligibility:   approvedEligibility("oid_http_1"),
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("POST enqueue status=%d body=%s", w.Code, w.Body.String())
	}
	var entry MergeQueueEntry
	if err := json.NewDecoder(w.Body).Decode(&entry); err != nil {
		t.Fatalf("decode entry: %v", err)
	}

	// 4. Cross-tenant GET queue entry -> 404.
	w = doJSON(http.MethodGet, "/v1/queues/entries/"+entry.ID, "other-tenant", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET entry status=%d, want 404", w.Code)
	}

	// 5. Fetch batch and post passing verdict via HTTP -> merges PR.
	w = doJSON(http.MethodGet, "/v1/batches/"+entry.SpeculativeBatchID, "acme", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET batch status=%d body=%s", w.Code, w.Body.String())
	}
	var batchResp struct {
		Batch SpeculativeBatch `json:"batch"`
	}
	if err := json.NewDecoder(w.Body).Decode(&batchResp); err != nil {
		t.Fatalf("decode batch: %v", err)
	}

	w = doJSON(http.MethodPost, "/v1/verdicts", "acme", RecordVerdictInput{
		RepoID:        "monorepo",
		QueueEntryID:  entry.ID,
		BatchRunID:    batchResp.Batch.BatchRunID,
		CommitOID:     batchResp.Batch.SpeculativeCommitOID,
		TreeOID:       batchResp.Batch.SpeculativeTreeOID,
		PolicyVersion: policy.PolicyVersion,
		AppID:         RunSourceID,
		Source:        RunSourceID,
		RunnerPool:    DefaultGatePool,
		CheckName:     "ci",
		Conclusion:    VerdictPassed,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST verdict status=%d body=%s", w.Code, w.Body.String())
	}
	var vRes RecordVerdictResult
	if err := json.NewDecoder(w.Body).Decode(&vRes); err != nil {
		t.Fatalf("decode verdict result: %v", err)
	}
	if !vRes.Accepted || vRes.Action != "merged" {
		t.Fatalf("expected accepted+merged, got %+v", vRes)
	}
}

func TestRunVerdictConsumer_TenantBindingAndProcessing(t *testing.T) {
	svc := NewService(NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "acme")

	policy, err := svc.SetBranchPolicy(ctx, SetBranchPolicyInput{
		RepoID:            "monorepo",
		BranchPattern:     "main",
		RequiredApprovals: 1,
		RequiredChecks:    []RequiredCheck{{CheckName: "ci", AppID: RunSourceID}},
	})
	if err != nil {
		t.Fatalf("SetBranchPolicy error: %v", err)
	}
	entry, err := svc.EnqueuePR(ctx, EnqueuePRInput{
		RepoID:        "monorepo",
		TargetBranch:  "main",
		PullRequestID: "pr_nats_1",
		HeadCommitOID: "oid_nats_1",
		EnqueuedBy:    "usr_alice",
		Eligibility:   approvedEligibility("oid_nats_1"),
	})
	if err != nil {
		t.Fatalf("EnqueuePR error: %v", err)
	}
	batch, _, _ := svc.GetSpeculativeBatch(ctx, entry.SpeculativeBatchID)

	consumer := NewRunVerdictConsumer(svc, nil)

	// Subject tenant mismatch must be rejected.
	badPayload, _ := json.Marshal(RunVerdictEnvelope{
		EventID:   "evt_bad",
		EventType: "run.gate_check.completed",
		TenantID:  "acme",
		RepoID:    "monorepo",
		Data: RunVerdictData{
			QueueEntryID: entry.ID,
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.run.evil.monorepo.gate_check.completed", badPayload); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch, got %v", err)
	}

	// Valid verdict message advances and merges the entry.
	goodPayload, _ := json.Marshal(RunVerdictEnvelope{
		EventID:   "evt_good",
		EventType: "run.gate_check.completed",
		TenantID:  "acme",
		RepoID:    "monorepo",
		Data: RunVerdictData{
			QueueEntryID:  entry.ID,
			BatchRunID:    batch.BatchRunID,
			CommitOID:     batch.SpeculativeCommitOID,
			TreeOID:       batch.SpeculativeTreeOID,
			PolicyVersion: policy.PolicyVersion,
			AppID:         RunSourceID,
			Source:        RunSourceID,
			RunnerPool:    DefaultGatePool,
			CheckName:     "ci",
			Conclusion:    VerdictPassed,
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.run.acme.monorepo.gate_check.completed", goodPayload); err != nil {
		t.Fatalf("HandleMessage(good) error: %v", err)
	}
	entryAfter, _ := svc.GetQueueEntry(ctx, entry.ID)
	if entryAfter.State != EntryStateMerged {
		t.Fatalf("expected entry merged via JetStream verdict consumer, got %s", entryAfter.State)
	}
}
