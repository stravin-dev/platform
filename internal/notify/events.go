package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

// StreamBinding describes an independent durable JetStream consumer for stravin-notify.
type StreamBinding struct {
	Stream        string
	FilterSubject string
	Durable       string
}

// DefaultStreamBindings binds stravin-notify independently of stravin-webhooks across all 5 streams.
var DefaultStreamBindings = []StreamBinding{
	{Stream: "STRAVIN_CORE", FilterSubject: "stravin.core.>", Durable: "notify-core-fanout"},
	{Stream: "STRAVIN_REVIEW", FilterSubject: "stravin.review.>", Durable: "notify-review-fanout"},
	{Stream: "STRAVIN_RUN", FilterSubject: "stravin.run.>", Durable: "notify-run-fanout"},
	{Stream: "STRAVIN_GATE", FilterSubject: "stravin.gate.>", Durable: "notify-gate-fanout"},
	{Stream: "STRAVIN_AUTH", FilterSubject: "stravin.auth.>", Durable: "notify-auth-fanout"},
}

// EventConsumer consumes platform JetStream events and translates them into human notifications.
type EventConsumer struct {
	svc      *Service
	logger   *slog.Logger
	bindings []StreamBinding
}

// NewEventConsumer constructs an EventConsumer backed by svc.
func NewEventConsumer(svc *Service, logger *slog.Logger) *EventConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &EventConsumer{
		svc:      svc,
		logger:   logger,
		bindings: DefaultStreamBindings,
	}
}

type eventPayloadFields struct {
	Title               string   `json:"title"`
	BodySnippet         string   `json:"body_snippet"`
	DeepLinkURL         string   `json:"deep_link_url"`
	ThreadKey           string   `json:"thread_key"`
	CandidatePrincipals []string `json:"candidate_principals"`
	MentionedPrincipals []string `json:"mentioned_principals"`
	PrincipalID         string   `json:"principal_id"`
}

type orgInvitePayloadFields struct {
	TenantID       string `json:"tenant_id"`
	OrgID          string `json:"org_id"`
	OrgSlug        string `json:"org_slug"`
	OrgDisplayName string `json:"org_display_name"`
	InviteID       string `json:"invite_id"`
	Email          string `json:"email"`
	Role           string `json:"role"`
	InvitedBy      string `json:"invited_by"`
	Token          string `json:"token"`
	ExpiresAt      string `json:"expires_at"`
}

// HandleMessage validates tenant_id in constant time, parses notification targets, and processes the event.
func (c *EventConsumer) HandleMessage(ctx context.Context, subject string, raw []byte) error {
	var env events.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("unmarshal notify event: %w", err)
	}
	if subjTenant, ok := parseSubjectTenant(subject); ok {
		if env.TenantID != "" && !tenant.Match(subjTenant, env.TenantID) {
			return fmt.Errorf("%w: subject tenant %q != envelope tenant %q", ErrTenantMismatch, subjTenant, env.TenantID)
		}
		if env.TenantID == "" {
			env.TenantID = subjTenant
		}
	}
	if env.Traceparent != "" {
		carrier := propagation.MapCarrier{"traceparent": env.Traceparent}
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}

	if env.EventType == "auth.org.invite_created" {
		var inv orgInvitePayloadFields
		if err := json.Unmarshal(env.Payload, &inv); err != nil {
			return fmt.Errorf("unmarshal org invite payload: %w", err)
		}
		if inv.TenantID != "" && !tenant.Match(env.TenantID, inv.TenantID) {
			return fmt.Errorf("%w: envelope tenant %q != payload tenant %q", ErrTenantMismatch, env.TenantID, inv.TenantID)
		}
		var expiresAt time.Time
		if strings.TrimSpace(inv.ExpiresAt) != "" {
			parsed, err := time.Parse(time.RFC3339, inv.ExpiresAt)
			if err != nil {
				return fmt.Errorf("parse invite expires_at: %w", err)
			}
			expiresAt = parsed
		}
		return c.svc.ProcessOrgInviteEvent(ctx, OrgInviteEvent{
			EventID:        env.EventID,
			TenantID:       env.TenantID,
			OrgID:          inv.OrgID,
			OrgSlug:        inv.OrgSlug,
			OrgDisplayName: inv.OrgDisplayName,
			InviteID:       inv.InviteID,
			Email:          inv.Email,
			Role:           inv.Role,
			InvitedBy:      inv.InvitedBy,
			Token:          inv.Token,
			ExpiresAt:      expiresAt,
			OccurredAt:     env.OccurredAt,
		})
	}

	// High-volume routine rule.evaluated events are machine-audit only (opt-in webhooks), not human inbox noise.
	if env.EventType == "gate.rule.evaluated" {
		return nil
	}

	var fields eventPayloadFields
	if len(env.Payload) > 0 {
		_ = json.Unmarshal(env.Payload, &fields)
	}

	repoID := strings.TrimSpace(env.RepoID)
	if repoID == "_" {
		repoID = ""
	}
	threadKey := fields.ThreadKey
	if threadKey == "" {
		threadKey = fmt.Sprintf("%s:%s:%s", env.TenantID, repoID, env.EventID)
	}
	title := fields.Title
	if title == "" {
		title = defaultTitleForEvent(env.EventType, repoID)
	}

	_, err := c.svc.ProcessEvent(ctx, NotificationEvent{
		EventID:             env.EventID,
		TenantID:            env.TenantID,
		RepoID:              repoID,
		ThreadKey:           threadKey,
		TriggerType:         env.EventType,
		Title:               title,
		BodySnippet:         fields.BodySnippet,
		DeepLinkURL:         fields.DeepLinkURL,
		CandidatePrincipals: fields.CandidatePrincipals,
		MentionedPrincipals: fields.MentionedPrincipals,
		RevokedPrincipalID:  fields.PrincipalID,
		OccurredAt:          env.OccurredAt,
	})
	return err
}

func defaultTitleForEvent(eventType, repoID string) string {
	switch eventType {
	case "gate.rule.bypassed":
		return fmt.Sprintf("Ruleset bypassed in %s", repoID)
	case "gate.rule.exempted":
		return fmt.Sprintf("Ruleset exemption applied in %s", repoID)
	case "gate.ruleset.enforcement_downgraded":
		if repoID != "" {
			return fmt.Sprintf("Ruleset enforcement downgraded on %s", repoID)
		}
		return "Ruleset enforcement downgraded"
	case "gate.audit.verification_failed":
		return "Audit hash-chain verification failed"
	case "gate.audit.checkpoint":
		return "Audit Merkle checkpoint anchored"
	default:
		return fmt.Sprintf("Event %s in %s", eventType, repoID)
	}
}

func parseSubjectTenant(subject string) (string, bool) {
	parts := strings.Split(subject, ".")
	if len(parts) >= 4 && parts[0] == "stravin" {
		return parts[2], true
	}
	return "", false
}

// StartJetStream binds durable consumers across all five platform streams until ctx cancels.
func (c *EventConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	var wg sync.WaitGroup
	for _, b := range c.bindings {
		cons, err := js.CreateOrUpdateConsumer(ctx, b.Stream, jetstream.ConsumerConfig{
			Durable:       b.Durable,
			FilterSubject: b.FilterSubject,
			AckPolicy:     jetstream.AckExplicitPolicy,
		})
		if err != nil {
			c.logger.Warn("skipping unavailable JetStream stream", "stream", b.Stream, "err", err)
			continue
		}
		streamName := b.Stream
		cc, err := cons.Consume(func(msg jetstream.Msg) {
			msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
			msgCtx, span := otel.Tracer("stravin-notify").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
			defer span.End()

			if handleErr := c.HandleMessage(msgCtx, msg.Subject(), msg.Data()); handleErr != nil {
				c.logger.ErrorContext(msgCtx, "failed to process notify event", "subject", msg.Subject(), "err", handleErr)
				telemetry.RecordEventConsumed(msgCtx, streamName, msg.Subject(), "nak")
				_ = msg.Nak()
				return
			}
			telemetry.RecordEventConsumed(msgCtx, streamName, msg.Subject(), "ack")
			_ = msg.Ack()
		})
		if err != nil {
			c.logger.Warn("failed to consume JetStream stream", "stream", b.Stream, "err", err)
			continue
		}
		wg.Add(1)
		go func(consumeCtx jetstream.ConsumeContext) {
			defer wg.Done()
			<-ctx.Done()
			consumeCtx.Stop()
		}(cc)
	}
	<-ctx.Done()
	wg.Wait()
	return nil
}
