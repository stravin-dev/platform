package review

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type fakeJetStreamMsg struct {
	jetstream.Msg
	subject  string
	data     []byte
	headers  nats.Header
	acked    int
	naked    int
	nakDelay time.Duration
	termed   int
}

func (m *fakeJetStreamMsg) Subject() string      { return m.subject }
func (m *fakeJetStreamMsg) Data() []byte         { return m.data }
func (m *fakeJetStreamMsg) Headers() nats.Header { return m.headers }
func (m *fakeJetStreamMsg) Ack() error           { m.acked++; return nil }
func (m *fakeJetStreamMsg) Nak() error           { m.naked++; return nil }
func (m *fakeJetStreamMsg) NakWithDelay(delay time.Duration) error {
	m.naked++
	m.nakDelay = delay
	return nil
}
func (m *fakeJetStreamMsg) Term() error { m.termed++; return nil }

type failingListStore struct {
	Store
	err error
}

func (f *failingListStore) ListOpenByRepo(_ context.Context, _, _ string) ([]*PullRequest, error) {
	return nil, f.err
}

func TestCoreRefConsumer_CanonicalCoreEnvelopeAndPayloadFallback(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	ctx := tenant.WithTenant(context.Background(), "happy")

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "testing",
		Title:         "Core relay update",
		AuthorID:      "usr_alice",
		SourceBranch:  "main",
		TargetBranch:  "release",
		HeadCommitOID: "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	consumer := NewCoreRefConsumer(svc, nil)

	// 1. Canonical stravin-core stravin-relay envelope using data.ref_name + data.oid.
	coreRelayRaw := []byte(`{
		"event_id": "evt_01JDF8Z7Q2K9M4N6P8R0T2V4W6",
		"event_type": "core.ref.updated",
		"schema_version": "1.0",
		"occurred_at": "2026-11-27T20:00:00Z",
		"tenant_id": "happy",
		"repo_id": "testing",
		"idempotency_key": "happy:testing:refs/heads/main:01JDF8Z7Q2K9M4N6P8R0T2V4W6",
		"data": {
			"ref_name": "refs/heads/main",
			"oid": "2222222222222222222222222222222222222222",
			"prev_oid": "1111111111111111111111111111111111111111",
			"ulid": "01JDF8Z7Q2K9M4N6P8R0T2V4W6",
			"epoch": 1,
			"origin_region": "local"
		}
	}`)
	msg := &fakeJetStreamMsg{
		subject: "stravin.core.happy.testing.ref.updated",
		data:    coreRelayRaw,
	}
	consumer.processJetStreamMsg(context.Background(), msg)
	if msg.acked != 1 || msg.naked != 0 || msg.termed != 0 {
		t.Fatalf("canonical core relay msg ack/nak/term = %d/%d/%d, want 1/0/0", msg.acked, msg.naked, msg.termed)
	}
	got, err := svc.GetPR(ctx, pr.ID)
	if err != nil || got.HeadCommitOID != "2222222222222222222222222222222222222222" {
		t.Fatalf("PR head after core relay event = %q (err=%v), want 2222...", got.HeadCommitOID, err)
	}

	// 2. Nested "payload" with "ref_name" + "new_oid" and subject fallback for tenant_id/repo_id.
	payloadFallbackRaw := []byte(`{
		"event_id": "evt_01JDF8Z7Q2K9M4N6P8R0T2V4W7",
		"event_type": "core.ref.updated",
		"payload": {
			"ref_name": "refs/heads/main",
			"new_oid": "3333333333333333333333333333333333333333",
			"old_oid": "2222222222222222222222222222222222222222",
			"ulid": "01JDF8Z7Q2K9M4N6P8R0T2V4W7"
		}
	}`)
	msg2 := &fakeJetStreamMsg{
		subject: "stravin.core.happy.testing.ref.updated",
		data:    payloadFallbackRaw,
	}
	consumer.processJetStreamMsg(context.Background(), msg2)
	if msg2.acked != 1 || msg2.naked != 0 || msg2.termed != 0 {
		t.Fatalf("payload fallback msg ack/nak/term = %d/%d/%d, want 1/0/0", msg2.acked, msg2.naked, msg2.termed)
	}
	got, err = svc.GetPR(ctx, pr.ID)
	if err != nil || got.HeadCommitOID != "3333333333333333333333333333333333333333" {
		t.Fatalf("PR head after payload fallback = %q (err=%v), want 3333...", got.HeadCommitOID, err)
	}
}

func TestCoreRefConsumer_TermsPermanentErrorsAndNaksTransientErrors(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	consumer := NewCoreRefConsumer(svc, nil)

	permanentCases := []struct {
		name    string
		subject string
		data    []byte
	}{
		{
			name:    "malformed json",
			subject: "stravin.core.happy.testing.ref.updated",
			data:    []byte(`{not-json`),
		},
		{
			name:    "missing ref and oid",
			subject: "stravin.core.happy.testing.ref.updated",
			data:    []byte(`{"tenant_id":"happy","repo_id":"testing","data":{}}`),
		},
		{
			name:    "tenant mismatch",
			subject: "stravin.core.happy.testing.ref.updated",
			data:    []byte(`{"tenant_id":"evil","repo_id":"testing","data":{"ref_name":"refs/heads/main","oid":"aaaa"}}`),
		},
	}

	for _, tc := range permanentCases {
		t.Run(tc.name, func(t *testing.T) {
			msg := &fakeJetStreamMsg{subject: tc.subject, data: tc.data}
			consumer.processJetStreamMsg(context.Background(), msg)
			if msg.termed != 1 || msg.naked != 0 || msg.acked != 0 {
				t.Fatalf("%s: ack/nak/term = %d/%d/%d, want 0/0/1", tc.name, msg.acked, msg.naked, msg.termed)
			}
		})
	}

	// Transient store error should NAK (retryable), not Term.
	transientSvc := NewService(&failingListStore{Store: store, err: errors.New("temporary db disconnect")})
	transientConsumer := NewCoreRefConsumer(transientSvc, nil)
	transientMsg := &fakeJetStreamMsg{
		subject: "stravin.core.happy.testing.ref.updated",
		data:    []byte(`{"tenant_id":"happy","repo_id":"testing","data":{"ref_name":"refs/heads/main","oid":"4444"}}`),
	}
	transientConsumer.processJetStreamMsg(context.Background(), transientMsg)
	if transientMsg.naked != 1 || transientMsg.nakDelay != events.DefaultNakDelay || transientMsg.termed != 0 || transientMsg.acked != 0 {
		t.Fatalf("transient error: ack/nak/term = %d/%d/%d (delay=%v), want 0/1/0 (delay=%v)",
			transientMsg.acked, transientMsg.naked, transientMsg.termed, transientMsg.nakDelay, events.DefaultNakDelay)
	}
}
