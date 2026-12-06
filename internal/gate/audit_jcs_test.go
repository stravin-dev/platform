package gate

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestCanonicalizeJSON_RFC8785(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "sorts object keys and strips whitespace",
			in:   `{ "b": 2, "a": 1, "nested": { "z": true, "a": null } }`,
			want: `{"a":1,"b":2,"nested":{"a":null,"z":true}}`,
		},
		{
			name: "preserves HTML characters without escaping",
			in:   `{"expr":"a < b && c > d"}`,
			want: `{"expr":"a < b && c > d"}`,
		},
		{
			name: "normalizes negative zero and floats",
			in:   `{"nz":-0.0,"int":42,"arr":[1,2.5,0]}`,
			want: `{"arr":[1,2.5,0],"int":42,"nz":0}`,
		},
		{
			name: "escapes control chars per RFC 8785",
			in:   "{\"s\":\"line1\\nline2\\t\\u0001\"}",
			want: `{"s":"line1\nline2\t\u0001"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CanonicalizeJSON([]byte(tc.in))
			if err != nil {
				t.Fatalf("CanonicalizeJSON error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("CanonicalizeJSON = %s, want %s", string(got), tc.want)
			}
		})
	}
}

func TestChainPartitionForEventID_RangeAndDistribution(t *testing.T) {
	t.Parallel()

	counts := make([]int, AuditChainCount)
	for i := 0; i < 1600; i++ {
		p := ChainPartitionForEventID("ev_01JE" + string(rune('a'+(i%26))) + "_" + json.Number(string(rune('0'+(i%10)))).String() + "_" + time.Unix(int64(i), 0).UTC().Format(time.RFC3339))
		if p < 0 || p >= AuditChainCount {
			t.Fatalf("partition out of range: %d", p)
		}
		counts[p]++
	}
	for p, c := range counts {
		if c == 0 {
			t.Fatalf("partition %d received 0 events across 1600 IDs", p)
		}
	}
}

func TestLinkAndVerifyRuleEvaluationChain_TamperDetectionAndJSONBReorder(t *testing.T) {
	t.Parallel()

	tenantID := "acme"
	repoID := "repo_1"
	part := ChainPartitionForEventID("ev_1")
	chainID := EvalChainID(repoID, part)
	genesis := ComputeGenesisHash(tenantID, chainID)
	now := time.Now().UTC().Truncate(time.Microsecond)

	head := &AuditChainHead{
		TenantID:       tenantID,
		ID:             chainID,
		TableName:      AuditTableRuleEvaluations,
		ScopeType:      RulesetScopeRepo,
		ScopeID:        repoID,
		ChainPartition: part,
		HashAlg:        AuditHashAlgSHA256,
		HeadSeq:        0,
		HeadHash:       genesis,
	}

	rawResults := json.RawMessage(`{"rule_outcomes":[{"result":"PASS","rule_id":"rr_1"}],"rulesets":[{"enforcement":"active","policy_version":2,"ruleset_id":"rs_1"}]}`)
	candidates := []*RuleEvaluationRecord{
		{
			TenantID:           tenantID,
			ID:                 "ev_1",
			OrgID:              "org_1",
			RepoID:             repoID,
			TargetCategory:     RulesetCategoryBranch,
			TargetRef:          "refs/heads/main",
			EventKind:          AuditEventPRMerge,
			DecisionID:         "dec_1",
			Source:             AuditSourceGate,
			ActorID:            "usr_1",
			ActorKind:          AuditActorHuman,
			EnforcedResult:     AuditEnforcedPassed,
			ShadowResult:       ShadowResultNone,
			RulesetResultsJSON: rawResults,
			ChainPartition:     part,
			OccurredAt:         now,
		},
		{
			TenantID:           tenantID,
			ID:                 "ev_2",
			OrgID:              "org_1",
			RepoID:             repoID,
			TargetCategory:     RulesetCategoryBranch,
			TargetRef:          "refs/heads/main",
			EventKind:          AuditEventPushRejected,
			DecisionID:         "ver_2",
			Source:             AuditSourceCore,
			ActorID:            "usr_2",
			ActorKind:          AuditActorAgent,
			EnforcedResult:     AuditEnforcedFailed,
			ShadowResult:       ShadowResultEvaluateFailed,
			RulesetResultsJSON: json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
			ChainPartition:     part,
			OccurredAt:         now.Add(time.Second),
		},
	}

	linked, err := LinkRuleEvaluationBatch(head, candidates)
	if err != nil {
		t.Fatalf("LinkRuleEvaluationBatch: %v", err)
	}
	if err := VerifyRuleEvaluationChain(tenantID, repoID, part, linked); err != nil {
		t.Fatalf("VerifyRuleEvaluationChain failed on valid chain: %v", err)
	}

	// Simulate Postgres JSONB key reordering on read-back: verification MUST still succeed.
	reordered := *linked[0]
	reordered.RulesetResultsJSON = json.RawMessage(`{"rulesets":[{"ruleset_id":"rs_1","policy_version":2,"enforcement":"active"}],"rule_outcomes":[{"rule_id":"rr_1","result":"PASS"}]}`)
	if err := VerifyRuleEvaluationChain(tenantID, repoID, part, []*RuleEvaluationRecord{&reordered, linked[1]}); err != nil {
		t.Fatalf("VerifyRuleEvaluationChain failed after JSONB key reorder: %v", err)
	}

	// Tamper with a single field -> verification MUST fail with ErrAuditChainIntegrity.
	tampered := *linked[1]
	tampered.EnforcedResult = AuditEnforcedPassed
	if err := VerifyRuleEvaluationChain(tenantID, repoID, part, []*RuleEvaluationRecord{linked[0], &tampered}); !errors.Is(err, ErrAuditChainIntegrity) {
		t.Fatalf("expected ErrAuditChainIntegrity on tampered row, got: %v", err)
	}
}

func TestMonthlyPartitionDDL(t *testing.T) {
	t.Parallel()

	ddl, err := MonthlyPartitionDDL(AuditTableRuleEvaluations, time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("MonthlyPartitionDDL: %v", err)
	}
	want := "CREATE TABLE IF NOT EXISTS gate.rule_evaluations_y2026m12 PARTITION OF gate.rule_evaluations FOR VALUES FROM ('2026-12-01T00:00:00Z') TO ('2027-01-01T00:00:00Z');"
	if ddl != want {
		t.Fatalf("DDL = %q, want %q", ddl, want)
	}
}
