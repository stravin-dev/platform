package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

type stubBlameGitData struct {
	stubBrowserGitData
	diffs map[string]*GetDiffResponse // key: baseOID + ".." + headOID
}

func (s *stubBlameGitData) GetDiff(_ context.Context, req *GetDiffRequest) (*GetDiffResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	if s.diffs != nil {
		if resp, ok := s.diffs[req.BaseOID+".."+req.HeadOID]; ok {
			return resp, nil
		}
	}
	return &GetDiffResponse{BaseOID: req.BaseOID, HeadOID: req.HeadOID}, nil
}

type staticRBACChecker struct {
	allowed bool
}

func (c staticRBACChecker) CheckPermission(_ context.Context, _, _, _, _ string) (bool, error) {
	return c.allowed, nil
}

func TestGetRepoBlameMultiCommitHunksAndPRLookup(t *testing.T) {
	store := NewMemoryStore()
	c1 := "1111111111111111111111111111111111111111"
	c2 := "2222222222222222222222222222222222222222"
	c3 := "3333333333333333333333333333333333333333"

	// Final file has 5 lines:
	// 1: package main           (c1 - root)
	// 2: // added in c2         (c2 - matched via PR #6 merge_commit_oid)
	// 3: // added in c3         (c3 - matched via (#9) in subject)
	// 4: func main() {}         (c1 - root)
	// 5: // footer in c2        (c2)
	content := "package main\n// added in c2\n// added in c3\nfunc main() {}\n// footer in c2\n"

	gd := &stubBlameGitData{
		stubBrowserGitData: stubBrowserGitData{
			commitLogResp: &GetCommitLogResponse{
				TotalCommits: 3,
				Commits: []CommitEntry{
					{
						OID:           c3,
						ShortOID:      "3333333",
						ParentOIDs:    []string{c2},
						AuthorName:    "alice",
						AuthorEmail:   "alice@users.noreply.stravin.local",
						CommitterTime: "2026-11-30T12:00:00Z",
						Subject:       "feat: add line 3 (#9)",
						Body:          "Detailed explanation of line 3.",
					},
					{
						OID:           c2,
						ShortOID:      "2222222",
						ParentOIDs:    []string{c1},
						AuthorName:    "bob",
						AuthorEmail:   "bob@stravin.dev",
						CommitterTime: "2026-11-20T09:00:00Z",
						Subject:       "feat: annotate main",
					},
					{
						OID:         c1,
						ShortOID:    "1111111",
						ParentOIDs:  nil,
						AuthorName:  "carol",
						AuthorEmail: "carol@stravin.dev",
						AuthorTime:  "2026-10-01T08:00:00Z",
						Subject:     "chore: initial commit",
					},
				},
			},
			trees: map[string]*ListTreeResponse{
				"": {
					TreeOID: "t_root",
					Entries: []TreeEntry{
						{Name: "main.go", Path: "main.go", Type: "blob", OID: "blob_main", SizeBytes: uint64(len(content))},
					},
				},
			},
			blobs: map[string][]byte{
				"blob_main": []byte(content),
			},
		},
		diffs: map[string]*GetDiffResponse{
			// c2 -> c3 inserted line 3
			c2 + ".." + c3: {
				BaseOID: c2,
				HeadOID: c3,
				Files: []DiffFileEntry{
					{
						Path:      "main.go",
						Additions: 1,
						Deletions: 0,
						Hunks: []DiffHunk{
							{
								OldStart: 2,
								OldLines: 2,
								NewStart: 2,
								NewLines: 3,
								Lines: []DiffLine{
									{Kind: "context", OldLine: 2, NewLine: 2, Content: "// added in c2"},
									{Kind: "add", NewLine: 3, Content: "// added in c3"},
									{Kind: "context", OldLine: 3, NewLine: 4, Content: "func main() {}"},
								},
							},
						},
					},
					{
						Path:      "other.go",
						Additions: 4,
						Deletions: 2,
					},
				},
			},
			// c1 -> c2 inserted line 2 and line 4 (in c2's 4-line file)
			c1 + ".." + c2: {
				BaseOID: c1,
				HeadOID: c2,
				Files: []DiffFileEntry{
					{
						Path:      "main.go",
						Additions: 2,
						Deletions: 0,
						Hunks: []DiffHunk{
							{
								OldStart: 1,
								OldLines: 2,
								NewStart: 1,
								NewLines: 4,
								Lines: []DiffLine{
									{Kind: "context", OldLine: 1, NewLine: 1, Content: "package main"},
									{Kind: "add", NewLine: 2, Content: "// added in c2"},
									{Kind: "context", OldLine: 2, NewLine: 3, Content: "func main() {}"},
									{Kind: "add", NewLine: 4, Content: "// footer in c2"},
								},
							},
						},
					},
				},
			},
		},
	}

	svc := NewService(store, WithGitDataClient(gd))
	ctx := tenant.WithTenant(context.Background(), "stravin-dev")

	// Seed PR #6 matched by merge_commit_oid=c2, and PR #9 matched by (#9) fallback.
	if err := store.CreatePullRequest(ctx, &PullRequest{
		ID:             "pr_6",
		TenantID:       "stravin-dev",
		RepoID:         "core",
		Number:         6,
		Title:          "Annotate main entrypoint",
		State:          PRStateMerged,
		MergeCommitOID: c2,
	}); err != nil {
		t.Fatalf("CreatePullRequest #6: %v", err)
	}
	if err := store.CreatePullRequest(ctx, &PullRequest{
		ID:       "pr_9",
		TenantID: "stravin-dev",
		RepoID:   "core",
		Number:   9,
		Title:    "Add line 3 feature",
		State:    PRStateMerged,
	}); err != nil {
		t.Fatalf("CreatePullRequest #9: %v", err)
	}
	// PR in another repo must not match.
	if err := store.CreatePullRequest(ctx, &PullRequest{
		ID:             "pr_other",
		TenantID:       "stravin-dev",
		RepoID:         "other-repo",
		Number:         1,
		Title:          "Unrelated repo PR",
		State:          PRStateMerged,
		MergeCommitOID: c1,
	}); err != nil {
		t.Fatalf("CreatePullRequest other: %v", err)
	}

	resp, err := svc.GetRepoBlame(ctx, "stravin-dev", "core", "main", "main.go")
	if err != nil {
		t.Fatalf("GetRepoBlame: %v", err)
	}
	if resp.LineCount != 5 {
		t.Fatalf("LineCount = %d, want 5", resp.LineCount)
	}
	if len(resp.Hunks) != 5 {
		t.Fatalf("len(Hunks) = %d, want 5: %+v", len(resp.Hunks), resp.Hunks)
	}

	wantSHAs := []string{c1, c2, c3, c1, c2}
	for i, wantSHA := range wantSHAs {
		h := resp.Hunks[i]
		if h.StartLine != i+1 || h.EndLine != i+1 {
			t.Errorf("hunk[%d] lines = %d..%d, want %d..%d", i, h.StartLine, h.EndLine, i+1, i+1)
		}
		if h.Commit.SHA != wantSHA {
			t.Errorf("hunk[%d] SHA = %s, want %s", i, h.Commit.SHA, wantSHA)
		}
	}

	// Verify c3 metadata: full message, diff stats summed across commit (+5/-2), username from noreply email, PR #9.
	h3 := resp.Hunks[2].Commit
	if h3.Message != "feat: add line 3 (#9)\n\nDetailed explanation of line 3." {
		t.Errorf("c3 message = %q", h3.Message)
	}
	if h3.AuthorUsername != "alice" {
		t.Errorf("c3 author_username = %q, want alice", h3.AuthorUsername)
	}
	if h3.Additions == nil || *h3.Additions != 5 || h3.Deletions == nil || *h3.Deletions != 2 {
		t.Errorf("c3 stats = (%v, %v), want (5, 2)", h3.Additions, h3.Deletions)
	}
	if h3.PR == nil || h3.PR.Number != 9 || h3.PR.Title != "Add line 3 feature" || h3.PR.State != PRStateMerged {
		t.Errorf("c3 PR = %+v, want #9", h3.PR)
	}

	// Verify c2 PR #6 via MergeCommitOID.
	h2 := resp.Hunks[1].Commit
	if h2.PR == nil || h2.PR.Number != 6 || h2.PR.Title != "Annotate main entrypoint" {
		t.Errorf("c2 PR = %+v, want #6", h2.PR)
	}

	// Verify c1 does NOT match PR from other-repo.
	if resp.Hunks[0].Commit.PR != nil {
		t.Errorf("c1 PR = %+v, want nil", resp.Hunks[0].Commit.PR)
	}
}

func TestGetRepoBlameContiguousGroupingAndBinary(t *testing.T) {
	store := NewMemoryStore()
	c1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	gd := &stubBlameGitData{
		stubBrowserGitData: stubBrowserGitData{
			commitLogResp: &GetCommitLogResponse{
				TotalCommits: 1,
				Commits: []CommitEntry{
					{
						OID:           c1,
						ShortOID:      "aaaaaaa",
						AuthorName:    "benwart",
						AuthorEmail:   "ben@stravin.dev",
						CommitterTime: "2026-11-28T10:00:00Z",
						Subject:       "initial docs",
					},
				},
			},
			trees: map[string]*ListTreeResponse{
				"": {
					TreeOID: "t_root",
					Entries: []TreeEntry{
						{Name: "README.md", Path: "README.md", Type: "blob", OID: "b_md"},
						{Name: "img.bin", Path: "img.bin", Type: "blob", OID: "b_bin"},
					},
				},
			},
			blobs: map[string][]byte{
				"b_md":  []byte("# Title\n\nLine 3\n"),
				"b_bin": {0x89, 0x50, 0x4e, 0x47, 0x00, 0x01},
			},
		},
	}

	svc := NewService(store, WithGitDataClient(gd))
	ctx := tenant.WithTenant(context.Background(), "stravin-dev")

	resp, err := svc.GetRepoBlame(ctx, "stravin-dev", "core", "main", "README.md")
	if err != nil {
		t.Fatalf("GetRepoBlame README.md: %v", err)
	}
	if resp.LineCount != 3 || len(resp.Hunks) != 1 {
		t.Fatalf("got LineCount=%d Hunks=%d, want 3 / 1", resp.LineCount, len(resp.Hunks))
	}
	if resp.Hunks[0].StartLine != 1 || resp.Hunks[0].EndLine != 3 {
		t.Errorf("hunk range = %d..%d, want 1..3", resp.Hunks[0].StartLine, resp.Hunks[0].EndLine)
	}

	binResp, err := svc.GetRepoBlame(ctx, "stravin-dev", "core", "main", "img.bin")
	if err != nil {
		t.Fatalf("GetRepoBlame img.bin: %v", err)
	}
	if !binResp.IsBinary || len(binResp.Hunks) != 0 {
		t.Fatalf("binary resp = %+v, want IsBinary=true and empty Hunks", binResp)
	}
}

func TestHandleGetRepoBlameHTTPValidationAndRBAC(t *testing.T) {
	store := NewMemoryStore()
	gd := &stubBlameGitData{
		stubBrowserGitData: stubBrowserGitData{
			commitLogResp: &GetCommitLogResponse{
				TotalCommits: 1,
				Commits: []CommitEntry{
					{
						OID:           "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
						ShortOID:      "bbbbbbb",
						AuthorName:    "benwart",
						AuthorEmail:   "ben@stravin.dev",
						CommitterTime: "2026-11-29T10:00:00Z",
						Subject:       "init nested org",
					},
				},
			},
			trees: map[string]*ListTreeResponse{
				"": {
					TreeOID: "t_root",
					Entries: []TreeEntry{
						{Name: "README.md", Path: "README.md", Type: "blob", OID: "b_md"},
					},
				},
			},
			blobs: map[string][]byte{
				"b_md": []byte("# Nested\n"),
			},
		},
	}

	svc := NewService(store, WithGitDataClient(gd))

	t.Run("denies when RBAC rejects read", func(t *testing.T) {
		h := NewHandler(svc, WithRBACChecker(staticRBACChecker{allowed: false}))
		req := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/acme/core/blame?ref=main&path=README.md", nil)
		req.Header.Set("X-Stravin-Tenant-ID", "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_123")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("validates path traversal and missing path", func(t *testing.T) {
		h := NewHandler(svc, WithRBACChecker(staticRBACChecker{allowed: true}))
		for _, target := range []string{
			"/v1/catalog/repos/acme/core/blame?ref=main&path=../secret",
			"/v1/catalog/repos/acme/core/blame?ref=main",
			"/v1/catalog/repos/acme/core/blame?ref=-bad&path=README.md",
		} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("X-Stravin-Tenant-ID", "acme")
			req.Header.Set("X-Stravin-Actor-ID", "usr_123")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s: status = %d, want 400 (body=%s)", target, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("supports nested org path", func(t *testing.T) {
		h := NewHandler(svc, WithRBACChecker(staticRBACChecker{allowed: true}))
		req := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/acme%2Fplatform/core/blame?ref=main&path=README.md", nil)
		req.Header.Set("X-Stravin-Tenant-ID", "acme")
		req.Header.Set("X-Stravin-Actor-ID", "usr_123")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		var out RepoBlameResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Hunks) != 1 || out.Hunks[0].Commit.ShortSHA != "bbbbbbb" {
			t.Fatalf("unexpected blame response: %+v", out)
		}
	})
}
