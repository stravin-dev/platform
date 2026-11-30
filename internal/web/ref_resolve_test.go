package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

func TestBFF_ShortRefTreeBlobResolutionAndSPA(t *testing.T) {
	gitData := &stubCoreGitData{
		refs: &review.ListRefsResponse{
			DefaultBranch: "main",
			HeadOID:       "1111111111111111111111111111111111111111",
			BranchCount:   2,
			TagCount:      2,
			Refs: []review.RefEntry{
				{Name: "refs/heads/main", ShortName: "main", TargetOID: "1111111111111111111111111111111111111111", Kind: "branch", IsDefault: true},
				{Name: "refs/heads/feat/login", ShortName: "feat/login", TargetOID: "2222222222222222222222222222222222222222", Kind: "branch"},
				{Name: "refs/tags/v1.0.0", ShortName: "v1.0.0", TargetOID: "3333333333333333333333333333333333333333", Kind: "tag"},
				{Name: "refs/tags/release/v2.0.0", ShortName: "release/v2.0.0", TargetOID: "4444444444444444444444444444444444444444", Kind: "tag"},
			},
		},
		trees: map[string]*review.ListTreeResponse{
			"": {
				TreeOID: "tree_root",
				Entries: []review.TreeEntry{
					{Name: "README.md", Path: "README.md", Mode: "100644", Type: "blob", OID: "b_readme", SizeBytes: 15},
				},
			},
			"docs": {
				TreeOID: "tree_docs",
				Entries: []review.TreeEntry{
					{Name: "guide.md", Path: "docs/guide.md", Mode: "100644", Type: "blob", OID: "b_guide", SizeBytes: 12},
				},
			},
		},
		blobs: map[string][]byte{
			"b_readme": []byte("# Hello World!\n"),
			"b_guide":  []byte("# Docs Guide"),
		},
	}

	env := newBrowserTestEnv(t, gitData)
	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := env.reviewSvc.UpsertRepository(ctx, review.UpsertRepositoryInput{
		OwnerType:  review.RepoOwnerTypeOrg,
		OwnerSlug:  "hello",
		Name:       "bar",
		Visibility: review.RepoVisibilityPublic,
	}); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	t.Run("resolve-ref resolves slash branch, slash tag, and commit SHA", func(t *testing.T) {
		cases := []struct {
			tail     string
			wantRef  string
			wantPath string
		}{
			{"feat/login/README.md", "feat/login", "README.md"},
			{"release/v2.0.0/docs/guide.md", "release/v2.0.0", "docs/guide.md"},
			{"714c661/README.md", "714c661", "README.md"},
		}
		for _, tc := range cases {
			rec := httptest.NewRecorder()
			env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/hello/bar/resolve-ref?path="+tc.tail, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("resolve-ref(%q) status = %d, body = %s", tc.tail, rec.Code, rec.Body.String())
			}
			var resp review.ResolvedRefPath
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.Ref != tc.wantRef || resp.Path != tc.wantPath {
				t.Fatalf("resolve-ref(%q) = (ref=%q, path=%q), want (ref=%q, path=%q)",
					tc.tail, resp.Ref, resp.Path, tc.wantRef, tc.wantPath)
			}
		}
	})

	t.Run("unencoded slash-branch tree and blob path endpoints resolve longest prefix", func(t *testing.T) {
		blobRec := httptest.NewRecorder()
		env.bff.ServeHTTP(blobRec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/hello/bar/blob/feat/login/README.md", nil))
		if blobRec.Code != http.StatusOK {
			t.Fatalf("blob slash-branch status = %d, body = %s", blobRec.Code, blobRec.Body.String())
		}
		var blobResp review.RepoBlobResponse
		if err := json.Unmarshal(blobRec.Body.Bytes(), &blobResp); err != nil {
			t.Fatalf("unmarshal blob: %v", err)
		}
		if blobResp.Ref != "feat/login" || blobResp.Path != "README.md" {
			t.Fatalf("blobResp = (ref=%q, path=%q), want (feat/login, README.md)", blobResp.Ref, blobResp.Path)
		}

		treeRec := httptest.NewRecorder()
		env.bff.ServeHTTP(treeRec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/hello/bar/tree/release/v2.0.0/docs", nil))
		if treeRec.Code != http.StatusOK {
			t.Fatalf("tree slash-tag status = %d, body = %s", treeRec.Code, treeRec.Body.String())
		}
		var treeResp review.RepoTreeResponse
		if err := json.Unmarshal(treeRec.Body.Bytes(), &treeResp); err != nil {
			t.Fatalf("unmarshal tree: %v", err)
		}
		if treeResp.Ref != "release/v2.0.0" || treeResp.Path != "docs" {
			t.Fatalf("treeResp = (ref=%q, path=%q), want (release/v2.0.0, docs)", treeResp.Ref, treeResp.Path)
		}
	})

	t.Run("legacy percent-encoded refs/heads and refs/tags remain supported", func(t *testing.T) {
		blobRec := httptest.NewRecorder()
		env.bff.ServeHTTP(blobRec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/hello/bar/blob/refs%2Fheads%2Fmain/README.md", nil))
		if blobRec.Code != http.StatusOK {
			t.Fatalf("legacy blob status = %d, body = %s", blobRec.Code, blobRec.Body.String())
		}
		var blobResp review.RepoBlobResponse
		if err := json.Unmarshal(blobRec.Body.Bytes(), &blobResp); err != nil {
			t.Fatalf("unmarshal legacy blob: %v", err)
		}
		if blobResp.Ref != "refs/heads/main" || blobResp.Path != "README.md" {
			t.Fatalf("legacy blobResp = (ref=%q, path=%q), want (refs/heads/main, README.md)", blobResp.Ref, blobResp.Path)
		}

		treeRec := httptest.NewRecorder()
		env.bff.ServeHTTP(treeRec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/hello/bar/tree/refs%2Ftags%2Fv1.0.0/docs", nil))
		if treeRec.Code != http.StatusOK {
			t.Fatalf("legacy tree status = %d, body = %s", treeRec.Code, treeRec.Body.String())
		}
	})

	t.Run("path traversal and leading slashes are rejected with 400", func(t *testing.T) {
		badURLs := []string{
			"/api/v1/repos/hello/bar/resolve-ref?path=../etc/passwd",
			"/api/v1/repos/hello/bar/resolve-ref?path=/main/README.md",
			"/api/v1/repos/hello/bar/resolve-ref?path=main/%00README.md",
			"/api/v1/repos/hello/bar/blob/feat/login/%2e%2e/secret",
			"/api/v1/repos/hello/bar/tree/feat/login/%2e%2e/etc",
		}
		for _, u := range badURLs {
			rec := httptest.NewRecorder()
			env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("GET %s status = %d, want 400 (body=%s)", u, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("SPA returns 200 for short-ref, slash-branch, nested-org, and legacy encoded tree/blob URLs", func(t *testing.T) {
		spaURLs := []string{
			"/hello/bar/blob/main/README.md",
			"/hello/bar/tree/v1.0.0/docs",
			"/hello/bar/blob/714c661/README.md",
			"/hello/bar/blob/feat/login/README.md",
			"/hello/world/bar/-/blob/feat/login/README.md",
			"/hello/bar/blob/refs%2Fheads%2Fmain/README.md",
			"/hello/bar/tree/refs%2Ftags%2Fv1.0.0/docs",
		}
		for _, u := range spaURLs {
			rec := httptest.NewRecorder()
			env.bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
			if rec.Code != http.StatusOK {
				t.Errorf("SPA GET %s status = %d, want 200", u, rec.Code)
			}
		}
	})
}
