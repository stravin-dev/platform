// Package events provides NATS JetStream publishing with standard Stravin event envelopes,
// deterministic Nats-Msg-Id deduplication, and W3C traceparent propagation.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/propagation"
)

const (
	// HeaderMsgID is the NATS JetStream deduplication header.
	HeaderMsgID = nats.MsgIdHdr
	// HeaderTraceparent carries W3C Trace Context across async boundaries.
	HeaderTraceparent = "traceparent"
)

// Envelope is the standard async event payload published across STRAVIN_* JetStream streams.
type Envelope struct {
	EventID     string          `json:"event_id"`
	EventType   string          `json:"event_type"`
	TenantID    string          `json:"tenant_id"`
	RepoID      string          `json:"repo_id,omitempty"`
	ActorID     string          `json:"actor_id,omitempty"`
	Traceparent string          `json:"traceparent,omitempty"`
	OccurredAt  time.Time       `json:"occurred_at"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// Publisher abstracts JetStream publishing for clean testing and dependency inversion.
type Publisher interface {
	Publish(ctx context.Context, subject string, env Envelope) error
}

// JetStreamPublisher adapts nats.go's jetstream.JetStream to Publisher.
type JetStreamPublisher struct {
	js jetstream.JetStream
}

// NewJetStreamPublisher wraps an existing jetstream.JetStream instance.
func NewJetStreamPublisher(js jetstream.JetStream) *JetStreamPublisher {
	return &JetStreamPublisher{js: js}
}

// JetStream returns the underlying jetstream.JetStream handle.
func (p *JetStreamPublisher) JetStream() jetstream.JetStream {
	if p == nil {
		return nil
	}
	return p.js
}

// EnsureStream idempotently creates or updates a JetStream stream so publishers and consumers bind cleanly on startup.
func EnsureStream(ctx context.Context, js jetstream.JetStream, name string, subjects []string) error {
	if js == nil {
		return nil
	}
	if _, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:     name,
		Subjects: subjects,
	}); err != nil {
		return fmt.Errorf("ensure jetstream stream %s: %w", name, err)
	}
	return nil
}

// Connect establishes a NATS connection and returns both the connection and a JetStreamPublisher.
func Connect(url string, opts ...nats.Option) (*nats.Conn, *JetStreamPublisher, error) {
	nc, err := nats.Connect(url, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("connect nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, fmt.Errorf("init jetstream: %w", err)
	}
	return nc, NewJetStreamPublisher(js), nil
}

// BuildMessage constructs a validated NATS message with Nats-Msg-Id and W3C traceparent headers.
func BuildMessage(ctx context.Context, subject string, env Envelope) (*nats.Msg, error) {
	if strings.TrimSpace(subject) == "" {
		return nil, fmt.Errorf("event subject is required")
	}
	if strings.TrimSpace(env.EventID) == "" {
		return nil, fmt.Errorf("event_id is required")
	}
	if strings.TrimSpace(env.TenantID) == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	if env.OccurredAt.IsZero() {
		env.OccurredAt = time.Now().UTC()
	}

	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	if tp := carrier.Get(HeaderTraceparent); tp != "" && env.Traceparent == "" {
		env.Traceparent = tp
	}

	body, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("marshal event envelope: %w", err)
	}

	msg := nats.NewMsg(subject)
	msg.Data = body
	msg.Header.Set(HeaderMsgID, env.EventID)
	if env.Traceparent != "" {
		msg.Header.Set(HeaderTraceparent, env.Traceparent)
	}
	return msg, nil
}

// Publish serializes env and publishes it to JetStream with deduplication and trace headers.
func (p *JetStreamPublisher) Publish(ctx context.Context, subject string, env Envelope) error {
	msg, err := BuildMessage(ctx, subject, env)
	if err != nil {
		return err
	}
	if _, err := p.js.PublishMsg(ctx, msg); err != nil {
		return fmt.Errorf("jetstream publish %s: %w", subject, err)
	}
	return nil
}
