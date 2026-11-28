package telemetry

import (
	"context"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type natsHeaderCarrier struct {
	hdr nats.Header
}

func (c natsHeaderCarrier) Get(key string) string {
	if c.hdr == nil {
		return ""
	}
	return c.hdr.Get(key)
}

func (c natsHeaderCarrier) Set(key, value string) {
	if c.hdr == nil {
		return
	}
	c.hdr.Set(key, value)
}

func (c natsHeaderCarrier) Keys() []string {
	if c.hdr == nil {
		return nil
	}
	keys := make([]string, 0, len(c.hdr))
	for k := range c.hdr {
		keys = append(keys, k)
	}
	return keys
}

// InjectNATS injects W3C traceparent and baggage headers from ctx into hdr.
func InjectNATS(ctx context.Context, hdr nats.Header) {
	if hdr == nil {
		return
	}
	otel.GetTextMapPropagator().Inject(ctx, natsHeaderCarrier{hdr: hdr})
}

// ExtractNATS extracts W3C traceparent and baggage headers from hdr into ctx.
func ExtractNATS(ctx context.Context, hdr nats.Header) context.Context {
	if len(hdr) == 0 {
		return ctx
	}
	return otel.GetTextMapPropagator().Extract(ctx, natsHeaderCarrier{hdr: hdr})
}

// RecordEventConsumed increments stravin_events_consumed_total with stream, subject, and outcome attributes.
func RecordEventConsumed(ctx context.Context, stream, subject, outcome string) {
	counter, err := otel.Meter("stravin-events").Int64Counter(
		"stravin_events_consumed_total",
		metric.WithDescription("Total NATS JetStream events consumed by Stravin platform services"),
	)
	if err != nil {
		return
	}
	counter.Add(ctx, 1, metric.WithAttributes(
		attribute.String("stream", stream),
		attribute.String("subject", subject),
		attribute.String("outcome", outcome),
	))
}
