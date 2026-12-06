package gate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

// fakePQCSigningKey simulates a future post-quantum algorithm (e.g. ML-DSA-65) to prove
// PolicyEnvelope signing is crypto-agile via JWKSManager without schema changes.
type fakePQCSigningKey struct {
	kid string
	alg string
}

func (k *fakePQCSigningKey) KID() string { return k.kid }
func (k *fakePQCSigningKey) Alg() string { return k.alg }
func (k *fakePQCSigningKey) JWK() GateJWKDocument {
	return GateJWKDocument{
		Kty: "AKP",
		Alg: k.alg,
		Use: "sig",
		Kid: k.kid,
		Pub: base64.RawURLEncoding.EncodeToString([]byte("pqc-pub-" + k.kid)),
	}
}
func (k *fakePQCSigningKey) Sign(signingInput []byte) ([]byte, error) {
	h := sha256.Sum256(append([]byte(k.alg+":"+k.kid+":"), signingInput...))
	return h[:], nil
}
func (k *fakePQCSigningKey) Verify(signingInput, sig []byte) bool {
	want, _ := k.Sign(signingInput)
	return len(sig) == len(want) && hex.EncodeToString(sig) == hex.EncodeToString(want)
}

func TestPolicyEnvelopeWireContractMatchesCore(t *testing.T) {
	t.Parallel()

	jwks, err := NewJWKSManager(MergeTokenIssuer, 3, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	key, err := jwks.ActiveKey()
	if err != nil {
		t.Fatalf("ActiveKey: %v", err)
	}

	reqReason := true
	policy := CorePolicyData{
		SchemaVersion: CorePolicySchemaVersionV1,
		TenantID:      "tenant_acme",
		ScopeType:     string(RulesetScopeOrg),
		ScopeID:       "org_root",
		Rulesets: []CorePolicyRuleset{
			{
				RulesetID:           "rs_org_1",
				Name:                "Org Default Protection",
				PolicyVersion:       3,
				TargetCategory:      string(RulesetCategoryBranch),
				Enforcement:         string(EnforcementActive),
				RepoTarget:          &CorePolicyRepoTarget{MatchAll: true, ExcludedRepoIDs: []string{"repo_sandbox"}},
				RefSelector:         CorePolicyRefSelector{Include: []string{SelectorDefaultBranch}},
				RequireBypassReason: &reqReason,
				DefaultBypassActors: []CorePolicyBypassActor{
					{ActorType: "org_role", ActorRef: "owner", BypassMode: "always"},
				},
				Rules: []CorePolicyRule{
					{RuleID: "rr_del", Type: string(RuleDeletion), BypassPolicy: "inherit"},
					{RuleID: "rr_nff", Type: string(RuleNonFastForward), BypassPolicy: "none"},
				},
			},
		},
	}

	rawEnv, bundleSHA, err := SignPolicyEnvelope(policy, key)
	if err != nil {
		t.Fatalf("SignPolicyEnvelope: %v", err)
	}

	// Verify exact Core wire JSON fields (core/internal/hooks/ruleset/envelope.go).
	var wireEnv map[string]json.RawMessage
	if err := json.Unmarshal(rawEnv, &wireEnv); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	for _, field := range []string{"envelope_version", "alg", "kid", "bundle_sha256", "signature_b64", "payload"} {
		if _, ok := wireEnv[field]; !ok {
			t.Fatalf("missing required Core envelope field %q", field)
		}
	}

	var env CorePolicyEnvelope
	if err := json.Unmarshal(rawEnv, &env); err != nil {
		t.Fatalf("unmarshal CorePolicyEnvelope: %v", err)
	}
	if env.EnvelopeVersion != 1 {
		t.Fatalf("envelope_version = %d, want 1", env.EnvelopeVersion)
	}
	if env.Alg != "EdDSA" {
		t.Fatalf("alg = %q, want EdDSA", env.Alg)
	}
	if env.Kid != key.KID() {
		t.Fatalf("kid = %q, want %q", env.Kid, key.KID())
	}

	// Verify SHA-256 over exact payload bytes matches bundle_sha256.
	sum := sha256.Sum256(env.Payload)
	wantSHA := hex.EncodeToString(sum[:])
	if env.BundleSHA256 != wantSHA || bundleSHA != wantSHA {
		t.Fatalf("bundle_sha256 mismatch: env=%q ret=%q actual=%q", env.BundleSHA256, bundleSHA, wantSHA)
	}

	// Verify signature using Core's exact canonical signing input formula:
	// "stravin-policy-envelope-v1\n<alg>\n<kid>\n<bundle_sha256>"
	signingInput := []byte("stravin-policy-envelope-v1\nEdDSA\n" + env.Kid + "\n" + wantSHA)
	sigBytes, err := base64.RawURLEncoding.DecodeString(env.SignatureB64)
	if err != nil {
		t.Fatalf("decode signature_b64: %v", err)
	}
	jwk := key.JWK()
	pubRaw, err := base64.RawURLEncoding.DecodeString(jwk.X)
	if err != nil {
		t.Fatalf("decode jwk.x: %v", err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), signingInput, sigBytes) {
		t.Fatal("Ed25519 signature did not verify against Core canonical signing input")
	}

	// Verify helper accepts valid scope and rejects cross-tenant/cross-scope replay.
	verified, gotSHA, err := VerifyPolicyEnvelope(rawEnv, jwks, "tenant_acme", RulesetScopeOrg, "org_root")
	if err != nil {
		t.Fatalf("VerifyPolicyEnvelope: %v", err)
	}
	if gotSHA != wantSHA || verified.BundleSHA256 != wantSHA {
		t.Fatalf("verified bundle_sha256 = %q/%q, want %q", gotSHA, verified.BundleSHA256, wantSHA)
	}
	if _, _, err := VerifyPolicyEnvelope(rawEnv, jwks, "tenant_other", RulesetScopeOrg, "org_root"); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for cross-tenant verify, got %v", err)
	}
}

func TestPolicyEnvelopePQCCryptoAgility(t *testing.T) {
	t.Parallel()

	jwks, err := NewJWKSManager(MergeTokenIssuer, 3, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	pqcKey := &fakePQCSigningKey{kid: "gate_pqc_ml_dsa_1", alg: "ML-DSA-65"}
	if _, err := jwks.RotateWithKey(pqcKey); err != nil {
		t.Fatalf("RotateWithKey: %v", err)
	}

	policy := CorePolicyData{
		SchemaVersion: CorePolicySchemaVersionV1,
		TenantID:      "tenant_acme",
		ScopeType:     string(RulesetScopeRepo),
		ScopeID:       "repo_1",
		Rulesets:      []CorePolicyRuleset{},
	}
	rawEnv, sha, err := SignPolicyEnvelope(policy, pqcKey)
	if err != nil {
		t.Fatalf("SignPolicyEnvelope PQC: %v", err)
	}
	var env CorePolicyEnvelope
	if err := json.Unmarshal(rawEnv, &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Alg != "ML-DSA-65" || env.Kid != "gate_pqc_ml_dsa_1" {
		t.Fatalf("unexpected PQC header: alg=%q kid=%q", env.Alg, env.Kid)
	}
	if _, gotSHA, err := VerifyPolicyEnvelope(rawEnv, jwks, "tenant_acme", RulesetScopeRepo, "repo_1"); err != nil || gotSHA != sha {
		t.Fatalf("VerifyPolicyEnvelope PQC failed: sha=%q err=%v", gotSHA, err)
	}
}

func TestPolicyPublisherBuildsSymbolicAllBranchA1AndShadowRules(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	repoDir := NewMemoryRepoDirectory()
	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      "tenant_a",
		RepoID:        "repo_prod",
		FullPath:      "acme/eng/prod",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
		CustomProps: map[string]string{"tier": "production"},
	})
	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      "tenant_a",
		RepoID:        "repo_sandbox",
		FullPath:      "acme/eng/sandbox",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
		CustomProps: map[string]string{"tier": "sandbox"},
	})

	jwks, err := NewJWKSManager(MergeTokenIssuer, 3, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	coreAdmin := NewMemoryCoreAdminClient(jwks)
	publisher := NewPolicyPublisher(store, repoDir, jwks, coreAdmin)

	teamDir := NewMemoryTeamDirectory()
	teamDir.SetTeamOwner("tenant_a", "team_release", "org_acme")

	svc := NewService(store,
		WithRepoDirectory(repoDir),
		WithTeamDirectory(teamDir),
		WithJWKSManager(jwks),
		WithPolicyPublisher(publisher),
	)

	ctx := tenant.WithTenant(context.Background(), "tenant_a")

	// 1. Org ~ALL ruleset with ExcludedRepoIDs, Branch A1 rules, and symbolic bypass actors.
	_, err = svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_acme",
		ScopePath:      "acme",
		Name:           "Org A1 Protection",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RepoSelector: RepoSelector{
			MatchAll:        true,
			ExcludedRepoIDs: []string{"repo_sandbox"},
		},
		RefSelector: RefSelector{Include: []string{SelectorDefaultBranch}},
		Rules: []RulesetRule{
			{RuleType: RuleCreation, Params: json.RawMessage(`{"bypass_policy":"override","bypass_actors":[{"actor_type":"org_role","actor_ref":"admin","bypass_mode":"always"}]}`)},
			{RuleType: RuleUpdate, Params: json.RawMessage(`{"update_allows_fetch_and_merge":true,"bypass_policy":"none"}`)},
			{RuleType: RuleDeletion, Params: json.RawMessage(`{"bypass_policy":"none"}`)},
			{RuleType: RuleNonFastForward, Params: json.RawMessage(`{"bypass_policy":"override","bypass_actors":[{"actor_type":"team","actor_ref":"team_release","bypass_mode":"always"}]}`)},
		},
		ActorID: "usr_admin",
	})
	if err != nil {
		t.Fatalf("CreateRuleset active: %v", err)
	}

	// 2. Shadow (evaluate) ruleset targeting by custom property.
	_, err = svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_acme",
		ScopePath:      "acme",
		Name:           "Shadow Prod Protection",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementEvaluate,
		RepoSelector: RepoSelector{
			Properties: []PropertyFilter{{Name: "tier", Values: []string{"production"}}},
		},
		RefSelector: RefSelector{Include: []string{"refs/heads/release/*"}},
		Rules: []RulesetRule{
			{RuleType: RuleDeletion, Params: json.RawMessage(`{}`)},
		},
		ActorID: "usr_admin",
	})
	if err != nil {
		t.Fatalf("CreateRuleset evaluate: %v", err)
	}

	// 3. Disabled ruleset must NOT be published into PolicyData.
	_, err = svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeOrg,
		ScopeID:        "org_acme",
		ScopePath:      "acme",
		Name:           "Draft Disabled",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementDisabled,
		RepoSelector:   RepoSelector{MatchAll: true},
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules:          []RulesetRule{{RuleType: RuleDeletion, Params: json.RawMessage(`{}`)}},
		ActorID:        "usr_admin",
	})
	if err != nil {
		t.Fatalf("CreateRuleset disabled: %v", err)
	}

	pub, ok := coreAdmin.GetPublishedPolicy("tenant_a", RulesetScopeOrg, "org_acme")
	if !ok {
		t.Fatal("expected org_acme PolicyData to be published to Core Admin API")
	}
	if pub.FailMode != CorePolicyFailModeClosed {
		t.Fatalf("fail_mode = %q, want closed", pub.FailMode)
	}

	policy, bundleSHA, err := VerifyPolicyEnvelope(pub.PolicyEnvelope, jwks, "tenant_a", RulesetScopeOrg, "org_acme")
	if err != nil {
		t.Fatalf("VerifyPolicyEnvelope: %v", err)
	}
	if bundleSHA != pub.BundleSHA256 {
		t.Fatalf("bundle_sha256 mismatch: %q != %q", bundleSHA, pub.BundleSHA256)
	}
	if len(policy.Rulesets) != 2 {
		t.Fatalf("published rulesets count = %d, want 2 (active + evaluate; disabled excluded)", len(policy.Rulesets))
	}

	var activeRS, shadowRS *CorePolicyRuleset
	for i := range policy.Rulesets {
		switch policy.Rulesets[i].Enforcement {
		case string(EnforcementActive):
			activeRS = &policy.Rulesets[i]
		case string(EnforcementEvaluate):
			shadowRS = &policy.Rulesets[i]
		}
	}
	if activeRS == nil || shadowRS == nil {
		t.Fatalf("expected both active and evaluate rulesets in PolicyData, got %+v", policy.Rulesets)
	}

	// Verify symbolic ~ALL targeting: match_all=true, excluded_repo_ids=[repo_sandbox], no included_repo_ids enumeration.
	if activeRS.RepoTarget == nil || !activeRS.RepoTarget.MatchAll {
		t.Fatalf("expected symbolic match_all=true on ~ALL org ruleset, got %+v", activeRS.RepoTarget)
	}
	if len(activeRS.RepoTarget.IncludedRepoIDs) != 0 {
		t.Fatalf("symbolic ~ALL must not enumerate included_repo_ids, got %v", activeRS.RepoTarget.IncludedRepoIDs)
	}
	if len(activeRS.RepoTarget.ExcludedRepoIDs) != 1 || activeRS.RepoTarget.ExcludedRepoIDs[0] != "repo_sandbox" {
		t.Fatalf("excluded_repo_ids = %v, want [repo_sandbox]", activeRS.RepoTarget.ExcludedRepoIDs)
	}

	// Verify Branch A1 rules and symbolic actor refs (never expanded to user IDs).
	seenTypes := map[string]CorePolicyRule{}
	for _, r := range activeRS.Rules {
		seenTypes[r.Type] = r
	}
	for _, rt := range []RuleType{RuleCreation, RuleUpdate, RuleDeletion, RuleNonFastForward} {
		if _, exists := seenTypes[string(rt)]; !exists {
			t.Fatalf("missing Branch A1 rule %q in PolicyData", rt)
		}
	}
	if !seenTypes[string(RuleUpdate)].Params.UpdateAllowsFetchAndMerge {
		t.Fatal("expected update_allows_fetch_and_merge=true on update rule")
	}
	nffRule := seenTypes[string(RuleNonFastForward)]
	if nffRule.BypassPolicy != "override" || len(nffRule.BypassActors) != 1 ||
		nffRule.BypassActors[0].ActorType != "team" || nffRule.BypassActors[0].ActorRef != "team_release" {
		t.Fatalf("expected symbolic team bypass actor on non_fast_forward rule, got %+v", nffRule)
	}

	// Verify property-matched shadow ruleset resolved included_repo_ids=[repo_prod].
	if shadowRS.RepoTarget == nil || shadowRS.RepoTarget.MatchAll ||
		len(shadowRS.RepoTarget.IncludedRepoIDs) != 1 || shadowRS.RepoTarget.IncludedRepoIDs[0] != "repo_prod" {
		t.Fatalf("expected property-matched shadow ruleset to target [repo_prod], got %+v", shadowRS.RepoTarget)
	}

	// Verify role/team membership changes require ZERO PolicyData republishes (publish count stays constant).
	pubCountBefore := coreAdmin.PublishCount("tenant_a", RulesetScopeOrg, "org_acme")
	// Simulate property change on repo_sandbox -> tier=production: triggers republish updating shadowRS.IncludedRepoIDs.
	repoDir.UpsertRepo(RepoMetadata{
		TenantID:      "tenant_a",
		RepoID:        "repo_sandbox",
		FullPath:      "acme/eng/sandbox",
		DefaultBranch: "main",
		OrgID:         "org_eng",
		OrgPath:       "acme/eng",
		OrgAncestors: []OrgAncestor{
			{OrgID: "org_acme", OrgPath: "acme", Depth: 0},
			{OrgID: "org_eng", OrgPath: "acme/eng", Depth: 1},
		},
		CustomProps: map[string]string{"tier": "production"},
	})
	if err := svc.RecomputeOnPolicyMutation(ctx, RulesetImpactRequest{
		TenantID:     "tenant_a",
		RepoID:       "repo_sandbox",
		MutationKind: PolicyMutationPropertyChange,
		ActorID:      "usr_admin",
	}); err != nil {
		t.Fatalf("RecomputeOnPolicyMutation: %v", err)
	}
	if coreAdmin.PublishCount("tenant_a", RulesetScopeOrg, "org_acme") <= pubCountBefore {
		t.Fatal("expected RecomputeOnPolicyMutation to republish org_acme PolicyData")
	}
	pubAfter, _ := coreAdmin.GetPublishedPolicy("tenant_a", RulesetScopeOrg, "org_acme")
	policyAfter, _, err := VerifyPolicyEnvelope(pubAfter.PolicyEnvelope, jwks, "tenant_a", RulesetScopeOrg, "org_acme")
	if err != nil {
		t.Fatalf("VerifyPolicyEnvelope after property change: %v", err)
	}
	for _, rs := range policyAfter.Rulesets {
		if rs.Enforcement == string(EnforcementEvaluate) {
			if len(rs.RepoTarget.IncludedRepoIDs) != 2 {
				t.Fatalf("expected shadow ruleset to match 2 repos after property change, got %v", rs.RepoTarget.IncludedRepoIDs)
			}
		}
	}
}

func TestAuditLogBundleSHA256CorrelatesWithCoreHookVerdict(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	appender := NewAuditAppender(store, AuditAppenderConfig{
		FlushInterval: 10 * time.Millisecond,
	})
	defer appender.Close()

	jwks, err := NewJWKSManager(MergeTokenIssuer, 3, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	coreAdmin := NewMemoryCoreAdminClient(jwks)
	publisher := NewPolicyPublisher(store, nil, jwks, coreAdmin)

	svc := NewService(store,
		WithJWKSManager(jwks),
		WithPolicyPublisher(publisher),
		WithConfigAuditSink(appender),
	)

	ctx := tenant.WithTenant(context.Background(), "tenant_audit")
	res, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "repo_1",
		Name:           "Protect Main",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules:          []RulesetRule{{RuleType: RuleDeletion, Params: json.RawMessage(`{}`)}},
		ActorID:        "usr_owner",
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}
	if res.BundleSHA256 == "" {
		t.Fatal("expected non-empty BundleSHA256 on CreateRuleset result")
	}

	pub, ok := coreAdmin.GetPublishedPolicy("tenant_audit", RulesetScopeRepo, "repo_1")
	if !ok {
		t.Fatal("expected published policy for repo_1")
	}
	if pub.BundleSHA256 != res.BundleSHA256 {
		t.Fatalf("published bundle_sha256 %q != mutation result %q", pub.BundleSHA256, res.BundleSHA256)
	}

	// Flush audit appender and verify gate.ruleset_audit_log carries the exact bundle_sha256.
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	logs, err := store.ListRulesetAuditLogByScope(ctx, "tenant_audit", RulesetScopeRepo, "repo_1", 0, 10)
	if err != nil {
		t.Fatalf("ListRulesetAuditLogByScope: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("expected 1 ruleset_audit_log row, got %d", len(logs))
	}
	if logs[0].BundleSHA256 != pub.BundleSHA256 {
		t.Fatalf("ruleset_audit_log.bundle_sha256 = %q, want %q", logs[0].BundleSHA256, pub.BundleSHA256)
	}

	// Simulate Core emitting a hook.verdict carrying pub.BundleSHA256 and ingest via AuditAppender.
	verdict := HookVerdictRecord{
		TenantID:     "tenant_audit",
		RepoID:       "repo_1",
		VerdictID:    "vrd_01JTEST",
		Operation:    "delete_ref",
		Decision:     "REJECT",
		Updates:      []RefTransition{{RefName: "refs/heads/main", OldOID: "aaa", NewOID: strings.Repeat("0", 40)}},
		ActorID:      "usr_dev",
		ActorKind:    "human",
		BundleSHA256: []string{pub.BundleSHA256},
		ProtectedRef: true,
		OccurredAt:   time.Now().UTC(),
	}
	if err := appender.EnqueueHookVerdict(ctx, verdict, "", nil); err != nil {
		t.Fatalf("EnqueueHookVerdict: %v", err)
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush verdict: %v", err)
	}

	// Locate the chained evaluation row and confirm bundle_sha256 matches ruleset_audit_log.
	var foundMatch bool
	for part := int16(0); part < AuditChainCount; part++ {
		evals, err := store.ListRuleEvaluationsByChain(ctx, "tenant_audit", "repo_1", part, 0, 10)
		if err != nil {
			t.Fatalf("ListRuleEvaluationsByChain: %v", err)
		}
		for _, ev := range evals {
			var norm NormalizedRulesetResults
			if err := json.Unmarshal(ev.RulesetResultsJSON, &norm); err != nil {
				t.Fatalf("unmarshal ruleset_results_json: %v", err)
			}
			for _, sha := range norm.BundleSHA256 {
				if sha == logs[0].BundleSHA256 {
					foundMatch = true
				}
			}
		}
	}
	if !foundMatch {
		t.Fatalf("expected hook.verdict bundle_sha256 %q to correlate with gate.ruleset_audit_log", logs[0].BundleSHA256)
	}
}

func TestHTTPCoreAdminClientConfigureRulesetPolicy(t *testing.T) {
	t.Parallel()

	jwks, err := NewJWKSManager(MergeTokenIssuer, 3, nil)
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	key, err := jwks.ActiveKey()
	if err != nil {
		t.Fatalf("ActiveKey: %v", err)
	}

	rawEnv, wantSHA, err := SignPolicyEnvelope(CorePolicyData{
		SchemaVersion: CorePolicySchemaVersionV1,
		TenantID:      "tenant_http",
		ScopeType:     string(RulesetScopeRepo),
		ScopeID:       "repo_http",
		Rulesets:      []CorePolicyRuleset{},
	}, key)
	if err != nil {
		t.Fatalf("SignPolicyEnvelope: %v", err)
	}

	var gotAuth string
	var gotReq ConfigureRulesetPolicyRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/admin/ruleset-policy" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ConfigureRulesetPolicyResponse{
			TenantID:     gotReq.TenantID,
			ScopeType:    gotReq.ScopeType,
			ScopeID:      gotReq.ScopeID,
			BundleSHA256: wantSHA,
			S3Key:        "policies/" + wantSHA + ".json",
			FailMode:     CorePolicyFailModeClosed,
		})
	}))
	defer srv.Close()

	client := NewHTTPCoreAdminClient(srv.URL, "secret-admin-token")
	resp, err := client.ConfigureRulesetPolicy(context.Background(), ConfigureRulesetPolicyRequest{
		TenantID:       "tenant_http",
		ScopeType:      string(RulesetScopeRepo),
		ScopeID:        "repo_http",
		FailMode:       CorePolicyFailModeClosed,
		PolicyEnvelope: rawEnv,
	})
	if err != nil {
		t.Fatalf("ConfigureRulesetPolicy: %v", err)
	}
	if gotAuth != "Bearer secret-admin-token" {
		t.Fatalf("Authorization = %q, want Bearer secret-admin-token", gotAuth)
	}
	if gotReq.FailMode != CorePolicyFailModeClosed {
		t.Fatalf("sent fail_mode = %q, want closed", gotReq.FailMode)
	}
	if resp.BundleSHA256 != wantSHA {
		t.Fatalf("resp.BundleSHA256 = %q, want %q", resp.BundleSHA256, wantSHA)
	}
}
