package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	StreamCore   = "STRAVIN_CORE"
	StreamReview = "STRAVIN_REVIEW"
	StreamAuth   = "STRAVIN_AUTH"

	CoreRefConsumerName        = "review-core-refs"
	CoreRefFilterSubj          = "stravin.core.*.*.ref.updated"
	AuthOrgDeletedConsumerName = "review-auth-org-deleted"
	AuthOrgDeletedFilterSubj   = "stravin.auth.*.org.*"

	EventPROpened              = "pr.opened"
	EventPRUpdated             = "pr.updated"
	EventPRReviewed            = "pr.reviewed"
	EventPRMerged              = "pr.merged"
	EventPRBaseRetarget        = "pr.base_retargeted"
	EventPREligibilityChanged  = "pr.eligibility_changed"
	EventRepoPropertiesChanged = "repo.properties_changed"
	EventAuthOrgDeleted        = "auth.org.deleted"
	EventAuthOrgMoved          = "auth.org.moved"
)

// CoreRefUpdatedEnvelope matches the STRAVIN_CORE ref.updated contract in core-review.md
// and stravin-core's stravin-relay envelope format.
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
	Payload        json.RawMessage   `json:"payload,omitempty"`
}

// CoreRefUpdateData holds ref advancement fields emitted by stravin-relay.
type CoreRefUpdateData struct {
	Ref          string `json:"ref"`
	RefName      string `json:"ref_name,omitempty"`
	OID          string `json:"oid"`
	NewOID       string `json:"new_oid,omitempty"`
	PrevOID      string `json:"prev_oid"`
	OldOID       string `json:"old_oid,omitempty"`
	PackID       string `json:"pack_id"`
	ULID         string `json:"ulid"`
	Epoch        uint64 `json:"epoch"`
	ActorID      string `json:"actor_id"`
	ObjectFormat string `json:"object_format"`
	OriginRegion string `json:"origin_region,omitempty"`
	IsForcePush  bool   `json:"is_force_push"`
}

func (d *CoreRefUpdateData) normalize() {
	if d.Ref == "" && d.RefName != "" {
		d.Ref = d.RefName
	}
	if d.OID == "" && d.NewOID != "" {
		d.OID = d.NewOID
	}
	if d.PrevOID == "" && d.OldOID != "" {
		d.PrevOID = d.OldOID
	}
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
	env, err := parseCoreRefUpdatedEnvelope(subject, raw)
	if err != nil {
		return err
	}

	if env.Traceparent != "" {
		carrier := propagation.MapCarrier{"traceparent": env.Traceparent}
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}
	ctx = tenant.WithTenant(ctx, env.TenantID)

	return c.svc.HandleCoreRefUpdated(ctx, env)
}

func parseCoreRefUpdatedEnvelope(subject string, raw []byte) (CoreRefUpdatedEnvelope, error) {
	var env CoreRefUpdatedEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: unmarshal core ref.updated: %w", ErrInvalidArgument, err)
	}
	env.Data.normalize()
	if (env.Data.Ref == "" || env.Data.OID == "") && len(env.Payload) > 0 {
		var payloadData CoreRefUpdateData
		if err := json.Unmarshal(env.Payload, &payloadData); err != nil {
			return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: unmarshal core ref.updated payload: %w", ErrInvalidArgument, err)
		}
		payloadData.normalize()
		if env.Data.Ref == "" {
			env.Data.Ref = payloadData.Ref
		}
		if env.Data.OID == "" {
			env.Data.OID = payloadData.OID
		}
		if env.Data.PrevOID == "" {
			env.Data.PrevOID = payloadData.PrevOID
		}
		if env.Data.PackID == "" {
			env.Data.PackID = payloadData.PackID
		}
		if env.Data.ULID == "" {
			env.Data.ULID = payloadData.ULID
		}
		if env.Data.Epoch == 0 {
			env.Data.Epoch = payloadData.Epoch
		}
		if env.Data.ActorID == "" {
			env.Data.ActorID = payloadData.ActorID
		}
		if env.Data.ObjectFormat == "" {
			env.Data.ObjectFormat = payloadData.ObjectFormat
		}
		if env.Data.OriginRegion == "" {
			env.Data.OriginRegion = payloadData.OriginRegion
		}
		if !env.Data.IsForcePush {
			env.Data.IsForcePush = payloadData.IsForcePush
		}
	}

	// Verify or fallback tenant_id and repo_id from subject (stravin.core.<tenant_id>.<repo_id>.ref.updated).
	if subjTenant, subjRepo, ok := parseCoreSubject(subject); ok {
		if env.TenantID == "" {
			env.TenantID = subjTenant
		} else if !tenant.Match(subjTenant, env.TenantID) {
			return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: subject tenant %q != envelope tenant %q", ErrTenantMismatch, subjTenant, env.TenantID)
		}
		if env.RepoID == "" {
			env.RepoID = subjRepo
		}
	}

	if env.TenantID == "" || env.RepoID == "" || env.Data.Ref == "" || env.Data.OID == "" {
		return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: missing required ref.updated fields", ErrInvalidArgument)
	}
	return env, nil
}

func parseCoreSubject(subject string) (tenantID, repoID string, ok bool) {
	parts := strings.Split(subject, ".")
	if len(parts) >= 4 && parts[0] == "stravin" && parts[1] == "core" {
		return parts[2], parts[3], true
	}
	return "", "", false
}

func isPermanentEventError(err error) bool {
	if err == nil {
		return false
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var timeErr *time.ParseError
	return errors.Is(err, ErrInvalidArgument) ||
		errors.Is(err, ErrTenantMismatch) ||
		errors.As(err, &syntaxErr) ||
		errors.As(err, &typeErr) ||
		errors.As(err, &timeErr)
}

func (c *CoreRefConsumer) processJetStreamMsg(ctx context.Context, msg jetstream.Msg) {
	msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
	msgCtx, span := otel.Tracer("stravin-review").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()

	if handleErr := c.HandleMessage(msgCtx, msg.Subject(), msg.Data()); handleErr != nil {
		if isPermanentEventError(handleErr) {
			c.logger.ErrorContext(msgCtx, "terminating invalid core ref.updated message", "subject", msg.Subject(), "err", handleErr)
			telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "term")
			_ = msg.Term()
			return
		}
		c.logger.ErrorContext(msgCtx, "failed to process core ref.updated", "subject", msg.Subject(), "err", handleErr)
		telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "nak")
		_ = msg.NakWithDelay(events.DefaultNakDelay)
		return
	}
	telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "ack")
	_ = msg.Ack()
}

// StartJetStream binds the durable review-core-refs consumer on STRAVIN_CORE and consumes until ctx is cancelled.
func (c *CoreRefConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamCore, jetstream.ConsumerConfig{
		Durable:       CoreRefConsumerName,
		FilterSubject: CoreRefFilterSubj,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    events.DefaultConsumerMaxDeliver,
		BackOff:       events.DefaultConsumerBackOff(),
	})
	if err != nil {
		return fmt.Errorf("bind consumer %s: %w", CoreRefConsumerName, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		c.processJetStreamMsg(ctx, msg)
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", CoreRefConsumerName, err)
	}
	defer cc.Stop()

	<-ctx.Done()
	return nil
}

// OrgDeletedPayload matches the data emitted by stravin-auth on auth.org.deleted.
type OrgDeletedPayload struct {
	TenantID        string   `json:"tenant_id"`
	OrgID           string   `json:"org_id"`
	OrgSlug         string   `json:"org_slug"`
	OrgFullPath     string   `json:"org_full_path,omitempty"`
	DeletedOrgIDs   []string `json:"deleted_org_ids,omitempty"`
	DeletedOrgPaths []string `json:"deleted_org_paths,omitempty"`
	DeletedBy       string   `json:"deleted_by"`
}

// OrgMovedPayload matches the data emitted by stravin-auth on auth.org.moved.
type OrgMovedPayload struct {
	TenantID    string `json:"tenant_id"`
	OrgID       string `json:"org_id"`
	OldFullPath string `json:"old_full_path"`
	NewFullPath string `json:"new_full_path"`
}

// AuthOrgConsumer processes STRAVIN_AUTH org.deleted events to cascade repository deletion.
type AuthOrgConsumer struct {
	svc    *Service
	logger *slog.Logger
}

// NewAuthOrgConsumer constructs a STRAVIN_AUTH org-delete cascade consumer backed by svc.
func NewAuthOrgConsumer(svc *Service, logger *slog.Logger) *AuthOrgConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &AuthOrgConsumer{svc: svc, logger: logger}
}

// HandleMessage validates tenant isolation and cascades repository deletion on auth.org.deleted.
func (c *AuthOrgConsumer) HandleMessage(ctx context.Context, subject string, raw []byte) error {
	var env events.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("unmarshal auth event: %w", err)
	}
	if subjTenant, ok := parseAuthSubjectTenant(subject); ok {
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
	if env.EventType == EventAuthOrgMoved {
		var payload OrgMovedPayload
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return fmt.Errorf("unmarshal auth.org.moved payload: %w", err)
		}
		if payload.TenantID != "" && env.TenantID != "" && !tenant.Match(env.TenantID, payload.TenantID) {
			return fmt.Errorf("%w: envelope tenant %q != payload tenant %q", ErrTenantMismatch, env.TenantID, payload.TenantID)
		}
		tid := env.TenantID
		if tid == "" {
			tid = payload.TenantID
		}
		if tid == "" || strings.TrimSpace(payload.OldFullPath) == "" || strings.TrimSpace(payload.NewFullPath) == "" {
			return fmt.Errorf("%w: missing tenant_id, old_full_path, or new_full_path in auth.org.moved", ErrInvalidArgument)
		}
		ctx = tenant.WithTenant(ctx, tid)
		movedCount, err := c.svc.MoveOrgRepos(ctx, tid, payload.OldFullPath, payload.NewFullPath)
		if err != nil {
			return err
		}
		c.logger.Info("republished moved org repository routes", "tenant_id", tid, "old_full_path", payload.OldFullPath, "new_full_path", payload.NewFullPath, "moved_count", movedCount)
		return nil
	}
	if env.EventType != EventAuthOrgDeleted {
		return nil
	}

	var payload OrgDeletedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return fmt.Errorf("unmarshal auth.org.deleted payload: %w", err)
	}
	if payload.TenantID != "" && env.TenantID != "" && !tenant.Match(env.TenantID, payload.TenantID) {
		return fmt.Errorf("%w: envelope tenant %q != payload tenant %q", ErrTenantMismatch, env.TenantID, payload.TenantID)
	}
	tid := env.TenantID
	if tid == "" {
		tid = payload.TenantID
	}
	paths := payload.DeletedOrgPaths
	if len(paths) == 0 {
		if p := strings.TrimSpace(payload.OrgFullPath); p != "" {
			paths = []string{p}
		} else if s := strings.TrimSpace(payload.OrgSlug); s != "" {
			paths = []string{s}
		}
	}
	if tid == "" || len(paths) == 0 {
		return fmt.Errorf("%w: missing tenant_id or org_slug in auth.org.deleted", ErrInvalidArgument)
	}
	ctx = tenant.WithTenant(ctx, tid)
	totalDeleted := 0
	for _, orgPath := range paths {
		deleted, err := c.svc.CascadeDeleteOrgRepos(ctx, tid, orgPath)
		if err != nil {
			return err
		}
		totalDeleted += deleted
	}
	c.logger.Info("cascaded org repository deletion", "tenant_id", tid, "org_paths", paths, "deleted_count", totalDeleted)
	return nil
}

func parseAuthSubjectTenant(subject string) (string, bool) {
	parts := strings.Split(subject, ".")
	if len(parts) >= 4 && parts[0] == "stravin" && parts[1] == "auth" {
		return parts[2], true
	}
	return "", false
}

// StartJetStream binds the durable review-auth-org-deleted consumer on STRAVIN_AUTH until ctx is cancelled.
func (c *AuthOrgConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	if err := events.EnsureStream(ctx, js, StreamAuth, []string{"stravin.auth.>"}); err != nil {
		return err
	}
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamAuth, jetstream.ConsumerConfig{
		Durable:       AuthOrgDeletedConsumerName,
		FilterSubject: AuthOrgDeletedFilterSubj,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    events.DefaultConsumerMaxDeliver,
		BackOff:       events.DefaultConsumerBackOff(),
	})
	if err != nil {
		return fmt.Errorf("bind consumer %s: %w", AuthOrgDeletedConsumerName, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
		msgCtx, span := otel.Tracer("stravin-review").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
		defer span.End()

		if handleErr := c.HandleMessage(msgCtx, msg.Subject(), msg.Data()); handleErr != nil {
			if isPermanentEventError(handleErr) {
				c.logger.ErrorContext(msgCtx, "terminating invalid auth.org.deleted message", "subject", msg.Subject(), "err", handleErr)
				telemetry.RecordEventConsumed(msgCtx, StreamAuth, msg.Subject(), "term")
				_ = msg.Term()
				return
			}
			c.logger.ErrorContext(msgCtx, "failed to process auth.org.deleted", "subject", msg.Subject(), "err", handleErr)
			telemetry.RecordEventConsumed(msgCtx, StreamAuth, msg.Subject(), "nak")
			_ = msg.NakWithDelay(events.DefaultNakDelay)
			return
		}
		telemetry.RecordEventConsumed(msgCtx, StreamAuth, msg.Subject(), "ack")
		_ = msg.Ack()
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", AuthOrgDeletedConsumerName, err)
	}
	defer cc.Stop()

	<-ctx.Done()
	return nil
}
