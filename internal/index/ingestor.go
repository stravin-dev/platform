package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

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

// RefUpdatedPayload matches the STRAVIN_CORE ref.updated event contract (core-index.md Section 5.1)
// as well as stravin-relay's data envelope shape.
type RefUpdatedPayload struct {
	Ref           string       `json:"ref,omitempty"`
	RefName       string       `json:"ref_name,omitempty"`
	PrevOID       string       `json:"prev_oid,omitempty"`
	OldOID        string       `json:"old_oid,omitempty"`
	OID           string       `json:"oid,omitempty"`
	NewOID        string       `json:"new_oid,omitempty"`
	TreeOID       string       `json:"tree_oid,omitempty"`
	ObjectFormat  string       `json:"object_format,omitempty"`
	FailoverEpoch uint64       `json:"failover_epoch,omitempty"`
	Epoch         uint64       `json:"epoch,omitempty"`
	ULID          string       `json:"ulid,omitempty"`
	DefaultBranch string       `json:"default_branch,omitempty"`
	Files         []FileChange `json:"files,omitempty"` // optional inline delta for local testing
}

// CoreSource fetches file changes for a repository commit from Stravin Core
// (GitData gRPC or in-memory test source).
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

// IngestorOption customizes an Ingestor.
type IngestorOption func(*Ingestor)

// WithCatalogResolver configures a stravin-review catalog resolver to map Core UUIDs
// to Platform (tenant_id, full_name) and enumerate repos for startup backfill.
func WithCatalogResolver(resolver CatalogResolver) IngestorOption {
	return func(ing *Ingestor) {
		ing.catalog = resolver
	}
}

// WithBackfillTenants configures the tenant IDs scanned during startup backfill (default: ["default"]).
func WithBackfillTenants(tenants ...string) IngestorOption {
	return func(ing *Ingestor) {
		cleaned := make([]string, 0, len(tenants))
		for _, t := range tenants {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		if len(cleaned) > 0 {
			ing.backfillTenants = cleaned
		}
	}
}

// WithBackfillRetryDelays overrides retry backoff delays during startup backfill (useful for tests).
func WithBackfillRetryDelays(delays []time.Duration) IngestorOption {
	return func(ing *Ingestor) {
		if len(delays) > 0 {
			ing.backfillRetryDelays = append([]time.Duration(nil), delays...)
		}
	}
}

// Ingestor drives incremental trigram indexing, startup backfill, and tombstone purges from STRAVIN_CORE events.
type Ingestor struct {
	engine              *Engine
	source              CoreSource
	catalog             CatalogResolver
	backfillTenants     []string
	backfillRetryDelays []time.Duration
}

// NewIngestor creates a STRAVIN_CORE event ingestor.
func NewIngestor(engine *Engine, source CoreSource, opts ...IngestorOption) *Ingestor {
	ing := &Ingestor{
		engine:              engine,
		source:              source,
		backfillTenants:     []string{"default"},
		backfillRetryDelays: []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(ing)
		}
	}
	return ing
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

// HandleRawCoreMessage parses both canonical events.Envelope payloads and stravin-relay's
// STRAVIN_CORE JSON shape (subject stravin.core.<coreTenantID>.<coreRepoID>.<event_type>)
// and dispatches to HandleEnvelope.
func (ing *Ingestor) HandleRawCoreMessage(ctx context.Context, subject string, raw []byte) error {
	var env events.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%w: decode STRAVIN_CORE event: %w", ErrInvalidArgument, err)
	}
	if subjTenant, subjRepo, subjEvent, ok := parseCoreSubject(subject); ok {
		if strings.TrimSpace(env.TenantID) == "" {
			env.TenantID = subjTenant
		} else if !tenant.Match(subjTenant, env.TenantID) {
			return fmt.Errorf("%w: subject tenant %q != envelope tenant %q", ErrInvalidArgument, subjTenant, env.TenantID)
		}
		if strings.TrimSpace(env.RepoID) == "" {
			env.RepoID = subjRepo
		}
		if strings.TrimSpace(env.EventType) == "" && subjEvent != "" {
			env.EventType = subjEvent
		}
	}
	return ing.HandleEnvelope(ctx, env)
}

// HandleEnvelope processes a single STRAVIN_CORE event envelope with strict tenant scoping.
func (ing *Ingestor) HandleEnvelope(ctx context.Context, env events.Envelope) error {
	coreTenantID := strings.TrimSpace(env.TenantID)
	coreRepoID := strings.TrimSpace(env.RepoID)
	if coreTenantID == "" || coreRepoID == "" {
		return fmt.Errorf("%w: event tenant_id and repo_id are required", ErrInvalidArgument)
	}

	resolved, err := ing.resolveRepo(ctx, coreTenantID, coreRepoID)
	if err != nil {
		return err
	}
	tCtx := tenant.WithTenant(ctx, resolved.TenantID)

	switch env.EventType {
	case EventRepoDeleted, "core.repo.deleted":
		return ing.engine.PurgeRepo(tCtx, resolved.FullName)

	case EventRefUpdated, "core.ref.updated":
		var payload RefUpdatedPayload
		if err := json.Unmarshal(env.EffectivePayload(), &payload); err != nil {
			return fmt.Errorf("%w: decode ref.updated payload: %w", ErrInvalidArgument, err)
		}
		oid := strings.TrimSpace(payload.OID)
		if oid == "" {
			oid = strings.TrimSpace(payload.NewOID)
		}
		if oid == "" {
			return fmt.Errorf("%w: ref.updated oid is required", ErrInvalidArgument)
		}
		refName := strings.TrimSpace(payload.Ref)
		if refName == "" {
			refName = strings.TrimSpace(payload.RefName)
		}
		if refName == "" {
			refName = DefaultRefName
		}
		if !strings.HasPrefix(refName, "refs/heads/") {
			return nil
		}
		if isZeroOID(oid) {
			return ing.engine.PurgeRef(tCtx, resolved.FullName, refName)
		}

		failoverEpoch := payload.FailoverEpoch
		if failoverEpoch == 0 {
			failoverEpoch = payload.Epoch
		}

		// Check watermark monotonicity (failover_epoch -> ulid).
		current, err := ing.engine.GetStatus(tCtx, resolved.FullName, refName)
		if err == nil && !ShouldAdvanceWatermark(current, failoverEpoch, payload.ULID, oid) {
			return nil
		}

		files := payload.Files
		replaceAll := false
		if len(files) == 0 && ing.source != nil {
			coreCtx := tenant.WithTenant(ctx, resolved.CoreTenantID)
			fetched, full, fErr := ing.source.FetchChanges(coreCtx, resolved.CoreTenantID, resolved.CoreRepoID, current.IndexedCommitOID, oid)
			if fErr != nil {
				return fErr
			}
			files = fetched
			replaceAll = full
		}

		_, err = ing.engine.Reindex(tCtx, ReindexRequest{
			RepoID:        resolved.FullName,
			RefName:       refName,
			CommitOID:     oid,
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

func (ing *Ingestor) resolveRepo(ctx context.Context, coreTenantID, coreRepoID string) (CatalogRepo, error) {
	if ing.catalog != nil {
		meta, err := ing.catalog.ResolveByCoreKeys(ctx, coreTenantID, coreRepoID)
		if err == nil && meta.FullName != "" {
			if meta.TenantID == "" {
				meta.TenantID = coreTenantID
			}
			if meta.CoreTenantID == "" {
				meta.CoreTenantID = coreTenantID
			}
			if meta.CoreRepoID == "" {
				meta.CoreRepoID = coreRepoID
			}
			return meta, nil
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return CatalogRepo{}, fmt.Errorf("resolve catalog repo (%s/%s): %w", coreTenantID, coreRepoID, err)
		}
	}
	return CatalogRepo{
		TenantID:      coreTenantID,
		FullName:      coreRepoID,
		CoreTenantID:  coreTenantID,
		CoreRepoID:    coreRepoID,
		DefaultBranch: "main",
	}, nil
}

// Backfill enumerates all existing catalog repositories and their refs/heads/* branches from Core
// and indexes them into the in-memory Engine on startup. Retries briefly if stravin-review or
// stravin-node is still starting up.
func (ing *Ingestor) Backfill(ctx context.Context, logger *slog.Logger) error {
	if ing.catalog == nil || ing.source == nil {
		return nil
	}
	lister, ok := ing.source.(BranchRefLister)
	if !ok {
		return nil
	}

	var totalRepos, totalBranches, totalFiles int
	for _, tid := range ing.backfillTenants {
		repos, err := ing.listReposWithRetry(ctx, tid, logger)
		if err != nil {
			return err
		}
		for _, repo := range repos {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			branches, bErr := ing.listBranchesWithRetry(ctx, lister, repo, logger)
			if bErr != nil {
				if errors.Is(bErr, ErrNotFound) {
					continue
				}
				if logger != nil {
					logger.WarnContext(ctx, "backfill: failed to list branches for repo",
						"tenant_id", repo.TenantID, "repo", repo.FullName, "err", bErr)
				}
				continue
			}
			if len(branches) == 0 {
				continue
			}
			totalRepos++
			tCtx := tenant.WithTenant(ctx, repo.TenantID)
			coreCtx := tenant.WithTenant(ctx, repo.CoreTenantID)

			for _, br := range branches {
				if !strings.HasPrefix(br.RefName, "refs/heads/") || isZeroOID(br.CommitOID) {
					continue
				}
				if status, sErr := ing.engine.GetStatus(tCtx, repo.FullName, br.RefName); sErr == nil && status.IndexedCommitOID == br.CommitOID {
					continue
				}
				files, _, fErr := ing.source.FetchChanges(coreCtx, repo.CoreTenantID, repo.CoreRepoID, "", br.CommitOID)
				if fErr != nil {
					if logger != nil {
						logger.WarnContext(ctx, "backfill: failed to fetch tree for branch",
							"repo", repo.FullName, "ref", br.RefName, "commit_oid", br.CommitOID, "err", fErr)
					}
					continue
				}
				if _, rErr := ing.engine.Reindex(tCtx, ReindexRequest{
					RepoID:     repo.FullName,
					RefName:    br.RefName,
					CommitOID:  br.CommitOID,
					ReplaceAll: true,
					Files:      files,
				}); rErr != nil {
					if logger != nil {
						logger.WarnContext(ctx, "backfill: failed to reindex branch",
							"repo", repo.FullName, "ref", br.RefName, "err", rErr)
					}
					continue
				}
				totalBranches++
				totalFiles += len(files)
			}
		}
	}

	if logger != nil {
		logger.InfoContext(ctx, "completed startup code search backfill",
			"repos", totalRepos, "branches", totalBranches, "files", totalFiles)
	}
	return nil
}

func (ing *Ingestor) listReposWithRetry(ctx context.Context, tenantID string, logger *slog.Logger) ([]CatalogRepo, error) {
	var lastErr error
	attempts := len(ing.backfillRetryDelays) + 1
	for attempt := range attempts {
		repos, err := ing.catalog.ListRepositories(ctx, tenantID)
		if err == nil {
			return repos, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt >= len(ing.backfillRetryDelays) {
			break
		}
		delay := ing.backfillRetryDelays[attempt]
		if logger != nil {
			logger.WarnContext(ctx, "backfill: catalog list failed, retrying",
				"tenant_id", tenantID, "attempt", attempt+1, "delay", delay, "err", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, fmt.Errorf("backfill list repositories (%s): %w", tenantID, lastErr)
}

func (ing *Ingestor) listBranchesWithRetry(ctx context.Context, lister BranchRefLister, repo CatalogRepo, logger *slog.Logger) ([]BranchRef, error) {
	var lastErr error
	maxRetries := min(len(ing.backfillRetryDelays), 2)
	for attempt := range maxRetries + 1 {
		branches, err := lister.ListBranchRefs(ctx, repo.CoreTenantID, repo.CoreRepoID)
		if err == nil || errors.Is(err, ErrNotFound) {
			return branches, err
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt >= maxRetries {
			break
		}
		delay := ing.backfillRetryDelays[attempt]
		if logger != nil {
			logger.WarnContext(ctx, "backfill: list refs failed, retrying",
				"repo", repo.FullName, "attempt", attempt+1, "delay", delay, "err", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, lastErr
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

		if hErr := ing.HandleRawCoreMessage(msgCtx, msg.Subject(), msg.Data()); hErr != nil {
			if logger != nil {
				logger.WarnContext(msgCtx, "failed to ingest STRAVIN_CORE event", "subject", msg.Subject(), "err", hErr)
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

func parseCoreSubject(subject string) (tenantID, repoID, eventType string, ok bool) {
	parts := strings.Split(subject, ".")
	if len(parts) < 4 || parts[0] != "stravin" || parts[1] != "core" {
		return "", "", "", false
	}
	if len(parts) >= 5 {
		eventType = strings.Join(parts[4:], ".")
	}
	return parts[2], parts[3], eventType, true
}

func isZeroOID(oid string) bool {
	trimmed := strings.TrimSpace(oid)
	if trimmed == "" {
		return true
	}
	for i := range len(trimmed) {
		if trimmed[i] != '0' {
			return false
		}
	}
	return true
}
