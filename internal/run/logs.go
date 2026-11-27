package run

import (
	"context"
	"sync"
	"time"
)

// LogBroker stores ordered ANSI log chunks per (tenant_id, job_id) and fans out
// live updates to SSE subscribers (GET /v1/run/jobs/{job_id}/logs/stream).
type LogBroker struct {
	mu   sync.RWMutex
	jobs map[string]*jobLogStream
}

type jobLogStream struct {
	chunks      []LogChunk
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
func (b *LogBroker) Append(tenantID, jobID string, chunks []LogChunk) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()

	k := logKey(tenantID, jobID)
	s, ok := b.jobs[k]
	if !ok {
		s = &jobLogStream{subscribers: make(map[chan LogChunk]struct{})}
		b.jobs[k] = s
	}

	for _, c := range chunks {
		s.nextSeq++
		if c.Sequence <= 0 {
			c.Sequence = s.nextSeq
		} else if c.Sequence > s.nextSeq {
			s.nextSeq = c.Sequence
		}
		if c.Timestamp.IsZero() {
			c.Timestamp = time.Now().UTC()
		}
		s.chunks = append(s.chunks, c)
		for ch := range s.subscribers {
			select {
			case ch <- c:
			default:
			}
		}
	}
	return s.nextSeq
}

// Complete marks a job's log stream finished and closes live subscriber channels.
func (b *LogBroker) Complete(tenantID, jobID string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	s, ok := b.jobs[logKey(tenantID, jobID)]
	if !ok || s.done {
		return
	}
	s.done = true
	for ch := range s.subscribers {
		close(ch)
		delete(s.subscribers, ch)
	}
}

// Subscribe returns a snapshot of existing chunks and a live channel for subsequent chunks.
// The caller must cancel ctx or invoke the returned unsubscribe function.
func (b *LogBroker) Subscribe(ctx context.Context, tenantID, jobID string) ([]LogChunk, <-chan LogChunk, func()) {
	b.mu.Lock()
	k := logKey(tenantID, jobID)
	s, ok := b.jobs[k]
	if !ok {
		s = &jobLogStream{subscribers: make(map[chan LogChunk]struct{})}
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
