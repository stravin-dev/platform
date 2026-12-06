package gate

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
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	StreamGate = "STRAVIN_GATE"
	StreamRun  = "STRAVIN_RUN"

	RunVerdictConsumerName = "gate-run-verdicts"
	RunVerdictFilterSubj   = "stravin.run.*.*.gate_check.completed"

	EventEntryEnqueued = "gate.entry.enqueued"
	EventBatchUpdated  = "gate.batch.updated"
	EventEntryMerged   = "gate.entry.merged"
	EventEntryEvicted  = "gate.entry.evicted"

	// Compliance audit & ruleset governance events (ADR-0007 §4.2, §4.3, §4.6 / platform#438).
	EventRuleEvaluated                = "gate.rule.evaluated"
	EventRuleBypassed                 = "gate.rule.bypassed"
	EventRuleExempted                 = "gate.rule.exempted"
	EventRulesetEnforcementDowngraded = "gate.ruleset.enforcement_downgraded"
	EventAuditVerificationFailed      = "gate.audit.verification_failed"
	EventAuditCheckpoint              = "gate.audit.checkpoint"
)

// GateEventPublisher publishes STRAVIN_GATE domain events via pkg/events.Publisher
// with deterministic Nats-Msg-Id deduplication and W3C traceparent propagation.
type GateEventPublisher struct {
	pub events.Publisher
}

// NewGateEventPublisher wraps pub for STRAVIN_GATE subjects.
func NewGateEventPublisher(pub events.Publisher) *GateEventPublisher {
	return &GateEventPublisher{pub: pub}
}

// Publish emits an envelope on stravin.gate.<tenant_id>.<scope_or_repo>.<suffix>.
// When repoID is empty (tenant-wide audit events), "_" is used as the NATS subject token.
func (p *GateEventPublisher) Publish(ctx context.Context, eventType, eventID, tenantID, repoID, actorID string, payload any) error {
	if p == nil || p.pub == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", eventType, err)
	}
	suffix := strings.TrimPrefix(eventType, "gate.")
	subjectScope := strings.TrimSpace(repoID)
	if subjectScope == "" {
		subjectScope = "_"
	}
	subject := fmt.Sprintf("stravin.gate.%s.%s.%s", tenantID, subjectScope, suffix)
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

// RunVerdictEnvelope matches the STRAVIN_RUN verdict event contract (run-gate.md §5.1).
type RunVerdictEnvelope struct {
	EventID     string         `json:"event_id"`
	EventType   string         `json:"event_type"`
	TenantID    string         `json:"tenant_id"`
	RepoID      string         `json:"repo_id"`
	Traceparent string         `json:"traceparent,omitempty"`
	OccurredAt  time.Time      `json:"occurred_at"`
	Data        RunVerdictData `json:"data"`
}

// RunVerdictData carries a check verdict emitted by stravin-run.
type RunVerdictData struct {
	QueueEntryID      string            `json:"queue_entry_id"`
	BatchRunID        string            `json:"batch_run_id"`
	CommitOID         string            `json:"commit_oid"`
	TreeOID           string            `json:"tree_oid"`
	PolicyVersion     string            `json:"policy_version"`
	AppID             string            `json:"app_id"`
	Source            string            `json:"source"`
	RunnerPool        string            `json:"runner_pool"`
	CheckName         string            `json:"check_name"`
	Conclusion        VerdictConclusion `json:"conclusion"`
	ReusedFromTreeOID bool              `json:"reused_from_tree_oid"`
	ChecksStateRev    int64             `json:"checks_state_rev,omitempty"`
}

// RunVerdictConsumer processes STRAVIN_RUN verdict events into stravin-gate.
type RunVerdictConsumer struct {
	svc    *Service
	logger *slog.Logger
}

// NewRunVerdictConsumer creates a consumer backed by svc.
func NewRunVerdictConsumer(svc *Service, logger *slog.Logger) *RunVerdictConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &RunVerdictConsumer{svc: svc, logger: logger}
}

// HandleMessage validates subject-vs-envelope tenant_id in constant time and records the verdict.
func (c *RunVerdictConsumer) HandleMessage(ctx context.Context, subject string, raw []byte) error {
	var env RunVerdictEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("unmarshal run verdict: %w", err)
	}
	if env.TenantID == "" || env.RepoID == "" {
		return fmt.Errorf("%w: missing required verdict envelope fields", ErrInvalidArgument)
	}
	if subjTenant, ok := parseRunSubjectTenant(subject); ok {
		if !tenant.Match(subjTenant, env.TenantID) {
			return fmt.Errorf("%w: subject tenant %q != envelope tenant %q", ErrTenantMismatch, subjTenant, env.TenantID)
		}
	}
	if env.Traceparent != "" {
		carrier := propagation.MapCarrier{"traceparent": env.Traceparent}
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}
	ctx = tenant.WithTenant(ctx, env.TenantID)

	// Always bump Valkey checks_state_rev pointer so warm /v1/policies/evaluate cache entries invalidate immediately.
	if env.Data.CommitOID != "" {
		c.svc.OnChecksStateChanged(ctx, env.TenantID, env.RepoID, env.Data.CommitOID, env.Data.ChecksStateRev, nil)
	}
	if env.Data.QueueEntryID == "" {
		if env.EventType == "run.checks_state.changed" {
			return nil
		}
		return fmt.Errorf("%w: missing required verdict envelope fields", ErrInvalidArgument)
	}

	source := env.Data.Source
	if source == "" {
		source = RunSourceID
	}
	_, err := c.svc.RecordVerdict(ctx, RecordVerdictInput{
		RepoID:            env.RepoID,
		QueueEntryID:      env.Data.QueueEntryID,
		BatchRunID:        env.Data.BatchRunID,
		CommitOID:         env.Data.CommitOID,
		TreeOID:           env.Data.TreeOID,
		PolicyVersion:     env.Data.PolicyVersion,
		AppID:             env.Data.AppID,
		Source:            source,
		RunnerPool:        env.Data.RunnerPool,
		CheckName:         env.Data.CheckName,
		Conclusion:        env.Data.Conclusion,
		ReusedFromTreeOID: env.Data.ReusedFromTreeOID,
	})
	return err
}

func parseRunSubjectTenant(subject string) (string, bool) {
	parts := strings.Split(subject, ".")
	if len(parts) >= 4 && parts[0] == "stravin" && parts[1] == "run" {
		return parts[2], true
	}
	return "", false
}

// StartJetStream binds the durable gate-run-verdicts consumer on STRAVIN_RUN until ctx cancels.
func (c *RunVerdictConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamRun, jetstream.ConsumerConfig{
		Durable:       RunVerdictConsumerName,
		FilterSubject: RunVerdictFilterSubj,
		AckPolicy:     jetstream.AckExplicitPolicy,
	})
	if err != nil {
		return fmt.Errorf("bind consumer %s: %w", RunVerdictConsumerName, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
		msgCtx, span := otel.Tracer("stravin-gate").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
		defer span.End()

		if handleErr := c.HandleMessage(msgCtx, msg.Subject(), msg.Data()); handleErr != nil {
			c.logger.ErrorContext(msgCtx, "failed to process run verdict event", "subject", msg.Subject(), "err", handleErr)
			telemetry.RecordEventConsumed(msgCtx, StreamRun, msg.Subject(), "nak")
			_ = msg.Nak()
			return
		}
		telemetry.RecordEventConsumed(msgCtx, StreamRun, msg.Subject(), "ack")
		_ = msg.Ack()
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", RunVerdictConsumerName, err)
	}
	defer cc.Stop()

	<-ctx.Done()
	return nil
}
