package run

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// LiveLogStream abstracts durable or in-memory live job log buffering and SSE fan-out.
type LiveLogStream interface {
	Append(ctx context.Context, tenantID, jobID string, chunks []LogChunk) (int64, error)
	Complete(ctx context.Context, tenantID, jobID string) error
	Snapshot(ctx context.Context, tenantID, jobID string) ([]LogChunk, error)
	Subscribe(ctx context.Context, tenantID, jobID string) ([]LogChunk, <-chan LogChunk, func())
}

// LogBroker is an in-memory LiveLogStream that stores ordered ANSI log chunks
// per (tenant_id, job_id) and fans out live updates to SSE subscribers.
type LogBroker struct {
	mu   sync.RWMutex
	jobs map[string]*jobLogStream
}

type jobLogStream struct {
	chunks      []LogChunk
	seenSeq     map[int64]struct{}
	nextSeq     int64
	subscribers map[chan LogChunk]struct{}
	done        bool
}

// NewLogBroker constructs an in-memory ANSI log broker with SSE fan-out.
func NewLogBroker() *LogBroker {
	return &LogBroker{
		jobs: make(map[string]*jobLogStream),
	}
}

func logKey(tenantID, jobID string) string {
	return tenantID + "\x00" + jobID
}

// Append records chunks in sequence order and notifies active SSE subscribers.
func (b *LogBroker) Append(_ context.Context, tenantID, jobID string, chunks []LogChunk) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	k := logKey(tenantID, jobID)
	s, ok := b.jobs[k]
	if !ok {
		s = &jobLogStream{
			seenSeq:     make(map[int64]struct{}),
			subscribers: make(map[chan LogChunk]struct{}),
		}
		b.jobs[k] = s
	}

	for _, c := range chunks {
		if c.Sequence <= 0 {
			s.nextSeq++
			c.Sequence = s.nextSeq
		} else {
			if _, dup := s.seenSeq[c.Sequence]; dup {
				continue
			}
			if c.Sequence > s.nextSeq {
				s.nextSeq = c.Sequence
			}
		}
		if c.Timestamp.IsZero() {
			c.Timestamp = time.Now().UTC()
		}
		s.seenSeq[c.Sequence] = struct{}{}
		s.chunks = append(s.chunks, c)
		for ch := range s.subscribers {
			select {
			case ch <- c:
			default:
			}
		}
	}
	return s.nextSeq, nil
}

// Complete marks a job's log stream finished and closes live subscriber channels.
func (b *LogBroker) Complete(_ context.Context, tenantID, jobID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	k := logKey(tenantID, jobID)
	s, ok := b.jobs[k]
	if !ok {
		b.jobs[k] = &jobLogStream{
			seenSeq:     make(map[int64]struct{}),
			subscribers: make(map[chan LogChunk]struct{}),
			done:        true,
		}
		return nil
	}
	if s.done {
		return nil
	}
	s.done = true
	for ch := range s.subscribers {
		close(ch)
		delete(s.subscribers, ch)
	}
	return nil
}

// Snapshot returns a copy of all buffered chunks currently recorded for (tenantID, jobID).
func (b *LogBroker) Snapshot(_ context.Context, tenantID, jobID string) ([]LogChunk, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	s, ok := b.jobs[logKey(tenantID, jobID)]
	if !ok || len(s.chunks) == 0 {
		return nil, nil
	}
	out := make([]LogChunk, len(s.chunks))
	copy(out, s.chunks)
	return out, nil
}

// Subscribe returns a snapshot of existing chunks and a live channel for subsequent chunks.
// The caller must cancel ctx or invoke the returned unsubscribe function.
func (b *LogBroker) Subscribe(ctx context.Context, tenantID, jobID string) ([]LogChunk, <-chan LogChunk, func()) {
	b.mu.Lock()
	k := logKey(tenantID, jobID)
	s, ok := b.jobs[k]
	if !ok {
		s = &jobLogStream{
			seenSeq:     make(map[int64]struct{}),
			subscribers: make(map[chan LogChunk]struct{}),
		}
		b.jobs[k] = s
	}

	snapshot := make([]LogChunk, len(s.chunks))
	copy(snapshot, s.chunks)

	ch := make(chan LogChunk, 64)
	if s.done {
		close(ch)
		b.mu.Unlock()
		return snapshot, ch, func() {}
	}
	s.subscribers[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if stream, exists := b.jobs[k]; exists {
				if _, active := stream.subscribers[ch]; active {
					delete(stream.subscribers, ch)
					close(ch)
				}
			}
			b.mu.Unlock()
		})
	}
	go func() {
		<-ctx.Done()
		unsub()
	}()
	return snapshot, ch, unsub
}

// JobLogObjectKey returns the validated tenant-scoped BlobStorage object key for archived job logs.
func JobLogObjectKey(tenantID, runID, jobID string) (string, error) {
	key := fmt.Sprintf("logs/%s/%s/%s.jsonl", tenantID, runID, jobID)
	if err := validateObjectKey(key); err != nil {
		return "", err
	}
	return key, nil
}

// EncodeLogChunksJSONL serializes ordered LogChunks as newline-delimited JSON (JSONL).
func EncodeLogChunksJSONL(chunks []LogChunk) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, c := range chunks {
		if err := enc.Encode(c); err != nil {
			return nil, fmt.Errorf("encode log chunk %d: %w", c.Sequence, err)
		}
	}
	return buf.Bytes(), nil
}

// DecodeLogChunksJSONL parses newline-delimited JSON (JSONL) back into ordered LogChunks.
func DecodeLogChunksJSONL(data []byte) ([]LogChunk, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	var out []LogChunk
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var c LogChunk
		if err := json.Unmarshal(line, &c); err != nil {
			return nil, fmt.Errorf("decode log chunk: %w", err)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan log jsonl: %w", err)
	}
	return out, nil
}
