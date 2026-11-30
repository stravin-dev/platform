package run

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

const (
	// StreamRunLogs is the NATS JetStream stream buffering live job logs for multi-replica SSE fan-out.
	StreamRunLogs = "STRAVIN_RUN_LOGS"
	// RunLogsSubjectPrefix is the subject prefix for per-job log streams.
	RunLogsSubjectPrefix = "stravin.run.logs"
	// RunLogsSubjectWildcard matches all tenant/job log subjects in STRAVIN_RUN_LOGS.
	RunLogsSubjectWildcard = "stravin.run.logs.>"
	// DefaultRunLogsMaxAge bounds JetStream retention for live log buffers before S3 archival serves reads.
	DefaultRunLogsMaxAge = 24 * time.Hour

	jetStreamSnapshotBatchSize = 256
)

type jetStreamLogClient interface {
	CreateOrUpdateStream(ctx context.Context, cfg jetstream.StreamConfig) (jetstream.Stream, error)
	Publish(ctx context.Context, subject string, payload []byte, opts ...jetstream.PublishOpt) (*jetstream.PubAck, error)
	OrderedConsumer(ctx context.Context, stream string, cfg jetstream.OrderedConsumerConfig) (jetstream.Consumer, error)
}

type logStreamEvent struct {
	Chunk *LogChunk `json:"chunk,omitempty"`
	EOF   bool      `json:"eof,omitempty"`
}

// JetStreamLogStream implements LiveLogStream on top of NATS JetStream (STRAVIN_RUN_LOGS),
// providing durable live log buffering and multi-replica SSE fan-out.
type JetStreamLogStream struct {
	js     jetStreamLogClient
	logger *slog.Logger

	seqMu   sync.Mutex
	nextSeq map[string]int64
}

// NewJetStreamLogStream constructs a JetStream-backed LiveLogStream.
func NewJetStreamLogStream(js jetStreamLogClient, logger *slog.Logger) *JetStreamLogStream {
	if logger == nil {
		logger = slog.Default()
	}
	return &JetStreamLogStream{
		js:      js,
		logger:  logger,
		nextSeq: make(map[string]int64),
	}
}

// EnsureStream idempotently provisions the STRAVIN_RUN_LOGS JetStream stream.
func (s *JetStreamLogStream) EnsureStream(ctx context.Context) error {
	_, err := s.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:      StreamRunLogs,
		Subjects:  []string{RunLogsSubjectWildcard},
		Retention: jetstream.LimitsPolicy,
		Storage:   jetstream.FileStorage,
		MaxAge:    DefaultRunLogsMaxAge,
	})
	if err != nil {
		return fmt.Errorf("ensure %s stream: %w", StreamRunLogs, err)
	}
	return nil
}

// JobLogSubject returns the NATS subject for (tenantID, jobID) with sanitized tokens.
func JobLogSubject(tenantID, jobID string) string {
	return fmt.Sprintf("%s.%s.%s", RunLogsSubjectPrefix, sanitizeNATSToken(tenantID), sanitizeNATSToken(jobID))
}

func sanitizeNATSToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "unknown"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// Append publishes ordered LogChunks to JetStream with idempotent MsgID deduplication.
func (s *JetStreamLogStream) Append(ctx context.Context, tenantID, jobID string, chunks []LogChunk) (int64, error) {
	subject := JobLogSubject(tenantID, jobID)
	k := logKey(tenantID, jobID)

	var lastSeq int64
	for _, c := range chunks {
		s.seqMu.Lock()
		if c.Sequence <= 0 {
			s.nextSeq[k]++
			c.Sequence = s.nextSeq[k]
		} else if c.Sequence > s.nextSeq[k] {
			s.nextSeq[k] = c.Sequence
		}
		lastSeq = s.nextSeq[k]
		s.seqMu.Unlock()

		if c.Timestamp.IsZero() {
			c.Timestamp = time.Now().UTC()
		}
		chunkCopy := c
		raw, err := json.Marshal(logStreamEvent{Chunk: &chunkCopy})
		if err != nil {
			return lastSeq, fmt.Errorf("marshal log event: %w", err)
		}
		msgID := fmt.Sprintf("%s-%s-%d", tenantID, jobID, c.Sequence)
		if _, err := s.js.Publish(ctx, subject, raw, jetstream.WithMsgID(msgID)); err != nil {
			return lastSeq, fmt.Errorf("publish log chunk %d: %w", c.Sequence, err)
		}
	}
	return lastSeq, nil
}

// Complete publishes the EOF sentinel event so subscribers across all replicas close cleanly.
func (s *JetStreamLogStream) Complete(ctx context.Context, tenantID, jobID string) error {
	subject := JobLogSubject(tenantID, jobID)
	raw, err := json.Marshal(logStreamEvent{EOF: true})
	if err != nil {
		return fmt.Errorf("marshal log eof event: %w", err)
	}
	msgID := fmt.Sprintf("%s-%s-eof", tenantID, jobID)
	if _, err := s.js.Publish(ctx, subject, raw, jetstream.WithMsgID(msgID)); err != nil {
		return fmt.Errorf("publish log eof: %w", err)
	}
	return nil
}

// Snapshot reads all currently buffered LogChunks for (tenantID, jobID) in order from JetStream.
func (s *JetStreamLogStream) Snapshot(ctx context.Context, tenantID, jobID string) ([]LogChunk, error) {
	subject := JobLogSubject(tenantID, jobID)
	cons, err := s.js.OrderedConsumer(ctx, StreamRunLogs, jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{subject},
		DeliverPolicy:  jetstream.DeliverAllPolicy,
	})
	if err != nil {
		return nil, fmt.Errorf("create log snapshot consumer: %w", err)
	}

	var out []LogChunk
	seen := make(map[int64]struct{})
	for {
		batch, err := cons.FetchNoWait(jetStreamSnapshotBatchSize)
		if err != nil {
			return out, fmt.Errorf("fetch log snapshot batch: %w", err)
		}
		count := 0
		eofSeen := false
		for msg := range batch.Messages() {
			count++
			var evt logStreamEvent
			if uErr := json.Unmarshal(msg.Data(), &evt); uErr != nil {
				continue
			}
			if evt.EOF {
				eofSeen = true
				break
			}
			if evt.Chunk != nil {
				if _, dup := seen[evt.Chunk.Sequence]; !dup {
					seen[evt.Chunk.Sequence] = struct{}{}
					out = append(out, *evt.Chunk)
				}
			}
		}
		if bErr := batch.Error(); bErr != nil {
			return out, fmt.Errorf("log snapshot batch error: %w", bErr)
		}
		if eofSeen || count < jetStreamSnapshotBatchSize {
			break
		}
	}
	return out, nil
}

// Subscribe creates an ephemeral ordered JetStream consumer starting from sequence 1
// and streams both buffered and live chunks until EOF or ctx cancellation.
func (s *JetStreamLogStream) Subscribe(ctx context.Context, tenantID, jobID string) ([]LogChunk, <-chan LogChunk, func()) {
	ch := make(chan LogChunk, 64)
	subject := JobLogSubject(tenantID, jobID)

	cons, err := s.js.OrderedConsumer(ctx, StreamRunLogs, jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{subject},
		DeliverPolicy:  jetstream.DeliverAllPolicy,
	})
	if err != nil {
		s.logger.WarnContext(ctx, "failed to create JetStream log subscriber", "job_id", jobID, "err", err)
		close(ch)
		return nil, ch, func() {}
	}

	doneCh := make(chan struct{})
	var closeOnce sync.Once
	var cc jetstream.ConsumeContext
	var ccMu sync.Mutex

	stop := func() {
		closeOnce.Do(func() {
			close(doneCh)
			ccMu.Lock()
			c := cc
			ccMu.Unlock()
			if c != nil {
				c.Stop()
			}
		})
	}

	var seenMu sync.Mutex
	seen := make(map[int64]struct{})

	consumeCtx, err := cons.Consume(func(msg jetstream.Msg) {
		var evt logStreamEvent
		if uErr := json.Unmarshal(msg.Data(), &evt); uErr != nil {
			return
		}
		if evt.EOF {
			stop()
			return
		}
		if evt.Chunk == nil {
			return
		}
		seenMu.Lock()
		_, dup := seen[evt.Chunk.Sequence]
		if !dup {
			seen[evt.Chunk.Sequence] = struct{}{}
		}
		seenMu.Unlock()
		if dup {
			return
		}
		select {
		case ch <- *evt.Chunk:
		case <-doneCh:
		case <-ctx.Done():
			stop()
		}
	})
	if err != nil {
		s.logger.WarnContext(ctx, "failed to start JetStream log consume", "job_id", jobID, "err", err)
		close(ch)
		return nil, ch, func() {}
	}

	ccMu.Lock()
	cc = consumeCtx
	ccMu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-doneCh:
		}
		consumeCtx.Stop()
		<-consumeCtx.Closed()
		close(ch)
	}()

	return nil, ch, stop
}
