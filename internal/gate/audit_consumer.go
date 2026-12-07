package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	StreamCore = "STRAVIN_CORE"

	CoreVerdictConsumerName = "gate-core-verdicts"
	CoreVerdictFilterSubj   = "stravin.core.*.*.hook.verdict"

	CoreDriftConsumerName = "gate-core-drift"
	CoreDriftFilterSubj   = "stravin.core.*.*.ref.updated"
)

// RootOrgResolver resolves the root organization ID for a repository so the consumer can
// check the root org's audit_all_passed_pushes compliance setting (ADR-0007 §4.1).
type RootOrgResolver func(ctx context.Context, tenantID, repoID string) string

// CoreVerdictConsumer consumes STRAVIN_CORE hook.verdict messages and hands them to the
// asynchronous AuditAppender, ACKing each JetStream message ONLY AFTER Postgres commit
// (or cold-sink write for routine unprotected passes).
type CoreVerdictConsumer struct {
	appender        *AuditAppender
	rootOrgResolver RootOrgResolver
	logger          *slog.Logger
}

// NewCoreVerdictConsumer constructs a CoreVerdictConsumer backed by appender.
func NewCoreVerdictConsumer(appender *AuditAppender, resolver RootOrgResolver, logger *slog.Logger) *CoreVerdictConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &CoreVerdictConsumer{
		appender:        appender,
		rootOrgResolver: resolver,
		logger:          logger,
	}
}

// HandleMessage validates subject-vs-payload tenant_id in constant time and enqueues the verdict.
// ackFn is invoked ONLY AFTER the batch Postgres transaction commits (or cold sink succeeds);
// nakFn is invoked on parse/validation/commit errors.
func (c *CoreVerdictConsumer) HandleMessage(ctx context.Context, subject string, raw []byte, ackFn, nakFn func()) error {
	v, err := unmarshalHookVerdict(raw)
	if err != nil {
		if nakFn != nil {
			nakFn()
		}
		return fmt.Errorf("unmarshal hook.verdict: %w", err)
	}
	if strings.TrimSpace(v.TenantID) == "" || strings.TrimSpace(v.RepoID) == "" {
		if nakFn != nil {
			nakFn()
		}
		return fmt.Errorf("%w: missing tenant_id or repo_id in hook.verdict", ErrInvalidArgument)
	}
	if subjTenant, ok := parseCoreSubjectTenant(subject); ok {
		if !tenant.Match(subjTenant, v.TenantID) {
			if nakFn != nil {
				nakFn()
			}
			return fmt.Errorf("%w: subject tenant %q != payload tenant %q", ErrTenantMismatch, subjTenant, v.TenantID)
		}
	}

	rootOrgID := strings.TrimSpace(v.OrgID)
	if rootOrgID == "" && c.rootOrgResolver != nil {
		rootOrgID = c.rootOrgResolver(ctx, v.TenantID, v.RepoID)
	}

	var settled atomic.Bool
	onCommit := func(commitErr error) {
		if !settled.CompareAndSwap(false, true) {
			return
		}
		if commitErr != nil {
			telemetry.RecordEventConsumed(ctx, StreamCore, subject, "nak")
			if nakFn != nil {
				nakFn()
			}
			return
		}
		telemetry.RecordEventConsumed(ctx, StreamCore, subject, "ack")
		if ackFn != nil {
			ackFn()
		}
	}

	if err := c.appender.EnqueueHookVerdict(ctx, v, rootOrgID, onCommit); err != nil {
		onCommit(err)
		return err
	}
	return nil
}

// StartJetStream binds the durable gate-core-verdicts consumer on STRAVIN_CORE until ctx cancels.
func (c *CoreVerdictConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamCore, jetstream.ConsumerConfig{
		Durable:       CoreVerdictConsumerName,
		FilterSubject: CoreVerdictFilterSubj,
		AckPolicy:     jetstream.AckExplicitPolicy,
	})
	if err != nil {
		return fmt.Errorf("bind consumer %s: %w", CoreVerdictConsumerName, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
		msgCtx, span := otel.Tracer("stravin-gate").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
		defer span.End()

		if handleErr := c.HandleMessage(
			msgCtx,
			msg.Subject(),
			msg.Data(),
			func() { _ = msg.Ack() },
			func() { _ = msg.Nak() },
		); handleErr != nil {
			c.logger.ErrorContext(msgCtx, "failed to enqueue hook.verdict", "subject", msg.Subject(), "err", handleErr)
		}
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", CoreVerdictConsumerName, err)
	}
	defer cc.Stop()

	<-ctx.Done()
	return nil
}

func parseCoreSubjectTenant(subject string) (string, bool) {
	parts := strings.Split(subject, ".")
	if len(parts) >= 4 && parts[0] == "stravin" && parts[1] == "core" {
		return parts[2], true
	}
	return "", false
}

// unmarshalHookVerdict decodes either an ADR-0001 stravin-relay envelope ({"data": ...})
// or a direct HookVerdictRecord JSON payload for backwards compatibility.
func unmarshalHookVerdict(raw []byte) (HookVerdictRecord, error) {
	var env struct {
		TenantID string          `json:"tenant_id"`
		RepoID   string          `json:"repo_id"`
		Data     json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return HookVerdictRecord{}, err
	}
	trimmedData := bytes.TrimSpace(env.Data)
	if len(trimmedData) > 0 && !bytes.Equal(trimmedData, []byte("null")) {
		var v HookVerdictRecord
		if err := json.Unmarshal(trimmedData, &v); err != nil {
			return HookVerdictRecord{}, err
		}
		envTenant := strings.TrimSpace(env.TenantID)
		dataTenant := strings.TrimSpace(v.TenantID)
		if envTenant != "" && dataTenant != "" && !tenant.Match(envTenant, dataTenant) {
			return HookVerdictRecord{}, fmt.Errorf("%w: envelope tenant %q != data tenant %q", ErrTenantMismatch, envTenant, dataTenant)
		}
		if dataTenant == "" {
			v.TenantID = envTenant
		}
		if strings.TrimSpace(v.RepoID) == "" {
			v.RepoID = strings.TrimSpace(env.RepoID)
		}
		return v, nil
	}
	var v HookVerdictRecord
	if err := json.Unmarshal(raw, &v); err != nil {
		return HookVerdictRecord{}, err
	}
	return v, nil
}
