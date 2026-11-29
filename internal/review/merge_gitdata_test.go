package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"stravin.dev/platform/pkg/tenant"
)

type spyMergeGitDataClient struct {
	*InMemoryGitDataClient
	mu    sync.Mutex
	calls []MergeRefsRequest
	resp  *MergeRefsResponse
	err   error
}

func newSpyMergeGitDataClient(resp *MergeRefsResponse, err error) *spyMergeGitDataClient {
	return &spyMergeGitDataClient{
		InMemoryGitDataClient: NewInMemoryGitDataClient(),
		resp:                  resp,
		err:                   err,
	}
}

func (s *spyMergeGitDataClient) MergeRefs(ctx context.Context, req *MergeRefsRequest) (*MergeRefsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req != nil {
		s.calls = append(s.calls, *req)
	}
	if s.err != nil {
		return nil, s.err
	}
	if s.resp != nil {
		cp := *s.resp
		return &cp, nil
	}
	return s.InMemoryGitDataClient.MergeRefs(ctx, req)
}

func (s *spyMergeGitDataClient) lastCall() (MergeRefsRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.calls) == 0 {
		return MergeRefsRequest{}, false
	}
	return s.calls[len(s.calls)-1], true
}

func (s *spyMergeGitDataClient) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

type stubPrincipalResolver struct {
	ident PrincipalIdentity
	err   error
}

func (r *stubPrincipalResolver) ResolvePrincipal(_ context.Context, _, _, _ string) (PrincipalIdentity, error) {
	return r.ident, r.err
}

func TestMergePR_CallsCoreGitDataMergeRefsWithCatalogCoreKeys(t *testing.T) {
	store := NewMemoryStore()
	const mergeOID = "abcdef1234567890abcdef1234567890abcdef12"
	git := newSpyMergeGitDataClient(&MergeRefsResponse{
		MergeCommitOID:  mergeOID,
		BaseRef:         "refs/heads/main",
		PreviousBaseOID: "1111111111111111111111111111111111111111",
		HeadOID:         "2222222222222222222222222222222222222222",
		Strategy:        "squash",
	}, nil)
	svc := NewService(store, WithGitDataClient(git))
	ctx := tenant.WithTenant(context.Background(), "default")

	if err := store.CreateRepository(ctx, &Repository{
		ID:           "repo_nested123",
		TenantID:     "default",
		OwnerType:    RepoOwnerTypeOrg,
		OwnerSlug:    "hello/world",
		Name:         "bar",
		FullName:     "hello/world/bar",
		CoreTenantID: "default",
		CoreRepoID:   "repo_nested123",
		Visibility:   RepoVisibilityPrivate,
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "hello/world/bar",
		Title:         "Add real merge",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/real-merge",
		TargetBranch:  "main",
		HeadCommitOID: "2222222222222222222222222222222222222222",
		BaseCommitOID: "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	h := NewHandler(svc)
	reqURL := "/v1/repos/" + url.PathEscape("hello/world/bar") + "/pulls/" + pr.ID + "/merge"
	req := httptest.NewRequest(http.MethodPost, reqURL, bytes.NewBufferString(`{"method":"SQUASH","delete_source_branch":true}`))
	req.Header.Set(tenant.HeaderName, "default")
	req.Header.Set("X-Stravin-Actor-ID", "usr_alice")
	req.Header.Set("X-Stravin-Username", "alice")
	req.Header.Set("X-Stravin-Email", "alice@acme.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST merge status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}

	var res MergePRResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode MergePRResult: %v", err)
	}
	if res.MergeCommitOID != mergeOID {
		t.Fatalf("result MergeCommitOID = %q, want %q", res.MergeCommitOID, mergeOID)
	}
	if len(res.MergedPRs) != 1 || res.MergedPRs[0].MergeCommitOID != mergeOID {
		t.Fatalf("merged PR MergeCommitOID = %+v, want %q", res.MergedPRs, mergeOID)
	}

	call, ok := git.lastCall()
	if !ok {
		t.Fatalf("expected GitData.MergeRefs to be called")
	}
	if call.TenantID != "default" || call.RepoID != "repo_nested123" {
		t.Fatalf("MergeRefs CoreKeys = (%q, %q), want (%q, %q)", call.TenantID, call.RepoID, "default", "repo_nested123")
	}
	if call.BaseRef != "refs/heads/main" || call.HeadRef != "refs/heads/feat/real-merge" {
		t.Fatalf("MergeRefs refs = (base=%q, head=%q), want (refs/heads/main, refs/heads/feat/real-merge)", call.BaseRef, call.HeadRef)
	}
	if call.Strategy != "squash" {
		t.Fatalf("MergeRefs strategy = %q, want squash", call.Strategy)
	}
	if call.AuthorName != "alice" || call.AuthorEmail != "alice@acme.test" {
		t.Fatalf("MergeRefs author = (%q, %q), want (alice, alice@acme.test)", call.AuthorName, call.AuthorEmail)
	}
	wantMsg := "Merge pull request #1 from feat/real-merge\n\nAdd real merge"
	if call.CommitMessage != wantMsg {
		t.Fatalf("MergeRefs commit_message = %q, want %q", call.CommitMessage, wantMsg)
	}
	if !call.DeleteSourceBranch {
		t.Fatalf("MergeRefs delete_source_branch = false, want true")
	}

	persisted, err := store.GetPullRequest(ctx, "default", pr.ID)
	if err != nil {
		t.Fatalf("GetPullRequest: %v", err)
	}
	if persisted.State != PRStateMerged || persisted.MergeCommitOID != mergeOID {
		t.Fatalf("persisted PR state=%s merge_commit_oid=%q, want MERGED / %q", persisted.State, persisted.MergeCommitOID, mergeOID)
	}
}

func TestMergePR_AuthorFallbackToPrincipalResolverAndDefault(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "default")

	t.Run("principal resolver fallback", func(t *testing.T) {
		store := NewMemoryStore()
		git := newSpyMergeGitDataClient(nil, nil)
		svc := NewService(store,
			WithGitDataClient(git),
			WithPrincipalResolver(&stubPrincipalResolver{
				ident: PrincipalIdentity{Username: "bob", Email: "bob@acme.test"},
			}),
		)
		pr, err := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/repo",
			Title:        "Resolver test",
			AuthorID:     "usr_bob",
			SourceBranch: "feat/bob",
			TargetBranch: "main",
		})
		if err != nil {
			t.Fatalf("OpenPR: %v", err)
		}
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_bob"}); err != nil {
			t.Fatalf("MergePR: %v", err)
		}
		call, ok := git.lastCall()
		if !ok {
			t.Fatalf("expected MergeRefs call")
		}
		if call.AuthorName != "bob" || call.AuthorEmail != "bob@acme.test" {
			t.Fatalf("author = (%q, %q), want (bob, bob@acme.test)", call.AuthorName, call.AuthorEmail)
		}
	})

	t.Run("default fallback when identity unavailable", func(t *testing.T) {
		store := NewMemoryStore()
		git := newSpyMergeGitDataClient(nil, nil)
		svc := NewService(store, WithGitDataClient(git))
		pr, err := svc.OpenPR(ctx, OpenPRInput{
			RepoID:       "acme/repo",
			Title:        "Default fallback test",
			AuthorID:     "usr_unknown",
			SourceBranch: "feat/default",
			TargetBranch: "main",
		})
		if err != nil {
			t.Fatalf("OpenPR: %v", err)
		}
		if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_unknown"}); err != nil {
			t.Fatalf("MergePR: %v", err)
		}
		call, ok := git.lastCall()
		if !ok {
			t.Fatalf("expected MergeRefs call")
		}
		if call.AuthorName != "Stravin" || call.AuthorEmail != "stravin@users.noreply.stravin.local" {
			t.Fatalf("author = (%q, %q), want (Stravin, stravin@users.noreply.stravin.local)", call.AuthorName, call.AuthorEmail)
		}
	})
}

func TestMergePR_MergeConflictReturns409AndLeavesPROpen(t *testing.T) {
	store := NewMemoryStore()
	conflictErr := fmt.Errorf("gitdata MergeRefs: %w", status.Error(codes.FailedPrecondition, "merge conflict in README.md"))
	git := newSpyMergeGitDataClient(nil, conflictErr)
	svc := NewService(store, WithGitDataClient(git))
	ctx := tenant.WithTenant(context.Background(), "default")

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       "acme/repo",
		Title:        "Conflicting PR",
		AuthorID:     "usr_alice",
		SourceBranch: "feat/conflict",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	h := NewHandler(svc)
	req := httptest.NewRequest(http.MethodPost, "/v1/repos/"+url.PathEscape("acme/repo")+"/pulls/"+pr.ID+"/merge", bytes.NewBufferString(`{"method":"MERGE"}`))
	req.Header.Set(tenant.HeaderName, "default")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("POST merge conflict status = %d body=%s, want 409", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "merge conflict in README.md") {
		t.Fatalf("conflict response body = %q, want conflict detail", rec.Body.String())
	}

	if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_alice"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("MergePR conflict error = %v, want ErrConflict", err)
	}

	persisted, err := store.GetPullRequest(ctx, "default", pr.ID)
	if err != nil {
		t.Fatalf("GetPullRequest: %v", err)
	}
	if persisted.State != PRStateOpen {
		t.Fatalf("PR state after conflict = %s, want OPEN", persisted.State)
	}
	if persisted.MergeCommitOID != "" {
		t.Fatalf("PR MergeCommitOID after conflict = %q, want empty", persisted.MergeCommitOID)
	}
}

func TestMergePR_CoreUnavailableFailsClosedAndLeavesPROpen(t *testing.T) {
	store := NewMemoryStore()
	git := newSpyMergeGitDataClient(nil, fmt.Errorf("gitdata MergeRefs: %w", status.Error(codes.Unavailable, "core unavailable")))
	svc := NewService(store, WithGitDataClient(git))
	ctx := tenant.WithTenant(context.Background(), "default")

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       "acme/repo",
		Title:        "Core down PR",
		AuthorID:     "usr_alice",
		SourceBranch: "feat/down",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	if _, err := svc.MergePR(ctx, pr.ID, MergePRInput{ActorID: "usr_alice"}); err == nil {
		t.Fatalf("expected error when Core is unavailable")
	}

	persisted, err := store.GetPullRequest(ctx, "default", pr.ID)
	if err != nil {
		t.Fatalf("GetPullRequest: %v", err)
	}
	if persisted.State != PRStateOpen {
		t.Fatalf("PR state after Core error = %s, want OPEN", persisted.State)
	}
}

func TestMergePR_StrategyMapping(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "default")

	cases := []struct {
		name    string
		in      MergePRInput
		want    string
		wantErr error
	}{
		{name: "default merge", in: MergePRInput{}, want: "merge"},
		{name: "MERGE method", in: MergePRInput{Method: "MERGE"}, want: "merge"},
		{name: "SQUASH method", in: MergePRInput{Method: "SQUASH"}, want: "squash"},
		{name: "REBASE method", in: MergePRInput{Method: "REBASE"}, want: "rebase"},
		{name: "invalid method", in: MergePRInput{Method: "FAST_FORWARD_ONLY"}, wantErr: ErrInvalidArgument},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			git := newSpyMergeGitDataClient(nil, nil)
			svc := NewService(store, WithGitDataClient(git))
			pr, err := svc.OpenPR(ctx, OpenPRInput{
				RepoID:       "acme/repo",
				Title:        "Strategy test",
				AuthorID:     "usr_alice",
				SourceBranch: "feat/strategy",
				TargetBranch: "main",
			})
			if err != nil {
				t.Fatalf("OpenPR: %v", err)
			}
			_, err = svc.MergePR(ctx, pr.ID, tc.in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("MergePR error = %v, want %v", err, tc.wantErr)
				}
				if git.callCount() != 0 {
					t.Fatalf("expected 0 MergeRefs calls on invalid strategy, got %d", git.callCount())
				}
				return
			}
			if err != nil {
				t.Fatalf("MergePR error: %v", err)
			}
			call, ok := git.lastCall()
			if !ok {
				t.Fatalf("expected MergeRefs call")
			}
			if call.Strategy != tc.want {
				t.Fatalf("strategy = %q, want %q", call.Strategy, tc.want)
			}
		})
	}
}

func TestCoreGitDataClient_MergeRefsOverGRPC(t *testing.T) {
	srv, addr, cleanup := startFakeCoreGRPCServer(t)
	defer cleanup()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	defer func() { _ = conn.Close() }()

	client := NewCoreGitDataClient(conn, WithInternalGRPCToken("merge-secret"))
	ctx := tenant.WithTenant(context.Background(), "default")

	resp, err := client.MergeRefs(ctx, &MergeRefsRequest{
		TenantID:      "default",
		RepoID:        "repo_123",
		BaseRef:       "refs/heads/main",
		HeadRef:       "refs/heads/feat/x",
		Strategy:      "merge",
		AuthorName:    "alice",
		AuthorEmail:   "alice@acme.test",
		CommitMessage: "Merge pull request #1 from feat/x\n\nTitle",
	})
	if err != nil {
		t.Fatalf("MergeRefs error: %v", err)
	}
	if resp.MergeCommitOID == "" || resp.Strategy != "merge" {
		t.Fatalf("unexpected MergeRefsResponse: %+v", resp)
	}
	if srv.lastTenantHeader != "default" || srv.lastRepoHeader != "repo_123" || srv.lastAuthHeader != "Bearer merge-secret" {
		t.Fatalf("metadata mismatch: tenant=%q repo=%q auth=%q", srv.lastTenantHeader, srv.lastRepoHeader, srv.lastAuthHeader)
	}
	if srv.lastMergeReq == nil || srv.lastMergeReq.BaseRef != "refs/heads/main" || srv.lastMergeReq.HeadRef != "refs/heads/feat/x" {
		t.Fatalf("lastMergeReq mismatch: %+v", srv.lastMergeReq)
	}

	// Verify FailedPrecondition status code survives wrapping from CoreGitDataClient.MergeRefs.
	srv.mergeErr = status.Error(codes.FailedPrecondition, "conflict in foo.go")
	_, err = client.MergeRefs(ctx, &MergeRefsRequest{
		TenantID: "default",
		RepoID:   "repo_123",
		BaseRef:  "refs/heads/main",
		HeadRef:  "refs/heads/feat/x",
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("status.Code(err) = %v (err=%v), want FailedPrecondition", status.Code(err), err)
	}
}
