// Package telemetry bootstraps OpenTelemetry tracing, metrics, OTLP logs, and structured slog logging.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/credentials"

	"stravin.dev/platform/pkg/transport"
)

const defaultMetricExportInterval = 10 * time.Second

// DefaultDurationBucketBoundaries provides explicit second-scale histogram buckets
// for *_duration_seconds and http.server.request.duration metrics.
var DefaultDurationBucketBoundaries = []float64{
	0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10,
}

// Config controls OpenTelemetry and slog initialization.
type Config struct {
	ServiceName          string
	ServiceVersion       string
	LogLevel             slog.Level
	LogWriter            io.Writer
	OTLPEndpoint         string
	OTLPTLSCAFile        string
	OTLPTLSCertFile      string
	OTLPTLSKeyFile       string
	OTLPTLSServerName    string
	OTLPAllowInsecure    bool
	MetricExportInterval time.Duration
}

// Provider holds initialized OTel providers and the service logger.
type Provider struct {
	Logger         *slog.Logger
	TracerProvider *sdktrace.TracerProvider
	MeterProvider  *sdkmetric.MeterProvider
	LoggerProvider *sdklog.LoggerProvider
}

// SetDefaultPropagator configures the global W3C TraceContext + Baggage propagator.
func SetDefaultPropagator() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}

// DurationHistogramView applies second-scale bucket boundaries to duration histograms.
func DurationHistogramView() sdkmetric.View {
	return func(inst sdkmetric.Instrument) (sdkmetric.Stream, bool) {
		if inst.Kind != sdkmetric.InstrumentKindHistogram {
			return sdkmetric.Stream{}, false
		}
		if strings.HasSuffix(inst.Name, "_duration_seconds") || inst.Name == "http.server.request.duration" {
			return sdkmetric.Stream{
				Name:        inst.Name,
				Description: inst.Description,
				Unit:        inst.Unit,
				Aggregation: sdkmetric.AggregationExplicitBucketHistogram{
					Boundaries: append([]float64(nil), DefaultDurationBucketBoundaries...),
				},
			}, true
		}
		return sdkmetric.Stream{}, false
	}
}

// Bootstrap initializes W3C propagation, tracing, metrics, OTLP logs, and a trace-correlated slog logger.
// When OTEL_EXPORTER_OTLP_ENDPOINT (or Config.OTLPEndpoint) is empty, it initializes fast local providers
// with zero network calls.
func Bootstrap(ctx context.Context, cfg Config) (*Provider, error) {
	if cfg.ServiceName == "" {
		cfg.ServiceName = "stravin-platform"
	}
	if cfg.ServiceVersion == "" {
		cfg.ServiceVersion = "dev"
	}
	writer := cfg.LogWriter
	if writer == nil {
		writer = os.Stdout
	}
	interval := cfg.MetricExportInterval
	if interval <= 0 {
		interval = defaultMetricExportInterval
	}

	res, err := resource.New(
		ctx,
		resource.WithAttributes(
			semconv.ServiceName(cfg.ServiceName),
			semconv.ServiceVersion(cfg.ServiceVersion),
		),
	)
	if err != nil {
		return nil, err
	}

	rawEndpoint := strings.TrimSpace(cfg.OTLPEndpoint)
	if rawEndpoint == "" {
		rawEndpoint = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	}

	traceOpts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	metricOpts := []sdkmetric.Option{
		sdkmetric.WithResource(res),
		sdkmetric.WithView(DurationHistogramView()),
	}
	logOpts := []sdklog.LoggerProviderOption{sdklog.WithResource(res)}

	otlpEnabled := rawEndpoint != ""
	if otlpEnabled {
		endpoint, useInsecure, resolveErr := resolveOTLPEndpoint(rawEndpoint, cfg.OTLPAllowInsecure)
		if resolveErr != nil {
			return nil, resolveErr
		}

		traceExpOpts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(endpoint)}
		metricExpOpts := []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpoint(endpoint)}
		logExpOpts := []otlploggrpc.Option{otlploggrpc.WithEndpoint(endpoint)}
		if useInsecure {
			traceExpOpts = append(traceExpOpts, otlptracegrpc.WithInsecure())
			metricExpOpts = append(metricExpOpts, otlpmetricgrpc.WithInsecure())
			logExpOpts = append(logExpOpts, otlploggrpc.WithInsecure())
		} else {
			tlsCfg, tlsErr := transport.LoadClientTLSConfig(transport.TLSConfig{
				CAFile:     firstNonEmpty(cfg.OTLPTLSCAFile, os.Getenv("OTEL_EXPORTER_OTLP_CERTIFICATE")),
				CertFile:   firstNonEmpty(cfg.OTLPTLSCertFile, os.Getenv("OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE")),
				KeyFile:    firstNonEmpty(cfg.OTLPTLSKeyFile, os.Getenv("OTEL_EXPORTER_OTLP_CLIENT_KEY")),
				ServerName: firstNonEmpty(cfg.OTLPTLSServerName, os.Getenv("STRAVIN_OTLP_TLS_SERVER_NAME")),
			})
			if tlsErr != nil {
				return nil, fmt.Errorf("init otlp tls credentials: %w", tlsErr)
			}
			creds := credentials.NewTLS(tlsCfg)
			traceExpOpts = append(traceExpOpts, otlptracegrpc.WithTLSCredentials(creds))
			metricExpOpts = append(metricExpOpts, otlpmetricgrpc.WithTLSCredentials(creds))
			logExpOpts = append(logExpOpts, otlploggrpc.WithTLSCredentials(creds))
		}

		traceExp, err := otlptracegrpc.New(ctx, traceExpOpts...)
		if err != nil {
			return nil, fmt.Errorf("init otlp trace exporter: %w", err)
		}
		traceOpts = append(traceOpts, sdktrace.WithBatcher(traceExp))

		metricExp, err := otlpmetricgrpc.New(ctx, metricExpOpts...)
		if err != nil {
			_ = traceExp.Shutdown(ctx)
			return nil, fmt.Errorf("init otlp metric exporter: %w", err)
		}
		metricOpts = append(metricOpts, sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(metricExp, sdkmetric.WithInterval(interval)),
		))

		logExp, err := otlploggrpc.New(ctx, logExpOpts...)
		if err != nil {
			_ = traceExp.Shutdown(ctx)
			_ = metricExp.Shutdown(ctx)
			return nil, fmt.Errorf("init otlp log exporter: %w", err)
		}
		logOpts = append(logOpts, sdklog.WithProcessor(sdklog.NewBatchProcessor(logExp)))
	}

	tp := sdktrace.NewTracerProvider(traceOpts...)
	mp := sdkmetric.NewMeterProvider(metricOpts...)
	lp := sdklog.NewLoggerProvider(logOpts...)

	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	otel.SetLoggerProvider(lp)
	SetDefaultPropagator()

	registerServiceInfo(mp, cfg.ServiceName, cfg.ServiceVersion)

	jsonHandler := &traceContextHandler{
		next: slog.NewJSONHandler(writer, &slog.HandlerOptions{
			Level: cfg.LogLevel,
		}),
	}
	var rootHandler slog.Handler = jsonHandler
	if otlpEnabled {
		otelHandler := otelslog.NewHandler(cfg.ServiceName, otelslog.WithLoggerProvider(lp))
		rootHandler = &fanoutHandler{handlers: []slog.Handler{jsonHandler, otelHandler}}
	}

	logger := slog.New(rootHandler).With("service", cfg.ServiceName, "version", cfg.ServiceVersion)

	return &Provider{
		Logger:         logger,
		TracerProvider: tp,
		MeterProvider:  mp,
		LoggerProvider: lp,
	}, nil
}

// Shutdown flushes and shuts down tracing, metrics, and log providers.
func (p *Provider) Shutdown(ctx context.Context) error {
	var errs []error
	if p.TracerProvider != nil {
		if err := p.TracerProvider.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.MeterProvider != nil {
		if err := p.MeterProvider.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.LoggerProvider != nil {
		if err := p.LoggerProvider.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func resolveOTLPEndpoint(raw string, cfgAllowInsecure bool) (string, bool, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	envInsecure := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_INSECURE"))
	allowInsecure := cfgAllowInsecure || strings.EqualFold(envInsecure, "true") || envInsecure == "1"

	if after, ok := strings.CutPrefix(trimmed, "http://"); ok {
		if !allowInsecure {
			return "", false, fmt.Errorf("telemetry: insecure OTLP endpoint %q requires OTEL_EXPORTER_OTLP_INSECURE=true (use https:// with TLS 1.3 in production)", raw)
		}
		return after, true, nil
	}
	if after, ok := strings.CutPrefix(trimmed, "https://"); ok {
		return after, false, nil
	}
	return trimmed, allowInsecure, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func registerServiceInfo(mp *sdkmetric.MeterProvider, serviceName, serviceVersion string) {
	meter := mp.Meter(serviceName)
	gauge, err := meter.Int64ObservableGauge(
		"stravin_service_info",
		metric.WithDescription("Static service liveness/info gauge (always 1 when running)"),
	)
	if err != nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("service", serviceName),
		attribute.String("version", serviceVersion),
	)
	_, _ = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		o.ObserveInt64(gauge, 1, attrs)
		return nil
	}, gauge)
}

type traceContextHandler struct {
	next slog.Handler
}

func (h *traceContextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *traceContextHandler) Handle(ctx context.Context, rec slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		cloned := rec.Clone()
		cloned.AddAttrs(
			slog.String("trace_id", sc.TraceID().String()),
			slog.String("span_id", sc.SpanID().String()),
		)
		return h.next.Handle(ctx, cloned)
	}
	return h.next.Handle(ctx, rec)
}

func (h *traceContextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &traceContextHandler{next: h.next.WithAttrs(attrs)}
}

func (h *traceContextHandler) WithGroup(name string) slog.Handler {
	return &traceContextHandler{next: h.next.WithGroup(name)}
}

type fanoutHandler struct {
	handlers []slog.Handler
}

func (h *fanoutHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, sub := range h.handlers {
		if sub.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (h *fanoutHandler) Handle(ctx context.Context, rec slog.Record) error {
	var errs []error
	for _, sub := range h.handlers {
		if sub.Enabled(ctx, rec.Level) {
			if err := sub.Handle(ctx, rec.Clone()); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (h *fanoutHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]slog.Handler, len(h.handlers))
	for i, sub := range h.handlers {
		next[i] = sub.WithAttrs(attrs)
	}
	return &fanoutHandler{handlers: next}
}

func (h *fanoutHandler) WithGroup(name string) slog.Handler {
	next := make([]slog.Handler, len(h.handlers))
	for i, sub := range h.handlers {
		next[i] = sub.WithGroup(name)
	}
	return &fanoutHandler{handlers: next}
}
