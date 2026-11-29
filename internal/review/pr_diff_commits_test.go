package review

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

type spyGitDataClient struct {
	mu          sync.Mutex
	refsByKey   map[string][]RefEntry
	logByKey    map[string]map[string][]CommitEntry
	diffByKey   map[string]map[string]*GetDiffResponse
	blobsByKey  map[string]map[string][]byte
	treesByKey  map[string]*ListTreeResponse
	diffCalls   []GetDiffRequest
	logCalls    []GetCommitLogRequest
	blobCalls   []GetBlobRequest
	treeCalls   []ListTreeRequest
	listRefCall []ListRefsRequest
}

func newSpyGitDataClient() *spyGitDataClient {
	return &spyGitDataClient{
		refsByKey:  make(map[string][]RefEntry),
		logByKey:   make(map[string]map[string][]CommitEntry),
		diffByKey:  make(map[string]map[string]*GetDiffResponse),
		blobsByKey: make(map[string]map[string][]byte),
		treesByKey: make(map[string]*ListTreeResponse),
	}
}

func (s *spyGitDataClient) InitRepo(_ context.Context, req *InitRepoRequest) (*InitRepoResponse, error) {
	return &InitRepoResponse{DefaultBranch: req.DefaultBranch}, nil
}

func (s *spyGitDataClient) GetDiff(_ context.Context, req *GetDiffRequest) (*GetDiffResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.diffCalls = append(s.diffCalls, *req)
	key := req.TenantID + "/" + req.RepoID
	pair := req.BaseOID + ".." + req.HeadOID
	if byPair, ok := s.diffByKey[key]; ok {
		if resp, ok := byPair[pair]; ok {
			return resp, nil
		}
	}
	return nil, fmt.Errorf("unexpected GetDiff key=%s pair=%s", key, pair)
}

func (s *spyGitDataClient) GetBlob(_ context.Context, req *GetBlobRequest) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobCalls = append(s.blobCalls, *req)
	key := req.TenantID + "/" + req.RepoID
	if blobs, ok := s.blobsByKey[key]; ok {
		if raw, ok := blobs[req.BlobOID]; ok {
			return append([]byte(nil), raw...), nil
		}
	}
	return nil, ErrNotFound
}

func (s *spyGitDataClient) ListTree(_ context.Context, req *ListTreeRequest) (*ListTreeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.treeCalls = append(s.treeCalls, *req)
	key := req.TenantID + "/" + req.RepoID
	if resp, ok := s.treesByKey[key]; ok {
		return resp, nil
	}
	return nil, ErrNotFound
}

func (s *spyGitDataClient) ListRefs(_ context.Context, req *ListRefsRequest) (*ListRefsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listRefCall = append(s.listRefCall, *req)
	key := req.TenantID + "/" + req.RepoID
	refs := append([]RefEntry(nil), s.refsByKey[key]...)
	return &ListRefsResponse{
		DefaultBranch: "main",
		Refs:          refs,
		BranchCount:   uint32(len(refs)),
	}, nil
}

func (s *spyGitDataClient) GetCommitLog(_ context.Context, req *GetCommitLogRequest) (*GetCommitLogResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logCalls = append(s.logCalls, *req)
	key := req.TenantID + "/" + req.RepoID
	if byRef, ok := s.logByKey[key]; ok {
		if commits, ok := byRef[req.Ref]; ok {
			return &GetCommitLogResponse{
				TotalCommits: uint64(len(commits)),
				Commits:      append([]CommitEntry(nil), commits...),
			}, nil
		}
	}
	return &GetCommitLogResponse{Commits: []CommitEntry{}}, nil
}

func (s *spyGitDataClient) MergeRefs(_ context.Context, req *MergeRefsRequest) (*MergeRefsResponse, error) {
	return &MergeRefsResponse{MergeCommitOID: "merge_spy", BaseRef: req.BaseRef, Strategy: req.Strategy}, nil
}

func (s *spyGitDataClient) DeleteRef(_ context.Context, req *DeleteRefRequest) (*DeleteRefResponse, error) {
	return &DeleteRefResponse{Deleted: true, RefName: req.RefName, PreviousOID: "prev_spy"}, nil
}

func TestPRDiffAndCommits_OrgRepoCatalogCoreKeysAndRefResolution(t *testing.T) {
	store := NewMemoryStore()
	git := newSpyGitDataClient()
	svc := NewService(store, WithGitDataClient(git))
	ctx := tenant.WithTenant(context.Background(), "default")

	const (
		coreTenant = "default"
		coreRepo   = "repo_0196abc"
		coreKey    = coreTenant + "/" + coreRepo
		baseOID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		headOID1   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		headOID2   = "cccccccccccccccccccccccccccccccccccccccc"
	)

	if err := store.CreateRepository(ctx, &Repository{
		ID:            coreRepo,
		TenantID:      "default",
		OwnerType:     RepoOwnerTypeOrg,
		OwnerSlug:     "hello",
		Name:          "bar",
		FullName:      "hello/bar",
		CoreTenantID:  coreTenant,
		CoreRepoID:    coreRepo,
		Visibility:    RepoVisibilityPrivate,
		DefaultBranch: "main",
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	git.refsByKey[coreKey] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: baseOID, Kind: "branch", IsDefault: true},
		{Name: "refs/heads/hello", ShortName: "hello", TargetOID: headOID1, Kind: "branch"},
	}
	git.diffByKey[coreKey] = map[string]*GetDiffResponse{
		baseOID + ".." + headOID1: {
			BaseOID: baseOID,
			HeadOID: headOID1,
			Files: []DiffFileEntry{{
				Path:       "README.md",
				ChangeKind: "modify",
				Additions:  3,
				Deletions:  1,
			}},
		},
		baseOID + ".." + headOID2: {
			BaseOID: baseOID,
			HeadOID: headOID2,
			Files: []DiffFileEntry{
				{Path: "README.md", ChangeKind: "modify", Additions: 3, Deletions: 1},
				{Path: "hello.go", ChangeKind: "add", Additions: 12, Deletions: 0},
			},
		},
	}
	git.logByKey[coreKey] = map[string][]CommitEntry{
		headOID1: {
			{OID: headOID1, ShortOID: headOID1[:7], Subject: "feat: add hello"},
			{OID: baseOID, ShortOID: baseOID[:7], Subject: "chore: init"},
		},
		headOID2: {
			{OID: headOID2, ShortOID: headOID2[:7], Subject: "feat: second commit"},
			{OID: headOID1, ShortOID: headOID1[:7], Subject: "feat: add hello"},
			{OID: baseOID, ShortOID: baseOID[:7], Subject: "chore: init"},
		},
	}

	// Open PR without explicit HeadCommitOID / BaseCommitOID (matches UI PullsPage.tsx).
	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       "hello/bar",
		Title:        "Hello feature",
		AuthorID:     "usr_alice",
		SourceBranch: "hello",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}
	if pr.HeadCommitOID != headOID1 || pr.BaseCommitOID != baseOID {
		t.Fatalf("OpenPR OIDs = (head=%q, base=%q), want (%q, %q)", pr.HeadCommitOID, pr.BaseCommitOID, headOID1, baseOID)
	}

	diff, err := svc.GetPRDiff(ctx, pr.ID)
	if err != nil {
		t.Fatalf("GetPRDiff: %v", err)
	}
	if len(diff.Files) != 1 || diff.Files[0].Path != "README.md" {
		t.Fatalf("GetPRDiff files = %+v, want [README.md]", diff.Files)
	}
	if len(git.diffCalls) == 0 || git.diffCalls[0].TenantID != coreTenant || git.diffCalls[0].RepoID != coreRepo {
		t.Fatalf("GetDiff called with %+v, want (%s, %s)", git.diffCalls, coreTenant, coreRepo)
	}

	commitsResp, err := svc.ListPRCommits(ctx, pr.ID, 30)
	if err != nil {
		t.Fatalf("ListPRCommits: %v", err)
	}
	if len(commitsResp.Commits) != 1 || commitsResp.Commits[0].OID != headOID1 {
		t.Fatalf("ListPRCommits = %+v, want 1 commit [%s]", commitsResp.Commits, headOID1)
	}

	// Simulate branch push advancing refs/heads/hello without a prior ref.updated event.
	git.mu.Lock()
	git.refsByKey[coreKey] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: baseOID, Kind: "branch", IsDefault: true},
		{Name: "refs/heads/hello", ShortName: "hello", TargetOID: headOID2, Kind: "branch"},
	}
	git.mu.Unlock()

	diff2, err := svc.GetPRDiff(ctx, pr.ID)
	if err != nil {
		t.Fatalf("GetPRDiff after push: %v", err)
	}
	if len(diff2.Files) != 2 {
		t.Fatalf("GetPRDiff after push files = %+v, want 2 files", diff2.Files)
	}

	commitsResp2, err := svc.ListPRCommits(ctx, pr.ID, 30)
	if err != nil {
		t.Fatalf("ListPRCommits after push: %v", err)
	}
	if len(commitsResp2.Commits) != 2 || commitsResp2.Commits[0].OID != headOID2 {
		t.Fatalf("ListPRCommits after push = %+v, want 2 commits starting with %s", commitsResp2.Commits, headOID2)
	}
}

func TestPRDiffAndCommits_NestedSubOrgCatalogCoreKeys_HTTP(t *testing.T) {
	store := NewMemoryStore()
	git := newSpyGitDataClient()
	svc := NewService(store, WithGitDataClient(git))
	h := NewHandler(svc)
	ctx := tenant.WithTenant(context.Background(), "default")

	const (
		coreTenant = "default"
		coreRepo   = "repo_nested_99"
		coreKey    = coreTenant + "/" + coreRepo
		baseOID    = "1111111111111111111111111111111111111111"
		headOID    = "2222222222222222222222222222222222222222"
	)

	if err := store.CreateRepository(ctx, &Repository{
		ID:            coreRepo,
		TenantID:      "default",
		OwnerType:     RepoOwnerTypeOrg,
		OwnerSlug:     "hello/world",
		Name:          "bar",
		FullName:      "hello/world/bar",
		CoreTenantID:  coreTenant,
		CoreRepoID:    coreRepo,
		Visibility:    RepoVisibilityPrivate,
		DefaultBranch: "main",
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	git.refsByKey[coreKey] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: baseOID, Kind: "branch", IsDefault: true},
		{Name: "refs/heads/feat/sub", ShortName: "feat/sub", TargetOID: headOID, Kind: "branch"},
	}
	git.diffByKey[coreKey] = map[string]*GetDiffResponse{
		baseOID + ".." + headOID: {
			BaseOID: baseOID,
			HeadOID: headOID,
			Files:   []DiffFileEntry{{Path: "sub/pkg.go", ChangeKind: "add", Additions: 10}},
		},
	}
	git.logByKey[coreKey] = map[string][]CommitEntry{
		headOID: {
			{OID: headOID, ShortOID: headOID[:7], Subject: "feat: nested suborg"},
			{OID: baseOID, ShortOID: baseOID[:7], Subject: "init"},
		},
	}
	git.blobsByKey[coreKey] = map[string][]byte{"blob_1": []byte("nested-blob")}
	git.treesByKey[coreKey] = &ListTreeResponse{TreeOID: "t1", Entries: []TreeEntry{{Name: "pkg.go", Path: "sub/pkg.go", Type: "blob"}}}

	// Create PR with empty OIDs first (simulating stale/pre-existing PR before fix)
	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:       "hello/world/bar",
		Title:        "Nested suborg PR",
		AuthorID:     "usr_alice",
		SourceBranch: "feat/sub",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	escapedRepo := url.PathEscape("hello/world/bar")

	// HTTP GET /diff
	req := httptest.NewRequest(http.MethodGet, "/v1/repos/"+escapedRepo+"/pulls/"+pr.ID+"/diff", nil)
	req.Header.Set(tenant.HeaderName, "default")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /diff status=%d body=%s", rec.Code, rec.Body.String())
	}
	var diffOut GetDiffResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &diffOut); err != nil {
		t.Fatalf("unmarshal diff: %v", err)
	}
	if len(diffOut.Files) != 1 || diffOut.Files[0].Path != "sub/pkg.go" {
		t.Fatalf("unexpected HTTP diff: %+v", diffOut)
	}

	// HTTP GET /commits
	req = httptest.NewRequest(http.MethodGet, "/v1/repos/"+escapedRepo+"/pulls/"+pr.ID+"/commits", nil)
	req.Header.Set(tenant.HeaderName, "default")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /commits status=%d body=%s", rec.Code, rec.Body.String())
	}
	var commitsOut RepoCommitsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &commitsOut); err != nil {
		t.Fatalf("unmarshal commits: %v", err)
	}
	if len(commitsOut.Commits) != 1 || commitsOut.Commits[0].OID != headOID {
		t.Fatalf("unexpected HTTP commits: %+v", commitsOut)
	}

	// Verify GetBlob & ListTree also use catalog CoreKeys()
	blob, err := svc.GetBlob(ctx, "hello/world/bar", "blob_1", 1024)
	if err != nil || string(blob) != "nested-blob" {
		t.Fatalf("GetBlob got (%q, %v), want nested-blob", string(blob), err)
	}
	tree, err := svc.ListTree(ctx, &ListTreeRequest{RepoID: "hello/world/bar", CommitOID: headOID})
	if err != nil || len(tree.Entries) != 1 {
		t.Fatalf("ListTree got (%+v, %v)", tree, err)
	}
}
