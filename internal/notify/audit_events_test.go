package notify

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

func TestGateHighPriorityAndNormalAuditEventsRouting(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	fixedNow := time.Date(2026, 12, 6, 23, 30, 0, 0, time.UTC) // inside 22:00-07:00 quiet hours

	access := &stubAccessChecker{
		allowed: map[string]bool{
			"usr_owner": true,
		},
	}
	emails := &recordingEmailSender{}
	svc, err := NewService(
		NewMemoryStore(),
		WithAccessChecker(access),
		WithAdapter(NewEmailAdapter("notify.stravin.test", emails)),
		WithClock(func() time.Time { return fixedNow }),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Put usr_owner in quiet hours + daily digest + mute level.
	if _, err := svc.UpdatePreferences(ctx, "usr_owner", Preferences{
		DefaultLevel:  NotificationLevelMute,
		DigestCadence: DigestCadenceDaily,
		QuietHours: QuietHours{
			Enabled:             true,
			StartLocal:          "22:00",
			EndLocal:            "07:00",
			Timezone:            "UTC",
			AllowSecurityAlerts: true,
		},
		Channels: map[ChannelKind]bool{
			ChannelInApp: true,
			ChannelEmail: true,
		},
	}); err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}

	consumer := NewEventConsumer(svc, nil)

	// 1. High-priority gate.rule.bypassed must bypass mute, quiet hours, and digest -> immediate email + inbox.
	bypassRaw, _ := json.Marshal(events.Envelope{
		EventID:   "evt_bypass_1",
		EventType: "gate.rule.bypassed",
		TenantID:  "acme",
		RepoID:    "monorepo",
		Payload:   json.RawMessage(`{"candidate_principals":["usr_owner","usr_unauthorized"]}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme.monorepo.rule.bypassed", bypassRaw); err != nil {
		t.Fatalf("HandleMessage(rule.bypassed): %v", err)
	}

	// 2. High-priority tenant-wide gate.audit.verification_failed must deliver even with RepoID="_".
	verifyFailRaw, _ := json.Marshal(events.Envelope{
		EventID:   "evt_vf_1",
		EventType: "gate.audit.verification_failed",
		TenantID:  "acme",
		RepoID:    "_",
		Payload:   json.RawMessage(`{"candidate_principals":["usr_owner"]}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme._.audit.verification_failed", verifyFailRaw); err != nil {
		t.Fatalf("HandleMessage(audit.verification_failed): %v", err)
	}

	// 3. Normal-priority gate.rule.exempted must respect mute level (dropped for muted user).
	exemptRaw, _ := json.Marshal(events.Envelope{
		EventID:   "evt_exempt_1",
		EventType: "gate.rule.exempted",
		TenantID:  "acme",
		RepoID:    "monorepo",
		Payload:   json.RawMessage(`{"candidate_principals":["usr_owner"]}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme.monorepo.rule.exempted", exemptRaw); err != nil {
		t.Fatalf("HandleMessage(rule.exempted): %v", err)
	}

	// 4. High-volume gate.rule.evaluated must be ignored by stravin-notify.
	evalRaw, _ := json.Marshal(events.Envelope{
		EventID:   "evt_eval_1",
		EventType: "gate.rule.evaluated",
		TenantID:  "acme",
		RepoID:    "monorepo",
		Payload:   json.RawMessage(`{"candidate_principals":["usr_owner"]}`),
	})
	if err := consumer.HandleMessage(ctx, "stravin.gate.acme.monorepo.rule.evaluated", evalRaw); err != nil {
		t.Fatalf("HandleMessage(rule.evaluated): %v", err)
	}

	items, unread, err := svc.ListInbox(ctx, "usr_owner", InboxItemStateUnread, 10)
	if err != nil {
		t.Fatalf("ListInbox: %v", err)
	}
	if len(items) != 2 || unread != 2 {
		t.Fatalf("expected exactly 2 high-priority inbox items, got %d (unread=%d)", len(items), unread)
	}
	if got := len(emails.messages()); got != 2 {
		t.Fatalf("expected 2 immediate high-priority emails bypassing quiet hours & digest, got %d", got)
	}
	// Unauthorized user must not receive private repo bypass alert.
	unauthItems, _, _ := svc.ListInbox(ctx, "usr_unauthorized", "", 10)
	if len(unauthItems) != 0 {
		t.Fatalf("unauthorized user leaked %d inbox items", len(unauthItems))
	}
}
