package review_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

type langMockGitData struct {
	mu       sync.Mutex
	refs     map[string]*review.ListRefsResponse // key: tenant|repo
	trees    map[string]*review.ListTreeResponse // key: tenant|repo|commitOrTree
	blobs    map[string][]byte                   // key: tenant|repo|blobOID
	treeHits map[string]int
	failRefs map[string]error
	failOnce map[string]*atomic.Int32
}

func newLangMockGitData() *langMockGitData {
	return &langMockGitData{
		refs:     make(map[string]*review.ListRefsResponse),
		trees:    make(map[string]*review.ListTreeResponse),
		blobs:    make(map[string][]byte),
		treeHits: make(map[string]int),
		failRefs: make(map[string]error),
		failOnce: make(map[string]*atomic.Int32),
	}
}

func (m *langMockGitData) InitRepo(_ context.Context, _ *review.InitRepoRequest) (*review.InitRepoResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *langMockGitData) GetDiff(_ context.Context, _ *review.GetDiffRequest) (*review.GetDiffResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *langMockGitData) GetCommitLog(_ context.Context, _ *review.GetCommitLogRequest) (*review.GetCommitLogResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *langMockGitData) MergeRefs(_ context.Context, _ *review.MergeRefsRequest) (*review.MergeRefsResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *langMockGitData) DeleteRef(_ context.Context, _ *review.DeleteRefRequest) (*review.DeleteRefResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *langMockGitData) ListChangedPaths(_ context.Context, _ *review.ListChangedPathsRequest) ([]review.ChangedPath, error) {
	return nil, errors.New("not implemented")
}

func (m *langMockGitData) ListRefs(_ context.Context, req *review.ListRefsRequest) (*review.ListRefsResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := req.TenantID + "|" + req.RepoID
	if counter, ok := m.failOnce[key]; ok && counter.Add(-1) >= 0 {
		return nil, errors.New("transient core unavailable")
	}
	if err := m.failRefs[key]; err != nil {
		return nil, err
	}
	if resp, ok := m.refs[key]; ok {
		return resp, nil
	}
	return &review.ListRefsResponse{DefaultBranch: "main", Refs: []review.RefEntry{}}, nil
}

func (m *langMockGitData) ListTree(_ context.Context, req *review.ListTreeRequest) (*review.ListTreeResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.treeHits[req.TenantID+"|"+req.RepoID]++
	refKey := req.TreeOID
	if refKey == "" {
		refKey = req.CommitOID
	}
	key := req.TenantID + "|" + req.RepoID + "|" + refKey
	if resp, ok := m.trees[key]; ok {
		return resp, nil
	}
	return &review.ListTreeResponse{Entries: []review.TreeEntry{}}, nil
}

func (m *langMockGitData) GetBlob(_ context.Context, req *review.GetBlobRequest) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := req.TenantID + "|" + req.RepoID + "|" + req.BlobOID
	raw, ok := m.blobs[key]
	if !ok {
		return nil, review.ErrNotFound
	}
	if req.MaxBytes > 0 && uint64(len(raw)) > req.MaxBytes {
		return nil, errors.New("blob exceeds max_bytes")
	}
	return append([]byte(nil), raw...), nil
}

func TestDetectLanguage(t *testing.T) {
	cases := []struct {
		path     string
		wantLang string
		wantOK   bool
	}{
		{path: "cmd/main.go", wantLang: "Go", wantOK: true},
		{path: "web/src/App.tsx", wantLang: "TypeScript", wantOK: true},
		{path: "web/src/helpers.ts", wantLang: "TypeScript", wantOK: true},
		{path: "scripts/build.js", wantLang: "JavaScript", wantOK: true},
		{path: "scripts/app.jsx", wantLang: "JavaScript", wantOK: true},
		{path: "ml/train.py", wantLang: "Python", wantOK: true},
		{path: "crates/core/src/lib.rs", wantLang: "Rust", wantOK: true},
		{path: "README.md", wantLang: "Markdown", wantOK: true},
		{path: ".stravin/workflows/ci.yml", wantLang: "YAML", wantOK: true},
		{path: "config.yaml", wantLang: "YAML", wantOK: true},
		{path: "migrations/001_init.sql", wantLang: "SQL", wantOK: true},
		{path: "styles/theme.css", wantLang: "CSS", wantOK: true},
		{path: "index.html", wantLang: "HTML", wantOK: true},
		{path: "scripts/deploy.sh", wantLang: "Shell", wantOK: true},
		{path: "Dockerfile", wantLang: "Dockerfile", wantOK: true},
		{path: "deploy/Dockerfile.prod", wantLang: "Dockerfile", wantOK: true},
		{path: "service.dockerfile", wantLang: "Dockerfile", wantOK: true},
		{path: "Makefile", wantLang: "Makefile", wantOK: true},
		{path: "mk/rules.mk", wantLang: "Makefile", wantOK: true},
		{path: "package.json", wantLang: "JSON", wantOK: true},
		{path: "proto/gitdata.proto", wantLang: "Protobuf", wantOK: true},
		{path: "ci/pipeline.cue", wantLang: "CUE", wantOK: true},
		{path: "assets/logo.svg", wantLang: "SVG", wantOK: true},
		{path: "Cargo.toml", wantLang: "TOML", wantOK: true},
		{path: "Main.java", wantLang: "Java", wantOK: true},
		{path: "util.c", wantLang: "C", wantOK: true},
		{path: "engine.cpp", wantLang: "C++", wantOK: true},
		{path: "app.rb", wantLang: "Ruby", wantOK: true},
		{path: "App.swift", wantLang: "Swift", wantOK: true},
		{path: "Main.kt", wantLang: "Kotlin", wantOK: true},
		{path: "infra/main.tf", wantLang: "HCL", wantOK: true},

		// Skipped paths & lockfiles & unknown extensions.
		{path: ".git/config", wantOK: false},
		{path: "node_modules/react/index.js", wantOK: false},
		{path: "vendor/github.com/pkg/errors/errors.go", wantOK: false},
		{path: "dist/bundle.js", wantOK: false},
		{path: "pnpm-lock.yaml", wantOK: false},
		{path: "web/pnpm-lock.yaml", wantOK: false},
		{path: "package-lock.json", wantOK: false},
		{path: "Cargo.lock", wantOK: false},
		{path: "go.sum", wantOK: false},
		{path: "static/app.min.js", wantOK: false},
		{path: "assets/photo.png", wantOK: false},
		{path: "LICENSE", wantOK: false},
	}

	for _, tc := range cases {
		got, ok := review.DetectLanguage(tc.path)
		if ok != tc.wantOK || got != tc.wantLang {
			t.Errorf("DetectLanguage(%q) = (%q, %v), want (%q, %v)", tc.path, got, ok, tc.wantLang, tc.wantOK)
		}
	}
}

func TestComputeRepoLanguages_RecursiveAndBlobFallback(t *testing.T) {
	const (
		coreTenant = "tenant-a"
		coreRepo   = "repo-1"
		commitOID  = "1111111111111111111111111111111111111111"
	)

	git := newLangMockGitData()
	git.refs[coreTenant+"|"+coreRepo] = &review.ListRefsResponse{
		DefaultBranch: "main",
		HeadOID:       commitOID,
		Refs: []review.RefEntry{{
			Name:      "refs/heads/main",
			ShortName: "main",
			TargetOID: commitOID,
			Kind:      "branch",
			IsDefault: true,
		}},
	}
	git.trees[coreTenant+"|"+coreRepo+"|"+commitOID] = &review.ListTreeResponse{
		TreeOID: "root-tree",
		Entries: []review.TreeEntry{
			{Name: "Dockerfile", Path: "Dockerfile", Type: "blob", OID: "blob-docker", SizeBytes: 250},
			{Name: "pnpm-lock.yaml", Path: "pnpm-lock.yaml", Type: "blob", OID: "blob-lock", SizeBytes: 90000},
			{Name: "logo.png", Path: "logo.png", Type: "blob", OID: "blob-png", SizeBytes: 4096},
			{Name: "src", Path: "src", Type: "tree", OID: "tree-src"},
			{Name: "vendor", Path: "vendor", Type: "tree", OID: "tree-vendor"},
			{Name: "node_modules", Path: "node_modules", Type: "tree", OID: "tree-nm"},
		},
	}
	git.trees[coreTenant+"|"+coreRepo+"|tree-src"] = &review.ListTreeResponse{
		TreeOID: "tree-src",
		Entries: []review.TreeEntry{
			{Name: "main.go", Path: "src/main.go", Type: "blob", OID: "blob-go", SizeBytes: 1200},
			{Name: "empty.go", Path: "src/empty.go", Type: "blob", OID: "blob-empty", SizeBytes: 0},
			{Name: "app.tsx", Path: "src/app.tsx", Type: "blob", OID: "blob-tsx", SizeBytes: 0}, // triggers GetBlob fallback
		},
	}
	// If vendor or node_modules were erroneously walked, these would pollute results.
	git.trees[coreTenant+"|"+coreRepo+"|tree-vendor"] = &review.ListTreeResponse{
		TreeOID: "tree-vendor",
		Entries: []review.TreeEntry{
			{Name: "dep.go", Path: "vendor/dep.go", Type: "blob", OID: "blob-vendor", SizeBytes: 99999},
		},
	}
	git.trees[coreTenant+"|"+coreRepo+"|tree-nm"] = &review.ListTreeResponse{
		TreeOID: "tree-nm",
		Entries: []review.TreeEntry{
			{Name: "lib.js", Path: "node_modules/lib.js", Type: "blob", OID: "blob-nm", SizeBytes: 88888},
		},
	}
	git.blobs[coreTenant+"|"+coreRepo+"|blob-tsx"] = make([]byte, 800)
	git.blobs[coreTenant+"|"+coreRepo+"|blob-empty"] = []byte{}

	// 1. Direct commit OID.
	got, err := review.ComputeRepoLanguages(context.Background(), git, coreTenant, coreRepo, commitOID)
	if err != nil {
		t.Fatalf("ComputeRepoLanguages(oid) error: %v", err)
	}
	want := map[string]int64{
		"Go":         1200,
		"TypeScript": 800,
		"Dockerfile": 250,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("ComputeRepoLanguages(oid) = %v, want %v", got, want)
	}

	// 2. Empty refOrOID resolves default branch via ListRefs.
	gotDefault, err := review.ComputeRepoLanguages(context.Background(), git, coreTenant, coreRepo, "")
	if err != nil {
		t.Fatalf("ComputeRepoLanguages(default) error: %v", err)
	}
	if !maps.Equal(gotDefault, want) {
		t.Fatalf("ComputeRepoLanguages(default) = %v, want %v", gotDefault, want)
	}
}

func TestLanguageStatsConsumer_HandleMessage(t *testing.T) {
	const (
		coreTenant = "default"
		coreRepo   = "repo_01lang"
		mainOID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		featOID    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	store := review.NewMemoryStore()
	git := newLangMockGitData()
	git.trees[coreTenant+"|"+coreRepo+"|"+mainOID] = &review.ListTreeResponse{
		TreeOID: "t-main",
		Entries: []review.TreeEntry{
			{Name: "server.go", Path: "server.go", Type: "blob", OID: "b1", SizeBytes: 3400},
			{Name: "README.md", Path: "README.md", Type: "blob", OID: "b2", SizeBytes: 600},
		},
	}
	git.trees[coreTenant+"|"+coreRepo+"|"+featOID] = &review.ListTreeResponse{
		TreeOID: "t-feat",
		Entries: []review.TreeEntry{
			{Name: "experiment.py", Path: "experiment.py", Type: "blob", OID: "b3", SizeBytes: 5000},
		},
	}

	svc := review.NewService(store, review.WithGitDataClient(git))
	ctx := tenant.WithTenant(context.Background(), "default")

	if err := store.UpsertRepository(ctx, &review.Repository{
		ID:            "repo_01lang",
		TenantID:      "default",
		OwnerType:     review.RepoOwnerTypeOrg,
		OwnerSlug:     "hello",
		Name:          "bar",
		FullName:      "hello/bar",
		CoreTenantID:  coreTenant,
		CoreRepoID:    coreRepo,
		Description:   "keep my description",
		Topics:        []string{"git", "platform"},
		Visibility:    review.RepoVisibilityPublic,
		DefaultBranch: "main",
		StarCount:     42,
		Languages:     map[string]int64{},
	}); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	consumer := review.NewLanguageStatsConsumer(svc, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// 1. Push to non-default branch should be ignored.
	featMsg, _ := json.Marshal(map[string]any{
		"tenant_id": coreTenant,
		"repo_id":   coreRepo,
		"data": map[string]any{
			"ref_name": "refs/heads/feature/test",
			"new_oid":  featOID,
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.default.repo_01lang.ref.updated", featMsg); err != nil {
		t.Fatalf("HandleMessage(feature) error: %v", err)
	}
	repoAfterFeat, err := svc.GetRepository(ctx, "hello", "bar")
	if err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	if len(repoAfterFeat.Languages) != 0 {
		t.Fatalf("expected empty languages after non-default push, got %v", repoAfterFeat.Languages)
	}

	// 2. Push to default branch with zero OID (deletion) should be ignored.
	delMsg, _ := json.Marshal(map[string]any{
		"tenant_id": coreTenant,
		"repo_id":   coreRepo,
		"data": map[string]any{
			"ref": "refs/heads/main",
			"oid": "0000000000000000000000000000000000000000",
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.default.repo_01lang.ref.updated", delMsg); err != nil {
		t.Fatalf("HandleMessage(delete) error: %v", err)
	}

	// 3. Push to default branch updates languages_json without clobbering other fields.
	mainMsg, _ := json.Marshal(map[string]any{
		"tenant_id": coreTenant,
		"repo_id":   coreRepo,
		"data": map[string]any{
			"ref": "refs/heads/main",
			"oid": mainOID,
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.default.repo_01lang.ref.updated", mainMsg); err != nil {
		t.Fatalf("HandleMessage(main) error: %v", err)
	}

	repoAfterMain, err := svc.GetRepository(ctx, "hello", "bar")
	if err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	wantLangs := map[string]int64{"Go": 3400, "Markdown": 600}
	if !maps.Equal(repoAfterMain.Languages, wantLangs) {
		t.Fatalf("Languages = %v, want %v", repoAfterMain.Languages, wantLangs)
	}
	if repoAfterMain.Description != "keep my description" || repoAfterMain.StarCount != 42 || len(repoAfterMain.Topics) != 2 {
		t.Fatalf("UpdateRepositoryLanguages clobbered metadata: %+v", repoAfterMain)
	}

	// 4. Push for unknown repo returns nil cleanly.
	unknownMsg, _ := json.Marshal(map[string]any{
		"tenant_id": coreTenant,
		"repo_id":   "unknown_repo",
		"data": map[string]any{
			"ref": "refs/heads/main",
			"oid": mainOID,
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.default.unknown_repo.ref.updated", unknownMsg); err != nil {
		t.Fatalf("HandleMessage(unknown) error: %v", err)
	}
}

func TestBackfillLanguages(t *testing.T) {
	store := review.NewMemoryStore()
	git := newLangMockGitData()

	const (
		oidA = "1111111111111111111111111111111111111111"
		oidC = "3333333333333333333333333333333333333333"
	)

	// Repo A (tenant "default", empty languages) -> should be backfilled.
	git.refs["default|repo-a"] = &review.ListRefsResponse{
		DefaultBranch: "main",
		HeadOID:       oidA,
		Refs:          []review.RefEntry{{Name: "refs/heads/main", ShortName: "main", TargetOID: oidA, Kind: "branch", IsDefault: true}},
	}
	git.trees["default|repo-a|"+oidA] = &review.ListTreeResponse{
		TreeOID: "ta",
		Entries: []review.TreeEntry{
			{Name: "main.go", Path: "main.go", Type: "blob", OID: "ba1", SizeBytes: 1500},
		},
	}

	// Repo C (tenant "acme", empty languages, fails first attempt then succeeds on retry).
	var failCounter atomic.Int32
	failCounter.Store(1)
	git.failOnce["acme|repo-c"] = &failCounter
	git.refs["acme|repo-c"] = &review.ListRefsResponse{
		DefaultBranch: "trunk",
		HeadOID:       oidC,
		Refs:          []review.RefEntry{{Name: "refs/heads/trunk", ShortName: "trunk", TargetOID: oidC, Kind: "branch", IsDefault: true}},
	}
	git.trees["acme|repo-c|"+oidC] = &review.ListTreeResponse{
		TreeOID: "tc",
		Entries: []review.TreeEntry{
			{Name: "lib.rs", Path: "src/lib.rs", Type: "blob", OID: "bc1", SizeBytes: 2200},
		},
	}

	svc := review.NewService(store, review.WithGitDataClient(git))
	ctxDefault := tenant.WithTenant(context.Background(), "default")
	ctxAcme := tenant.WithTenant(context.Background(), "acme")

	if err := store.UpsertRepository(ctxDefault, &review.Repository{
		ID: "id-a", TenantID: "default", OwnerType: review.RepoOwnerTypeOrg, OwnerSlug: "hello", Name: "bar",
		FullName: "hello/bar", CoreTenantID: "default", CoreRepoID: "repo-a",
		Visibility: review.RepoVisibilityPublic, DefaultBranch: "main", Languages: map[string]int64{},
	}); err != nil {
		t.Fatalf("UpsertRepository A: %v", err)
	}
	if err := store.UpsertRepository(ctxDefault, &review.Repository{
		ID: "id-b", TenantID: "default", OwnerType: review.RepoOwnerTypeOrg, OwnerSlug: "hello", Name: "already",
		FullName: "hello/already", CoreTenantID: "default", CoreRepoID: "repo-b",
		Visibility: review.RepoVisibilityPublic, DefaultBranch: "main", Languages: map[string]int64{"Rust": 999},
	}); err != nil {
		t.Fatalf("UpsertRepository B: %v", err)
	}
	if err := store.UpsertRepository(ctxAcme, &review.Repository{
		ID: "id-c", TenantID: "acme", OwnerType: review.RepoOwnerTypeOrg, OwnerSlug: "acme", Name: "engine",
		FullName: "acme/engine", CoreTenantID: "acme", CoreRepoID: "repo-c",
		Visibility: review.RepoVisibilityPrivate, DefaultBranch: "trunk", Languages: map[string]int64{},
	}); err != nil {
		t.Fatalf("UpsertRepository C: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc.BackfillLanguagesWithRetry(context.Background(), logger, 3, time.Millisecond)

	repoA, err := svc.GetRepository(ctxDefault, "hello", "bar")
	if err != nil {
		t.Fatalf("GetRepository A: %v", err)
	}
	if !maps.Equal(repoA.Languages, map[string]int64{"Go": 1500}) {
		t.Fatalf("repoA.Languages = %v, want {Go: 1500}", repoA.Languages)
	}

	repoB, err := svc.GetRepository(ctxDefault, "hello", "already")
	if err != nil {
		t.Fatalf("GetRepository B: %v", err)
	}
	if !maps.Equal(repoB.Languages, map[string]int64{"Rust": 999}) {
		t.Fatalf("repoB.Languages = %v, want {Rust: 999}", repoB.Languages)
	}
	if hits := git.treeHits["default|repo-b"]; hits != 0 {
		t.Fatalf("expected repo-b to be skipped, got %d ListTree hits", hits)
	}

	repoC, err := svc.GetRepository(ctxAcme, "acme", "engine")
	if err != nil {
		t.Fatalf("GetRepository C: %v", err)
	}
	if !maps.Equal(repoC.Languages, map[string]int64{"Rust": 2200}) {
		t.Fatalf("repoC.Languages = %v, want {Rust: 2200}", repoC.Languages)
	}
}
