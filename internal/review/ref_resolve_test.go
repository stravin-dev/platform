package review

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestShortenRefName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"refs/heads/main", "main"},
		{"refs/heads/feat/login", "feat/login"},
		{"refs/tags/v1.0.0", "v1.0.0"},
		{"refs/tags/release/v2.0.0", "release/v2.0.0"},
		{"714c661", "714c661"},
		{"  refs/heads/dev  ", "dev"},
	}
	for _, tc := range cases {
		if got := ShortenRefName(tc.in); got != tc.want {
			t.Errorf("ShortenRefName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveRefAndPath(t *testing.T) {
	refs := []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", Kind: "branch", IsDefault: true},
		{Name: "refs/heads/feat", ShortName: "feat", Kind: "branch"},
		{Name: "refs/heads/feat/login", ShortName: "feat/login", Kind: "branch"},
		{Name: "refs/heads/feat/login/oauth", ShortName: "feat/login/oauth", Kind: "branch"},
		{Name: "refs/tags/v1.0.0", ShortName: "v1.0.0", Kind: "tag"},
		{Name: "refs/tags/release/v2.0.0", ShortName: "release/v2.0.0", Kind: "tag"},
	}

	t.Run("longest-prefix matching across branches, tags, SHAs, and legacy refs", func(t *testing.T) {
		cases := []struct {
			name     string
			tail     string
			wantRef  string
			wantPath string
		}{
			{"simple branch with file", "main/docs/guide.md", "main", "docs/guide.md"},
			{"slash branch beats shorter prefix", "feat/login/README.md", "feat/login", "README.md"},
			{"deepest slash branch wins", "feat/login/oauth/cmd/main.go", "feat/login/oauth", "cmd/main.go"},
			{"slash branch at root", "feat/login", "feat/login", ""},
			{"tag without slash", "v1.0.0/docs", "v1.0.0", "docs"},
			{"tag with slash", "release/v2.0.0/docs/api.md", "release/v2.0.0", "docs/api.md"},
			{"commit SHA fallback", "714c661/README.md", "714c661", "README.md"},
			{"commit SHA root", "714c661", "714c661", ""},
			{"legacy full branch ref", "refs/heads/main/README.md", "refs/heads/main", "README.md"},
			{"legacy full slash branch ref", "refs/heads/feat/login/README.md", "refs/heads/feat/login", "README.md"},
			{"legacy full tag ref", "refs/tags/v1.0.0/docs", "refs/tags/v1.0.0", "docs"},
			{"legacy unknown full ref fallback", "refs/heads/other/file.txt", "refs/heads/other", "file.txt"},
			{"file path with spaces", "feat/login/my file.md", "feat/login", "my file.md"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := ResolveRefAndPath(tc.tail, refs)
				if err != nil {
					t.Fatalf("ResolveRefAndPath(%q) unexpected error: %v", tc.tail, err)
				}
				if got.Ref != tc.wantRef || got.Path != tc.wantPath {
					t.Fatalf("ResolveRefAndPath(%q) = (ref=%q, path=%q), want (ref=%q, path=%q)",
						tc.tail, got.Ref, got.Path, tc.wantRef, tc.wantPath)
				}
			})
		}
	})

	t.Run("strictly rejects path traversal, NUL bytes, backslashes, and leading slashes", func(t *testing.T) {
		badTails := []string{
			"",
			"/",
			"/main/README.md",
			"../etc/passwd",
			"main/../../etc/passwd",
			"feat/login/../secret",
			"main/./README.md",
			"feat/login/\x00README.md",
			"main\\README.md",
			"-main/README.md",
			"main/-flag",
			"main//README.md",
		}
		for _, tail := range badTails {
			if _, err := ResolveRefAndPath(tail, refs); !errors.Is(err, ErrInvalidArgument) {
				t.Errorf("ResolveRefAndPath(%q) error = %v, want ErrInvalidArgument", tail, err)
			}
		}
	})
}

func TestHTTP_ResolveRefAndRefPathTreeBlob(t *testing.T) {
	store := NewMemoryStore()
	gitData := &stubBrowserGitData{
		refsResp: &ListRefsResponse{
			DefaultBranch: "main",
			Refs: []RefEntry{
				{Name: "refs/heads/main", ShortName: "main", TargetOID: "1111111111111111111111111111111111111111", Kind: "branch", IsDefault: true},
				{Name: "refs/heads/feat/login", ShortName: "feat/login", TargetOID: "2222222222222222222222222222222222222222", Kind: "branch"},
				{Name: "refs/tags/release/v1.0.0", ShortName: "release/v1.0.0", TargetOID: "3333333333333333333333333333333333333333", Kind: "tag"},
			},
		},
		commitLogResp: &GetCommitLogResponse{
			Commits: []CommitEntry{{OID: "2222222222222222222222222222222222222222", ShortOID: "2222222", Subject: "login"}},
		},
		trees: map[string]*ListTreeResponse{
			"": {
				TreeOID: "t_root",
				Entries: []TreeEntry{
					{Name: "README.md", Path: "README.md", Mode: "100644", Type: "blob", OID: "b_readme", SizeBytes: 11},
				},
			},
			"docs": {
				TreeOID: "t_docs",
				Entries: []TreeEntry{
					{Name: "guide.md", Path: "docs/guide.md", Mode: "100644", Type: "blob", OID: "b_guide", SizeBytes: 10},
				},
			},
		},
		blobs: map[string][]byte{
			"b_readme": []byte("# Login PR\n"),
		},
	}

	svc := NewService(store, WithGitDataClient(gitData))
	ctx := tenant.WithTenant(context.Background(), "hello")
	if _, err := svc.UpsertRepository(ctx, UpsertRepositoryInput{
		OwnerType:  RepoOwnerTypeOrg,
		OwnerSlug:  "hello",
		Name:       "bar",
		Visibility: RepoVisibilityPublic,
	}); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	h := NewHandler(svc)

	// 1. /resolve-ref resolves slash branch
	req := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/hello/bar/resolve-ref?path=feat/login/README.md", nil)
	req.Header.Set(tenant.HeaderName, "hello")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve-ref status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resolved ResolvedRefPath
	if err := json.Unmarshal(rec.Body.Bytes(), &resolved); err != nil {
		t.Fatalf("unmarshal resolve-ref: %v", err)
	}
	if resolved.Ref != "feat/login" || resolved.Path != "README.md" {
		t.Fatalf("resolved = %+v, want ref=feat/login path=README.md", resolved)
	}

	// 2. /tree?ref_path=release/v1.0.0/docs resolves slash tag + directory
	treeReq := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/hello/bar/tree?ref_path=release/v1.0.0/docs", nil)
	treeReq.Header.Set(tenant.HeaderName, "hello")
	treeRec := httptest.NewRecorder()
	h.ServeHTTP(treeRec, treeReq)
	if treeRec.Code != http.StatusOK {
		t.Fatalf("tree ref_path status = %d, body = %s", treeRec.Code, treeRec.Body.String())
	}
	var treeResp RepoTreeResponse
	if err := json.Unmarshal(treeRec.Body.Bytes(), &treeResp); err != nil {
		t.Fatalf("unmarshal tree: %v", err)
	}
	if treeResp.Ref != "release/v1.0.0" || treeResp.Path != "docs" || len(treeResp.Entries) != 1 {
		t.Fatalf("treeResp = %+v, want ref=release/v1.0.0 path=docs len=1", treeResp)
	}

	// 3. /blob?ref_path=feat/login/README.md resolves slash branch + file
	blobReq := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/hello/bar/blob?ref_path=feat/login/README.md", nil)
	blobReq.Header.Set(tenant.HeaderName, "hello")
	blobRec := httptest.NewRecorder()
	h.ServeHTTP(blobRec, blobReq)
	if blobRec.Code != http.StatusOK {
		t.Fatalf("blob ref_path status = %d, body = %s", blobRec.Code, blobRec.Body.String())
	}
	var blobResp RepoBlobResponse
	if err := json.Unmarshal(blobRec.Body.Bytes(), &blobResp); err != nil {
		t.Fatalf("unmarshal blob: %v", err)
	}
	if blobResp.Ref != "feat/login" || blobResp.Path != "README.md" || blobResp.Content != "# Login PR\n" {
		t.Fatalf("blobResp = %+v, want ref=feat/login path=README.md", blobResp)
	}

	// 4. Path traversal rejected with 400
	badReq := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/hello/bar/resolve-ref?path=feat/login/../../etc/passwd", nil)
	badReq.Header.Set(tenant.HeaderName, "hello")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("traversal resolve-ref status = %d, want 400", badRec.Code)
	}
}
