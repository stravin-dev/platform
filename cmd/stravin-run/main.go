package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
)

func main() {
	if err := runServer(); err != nil {
		slog.Error("stravin-run failed", "err", err)
		os.Exit(1)
	}
}

func runServer() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-run",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var store run.Store = run.NewMemoryStore()
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		pool, poolErr := db.NewPool(ctx, db.Config{DSN: dsn})
		if poolErr != nil {
			return poolErr
		}
		defer pool.Close()
		store = run.NewPostgresStore(pool)
		tp.Logger.Info("connected to Geo-Ready Postgres store")
	}

	addr := envOr("STRAVIN_RUN_ADDR", ":8083")
	baseURL := envOr("STRAVIN_RUN_BASE_URL", "http://127.0.0.1"+addr)

	var opts []run.ServiceOption
	opts = append(opts, run.WithBaseURL(baseURL))

	if blobDir := os.Getenv("STRAVIN_RUN_BLOB_DIR"); blobDir != "" {
		var blobOpts []run.LocalBlobOption
		if secret := os.Getenv("STRAVIN_RUN_BLOB_SIGNING_SECRET"); secret != "" {
			blobOpts = append(blobOpts, run.WithBlobSigningSecret([]byte(secret)))
		}
		localBlobs, bErr := run.NewLocalBlobStorage(blobDir, baseURL, blobOpts...)
		if bErr != nil {
			return bErr
		}
		opts = append(opts, run.WithBlobStorage(localBlobs))
		tp.Logger.Info("configured local loopback blob storage", "dir", blobDir)
	} else if s3Bucket := os.Getenv("STRAVIN_RUN_S3_BUCKET"); s3Bucket != "" {
		s3Blobs := run.NewS3PresignedBlobStorage(
			os.Getenv("STRAVIN_RUN_S3_ENDPOINT"),
			s3Bucket,
			envOr("STRAVIN_RUN_S3_REGION", run.DefaultHomeRegion),
			envOr("STRAVIN_RUN_S3_ACCESS_KEY", "local-dev"),
			[]byte(envOr("STRAVIN_RUN_S3_SECRET_KEY", "local-dev-secret")),
		)
		opts = append(opts, run.WithBlobStorage(s3Blobs))
		tp.Logger.Info("configured S3 presigned blob storage", "bucket", s3Bucket)
	}

	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, pub, natsErr := events.Connect(natsURL)
		if natsErr != nil {
			return natsErr
		}
		defer nc.Close()
		opts = append(opts, run.WithEventPublisher(pub))
		tp.Logger.Info("connected to NATS JetStream", "url", natsURL)
	}

	var temporalClient client.Client
	temporalAddr := resolveTemporalAddress(os.Getenv)
	if temporalAddr != "" {
		dialOpts, optErr := newTemporalClientOptions(temporalAddr, envOr("TEMPORAL_NAMESPACE", "default"))
		if optErr != nil {
			return optErr
		}
		tc, tErr := client.Dial(dialOpts)
		if tErr != nil {
			return tErr
		}
		defer tc.Close()
		temporalClient = tc
		opts = append(opts, run.WithOrchestrator(run.NewTemporalOrchestrator(tc, run.TaskQueueRunDAG)))
	}

	svc := run.NewService(store, opts...)

	if temporalClient != nil {
		w := worker.New(temporalClient, run.TaskQueueRunDAG, worker.Options{})
		w.RegisterWorkflow(run.ExecuteDAGWorkflow)
		w.RegisterActivity(svc.NewDAGActivities())
		go func() {
			if wErr := w.Run(worker.InterruptCh()); wErr != nil {
				tp.Logger.Error("temporal worker stopped", "err", wErr)
			}
		}()
		tp.Logger.Info("connected to Temporal orchestrator", "addr", temporalAddr)
	} else {
		tp.Logger.Warn("TEMPORAL_ADDRESS not set; using InProcessOrchestrator fallback")
	}

	var handlerOpts []run.HandlerOption
	if authURL := strings.TrimSpace(os.Getenv("STRAVIN_AUTH_URL")); authURL != "" {
		handlerOpts = append(handlerOpts, run.WithRBACChecker(rbac.NewHTTPChecker(authURL, nil)))
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           telemetry.HTTPMiddleware("stravin-run", run.NewHandler(svc, handlerOpts...)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-run", "addr", addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func newTemporalClientOptions(hostPort, namespace string) (client.Options, error) {
	tracingInterceptor, err := telemetry.NewTemporalTracingInterceptor()
	if err != nil {
		return client.Options{}, err
	}
	return client.Options{
		HostPort:       hostPort,
		Namespace:      namespace,
		Interceptors:   []interceptor.ClientInterceptor{tracingInterceptor},
		MetricsHandler: telemetry.NewTemporalMetricsHandler(),
	}, nil
}

func resolveTemporalAddress(getenv func(string) string) string {
	if addr := strings.TrimSpace(getenv("TEMPORAL_ADDRESS")); addr != "" {
		return addr
	}
	return strings.TrimSpace(getenv("TEMPORAL_ADDR"))
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
