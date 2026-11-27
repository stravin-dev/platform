package events

import (
	"context"
	"encoding/json"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestBuildMessage_HeadersAndValidation(t *testing.T) {
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), sc)

	msg, err := BuildMessage(ctx, "stravin.review.tenant-1.pr.opened", Envelope{
		EventID:   "evt-123",
		EventType: "pr.opened",
		TenantID:  "tenant-1",
		Payload:   json.RawMessage(`{"pr":1}`),
	})
	if err != nil {
		t.Fatalf("BuildMessage() error: %v", err)
	}

	if got := msg.Header.Get(HeaderMsgID); got != "evt-123" {
		t.Fatalf("Nats-Msg-Id=%q, want evt-123", got)
	}
	wantTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	if got := msg.Header.Get(HeaderTraceparent); got != wantTP {
		t.Fatalf("traceparent=%q, want %q", got, wantTP)
	}

	var decoded Envelope
	if err := json.Unmarshal(msg.Data, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if decoded.TenantID != "tenant-1" || decoded.OccurredAt.IsZero() {
		t.Fatalf("unexpected decoded envelope: %+v", decoded)
	}
}

func TestBuildMessage_RejectsMissingFields(t *testing.T) {
	if _, err := BuildMessage(context.Background(), "", Envelope{EventID: "1", TenantID: "t"}); err == nil {
		t.Fatal("expected error for missing subject")
	}
	if _, err := BuildMessage(context.Background(), "stravin.test", Envelope{TenantID: "t"}); err == nil {
		t.Fatal("expected error for missing event_id")
	}
	if _, err := BuildMessage(context.Background(), "stravin.test", Envelope{EventID: "1"}); err == nil {
		t.Fatal("expected error for missing tenant_id")
	}
}
