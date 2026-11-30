package run

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

func createTestRunAndClaimLease(t *testing.T, svc *Service, tenantID string) (WorkflowRun, WorkflowJob, RunnerLease) {
	t.Helper()
	ctx := tenant.WithTenant(context.Background(), tenantID)
	wfRun, jobs, err := svc.CreateWorkflowRun(ctx, CreateRunInput{
		RepoID:       "acme/core",
		WorkflowPath: ".stravin/workflows/ci.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    "1111111111111111111111111111111111111111",
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{
				{
					ID:     "build",
					Name:   "build",
					RunsOn: []string{"ubuntu-latest"},
					Steps:  []workflow.StepIR{{ID: "test", Run: "echo ok"}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	claim, err := svc.ClaimJobLease(ctx, ClaimLeaseInput{
		RunnerPool:       PoolDefault,
		RunnerInstanceID: "runner-1",
		Labels:           []string{"ubuntu-latest"},
		JobID:            jobs[0].ID,
	})
	if err != nil {
		t.Fatalf("ClaimJobLease: %v", err)
	}
	return wfRun, claim.Job, claim.Lease
}

func TestJobLogArchivalAndReplayAfterRestart_LocalAndS3(t *testing.T) {
	t.Run("LocalBlobStorage survives simulated restart", func(t *testing.T) {
		store := NewMemoryStore()
		blobs, err := NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1")
		if err != nil {
			t.Fatalf("NewLocalBlobStorage: %v", err)
		}
		svc1 := NewService(store, WithBlobStorage(blobs))
		_, job, lease := createTestRunAndClaimLease(t, svc1, "acme")

		ctx := tenant.WithTenant(context.Background(), "acme")
		if _, err := svc1.AppendJobLogs(ctx, AppendLogsInput{
			LeaseID: lease.LeaseID,
			Tuple:   lease.Tuple(),
			Chunks: []LogChunk{
				{Sequence: 1, StepID: "checkout", Data: "Cloning repo...\n"},
				{Sequence: 2, StepID: "test", Data: "PASS\n"},
			},
		}); err != nil {
			t.Fatalf("AppendJobLogs: %v", err)
		}

		finished, err := svc1.ReportJobResult(ctx, ReportResultInput{
			LeaseID:    lease.LeaseID,
			Tuple:      lease.Tuple(),
			Conclusion: ConclusionSuccess,
		})
		if err != nil {
			t.Fatalf("ReportJobResult: %v", err)
		}
		if finished.LogObjectKey == "" {
			t.Fatal("expected non-empty LogObjectKey after ReportJobResult")
		}

		// Simulate stravin-run restart: brand new Service with fresh empty LogBroker.
		svc2 := NewService(store, WithBlobStorage(blobs), WithLiveLogStream(NewLogBroker()))
		h := NewHandler(svc2)

		req := httptest.NewRequest(http.MethodGet, "/v1/run/jobs/"+job.ID+"/logs/stream", nil)
		req.Header.Set(tenant.HeaderName, "acme")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"Cloning repo...\n"`) || !strings.Contains(body, `"PASS\n"`) {
			t.Fatalf("expected replayed chunks in SSE body, got:\n%s", body)
		}
		if !strings.Contains(body, "event: eof\ndata: {}\n\n") {
			t.Fatalf("expected event: eof in SSE body, got:\n%s", body)
		}
	})

	t.Run("S3PresignedBlobStorage archives and replays over SigV4 HTTP", func(t *testing.T) {
		var mu sync.Mutex
		objects := make(map[string][]byte)
		buckets := make(map[string]bool)

		s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
				http.Error(w, "missing sigv4 auth", http.StatusForbidden)
				return
			}
			path := strings.TrimPrefix(r.URL.Path, "/")
			parts := strings.SplitN(path, "/", 2)
			mu.Lock()
			defer mu.Unlock()
			if len(parts) == 1 && r.Method == http.MethodPut {
				buckets[parts[0]] = true
				w.WriteHeader(http.StatusOK)
				return
			}
			key := path
			switch r.Method {
			case http.MethodPut:
				data, _ := io.ReadAll(r.Body)
				objects[key] = data
				w.WriteHeader(http.StatusOK)
			case http.MethodGet:
				data, ok := objects[key]
				if !ok {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(data)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		defer s3Srv.Close()

		store := NewMemoryStore()
		s3Blobs := NewS3PresignedBlobStorage(s3Srv.URL, "stravin-run-blobs", "us-east-1", "test", []byte("test"))
		svc1 := NewService(store, WithBlobStorage(s3Blobs))
		_, job, lease := createTestRunAndClaimLease(t, svc1, "acme")

		ctx := tenant.WithTenant(context.Background(), "acme")
		if _, err := svc1.AppendJobLogs(ctx, AppendLogsInput{
			LeaseID: lease.LeaseID,
			Tuple:   lease.Tuple(),
			Chunks: []LogChunk{
				{Sequence: 1, StepID: "build", Data: "s3 archived line\n"},
			},
		}); err != nil {
			t.Fatalf("AppendJobLogs: %v", err)
		}
		if _, err := svc1.ReportJobResult(ctx, ReportResultInput{
			LeaseID:    lease.LeaseID,
			Tuple:      lease.Tuple(),
			Conclusion: ConclusionSuccess,
		}); err != nil {
			t.Fatalf("ReportJobResult: %v", err)
		}

		// Simulate restart with fresh LogBroker reading back from S3.
		svc2 := NewService(store, WithBlobStorage(s3Blobs), WithLiveLogStream(NewLogBroker()))
		req := httptest.NewRequest(http.MethodGet, "/v1/run/jobs/"+job.ID+"/logs/stream", nil)
		req.Header.Set(tenant.HeaderName, "acme")
		rec := httptest.NewRecorder()
		NewHandler(svc2).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"s3 archived line\n"`) || !strings.Contains(rec.Body.String(), "event: eof") {
			t.Fatalf("unexpected SSE replay from S3:\n%s", rec.Body.String())
		}
	})
}

func TestStreamJobLogs_TerminalJobWithoutArchiveEmitsEOFImmediately(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	_, job, lease := createTestRunAndClaimLease(t, svc, "acme")

	ctx := tenant.WithTenant(context.Background(), "acme")
	// Finish job with zero log chunks (LogObjectKey stays "").
	if _, err := svc.ReportJobResult(ctx, ReportResultInput{
		LeaseID:    lease.LeaseID,
		Tuple:      lease.Tuple(),
		Conclusion: ConclusionSuccess,
	}); err != nil {
		t.Fatalf("ReportJobResult: %v", err)
	}

	// Fresh LogBroker (simulating restart) must immediately send event: eof and not hang.
	restarted := NewService(store, WithLiveLogStream(NewLogBroker()))
	req := httptest.NewRequest(http.MethodGet, "/v1/run/jobs/"+job.ID+"/logs/stream", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec := httptest.NewRecorder()
	NewHandler(restarted).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "event: eof\ndata: {}\n\n") {
		t.Fatalf("expected immediate event: eof, got:\n%s", rec.Body.String())
	}
}

func TestStreamJobLogs_LiveStreamingDeduplicatesAndCompletes(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	_, job, lease := createTestRunAndClaimLease(t, svc, "acme")
	ctx := tenant.WithTenant(context.Background(), "acme")

	if _, err := svc.AppendJobLogs(ctx, AppendLogsInput{
		LeaseID: lease.LeaseID,
		Tuple:   lease.Tuple(),
		Chunks:  []LogChunk{{Sequence: 1, StepID: "build", Data: "line-1\n"}},
	}); err != nil {
		t.Fatalf("AppendJobLogs 1: %v", err)
	}

	srv := httptest.NewServer(NewHandler(svc))
	defer srv.Close()

	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL+"/v1/run/jobs/"+job.ID+"/logs/stream", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set(tenant.HeaderName, "acme")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Append duplicate seq 1 + new seq 2 while stream is live, then complete.
	go func() {
		time.Sleep(30 * time.Millisecond)
		_, _ = svc.AppendJobLogs(ctx, AppendLogsInput{
			LeaseID: lease.LeaseID,
			Tuple:   lease.Tuple(),
			Chunks: []LogChunk{
				{Sequence: 1, StepID: "build", Data: "line-1\n"},
				{Sequence: 2, StepID: "build", Data: "line-2\n"},
			},
		})
		_, _ = svc.ReportJobResult(ctx, ReportResultInput{
			LeaseID:    lease.LeaseID,
			Tuple:      lease.Tuple(),
			Conclusion: ConclusionSuccess,
		})
	}()

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll stream: %v", err)
	}
	body := string(rawBody)
	if strings.Count(body, `"line-1\n"`) != 1 {
		t.Fatalf("expected exactly 1 occurrence of line-1, got:\n%s", body)
	}
	if !strings.Contains(body, `"line-2\n"`) {
		t.Fatalf("expected line-2 in stream, got:\n%s", body)
	}
	if !strings.Contains(body, "event: eof\ndata: {}\n\n") {
		t.Fatalf("expected event: eof at end of stream, got:\n%s", body)
	}
}

// --- In-memory mock JetStream for JetStreamLogStream unit tests ---

type mockJSClient struct {
	mu          sync.Mutex
	streamCfg   jetstream.StreamConfig
	messages    map[string][][]byte
	seenMsgIDs  map[string]bool
	subscribers map[string][]chan []byte
}

func newMockJSClient() *mockJSClient {
	return &mockJSClient{
		messages:    make(map[string][][]byte),
		seenMsgIDs:  make(map[string]bool),
		subscribers: make(map[string][]chan []byte),
	}
}

func (m *mockJSClient) CreateOrUpdateStream(_ context.Context, cfg jetstream.StreamConfig) (jetstream.Stream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamCfg = cfg
	return nil, nil
}

func (m *mockJSClient) Publish(_ context.Context, subject string, payload []byte, opts ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	// Extract MsgID if provided via jetstream.WithMsgID by probing a dummy msg?
	// Instead, deduplicate by payload content + subject for identical replays in this mock.
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]byte(nil), payload...)
	key := subject + "\x00" + string(cp)
	if len(opts) > 0 && m.seenMsgIDs[key] {
		return &jetstream.PubAck{Duplicate: true}, nil
	}
	m.seenMsgIDs[key] = true
	m.messages[subject] = append(m.messages[subject], cp)
	for _, ch := range m.subscribers[subject] {
		select {
		case ch <- cp:
		default:
		}
	}
	return &jetstream.PubAck{Stream: StreamRunLogs, Sequence: uint64(len(m.messages[subject]))}, nil
}

func (m *mockJSClient) OrderedConsumer(_ context.Context, _ string, cfg jetstream.OrderedConsumerConfig) (jetstream.Consumer, error) {
	subj := ""
	if len(cfg.FilterSubjects) > 0 {
		subj = cfg.FilterSubjects[0]
	}
	return &mockJSConsumer{client: m, subject: subj}, nil
}

type mockJSConsumer struct {
	jetstream.Consumer
	client  *mockJSClient
	subject string
	offset  int
}

func (c *mockJSConsumer) FetchNoWait(batch int) (jetstream.MessageBatch, error) {
	c.client.mu.Lock()
	all := c.client.messages[c.subject]
	var slice [][]byte
	if c.offset < len(all) {
		end := c.offset + batch
		if end > len(all) {
			end = len(all)
		}
		slice = append([][]byte(nil), all[c.offset:end]...)
		c.offset = end
	}
	c.client.mu.Unlock()

	ch := make(chan jetstream.Msg, len(slice))
	for _, raw := range slice {
		ch <- mockJSMsg{data: raw}
	}
	close(ch)
	return mockJSBatch{ch: ch}, nil
}

func (c *mockJSConsumer) Consume(handler jetstream.MessageHandler, _ ...jetstream.PullConsumeOpt) (jetstream.ConsumeContext, error) {
	liveCh := make(chan []byte, 64)
	c.client.mu.Lock()
	existing := append([][]byte(nil), c.client.messages[c.subject]...)
	c.client.subscribers[c.subject] = append(c.client.subscribers[c.subject], liveCh)
	c.client.mu.Unlock()

	cc := &mockConsumeCtx{
		stopCh:   make(chan struct{}),
		closedCh: make(chan struct{}),
	}
	go func() {
		defer close(cc.closedCh)
		for _, raw := range existing {
			select {
			case <-cc.stopCh:
				return
			default:
				handler(mockJSMsg{data: raw})
			}
		}
		for {
			select {
			case <-cc.stopCh:
				return
			case raw := <-liveCh:
				handler(mockJSMsg{data: raw})
			}
		}
	}()
	return cc, nil
}

type mockJSBatch struct {
	ch <-chan jetstream.Msg
}

func (b mockJSBatch) Messages() <-chan jetstream.Msg { return b.ch }
func (b mockJSBatch) Error() error                   { return nil }

type mockJSMsg struct {
	jetstream.Msg
	data []byte
}

func (m mockJSMsg) Data() []byte         { return m.data }
func (m mockJSMsg) Headers() nats.Header { return nil }
func (m mockJSMsg) Ack() error           { return nil }

type mockConsumeCtx struct {
	jetstream.ConsumeContext
	stopOnce sync.Once
	stopCh   chan struct{}
	closedCh chan struct{}
}

func (c *mockConsumeCtx) Stop()                   { c.stopOnce.Do(func() { close(c.stopCh) }) }
func (c *mockConsumeCtx) Closed() <-chan struct{} { return c.closedCh }

func TestJetStreamLogStream_AppendSnapshotSubscribeAndComplete(t *testing.T) {
	js := newMockJSClient()
	stream := NewJetStreamLogStream(js, nil)
	ctx := context.Background()

	if err := stream.EnsureStream(ctx); err != nil {
		t.Fatalf("EnsureStream: %v", err)
	}
	if js.streamCfg.Name != StreamRunLogs || js.streamCfg.MaxAge != DefaultRunLogsMaxAge || js.streamCfg.Storage != jetstream.FileStorage {
		t.Fatalf("unexpected stream config: %+v", js.streamCfg)
	}

	if _, err := stream.Append(ctx, "acme.corp", "job/1", []LogChunk{
		{Sequence: 1, StepID: "checkout", Data: "checked out\n"},
	}); err != nil {
		t.Fatalf("Append 1: %v", err)
	}

	snap, err := stream.Snapshot(ctx, "acme.corp", "job/1")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap) != 1 || snap[0].Data != "checked out\n" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	subCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, ch, unsub := stream.Subscribe(subCtx, "acme.corp", "job/1")
	defer unsub()

	go func() {
		time.Sleep(20 * time.Millisecond)
		_, _ = stream.Append(ctx, "acme.corp", "job/1", []LogChunk{
			{Sequence: 2, StepID: "test", Data: "all tests passed\n"},
		})
		_ = stream.Complete(ctx, "acme.corp", "job/1")
	}()

	var got []LogChunk
	for c := range ch {
		got = append(got, c)
	}
	if len(got) != 2 || got[0].Sequence != 1 || got[1].Sequence != 2 || got[1].Data != "all tests passed\n" {
		t.Fatalf("unexpected subscribed chunks: %+v", got)
	}

	// Verify JSONL round-trip helper too.
	encoded, err := EncodeLogChunksJSONL(got)
	if err != nil {
		t.Fatalf("EncodeLogChunksJSONL: %v", err)
	}
	decoded, err := DecodeLogChunksJSONL(encoded)
	if err != nil {
		t.Fatalf("DecodeLogChunksJSONL: %v", err)
	}
	if len(decoded) != 2 || decoded[0].StepID != "checkout" || decoded[1].StepID != "test" {
		t.Fatalf("JSONL round-trip mismatch: %+v", decoded)
	}
}
