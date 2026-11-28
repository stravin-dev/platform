package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

func TestOrgInviteTransactionalEmail_BypassesQuietHoursDigestAndRedactsToken(t *testing.T) {
	// 23:30 UTC inside quiet hours 22:00-07:00 UTC.
	fixedNow := time.Date(2026, 11, 27, 23, 30, 0, 0, time.UTC)
	emails := &recordingEmailSender{}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// Default DenyAllAccessChecker is active (proving invite email skips repo:read RBAC).
	svc, err := NewService(
		NewMemoryStore(),
		WithAdapter(NewEmailAdapter("notify.stravin.test", emails)),
		WithClock(func() time.Time { return fixedNow }),
		WithLogger(logger),
		WithWebBaseURL("https://app.stravin.dev"),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Even if recipient has quiet hours + daily digest enabled, invite email MUST bypass both.
	ctx := tenant.WithTenant(context.Background(), "acme")
	_, err = svc.UpdatePreferences(ctx, "bob@acme.dev", Preferences{
		DefaultLevel:  NotificationLevelMute,
		DigestCadence: DigestCadenceDaily,
		QuietHours: QuietHours{
			Enabled:             true,
			StartLocal:          "22:00",
			EndLocal:            "07:00",
			Timezone:            "UTC",
			AllowSecurityAlerts: false,
		},
		Channels: map[ChannelKind]bool{
			ChannelInApp: false,
			ChannelEmail: false,
		},
	})
	if err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}

	secretToken := "strv_inv_super_secret_token_do_not_log_12345"
	payload, _ := json.Marshal(map[string]any{
		"tenant_id":        "acme",
		"org_id":           "org_123",
		"org_slug":         "orbital",
		"org_display_name": "Orbital Systems",
		"invite_id":        "inv_01",
		"email":            "bob@acme.dev",
		"role":             "maintainer",
		"invited_by":       "alice",
		"token":            secretToken,
		"expires_at":       fixedNow.Add(7 * 24 * time.Hour).Format(time.RFC3339),
	})
	rawEnv, _ := json.Marshal(events.Envelope{
		EventID:    "evt_invite_1",
		EventType:  "auth.org.invite_created",
		TenantID:   "acme",
		ActorID:    "usr_alice",
		OccurredAt: fixedNow,
		Payload:    payload,
	})

	consumer := NewEventConsumer(svc, logger)
	if err := consumer.HandleMessage(context.Background(), "stravin.auth.acme.org.invite_created", rawEnv); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	msgs := emails.messages()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 transactional invite email, got %d", len(msgs))
	}
	msg := msgs[0]
	if msg.To != "bob@acme.dev" {
		t.Fatalf("To = %q, want bob@acme.dev", msg.To)
	}
	if !strings.Contains(msg.Subject, "Orbital Systems") {
		t.Fatalf("Subject missing org name: %q", msg.Subject)
	}
	wantLink := "https://app.stravin.dev/invitations/" + secretToken
	if msg.DeepLinkURL != wantLink || !strings.Contains(msg.Body, wantLink) {
		t.Fatalf("email missing accept link %q: deepLink=%q body=%q", wantLink, msg.DeepLinkURL, msg.Body)
	}
	if !strings.Contains(msg.Body, "alice") || !strings.Contains(msg.Body, "maintainer") {
		t.Fatalf("email body missing inviter/role: %q", msg.Body)
	}

	// Raw token MUST be redacted from structured logs!
	if strings.Contains(logBuf.String(), secretToken) {
		t.Fatalf("structured logs leaked raw invitation token: %s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "[REDACTED]") {
		t.Fatalf("expected explicit token redaction marker in logs: %s", logBuf.String())
	}

	// Redelivery with same EventID MUST be deduplicated.
	if err := consumer.HandleMessage(context.Background(), "stravin.auth.acme.org.invite_created", rawEnv); err != nil {
		t.Fatalf("duplicate HandleMessage: %v", err)
	}
	if len(emails.messages()) != 1 {
		t.Fatalf("duplicate event sent duplicate email: got %d", len(emails.messages()))
	}

	// Cross-tenant spoofing MUST be rejected.
	if err := consumer.HandleMessage(context.Background(), "stravin.auth.evil.org.invite_created", rawEnv); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch, got %v", err)
	}
}
