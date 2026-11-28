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

	"stravin.dev/platform/internal/notify"
	"stravin.dev/platform/internal/webhooks"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stravin-notify failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-notify",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var store notify.Store = notify.NewMemoryStore()
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		pool, poolErr := db.NewPool(ctx, db.Config{DSN: dsn})
		if poolErr != nil {
			return poolErr
		}
		defer pool.Close()
		store = notify.NewPostgresStore(pool)
		tp.Logger.Info("connected to Geo-Ready Postgres store")
	}

	ssrfCfg := webhooks.DefaultProductionSSRFConfig()
	if strings.EqualFold(os.Getenv("STRAVIN_NOTIFY_ALLOW_PRIVATE_NETWORKS"), "true") {
		ssrfCfg.AllowPrivateNetworks = true
		ssrfCfg.RequireHTTPS = false
	}

	opts := []notify.ServiceOption{
		notify.WithLogger(tp.Logger),
		notify.WithWebBaseURL(os.Getenv("STRAVIN_WEB_BASE_URL")),
	}
	if authURL := os.Getenv("STRAVIN_AUTH_URL"); authURL != "" {
		opts = append(opts, notify.WithAccessChecker(notify.NewHTTPAuthAccessChecker(authURL, nil)))
		tp.Logger.Info("configured Stravin Auth RBAC access checker", "url", authURL)
	}
	if slackURL := os.Getenv("STRAVIN_NOTIFY_SLACK_WEBHOOK_URL"); slackURL != "" {
		opts = append(opts, notify.WithAdapter(notify.NewSlackAdapter(slackURL, ssrfCfg)))
	}
	if teamsURL := os.Getenv("STRAVIN_NOTIFY_TEAMS_WEBHOOK_URL"); teamsURL != "" {
		opts = append(opts, notify.WithAdapter(notify.NewTeamsAdapter(teamsURL, ssrfCfg)))
	}

	svc, err := notify.NewService(store, opts...)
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
		consumer := notify.NewEventConsumer(svc, tp.Logger)
		go func() {
			if cErr := consumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
				tp.Logger.Error("notify JetStream consumer stopped", "err", cErr)
			}
		}()
		tp.Logger.Info("connected to NATS JetStream", "url", natsURL)
	}

	addr := envOr("STRAVIN_NOTIFY_ADDR", ":8086")
	srv := &http.Server{
		Addr:              addr,
		Handler:           telemetry.HTTPMiddleware("stravin-notify", notify.NewHandler(svc)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-notify", "addr", addr)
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
