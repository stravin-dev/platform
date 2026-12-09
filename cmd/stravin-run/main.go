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

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/transport"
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
		pgStore := run.NewPostgresStore(pool)
		if schemaErr := pgStore.EnsureSchema(ctx); schemaErr != nil {
			return schemaErr
		}
		store = pgStore
		tp.Logger.Info("connected to Geo-Ready Postgres store")
	}

	addr := envOr("STRAVIN_RUN_ADDR", ":8083")
	baseURL := envOr("STRAVIN_RUN_BASE_URL", "http://127.0.0.1"+addr)

	var opts []run.ServiceOption
	opts = append(opts, run.WithBaseURL(baseURL))

	if masterKey := os.Getenv("STRAVIN_RUN_SECRETS_MASTER_KEY"); masterKey != "" {
		secretCipher, cErr := run.NewAESGCMSecretCipher([]byte(masterKey))
		if cErr != nil {
			return cErr
		}
		opts = append(opts, run.WithSecretCipher(secretCipher))
		tp.Logger.Info("configured AES-256-GCM secret cipher from STRAVIN_RUN_SECRETS_MASTER_KEY")
	}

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
		s3Endpoint := os.Getenv("STRAVIN_RUN_S3_ENDPOINT")
		s3Blobs := run.NewS3PresignedBlobStorage(
			s3Endpoint,
			s3Bucket,
			envOr("STRAVIN_RUN_S3_REGION", run.DefaultHomeRegion),
			envOr("STRAVIN_RUN_S3_ACCESS_KEY", "local-dev"),
			[]byte(envOr("STRAVIN_RUN_S3_SECRET_KEY", "local-dev-secret")),
		)
		if ensureErr := s3Blobs.EnsureBucket(ctx); ensureErr != nil {
			tp.Logger.Warn("failed to ensure run s3 bucket on startup; will retry on first write", "endpoint", s3Endpoint, "bucket", s3Bucket, "err", ensureErr)
		}
		opts = append(opts, run.WithBlobStorage(s3Blobs))
		tp.Logger.Info("configured S3 blob storage", "endpoint", s3Endpoint, "bucket", s3Bucket)
	}

	var repoResolver run.RepoResolver
	if reviewURL := strings.TrimSpace(os.Getenv("STRAVIN_REVIEW_URL")); reviewURL != "" {
		repoResolver = run.NewHTTPReviewRepoResolver(reviewURL, nil)
		opts = append(opts, run.WithRepoResolver(repoResolver))
		tp.Logger.Info("configured review catalog resolver", "url", reviewURL)
	}

	var gitFetcher run.GitWorkflowFetcher
	coreAddr := strings.TrimSpace(os.Getenv("STRAVIN_CORE_GRPC_ADDR"))
	if coreAddr == "" {
		coreAddr = strings.TrimSpace(os.Getenv("STRAVIN_CORE_NODE_ADDR"))
	}
	if coreAddr != "" {
		conn, dialErr := transport.DialInternalGRPC(coreAddr)
		if dialErr != nil {
			return dialErr
		}
		defer func() { _ = conn.Close() }()
		gitFetcher = &coreGitWorkflowAdapter{
			client: review.NewCoreGitDataClient(
				conn,
				review.WithInternalGRPCToken(os.Getenv(review.EnvInternalGRPCToken)),
			),
		}
		opts = append(opts, run.WithGitWorkflowFetcher(gitFetcher))
		tp.Logger.Info("configured Core GitData gRPC client", "addr", coreAddr)
	}

	var js jetstream.JetStream
	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, pub, natsErr := events.Connect(natsURL)
		if natsErr != nil {
			return natsErr
		}
		defer nc.Close()
		opts = append(opts, run.WithEventPublisher(pub))

		jsConn, jsErr := jetstream.New(nc)
		if jsErr != nil {
			return jsErr
		}
		js = jsConn
		logStream := run.NewJetStreamLogStream(js, tp.Logger)
		if streamErr := logStream.EnsureStream(ctx); streamErr != nil {
			tp.Logger.Warn("failed to ensure STRAVIN_RUN_LOGS stream on startup; falling back to in-memory log broker", "err", streamErr)
		} else {
			opts = append(opts, run.WithLiveLogStream(logStream))
			tp.Logger.Info("configured JetStream live log stream", "stream", run.StreamRunLogs)
		}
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

	if js != nil && gitFetcher != nil {
		consumer := run.NewCoreRefConsumer(svc, gitFetcher, repoResolver, tp.Logger)
		go func() {
			for {
				cErr := consumer.StartJetStream(ctx, js)
				if cErr == nil || errors.Is(cErr, context.Canceled) || ctx.Err() != nil {
					return
				}
				tp.Logger.Warn("STRAVIN_CORE push consumer retry", "err", cErr)
				select {
				case <-ctx.Done():
					return
				case <-time.After(3 * time.Second):
				}
			}
		}()
		tp.Logger.Info("started STRAVIN_CORE push-event workflow consumer")
	}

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
	if internalTok := strings.TrimSpace(os.Getenv(review.EnvInternalGRPCToken)); internalTok != "" {
		handlerOpts = append(handlerOpts, run.WithInternalToken(internalTok))
	}

	srv := transport.NewHTTPServer(addr, telemetry.HTTPMiddleware("stravin-run", run.NewHandler(svc, handlerOpts...)))

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-run", "addr", addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := srv.Shutdown(shutdownCtx)
		svc.WaitBackground()
		return err
	case err := <-errCh:
		svc.WaitBackground()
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

type coreGitWorkflowAdapter struct {
	client *review.CoreGitDataClient
}

func (a *coreGitWorkflowAdapter) ListWorkflowTree(ctx context.Context, coreTenantID, coreRepoID, commitOID, dirPath string) (string, []run.WorkflowTreeEntry, error) {
	resp, err := a.client.ListTree(tenant.WithTenant(ctx, coreTenantID), &review.ListTreeRequest{
		TenantID:  coreTenantID,
		RepoID:    coreRepoID,
		CommitOID: commitOID,
		Path:      dirPath,
	})
	if err != nil {
		return "", nil, err
	}
	entries := make([]run.WorkflowTreeEntry, 0, len(resp.Entries))
	for _, e := range resp.Entries {
		entries = append(entries, run.WorkflowTreeEntry{
			Name: e.Name,
			Type: e.Type,
			OID:  e.OID,
		})
	}
	return resp.TreeOID, entries, nil
}

func (a *coreGitWorkflowAdapter) GetBlob(ctx context.Context, coreTenantID, coreRepoID, blobOID string, maxBytes uint64) ([]byte, error) {
	return a.client.GetBlob(tenant.WithTenant(ctx, coreTenantID), &review.GetBlobRequest{
		TenantID: coreTenantID,
		RepoID:   coreRepoID,
		BlobOID:  blobOID,
		MaxBytes: maxBytes,
	})
}

func (a *coreGitWorkflowAdapter) GetCommit(ctx context.Context, coreTenantID, coreRepoID, commitOID string) (run.CommitMetadata, error) {
	resp, err := a.client.GetCommitLog(tenant.WithTenant(ctx, coreTenantID), &review.GetCommitLogRequest{
		TenantID: coreTenantID,
		RepoID:   coreRepoID,
		Ref:      commitOID,
		Limit:    1,
	})
	if err != nil {
		return run.CommitMetadata{}, err
	}
	if len(resp.Commits) == 0 {
		return run.CommitMetadata{}, run.ErrNotFound
	}
	c := resp.Commits[0]
	msg := c.Subject
	if c.Body != "" {
		msg = msg + "\n\n" + c.Body
	}
	return run.CommitMetadata{
		Message:     msg,
		AuthorName:  c.AuthorName,
		AuthorEmail: c.AuthorEmail,
	}, nil
}
