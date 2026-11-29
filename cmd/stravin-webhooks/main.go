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

	"stravin.dev/platform/internal/webhooks"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stravin-webhooks failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-webhooks",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var store webhooks.Store = webhooks.NewMemoryStore()
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		pool, poolErr := db.NewPool(ctx, db.Config{DSN: dsn})
		if poolErr != nil {
			return poolErr
		}
		defer pool.Close()
		store = webhooks.NewPostgresStore(pool)
		tp.Logger.Info("connected to Geo-Ready Postgres store")
	}

	ssrfCfg := webhooks.DefaultProductionSSRFConfig()
	if strings.EqualFold(os.Getenv("STRAVIN_WEBHOOK_ALLOW_PRIVATE_NETWORKS"), "true") {
		ssrfCfg.AllowPrivateNetworks = true
		ssrfCfg.RequireHTTPS = false
		tp.Logger.Warn("SSRF private network override enabled (dev/test mode)")
	}

	opts := []webhooks.ServiceOption{
		webhooks.WithSSRFConfig(ssrfCfg),
		webhooks.WithLogger(tp.Logger),
	}
	if masterKey := os.Getenv("STRAVIN_WEBHOOKS_MASTER_KEY"); masterKey != "" {
		cipher, cErr := webhooks.NewAESGCMCipher([]byte(masterKey))
		if cErr != nil {
			return cErr
		}
		opts = append(opts, webhooks.WithCipher(cipher))
	}

	svc, err := webhooks.NewService(store, opts...)
	if err != nil {
		return err
	}

	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, _, natsErr := events.Connect(natsURL)
		if natsErr != nil {
			return natsErr
		}
		defer nc.Close()

		js, jsErr := jetstream.New(nc)
		if jsErr != nil {
			return jsErr
		}
		consumer := webhooks.NewEventConsumer(svc, tp.Logger)
		go func() {
			if cErr := consumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
				tp.Logger.Error("webhooks JetStream consumer stopped", "err", cErr)
			}
		}()
		tp.Logger.Info("connected to NATS JetStream", "url", natsURL)
	}

	var handlerOpts []webhooks.HandlerOption
	if authURL := strings.TrimSpace(os.Getenv("STRAVIN_AUTH_URL")); authURL != "" {
		handlerOpts = append(handlerOpts, webhooks.WithRBACChecker(rbac.NewHTTPChecker(authURL, nil)))
	}

	addr := envOr("STRAVIN_WEBHOOKS_ADDR", ":8085")
	srv := &http.Server{
		Addr:              addr,
		Handler:           telemetry.HTTPMiddleware("stravin-webhooks", webhooks.NewHandler(svc, handlerOpts...)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-webhooks", "addr", addr)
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
