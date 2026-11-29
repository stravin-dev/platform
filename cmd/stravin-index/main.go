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

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"stravin.dev/platform/internal/index"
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
	ingestor := index.NewIngestor(engine, nil)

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
			if subErr := ingestor.SubscribeJetStream(ctx, js, tp.Logger); subErr != nil && !errors.Is(subErr, context.Canceled) {
				tp.Logger.Warn("STRAVIN_CORE jetstream consumer stopped", "err", subErr)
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
