package review

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"stravin.dev/platform/pkg/tenant"
)

type stubBrowserGitData struct {
	refsResp      *ListRefsResponse
	commitLogResp *GetCommitLogResponse
	trees         map[string]*ListTreeResponse
	blobs         map[string][]byte
	lastTenantID  string
	lastRepoID    string
}

func (s *stubBrowserGitData) InitRepo(_ context.Context, req *InitRepoRequest) (*InitRepoResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	return &InitRepoResponse{DefaultBranch: req.DefaultBranch, CommitOID: "init1", TreeOID: "tree1"}, nil
}

func (s *stubBrowserGitData) GetDiff(_ context.Context, req *GetDiffRequest) (*GetDiffResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	return &GetDiffResponse{}, nil
}

func (s *stubBrowserGitData) GetBlob(_ context.Context, req *GetBlobRequest) ([]byte, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	data, ok := s.blobs[req.BlobOID]
	if !ok {
		return nil, ErrNotFound
	}
	if req.MaxBytes > 0 && uint64(len(data)) > req.MaxBytes {
		return data[:req.MaxBytes], nil
	}
	return data, nil
}

func (s *stubBrowserGitData) ListTree(_ context.Context, req *ListTreeRequest) (*ListTreeResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	if resp, ok := s.trees[req.Path]; ok {
		return resp, nil
	}
	return &ListTreeResponse{TreeOID: "empty", Entries: []TreeEntry{}}, nil
}

func (s *stubBrowserGitData) ListRefs(_ context.Context, req *ListRefsRequest) (*ListRefsResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	if s.refsResp == nil {
		return &ListRefsResponse{DefaultBranch: "main"}, nil
	}
	return s.refsResp, nil
}

func (s *stubBrowserGitData) GetCommitLog(_ context.Context, req *GetCommitLogRequest) (*GetCommitLogResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	if s.commitLogResp == nil {
		return &GetCommitLogResponse{}, nil
	}
	return s.commitLogResp, nil
}

func (s *stubBrowserGitData) MergeRefs(_ context.Context, req *MergeRefsRequest) (*MergeRefsResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	return &MergeRefsResponse{MergeCommitOID: "merge1", BaseRef: req.BaseRef, Strategy: req.Strategy}, nil
}

func (s *stubBrowserGitData) DeleteRef(_ context.Context, req *DeleteRefRequest) (*DeleteRefResponse, error) {
	s.lastTenantID = req.TenantID
	s.lastRepoID = req.RepoID
	return &DeleteRefResponse{Deleted: true, RefName: req.RefName, PreviousOID: "prev1"}, nil
}

func generateTestSSHSignature(t *testing.T, payload string) (armoredPub string, armoredSig string) {
	t.Helper()
	pubRaw, privRaw, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(privRaw)
	if err != nil {
		t.Fatalf("ssh.NewSignerFromKey: %v", err)
	}
	pub, err := ssh.NewPublicKey(pubRaw)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	armoredPub = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))

	digest := sha256.Sum256([]byte(payload))
	var magic [6]byte
	copy(magic[:], "SSHSIG")
	msg := ssh.Marshal(sshSigMessage{
		Magic:         magic,
		Namespace:     "git",
		Reserved:      "",
		HashAlgorithm: "sha256",
		Hash:          digest[:],
	})
	sig, err := signer.Sign(rand.Reader, msg)
	if err != nil {
		t.Fatalf("signer.Sign: %v", err)
	}
	blob := ssh.Marshal(sshSigBlob{
		Magic:         magic,
		Version:       1,
		PublicKey:     pub.Marshal(),
		Namespace:     "git",
		Reserved:      "",
		HashAlgorithm: "sha256",
		Signature:     ssh.Marshal(sig),
	})
	armoredSig = sshSigBegin + "\n" + base64.StdEncoding.EncodeToString(blob) + "\n" + sshSigEnd
	return armoredPub, armoredSig
}

func TestRepositoryCatalog_CRUDFilterSeedAndTenantIsolation(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)

	ctxAcme := tenant.WithTenant(context.Background(), "acme")
	ctxOther := tenant.WithTenant(context.Background(), "other")

	if err := svc.SeedDevRepositories(ctxAcme); err != nil {
		t.Fatalf("SeedDevRepositories() error: %v", err)
	}
	// Idempotent re-seed
	if err := svc.SeedDevRepositories(ctxAcme); err != nil {
		t.Fatalf("second SeedDevRepositories() error: %v", err)
	}

	seeded, err := svc.ListRepositories(ctxAcme, ListReposFilter{
		OwnerType: RepoOwnerTypeOrg,
		OwnerSlug: "stravin-dev",
		Sort:      "stars",
	})
	if err != nil {
		t.Fatalf("ListRepositories() error: %v", err)
	}
	if len(seeded) != 6 {
		t.Fatalf("expected 6 seeded repos, got %d", len(seeded))
	}
	if seeded[0].Name != "core" {
		t.Fatalf("expected top starred repo to be core, got %q", seeded[0].Name)
	}

	// Add a private repo and verify filtering by query, language, visibility, and sort
	if _, err := svc.UpsertRepository(ctxAcme, UpsertRepositoryInput{
		OwnerType:   RepoOwnerTypeOrg,
		OwnerSlug:   "stravin-dev",
		Name:        "secret-ops",
		Description: "Internal runbooks",
		Visibility:  RepoVisibilityPrivate,
		Languages:   map[string]int64{"Rust": 40000},
		StarCount:   1,
	}); err != nil {
		t.Fatalf("UpsertRepository() error: %v", err)
	}

	rustRepos, err := svc.ListRepositories(ctxAcme, ListReposFilter{
		OwnerSlug: "stravin-dev",
		Language:  "rust",
	})
	if err != nil || len(rustRepos) != 1 || rustRepos[0].Name != "secret-ops" {
		t.Fatalf("expected 1 rust repo secret-ops, got %+v err=%v", rustRepos, err)
	}

	publicOnly, err := svc.ListRepositories(ctxAcme, ListReposFilter{
		OwnerSlug:  "stravin-dev",
		Visibility: RepoVisibilityPublic,
		Query:      "git",
	})
	if err != nil || len(publicOnly) == 0 {
		t.Fatalf("expected public repos matching 'git', got %d err=%v", len(publicOnly), err)
	}
	for _, r := range publicOnly {
		if r.Visibility != RepoVisibilityPublic {
			t.Fatalf("private repo leaked in public filter: %s", r.Name)
		}
	}

	// Tenant isolation: other tenant sees nothing
	otherRepos, err := svc.ListRepositories(ctxOther, ListReposFilter{OwnerSlug: "stravin-dev"})
	if err != nil || len(otherRepos) != 0 {
		t.Fatalf("expected 0 repos in other tenant, got %d err=%v", len(otherRepos), err)
	}
}

func TestRepoOverview_VerifiedCommitTreeAndReadme(t *testing.T) {
	store := NewMemoryStore()
	keys := NewInMemoryPublicKeyProvider()

	signedPayload := "tree abc123\nauthor Alice <alice@stravin.dev> 1700000000 +0000\ncommitter Alice <alice@stravin.dev> 1700000000 +0000\n\nfeat: add gitdata browser\n"
	pubArmored, sigArmored := generateTestSSHSignature(t, signedPayload)
	keys.AddKey(PublicKey{
		KeyID:            "key-1",
		TenantID:         "acme",
		PrincipalID:      "usr_alice",
		KeyType:          KeyTypeSSH,
		PublicKeyArmored: pubArmored,
		VerifiedEmails:   []string{"alice@stravin.dev"},
	})

	gitData := &stubBrowserGitData{
		refsResp: &ListRefsResponse{
			DefaultBranch: "main",
			HeadOID:       "1111111111111111111111111111111111111111",
			BranchCount:   3,
			TagCount:      2,
			Refs: []RefEntry{
				{Name: "refs/heads/main", ShortName: "main", TargetOID: "1111111111111111111111111111111111111111", Kind: "branch", IsDefault: true},
				{Name: "refs/tags/v1.0.0", ShortName: "v1.0.0", TargetOID: "1111111111111111111111111111111111111111", Kind: "tag"},
			},
		},
		commitLogResp: &GetCommitLogResponse{
			TotalCommits: 42,
			Commits: []CommitEntry{{
				OID:            "1111111111111111111111111111111111111111",
				ShortOID:       "1111111",
				TreeOID:        "tree_root",
				AuthorName:     "Alice",
				AuthorEmail:    "alice@stravin.dev",
				CommitterName:  "Alice",
				CommitterEmail: "alice@stravin.dev",
				Subject:        "feat: add gitdata browser",
				RawSignature:   sigArmored,
				SignedPayload:  signedPayload,
			}},
			TreePathCommits: map[string]CommitSummary{
				"cmd":       {OID: "1111111111111111111111111111111111111111", ShortOID: "1111111", Subject: "cmd update"},
				"README.md": {OID: "1111111111111111111111111111111111111111", ShortOID: "1111111", Subject: "docs update"},
			},
		},
		trees: map[string]*ListTreeResponse{
			"": {
				TreeOID: "tree_root",
				Entries: []TreeEntry{
					{Name: "README.md", Path: "README.md", Mode: "100644", Type: "blob", OID: "blob_readme", SizeBytes: 120},
					{Name: "cmd", Path: "cmd", Mode: "040000", Type: "tree", OID: "tree_cmd"},
					{Name: "logo.svg", Path: "logo.svg", Mode: "100644", Type: "blob", OID: "blob_svg", SizeBytes: 64},
				},
			},
		},
		blobs: map[string][]byte{
			"blob_readme": []byte("# Stravin Core\n\n<script>alert('xss')</script>\n<img src=x onerror=alert(1)>\n<a href=\"javascript:alert(1)\">bad</a>\n<svg onload=alert(1)></svg>\n\n[Docs](https://stravin.dev)\n"),
			"blob_svg":    []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><circle r="10"/></svg>`),
		},
	}

	svc := NewService(store, WithGitDataClient(gitData), WithSignatureVerifier(NewSignatureVerifier(keys)))
	ctx := tenant.WithTenant(context.Background(), "acme")

	if _, err := svc.UpsertRepository(ctx, UpsertRepositoryInput{
		OwnerType:     RepoOwnerTypeOrg,
		OwnerSlug:     "stravin-dev",
		Name:          "core",
		Description:   "Core engine",
		Visibility:    RepoVisibilityPublic,
		DefaultBranch: "main",
		Languages:     map[string]int64{"Go": 900, "Shell": 100},
	}); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	overview, err := svc.GetRepoOverview(ctx, "stravin-dev", "core", "")
	if err != nil {
		t.Fatalf("GetRepoOverview: %v", err)
	}
	if gitData.lastTenantID != "stravin-dev" || gitData.lastRepoID != "core" {
		t.Fatalf("expected Core GitData key (stravin-dev, core), got (%q, %q)", gitData.lastTenantID, gitData.lastRepoID)
	}
	if overview.LatestCommit == nil || !overview.LatestCommit.Verified || overview.LatestCommit.VerificationReason != "valid" {
		t.Fatalf("expected verified commit, got %+v", overview.LatestCommit)
	}
	if overview.TotalCommits != 42 || overview.BranchCount != 3 || overview.TagCount != 2 {
		t.Fatalf("unexpected overview counts: commits=%d branches=%d tags=%d", overview.TotalCommits, overview.BranchCount, overview.TagCount)
	}
	if len(overview.Entries) != 3 || overview.Entries[0].Name != "cmd" || overview.Entries[0].Type != "tree" {
		t.Fatalf("expected directories sorted first, got %+v", overview.Entries)
	}
	if overview.Entries[0].LastCommit == nil || overview.Entries[0].LastCommit.Subject != "cmd update" {
		t.Fatalf("expected joined last commit on cmd dir, got %+v", overview.Entries[0])
	}
	if !overview.Readme.Present || overview.Readme.OID != "blob_readme" {
		t.Fatalf("expected readme hint present, got %+v", overview.Readme)
	}
	if len(overview.Languages) != 2 || overview.Languages[0].Name != "Go" || overview.Languages[0].Percentage != 90.0 {
		t.Fatalf("unexpected language breakdown: %+v", overview.Languages)
	}

	// Verify README XSS sanitization via HTTP handler
	h := NewHandler(svc)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/stravin-dev/core/readme?ref=main", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for readme, got %d: %s", rec.Code, rec.Body.String())
	}
	var readmeResp RepoReadmeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &readmeResp); err != nil {
		t.Fatalf("unmarshal readme: %v", err)
	}
	for _, forbidden := range []string{"<script", "onerror", "javascript:", "<svg", "onload"} {
		if strings.Contains(strings.ToLower(readmeResp.SanitizedHTML), forbidden) {
			t.Fatalf("XSS sink %q survived README sanitization: %s", forbidden, readmeResp.SanitizedHTML)
		}
	}
	if !strings.Contains(readmeResp.SanitizedHTML, `<h1>Stravin Core</h1>`) {
		t.Fatalf("expected rendered heading, got %s", readmeResp.SanitizedHTML)
	}
	if !strings.Contains(readmeResp.SanitizedHTML, `href="https://stravin.dev"`) || !strings.Contains(readmeResp.SanitizedHTML, `rel="noopener noreferrer"`) {
		t.Fatalf("expected safe link with rel=noopener noreferrer, got %s", readmeResp.SanitizedHTML)
	}

	// Verify raw SVG blob download forces attachment + sandbox CSP
	svgRec := httptest.NewRecorder()
	svgReq := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/stravin-dev/core/blob?ref=main&path=logo.svg&raw=true", nil)
	svgReq.Header.Set(tenant.HeaderName, "acme")
	h.ServeHTTP(svgRec, svgReq)
	if svgRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for raw svg blob, got %d", svgRec.Code)
	}
	if !strings.HasPrefix(svgRec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected Content-Disposition attachment for SVG, got %q", svgRec.Header().Get("Content-Disposition"))
	}
	if svgRec.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("expected sandbox CSP, got %q", svgRec.Header().Get("Content-Security-Policy"))
	}
}

func TestValidateRepoPath_RejectsTraversalAndLeadingDash(t *testing.T) {
	invalid := []string{
		"..",
		"../etc/passwd",
		"a/../b",
		"a/./b",
		"foo\x00bar",
		"-rf",
		"dir/-flag",
		`a\b`,
	}
	for _, p := range invalid {
		if _, err := ValidateRepoPath(p); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("expected ErrInvalidArgument for path %q, got %v", p, err)
		}
	}
	valid, err := ValidateRepoPath("/internal/review/http.go/")
	if err != nil || valid != "internal/review/http.go" {
		t.Fatalf("expected normalized path internal/review/http.go, got %q err=%v", valid, err)
	}
}

func TestSanitizeHTML_BlocksAllXSSVectors(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		forbidden []string
	}{
		{
			name:      "script tag",
			input:     `<p>Hello</p><script>alert(1)</script>`,
			forbidden: []string{"<script", "alert(1)"},
		},
		{
			name:      "img onerror",
			input:     `<img src="https://example.com/a.png" onerror="alert(1)" alt="ok">`,
			forbidden: []string{"onerror", "alert(1)"},
		},
		{
			name:      "javascript href",
			input:     `<a href="javascript:alert(1)">click</a>`,
			forbidden: []string{"javascript:", "alert(1)"},
		},
		{
			name:      "obfuscated javascript href",
			input:     "<a href=\"\x01java\tscript:alert(1)\">click</a>",
			forbidden: []string{"javascript:", "href="},
		},
		{
			name:      "data uri href and img",
			input:     `<a href="data:text/html,<script>alert(1)</script>">x</a><img src="data:image/svg+xml;base64,PHN2Zz4=">`,
			forbidden: []string{"data:", "href=", "src="},
		},
		{
			name:      "svg onload",
			input:     `<svg onload="alert(1)"><script>alert(2)</script></svg>`,
			forbidden: []string{"<svg", "onload", "alert"},
		},
		{
			name:      "iframe and inline style",
			input:     `<iframe src="https://evil.com"></iframe><p style="background:url(javascript:alert(1))">safe</p>`,
			forbidden: []string{"<iframe", "evil.com", "style="},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := SanitizeHTML(tc.input)
			lower := strings.ToLower(out)
			for _, bad := range tc.forbidden {
				if strings.Contains(lower, strings.ToLower(bad)) {
					t.Fatalf("case %s: forbidden %q found in sanitized output: %s", tc.name, bad, out)
				}
			}
		})
	}
}

func TestGetRepoCommits_VerifiesSignaturesAndValidatesInputs(t *testing.T) {
	store := NewMemoryStore()
	keys := NewInMemoryPublicKeyProvider()

	signedPayload := "tree abc123\nauthor Alice <alice@stravin.dev> 1700000000 +0000\ncommitter Alice <alice@stravin.dev> 1700000000 +0000\n\nfeat: verified commit\n"
	pubArmored, sigArmored := generateTestSSHSignature(t, signedPayload)
	keys.AddKey(PublicKey{
		KeyID:            "key-1",
		TenantID:         "acme",
		PrincipalID:      "usr_alice",
		KeyType:          KeyTypeSSH,
		PublicKeyArmored: pubArmored,
		VerifiedEmails:   []string{"alice@stravin.dev"},
	})

	gitData := &stubBrowserGitData{
		commitLogResp: &GetCommitLogResponse{
			TotalCommits: 5,
			Commits: []CommitEntry{
				{
					OID:            "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					ShortOID:       "aaaaaaa",
					TreeOID:        "tree1",
					AuthorName:     "Alice",
					AuthorEmail:    "alice@stravin.dev",
					AuthorTime:     "2026-11-27T10:00:00Z",
					CommitterName:  "Alice",
					CommitterEmail: "alice@stravin.dev",
					CommitterTime:  "2026-11-27T10:00:00Z",
					Subject:        "feat: verified commit",
					RawSignature:   sigArmored,
					SignedPayload:  signedPayload,
				},
				{
					OID:            "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
					ShortOID:       "bbbbbbb",
					TreeOID:        "tree0",
					AuthorName:     "Bob",
					AuthorEmail:    "bob@stravin.dev",
					AuthorTime:     "2026-11-26T10:00:00Z",
					CommitterName:  "Bob",
					CommitterEmail: "bob@stravin.dev",
					CommitterTime:  "2026-11-26T10:00:00Z",
					Subject:        "chore: unsigned commit",
				},
			},
		},
	}

	svc := NewService(store, WithGitDataClient(gitData), WithSignatureVerifier(NewSignatureVerifier(keys)))
	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := svc.UpsertRepository(ctx, UpsertRepositoryInput{
		OwnerType:     RepoOwnerTypeOrg,
		OwnerSlug:     "stravin-dev",
		Name:          "core",
		Visibility:    RepoVisibilityPublic,
		DefaultBranch: "main",
	}); err != nil {
		t.Fatalf("UpsertRepository: %v", err)
	}

	h := NewHandler(svc)

	// 1. Valid commits request verifies signatures and sets has_more
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/stravin-dev/core/commits?ref=main&path=cmd/main.go&limit=2", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for commits, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp RepoCommitsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal commits: %v", err)
	}
	if resp.Ref != "main" || resp.Path != "cmd/main.go" || resp.TotalCommits != 5 || !resp.HasMore {
		t.Fatalf("unexpected commits metadata: %+v", resp)
	}
	if len(resp.Commits) != 2 {
		t.Fatalf("expected 2 commits, got %d", len(resp.Commits))
	}
	if !resp.Commits[0].Verified || resp.Commits[0].VerificationStatus != SignatureStatusVerified {
		t.Fatalf("expected first commit VERIFIED, got %+v", resp.Commits[0])
	}
	if resp.Commits[1].Verified || resp.Commits[1].VerificationStatus != SignatureStatusUnverified {
		t.Fatalf("expected second commit UNVERIFIED, got %+v", resp.Commits[1])
	}

	// 2. Rejects path traversal and invalid limit with 400
	badPathRec := httptest.NewRecorder()
	badPathReq := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/stravin-dev/core/commits?path=../etc/passwd", nil)
	badPathReq.Header.Set(tenant.HeaderName, "acme")
	h.ServeHTTP(badPathRec, badPathReq)
	if badPathRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal, got %d", badPathRec.Code)
	}

	badLimitRec := httptest.NewRecorder()
	badLimitReq := httptest.NewRequest(http.MethodGet, "/v1/catalog/repos/stravin-dev/core/commits?limit=0", nil)
	badLimitReq.Header.Set(tenant.HeaderName, "acme")
	h.ServeHTTP(badLimitRec, badLimitReq)
	if badLimitRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for limit=0, got %d", badLimitRec.Code)
	}
}
