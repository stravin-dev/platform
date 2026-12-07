package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

type staticPRContentProvider struct {
	byPR map[string]*PRContentFacts
	err  error
}

func (p *staticPRContentProvider) GetPRContent(_ context.Context, _, _, prID, _, _, _ string) (*PRContentFacts, error) {
	if p.err != nil {
		return nil, p.err
	}
	if c, ok := p.byPR[prID]; ok {
		return c, nil
	}
	return &PRContentFacts{}, nil
}

func TestP62_CRUDValidation_TagPushAndA4Rules(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	store := NewMemoryStore()
	dir := NewMemoryRepoDirectory()
	dir.UpsertRepo(RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_pay",
		FullPath:      "acme/eng/payments",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
	})
	svc := NewService(store, WithRepoDirectory(dir))

	// 1. Tag ruleset with all 5 Tag rule types succeeds.
	tagRes, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_pay",
		Name:           "Release Tags",
		TargetCategory: RulesetCategoryTag,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"v*"}},
		Rules: []RulesetRule{
			{RuleType: RuleCreation},
			{RuleType: RuleUpdate},
			{RuleType: RuleDeletion},
			{RuleType: RuleRequiredSignatures},
			{RuleType: RuleTagNamePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: `^v[0-9]+\.[0-9]+\.[0-9]+$`, Operator: "regex"})},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset(tag) failed: %v", err)
	}
	if len(tagRes.Ruleset.Rules) != 5 {
		t.Fatalf("expected 5 tag rules, got %d", len(tagRes.Ruleset.Rules))
	}

	// 2. Push ruleset with all 4 Push content rule types succeeds.
	pushRes, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_pay",
		Name:           "Repo Content Guard",
		TargetCategory: RulesetCategoryPush,
		Enforcement:    EnforcementActive,
		Rules: []RulesetRule{
			{RuleType: RuleFilePathRestriction, Params: mustJSON(t, FilePathRestrictionParams{Patterns: []string{"/secrets/**"}, Exceptions: []string{"secrets/example.env"}})},
			{RuleType: RuleMaxFilePathLength, Params: mustJSON(t, MaxFilePathLengthParams{MaxPathLength: 120})},
			{RuleType: RuleFileExtensionRestriction, Params: mustJSON(t, FileExtensionRestrictionParams{Extensions: []string{"EXE", ".pem"}, Exceptions: []string{"testdata/**"}})},
			{RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 5 << 20})},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset(push) failed: %v", err)
	}
	if len(pushRes.Ruleset.Rules) != 4 {
		t.Fatalf("expected 4 push rules, got %d", len(pushRes.Ruleset.Rules))
	}

	// 3. Branch ruleset with all A4 rules succeeds.
	branchRes, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_pay",
		Name:           "Main A4 Integrity",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{SelectorDefaultBranch}},
		Rules: []RulesetRule{
			{RuleType: RuleRequiredLinearHistory},
			{RuleType: RuleRequiredSignatures},
			{RuleType: RuleRequiredSignoff},
			{RuleType: RuleCommitMessagePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: `^(feat|fix|chore): `, Operator: "regex"})},
			{RuleType: RuleCommitAuthorEmailPattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "@acme.com", Operator: "ends_with"})},
			{RuleType: RuleCommitterEmailPattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "@acme.com", Operator: "ends_with"})},
			{RuleType: RuleBranchNamePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: `^(main|feat/|fix/)`, Operator: "regex"})},
		},
	})
	if err != nil {
		t.Fatalf("CreateRuleset(branch A4) failed: %v", err)
	}
	if len(branchRes.Ruleset.Rules) != 7 {
		t.Fatalf("expected 7 A4 rules, got %d", len(branchRes.Ruleset.Rules))
	}

	// 4. Negative validation checks: wrong category, invalid regex, non-positive size, push ref_selector.
	badCases := []struct {
		name string
		in   CreateRulesetInput
	}{
		{
			name: "tag_name_pattern in branch ruleset",
			in: CreateRulesetInput{
				ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "bad1",
				TargetCategory: RulesetCategoryBranch, RefSelector: RefSelector{Include: []string{"main"}},
				Rules: []RulesetRule{{RuleType: RuleTagNamePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "^v"})}},
			},
		},
		{
			name: "invalid regex in commit_message_pattern",
			in: CreateRulesetInput{
				ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "bad2",
				TargetCategory: RulesetCategoryBranch, RefSelector: RefSelector{Include: []string{"main"}},
				Rules: []RulesetRule{{RuleType: RuleCommitMessagePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "[unclosed", Operator: "regex"})}},
			},
		},
		{
			name: "push rule in branch ruleset",
			in: CreateRulesetInput{
				ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "bad3",
				TargetCategory: RulesetCategoryBranch, RefSelector: RefSelector{Include: []string{"main"}},
				Rules: []RulesetRule{{RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 1024})}},
			},
		},
		{
			name: "non-positive max_file_size",
			in: CreateRulesetInput{
				ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "bad4",
				TargetCategory: RulesetCategoryPush,
				Rules:          []RulesetRule{{RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 0})}},
			},
		},
		{
			name: "push ruleset with ref_selector",
			in: CreateRulesetInput{
				ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "bad5",
				TargetCategory: RulesetCategoryPush, RefSelector: RefSelector{Include: []string{"main"}},
				Rules: []RulesetRule{{RuleType: RuleMaxFilePathLength, Params: mustJSON(t, MaxFilePathLengthParams{MaxPathLength: 100})}},
			},
		},
	}
	for _, tc := range badCases {
		if _, err := svc.CreateRuleset(ctx, tc.in); err == nil {
			t.Errorf("%s: expected validation error, got nil", tc.name)
		}
	}
}

func TestP62_Composition_PushMinUnion_MetadataAND_LinearHistory(t *testing.T) {
	rootPush := &Ruleset{
		ID: "rs_root_push", Name: "Root Push", ScopeType: RulesetScopeOrg, ScopeID: "org_acme",
		TargetCategory: RulesetCategoryPush, Enforcement: EnforcementActive, PolicyVersion: 1,
		Rules: []RulesetRule{
			{ID: "r_size_root", RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 10 << 20})},
			{ID: "r_len_root", RuleType: RuleMaxFilePathLength, Params: mustJSON(t, MaxFilePathLengthParams{MaxPathLength: 250})},
			{ID: "r_path_root", RuleType: RuleFilePathRestriction, Params: mustJSON(t, FilePathRestrictionParams{Patterns: []string{"secrets/**"}})},
			{ID: "r_ext_root", RuleType: RuleFileExtensionRestriction, Params: mustJSON(t, FileExtensionRestrictionParams{Extensions: []string{".pem", ".key"}})},
		},
	}
	repoPush := &Ruleset{
		ID: "rs_repo_push", Name: "Repo Push", ScopeType: RulesetScopeRepo, ScopeID: "repo_pay",
		TargetCategory: RulesetCategoryPush, Enforcement: EnforcementActive, PolicyVersion: 1,
		Rules: []RulesetRule{
			{ID: "r_size_repo", RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 2 << 20})},
			{ID: "r_len_repo", RuleType: RuleMaxFilePathLength, Params: mustJSON(t, MaxFilePathLengthParams{MaxPathLength: 120})},
			{ID: "r_path_repo", RuleType: RuleFilePathRestriction, Params: mustJSON(t, FilePathRestrictionParams{Patterns: []string{"infra/prod/**"}, Exceptions: []string{"infra/prod/README.md"}})},
			{ID: "r_ext_repo", RuleType: RuleFileExtensionRestriction, Params: mustJSON(t, FileExtensionRestrictionParams{Extensions: []string{".exe", ".pem"}})},
		},
	}
	rootBranch := &Ruleset{
		ID: "rs_root_branch", Name: "Root Branch", ScopeType: RulesetScopeOrg, ScopeID: "org_acme",
		TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
		RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
		Rules: []RulesetRule{
			{ID: "r_linear", RuleType: RuleRequiredLinearHistory, Params: json.RawMessage(`{}`)},
			{ID: "r_msg_root", RuleType: RuleCommitMessagePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: `^(feat|fix): `, Operator: "regex"})},
			{ID: "r_email_root", RuleType: RuleCommitAuthorEmailPattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "@acme.com", Operator: "ends_with"})},
		},
	}
	repoBranch := &Ruleset{
		ID: "rs_repo_branch", Name: "Repo Branch", ScopeType: RulesetScopeRepo, ScopeID: "repo_pay",
		TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive, PolicyVersion: 1,
		RefSelector: RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{ID: "r_methods", RuleType: RuleAllowedMergeMethods, Params: mustJSON(t, AllowedMergeMethodsParams{Methods: []string{"merge", "squash", "rebase"}})},
			{ID: "r_msg_repo", RuleType: RuleCommitMessagePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "PAY-", Operator: "contains"})},
		},
	}

	eff := ComposeEffectiveRules("repo_pay", "refs/heads/main", "rsv_1", []ScopedRuleset{
		{Ruleset: rootPush, ScopeDepth: 0},
		{Ruleset: rootBranch, ScopeDepth: 0},
		{Ruleset: repoPush, ScopeDepth: repoScopeDepth},
		{Ruleset: repoBranch, ScopeDepth: repoScopeDepth},
	})

	// max_file_size takes MINIMUM (2 MiB < 10 MiB).
	if eff.PushRules.MaxFileSizeBytes == nil || *eff.PushRules.MaxFileSizeBytes != 2<<20 {
		t.Fatalf("MaxFileSizeBytes = %v, want %d", eff.PushRules.MaxFileSizeBytes, 2<<20)
	}
	// max_file_path_length takes MINIMUM (120 < 250).
	if eff.PushRules.MaxFilePathLength == nil || *eff.PushRules.MaxFilePathLength != 120 {
		t.Fatalf("MaxFilePathLength = %v, want 120", eff.PushRules.MaxFilePathLength)
	}
	// Restricted paths take UNION.
	wantPaths := []string{"infra/prod/**", "secrets/**"}
	if !slices.Equal(eff.PushRules.RestrictedFilePaths, wantPaths) {
		t.Fatalf("RestrictedFilePaths = %v, want %v", eff.PushRules.RestrictedFilePaths, wantPaths)
	}
	// Restricted extensions take UNION.
	wantExts := []string{".exe", ".key", ".pem"}
	if !slices.Equal(eff.PushRules.RestrictedFileExtensions, wantExts) {
		t.Fatalf("RestrictedFileExtensions = %v, want %v", eff.PushRules.RestrictedFileExtensions, wantExts)
	}
	// Metadata patterns compose with logical AND (all 3 active patterns preserved).
	if len(eff.MetadataPatterns) != 3 {
		t.Fatalf("MetadataPatterns len = %d, want 3", len(eff.MetadataPatterns))
	}
	// required_linear_history removes "merge" from allowed_merge_methods.
	if slices.Contains(eff.AllowedMergeMethods, "merge") {
		t.Fatalf("AllowedMergeMethods = %v, expected 'merge' removed by required_linear_history", eff.AllowedMergeMethods)
	}
	if !slices.Equal(eff.AllowedMergeMethods, []string{"squash", "rebase"}) {
		t.Fatalf("AllowedMergeMethods = %v, want [squash rebase]", eff.AllowedMergeMethods)
	}

	// Verify logical AND at evaluation: commit matching only root pattern (missing "PAY-") fails.
	evalOut := EvaluateRulesets(RulesetEvalRequest{
		TenantID: "acme", RepoID: "repo_pay", TargetRef: "refs/heads/main",
		Rulesets: []*Ruleset{rootBranch, repoBranch},
		PR: PREvaluationFacts{
			PullRequestID: "pr_1",
			Content: &PRContentFacts{
				Commits: []PRCommitFact{
					{OID: "c1", ParentOIDs: []string{"p0"}, Message: "feat: missing ticket", AuthorEmail: "alice@acme.com"},
				},
			},
		},
		MergeMethod: "squash",
	})
	if evalOut.Mergeable {
		t.Fatalf("expected commit missing repo pattern 'PAY-' to fail logical AND evaluation")
	}
	if !slices.Contains(evalOut.FailingRuleIDs, "r_msg_repo") || slices.Contains(evalOut.FailingRuleIDs, "r_msg_root") {
		t.Fatalf("unexpected failing_rule_ids: %v", evalOut.FailingRuleIDs)
	}
}

func TestP62_PolicyDataPublisher_TagPushA4SchemaParity(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	store := NewMemoryStore()
	dir := NewMemoryRepoDirectory()
	dir.UpsertRepo(RepoMetadata{
		TenantID: "acme", RepoID: "repo_pay", FullPath: "acme/payments", DefaultBranch: "main",
		OrgID: "org_acme", OrgPath: "acme",
		OrgAncestors: []OrgAncestor{{OrgID: "org_acme", OrgPath: "acme", Depth: 0}},
	})

	jwks, err := NewJWKSManager(MergeTokenIssuer, 2, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	coreAdmin := NewMemoryCoreAdminClient(jwks)
	pub := NewPolicyPublisher(store, dir, jwks, coreAdmin)
	svc := NewService(store, WithRepoDirectory(dir), WithPolicyPublisher(pub))

	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "Tag Policy",
		TargetCategory: RulesetCategoryTag, Enforcement: EnforcementActive,
		RefSelector: RefSelector{Include: []string{"v*"}},
		Rules: []RulesetRule{
			{ID: "r_tag_pat", RuleType: RuleTagNamePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: `^v\d+\.\d+\.\d+$`, Operator: "regex"})},
			{ID: "r_tag_sig", RuleType: RuleRequiredSignatures},
		},
	}); err != nil {
		t.Fatalf("create tag ruleset: %v", err)
	}
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "Push Policy",
		TargetCategory: RulesetCategoryPush, Enforcement: EnforcementActive,
		Rules: []RulesetRule{
			{ID: "r_push_path", RuleType: RuleFilePathRestriction, Params: mustJSON(t, FilePathRestrictionParams{Patterns: []string{"secrets/**"}, Exceptions: []string{"secrets/template.yaml"}})},
			{ID: "r_push_len", RuleType: RuleMaxFilePathLength, Params: mustJSON(t, MaxFilePathLengthParams{MaxPathLength: 180})},
			{ID: "r_push_ext", RuleType: RuleFileExtensionRestriction, Params: mustJSON(t, FileExtensionRestrictionParams{Extensions: []string{".pem", ".key"}})},
			{ID: "r_push_size", RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 10 << 20})},
		},
	}); err != nil {
		t.Fatalf("create push ruleset: %v", err)
	}
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "Branch A4 Policy",
		TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
		RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
		Rules: []RulesetRule{
			{ID: "r_a4_msg", RuleType: RuleCommitMessagePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "JIRA-", Operator: "contains", Negate: false})},
			{ID: "r_a4_branch", RuleType: RuleBranchNamePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "feat/", Operator: "starts_with"})},
		},
	}); err != nil {
		t.Fatalf("create branch A4 ruleset: %v", err)
	}

	rec, ok := coreAdmin.GetPublishedPolicy("acme", RulesetScopeRepo, "repo_pay")
	if !ok {
		t.Fatalf("expected published PolicyData for repo_pay")
	}
	policy, _, err := VerifyPolicyEnvelope(rec.PolicyEnvelope, jwks, "acme", RulesetScopeRepo, "repo_pay")
	if err != nil {
		t.Fatalf("VerifyPolicyEnvelope failed: %v", err)
	}
	if len(policy.Rulesets) != 3 {
		t.Fatalf("expected 3 published rulesets (tag, push, branch), got %d", len(policy.Rulesets))
	}

	byRuleID := make(map[string]CorePolicyRule)
	for _, rs := range policy.Rulesets {
		for _, r := range rs.Rules {
			byRuleID[r.RuleID] = r
		}
	}
	if byRuleID["r_tag_pat"].Params.Pattern != `^v\d+\.\d+\.\d+$` || byRuleID["r_tag_pat"].Params.Operator != "regex" {
		t.Fatalf("tag_name_pattern params mismatch: %+v", byRuleID["r_tag_pat"].Params)
	}
	if byRuleID["r_push_size"].Params.MaxFileSizeBytes != 10<<20 {
		t.Fatalf("max_file_size_bytes mismatch: %+v", byRuleID["r_push_size"].Params)
	}
	if byRuleID["r_push_len"].Params.MaxPathLength != 180 {
		t.Fatalf("max_path_length mismatch: %+v", byRuleID["r_push_len"].Params)
	}
	if !slices.Equal(byRuleID["r_push_ext"].Params.Extensions, []string{".key", ".pem"}) {
		t.Fatalf("extensions mismatch: %+v", byRuleID["r_push_ext"].Params.Extensions)
	}
	if !slices.Equal(byRuleID["r_push_path"].Params.Patterns, []string{"secrets/**"}) ||
		!slices.Equal(byRuleID["r_push_path"].Params.Exceptions, []string{"secrets/template.yaml"}) {
		t.Fatalf("file_path_restriction mismatch: %+v", byRuleID["r_push_path"].Params)
	}
	if byRuleID["r_a4_msg"].Params.Pattern != "JIRA-" || byRuleID["r_a4_msg"].Params.Operator != "contains" {
		t.Fatalf("commit_message_pattern mismatch: %+v", byRuleID["r_a4_msg"].Params)
	}
	if byRuleID["r_a4_branch"].Params.Pattern != "feat/" || byRuleID["r_a4_branch"].Params.Operator != "starts_with" {
		t.Fatalf("branch_name_pattern mismatch: %+v", byRuleID["r_a4_branch"].Params)
	}
}

type spyCASCoreClient struct {
	*LocalCoreClient
	casCalls int
}

func (c *spyCASCoreClient) AtomicRefCAS(ctx context.Context, req AtomicRefCASRequest) (*AtomicRefCASResponse, error) {
	c.casCalls++
	return c.LocalCoreClient.AtomicRefCAS(ctx, req)
}

func TestP62_MergeExecutor_BlocksDeferredAndForkPRViolations_AndEnforcesForkIsolation(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	store := NewMemoryStore()
	dir := NewMemoryRepoDirectory()

	targetRepo := RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_payments",
		FullPath:      "acme/eng/payments",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
	}
	// Fork repo lives in a personal org outside acme/eng and references upstream repo_payments.
	forkRepo := RepoMetadata{
		TenantID:      "acme",
		RepoID:        "repo_alice_fork",
		FullPath:      "personal/alice/payments",
		DefaultBranch: "main",
		OrgID:         "org_personal_alice",
		OrgPath:       "personal/alice",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_personal_alice", OrgPath: "personal/alice", Depth: 0},
		},
		ForkOfRepoID: "repo_payments",
	}
	dir.UpsertRepo(targetRepo)
	dir.UpsertRepo(forkRepo)

	core := &spyCASCoreClient{LocalCoreClient: NewLocalCoreClient()}
	core.SetBranchHead("acme", "repo_payments", "main", "base_111")

	elig := &spyLiveEligibility{
		byPR: map[string]*PREvaluationFacts{
			"pr_fork_bad": {
				PullRequestID: "pr_fork_bad",
				RepoID:        "repo_payments",
				TargetRef:     "refs/heads/main",
				BaseCommitOID: "base_111",
				HeadCommitOID: "head_fork_bad",
				AuthorID:      "usr_alice",
				Approvals:     []ApprovalFact{{ActorID: "usr_bob", ActorKind: "human", CommitOID: "head_fork_bad"}},
			},
			"pr_fork_good": {
				PullRequestID: "pr_fork_good",
				RepoID:        "repo_payments",
				TargetRef:     "refs/heads/main",
				BaseCommitOID: "base_111",
				HeadCommitOID: "head_fork_good",
				AuthorID:      "usr_alice",
				Approvals:     []ApprovalFact{{ActorID: "usr_bob", ActorKind: "human", CommitOID: "head_fork_good"}},
			},
		},
	}
	contentProv := &staticPRContentProvider{
		byPR: map[string]*PRContentFacts{
			"pr_fork_bad": {
				Files: []PRFileFact{
					{Path: "secrets/prod.pem", ChangeKind: "add", SizeBytes: 2048},
					{Path: "assets/huge.bin", ChangeKind: "add", SizeBytes: 20 << 20},
				},
				Commits: []PRCommitFact{
					{
						OID:               "head_fork_bad",
						ParentOIDs:        []string{"base_111"},
						Message:           "wip: sneak secret in from fork",
						AuthorEmail:       "alice@external.example",
						CommitterEmail:    "alice@external.example",
						SignatureVerified: false,
						SignatureStatus:   "UNVERIFIED",
					},
				},
			},
			"pr_fork_good": {
				Files: []PRFileFact{
					{Path: "pkg/handler.go", ChangeKind: "modify", SizeBytes: 1024},
				},
				Commits: []PRCommitFact{
					{
						OID:               "head_fork_good",
						ParentOIDs:        []string{"base_111"},
						Message:           "feat: add payment guard\n\nSigned-off-by: Alice <alice@acme.com>",
						AuthorEmail:       "alice@acme.com",
						CommitterEmail:    "alice@acme.com",
						SignatureVerified: true,
						SignatureStatus:   "VERIFIED",
					},
				},
			},
		},
	}
	principals := &staticPrincipalProvider{
		principals: map[string]PrincipalFact{
			"usr_bob": {PrincipalID: "usr_bob", ActorKind: "human", RepoRole: "maintainer"},
		},
	}

	svc := NewService(
		store,
		WithCoreClient(core),
		WithRepoDirectory(dir),
		WithLiveEligibilityProvider(elig),
		WithPRContentProvider(contentProv),
		WithPrincipalFactProvider(principals),
	)

	// Org-scoped Push ruleset on acme targeting eng/** (must govern repo_payments, NEVER forkRepo).
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeOrg, ScopeID: "org_acme", ScopePath: "acme",
		Name: "Acme Org Push Guard", TargetCategory: RulesetCategoryPush, Enforcement: EnforcementActive,
		RepoSelector: RepoSelector{IncludePaths: []string{"eng/**"}},
		Rules: []RulesetRule{
			{ID: "r_org_path", RuleType: RuleFilePathRestriction, Params: mustJSON(t, FilePathRestrictionParams{Patterns: []string{"secrets/**"}})},
			{ID: "r_org_ext", RuleType: RuleFileExtensionRestriction, Params: mustJSON(t, FileExtensionRestrictionParams{Extensions: []string{".pem"}})},
			{ID: "r_org_size", RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 5 << 20})},
		},
	}); err != nil {
		t.Fatalf("CreateRuleset(org push): %v", err)
	}

	// Target repo Branch ruleset with A2 + A4 rules.
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeRepo, ScopeID: "repo_payments",
		Name: "Payments Main Policy", TargetCategory: RulesetCategoryBranch, Enforcement: EnforcementActive,
		RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
		Rules: []RulesetRule{
			{ID: "r_app", RuleType: RulePullRequestApprovals, Params: mustJSON(t, PullRequestApprovalsParams{MinApprovals: 1, MinRole: "maintainer"})},
			{ID: "r_sig", RuleType: RuleRequiredSignatures},
			{ID: "r_dco", RuleType: RuleRequiredSignoff},
			{ID: "r_msg", RuleType: RuleCommitMessagePattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: `^(feat|fix): `, Operator: "regex"})},
			{ID: "r_author", RuleType: RuleCommitAuthorEmailPattern, Params: mustJSON(t, MetadataPatternRuleParams{Pattern: "@acme.com", Operator: "ends_with"})},
		},
	}); err != nil {
		t.Fatalf("CreateRuleset(repo branch): %v", err)
	}

	// 1. Fork isolation: forkRepo has ZERO acme rulesets matched (never inherits target org path globs).
	forkEff, err := svc.GetEffectiveRules(ctx, "repo_alice_fork", "refs/heads/main")
	if err != nil {
		t.Fatalf("GetEffectiveRules(fork): %v", err)
	}
	if len(forkEff.MatchedRulesets) != 0 {
		t.Fatalf("fork repo must not inherit target org rulesets, got %+v", forkEff.MatchedRulesets)
	}

	// 2. EvaluatePRPolicies on fork PR into target repo returns BOTH Branch and Push rulesets and blocks merge.
	evalBad, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID:        "repo_payments",
		PullRequestID: "pr_fork_bad",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_fork_bad",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(bad): %v", err)
	}
	if evalBad.Mergeable {
		t.Fatalf("expected fork PR violating Push + A4 rules to be non-mergeable")
	}
	sawPush := false
	sawBranch := false
	for _, rs := range evalBad.Rulesets {
		if rs.Category == RulesetCategoryPush {
			sawPush = true
		}
		if rs.Category == RulesetCategoryBranch {
			sawBranch = true
		}
	}
	if !sawPush || !sawBranch {
		t.Fatalf("merge box evaluation must include both Push and Branch rulesets; sawPush=%v sawBranch=%v", sawPush, sawBranch)
	}
	for _, wantRuleID := range []string{"r_org_path", "r_org_ext", "r_org_size", "r_sig", "r_dco", "r_msg", "r_author"} {
		if !slices.Contains(evalBad.FailingRuleIDs, wantRuleID) {
			t.Errorf("expected failing_rule_ids to contain %q, got %v", wantRuleID, evalBad.FailingRuleIDs)
		}
	}

	// 3. DecideAndLand blocks the violating PR before landing (no AtomicRefCAS).
	_, err = svc.DecideAndLand(ctx, DecideAndLandInput{
		RepoID:        "repo_payments",
		PullRequestID: "pr_fork_bad",
		TargetRef:     "refs/heads/main",
		HeadOID:       "head_fork_bad",
		MergeMethod:   "squash",
		ActorID:       "usr_bob",
	})
	if err == nil {
		t.Fatalf("expected DecideAndLand to reject fork PR violating Push + A4 rules")
	}
	var apiErr *MergeAPIError
	if !errors.As(err, &apiErr) || apiErr.Code != "RULES_NOT_MET" {
		t.Fatalf("expected RULES_NOT_MET MergeAPIError, got %v", err)
	}
	if core.casCalls != 0 {
		t.Fatalf("expected 0 AtomicRefCAS calls on blocked PR, got %d", core.casCalls)
	}

	// 4. Compliant PR passes EvaluatePRPolicies and lands via DecideAndLand.
	evalGood, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID:        "repo_payments",
		PullRequestID: "pr_fork_good",
		TargetRef:     "refs/heads/main",
		BaseOID:       "base_111",
		HeadOID:       "head_fork_good",
		MergeMethod:   "squash",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies(good): %v", err)
	}
	if !evalGood.Mergeable {
		t.Fatalf("expected compliant PR to be mergeable, unmet=%+v", evalGood.UnmetRequirements)
	}
	landed, err := svc.DecideAndLand(ctx, DecideAndLandInput{
		RepoID:        "repo_payments",
		PullRequestID: "pr_fork_good",
		TargetRef:     "refs/heads/main",
		HeadOID:       "head_fork_good",
		MergeMethod:   "squash",
		ActorID:       "usr_bob",
	})
	if err != nil {
		t.Fatalf("DecideAndLand(good) failed: %v", err)
	}
	if landed.EnforcedResult != EnforcedResultPassed || core.casCalls != 1 {
		t.Fatalf("expected LANDED with 1 CAS call, got result=%s casCalls=%d", landed.EnforcedResult, core.casCalls)
	}
}

func TestP62_MergeExecutor_FailsClosedWhenPRContentProviderUnavailable(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	store := NewMemoryStore()
	core := &spyCASCoreClient{LocalCoreClient: NewLocalCoreClient()}
	core.SetBranchHead("acme", "repo_pay", "main", "base_1")
	elig := &spyLiveEligibility{
		byPR: map[string]*PREvaluationFacts{
			"pr_1": {PullRequestID: "pr_1", RepoID: "repo_pay", BaseCommitOID: "base_1", HeadCommitOID: "head_1"},
		},
	}

	// No PRContentProvider wired -> must fail closed when Push rule is active.
	svc := NewService(store, WithCoreClient(core), WithLiveEligibilityProvider(elig))
	if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType: RulesetScopeRepo, ScopeID: "repo_pay",
		Name: "Push Max Size", TargetCategory: RulesetCategoryPush, Enforcement: EnforcementActive,
		Rules: []RulesetRule{{ID: "r_size", RuleType: RuleMaxFileSize, Params: mustJSON(t, MaxFileSizeParams{MaxFileSizeBytes: 1024})}},
	}); err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	evalOut, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
		RepoID: "repo_pay", PullRequestID: "pr_1", TargetRef: "refs/heads/main", BaseOID: "base_1", HeadOID: "head_1",
	})
	if err != nil {
		t.Fatalf("EvaluatePRPolicies: %v", err)
	}
	if evalOut.Mergeable || !slices.Contains(evalOut.FailingRuleIDs, "r_size") {
		t.Fatalf("expected fail-closed when PRContentProvider is nil, got mergeable=%v failing=%v", evalOut.Mergeable, evalOut.FailingRuleIDs)
	}
}

func TestP62_HTTPReviewClient_GetPRContent(t *testing.T) {
	var sawDiffQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/commits"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"commits": []map[string]any{
					{
						"oid":                 "c1",
						"parent_oids":         []string{"p0"},
						"author_email":        "dev@acme.com",
						"committer_email":     "dev@acme.com",
						"subject":             "feat: add check",
						"body":                "Signed-off-by: Dev <dev@acme.com>",
						"verified":            true,
						"verification_status": "VERIFIED",
					},
				},
				"has_more": false,
			})
		case strings.HasSuffix(r.URL.Path, "/diff"):
			sawDiffQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{
				"head_oid": "c1",
				"files": []map[string]any{
					{
						"path":           "secrets/key.pem",
						"change_kind":    "add",
						"new_blob_oid":   "blob_1",
						"new_size_bytes": 4096,
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewHTTPReviewClient(srv.URL)
	content, err := client.GetPRContent(context.Background(), "acme", "repo_1", "pr_1", "p0", "c1", "usr_1")
	if err != nil {
		t.Fatalf("GetPRContent: %v", err)
	}
	if sawDiffQuery != "" {
		t.Fatalf("expected unscoped three-dot /diff request with empty query, got %q", sawDiffQuery)
	}
	if len(content.Commits) != 1 || !content.Commits[0].SignatureVerified || !hasSignedOffByTrailer(content.Commits[0].Message) {
		t.Fatalf("unexpected commits: %+v", content.Commits)
	}
	if len(content.Files) != 1 || content.Files[0].Path != "secrets/key.pem" || content.Files[0].SizeBytes != 4096 {
		t.Fatalf("unexpected files: %+v", content.Files)
	}

	// Head OID mismatch from unscoped /diff must fail closed.
	if _, err := client.GetPRContent(context.Background(), "acme", "repo_1", "pr_1", "p0", "c_other", "usr_1"); err == nil {
		t.Fatalf("expected error on diff head_oid mismatch, got nil")
	}
}

func TestP62_FailClosed_RequiredSignaturesAndLinearHistory_NilOrErrorPRContent(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	makeService := func(provider PRContentProvider) *Service {
		store := NewMemoryStore()
		core := &spyCASCoreClient{LocalCoreClient: NewLocalCoreClient()}
		core.SetBranchHead("acme", "repo_pay", "main", "base_1")
		elig := &spyLiveEligibility{
			byPR: map[string]*PREvaluationFacts{
				"pr_1": {
					RepoID:            "repo_pay",
					PullRequestID:     "pr_1",
					HeadCommitOID:     "head_1",
					BaseCommitOID:     "base_1",
					SignatureVerified: true, // Head-only claim must NOT satisfy required_signatures when content fails.
					IsLinearHistory:   true, // Fallback flag must NOT satisfy required_linear_history when content fails.
				},
			},
		}
		opts := []ServiceOption{WithCoreClient(core), WithLiveEligibilityProvider(elig)}
		if provider != nil {
			opts = append(opts, WithPRContentProvider(provider))
		}
		return NewService(store, opts...)
	}

	t.Run("required_signatures nil provider fails closed", func(t *testing.T) {
		svc := makeService(nil)
		if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "sig", TargetCategory: RulesetCategoryBranch,
			Enforcement: EnforcementActive,
			RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
			Rules:       []RulesetRule{{ID: "r_sig", RuleType: RuleRequiredSignatures}},
		}); err != nil {
			t.Fatalf("CreateRuleset: %v", err)
		}
		out, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
			RepoID: "repo_pay", PullRequestID: "pr_1", TargetRef: "refs/heads/main", BaseOID: "base_1", HeadOID: "head_1",
		})
		if err != nil {
			t.Fatalf("EvaluatePRPolicies: %v", err)
		}
		if out.Mergeable || !slices.Contains(out.FailingRuleIDs, "r_sig") {
			t.Fatalf("expected fail-closed for required_signatures with nil provider, got mergeable=%v failing=%v", out.Mergeable, out.FailingRuleIDs)
		}
	})

	t.Run("required_signatures provider error fails closed", func(t *testing.T) {
		svc := makeService(&staticPRContentProvider{err: errors.New("review down")})
		if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "sig", TargetCategory: RulesetCategoryBranch,
			Enforcement: EnforcementActive,
			RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
			Rules:       []RulesetRule{{ID: "r_sig", RuleType: RuleRequiredSignatures}},
		}); err != nil {
			t.Fatalf("CreateRuleset: %v", err)
		}
		out, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
			RepoID: "repo_pay", PullRequestID: "pr_1", TargetRef: "refs/heads/main", BaseOID: "base_1", HeadOID: "head_1",
		})
		if err != nil {
			t.Fatalf("EvaluatePRPolicies: %v", err)
		}
		if out.Mergeable || !slices.Contains(out.FailingRuleIDs, "r_sig") {
			t.Fatalf("expected fail-closed for required_signatures on provider error, got mergeable=%v failing=%v", out.Mergeable, out.FailingRuleIDs)
		}
	})

	t.Run("required_linear_history nil provider fails closed for non-squash", func(t *testing.T) {
		for _, method := range []string{"rebase", "fast_forward"} {
			svc := makeService(nil)
			if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
				ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "linear", TargetCategory: RulesetCategoryBranch,
				Enforcement: EnforcementActive,
				RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
				Rules:       []RulesetRule{{ID: "r_lin", RuleType: RuleRequiredLinearHistory}},
			}); err != nil {
				t.Fatalf("CreateRuleset: %v", err)
			}
			out, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
				RepoID: "repo_pay", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
				BaseOID: "base_1", HeadOID: "head_1", MergeMethod: method,
			})
			if err != nil {
				t.Fatalf("EvaluatePRPolicies(%s): %v", method, err)
			}
			if out.Mergeable || !slices.Contains(out.FailingRuleIDs, "r_lin") {
				t.Fatalf("expected fail-closed for required_linear_history (%s) with nil provider, got mergeable=%v failing=%v", method, out.Mergeable, out.FailingRuleIDs)
			}
		}
		// Squash merge always produces a single linear commit.
		svcSquash := makeService(nil)
		if _, err := svcSquash.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "linear", TargetCategory: RulesetCategoryBranch,
			Enforcement: EnforcementActive,
			RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
			Rules:       []RulesetRule{{ID: "r_lin", RuleType: RuleRequiredLinearHistory}},
		}); err != nil {
			t.Fatalf("CreateRuleset(squash): %v", err)
		}
		outSquash, err := svcSquash.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
			RepoID: "repo_pay", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
			BaseOID: "base_1", HeadOID: "head_1", MergeMethod: "squash",
		})
		if err != nil {
			t.Fatalf("EvaluatePRPolicies(squash): %v", err)
		}
		if !outSquash.Mergeable {
			t.Fatalf("expected squash to satisfy required_linear_history even without commit list, got failing=%v", outSquash.FailingRuleIDs)
		}
	})

	t.Run("required_linear_history provider error fails closed for non-squash", func(t *testing.T) {
		svc := makeService(&staticPRContentProvider{err: errors.New("review down")})
		if _, err := svc.CreateRuleset(ctx, CreateRulesetInput{
			ScopeType: RulesetScopeRepo, ScopeID: "repo_pay", Name: "linear", TargetCategory: RulesetCategoryBranch,
			Enforcement: EnforcementActive,
			RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
			Rules:       []RulesetRule{{ID: "r_lin", RuleType: RuleRequiredLinearHistory}},
		}); err != nil {
			t.Fatalf("CreateRuleset: %v", err)
		}
		out, err := svc.EvaluatePRPolicies(ctx, EvaluatePRPoliciesInput{
			RepoID: "repo_pay", PullRequestID: "pr_1", TargetRef: "refs/heads/main",
			BaseOID: "base_1", HeadOID: "head_1", MergeMethod: "rebase",
		})
		if err != nil {
			t.Fatalf("EvaluatePRPolicies: %v", err)
		}
		if out.Mergeable || !slices.Contains(out.FailingRuleIDs, "r_lin") {
			t.Fatalf("expected fail-closed for required_linear_history on provider error, got mergeable=%v failing=%v", out.Mergeable, out.FailingRuleIDs)
		}
	})
}

func TestP62_HTTPReviewClient_GetPRContent_PagesBeyond100Commits(t *testing.T) {
	const totalCommits = 125
	allCommits := make([]map[string]any, totalCommits)
	for i := 0; i < totalCommits; i++ {
		oid := fmt.Sprintf("%040x", i+1)
		parent := fmt.Sprintf("%040x", i+2)
		verified := true
		status := "VERIFIED"
		subject := fmt.Sprintf("feat: commit %d", i+1)
		if i+1 == 120 {
			// Commit #120 (past the 100-commit page boundary) is unsigned and has a bad message.
			verified = false
			status = "UNSIGNED"
			subject = "wip bad message"
		}
		allCommits[i] = map[string]any{
			"oid":                 oid,
			"parent_oids":         []string{parent},
			"author_email":        "dev@acme.com",
			"committer_email":     "dev@acme.com",
			"subject":             subject,
			"body":                "Signed-off-by: Dev <dev@acme.com>",
			"verified":            verified,
			"verification_status": status,
		}
	}

	pageCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/commits"):
			pageCalls++
			cursor := r.URL.Query().Get("cursor")
			start := 0
			if cursor != "" {
				for idx, c := range allCommits {
					if c["oid"] == cursor {
						start = idx
						break
					}
				}
			}
			end := start + 100
			hasMore := false
			nextCursor := ""
			if end < len(allCommits) {
				hasMore = true
				nextCursor = allCommits[end]["oid"].(string)
			} else {
				end = len(allCommits)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"commits":     allCommits[start:end],
				"has_more":    hasMore,
				"next_cursor": nextCursor,
			})
		case strings.HasSuffix(r.URL.Path, "/diff"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"head_oid": allCommits[0]["oid"],
				"files":    []map[string]any{},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewHTTPReviewClient(srv.URL)
	content, err := client.GetPRContent(context.Background(), "acme", "repo_1", "pr_1", "", allCommits[0]["oid"].(string), "usr_1")
	if err != nil {
		t.Fatalf("GetPRContent: %v", err)
	}
	if pageCalls != 2 {
		t.Fatalf("expected 2 paginated commit calls, got %d", pageCalls)
	}
	if len(content.Commits) != totalCommits {
		t.Fatalf("expected all %d commits, got %d", totalCommits, len(content.Commits))
	}

	// Evaluate A4 rules against the paged commits and confirm commit #120 is caught.
	prFacts := PREvaluationFacts{
		RepoID:        "repo_1",
		PullRequestID: "pr_1",
		HeadCommitOID: allCommits[0]["oid"].(string),
		Content:       content,
	}
	sigRes := evaluateSignaturesRule(RulesetRule{ID: "r_sig", RuleType: RuleRequiredSignatures}, prFacts)
	if sigRes.Result != RuleResultFail {
		t.Fatalf("expected required_signatures to catch unsigned commit #120, got %+v", sigRes)
	}
	msgRes := evaluateCommitPatternRule(RulesetRule{
		ID:       "r_msg",
		RuleType: RuleCommitMessagePattern,
		Params:   mustJSON(t, MetadataPatternRuleParams{Operator: "starts_with", Pattern: "feat:"}),
	}, prFacts)
	if msgRes.Result != RuleResultFail {
		t.Fatalf("expected commit_message_pattern to catch bad commit #120, got %+v", msgRes)
	}

	// Fail closed if server reports has_more=true without next_cursor.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/commits") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"commits":  allCommits[:100],
				"has_more": true,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"files": []map[string]any{}})
	}))
	defer badSrv.Close()
	if _, err := NewHTTPReviewClient(badSrv.URL).GetPRContent(context.Background(), "acme", "repo_1", "pr_1", "", "", "usr_1"); err == nil {
		t.Fatalf("expected fail-closed error when has_more=true without next_cursor")
	}
}
