package webhooks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

func TestRuleEvaluatedOptInWebhookFilteringAndPriorityHeaders(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	type hit struct {
		path     string
		event    string
		priority string
	}
	var mu sync.Mutex
	var hits []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, hit{
			path:     r.URL.Path,
			event:    r.Header.Get("X-Stravin-Event"),
			priority: r.Header.Get("X-Stravin-Priority"),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc, err := NewService(
		NewMemoryStore(),
		WithSSRFConfig(SSRFConfig{AllowPrivateNetworks: true, RequireHTTPS: false}),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Endpoint 1: wildcard "*" (must receive high/normal governance events, NOT gate.rule.evaluated).
	if _, err := svc.CreateEndpoint(ctx, CreateEndpointInput{
		RepoID: "*",
		URL:    srv.URL + "/wildcard",
		Events: []string{"*"},
	}); err != nil {
		t.Fatalf("CreateEndpoint(wildcard): %v", err)
	}
	// Endpoint 2: "gate.*" prefix wildcard (must NOT receive opt-in gate.rule.evaluated).
	if _, err := svc.CreateEndpoint(ctx, CreateEndpointInput{
		RepoID: "monorepo",
		URL:    srv.URL + "/gate-star",
		Events: []string{"gate.*"},
	}); err != nil {
		t.Fatalf("CreateEndpoint(gate.*): %v", err)
	}
	// Endpoint 3: explicitly opted into gate.rule.evaluated.
	if _, err := svc.CreateEndpoint(ctx, CreateEndpointInput{
		RepoID: "monorepo",
		URL:    srv.URL + "/opt-in",
		Events: []string{EventGateRuleEvaluated},
	}); err != nil {
		t.Fatalf("CreateEndpoint(opt-in): %v", err)
	}

	consumer := NewEventConsumer(svc, nil)

	// 1. Emit gate.rule.evaluated: ONLY /opt-in should receive it.
	evalEnv, _ := json.Marshal(events.Envelope{
		EventID:   "evt_eval_1",
		EventType: EventGateRuleEvaluated,
		TenantID:  "acme",
		RepoID:    "monorepo",
		Payload:   json.RawMessage(`{"enforced_result":"PASSED"}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme.monorepo.rule.evaluated", evalEnv); err != nil {
		t.Fatalf("HandleMessage(rule.evaluated): %v", err)
	}

	// 2. Emit high-priority gate.rule.bypassed: /wildcard and /gate-star receive with X-Stravin-Priority: high.
	bypassEnv, _ := json.Marshal(events.Envelope{
		EventID:   "evt_bypass_1",
		EventType: EventGateRuleBypassed,
		TenantID:  "acme",
		RepoID:    "monorepo",
		Payload:   json.RawMessage(`{"actor_id":"usr_admin"}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme.monorepo.rule.bypassed", bypassEnv); err != nil {
		t.Fatalf("HandleMessage(rule.bypassed): %v", err)
	}

	// 3. Emit tenant-wide gate.audit.checkpoint (RepoID=""): ONLY tenant-wide /wildcard receives it (NOT repo-scoped /gate-star).
	cpEnv, _ := json.Marshal(events.Envelope{
		EventID:   "evt_cp_1",
		EventType: EventGateAuditCheckpoint,
		TenantID:  "acme",
		RepoID:    "",
		Payload:   json.RawMessage(`{"checkpoint_id":"chk_1","merkle_root":"abcd"}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme._.audit.checkpoint", cpEnv); err != nil {
		t.Fatalf("HandleMessage(audit.checkpoint): %v", err)
	}

	// 4. Emit tenant-wide high-priority gate.audit.verification_failed: /wildcard receives with priority=high.
	vfEnv, _ := json.Marshal(events.Envelope{
		EventID:   "evt_vf_1",
		EventType: EventGateAuditVerificationFailed,
		TenantID:  "acme",
		RepoID:    "",
		Payload:   json.RawMessage(`{"failure_count":1}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme._.audit.verification_failed", vfEnv); err != nil {
		t.Fatalf("HandleMessage(audit.verification_failed): %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	count := func(path, event, prio string) int {
		n := 0
		for _, h := range hits {
			if h.path == path && h.event == event && (prio == "" || h.priority == prio) {
				n++
			}
		}
		return n
	}

	if count("/opt-in", EventGateRuleEvaluated, "normal") != 1 {
		t.Fatalf("expected /opt-in to receive 1 gate.rule.evaluated, hits=%+v", hits)
	}
	if count("/wildcard", EventGateRuleEvaluated, "") != 0 || count("/gate-star", EventGateRuleEvaluated, "") != 0 {
		t.Fatalf("wildcard endpoints must NOT receive opt-in gate.rule.evaluated, hits=%+v", hits)
	}
	if count("/wildcard", EventGateRuleBypassed, "high") != 1 || count("/gate-star", EventGateRuleBypassed, "high") != 1 {
		t.Fatalf("expected high-priority rule.bypassed on wildcard & gate-star, hits=%+v", hits)
	}
	if count("/wildcard", EventGateAuditCheckpoint, "normal") != 1 || count("/gate-star", EventGateAuditCheckpoint, "") != 0 {
		t.Fatalf("expected tenant-wide audit.checkpoint only on repo_id='*' endpoint, hits=%+v", hits)
	}
	if count("/wildcard", EventGateAuditVerificationFailed, "high") != 1 {
		t.Fatalf("expected high-priority audit.verification_failed on /wildcard, hits=%+v", hits)
	}
}

func TestMapSubjectToEventTypeGateAuditSubjects(t *testing.T) {
	cases := []struct {
		subject    string
		wantEvent  string
		wantTenant string
	}{
		{"stravin.gate.acme.monorepo.rule.evaluated", "gate.rule.evaluated", "acme"},
		{"stravin.gate.acme.monorepo.rule.bypassed", "gate.rule.bypassed", "acme"},
		{"stravin.gate.acme.monorepo.rule.exempted", "gate.rule.exempted", "acme"},
		{"stravin.gate.acme.org_1.ruleset.enforcement_downgraded", "gate.ruleset.enforcement_downgraded", "acme"},
		{"stravin.gate.acme._.audit.checkpoint", "gate.audit.checkpoint", "acme"},
		{"stravin.gate.acme.audit.checkpoint", "gate.audit.checkpoint", "acme"},
		{"stravin.gate.acme._.audit.verification_failed", "gate.audit.verification_failed", "acme"},
	}
	for _, tc := range cases {
		gotEvt, gotTenant, ok := MapSubjectToEventType(tc.subject)
		if !ok || gotEvt != tc.wantEvent || gotTenant != tc.wantTenant {
			t.Fatalf("MapSubjectToEventType(%q) = (%q, %q, %v), want (%q, %q, true)", tc.subject, gotEvt, gotTenant, ok, tc.wantEvent, tc.wantTenant)
		}
	}
}
