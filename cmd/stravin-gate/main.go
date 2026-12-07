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

	"github.com/nats-io/nats.go/jetstream"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"

	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/transport"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stravin-gate failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-gate",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var store gate.Store = gate.NewMemoryStore()
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		pool, poolErr := db.NewPool(ctx, db.Config{DSN: dsn})
		if poolErr != nil {
			return poolErr
		}
		defer pool.Close()
		store = gate.NewPostgresStore(pool)
		tp.Logger.Info("connected to Geo-Ready Postgres store")
	}

	var opts []gate.ServiceOption
	var coreClient gate.CoreClient = gate.NewLocalCoreClient()
	var runClient gate.RunClient = gate.NewLocalRunClient()
	if runURL := os.Getenv("STRAVIN_RUN_URL"); runURL != "" {
		httpRunClient := gate.NewHTTPRunClient(runURL)
		httpRunClient.InternalToken = strings.TrimSpace(os.Getenv("STRAVIN_INTERNAL_GRPC_TOKEN"))
		runClient = httpRunClient
		opts = append(opts, gate.WithRunClient(runClient), gate.WithCommitChecksProvider(httpRunClient))
		tp.Logger.Info("configured Stravin Run HTTP client", "url", runURL)
	}
	if reviewURL := os.Getenv("STRAVIN_REVIEW_URL"); reviewURL != "" {
		reviewClient := gate.NewHTTPReviewClient(reviewURL)
		opts = append(opts,
			gate.WithReviewClient(reviewClient),
			gate.WithEligibilityProvider(reviewClient),
			gate.WithLiveEligibilityProvider(reviewClient),
			gate.WithPRContentProvider(reviewClient),
		)
		tp.Logger.Info("configured Stravin Review HTTP client", "url", reviewURL)
	}
	if valkeyAddr := os.Getenv("VALKEY_ADDR"); valkeyAddr != "" {
		evalCache, cacheErr := gate.NewValkeyEvalCache(gate.ValkeyEvalCacheConfig{Addr: valkeyAddr})
		if cacheErr != nil {
			return cacheErr
		}
		defer func() { _ = evalCache.Close() }()
		opts = append(opts, gate.WithEvalCache(evalCache))
		tp.Logger.Info("configured Valkey evaluation cache", "addr", valkeyAddr)
	}

	var (
		temporalClient client.Client
		temporalAddr   string
	)
	if temporalAddr = resolveTemporalAddr(os.Getenv); temporalAddr != "" {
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

		opts = append(opts, gate.WithOrchestrator(
			gate.NewTemporalSDKOrchestrator(tc, gate.TaskQueueGate, coreClient, runClient),
		))
	}

	var (
		js         jetstream.JetStream
		gateEvents *gate.GateEventPublisher
	)
	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, pub, natsErr := events.Connect(natsURL)
		if natsErr != nil {
			return natsErr
		}
		defer nc.Close()
		gateEvents = gate.NewGateEventPublisher(pub)
		opts = append(opts, gate.WithEventPublisher(pub))

		jsConn, jsErr := jetstream.New(nc)
		if jsErr != nil {
			return jsErr
		}
		js = jsConn
		tp.Logger.Info("connected to NATS JetStream", "url", natsURL)
	}

	var handlerOpts []gate.HandlerOption
	if authURL := os.Getenv("STRAVIN_AUTH_URL"); authURL != "" {
		rbacChecker := rbac.NewHTTPChecker(authURL, nil)
		opts = append(opts,
			gate.WithScopeAuthorizer(gate.NewRBACScopeAuthorizer(rbacChecker)),
			gate.WithPrincipalFactProvider(gate.NewHTTPPrincipalFactProvider(authURL, nil)),
			gate.WithTeamDirectory(gate.NewHTTPTeamDirectory(authURL, nil)),
		)
		handlerOpts = append(handlerOpts, gate.WithRBACChecker(rbacChecker))
	}

	var (
		auditAppender *gate.AuditAppender
		checkpointJob *gate.AuditCheckpointJob
		auditVerifier *gate.AuditVerifier
	)
	if auditStore, ok := store.(gate.AuditStore); ok {
		auditAppender = gate.NewAuditAppender(auditStore, gate.AuditAppenderConfig{
			ColdSink: gate.NewMemoryColdAuditSink(),
			Events:   gateEvents,
			Logger:   tp.Logger,
		})
		defer auditAppender.Close()
		opts = append(opts,
			gate.WithTerminalAuditSink(auditAppender),
			gate.WithConfigAuditSink(auditAppender),
		)

		var kmsSigner gate.KMSSigner = gate.NewLocalKMSSigner()
		var lockStore gate.ObjectLockStore = gate.NewMemoryObjectLockStore()
		if s3Endpoint := os.Getenv("STRAVIN_AUDIT_CHECKPOINT_S3_ENDPOINT"); s3Endpoint != "" {
			if s3Bucket := os.Getenv("STRAVIN_AUDIT_CHECKPOINT_S3_BUCKET"); s3Bucket != "" {
				if s3Store, s3Err := gate.NewS3ObjectLockStore(gate.S3ObjectLockStoreConfig{
					Endpoint:       s3Endpoint,
					Bucket:         s3Bucket,
					Region:         os.Getenv("STRAVIN_AUDIT_CHECKPOINT_S3_REGION"),
					AccessKey:      os.Getenv("AWS_ACCESS_KEY_ID"),
					SecretKey:      os.Getenv("AWS_SECRET_ACCESS_KEY"),
					ForcePathStyle: true,
				}); s3Err == nil {
					lockStore = s3Store
				}
			}
		}
		checkpointJob = gate.NewAuditCheckpointJob(auditStore, kmsSigner, lockStore, gate.AuditCheckpointJobConfig{
			Events: gateEvents,
			Logger: tp.Logger,
		})
		auditVerifier = gate.NewAuditVerifier(auditStore, kmsSigner, lockStore, gate.AuditVerifierConfig{
			Events: gateEvents,
			Logger: tp.Logger,
		})
		opts = append(opts, gate.WithAuditVerifier(auditVerifier))
	}

	jwksMgr, jwksErr := gate.NewJWKSManager(gate.MergeTokenIssuer, 3, nil)
	if jwksErr != nil {
		return jwksErr
	}
	opts = append(opts, gate.WithJWKSManager(jwksMgr))

	if coreAdminURL := strings.TrimSpace(os.Getenv("STRAVIN_CORE_ADMIN_URL")); coreAdminURL != "" {
		coreAdminClient := gate.NewHTTPCoreAdminClient(coreAdminURL, os.Getenv("STRAVIN_CORE_ADMIN_TOKEN"))
		policyPublisher := gate.NewPolicyPublisher(store, nil, jwksMgr, coreAdminClient)
		cutoverOrch := gate.NewCutoverOrchestrator(gate.CutoverOrchestratorConfig{
			Publisher: policyPublisher,
			AuditSink: auditAppender,
		})
		opts = append(opts,
			gate.WithPolicyPublisher(policyPublisher),
			gate.WithCutoverOrchestrator(cutoverOrch),
		)
		tp.Logger.Info("configured Core Admin API PolicyData publisher", "url", coreAdminURL)
	}

	if v := strings.TrimSpace(os.Getenv("STRAVIN_RULESETS_BYPASS_ENABLED")); strings.EqualFold(v, "true") || v == "1" {
		opts = append(opts, gate.WithBypassEnabled(true))
		tp.Logger.Info("rulesets.bypass_enabled feature flag enabled")
	}

	svc := gate.NewService(store, opts...)

	if temporalClient != nil {
		w := worker.New(temporalClient, gate.TaskQueueGate, worker.Options{})
		gate.RegisterTemporalWorker(w, coreClient, runClient, svc)
		if startErr := w.Start(); startErr != nil {
			return startErr
		}
		defer w.Stop()
		tp.Logger.Info("connected to Temporal orchestrator", "addr", temporalAddr, "task_queue", gate.TaskQueueGate)
	}

	if checkpointJob != nil {
		go func() {
			if err := checkpointJob.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				tp.Logger.Error("audit checkpoint job stopped", "err", err)
			}
		}()
	}
	if auditVerifier != nil {
		go func() {
			if err := auditVerifier.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				tp.Logger.Error("audit verifier job stopped", "err", err)
			}
		}()
	}

	if js != nil {
		consumer := gate.NewRunVerdictConsumer(svc, tp.Logger)
		go func() {
			if cErr := consumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
				tp.Logger.Error("STRAVIN_RUN verdict consumer stopped", "err", cErr)
			}
		}()
		if auditAppender != nil {
			coreVerdictConsumer := gate.NewCoreVerdictConsumer(auditAppender, nil, tp.Logger)
			go func() {
				if cErr := coreVerdictConsumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
					tp.Logger.Error("STRAVIN_CORE hook.verdict consumer stopped", "err", cErr)
				}
			}()
		}
	}

	addr := envOr("STRAVIN_GATE_ADDR", ":8084")
	srv := transport.NewHTTPServer(addr, telemetry.HTTPMiddleware("stravin-gate", gate.NewHandler(svc, handlerOpts...)))

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-gate", "addr", addr)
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

func resolveTemporalAddr(getenv func(string) string) string {
	if v := getenv("TEMPORAL_ADDRESS"); v != "" {
		return v
	}
	return getenv("TEMPORAL_ADDR")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
