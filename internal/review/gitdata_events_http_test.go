package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"stravin.dev/platform/pkg/tenant"
)

// fakeCoreGitDataServer implements the exact stravin.core.v1.GitData gRPC wire contract.
type fakeCoreGitDataServer struct {
	lastTenantHeader string
	lastRepoHeader   string
	lastAuthHeader   string
	lastDiffReq      *GetDiffRequest
	lastInitReq      *InitRepoRequest
	lastMergeReq     *MergeRefsRequest
	lastDeleteReq    *DeleteRefRequest
	mergeErr         error
	deleteErr        error
}

type fakeGitDataHandler interface {
	InitRepo(context.Context, *InitRepoRequest) (*InitRepoResponse, error)
	GetDiff(context.Context, *GetDiffRequest) (*GetDiffResponse, error)
	ListTree(context.Context, *ListTreeRequest) (*ListTreeResponse, error)
	ListRefs(context.Context, *ListRefsRequest) (*ListRefsResponse, error)
	GetCommitLog(context.Context, *GetCommitLogRequest) (*GetCommitLogResponse, error)
	MergeRefs(context.Context, *MergeRefsRequest) (*MergeRefsResponse, error)
	DeleteRef(context.Context, *DeleteRefRequest) (*DeleteRefResponse, error)
	GetBlob(*GetBlobRequest, grpc.ServerStream) error
}

func (f *fakeCoreGitDataServer) captureMetadata(ctx context.Context) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(HeaderTenantID); len(v) > 0 {
			f.lastTenantHeader = v[0]
		}
		if v := md.Get(HeaderRepoID); len(v) > 0 {
			f.lastRepoHeader = v[0]
		}
		if v := md.Get(HeaderAuthorization); len(v) > 0 {
			f.lastAuthHeader = v[0]
		}
	}
}

func (f *fakeCoreGitDataServer) InitRepo(ctx context.Context, req *InitRepoRequest) (*InitRepoResponse, error) {
	f.captureMetadata(ctx)
	cp := *req
	f.lastInitReq = &cp
	branch := req.DefaultBranch
	if branch == "" {
		branch = "main"
	}
	return &InitRepoResponse{
		DefaultBranch: branch,
		CommitOID:     "1111111111111111111111111111111111111111",
		TreeOID:       "2222222222222222222222222222222222222222",
	}, nil
}

func (f *fakeCoreGitDataServer) GetDiff(ctx context.Context, req *GetDiffRequest) (*GetDiffResponse, error) {
	f.captureMetadata(ctx)
	cp := *req
	f.lastDiffReq = &cp
	return &GetDiffResponse{
		BaseOID: req.BaseOID,
		HeadOID: req.HeadOID,
		Files: []DiffFileEntry{{
			Path:       "main.go",
			ChangeKind: "modify",
			MimeType:   "text/x-go",
			Additions:  5,
			Deletions:  2,
		}},
	}, nil
}

func (f *fakeCoreGitDataServer) ListTree(ctx context.Context, req *ListTreeRequest) (*ListTreeResponse, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(HeaderTenantID); len(v) > 0 {
			f.lastTenantHeader = v[0]
		}
	}
	return &ListTreeResponse{
		TreeOID: "tree1234",
		Entries: []TreeEntry{{
			Name: "README.md",
			Path: "README.md",
			Mode: "100644",
			Type: "blob",
			OID:  "blob1234",
		}},
	}, nil
}

func (f *fakeCoreGitDataServer) ListRefs(ctx context.Context, _ *ListRefsRequest) (*ListRefsResponse, error) {
	f.captureMetadata(ctx)
	return &ListRefsResponse{
		DefaultBranch: "main",
		HeadOID:       "head2",
		BranchCount:   2,
		TagCount:      1,
		Refs: []RefEntry{
			{Name: "refs/heads/main", ShortName: "main", TargetOID: "head2", Kind: "branch", IsDefault: true},
			{Name: "refs/tags/v1.0.0", ShortName: "v1.0.0", TargetOID: "head2", Kind: "tag"},
		},
	}, nil
}

func (f *fakeCoreGitDataServer) GetCommitLog(ctx context.Context, req *GetCommitLogRequest) (*GetCommitLogResponse, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(HeaderTenantID); len(v) > 0 {
			f.lastTenantHeader = v[0]
		}
	}
	resp := &GetCommitLogResponse{
		TotalCommits: 12,
		Commits: []CommitEntry{{
			OID:      "head2",
			ShortOID: "head2",
			Subject:  "feat: wire gitdata",
		}},
	}
	if req.IncludePathLastCommits {
		resp.TreePathCommits = map[string]CommitSummary{
			"README.md": {OID: "head2", ShortOID: "head2", Subject: "feat: wire gitdata"},
		}
	}
	return resp, nil
}

func (f *fakeCoreGitDataServer) MergeRefs(ctx context.Context, req *MergeRefsRequest) (*MergeRefsResponse, error) {
	f.captureMetadata(ctx)
	cp := *req
	f.lastMergeReq = &cp
	if f.mergeErr != nil {
		return nil, f.mergeErr
	}
	strategy := req.Strategy
	if strategy == "" {
		strategy = "merge"
	}
	return &MergeRefsResponse{
		MergeCommitOID:  "3333333333333333333333333333333333333333",
		BaseRef:         req.BaseRef,
		PreviousBaseOID: "1111111111111111111111111111111111111111",
		HeadOID:         "2222222222222222222222222222222222222222",
		Strategy:        strategy,
	}, nil
}

func (f *fakeCoreGitDataServer) DeleteRef(ctx context.Context, req *DeleteRefRequest) (*DeleteRefResponse, error) {
	f.captureMetadata(ctx)
	cp := *req
	f.lastDeleteReq = &cp
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	return &DeleteRefResponse{
		Deleted:     true,
		RefName:     req.RefName,
		PreviousOID: "2222222222222222222222222222222222222222",
	}, nil
}

func (f *fakeCoreGitDataServer) GetBlob(_ *GetBlobRequest, stream grpc.ServerStream) error {
	if err := stream.SendMsg(&BlobChunk{Data: []byte("hello "), TotalBytes: 11}); err != nil {
		return err
	}
	return stream.SendMsg(&BlobChunk{Data: []byte("world"), TotalBytes: 11, EOF: true})
}

func startFakeCoreGRPCServer(t *testing.T) (*fakeCoreGitDataServer, string, func()) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	srv := grpc.NewServer()
	impl := &fakeCoreGitDataServer{}
	srv.RegisterService(&grpc.ServiceDesc{
		ServiceName: GitDataServiceName,
		HandlerType: (*fakeGitDataHandler)(nil),
		Methods: []grpc.MethodDesc{
			{
				MethodName: "InitRepo",
				Handler: func(s any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					in := new(InitRepoRequest)
					if err := dec(in); err != nil {
						return nil, err
					}
					return s.(fakeGitDataHandler).InitRepo(ctx, in)
				},
			},
			{
				MethodName: "GetDiff",
				Handler: func(s any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					in := new(GetDiffRequest)
					if err := dec(in); err != nil {
						return nil, err
					}
					return s.(fakeGitDataHandler).GetDiff(ctx, in)
				},
			},
			{
				MethodName: "ListTree",
				Handler: func(s any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					in := new(ListTreeRequest)
					if err := dec(in); err != nil {
						return nil, err
					}
					return s.(fakeGitDataHandler).ListTree(ctx, in)
				},
			},
			{
				MethodName: "ListRefs",
				Handler: func(s any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					in := new(ListRefsRequest)
					if err := dec(in); err != nil {
						return nil, err
					}
					return s.(fakeGitDataHandler).ListRefs(ctx, in)
				},
			},
			{
				MethodName: "GetCommitLog",
				Handler: func(s any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					in := new(GetCommitLogRequest)
					if err := dec(in); err != nil {
						return nil, err
					}
					return s.(fakeGitDataHandler).GetCommitLog(ctx, in)
				},
			},
			{
				MethodName: "MergeRefs",
				Handler: func(s any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					in := new(MergeRefsRequest)
					if err := dec(in); err != nil {
						return nil, err
					}
					return s.(fakeGitDataHandler).MergeRefs(ctx, in)
				},
			},
			{
				MethodName: "DeleteRef",
				Handler: func(s any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					in := new(DeleteRefRequest)
					if err := dec(in); err != nil {
						return nil, err
					}
					return s.(fakeGitDataHandler).DeleteRef(ctx, in)
				},
			},
		},
		Streams: []grpc.StreamDesc{
			{
				StreamName:    "GetBlob",
				ServerStreams: true,
				Handler: func(s any, stream grpc.ServerStream) error {
					in := new(GetBlobRequest)
					if err := stream.RecvMsg(in); err != nil {
						return err
					}
					return s.(fakeGitDataHandler).GetBlob(in, stream)
				},
			},
		},
	}, impl)

	go func() { _ = srv.Serve(lis) }()
	return impl, lis.Addr().String(), func() {
		srv.Stop()
		_ = lis.Close()
	}
}

func TestCoreGitDataClient_GRPCWireContract(t *testing.T) {
	impl, addr, cleanup := startFakeCoreGRPCServer(t)
	defer cleanup()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	defer func() { _ = conn.Close() }()

	client := NewCoreGitDataClient(conn, WithInternalGRPCToken("secret-internal-token"))
	ctx := tenant.WithTenant(context.Background(), "acme")

	// InitRepo
	initResp, err := client.InitRepo(ctx, &InitRepoRequest{
		TenantID:      "acme",
		RepoID:        "core",
		DefaultBranch: "main",
		AuthorName:    "alice",
		AuthorEmail:   "alice@users.noreply.stravin.local",
		CommitMessage: "Initial commit",
		Files:         []InitFile{{Path: "README.md", Content: []byte("# core\n")}},
	})
	if err != nil {
		t.Fatalf("InitRepo() error: %v", err)
	}
	if initResp.DefaultBranch != "main" || initResp.CommitOID == "" || initResp.TreeOID == "" {
		t.Fatalf("unexpected initResp: %+v", initResp)
	}
	if impl.lastAuthHeader != "Bearer secret-internal-token" {
		t.Fatalf("expected authorization Bearer header, got %q", impl.lastAuthHeader)
	}
	if impl.lastInitReq == nil || len(impl.lastInitReq.Files) != 1 || impl.lastInitReq.Files[0].Path != "README.md" {
		t.Fatalf("unexpected lastInitReq: %+v", impl.lastInitReq)
	}

	// Reject slash in RepoID before hitting wire
	if _, err := client.InitRepo(ctx, &InitRepoRequest{TenantID: "acme", RepoID: "acme/core"}); err == nil {
		t.Fatalf("expected error when RepoID contains '/'")
	}

	// Default STRAVIN_INTERNAL_GRPC_TOKEN env var pickup
	t.Setenv(EnvInternalGRPCToken, "env-internal-token")
	envClient := NewCoreGitDataClient(conn)
	if _, err := envClient.ListRefs(ctx, &ListRefsRequest{TenantID: "acme", RepoID: "core"}); err != nil {
		t.Fatalf("ListRefs() with env token error: %v", err)
	}
	if impl.lastAuthHeader != "Bearer env-internal-token" {
		t.Fatalf("expected env Bearer header, got %q", impl.lastAuthHeader)
	}

	// GetDiff
	diffResp, err := client.GetDiff(ctx, &GetDiffRequest{
		TenantID: "acme",
		RepoID:   "core",
		BaseOID:  "base1",
		HeadOID:  "head2",
		ThreeDot: true,
	})
	if err != nil {
		t.Fatalf("GetDiff() error: %v", err)
	}
	if len(diffResp.Files) != 1 || diffResp.Files[0].Path != "main.go" {
		t.Fatalf("unexpected diffResp: %+v", diffResp)
	}
	if impl.lastTenantHeader != "acme" || impl.lastRepoHeader != "core" {
		t.Fatalf("expected tenant/repo headers acme/core, got %q/%q", impl.lastTenantHeader, impl.lastRepoHeader)
	}

	// Tenant mismatch rejected before hitting wire
	if _, err := client.GetDiff(ctx, &GetDiffRequest{TenantID: "other", RepoID: "core", HeadOID: "h"}); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch, got %v", err)
	}

	// GetBlob streaming
	blob, err := client.GetBlob(ctx, &GetBlobRequest{TenantID: "acme", RepoID: "core", BlobOID: "b1", MaxBytes: 64})
	if err != nil || string(blob) != "hello world" {
		t.Fatalf("GetBlob() got %q err=%v", string(blob), err)
	}

	// GetBlob max_bytes enforcement
	if _, err := client.GetBlob(ctx, &GetBlobRequest{TenantID: "acme", RepoID: "core", BlobOID: "b1", MaxBytes: 4}); err == nil {
		t.Fatalf("expected error when blob exceeds max_bytes")
	}

	// ListTree
	tree, err := client.ListTree(ctx, &ListTreeRequest{TenantID: "acme", RepoID: "core", CommitOID: "head2"})
	if err != nil || len(tree.Entries) != 1 || tree.Entries[0].Name != "README.md" {
		t.Fatalf("ListTree() tree=%+v err=%v", tree, err)
	}

	// ListRefs
	refs, err := client.ListRefs(ctx, &ListRefsRequest{TenantID: "acme", RepoID: "core"})
	if err != nil || refs.DefaultBranch != "main" || refs.BranchCount != 2 || refs.TagCount != 1 {
		t.Fatalf("ListRefs() refs=%+v err=%v", refs, err)
	}

	// GetCommitLog with IncludePathLastCommits
	logResp, err := client.GetCommitLog(ctx, &GetCommitLogRequest{
		TenantID:               "acme",
		RepoID:                 "core",
		Ref:                    "main",
		Limit:                  1,
		IncludePathLastCommits: true,
	})
	if err != nil || logResp.TotalCommits != 12 || len(logResp.Commits) != 1 || logResp.TreePathCommits["README.md"].OID != "head2" {
		t.Fatalf("GetCommitLog() logResp=%+v err=%v", logResp, err)
	}
}

type staticCommitFetcher struct {
	commits map[string]CommitVerificationInput
}

func (s *staticCommitFetcher) FetchCommitForVerification(_ context.Context, _, _, commitOID string) (CommitVerificationInput, error) {
	in, ok := s.commits[commitOID]
	if !ok {
		return CommitVerificationInput{}, ErrNotFound
	}
	return in, nil
}

func TestCoreRefConsumer_UpdatesHeadStackRebaseAndSignature(t *testing.T) {
	store := NewMemoryStore()
	pub := &fakePublisher{}
	signer, authorizedKey, fp := generateTestSSHKey(t)
	keys := NewInMemoryPublicKeyProvider()
	keys.AddKey(PublicKey{
		KeyID:            "ssh-1",
		TenantID:         "acme",
		PrincipalID:      "usr_alice",
		KeyType:          KeyTypeSSH,
		PublicKeyArmored: authorizedKey,
		Fingerprint:      fp,
		VerifiedEmails:   []string{"alice@acme.dev"},
	})

	newHeadOID := "9999999999999999999999999999999999999999"
	unsigned := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "alice@acme.dev", "alice@acme.dev", "fix: stack base", "")
	signed := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "alice@acme.dev", "alice@acme.dev", "fix: stack base", signSSHCommit(t, signer, unsigned))

	fetcher := &staticCommitFetcher{
		commits: map[string]CommitVerificationInput{
			newHeadOID: {
				TenantID:  "acme",
				RepoID:    "platform",
				CommitOID: newHeadOID,
				RawCommit: signed,
			},
		},
	}

	svc := NewService(
		store,
		WithSignatureVerifier(NewSignatureVerifier(keys)),
		WithCommitPayloadFetcher(fetcher),
		WithEventPublisher(pub),
	)
	ctx := tenant.WithTenant(context.Background(), "acme")

	pr1, _ := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "Parent PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/parent",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
	})
	pr2, _ := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "Child PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/child",
		TargetBranch:  "feat/parent",
		HeadCommitOID: "2222222222222222222222222222222222222222",
	})

	consumer := NewCoreRefConsumer(svc, nil)

	// Subject tenant != envelope tenant must be rejected
	badPayload, _ := json.Marshal(CoreRefUpdatedEnvelope{
		TenantID: "evil",
		RepoID:   "platform",
		Data:     CoreRefUpdateData{Ref: "refs/heads/feat/parent", OID: newHeadOID, ULID: "01JDF8Z7Q2K9M4N6P8R0T2V4W6"},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.acme.platform.ref.updated", badPayload); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch, got %v", err)
	}

	// Valid ref.updated advances pr1 head, verifies SSH signature, and marks child pr2 NeedsRebase=true
	goodPayload, _ := json.Marshal(CoreRefUpdatedEnvelope{
		TenantID: "acme",
		RepoID:   "platform",
		Data: CoreRefUpdateData{
			Ref:     "refs/heads/feat/parent",
			OID:     newHeadOID,
			ULID:    "01JDF8Z7Q2K9M4N6P8R0T2V4W6",
			ActorID: "usr_alice",
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.acme.platform.ref.updated", goodPayload); err != nil {
		t.Fatalf("HandleMessage() error: %v", err)
	}

	gotPR1, _ := svc.GetPR(ctx, pr1.ID)
	if gotPR1.HeadCommitOID != newHeadOID || gotPR1.HeadSignatureStatus != SignatureStatusVerified {
		t.Fatalf("expected updated head & VERIFIED signature on pr1, got %+v", gotPR1)
	}
	gotPR2, _ := svc.GetPR(ctx, pr2.ID)
	if !gotPR2.NeedsRebase || gotPR2.BaseCommitOID != newHeadOID {
		t.Fatalf("expected pr2 NeedsRebase=true and BaseCommitOID=%s, got %+v", newHeadOID, gotPR2)
	}

	// Duplicate/older ULID is ignored idempotently
	stalePayload, _ := json.Marshal(CoreRefUpdatedEnvelope{
		TenantID: "acme",
		RepoID:   "platform",
		Data: CoreRefUpdateData{
			Ref:  "refs/heads/feat/parent",
			OID:  "0000000000000000000000000000000000000000",
			ULID: "01JDF8Z7Q2K9M4N6P8R0T2V4W5",
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.acme.platform.ref.updated", stalePayload); err != nil {
		t.Fatalf("stale HandleMessage() error: %v", err)
	}
	gotPR1Again, _ := svc.GetPR(ctx, pr1.ID)
	if gotPR1Again.HeadCommitOID != newHeadOID {
		t.Fatalf("stale ULID overwrote head OID: %s", gotPR1Again.HeadCommitOID)
	}
}

func TestCoreRefConsumer_AcceptsCoreRelayRefNameField(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	ctx := tenant.WithTenant(context.Background(), "acme")

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "Relay RefName PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/relay",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	consumer := NewCoreRefConsumer(svc, nil)
	relayRaw := []byte(`{
		"event_id": "evt_01JDF8Z7Q2K9M4N6P8R0T2V4W9",
		"event_type": "core.ref.updated",
		"schema_version": "1.0",
		"occurred_at": "2026-11-28T04:00:00Z",
		"tenant_id": "acme",
		"repo_id": "platform",
		"data": {
			"ref_name": "refs/heads/feat/relay",
			"oid": "9999999999999999999999999999999999999999",
			"prev_oid": "1111111111111111111111111111111111111111",
			"ulid": "01JDF8Z7Q2K9M4N6P8R0T2V4W9",
			"epoch": 1
		}
	}`)
	if err := consumer.HandleMessage(context.Background(), "stravin.core.acme.platform.ref.updated", relayRaw); err != nil {
		t.Fatalf("HandleMessage(relay ref_name) error: %v", err)
	}
	got, err := svc.GetPR(ctx, pr.ID)
	if err != nil {
		t.Fatalf("GetPR: %v", err)
	}
	if got.HeadCommitOID != "9999999999999999999999999999999999999999" {
		t.Fatalf("HeadCommitOID = %q, want 9999...", got.HeadCommitOID)
	}
}

func TestHTTPHandler_EndToEnd(t *testing.T) {
	_, addr, cleanup := startFakeCoreGRPCServer(t)
	defer cleanup()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	defer func() { _ = conn.Close() }()

	svc := NewService(
		NewMemoryStore(),
		WithGitDataClient(NewCoreGitDataClient(conn)),
		WithSignatureVerifier(NewSignatureVerifier(NewInMemoryPublicKeyProvider())),
	)
	h := NewHandler(svc)

	// /healthz works without tenant header
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d", rec.Code)
	}

	// /v1/* rejects missing X-Stravin-Tenant-ID
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/repos/core/pulls", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without tenant header, got %d", rec.Code)
	}

	// Open PR via HTTP
	body, _ := json.Marshal(OpenPRInput{
		Title:         "HTTP PR",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/http",
		TargetBranch:  "main",
		HeadCommitOID: "aaaa1111",
		BaseCommitOID: "00001111",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/repos/core/pulls", bytes.NewReader(body))
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /pulls status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created PullRequest
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created PR: %v", err)
	}

	// Fetch PR Diff via HTTP -> hits Core GitData gRPC
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/core/pulls/"+created.ID+"/diff", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /diff status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Fetch Blob via HTTP -> sets nosniff header
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/core/blobs/blob1234", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Body.String() != "hello world" {
		t.Fatalf("GET /blobs status=%d headers=%v body=%q", rec.Code, rec.Header(), rec.Body.String())
	}
}
