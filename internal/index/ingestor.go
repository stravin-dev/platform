package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	// StreamCore is the NATS JetStream stream for stravin-core ref and repo lifecycle events.
	StreamCore = "STRAVIN_CORE"
	// ConsumerCoreIngest is the durable pull consumer name per core-index.md Section 5.1.
	ConsumerCoreIngest = "index-core-ingest"

	EventRefUpdated      = "ref.updated"
	EventRepoDeleted     = "repo.deleted"
	EventRepoMetaUpdated = "repo.meta_updated"
)

// RefUpdatedPayload matches the STRAVIN_CORE ref.updated event contract (core-index.md Section 5.1).
type RefUpdatedPayload struct {
	Ref           string       `json:"ref,omitempty"`
	RefName       string       `json:"ref_name,omitempty"`
	PrevOID       string       `json:"prev_oid,omitempty"`
	OID           string       `json:"oid"`
	TreeOID       string       `json:"tree_oid,omitempty"`
	ObjectFormat  string       `json:"object_format,omitempty"`
	FailoverEpoch uint64       `json:"failover_epoch,omitempty"`
	Epoch         uint64       `json:"epoch,omitempty"`
	ULID          string       `json:"ulid,omitempty"`
	DefaultBranch string       `json:"default_branch,omitempty"`
	Files         []FileChange `json:"files,omitempty"` // optional inline delta for local testing
}

// CoreSource fetches file changes for a repository commit from Stravin Core
// (Smart HTTP v2 fallback or IndexFeed gRPC in vNext).
type CoreSource interface {
	FetchChanges(ctx context.Context, tenantID, repoID, prevOID, newOID string) ([]FileChange, bool, error)
}

// MemoryCoreSource is an in-memory CoreSource useful for unit tests and local seeding.
type MemoryCoreSource struct {
	mu        sync.RWMutex
	snapshots map[string][]FileChange
}

// NewMemoryCoreSource creates an empty MemoryCoreSource.
func NewMemoryCoreSource() *MemoryCoreSource {
	return &MemoryCoreSource{
		snapshots: make(map[string][]FileChange),
	}
}

func snapshotKey(tenantID, repoID, commitOID string) string {
	return tenantID + "\x00" + repoID + "\x00" + commitOID
}

// SetSnapshot registers a full set of files for (tenantID, repoID, commitOID).
func (m *MemoryCoreSource) SetSnapshot(tenantID, repoID, commitOID string, files []FileChange) {
	m.mu.Lock()
	cp := make([]FileChange, len(files))
	copy(cp, files)
	m.snapshots[snapshotKey(tenantID, repoID, commitOID)] = cp
	m.mu.Unlock()
}

// FetchChanges returns the registered snapshot for newOID with replaceAll=true.
func (m *MemoryCoreSource) FetchChanges(_ context.Context, tenantID, repoID, _, newOID string) ([]FileChange, bool, error) {
	m.mu.RLock()
	files, ok := m.snapshots[snapshotKey(tenantID, repoID, newOID)]
	m.mu.RUnlock()
	if !ok {
		return nil, false, fmt.Errorf("%w: commit %s not found in core source", ErrNotFound, newOID)
	}
	cp := make([]FileChange, len(files))
	copy(cp, files)
	return cp, true, nil
}

// Ingestor drives incremental trigram indexing and tombstone purges from STRAVIN_CORE events.
type Ingestor struct {
	engine *Engine
	source CoreSource
}

// NewIngestor creates a STRAVIN_CORE event ingestor.
func NewIngestor(engine *Engine, source CoreSource) *Ingestor {
	return &Ingestor{
		engine: engine,
		source: source,
	}
}

// ShouldAdvanceWatermark enforces core-index.md Section 7:
// higher failover_epoch always wins, then newer ULID.
func ShouldAdvanceWatermark(current RepoIndexStatus, incomingEpoch uint64, incomingULID, incomingOID string) bool {
	if current.IndexedCommitOID == "" {
		return true
	}
	if incomingEpoch > current.FailoverEpoch {
		return true
	}
	if incomingEpoch < current.FailoverEpoch {
		return false
	}
	if incomingULID != "" && current.ULID != "" {
		return incomingULID > current.ULID
	}
	return incomingOID != "" && incomingOID != current.IndexedCommitOID
}

// HandleEnvelope processes a single STRAVIN_CORE event envelope with strict tenant scoping.
func (ing *Ingestor) HandleEnvelope(ctx context.Context, env events.Envelope) error {
	if strings.TrimSpace(env.TenantID) == "" || strings.TrimSpace(env.RepoID) == "" {
		return fmt.Errorf("%w: event tenant_id and repo_id are required", ErrInvalidArgument)
	}
	tCtx := tenant.WithTenant(ctx, env.TenantID)

	switch env.EventType {
	case EventRepoDeleted, "core.repo.deleted":
		return ing.engine.PurgeRepo(tCtx, env.RepoID)

	case EventRefUpdated, "core.ref.updated":
		var payload RefUpdatedPayload
		if err := json.Unmarshal(env.EffectivePayload(), &payload); err != nil {
			return fmt.Errorf("%w: decode ref.updated payload: %w", ErrInvalidArgument, err)
		}
		if strings.TrimSpace(payload.OID) == "" {
			return fmt.Errorf("%w: ref.updated oid is required", ErrInvalidArgument)
		}
		refName := strings.TrimSpace(payload.Ref)
		if refName == "" {
			refName = strings.TrimSpace(payload.RefName)
		}
		if refName == "" {
			refName = DefaultRefName
		}
		failoverEpoch := payload.FailoverEpoch
		if failoverEpoch == 0 {
			failoverEpoch = payload.Epoch
		}

		// Check watermark monotonicity (failover_epoch -> ulid).
		current, err := ing.engine.GetStatus(tCtx, env.RepoID, refName)
		if err == nil && !ShouldAdvanceWatermark(current, failoverEpoch, payload.ULID, payload.OID) {
			return nil
		}

		files := payload.Files
		replaceAll := false
		if len(files) == 0 && ing.source != nil {
			fetched, full, fErr := ing.source.FetchChanges(tCtx, env.TenantID, env.RepoID, current.IndexedCommitOID, payload.OID)
			if fErr != nil {
				return fErr
			}
			files = fetched
			replaceAll = full
		}

		_, err = ing.engine.Reindex(tCtx, ReindexRequest{
			RepoID:        env.RepoID,
			RefName:       refName,
			CommitOID:     payload.OID,
			TreeOID:       payload.TreeOID,
			ObjectFormat:  payload.ObjectFormat,
			FailoverEpoch: failoverEpoch,
			ULID:          payload.ULID,
			ReplaceAll:    replaceAll,
			Files:         files,
		})
		return err

	case EventRepoMetaUpdated, "core.repo.meta_updated":
		return nil

	default:
		return nil
	}
}

// SubscribeJetStream binds durable consumer index-core-ingest on STRAVIN_CORE and processes
// incoming envelopes until ctx is cancelled.
func (ing *Ingestor) SubscribeJetStream(ctx context.Context, js jetstream.JetStream, logger *slog.Logger) error {
	if js == nil {
		return errors.New("jetstream instance is required")
	}
	stream, err := js.Stream(ctx, StreamCore)
	if err != nil {
		return fmt.Errorf("lookup stream %s: %w", StreamCore, err)
	}
	cons, err := stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Durable:       ConsumerCoreIngest,
		AckPolicy:     jetstream.AckExplicitPolicy,
		FilterSubject: "stravin.core.>",
		MaxDeliver:    events.DefaultConsumerMaxDeliver,
		BackOff:       events.DefaultConsumerBackOff(),
	})
	if err != nil {
		return fmt.Errorf("create consumer %s: %w", ConsumerCoreIngest, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
		msgCtx, span := otel.Tracer("stravin-index").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
		defer span.End()

		var env events.Envelope
		if uErr := json.Unmarshal(msg.Data(), &env); uErr != nil {
			if logger != nil {
				logger.WarnContext(msgCtx, "dropping malformed STRAVIN_CORE event", "err", uErr)
			}
			telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "term")
			_ = msg.Term()
			return
		}
		if hErr := ing.HandleEnvelope(msgCtx, env); hErr != nil {
			if logger != nil {
				logger.WarnContext(msgCtx, "failed to ingest STRAVIN_CORE event", "event_id", env.EventID, "err", hErr)
			}
			if errors.Is(hErr, ErrInvalidArgument) || errors.Is(hErr, ErrNotFound) {
				telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "term")
				_ = msg.Term()
				return
			}
			telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "nak")
			_ = msg.NakWithDelay(events.DefaultNakDelay)
			return
		}
		telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "ack")
		_ = msg.Ack()
	})
	if err != nil {
		return fmt.Errorf("start jetstream consume: %w", err)
	}

	<-ctx.Done()
	cc.Stop()
	return nil
}
