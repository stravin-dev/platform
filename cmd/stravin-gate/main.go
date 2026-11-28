package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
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
	if runURL := os.Getenv("STRAVIN_RUN_URL"); runURL != "" {
		opts = append(opts, gate.WithRunClient(gate.NewHTTPRunClient(runURL)))
		tp.Logger.Info("configured Stravin Run HTTP client", "url", runURL)
	}

	var js jetstream.JetStream
	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, pub, natsErr := events.Connect(natsURL)
		if natsErr != nil {
			return natsErr
		}
		defer nc.Close()
		opts = append(opts, gate.WithEventPublisher(pub))

		jsConn, jsErr := jetstream.New(nc)
		if jsErr != nil {
			return jsErr
		}
		js = jsConn
		tp.Logger.Info("connected to NATS JetStream", "url", natsURL)
	}

	svc := gate.NewService(store, opts...)

	if js != nil {
		consumer := gate.NewRunVerdictConsumer(svc, tp.Logger)
		go func() {
			if cErr := consumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
				tp.Logger.Error("STRAVIN_RUN verdict consumer stopped", "err", cErr)
			}
		}()
	}

	addr := envOr("STRAVIN_GATE_ADDR", ":8084")
	srv := &http.Server{
		Addr:              addr,
		Handler:           telemetry.HTTPMiddleware("stravin-gate", gate.NewHandler(svc)),
		ReadHeaderTimeout: 10 * time.Second,
	}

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

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
