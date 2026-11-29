package review

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type spyDeleteGitDataClient struct {
	*InMemoryGitDataClient
	calls []*DeleteRefRequest
}

func (s *spyDeleteGitDataClient) DeleteRef(ctx context.Context, req *DeleteRefRequest) (*DeleteRefResponse, error) {
	if req != nil {
		cp := *req
		s.calls = append(s.calls, &cp)
	}
	return s.InMemoryGitDataClient.DeleteRef(ctx, req)
}

type stubBranchGatePolicy struct {
	policy *GateBranchPolicy
	err    error
}

func (s *stubBranchGatePolicy) GetBranchPolicy(_ context.Context, _, _, _, _ string) (*GateBranchPolicy, error) {
	return s.policy, s.err
}

type mapRBACChecker struct {
	allowed map[string]bool
}

func (m *mapRBACChecker) CheckPermission(_ context.Context, _, actorID, repoID, minRole string) (bool, error) {
	return m.allowed[actorID+"|"+repoID+"|"+minRole], nil
}

func seedBranchDeleteRepo(t *testing.T, store *MemoryStore, gd *InMemoryGitDataClient, tenantID, ownerSlug, name, coreTenant, coreRepo string, extraBranches ...string) {
	t.Helper()
	ctx := tenant.WithTenant(context.Background(), tenantID)
	if err := store.CreateRepository(ctx, &Repository{
		ID:            "repo_" + name,
		TenantID:      tenantID,
		OwnerType:     RepoOwnerTypeOrg,
		OwnerSlug:     ownerSlug,
		Name:          name,
		FullName:      ownerSlug + "/" + name,
		CoreTenantID:  coreTenant,
		CoreRepoID:    coreRepo,
		Visibility:    RepoVisibilityPrivate,
		DefaultBranch: "main",
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if _, err := gd.InitRepo(tenant.WithTenant(context.Background(), coreTenant), &InitRepoRequest{
		TenantID:      coreTenant,
		RepoID:        coreRepo,
		DefaultBranch: "main",
		Files:         []InitFile{{Path: "README.md", Content: []byte("# hi\n")}},
	}); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	gd.mu.Lock()
	defer gd.mu.Unlock()
	repo := gd.repos[coreTenant+"/"+coreRepo]
	for _, b := range extraBranches {
		repo.refs = append(repo.refs, RefEntry{
			Name:      "refs/heads/" + b,
			ShortName: b,
			TargetOID: shortHexHash("branch", b),
			Kind:      "branch",
		})
	}
}

func TestCoreGitDataClient_DeleteRefWireContract(t *testing.T) {
	fake, addr, cleanup := startFakeCoreGRPCServer(t)
	defer cleanup()

	cc, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	defer func() { _ = cc.Close() }()

	client := NewCoreGitDataClient(cc, WithInternalGRPCToken("secret-token"))

	ctx := tenant.WithTenant(context.Background(), "acme")
	resp, err := client.DeleteRef(ctx, &DeleteRefRequest{
		TenantID:    "acme",
		RepoID:      "repo_123",
		RefName:     "feat/foo",
		ExpectedOID: "2222222222222222222222222222222222222222",
	})
	if err != nil {
		t.Fatalf("DeleteRef: %v", err)
	}
	if !resp.Deleted || resp.RefName != "feat/foo" || resp.PreviousOID == "" {
		t.Fatalf("unexpected DeleteRefResponse: %+v", resp)
	}
	if fake.lastDeleteReq == nil {
		t.Fatalf("expected server to receive DeleteRefRequest")
	}
	if fake.lastDeleteReq.TenantID != "acme" || fake.lastDeleteReq.RepoID != "repo_123" || fake.lastDeleteReq.RefName != "feat/foo" {
		t.Fatalf("unexpected wire request: %+v", fake.lastDeleteReq)
	}
	if fake.lastTenantHeader != "acme" || fake.lastRepoHeader != "repo_123" {
		t.Fatalf("unexpected gRPC metadata: tenant=%q repo=%q", fake.lastTenantHeader, fake.lastRepoHeader)
	}
	if fake.lastAuthHeader != "Bearer secret-token" {
		t.Fatalf("unexpected auth header: %q", fake.lastAuthHeader)
	}
}

func TestHTTPDeleteBranch_TopLevelNestedSlashAndSafetyChecks(t *testing.T) {
	store := NewMemoryStore()
	memGD := NewInMemoryGitDataClient()
	spyGD := &spyDeleteGitDataClient{InMemoryGitDataClient: memGD}
	gateStub := &stubBranchGatePolicy{}
	checker := &mapRBACChecker{
		allowed: map[string]bool{
			"writer|hello/bar|" + rbac.RoleWrite:       true,
			"writer|hello/world/bar|" + rbac.RoleWrite: true,
		},
	}

	seedBranchDeleteRepo(t, store, memGD, "default", "hello", "bar", "root_t", "core_bar", "feat/foo", "release/v1")
	seedBranchDeleteRepo(t, store, memGD, "default", "hello/world", "bar", "root_t", "core_nested_bar", "feat/foo")

	svc := NewService(store, WithGitDataClient(spyGD), WithGatePolicyClient(gateStub))
	handler := NewHandler(svc, WithRBACChecker(checker))

	sendDelete := func(rawTarget, actor string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, rawTarget, nil)
		req.Header.Set(tenant.HeaderName, "default")
		req.Header.Set(rbac.ActorHeaderName, actor)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Top-level repo (hello%2Fbar) + slash branch (feat/foo) succeeds.
	rec := sendDelete("/v1/repos/hello%2Fbar/branches/feat/foo", "writer")
	if rec.Code != http.StatusOK {
		t.Fatalf("top-level delete status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var delResp DeleteRefResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &delResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !delResp.Deleted || delResp.RefName != "refs/heads/feat/foo" {
		t.Fatalf("unexpected delete response: %+v", delResp)
	}
	if len(spyGD.calls) != 1 || spyGD.calls[0].TenantID != "root_t" || spyGD.calls[0].RepoID != "core_bar" || spyGD.calls[0].RefName != "feat/foo" {
		t.Fatalf("unexpected DeleteRef call: %+v", spyGD.calls)
	}

	// 2. Nested org repo (hello%2Fworld%2Fbar) + slash branch (feat/foo) succeeds via catalog CoreKeys().
	rec = sendDelete("/v1/repos/hello%2Fworld%2Fbar/branches/feat/foo", "writer")
	if rec.Code != http.StatusOK {
		t.Fatalf("nested delete status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if len(spyGD.calls) != 2 || spyGD.calls[1].TenantID != "root_t" || spyGD.calls[1].RepoID != "core_nested_bar" || spyGD.calls[1].RefName != "feat/foo" {
		t.Fatalf("unexpected nested DeleteRef call: %+v", spyGD.calls)
	}

	// 3. Default branch deletion is blocked with 409 Conflict.
	rec = sendDelete("/v1/repos/hello%2Fbar/branches/main", "writer")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "cannot delete default branch") {
		t.Fatalf("default branch delete status = %d body=%s, want 409 cannot delete default branch", rec.Code, rec.Body.String())
	}

	// 4. Protected branch deletion is blocked with 409 Conflict.
	gateStub.policy = &GateBranchPolicy{RepoID: "hello/bar", BranchPattern: "release/v1"}
	rec = sendDelete("/v1/repos/hello%2Fbar/branches/release/v1", "writer")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "cannot delete protected branch") {
		t.Fatalf("protected branch delete status = %d body=%s, want 409 cannot delete protected branch", rec.Code, rec.Body.String())
	}

	// 5. Gate 5xx / error fails closed (409 Conflict) and does NOT call Core DeleteRef.
	gateStub.policy = nil
	gateStub.err = errors.New("stravin-gate branch policy returned HTTP 503")
	beforeCalls := len(spyGD.calls)
	rec = sendDelete("/v1/repos/hello%2Fbar/branches/release/v1", "writer")
	if rec.Code != http.StatusConflict {
		t.Fatalf("gate 5xx delete status = %d body=%s, want 409", rec.Code, rec.Body.String())
	}
	if len(spyGD.calls) != beforeCalls {
		t.Fatalf("Core DeleteRef should not be called when gate policy check fails")
	}

	// 6. Unauthorized caller (outsider without RoleWrite) is rejected with 403 Forbidden.
	gateStub.err = nil
	rec = sendDelete("/v1/repos/hello%2Fbar/branches/release/v1", "outsider")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider delete status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}
}
