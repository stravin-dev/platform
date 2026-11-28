package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

func TestNewTemporalTracingInterceptor_PropagatesTraceContext(t *testing.T) {
	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	otel.SetTracerProvider(tp)
	SetDefaultPropagator()

	ti, err := NewTemporalTracingInterceptor()
	if err != nil {
		t.Fatalf("NewTemporalTracingInterceptor() error: %v", err)
	}
	if ti == nil {
		t.Fatal("expected non-nil tracing interceptor")
	}

	var activitySpanCtx trace.SpanContext
	testActivity := func(ctx context.Context) (string, error) {
		activitySpanCtx = trace.SpanContextFromContext(ctx)
		return activitySpanCtx.TraceID().String(), nil
	}
	testWorkflow := func(ctx workflow.Context) (string, error) {
		ao := workflow.ActivityOptions{
			StartToCloseTimeout: 10 * 1e9,
		}
		ctx = workflow.WithActivityOptions(ctx, ao)
		var out string
		if err := workflow.ExecuteActivity(ctx, testActivity).Get(ctx, &out); err != nil {
			return "", err
		}
		return out, nil
	}

	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{
		Interceptors: []interceptor.WorkerInterceptor{ti},
	})
	env.RegisterWorkflow(testWorkflow)
	env.RegisterActivity(testActivity)

	env.ExecuteWorkflow(testWorkflow)
	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}

	var gotTraceID string
	if err := env.GetWorkflowResult(&gotTraceID); err != nil {
		t.Fatalf("GetWorkflowResult() error: %v", err)
	}
	if !activitySpanCtx.IsValid() {
		t.Fatal("expected valid SpanContext inside activity")
	}
	if gotTraceID != activitySpanCtx.TraceID().String() {
		t.Fatalf("activity trace_id mismatch: got %q, want %q", gotTraceID, activitySpanCtx.TraceID().String())
	}

	spans := spanExporter.GetSpans()
	if len(spans) < 2 {
		t.Fatalf("expected at least 2 Temporal spans (workflow + activity), got %d", len(spans))
	}
	var matchingTraceSpans int
	for _, sp := range spans {
		if sp.SpanContext.TraceID() == activitySpanCtx.TraceID() {
			matchingTraceSpans++
		}
	}
	if matchingTraceSpans < 2 {
		t.Fatalf("expected workflow and activity spans to share trace_id %s, found %d matching spans out of %d",
			activitySpanCtx.TraceID(), matchingTraceSpans, len(spans))
	}
}

func TestNewTemporalMetricsHandler(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	otel.SetMeterProvider(mp)

	handler := NewTemporalMetricsHandler()
	if handler == nil {
		t.Fatal("expected non-nil temporal metrics handler")
	}

	handler.Counter("stravin_temporal_test_counter").Inc(1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "stravin_temporal_test_counter" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected stravin_temporal_test_counter metric to be recorded")
	}
}
