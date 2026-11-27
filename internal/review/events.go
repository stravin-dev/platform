package review

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

const (
	StreamCore   = "STRAVIN_CORE"
	StreamReview = "STRAVIN_REVIEW"

	CoreRefConsumerName = "review-core-refs"
	CoreRefFilterSubj   = "stravin.core.*.*.ref.updated"

	EventPROpened       = "pr.opened"
	EventPRUpdated      = "pr.updated"
	EventPRReviewed     = "pr.reviewed"
	EventPRMerged       = "pr.merged"
	EventPRBaseRetarget = "pr.base_retargeted"
)

// CoreRefUpdatedEnvelope matches the STRAVIN_CORE ref.updated contract in core-review.md.
type CoreRefUpdatedEnvelope struct {
	EventID        string            `json:"event_id"`
	EventType      string            `json:"event_type"`
	SchemaVersion  string            `json:"schema_version"`
	OccurredAt     time.Time         `json:"occurred_at"`
	TenantID       string            `json:"tenant_id"`
	RepoID         string            `json:"repo_id"`
	Traceparent    string            `json:"traceparent,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Data           CoreRefUpdateData `json:"data"`
}

// CoreRefUpdateData holds ref advancement fields emitted by stravin-relay.
type CoreRefUpdateData struct {
	Ref          string `json:"ref"`
	OID          string `json:"oid"`
	PrevOID      string `json:"prev_oid"`
	PackID       string `json:"pack_id"`
	ULID         string `json:"ulid"`
	Epoch        uint64 `json:"epoch"`
	ActorID      string `json:"actor_id"`
	ObjectFormat string `json:"object_format"`
	IsForcePush  bool   `json:"is_force_push"`
}

// CommitPayloadFetcher optionally loads raw commit data from Core for automatic signature re-verification.
type CommitPayloadFetcher interface {
	FetchCommitForVerification(ctx context.Context, tenantID, repoID, commitOID string) (CommitVerificationInput, error)
}

// ReviewEventPublisher wraps pkg/events.Publisher to publish STRAVIN_REVIEW domain events
// with deterministic Nats-Msg-Id and W3C traceparent headers.
type ReviewEventPublisher struct {
	pub events.Publisher
}

// NewReviewEventPublisher creates a publisher targeting STRAVIN_REVIEW subjects.
func NewReviewEventPublisher(pub events.Publisher) *ReviewEventPublisher {
	return &ReviewEventPublisher{pub: pub}
}

// Publish emits an event on stravin.review.<tenant_id>.<repo_id>.<eventType>.
func (p *ReviewEventPublisher) Publish(ctx context.Context, eventType, eventID, tenantID, repoID, actorID string, payload any) error {
	if p == nil || p.pub == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", eventType, err)
	}
	subject := fmt.Sprintf("stravin.review.%s.%s.%s", tenantID, repoID, eventType)
	env := events.Envelope{
		EventID:    eventID,
		EventType:  eventType,
		TenantID:   tenantID,
		RepoID:     repoID,
		ActorID:    actorID,
		OccurredAt: time.Now().UTC(),
		Payload:    raw,
	}
	return p.pub.Publish(ctx, subject, env)
}

// CoreRefConsumer processes STRAVIN_CORE ref.updated events for stravin-review.
type CoreRefConsumer struct {
	svc    *Service
	logger *slog.Logger
}

// NewCoreRefConsumer constructs a consumer backed by svc.
func NewCoreRefConsumer(svc *Service, logger *slog.Logger) *CoreRefConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &CoreRefConsumer{svc: svc, logger: logger}
}

// HandleMessage parses, validates tenant binding, and processes a single STRAVIN_CORE ref.updated event.
func (c *CoreRefConsumer) HandleMessage(ctx context.Context, subject string, raw []byte) error {
	var env CoreRefUpdatedEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("unmarshal core ref.updated: %w", err)
	}
	if env.TenantID == "" || env.RepoID == "" || env.Data.Ref == "" || env.Data.OID == "" {
		return fmt.Errorf("%w: missing required ref.updated fields", ErrInvalidArgument)
	}

	// Verify envelope tenant_id matches subject token (stravin.core.<tenant_id>.<repo_id>.ref.updated).
	if subjTenant, ok := parseCoreSubjectTenant(subject); ok {
		if !tenant.Match(subjTenant, env.TenantID) {
			return fmt.Errorf("%w: subject tenant %q != envelope tenant %q", ErrTenantMismatch, subjTenant, env.TenantID)
		}
	}

	if env.Traceparent != "" {
		carrier := propagation.MapCarrier{"traceparent": env.Traceparent}
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}
	ctx = tenant.WithTenant(ctx, env.TenantID)

	return c.svc.HandleCoreRefUpdated(ctx, env)
}

func parseCoreSubjectTenant(subject string) (string, bool) {
	parts := strings.Split(subject, ".")
	if len(parts) >= 4 && parts[0] == "stravin" && parts[1] == "core" {
		return parts[2], true
	}
	return "", false
}

// StartJetStream binds the durable review-core-refs consumer on STRAVIN_CORE and consumes until ctx is cancelled.
func (c *CoreRefConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamCore, jetstream.ConsumerConfig{
		Durable:       CoreRefConsumerName,
		FilterSubject: CoreRefFilterSubj,
		AckPolicy:     jetstream.AckExplicitPolicy,
	})
	if err != nil {
		return fmt.Errorf("bind consumer %s: %w", CoreRefConsumerName, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		if handleErr := c.HandleMessage(ctx, msg.Subject(), msg.Data()); handleErr != nil {
			c.logger.Error("failed to process core ref.updated", "subject", msg.Subject(), "err", handleErr)
			_ = msg.Nak()
			return
		}
		_ = msg.Ack()
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", CoreRefConsumerName, err)
	}
	defer cc.Stop()

	<-ctx.Done()
	return nil
}
