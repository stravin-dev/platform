package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestBootstrapAndShutdownOffline(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	var buf bytes.Buffer
	p, err := Bootstrap(context.Background(), Config{
		ServiceName:    "stravin-test",
		ServiceVersion: "0.1.0",
		LogLevel:       slog.LevelInfo,
		LogWriter:      &buf,
	})
	if err != nil {
		t.Fatalf("Bootstrap() error: %v", err)
	}
	if p.LoggerProvider == nil {
		t.Fatal("expected LoggerProvider to be initialized")
	}

	ctx, span := p.TracerProvider.Tracer("test").Start(context.Background(), "op")
	wantTraceID := span.SpanContext().TraceID().String()
	wantSpanID := span.SpanContext().SpanID().String()
	p.Logger.InfoContext(ctx, "service booted")
	span.End()

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("unmarshal log json: %v (raw=%s)", err, buf.String())
	}
	if rec["service"] != "stravin-test" {
		t.Fatalf("expected service=stravin-test, got %v", rec["service"])
	}
	if rec["trace_id"] != wantTraceID {
		t.Fatalf("expected trace_id=%s, got %v", wantTraceID, rec["trace_id"])
	}
	if rec["span_id"] != wantSpanID {
		t.Fatalf("expected span_id=%s, got %v", wantSpanID, rec["span_id"])
	}

	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
}

func TestBootstrapWithOTLPEndpointAndShutdown(t *testing.T) {
	var buf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	p, err := Bootstrap(ctx, Config{
		ServiceName:          "stravin-otlp-test",
		ServiceVersion:       "1.2.3",
		LogLevel:             slog.LevelInfo,
		LogWriter:            &buf,
		OTLPEndpoint:         "http://127.0.0.1:1",
		MetricExportInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("Bootstrap() with OTLP endpoint error: %v", err)
	}
	if p.TracerProvider == nil || p.MeterProvider == nil || p.LoggerProvider == nil {
		t.Fatal("expected all three OTel providers to be non-nil")
	}

	spanCtx, span := p.TracerProvider.Tracer("test").Start(ctx, "otlp-op")
	p.Logger.InfoContext(spanCtx, "correlated otlp log")
	span.End()

	if !strings.Contains(buf.String(), `"trace_id"`) {
		t.Fatalf("expected trace_id in stdout json fanout log, got %s", buf.String())
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer shutdownCancel()
	// Shutdown may return a connection refused / deadline error against port 1,
	// which is acceptable as long as it terminates cleanly without hanging or panicking.
	_ = p.Shutdown(shutdownCtx)
}

func TestHTTPMiddlewareSpansMetricsAndPropagation(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	metricReader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(metricReader),
		sdkmetric.WithView(DurationHistogramView()),
	)
	defer func() { _ = mp.Shutdown(context.Background()) }()

	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	SetDefaultPropagator()

	// Create an upstream parent span and inject its traceparent into the incoming HTTP request.
	parentCtx, parentSpan := tp.Tracer("caller").Start(context.Background(), "caller-op")
	wantTraceID := parentSpan.SpanContext().TraceID().String()

	var handlerSpanCtx trace.SpanContext
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerSpanCtx = trace.SpanContextFromContext(r.Context())
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("ok"))
	})

	h := HTTPMiddleware("stravin-review", inner)

	req := httptest.NewRequest(http.MethodPost, "/v1/repos/acme/app/pulls", nil)
	InjectHTTP(parentCtx, req)
	parentSpan.End()

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rr.Code)
	}
	if rr.Header().Get("X-Trace-Id") != wantTraceID {
		t.Fatalf("expected X-Trace-Id=%s, got %q", wantTraceID, rr.Header().Get("X-Trace-Id"))
	}
	if !handlerSpanCtx.IsValid() || handlerSpanCtx.TraceID().String() != wantTraceID {
		t.Fatalf("expected handler span in trace %s, got %v", wantTraceID, handlerSpanCtx)
	}

	spans := spanExporter.GetSpans()
	var foundServerSpan bool
	for _, s := range spans {
		if s.Name == "POST /v1/repos/acme/app/pulls" && s.SpanKind == trace.SpanKindServer {
			foundServerSpan = true
			if s.SpanContext.TraceID().String() != wantTraceID {
				t.Fatalf("server span trace_id=%s, want %s", s.SpanContext.TraceID(), wantTraceID)
			}
		}
	}
	if !foundServerSpan {
		t.Fatalf("expected server span for POST /v1/repos/acme/app/pulls, got %d spans", len(spans))
	}

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	seenMetrics := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seenMetrics[m.Name] = true
		}
	}
	if !seenMetrics["stravin_http_requests_total"] {
		t.Fatalf("expected stravin_http_requests_total metric, saw %v", seenMetrics)
	}
	if !seenMetrics["stravin_http_request_duration_seconds"] {
		t.Fatalf("expected stravin_http_request_duration_seconds metric, saw %v", seenMetrics)
	}
}

func TestNewHTTPClientPropagatesTraceparent(t *testing.T) {
	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()
	otel.SetTracerProvider(tp)
	SetDefaultPropagator()

	var receivedTraceparent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedTraceparent = r.Header.Get("Traceparent")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewHTTPClient(5 * time.Second)
	ctx, span := tp.Tracer("web").Start(context.Background(), "outgoing")
	wantTraceID := span.SpanContext().TraceID().String()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/ping", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := client.Do(req)
	span.End()
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	_ = resp.Body.Close()

	if !strings.Contains(receivedTraceparent, wantTraceID) {
		t.Fatalf("expected outgoing traceparent containing %s, got %q", wantTraceID, receivedTraceparent)
	}
}

func TestNATSInjectExtractAndEventMetric(t *testing.T) {
	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	metricReader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	SetDefaultPropagator()

	ctx, span := tp.Tracer("pub").Start(context.Background(), "publish-event")
	wantTraceID := span.SpanContext().TraceID().String()

	hdr := nats.Header{}
	InjectNATS(ctx, hdr)
	span.End()

	if hdr.Get("traceparent") == "" {
		t.Fatal("expected traceparent header on NATS headers")
	}

	extractedCtx := ExtractNATS(context.Background(), hdr)
	gotSC := trace.SpanContextFromContext(extractedCtx)
	if !gotSC.IsValid() || gotSC.TraceID().String() != wantTraceID {
		t.Fatalf("expected extracted trace_id=%s, got %v", wantTraceID, gotSC)
	}

	RecordEventConsumed(extractedCtx, "STRAVIN_CORE", "stravin.core.default.ref.updated", "ack")

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "stravin_events_consumed_total" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected stravin_events_consumed_total metric")
	}
}
