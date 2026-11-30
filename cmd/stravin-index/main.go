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

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"stravin.dev/platform/internal/index"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stravin-index failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-index",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	engine := index.NewEngine()
	internalToken := strings.TrimSpace(os.Getenv(review.EnvInternalGRPCToken))

	var coreSource index.CoreSource
	coreAddr := strings.TrimSpace(os.Getenv("STRAVIN_CORE_GRPC_ADDR"))
	if coreAddr == "" {
		coreAddr = strings.TrimSpace(os.Getenv("STRAVIN_CORE_NODE_ADDR"))
	}
	if coreAddr != "" {
		// shortcut: insecure transport for local Docker/dev; production uses Cilium eBPF WireGuard/SPIFFE mTLS.
		conn, dialErr := grpc.NewClient(coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if dialErr != nil {
			return dialErr
		}
		defer func() { _ = conn.Close() }()
		gitClient := review.NewCoreGitDataClient(conn, review.WithInternalGRPCToken(internalToken))
		coreSource = index.NewCoreGitSource(gitClient)
		tp.Logger.Info("configured Core GitData gRPC source", "addr", coreAddr)
	}

	var ingestorOpts []index.IngestorOption
	if reviewURL := strings.TrimSpace(os.Getenv("STRAVIN_REVIEW_URL")); reviewURL != "" {
		catalog := index.NewHTTPReviewCatalogResolver(reviewURL, internalToken, nil)
		ingestorOpts = append(ingestorOpts, index.WithCatalogResolver(catalog))
		tp.Logger.Info("configured review catalog resolver", "url", reviewURL)
	}
	if rawTenants := strings.TrimSpace(os.Getenv("STRAVIN_INDEX_BACKFILL_TENANTS")); rawTenants != "" {
		ingestorOpts = append(ingestorOpts, index.WithBackfillTenants(strings.Split(rawTenants, ",")...))
	}

	ingestor := index.NewIngestor(engine, coreSource, ingestorOpts...)

	if coreSource != nil {
		go func() {
			if bErr := ingestor.Backfill(ctx, tp.Logger); bErr != nil && !errors.Is(bErr, context.Canceled) {
				tp.Logger.Warn("startup code search backfill failed", "err", bErr)
			}
		}()
	}

	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, nErr := nats.Connect(natsURL)
		if nErr != nil {
			return nErr
		}
		defer nc.Close()

		js, jsErr := jetstream.New(nc)
		if jsErr != nil {
			return jsErr
		}
		go func() {
			for {
				subErr := ingestor.SubscribeJetStream(ctx, js, tp.Logger)
				if subErr == nil || errors.Is(subErr, context.Canceled) || ctx.Err() != nil {
					return
				}
				tp.Logger.Warn("STRAVIN_CORE jetstream consumer retry", "err", subErr)
				select {
				case <-ctx.Done():
					return
				case <-time.After(3 * time.Second):
				}
			}
		}()
		tp.Logger.Info("connected to NATS JetStream for STRAVIN_CORE ingestion", "url", natsURL)
	}

	var handlerOpts []index.HandlerOption
	if authURL := os.Getenv("STRAVIN_AUTH_URL"); authURL != "" {
		handlerOpts = append(handlerOpts, index.WithRBACChecker(rbac.NewHTTPChecker(authURL, nil)))
	}

	addr := envOr("STRAVIN_INDEX_ADDR", ":8087")
	srv := &http.Server{
		Addr:              addr,
		Handler:           telemetry.HTTPMiddleware("stravin-index", index.NewHandler(engine, handlerOpts...)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-index", "addr", addr)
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

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
