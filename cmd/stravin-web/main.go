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

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/telemetry"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stravin-web failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-web",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var blobFetcher web.BlobFetcher
	if coreAddr := strings.TrimSpace(os.Getenv("STRAVIN_CORE_NODE_ADDR")); coreAddr != "" {
		// shortcut: insecure transport for local Docker/dev; production uses Cilium eBPF WireGuard/SPIFFE mTLS.
		conn, dialErr := grpc.NewClient(coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if dialErr != nil {
			return dialErr
		}
		defer func() { _ = conn.Close() }()
		blobFetcher = web.NewGitDataBlobFetcher(review.NewCoreGitDataClient(
			conn,
			review.WithInternalGRPCToken(os.Getenv(review.EnvInternalGRPCToken)),
		))
		tp.Logger.Info("configured Core GitData blob fetcher", "addr", coreAddr)
	}

	distDir := envOr("STRAVIN_WEB_DIST_DIR", "web/apps/shell/dist")
	handler, err := web.NewHandler(web.Config{
		AuthUpstreamURL:       envOr("STRAVIN_AUTH_URL", "http://127.0.0.1:8081"),
		ReviewUpstreamURL:     envOr("STRAVIN_REVIEW_URL", "http://127.0.0.1:8082"),
		RunUpstreamURL:        envOr("STRAVIN_RUN_URL", "http://stravin-run:8083"),
		GateUpstreamURL:       envOr("STRAVIN_GATE_URL", "http://stravin-gate:8084"),
		WebhooksUpstreamURL:   envOr("STRAVIN_WEBHOOKS_URL", "http://stravin-webhooks:8085"),
		NotifyUpstreamURL:     envOr("STRAVIN_NOTIFY_URL", "http://stravin-notify:8086"),
		IndexUpstreamURL:      envOr("STRAVIN_INDEX_URL", "http://stravin-index:8087"),
		CoreEdgeUpstreamURL:   envOr("STRAVIN_CORE_EDGE_URL", "http://stravin-edge:8080"),
		CoreEdgeToken:         strings.TrimSpace(os.Getenv("STRAVIN_CORE_EDGE_TOKEN")),
		OTLPTracesUpstreamURL: strings.TrimSpace(os.Getenv("STRAVIN_OTLP_HTTP_TRACES_URL")),
		AllowedOrigins:        parseCSVEnv("STRAVIN_WEB_ALLOWED_ORIGINS"),
		SecureCookies:         strings.EqualFold(os.Getenv("STRAVIN_WEB_SECURE_COOKIES"), "true"),
		DefaultTenantID:       envOr("STRAVIN_WEB_DEFAULT_TENANT", web.DefaultTenantID),
		StaticFS:              os.DirFS(distDir),
		BlobFetcher:           blobFetcher,
	})
	if err != nil {
		return err
	}

	addr := envOr("STRAVIN_WEB_ADDR", ":8080")
	srv := &http.Server{
		Addr:              addr,
		Handler:           telemetry.HTTPMiddleware("stravin-web", handler),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-web", "addr", addr, "dist_dir", distDir)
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
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseCSVEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
