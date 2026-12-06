package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

func TestParseCodeowners_ValidAndErrors(t *testing.T) {
	t.Run("valid syntax with comments, escaped spaces, teams, users, emails, unowning", func(t *testing.T) {
		raw := "\uFEFF# Global owners\r\n" +
			"* @acme/eng-default\r\n" +
			"/docs/my\\ guide.md @Alice alice@example.com # inline comment\r\n" +
			"/services/payments/ @acme/payments @acme/security @acme/payments\r\n" +
			"/generated/\r\n"

		cf, err := ParseCodeowners(".stravin/CODEOWNERS", []byte(raw))
		if err != nil {
			t.Fatalf("ParseCodeowners unexpected error: %v", err)
		}
		if len(cf.Rules) != 4 {
			t.Fatalf("len(Rules) = %d, want 4", len(cf.Rules))
		}

		// Escaped space path
		owners, ok := cf.Match("docs/my guide.md")
		if !ok || len(owners) != 2 || owners[0] != "@alice" || owners[1] != "alice@example.com" {
			t.Fatalf("escaped space match = (%v, %v), want ([@alice alice@example.com], true)", owners, ok)
		}

		// Deduplicated team owners
		owners, ok = cf.Match("services/payments/ledger.go")
		if !ok || len(owners) != 2 || owners[0] != "@acme/payments" || owners[1] != "@acme/security" {
			t.Fatalf("payments match = (%v, %v), want ([@acme/payments @acme/security], true)", owners, ok)
		}

		// Zero-owner rule clears ownership from catch-all '*'
		owners, ok = cf.Match("generated/schema.pb.go")
		if !ok || len(owners) != 0 {
			t.Fatalf("generated unowning match = (%v, %v), want ([], true)", owners, ok)
		}
	})

	errCases := []struct {
		name string
		raw  string
	}{
		{name: "bare username without @", raw: "*.go alice\n"},
		{name: "bare @", raw: "*.go @\n"},
		{name: "trailing slash in team", raw: "*.go @acme/\n"},
		{name: "leading slash in team", raw: "*.go @/team\n"},
		{name: "invalid email", raw: "*.go user@localhost\n"},
		{name: "negation pattern", raw: "!docs/public.md @acme/docs\n"},
		{name: "unclosed char class", raw: "src/[a-z.go @acme/core\n"},
		{name: "trailing backslash", raw: "src/foo\\\n"},
		{name: "binary nul byte", raw: "*.go @acme/core\x00\n"},
		{name: "slashes only pattern", raw: "/// @acme/core\n"},
	}
	for _, tc := range errCases {
		t.Run("parse_error_"+tc.name, func(t *testing.T) {
			_, err := ParseCodeowners(".stravin/CODEOWNERS", []byte(tc.raw))
			if !errors.Is(err, ErrCodeownersParseError) {
				t.Fatalf("expected ErrCodeownersParseError for %q, got %v", tc.name, err)
			}
			var pe *CodeownersParseError
			if !errors.As(err, &pe) || pe.Line <= 0 {
				t.Fatalf("expected *CodeownersParseError with line > 0, got %T %v", err, err)
			}
		})
	}
}

func TestCodeownersMatcher_GitignoreSemanticsAndLinearTime(t *testing.T) {
	raw := `
* @acme/default
*.go @acme/go
*.pb.go @acme/proto
/docs/* @acme/docs-direct
/docs/sub/ @acme/docs-sub
apps/ @acme/apps
/rootonly @acme/rootonly
a/**/b @acme/ab
src/[a-c]?.ts @acme/ts-class
`
	cf, err := ParseCodeowners("CODEOWNERS", []byte(raw))
	if err != nil {
		t.Fatalf("ParseCodeowners: %v", err)
	}

	cases := []struct {
		path string
		want string
	}{
		{"README.md", "@acme/default"},
		{"cmd/server/main.go", "@acme/go"},
		{"api/v1/types.pb.go", "@acme/proto"},
		{"docs/intro.md", "@acme/docs-direct"},
		{"docs/other/deep.md", "@acme/default"}, // /docs/* matches direct children only
		{"docs/sub/page.md", "@acme/docs-sub"},
		{"apps/web/index.ts", "@acme/apps"},
		{"nested/apps/api/handler.rs", "@acme/apps"}, // unanchored apps/
		{"myapps/file.txt", "@acme/default"},
		{"rootonly", "@acme/rootonly"},
		{"rootonly/child.txt", "@acme/rootonly"},
		{"sub/rootonly", "@acme/default"},
		{"a/b", "@acme/ab"},
		{"a/x/b", "@acme/ab"},
		{"a/x/y/b", "@acme/ab"},
		{"a/x/y/b/child.txt", "@acme/ab"},
		{"ax/b", "@acme/default"},
		{"src/a1.ts", "@acme/ts-class"},
		{"src/d1.ts", "@acme/default"},
	}
	for _, tc := range cases {
		got, ok := cf.Match(tc.path)
		if !ok || len(got) != 1 || got[0] != tc.want {
			t.Errorf("Match(%q) = (%v, %v), want ([%s], true)", tc.path, got, ok, tc.want)
		}
	}

	// ReDoS / catastrophic backtracking regression test:
	// Pattern with 15 wildcards against a non-matching input must finish in well under 5ms.
	evilPattern := "*a*a*a*a*a*a*a*a*a*a*a*a*a*a*a*b @acme/sec\n"
	evilCF, err := ParseCodeowners("CODEOWNERS", []byte(evilPattern))
	if err != nil {
		t.Fatalf("ParseCodeowners evil pattern: %v", err)
	}
	evilPath := strings.Repeat("a", 80) + "c"
	maxEvilDur := 5 * time.Millisecond
	if codeownersRaceBuild {
		maxEvilDur = 100 * time.Millisecond
	}
	start := time.Now()
	if owners, ok := evilCF.Match(evilPath); ok || len(owners) != 0 {
		t.Fatalf("evil pattern unexpectedly matched: %v", owners)
	}
	if elapsed := time.Since(start); elapsed > maxEvilDur {
		t.Fatalf("linear-time matcher took %v on adversarial ReDoS input (want < %v)", elapsed, maxEvilDur)
	}
}

func TestCodeownersMatcher_RenameAndDeleteDualPathAcross1200Files(t *testing.T) {
	raw := `
/legacy-payments/ @acme/payments
/v2-billing/ @acme/billing
/security/ @acme/security
/services/ @acme/services
`
	cf, err := ParseCodeowners(".stravin/CODEOWNERS", []byte(raw))
	if err != nil {
		t.Fatalf("ParseCodeowners: %v", err)
	}

	changed := make([]ChangedPath, 0, 1200)
	// 1,197 normal service modifications
	for i := 0; i < 1197; i++ {
		p := fmt.Sprintf("services/svc-%04d/handler.go", i)
		changed = append(changed, ChangedPath{OldPath: p, NewPath: p, ChangeKind: "modify"})
	}
	// 1 rename moving a file OUT of /legacy-payments/ INTO /v2-billing/
	changed = append(changed, ChangedPath{
		OldPath:    "legacy-payments/charge.go",
		NewPath:    "v2-billing/charge.go",
		ChangeKind: "rename",
	})
	// 1 delete inside /security/ (only old_path populated)
	changed = append(changed, ChangedPath{
		OldPath:    "security/policy.yaml",
		NewPath:    "",
		ChangeKind: "delete",
	})
	// 1 unowned add
	changed = append(changed, ChangedPath{
		OldPath:    "",
		NewPath:    "scratch/notes.txt",
		ChangeKind: "add",
	})

	res, err := cf.MatchChangedPaths(changed, true)
	if err != nil {
		t.Fatalf("MatchChangedPaths: %v", err)
	}

	// 1197 modifies + 2 rename endpoints + 1 delete + 1 add = 1201 inspected paths
	if res.MatchedPathCount != 1201 {
		t.Fatalf("MatchedPathCount = %d, want 1201", res.MatchedPathCount)
	}
	if res.UnownedPathCount != 1 {
		t.Fatalf("UnownedPathCount = %d, want 1", res.UnownedPathCount)
	}

	byGroup := make(map[string]MatchedOwnerGroup, len(res.MatchedOwnerGroups))
	for _, g := range res.MatchedOwnerGroups {
		byGroup[g.GroupKey] = g
	}
	for _, want := range []string{"@acme/payments", "@acme/billing", "@acme/security", "@acme/services"} {
		if _, ok := byGroup[want]; !ok {
			t.Errorf("expected matched group %s to be present (got %v)", want, res.MatchedOwnerGroups)
		}
	}
	if byGroup["@acme/services"].MatchedPathCount != 1197 {
		t.Errorf("@acme/services count = %d, want 1197", byGroup["@acme/services"].MatchedPathCount)
	}
	if len(byGroup["@acme/services"].SamplePaths) > DefaultCodeownersSampleLimit {
		t.Errorf("sample paths exceeded bound: got %d, max %d", len(byGroup["@acme/services"].SamplePaths), DefaultCodeownersSampleLimit)
	}
}

func TestCodeownersMatcher_FailClosedAbove100kPaths(t *testing.T) {
	cf, err := ParseCodeowners("CODEOWNERS", []byte("* @acme/all\n"))
	if err != nil {
		t.Fatalf("ParseCodeowners: %v", err)
	}
	tooMany := make([]ChangedPath, DefaultMaxChangedPaths+1)
	for i := range tooMany {
		tooMany[i] = ChangedPath{NewPath: fmt.Sprintf("f/%d.go", i), ChangeKind: "add"}
	}
	if _, err := cf.MatchChangedPaths(tooMany, true); !errors.Is(err, ErrCodeownersDiffTooLarge) {
		t.Fatalf("expected ErrCodeownersDiffTooLarge for %d paths, got %v", len(tooMany), err)
	}
}

func TestCodeownersMatchCache_TenantIsolationTTLLFUAndSizeBound(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cache := NewCodeownersMatchCache(
		WithCodeownersCacheTTL(24*time.Hour),
		WithCodeownersCacheMaxEntries(2),
		WithCodeownersCacheClock(func() time.Time { return now }),
	)

	keyA := CodeownersMatchCacheKey{
		TenantID:          "tenant-a",
		RepoID:            "repo-1",
		CodeownersBlobOID: "blob-1",
		BaseOID:           "base-1",
		HeadOID:           "head-1",
	}
	keyB := keyA
	keyB.TenantID = "tenant-b"

	resA := &CodeownersMatchResult{
		CodeownersPath: ".stravin/CODEOWNERS",
		MatchedOwnerGroups: []MatchedOwnerGroup{{
			GroupKey:         "@tenant-a/core",
			Owners:           []string{"@tenant-a/core"},
			MatchedPathCount: 1,
			SamplePaths:      []string{"a.go"},
		}},
		MatchedPathCount: 1,
	}
	if size, ok := cache.Set(keyA, resA); !ok || size <= 0 || size >= MaxCodeownersCacheEntryBytes {
		t.Fatalf("cache.Set(keyA) = (%d, %v), want (0 < size < 10KB, true)", size, ok)
	}

	// Cross-tenant isolation: tenant-b MUST NOT see tenant-a's cached entry.
	if got, ok := cache.Get(keyB); ok || got != nil {
		t.Fatalf("cross-tenant cache leak: tenant-b got %+v", got)
	}

	// Immutability: mutating caller's returned copy must not alter cached state.
	gotA, ok := cache.Get(keyA)
	if !ok {
		t.Fatalf("expected cache hit for keyA")
	}
	gotA.MatchedOwnerGroups[0].SamplePaths[0] = "MUTATED"
	gotA2, ok := cache.Get(keyA)
	if !ok || gotA2.MatchedOwnerGroups[0].SamplePaths[0] != "a.go" {
		t.Fatalf("cache entry was mutated via returned slice: %+v", gotA2)
	}

	// LFU eviction: keyA now has 3 hits (1 set + 2 gets); insert keyB (1 hit), then keyC evicts keyB.
	cache.Set(keyB, &CodeownersMatchResult{MatchedPathCount: 2})
	keyC := keyA
	keyC.HeadOID = "head-2"
	cache.Set(keyC, &CodeownersMatchResult{MatchedPathCount: 3})

	if _, ok := cache.Get(keyA); !ok {
		t.Fatalf("LFU evicted hot keyA instead of cold keyB")
	}
	if _, ok := cache.Get(keyB); ok {
		t.Fatalf("expected cold keyB to be evicted by LFU")
	}

	// Finite 24h TTL expiration.
	now = now.Add(24*time.Hour + time.Second)
	if _, ok := cache.Get(keyA); ok {
		t.Fatalf("expected keyA to expire after 24h TTL")
	}
}

// --- Test doubles for target-branch loading and live auth resolution ---

type codeownersTestGitData struct {
	*InMemoryGitDataClient
	mu           sync.Mutex
	refs         map[string][]RefEntry
	treesByKey   map[string][]TreeEntry // key: tenant|repo|commitOID|dirPath
	blobsByKey   map[string][]byte      // key: tenant|repo|blobOID
	changedByKey map[string][]ChangedPath
	listCalls    atomic.Int64
	failTooLarge bool
}

func newCodeownersTestGitData() *codeownersTestGitData {
	return &codeownersTestGitData{
		InMemoryGitDataClient: NewInMemoryGitDataClient(),
		refs:                  make(map[string][]RefEntry),
		treesByKey:            make(map[string][]TreeEntry),
		blobsByKey:            make(map[string][]byte),
		changedByKey:          make(map[string][]ChangedPath),
	}
}

func (g *codeownersTestGitData) ListRefs(_ context.Context, req *ListRefsRequest) (*ListRefsResponse, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	refs := append([]RefEntry(nil), g.refs[req.TenantID+"|"+req.RepoID]...)
	return &ListRefsResponse{DefaultBranch: "main", Refs: refs, BranchCount: uint32(len(refs))}, nil
}

func (g *codeownersTestGitData) ListTree(_ context.Context, req *ListTreeRequest) (*ListTreeResponse, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := req.TenantID + "|" + req.RepoID + "|" + req.CommitOID + "|" + req.Path
	entries, ok := g.treesByKey[key]
	if !ok {
		return nil, ErrNotFound
	}
	return &ListTreeResponse{Entries: append([]TreeEntry(nil), entries...)}, nil
}

func (g *codeownersTestGitData) GetBlob(_ context.Context, req *GetBlobRequest) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	raw, ok := g.blobsByKey[req.TenantID+"|"+req.RepoID+"|"+req.BlobOID]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), raw...), nil
}

func (g *codeownersTestGitData) ListChangedPaths(_ context.Context, req *ListChangedPathsRequest) ([]ChangedPath, error) {
	g.listCalls.Add(1)
	if g.failTooLarge {
		return nil, fmt.Errorf("%w: core returned PATH_LIMIT_EXCEEDED", ErrCodeownersDiffTooLarge)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	paths := g.changedByKey[req.TenantID+"|"+req.RepoID+"|"+req.BaseOID+".."+req.HeadOID]
	maxPaths := int(req.MaxPaths)
	if maxPaths <= 0 {
		maxPaths = DefaultMaxChangedPaths
	}
	if len(paths) > maxPaths {
		return nil, fmt.Errorf("%w: %d > %d", ErrCodeownersDiffTooLarge, len(paths), maxPaths)
	}
	out := make([]ChangedPath, len(paths))
	copy(out, paths)
	return out, nil
}

type stubCodeownersAuth struct {
	mu           sync.Mutex
	teams        map[string][]ExpandedCodeownersTeam // keyed by tenantID
	roles        map[string]CodeownersPrincipalRole  // keyed by tenantID|repoID|principalID
	users        map[string]string                   // keyed by tenantID|ownerToken -> principalID
	repoAdmins   map[string][]string                 // keyed by tenantID|repoID
	expandCalls  atomic.Int64
	resolveCalls atomic.Int64
}

func (a *stubCodeownersAuth) ExpandTeamMembers(_ context.Context, tenantID string, teamRefs []string) ([]ExpandedCodeownersTeam, error) {
	a.expandCalls.Add(1)
	a.mu.Lock()
	defer a.mu.Unlock()
	want := make(map[string]struct{}, len(teamRefs))
	for _, r := range teamRefs {
		want[strings.ToLower(r)] = struct{}{}
	}
	var out []ExpandedCodeownersTeam
	for _, t := range a.teams[tenantID] {
		ref := "@" + strings.ToLower(t.OrgID) + "/" + strings.ToLower(t.Slug)
		if _, ok := want[ref]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

func (a *stubCodeownersAuth) ResolvePrincipalsForRepo(_ context.Context, tenantID, repoID string, principalIDs []string) ([]CodeownersPrincipalRole, error) {
	a.resolveCalls.Add(1)
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]CodeownersPrincipalRole, 0, len(principalIDs))
	for _, pid := range principalIDs {
		if r, ok := a.roles[tenantID+"|"+repoID+"|"+pid]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (a *stubCodeownersAuth) ResolveCodeownersUser(_ context.Context, tenantID, _, ownerToken string) (string, ActorKind, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	pid, ok := a.users[tenantID+"|"+strings.ToLower(ownerToken)]
	return pid, ActorKindHuman, ok, nil
}

func (a *stubCodeownersAuth) ListRepoAdminPrincipalIDs(_ context.Context, tenantID, repoID string) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.repoAdmins[tenantID+"|"+repoID]...), nil
}

func TestLoadTargetBranchCodeowners_PrecedenceAndNeverPRHead(t *testing.T) {
	gd := newCodeownersTestGitData()
	gd.refs["acme|mono"] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: "commit-main", Kind: "branch", IsDefault: true},
		{Name: "refs/heads/feat/evil", ShortName: "feat/evil", TargetOID: "commit-pr-head", Kind: "branch"},
	}

	// PR head has a tampered .stravin/CODEOWNERS; main only has docs/CODEOWNERS.
	gd.treesByKey["acme|mono|commit-pr-head|.stravin"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: ".stravin/CODEOWNERS", Type: "blob", OID: "blob-evil"},
	}
	gd.blobsByKey["acme|mono|blob-evil"] = []byte("* @attacker\n")

	gd.treesByKey["acme|mono|commit-main|docs"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: "docs/CODEOWNERS", Type: "blob", OID: "blob-docs"},
	}
	gd.blobsByKey["acme|mono|blob-docs"] = []byte("* @acme/docs-owners\n")

	ctx := tenant.WithTenant(context.Background(), "acme")
	loaded, err := LoadTargetBranchCodeowners(ctx, gd, "acme", "mono", "main")
	if err != nil {
		t.Fatalf("LoadTargetBranchCodeowners: %v", err)
	}
	if !loaded.Found || loaded.Path != "docs/CODEOWNERS" || loaded.BlobOID != "blob-docs" {
		t.Fatalf("got %+v, want docs/CODEOWNERS (blob-docs)", loaded)
	}

	// Add root CODEOWNERS -> takes precedence over docs/CODEOWNERS.
	gd.treesByKey["acme|mono|commit-main|"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: "CODEOWNERS", Type: "blob", OID: "blob-root"},
	}
	gd.blobsByKey["acme|mono|blob-root"] = []byte("* @acme/root-owners\n")
	loaded, err = LoadTargetBranchCodeowners(ctx, gd, "acme", "mono", "main")
	if err != nil || loaded.Path != "CODEOWNERS" || loaded.BlobOID != "blob-root" {
		t.Fatalf("root precedence: got %+v err=%v", loaded, err)
	}

	// Add .github/CODEOWNERS -> takes precedence over CODEOWNERS.
	gd.treesByKey["acme|mono|commit-main|.github"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: ".github/CODEOWNERS", Type: "blob", OID: "blob-gh"},
	}
	gd.blobsByKey["acme|mono|blob-gh"] = []byte("* @acme/gh-owners\n")
	loaded, err = LoadTargetBranchCodeowners(ctx, gd, "acme", "mono", "main")
	if err != nil || loaded.Path != ".github/CODEOWNERS" || loaded.BlobOID != "blob-gh" {
		t.Fatalf(".github precedence: got %+v err=%v", loaded, err)
	}

	// Add .stravin/CODEOWNERS -> highest precedence.
	gd.treesByKey["acme|mono|commit-main|.stravin"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: ".stravin/CODEOWNERS", Type: "blob", OID: "blob-stravin"},
	}
	gd.blobsByKey["acme|mono|blob-stravin"] = []byte("* @acme/stravin-owners\n")
	loaded, err = LoadTargetBranchCodeowners(ctx, gd, "acme", "mono", "main")
	if err != nil || loaded.Path != ".stravin/CODEOWNERS" || loaded.BlobOID != "blob-stravin" {
		t.Fatalf(".stravin precedence: got %+v err=%v", loaded, err)
	}
}

func TestServiceEvaluateCodeowners_LiveEligibilityImplicitProtectionAndUnsatisfiable(t *testing.T) {
	gd := newCodeownersTestGitData()
	gd.refs["acme|repo1"] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: "main-tip", Kind: "branch", IsDefault: true},
	}
	gd.treesByKey["acme|repo1|main-tip|.stravin"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: ".stravin/CODEOWNERS", Type: "blob", OID: "blob-co-1"},
	}
	gd.blobsByKey["acme|repo1|blob-co-1"] = []byte(strings.Join([]string{
		"/payments/ @acme/payments",
		"/empty/ @acme/ghost-team",
		"/bots/ @acme/bot-only",
		"/missing-user/ @nobody",
	}, "\n"))

	gd.changedByKey["acme|repo1|base1..head1"] = []ChangedPath{
		{OldPath: "payments/pay.go", NewPath: "payments/pay.go", ChangeKind: "modify"},
		{OldPath: "empty/a.go", NewPath: "empty/a.go", ChangeKind: "modify"},
		{OldPath: "bots/b.go", NewPath: "bots/b.go", ChangeKind: "modify"},
		{OldPath: "missing-user/c.go", NewPath: "missing-user/c.go", ChangeKind: "modify"},
		{OldPath: ".stravin/CODEOWNERS", NewPath: ".stravin/CODEOWNERS", ChangeKind: "modify"},
	}

	authStub := &stubCodeownersAuth{
		teams: map[string][]ExpandedCodeownersTeam{
			"acme": {
				{
					TeamID: "team_pay",
					OrgID:  "acme",
					Slug:   "payments",
					Members: []ExpandedCodeownersTeamMember{
						{PrincipalID: "usr_alice", Username: "alice", ActorKind: ActorKindHuman},
					},
				},
				{
					TeamID: "team_bots",
					OrgID:  "acme",
					Slug:   "bot-only",
					Members: []ExpandedCodeownersTeamMember{
						{PrincipalID: "usr_agent", Username: "agent", ActorKind: ActorKindAgent},
					},
				},
			},
		},
		roles: map[string]CodeownersPrincipalRole{
			"acme|repo1|usr_alice": {PrincipalID: "usr_alice", ActorKind: ActorKindHuman, RepoRole: rbac.RoleWrite},
			"acme|repo1|usr_agent": {PrincipalID: "usr_agent", ActorKind: ActorKindAgent, RepoRole: rbac.RoleWrite},
			"acme|repo1|usr_admin": {PrincipalID: "usr_admin", ActorKind: ActorKindHuman, RepoRole: rbac.RoleAdmin},
		},
		users:      map[string]string{},
		repoAdmins: map[string][]string{"acme|repo1": {"usr_admin"}},
	}

	svc := NewService(
		NewMemoryStore(),
		WithGitDataClient(gd),
		WithCodeownersTeamExpander(authStub),
		WithCodeownersPrincipalEligibilityResolver(authStub),
		WithCodeownersUserLookup(authStub),
		WithCodeownersRepoAdminResolver(authStub),
	)

	ctx := tenant.WithTenant(context.Background(), "acme")
	eval1, err := svc.EvaluateCodeowners(ctx, EvaluateCodeownersInput{
		RepoID:       "repo1",
		TargetBranch: "main",
		BaseOID:      "base1",
		HeadOID:      "head1",
	})
	if err != nil {
		t.Fatalf("EvaluateCodeowners #1: %v", err)
	}
	if eval1.CacheHit {
		t.Fatalf("expected cold cache miss on first evaluation")
	}
	if !eval1.CodeownersFileChanged {
		t.Fatalf("expected CodeownersFileChanged = true")
	}
	if gd.listCalls.Load() != 1 {
		t.Fatalf("ListChangedPaths calls = %d, want 1", gd.listCalls.Load())
	}

	groupByKey := make(map[string]EvaluatedOwnerGroup, len(eval1.Groups))
	for _, g := range eval1.Groups {
		groupByKey[g.GroupKey] = g
	}

	// @acme/payments is satisfiable by usr_alice (human + write)
	if !groupByKey["@acme/payments"].Satisfiable || len(groupByKey["@acme/payments"].EligiblePrincipalIDs) != 1 {
		t.Fatalf("@acme/payments should be satisfiable: %+v", groupByKey["@acme/payments"])
	}
	// Implicit @repo-admins covers .stravin/CODEOWNERS and is satisfiable by usr_admin (human + admin)
	if !groupByKey[ImplicitRepoAdminsOwner].ImplicitCodeownersProtection || !groupByKey[ImplicitRepoAdminsOwner].Satisfiable {
		t.Fatalf("implicit @repo-admins should be present & satisfiable: %+v", groupByKey[ImplicitRepoAdminsOwner])
	}
	// @acme/ghost-team (unresolvable), @acme/bot-only (agent-only under default human-only), and @nobody (missing user) are all unsatisfiable!
	for _, bad := range []string{"@acme/ghost-team", "@acme/bot-only", "@nobody"} {
		g, ok := groupByKey[bad]
		if !ok {
			t.Fatalf("missing group %s", bad)
		}
		if g.Satisfiable || g.UnsatisfiableReason != CodeCodeownersGroupUnsatisfiable {
			t.Errorf("group %s = %+v, want Satisfiable=false reason=%s", bad, g, CodeCodeownersGroupUnsatisfiable)
		}
	}

	// Now downgrade usr_alice's repo role from write -> read.
	// Second evaluation MUST hit the match cache (no second ListChangedPaths call),
	// YET resolve roles live and immediately mark @acme/payments as CODEOWNERS_GROUP_UNSATISFIABLE!
	authStub.mu.Lock()
	authStub.roles["acme|repo1|usr_alice"] = CodeownersPrincipalRole{
		PrincipalID: "usr_alice",
		ActorKind:   ActorKindHuman,
		RepoRole:    rbac.RoleRead,
	}
	authStub.mu.Unlock()

	eval2, err := svc.EvaluateCodeowners(ctx, EvaluateCodeownersInput{
		RepoID:       "repo1",
		TargetBranch: "main",
		BaseOID:      "base1",
		HeadOID:      "head1",
	})
	if err != nil {
		t.Fatalf("EvaluateCodeowners #2: %v", err)
	}
	if !eval2.CacheHit {
		t.Fatalf("expected cache hit on second evaluation")
	}
	if gd.listCalls.Load() != 1 {
		t.Fatalf("ListChangedPaths calls after cache hit = %d, want 1", gd.listCalls.Load())
	}
	if authStub.expandCalls.Load() != 2 || authStub.resolveCalls.Load() != 2 {
		t.Fatalf("expected live auth resolution on cache hit: expand=%d resolve=%d", authStub.expandCalls.Load(), authStub.resolveCalls.Load())
	}
	for _, g := range eval2.Groups {
		if g.GroupKey == "@acme/payments" && (g.Satisfiable || g.UnsatisfiableReason != CodeCodeownersGroupUnsatisfiable) {
			t.Fatalf("downgraded @acme/payments should be unsatisfiable on cache hit: %+v", g)
		}
	}

	// Verify protect_codeowners_file = false omits @repo-admins while still hitting cache.
	protectFalse := false
	eval3, err := svc.EvaluateCodeowners(ctx, EvaluateCodeownersInput{
		RepoID:       "repo1",
		TargetBranch: "main",
		BaseOID:      "base1",
		HeadOID:      "head1",
		Options:      CodeownersEvalOptions{ProtectCodeownersFile: &protectFalse},
	})
	if err != nil {
		t.Fatalf("EvaluateCodeowners #3: %v", err)
	}
	if !eval3.CacheHit {
		t.Fatalf("expected cache hit when ProtectCodeownersFile=false")
	}
	for _, g := range eval3.Groups {
		if g.GroupKey == ImplicitRepoAdminsOwner {
			t.Fatalf("unexpected @repo-admins when ProtectCodeownersFile=false")
		}
	}
}

func TestHTTPCodeownersAuthClient_WireContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get(tenant.HeaderName); got != "acme" {
			t.Errorf("header %s = %q, want acme", tenant.HeaderName, got)
		}
		switch r.URL.Path {
		case "/v1/auth/teams/expand-members":
			var body struct {
				TeamIDs []string `json:"team_ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.TeamIDs) != 1 || body.TeamIDs[0] != "@acme/core" {
				t.Errorf("unexpected team_ids: %v", body.TeamIDs)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"teams": []ExpandedCodeownersTeam{{
					TeamID: "team_1",
					OrgID:  "acme",
					Slug:   "core",
					Members: []ExpandedCodeownersTeamMember{{
						PrincipalID: "usr_1",
						Username:    "alice",
						ActorKind:   ActorKindHuman,
					}},
				}},
			})
		case "/v1/auth/principals/resolve-for-repo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"principals": []CodeownersPrincipalRole{{
					PrincipalID: "usr_1",
					ActorKind:   ActorKindHuman,
					RepoRole:    rbac.RoleMaintainer,
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewHTTPCodeownersAuthClient(srv.URL, srv.Client())
	ctx := context.Background()

	teams, err := client.ExpandTeamMembers(ctx, "acme", []string{"@acme/core"})
	if err != nil || len(teams) != 1 || len(teams[0].Members) != 1 {
		t.Fatalf("ExpandTeamMembers = (%+v, %v)", teams, err)
	}
	roles, err := client.ResolvePrincipalsForRepo(ctx, "acme", "repo-1", []string{"usr_1"})
	if err != nil || len(roles) != 1 || roles[0].RepoRole != rbac.RoleMaintainer {
		t.Fatalf("ResolvePrincipalsForRepo = (%+v, %v)", roles, err)
	}
}

// --- Real gRPC wire contract test for CoreGitDataClient.ListChangedPaths ---

type fakeListChangedPathsServer struct {
	entries  []ChangedPath
	failCode codes.Code
	failMsg  string
}

func (f *fakeListChangedPathsServer) ListChangedPaths(req *ListChangedPathsRequest, stream grpc.ServerStream) error {
	if f.failCode != codes.OK {
		return status.Error(f.failCode, f.failMsg)
	}
	for _, e := range f.entries {
		cp := e
		if err := stream.SendMsg(&cp); err != nil {
			return err
		}
	}
	return nil
}

func TestCoreGitDataClient_ListChangedPathsGRPCStreamAndFailClosed(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	fake := &fakeListChangedPathsServer{
		entries: []ChangedPath{
			{OldPath: "a/old.go", NewPath: "b/new.go", ChangeKind: "rename"},
			{OldPath: "c/del.go", ChangeKind: "delete"},
		},
	}

	srv := grpc.NewServer(grpc.ForceServerCodec(gitDataCodec{}))
	srv.RegisterService(&grpc.ServiceDesc{
		ServiceName: GitDataServiceName,
		HandlerType: (*interface{})(nil),
		Streams: []grpc.StreamDesc{{
			StreamName:    "ListChangedPaths",
			ServerStreams: true,
			Handler: func(srv any, stream grpc.ServerStream) error {
				req := new(ListChangedPathsRequest)
				if err := stream.RecvMsg(req); err != nil {
					return err
				}
				return srv.(*fakeListChangedPathsServer).ListChangedPaths(req, stream)
			},
		}},
	}, fake)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	cc, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = cc.Close() })

	client := NewCoreGitDataClient(cc)
	ctx := tenant.WithTenant(context.Background(), "acme")

	got, err := client.ListChangedPaths(ctx, &ListChangedPathsRequest{
		TenantID: "acme",
		RepoID:   "mono",
		BaseOID:  "base1",
		HeadOID:  "head1",
		ThreeDot: true,
	})
	if err != nil || len(got) != 2 || got[0].OldPath != "a/old.go" || got[0].NewPath != "b/new.go" {
		t.Fatalf("ListChangedPaths = (%+v, %v)", got, err)
	}

	// Client-side max_paths enforcement fails closed.
	if _, err := client.ListChangedPaths(ctx, &ListChangedPathsRequest{
		TenantID: "acme",
		RepoID:   "mono",
		BaseOID:  "base1",
		HeadOID:  "head1",
		MaxPaths: 1,
	}); !errors.Is(err, ErrCodeownersDiffTooLarge) {
		t.Fatalf("expected ErrCodeownersDiffTooLarge on client cap, got %v", err)
	}

	// Server-side PATH_LIMIT_EXCEEDED / ResourceExhausted maps to ErrCodeownersDiffTooLarge.
	fake.failCode = codes.ResourceExhausted
	fake.failMsg = "PATH_LIMIT_EXCEEDED: > 100000"
	if _, err := client.ListChangedPaths(ctx, &ListChangedPathsRequest{
		TenantID: "acme",
		RepoID:   "mono",
		BaseOID:  "base1",
		HeadOID:  "head1",
	}); !errors.Is(err, ErrCodeownersDiffTooLarge) {
		t.Fatalf("expected ErrCodeownersDiffTooLarge on ResourceExhausted, got %v", err)
	}
}

// --- ADR-0007 §8.2 Benchmark 4: 500 rules x 10,000 paths (< 100 ms cold, < 2 ms cached, < 10 KB entry) ---

func buildBenchmarkCodeownersFixture() (raw []byte, paths []ChangedPath) {
	var b strings.Builder
	b.WriteString("* @acme/default\n")
	// 400 anchored directory rules
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, "/services/svc-%03d/ @acme/team-%02d\n", i, i%25)
	}
	// 50 extension rules
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&b, "*.ext%02d @acme/ext-team-%02d\n", i, i%10)
	}
	// 30 exact file rules
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "/config/env-%02d.yaml @acme/infra\n", i)
	}
	// 19 glob rules
	for i := 0; i < 19; i++ {
		fmt.Fprintf(&b, "services/svc-%03d/**/migrations/*.sql @acme/dba\n", i)
	}
	raw = []byte(b.String())

	paths = make([]ChangedPath, 10_000)
	for i := 0; i < 10_000; i++ {
		switch {
		case i%500 == 0:
			paths[i] = ChangedPath{
				OldPath:    fmt.Sprintf("services/svc-%03d/db/migrations/001.sql", i%19),
				NewPath:    fmt.Sprintf("services/svc-%03d/db/migrations/001.sql", i%19),
				ChangeKind: "modify",
			}
		case i%100 == 0:
			paths[i] = ChangedPath{
				OldPath:    fmt.Sprintf("services/svc-%03d/old_%d.go", i%400, i),
				NewPath:    fmt.Sprintf("services/svc-%03d/new_%d.go", (i+1)%400, i),
				ChangeKind: "rename",
			}
		default:
			p := fmt.Sprintf("services/svc-%03d/pkg/file_%05d.go", i%400, i)
			paths[i] = ChangedPath{OldPath: p, NewPath: p, ChangeKind: "modify"}
		}
	}
	return raw, paths
}

func TestCODEOWNERS_PerformanceBudget_500Rules_10000Paths(t *testing.T) {
	raw, paths := buildBenchmarkCodeownersFixture()
	gd := newCodeownersTestGitData()
	gd.refs["acme|mono"] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: "main-tip", Kind: "branch", IsDefault: true},
	}
	gd.treesByKey["acme|mono|main-tip|.stravin"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: ".stravin/CODEOWNERS", Type: "blob", OID: "blob-500"},
	}
	gd.blobsByKey["acme|mono|blob-500"] = raw
	gd.changedByKey["acme|mono|base500..head500"] = paths

	cache := NewCodeownersMatchCache()
	svc := NewService(NewMemoryStore(), WithGitDataClient(gd), WithCodeownersMatchCache(cache))
	ctx := tenant.WithTenant(context.Background(), "acme")
	in := EvaluateCodeownersInput{
		RepoID:       "mono",
		TargetBranch: "main",
		BaseOID:      "base500",
		HeadOID:      "head500",
	}

	coldBudget := 100 * time.Millisecond
	cachedBudget := 2 * time.Millisecond
	if codeownersRaceBuild {
		// -race -cover on shared CI runners adds ~10-15x instrumentation overhead;
		// exact production budgets (<100ms cold, <2ms cached) are enforced without -race
		// and verified by BenchmarkCODEOWNERS_500Rules_10000Paths_{Cold,Cached}.
		coldBudget = 1500 * time.Millisecond
		cachedBudget = 30 * time.Millisecond
	}

	// Cold run: < 100 ms (non-race)
	coldStart := time.Now()
	coldRes, err := svc.EvaluateCodeowners(ctx, in)
	coldDur := time.Since(coldStart)
	if err != nil {
		t.Fatalf("cold EvaluateCodeowners: %v", err)
	}
	if coldRes.CacheHit {
		t.Fatalf("expected cold miss")
	}
	if coldDur >= coldBudget {
		t.Errorf("cold 500 rules x 10,000 paths took %v, exceeds %v budget", coldDur, coldBudget)
	}

	// Verify cache entry size < 10 KB
	cached, ok := cache.Get(CodeownersMatchCacheKey{
		TenantID:          "acme",
		RepoID:            "mono",
		CodeownersBlobOID: "blob-500",
		BaseOID:           "base500",
		HeadOID:           "head500",
	})
	if !ok {
		t.Fatalf("expected cache entry to be populated")
	}
	encoded, err := json.Marshal(cached)
	if err != nil {
		t.Fatalf("json.Marshal cached entry: %v", err)
	}
	if len(encoded) >= MaxCodeownersCacheEntryBytes {
		t.Errorf("cache entry size = %d bytes, exceeds < 10 KB (%d) budget", len(encoded), MaxCodeownersCacheEntryBytes)
	}

	// Cached run: < 2 ms (non-race)
	cachedStart := time.Now()
	cachedRes, err := svc.EvaluateCodeowners(ctx, in)
	cachedDur := time.Since(cachedStart)
	if err != nil {
		t.Fatalf("cached EvaluateCodeowners: %v", err)
	}
	if !cachedRes.CacheHit {
		t.Fatalf("expected cache hit")
	}
	if cachedDur >= cachedBudget {
		t.Errorf("cached 500 rules x 10,000 paths took %v, exceeds %v budget", cachedDur, cachedBudget)
	}
}

func BenchmarkCODEOWNERS_500Rules_10000Paths_Cold(b *testing.B) {
	raw, paths := buildBenchmarkCodeownersFixture()
	gd := newCodeownersTestGitData()
	gd.refs["acme|mono"] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: "main-tip", Kind: "branch", IsDefault: true},
	}
	gd.treesByKey["acme|mono|main-tip|.stravin"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: ".stravin/CODEOWNERS", Type: "blob", OID: "blob-500"},
	}
	gd.blobsByKey["acme|mono|blob-500"] = raw
	gd.changedByKey["acme|mono|base500..head500"] = paths

	ctx := tenant.WithTenant(context.Background(), "acme")
	in := EvaluateCodeownersInput{
		RepoID:       "mono",
		TargetBranch: "main",
		BaseOID:      "base500",
		HeadOID:      "head500",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		svc := NewService(NewMemoryStore(), WithGitDataClient(gd), WithCodeownersMatchCache(nil))
		if _, err := svc.EvaluateCodeowners(ctx, in); err != nil {
			b.Fatalf("cold EvaluateCodeowners: %v", err)
		}
	}
}

func BenchmarkCODEOWNERS_500Rules_10000Paths_Cached(b *testing.B) {
	raw, paths := buildBenchmarkCodeownersFixture()
	gd := newCodeownersTestGitData()
	gd.refs["acme|mono"] = []RefEntry{
		{Name: "refs/heads/main", ShortName: "main", TargetOID: "main-tip", Kind: "branch", IsDefault: true},
	}
	gd.treesByKey["acme|mono|main-tip|.stravin"] = []TreeEntry{
		{Name: "CODEOWNERS", Path: ".stravin/CODEOWNERS", Type: "blob", OID: "blob-500"},
	}
	gd.blobsByKey["acme|mono|blob-500"] = raw
	gd.changedByKey["acme|mono|base500..head500"] = paths

	svc := NewService(NewMemoryStore(), WithGitDataClient(gd))
	ctx := tenant.WithTenant(context.Background(), "acme")
	in := EvaluateCodeownersInput{
		RepoID:       "mono",
		TargetBranch: "main",
		BaseOID:      "base500",
		HeadOID:      "head500",
	}
	// Warm the cache once.
	if _, err := svc.EvaluateCodeowners(ctx, in); err != nil {
		b.Fatalf("warm EvaluateCodeowners: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := svc.EvaluateCodeowners(ctx, in)
		if err != nil || !res.CacheHit {
			b.Fatalf("cached EvaluateCodeowners: hit=%v err=%v", res != nil && res.CacheHit, err)
		}
	}
}
