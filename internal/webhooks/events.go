package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

// StreamBinding describes a durable JetStream fan-out consumer for a platform product stream.
type StreamBinding struct {
	Stream        string
	FilterSubject string
	Durable       string
}

// DefaultStreamBindings lists the four platform JetStream streams consumed by stravin-webhooks.
var DefaultStreamBindings = []StreamBinding{
	{Stream: "STRAVIN_CORE", FilterSubject: "stravin.core.>", Durable: "webhooks-core-fanout"},
	{Stream: "STRAVIN_REVIEW", FilterSubject: "stravin.review.>", Durable: "webhooks-review-fanout"},
	{Stream: "STRAVIN_RUN", FilterSubject: "stravin.run.>", Durable: "webhooks-run-fanout"},
	{Stream: "STRAVIN_GATE", FilterSubject: "stravin.gate.>", Durable: "webhooks-gate-fanout"},
}

// EventConsumer consumes canonical platform JetStream envelopes and fans out webhook deliveries.
type EventConsumer struct {
	svc      *Service
	logger   *slog.Logger
	bindings []StreamBinding
}

// NewEventConsumer constructs an EventConsumer bound to DefaultStreamBindings.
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

// MapSubjectToEventType deterministically maps "stravin.<product>.<tenant>.<repo>.<event>"
// to "<product>.<event>" and extracts the subject's tenant_id.
func MapSubjectToEventType(subject string) (eventType string, subjectTenant string, ok bool) {
	parts := strings.Split(subject, ".")
	if len(parts) < 5 || parts[0] != "stravin" {
		return "", "", false
	}
	product := parts[1]
	subjectTenant = parts[2]
	eventSuffix := strings.Join(parts[4:], ".")
	return product + "." + eventSuffix, subjectTenant, true
}

// HandleMessage validates tenant_id in constant time, extracts W3C traceparent, and fans out deliveries.
func (c *EventConsumer) HandleMessage(ctx context.Context, subject string, raw []byte) error {
	var env events.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("unmarshal webhook event: %w", err)
	}
	if mappedType, subjTenant, ok := MapSubjectToEventType(subject); ok {
		if env.TenantID != "" && !tenant.Match(subjTenant, env.TenantID) {
			return fmt.Errorf("%w: subject tenant %q != envelope tenant %q", ErrTenantMismatch, subjTenant, env.TenantID)
		}
		if env.TenantID == "" {
			env.TenantID = subjTenant
		}
		if env.EventType == "" {
			env.EventType = mappedType
		}
	}
	if strings.TrimSpace(env.TenantID) == "" || strings.TrimSpace(env.EventType) == "" {
		return fmt.Errorf("%w: missing tenant_id or event_type", ErrInvalidArgument)
	}
	if env.Traceparent != "" {
		carrier := propagation.MapCarrier{"traceparent": env.Traceparent}
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}
	_, err := c.svc.FanOutEvent(ctx, env)
	return err
}

// StartJetStream binds durable consumers across STRAVIN_{CORE,REVIEW,RUN,GATE} until ctx cancels.
func (c *EventConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	var (
		wg       sync.WaitGroup
		contexts []jetstream.ConsumeContext
		mu       sync.Mutex
	)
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
			msgCtx, span := otel.Tracer("stravin-webhooks").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
			defer span.End()

			if handleErr := c.HandleMessage(msgCtx, msg.Subject(), msg.Data()); handleErr != nil {
				c.logger.ErrorContext(msgCtx, "failed to process webhook event", "subject", msg.Subject(), "err", handleErr)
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
		mu.Lock()
		contexts = append(contexts, cc)
		mu.Unlock()
		wg.Add(1)
		go func(consumeCtx jetstream.ConsumeContext) {
			defer wg.Done()
			<-ctx.Done()
			consumeCtx.Stop()
		}(cc)
	}
	<-ctx.Done()
	wg.Wait()
	_ = contexts
	return nil
}
