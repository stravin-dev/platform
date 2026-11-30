package index_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/index"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type fakeCoreGitData struct {
	mu       sync.RWMutex
	refs     map[string][]review.RefEntry
	refPages map[string]*review.ListRefsResponse
	trees    map[string]*review.ListTreeResponse // key: tenant|repo|commitOrTree
	blobs    map[string][]byte                   // key: tenant|repo|blobOID
	blobErrs map[string]error
}

func newFakeCoreGitData() *fakeCoreGitData {
	return &fakeCoreGitData{
		refs:     make(map[string][]review.RefEntry),
		refPages: make(map[string]*review.ListRefsResponse),
		trees:    make(map[string]*review.ListTreeResponse),
		blobs:    make(map[string][]byte),
		blobErrs: make(map[string]error),
	}
}

func (f *fakeCoreGitData) ListTree(ctx context.Context, req *review.ListTreeRequest) (*review.ListTreeResponse, error) {
	if tid, err := tenant.FromContext(ctx); err != nil || tid != req.TenantID {
		return nil, errors.New("tenant context mismatch in ListTree")
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	id := req.TreeOID
	if id == "" {
		id = req.CommitOID
	}
	resp, ok := f.trees[req.TenantID+"|"+req.RepoID+"|"+id]
	if !ok {
		return nil, review.ErrNotFound
	}
	return resp, nil
}

func (f *fakeCoreGitData) GetBlob(ctx context.Context, req *review.GetBlobRequest) ([]byte, error) {
	if tid, err := tenant.FromContext(ctx); err != nil || tid != req.TenantID {
		return nil, errors.New("tenant context mismatch in GetBlob")
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	key := req.TenantID + "|" + req.RepoID + "|" + req.BlobOID
	if err, hasErr := f.blobErrs[key]; hasErr {
		return nil, err
	}
	data, ok := f.blobs[key]
	if !ok {
		return nil, review.ErrNotFound
	}
	if req.MaxBytes > 0 && uint64(len(data)) > req.MaxBytes {
		return nil, errors.New("gitdata GetBlob: stream exceeded max_bytes")
	}
	return append([]byte(nil), data...), nil
}

func (f *fakeCoreGitData) ListRefs(ctx context.Context, req *review.ListRefsRequest) (*review.ListRefsResponse, error) {
	if tid, err := tenant.FromContext(ctx); err != nil || tid != req.TenantID {
		return nil, errors.New("tenant context mismatch in ListRefs")
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	pageKey := req.TenantID + "|" + req.RepoID + "|" + req.Cursor
	if page, ok := f.refPages[pageKey]; ok {
		return page, nil
	}
	refs, ok := f.refs[req.TenantID+"|"+req.RepoID]
	if !ok {
		return nil, review.ErrNotFound
	}
	return &review.ListRefsResponse{Refs: refs}, nil
}

func TestCoreGitSource_FetchTreeFiles_RecursiveAndFiltering(t *testing.T) {
	fake := newFakeCoreGitData()
	const (
		ct     = "core-tenant-1"
		cr     = "core-repo-1"
		commit = "1111111111111111111111111111111111111111"
	)

	fake.trees[ct+"|"+cr+"|"+commit] = &review.ListTreeResponse{
		TreeOID: "root-tree",
		Entries: []review.TreeEntry{
			{Name: "README.md", Path: "README.md", Type: "blob", OID: "b-readme", SizeBytes: 24},
			{Name: "config", Path: ".git/config", Type: "blob", OID: "b-git", SizeBytes: 10},
			{Name: "image.png", Path: "assets/image.png", Type: "blob", OID: "b-bin", SizeBytes: 16},
			{Name: "badutf8.txt", Path: "badutf8.txt", Type: "blob", OID: "b-utf8", SizeBytes: 8},
			{Name: "huge.txt", Path: "huge.txt", Type: "blob", OID: "b-huge", SizeBytes: 2048},
			{Name: "stream-huge.txt", Path: "stream-huge.txt", Type: "blob", OID: "b-stream-huge", SizeBytes: 0},
			{Name: "docs", Path: "docs", Type: "tree", OID: "tree-docs"},
		},
	}
	fake.trees[ct+"|"+cr+"|tree-docs"] = &review.ListTreeResponse{
		TreeOID: "tree-docs",
		Entries: []review.TreeEntry{
			{Name: "guide.md", Type: "blob", OID: "b-guide", SizeBytes: 30},
		},
	}
	fake.blobs[ct+"|"+cr+"|b-readme"] = []byte("# Hello Stravin\n")
	fake.blobs[ct+"|"+cr+"|b-git"] = []byte("secret git config")
	fake.blobs[ct+"|"+cr+"|b-bin"] = []byte("PNG\x00\x01\x02binary")
	fake.blobs[ct+"|"+cr+"|b-utf8"] = []byte{0xff, 0xfe, 0xfd}
	fake.blobs[ct+"|"+cr+"|b-huge"] = make([]byte, 2048)
	fake.blobs[ct+"|"+cr+"|b-stream-huge"] = make([]byte, 1500)
	fake.blobs[ct+"|"+cr+"|b-guide"] = []byte("nested layer guide\n")

	src := index.NewCoreGitSource(fake, index.CoreGitSourceConfig{
		MaxBlobBytes:  1024,
		MaxTotalBytes: 4096,
		MaxFiles:      50,
	})

	files, err := src.FetchTreeFiles(context.Background(), ct, cr, commit)
	if err != nil {
		t.Fatalf("FetchTreeFiles: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 indexed text files, got %d: %+v", len(files), files)
	}
	got := map[string]string{}
	for _, f := range files {
		got[f.Path] = f.Content
	}
	if got["README.md"] != "# Hello Stravin\n" {
		t.Fatalf("unexpected README.md content: %q", got["README.md"])
	}
	if got["docs/guide.md"] != "nested layer guide\n" {
		t.Fatalf("unexpected docs/guide.md content: %q", got["docs/guide.md"])
	}
}

func TestCoreGitSource_ListBranchRefs_PaginationAndFiltering(t *testing.T) {
	fake := newFakeCoreGitData()
	const (
		ct = "core-tenant-1"
		cr = "core-repo-1"
	)
	fake.refPages[ct+"|"+cr+"|"] = &review.ListRefsResponse{
		Refs: []review.RefEntry{
			{Name: "refs/heads/main", TargetOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", IsDefault: true},
			{Name: "refs/tags/v1.0.0", TargetOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
			{Name: "refs/heads/deleted", TargetOID: "0000000000000000000000000000000000000000"},
		},
		NextCursor: "page-2",
	}
	fake.refPages[ct+"|"+cr+"|page-2"] = &review.ListRefsResponse{
		Refs: []review.RefEntry{
			{Name: "refs/heads/layer-1", TargetOID: "cccccccccccccccccccccccccccccccccccccccc"},
		},
	}

	src := index.NewCoreGitSource(fake)
	refs, err := src.ListBranchRefs(context.Background(), ct, cr)
	if err != nil {
		t.Fatalf("ListBranchRefs: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 branch refs, got %+v", refs)
	}
	if refs[0].RefName != "refs/heads/main" || refs[1].RefName != "refs/heads/layer-1" {
		t.Fatalf("unexpected branch refs: %+v", refs)
	}
}

type flakyCatalogResolver struct {
	inner     index.CatalogResolver
	failLists int
	listCalls int
}

func (f *flakyCatalogResolver) ResolveByCoreKeys(ctx context.Context, coreTenantID, coreRepoID string) (index.CatalogRepo, error) {
	return f.inner.ResolveByCoreKeys(ctx, coreTenantID, coreRepoID)
}

func (f *flakyCatalogResolver) ListRepositories(ctx context.Context, tenantID string) ([]index.CatalogRepo, error) {
	f.listCalls++
	if f.listCalls <= f.failLists {
		return nil, errors.New("stravin-review starting up")
	}
	return f.inner.ListRepositories(ctx, tenantID)
}

type mapRBACChecker struct {
	allowed map[string]bool // key: tenant|actor|repo
}

func (m *mapRBACChecker) CheckPermission(_ context.Context, tenantID, actorID, repoID, _ string) (bool, error) {
	return m.allowed[tenantID+"|"+actorID+"|"+repoID], nil
}

func TestIngestor_CoreRelayEnvelope_UUIDMappingAndBranchDelete(t *testing.T) {
	const (
		internalToken  = "test-internal-token"
		coreTenantUUID = "tenant-uuid-1111"
		coreRepoUUID   = "repo-uuid-2222"
		mainOID        = "1111111111111111111111111111111111111111"
		layer1OID      = "2222222222222222222222222222222222222222"
	)

	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(reviewStore)
	defaultCtx := tenant.WithTenant(context.Background(), "default")
	if err := reviewStore.UpsertRepository(defaultCtx, &review.Repository{
		ID:            coreRepoUUID,
		TenantID:      "default",
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "hello",
		Name:          "bar",
		FullName:      "hello/bar",
		Visibility:    review.RepoVisibilityPublic,
		DefaultBranch: "main",
		CoreTenantID:  coreTenantUUID,
		CoreRepoID:    coreRepoUUID,
	}); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithInternalToken(internalToken)))
	defer reviewSrv.Close()

	fakeCore := newFakeCoreGitData()
	fakeCore.trees[coreTenantUUID+"|"+coreRepoUUID+"|"+mainOID] = &review.ListTreeResponse{
		Entries: []review.TreeEntry{{Name: "README.md", Path: "README.md", Type: "blob", OID: "b-main"}},
	}
	fakeCore.blobs[coreTenantUUID+"|"+coreRepoUUID+"|b-main"] = []byte("hello main branch\n")

	fakeCore.trees[coreTenantUUID+"|"+coreRepoUUID+"|"+layer1OID] = &review.ListTreeResponse{
		Entries: []review.TreeEntry{{Name: "layer1.md", Path: "layer1.md", Type: "blob", OID: "b-l1"}},
	}
	fakeCore.blobs[coreTenantUUID+"|"+coreRepoUUID+"|b-l1"] = []byte("this is layer one content\n")

	engine := index.NewEngine()
	coreSrc := index.NewCoreGitSource(fakeCore)
	catalog := index.NewHTTPReviewCatalogResolver(reviewSrv.URL, internalToken, reviewSrv.Client())
	ing := index.NewIngestor(engine, coreSrc, index.WithCatalogResolver(catalog))

	// Ingest stravin-relay shape for main and layer-1.
	mainMsg := `{"event_id":"evt-1","data":{"ref_name":"refs/heads/main","old_oid":"0000000000000000000000000000000000000000","oid":"` + mainOID + `","tree_oid":"t1"}}`
	if err := ing.HandleRawCoreMessage(context.Background(), "stravin.core."+coreTenantUUID+"."+coreRepoUUID+".ref.updated", []byte(mainMsg)); err != nil {
		t.Fatalf("HandleRawCoreMessage main: %v", err)
	}
	layer1Msg := `{"event_id":"evt-2","data":{"ref_name":"refs/heads/layer-1","old_oid":"0000000000000000000000000000000000000000","oid":"` + layer1OID + `","tree_oid":"t2"}}`
	if err := ing.HandleRawCoreMessage(context.Background(), "stravin.core."+coreTenantUUID+"."+coreRepoUUID+".ref.updated", []byte(layer1Msg)); err != nil {
		t.Fatalf("HandleRawCoreMessage layer-1: %v", err)
	}

	// Search under Platform catalog repo_id ("hello/bar") finds layer1.md on refs/heads/layer-1.
	res, err := engine.Search(defaultCtx, index.SearchRequest{Query: "layer", RepoIDs: []string{"hello/bar"}})
	if err != nil {
		t.Fatalf("Search layer: %v", err)
	}
	if len(res.Hits) != 1 || res.Hits[0].RepoID != "hello/bar" || res.Hits[0].RefName != "refs/heads/layer-1" || res.Hits[0].Path != "layer1.md" {
		t.Fatalf("unexpected search hits: %+v", res.Hits)
	}

	// Delete refs/heads/layer-1 via zero OID -> purges only layer-1, keeps main.
	deleteMsg := `{"event_id":"evt-3","data":{"ref_name":"refs/heads/layer-1","old_oid":"` + layer1OID + `","oid":"0000000000000000000000000000000000000000"}}`
	if err := ing.HandleRawCoreMessage(context.Background(), "stravin.core."+coreTenantUUID+"."+coreRepoUUID+".ref.updated", []byte(deleteMsg)); err != nil {
		t.Fatalf("HandleRawCoreMessage delete branch: %v", err)
	}

	afterDel, err := engine.Search(defaultCtx, index.SearchRequest{Query: "layer", RepoIDs: []string{"hello/bar"}})
	if err != nil {
		t.Fatalf("Search after branch delete: %v", err)
	}
	if len(afterDel.Hits) != 0 {
		t.Fatalf("expected 0 hits after branch delete, got %+v", afterDel.Hits)
	}

	mainStill, err := engine.Search(defaultCtx, index.SearchRequest{Query: "main", RepoIDs: []string{"hello/bar"}})
	if err != nil {
		t.Fatalf("Search main still present: %v", err)
	}
	if len(mainStill.Hits) != 1 || mainStill.Hits[0].RefName != "refs/heads/main" {
		t.Fatalf("expected main branch still indexed, got %+v", mainStill.Hits)
	}

	// Repo deleted purges remaining branches.
	repoDelMsg := `{"event_id":"evt-4","event_type":"repo.deleted","tenant_id":"` + coreTenantUUID + `","repo_id":"` + coreRepoUUID + `"}`
	if err := ing.HandleRawCoreMessage(context.Background(), "stravin.core."+coreTenantUUID+"."+coreRepoUUID+".repo.deleted", []byte(repoDelMsg)); err != nil {
		t.Fatalf("HandleRawCoreMessage repo.deleted: %v", err)
	}
	afterRepoDel, err := engine.Search(defaultCtx, index.SearchRequest{Query: "main", RepoIDs: []string{"hello/bar"}})
	if err != nil {
		t.Fatalf("Search after repo delete: %v", err)
	}
	if len(afterRepoDel.Hits) != 0 {
		t.Fatalf("expected 0 hits after repo delete, got %+v", afterRepoDel.Hits)
	}
}

func TestIngestor_Backfill_MultiBranchSearchAndRBAC(t *testing.T) {
	const (
		internalToken = "backfill-secret"
		ct1           = "core-t-hello"
		cr1           = "core-r-bar"
		ct2           = "core-t-secret"
		cr2           = "core-r-private"
		mainOID       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		layer1OID     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		layer2OID     = "cccccccccccccccccccccccccccccccccccccccc"
		privOID       = "dddddddddddddddddddddddddddddddddddddddd"
	)

	reviewStore := review.NewMemoryStore()
	reviewSvc := review.NewService(reviewStore)
	defaultCtx := tenant.WithTenant(context.Background(), "default")
	if err := reviewStore.UpsertRepository(defaultCtx, &review.Repository{
		ID:            cr1,
		TenantID:      "default",
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "hello",
		Name:          "bar",
		FullName:      "hello/bar",
		Visibility:    review.RepoVisibilityPublic,
		DefaultBranch: "main",
		CoreTenantID:  ct1,
		CoreRepoID:    cr1,
	}); err != nil {
		t.Fatalf("UpsertRepository hello/bar: %v", err)
	}
	if err := reviewStore.UpsertRepository(defaultCtx, &review.Repository{
		ID:            cr2,
		TenantID:      "default",
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "secret",
		Name:          "vault",
		FullName:      "secret/vault",
		Visibility:    review.RepoVisibilityPrivate,
		DefaultBranch: "main",
		CoreTenantID:  ct2,
		CoreRepoID:    cr2,
	}); err != nil {
		t.Fatalf("UpsertRepository secret/vault: %v", err)
	}
	reviewSrv := httptest.NewServer(review.NewHandler(reviewSvc, review.WithInternalToken(internalToken)))
	defer reviewSrv.Close()

	fakeCore := newFakeCoreGitData()
	fakeCore.refs[ct1+"|"+cr1] = []review.RefEntry{
		{Name: "refs/heads/main", TargetOID: mainOID, IsDefault: true},
		{Name: "refs/heads/layer-1", TargetOID: layer1OID},
		{Name: "refs/heads/layer2", TargetOID: layer2OID},
	}
	fakeCore.trees[ct1+"|"+cr1+"|"+mainOID] = &review.ListTreeResponse{
		Entries: []review.TreeEntry{{Name: "README.md", Path: "README.md", Type: "blob", OID: "b-readme"}},
	}
	fakeCore.blobs[ct1+"|"+cr1+"|b-readme"] = []byte("# Bar repo\n")

	fakeCore.trees[ct1+"|"+cr1+"|"+layer1OID] = &review.ListTreeResponse{
		Entries: []review.TreeEntry{{Name: "layer1.md", Path: "layer1.md", Type: "blob", OID: "b-l1"}},
	}
	fakeCore.blobs[ct1+"|"+cr1+"|b-l1"] = []byte("first layer markdown\n")

	fakeCore.trees[ct1+"|"+cr1+"|"+layer2OID] = &review.ListTreeResponse{
		Entries: []review.TreeEntry{{Name: "layer2.md", Path: "layer2.md", Type: "blob", OID: "b-l2"}},
	}
	fakeCore.blobs[ct1+"|"+cr1+"|b-l2"] = []byte("second layer markdown\n")

	fakeCore.refs[ct2+"|"+cr2] = []review.RefEntry{
		{Name: "refs/heads/main", TargetOID: privOID, IsDefault: true},
	}
	fakeCore.trees[ct2+"|"+cr2+"|"+privOID] = &review.ListTreeResponse{
		Entries: []review.TreeEntry{{Name: "secret.md", Path: "secret.md", Type: "blob", OID: "b-sec"}},
	}
	fakeCore.blobs[ct2+"|"+cr2+"|b-sec"] = []byte("confidential layer secret\n")

	engine := index.NewEngine()
	coreSrc := index.NewCoreGitSource(fakeCore)
	httpCatalog := index.NewHTTPReviewCatalogResolver(reviewSrv.URL, internalToken, reviewSrv.Client())
	flaky := &flakyCatalogResolver{inner: httpCatalog, failLists: 1}

	ing := index.NewIngestor(
		engine,
		coreSrc,
		index.WithCatalogResolver(flaky),
		index.WithBackfillRetryDelays([]time.Duration{time.Millisecond, time.Millisecond}),
	)

	if err := ing.Backfill(context.Background(), nil); err != nil {
		t.Fatalf("Backfill: %v", err)
	}
	if flaky.listCalls != 2 {
		t.Fatalf("expected 2 ListRepositories calls (1 retry), got %d", flaky.listCalls)
	}

	// Searching "layer" in hello/bar without ref filter returns BOTH layer1.md (layer-1) and layer2.md (layer2).
	allBranches, err := engine.Search(defaultCtx, index.SearchRequest{
		Query:   "layer",
		RepoIDs: []string{"hello/bar"},
	})
	if err != nil {
		t.Fatalf("Search all branches: %v", err)
	}
	if len(allBranches.Hits) != 2 {
		t.Fatalf("expected 2 hits across layer-1 and layer2, got %+v", allBranches.Hits)
	}
	if allBranches.Hits[0].Path != "layer1.md" || allBranches.Hits[0].RefName != "refs/heads/layer-1" {
		t.Fatalf("unexpected hit[0]: %+v", allBranches.Hits[0])
	}
	if allBranches.Hits[1].Path != "layer2.md" || allBranches.Hits[1].RefName != "refs/heads/layer2" {
		t.Fatalf("unexpected hit[1]: %+v", allBranches.Hits[1])
	}

	// Explicit short ref filter ("layer-1") and full ref filter ("refs/heads/layer2").
	onlyL1, err := engine.Search(defaultCtx, index.SearchRequest{
		Query:   "layer",
		RepoIDs: []string{"hello/bar"},
		RefName: "layer-1",
	})
	if err != nil {
		t.Fatalf("Search ref=layer-1: %v", err)
	}
	if len(onlyL1.Hits) != 1 || onlyL1.Hits[0].Path != "layer1.md" {
		t.Fatalf("expected only layer1.md for ref=layer-1, got %+v", onlyL1.Hits)
	}

	onlyL2, err := engine.Search(defaultCtx, index.SearchRequest{
		Query:   "layer",
		RepoIDs: []string{"hello/bar"},
		RefName: "refs/heads/layer2",
	})
	if err != nil {
		t.Fatalf("Search ref=refs/heads/layer2: %v", err)
	}
	if len(onlyL2.Hits) != 1 || onlyL2.Hits[0].Path != "layer2.md" {
		t.Fatalf("expected only layer2.md for ref=refs/heads/layer2, got %+v", onlyL2.Hits)
	}

	// Strict tenant isolation: another tenant sees 0 hits.
	otherTenantCtx := tenant.WithTenant(context.Background(), "other-tenant")
	otherRes, err := engine.Search(otherTenantCtx, index.SearchRequest{Query: "layer"})
	if err != nil {
		t.Fatalf("Search other tenant: %v", err)
	}
	if len(otherRes.Hits) != 0 {
		t.Fatalf("expected 0 hits for other tenant, got %+v", otherRes.Hits)
	}

	// HTTP handler with RBAC: bob can read hello/bar (encoded as hello%2Fbar) but NOT secret/vault.
	checker := &mapRBACChecker{
		allowed: map[string]bool{
			"default|bob|hello/bar": true,
		},
	}
	h := index.NewHandler(engine, index.WithRBACChecker(checker))

	// Global search as bob returns only hello/bar hits, filtering out secret/vault.
	req := httptest.NewRequest(http.MethodGet, "/v1/index/search?q=layer", nil)
	req.Header.Set(tenant.HeaderName, "default")
	req.Header.Set(rbac.ActorHeaderName, "bob")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/index/search global: status %d: %s", rec.Code, rec.Body.String())
	}
	var globalResp index.SearchResponse
	if err := json.NewDecoder(rec.Body).Decode(&globalResp); err != nil {
		t.Fatalf("decode global search response: %v", err)
	}
	if len(globalResp.Hits) != 2 {
		t.Fatalf("expected 2 RBAC-filtered hits for bob, got %+v", globalResp.Hits)
	}
	for _, hit := range globalResp.Hits {
		if hit.RepoID != "hello/bar" {
			t.Fatalf("RBAC leaked unauthorized repo %q", hit.RepoID)
		}
	}

	// Encoded repo_id=hello%2Fbar query works seamlessly.
	reqRepo := httptest.NewRequest(http.MethodGet, "/v1/index/search?q=layer&repo_id=hello%2Fbar", nil)
	reqRepo.Header.Set(tenant.HeaderName, "default")
	reqRepo.Header.Set(rbac.ActorHeaderName, "bob")
	recRepo := httptest.NewRecorder()
	h.ServeHTTP(recRepo, reqRepo)
	if recRepo.Code != http.StatusOK {
		t.Fatalf("GET /v1/index/search repo_id=hello%%2Fbar: status %d: %s", recRepo.Code, recRepo.Body.String())
	}
	var repoResp index.SearchResponse
	if err := json.NewDecoder(recRepo.Body).Decode(&repoResp); err != nil {
		t.Fatalf("decode repo search response: %v", err)
	}
	if len(repoResp.Hits) != 2 {
		t.Fatalf("expected 2 hits for repo_id=hello%%2Fbar, got %+v", repoResp.Hits)
	}
}
