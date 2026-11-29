package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"stravin.dev/platform/pkg/rbac"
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

type stubGateRBACChecker struct {
	roles map[string]string // principal|repo -> highest role
}

func (s *stubGateRBACChecker) CheckPermission(_ context.Context, _, principalID, repoID, minimumRole string) (bool, error) {
	rank := map[string]int{
		rbac.RoleRead:       1,
		rbac.RoleWrite:      2,
		rbac.RoleMaintainer: 3,
		rbac.RoleAdmin:      4,
		rbac.RoleOwner:      5,
	}
	got := rank[s.roles[principalID+"|"+repoID]]
	want := rank[minimumRole]
	return want > 0 && got >= want, nil
}

func TestHTTPHandler_BranchPoliciesOrgAndNestedOrgRBAC(t *testing.T) {
	checker := &stubGateRBACChecker{
		roles: map[string]string{
			"usr_admin|hello/bar":       rbac.RoleAdmin,
			"usr_read|hello/bar":        rbac.RoleRead,
			"usr_admin|hello/world/bar": rbac.RoleAdmin,
			"usr_read|hello/world/bar":  rbac.RoleRead,
		},
	}
	svc := NewService(NewMemoryStore())
	handler := NewHandler(svc, WithRBACChecker(checker))

	for _, repoID := range []string{"hello/bar", "hello/world/bar"} {
		t.Run(repoID, func(t *testing.T) {
			escaped := url.PathEscape(repoID)

			doReq := func(method, path, actor string, body any) *httptest.ResponseRecorder {
				var buf bytes.Buffer
				if body != nil {
					_ = json.NewEncoder(&buf).Encode(body)
				}
				r := httptest.NewRequest(method, path, &buf)
				r.Header.Set(tenant.HeaderName, "default")
				if actor != "" {
					r.Header.Set(rbac.ActorHeaderName, actor)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				return w
			}

			// Missing actor -> 401
			if w := doReq(http.MethodGet, "/v1/repos/"+escaped+"/policies", "", nil); w.Code != http.StatusUnauthorized {
				t.Fatalf("GET policies without actor = %d, want 401", w.Code)
			}

			// Empty list returns JSON array [], never null
			w := doReq(http.MethodGet, "/v1/repos/"+escaped+"/policies", "usr_read", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("GET policies (empty) = %d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), `"policies":[]`) {
				t.Fatalf("expected non-null empty policies array, got %s", w.Body.String())
			}

			// Missing branch policy returns 404
			if w := doReq(http.MethodGet, "/v1/repos/"+escaped+"/policies/main", "usr_read", nil); w.Code != http.StatusNotFound {
				t.Fatalf("GET missing policy = %d (%s), want 404", w.Code, w.Body.String())
			}

			// RoleRead cannot PUT branch policy -> 403
			mqFalse := false
			in := SetBranchPolicyInput{
				BranchPattern:     "main",
				RequiredApprovals: 1,
				MergeQueueEnabled: &mqFalse,
			}
			if w := doReq(http.MethodPut, "/v1/repos/"+escaped+"/policies", "usr_read", in); w.Code != http.StatusForbidden {
				t.Fatalf("PUT policy as reader = %d, want 403", w.Code)
			}

			// RoleAdmin can PUT branch policy -> 200
			w = doReq(http.MethodPut, "/v1/repos/"+escaped+"/policies", "usr_admin", in)
			if w.Code != http.StatusOK {
				t.Fatalf("PUT policy as admin = %d (%s), want 200", w.Code, w.Body.String())
			}

			// RoleRead can GET the saved policy -> 200
			w = doReq(http.MethodGet, "/v1/repos/"+escaped+"/policies/main", "usr_read", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("GET saved policy = %d (%s), want 200", w.Code, w.Body.String())
			}
			var got BranchPolicy
			if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
				t.Fatalf("decode policy: %v", err)
			}
			if got.RepoID != repoID || got.BranchPattern != "main" || got.RequiredApprovals != 1 || got.MergeQueueEnabled {
				t.Fatalf("unexpected policy: %+v", got)
			}
		})
	}
}
