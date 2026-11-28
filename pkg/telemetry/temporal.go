package telemetry

import (
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"
)

// NewTemporalTracingInterceptor creates an OpenTelemetry tracing interceptor for
// Temporal clients and workers so W3C traceparent propagates across HTTP/NATS,
// Temporal workflows, child workflows, and activities.
func NewTemporalTracingInterceptor() (interceptor.Interceptor, error) {
	return opentelemetry.NewTracingInterceptor(opentelemetry.TracerOptions{})
}

// NewTemporalMetricsHandler creates an OpenTelemetry metrics handler for
// Temporal SDK client and worker metrics using the global MeterProvider.
func NewTemporalMetricsHandler() client.MetricsHandler {
	return opentelemetry.NewMetricsHandler(opentelemetry.MetricsHandlerOptions{
		UseMonotonicCounters: true,
	})
}
