package gate

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestCoreVerdictConsumer_UnwrapsRelayEnvelopeAndBackwardsCompat(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	appender := NewAuditAppender(store, AuditAppenderConfig{
		LeaseOwner:    "test-consumer-1",
		MaxBatchSize:  8,
		FlushInterval: 10 * time.Millisecond,
	})
	defer appender.Close()

	consumer := NewCoreVerdictConsumer(appender, nil, nil)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// 1. ADR-0001 stravin-relay envelope wrapping HookVerdictRecord in "data".
	inner := HookVerdictRecord{
		TenantID:     "acme",
		OrgID:        "org_acme",
		RepoID:       "monorepo",
		VerdictID:    "ver_env_001",
		Operation:    "receive_pack",
		Decision:     "ALLOW",
		ActorID:      "usr_ops",
		ActorKind:    "human",
		ProtectedRef: true,
		Updates: []RefTransition{
			{RefName: "refs/heads/main", OldOID: "1111", NewOID: "2222"},
		},
		RuleOutcomes: []AuditRuleOutcome{
			{
				RulesetID:     "rs_main",
				RuleID:        "rule_non_ff",
				RuleType:      string(RuleNonFastForward),
				Result:        string(RuleResultBypassed),
				BypassActorID: "usr_ops",
				BypassMode:    string(BypassModeAlways),
				BypassReason:  "Emergency hotfix push bypass for SEV-1",
			},
		},
		OccurredAt: now,
	}
	envelopeBytes, err := json.Marshal(map[string]any{
		"event_id":       "evt_relay_001",
		"event_type":     "hook.verdict",
		"schema_version": "1",
		"occurred_at":    now,
		"tenant_id":      "acme",
		"repo_id":        "monorepo",
		"data":           inner,
	})
	if err != nil {
		t.Fatalf("marshal relay envelope: %v", err)
	}

	var envAck, envNak atomic.Bool
	if err := consumer.HandleMessage(
		ctx,
		"stravin.core.acme.monorepo.hook.verdict",
		envelopeBytes,
		func() { envAck.Store(true) },
		func() { envNak.Store(true) },
	); err != nil {
		t.Fatalf("HandleMessage(envelope): %v", err)
	}

	// 2. ADR-0001 envelope where tenant_id/repo_id live on the outer envelope and are omitted inside data.
	envFallbackBytes, err := json.Marshal(map[string]any{
		"event_id":   "evt_relay_002",
		"event_type": "hook.verdict",
		"tenant_id":  "acme",
		"repo_id":    "monorepo",
		"data": map[string]any{
			"verdict_id":    "ver_env_002",
			"operation":     "receive_pack",
			"decision":      "REJECT",
			"actor_id":      "usr_dev",
			"actor_kind":    "human",
			"protected_ref": true,
			"updates":       []map[string]string{{"ref_name": "refs/heads/main", "old_oid": "2222", "new_oid": "3333"}},
			"occurred_at":   now,
		},
	})
	if err != nil {
		t.Fatalf("marshal fallback envelope: %v", err)
	}
	var fallbackAck, fallbackNak atomic.Bool
	if err := consumer.HandleMessage(
		ctx,
		"stravin.core.acme.monorepo.hook.verdict",
		envFallbackBytes,
		func() { fallbackAck.Store(true) },
		func() { fallbackNak.Store(true) },
	); err != nil {
		t.Fatalf("HandleMessage(envelope fallback): %v", err)
	}

	// 3. Direct HookVerdictRecord payload (backwards compatibility).
	direct := HookVerdictRecord{
		TenantID:     "acme",
		OrgID:        "org_acme",
		RepoID:       "monorepo",
		VerdictID:    "ver_direct_003",
		Operation:    "delete_ref",
		Decision:     "REJECT",
		ActorID:      "usr_dev",
		ActorKind:    "human",
		ProtectedRef: true,
		Updates: []RefTransition{
			{RefName: "refs/heads/main", OldOID: "3333", NewOID: "0000"},
		},
		OccurredAt: now,
	}
	directBytes, err := json.Marshal(direct)
	if err != nil {
		t.Fatalf("marshal direct record: %v", err)
	}
	var directAck, directNak atomic.Bool
	if err := consumer.HandleMessage(
		ctx,
		"stravin.core.acme.monorepo.hook.verdict",
		directBytes,
		func() { directAck.Store(true) },
		func() { directNak.Store(true) },
	); err != nil {
		t.Fatalf("HandleMessage(direct): %v", err)
	}

	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	if !envAck.Load() || envNak.Load() {
		t.Fatalf("envelope message ack=%v nak=%v, want ack=true nak=false", envAck.Load(), envNak.Load())
	}
	if !fallbackAck.Load() || fallbackNak.Load() {
		t.Fatalf("fallback envelope message ack=%v nak=%v, want ack=true nak=false", fallbackAck.Load(), fallbackNak.Load())
	}
	if !directAck.Load() || directNak.Load() {
		t.Fatalf("direct message ack=%v nak=%v, want ack=true nak=false", directAck.Load(), directNak.Load())
	}

	// Verify all three records were persisted into the audit chain.
	found := make(map[string]*RuleEvaluationRecord)
	for p := int16(0); p < AuditChainCount; p++ {
		rows, err := store.ListRuleEvaluationsByChain(ctx, "acme", "monorepo", p, 0, 100)
		if err != nil {
			t.Fatalf("ListRuleEvaluationsByChain(%d): %v", p, err)
		}
		for _, r := range rows {
			found[r.DecisionID] = r
		}
	}
	if len(found) != 3 {
		t.Fatalf("persisted evaluation count = %d, want 3 (got keys=%v)", len(found), found)
	}
	if rec := found["ver_env_001"]; rec == nil || !rec.BypassUsed || rec.EnforcedResult != AuditEnforcedBypassed {
		t.Fatalf("ver_env_001 record = %+v, want BYPASSED with BypassUsed=true", rec)
	}
	if rec := found["ver_env_002"]; rec == nil || rec.EnforcedResult != AuditEnforcedFailed {
		t.Fatalf("ver_env_002 record = %+v, want FAILED", rec)
	}
	if rec := found["ver_direct_003"]; rec == nil || rec.EnforcedResult != AuditEnforcedFailed {
		t.Fatalf("ver_direct_003 record = %+v, want FAILED", rec)
	}
}

func TestCoreVerdictConsumer_RejectsEnvelopeTenantMismatchAndMalformedData(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	appender := NewAuditAppender(store, AuditAppenderConfig{
		LeaseOwner:    "test-consumer-2",
		MaxBatchSize:  4,
		FlushInterval: 10 * time.Millisecond,
	})
	defer appender.Close()

	consumer := NewCoreVerdictConsumer(appender, nil, nil)
	ctx := context.Background()

	// Envelope tenant_id != inner data tenant_id -> must fail closed with ErrTenantMismatch and NAK.
	mismatchBytes, _ := json.Marshal(map[string]any{
		"tenant_id": "acme",
		"repo_id":   "monorepo",
		"data": map[string]any{
			"tenant_id":  "evil-tenant",
			"repo_id":    "monorepo",
			"verdict_id": "ver_bad_tenant",
		},
	})
	var acked, naked atomic.Bool
	err := consumer.HandleMessage(
		ctx,
		"stravin.core.acme.monorepo.hook.verdict",
		mismatchBytes,
		func() { acked.Store(true) },
		func() { naked.Store(true) },
	)
	if !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch, got %v", err)
	}
	if acked.Load() || !naked.Load() {
		t.Fatalf("mismatch ack=%v nak=%v, want ack=false nak=true", acked.Load(), naked.Load())
	}

	// Malformed JSON inside "data" -> must error and NAK.
	var badAck, badNak atomic.Bool
	err = consumer.HandleMessage(
		ctx,
		"stravin.core.acme.monorepo.hook.verdict",
		[]byte(`{"tenant_id":"acme","repo_id":"monorepo","data":"not-an-object"}`),
		func() { badAck.Store(true) },
		func() { badNak.Store(true) },
	)
	if err == nil {
		t.Fatalf("expected error for malformed data payload")
	}
	if badAck.Load() || !badNak.Load() {
		t.Fatalf("malformed data ack=%v nak=%v, want ack=false nak=true", badAck.Load(), badNak.Load())
	}
}
