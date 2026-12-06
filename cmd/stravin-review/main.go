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

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/transport"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stravin-review failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-review",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var store review.Store = review.NewMemoryStore()
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		pool, poolErr := db.NewPool(ctx, db.Config{DSN: dsn})
		if poolErr != nil {
			return poolErr
		}
		defer pool.Close()
		pgStore := review.NewPostgresStore(pool)
		if schemaErr := pgStore.EnsureSchema(ctx); schemaErr != nil {
			return schemaErr
		}
		store = pgStore
		tp.Logger.Info("connected to Geo-Ready Postgres store")
	}

	var opts []review.ServiceOption

	var keyProvider review.PublicKeyProvider = review.NewInMemoryPublicKeyProvider()
	if authURL := os.Getenv("STRAVIN_AUTH_URL"); authURL != "" {
		keyProvider = &review.HTTPPublicKeyProvider{BaseURL: authURL}
		opts = append(opts,
			review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{BaseURL: authURL}),
			review.WithServiceRBACChecker(rbac.NewHTTPChecker(authURL, nil)),
			review.WithActorTeamResolver(review.NewHTTPActorTeamResolver(authURL, nil)),
			review.WithCodeownersAuthClient(review.NewHTTPCodeownersAuthClient(authURL, nil)),
		)
	}
	if gateURL := strings.TrimSpace(os.Getenv("STRAVIN_GATE_URL")); gateURL != "" {
		opts = append(opts,
			review.WithGatePolicyClient(review.NewHTTPGatePolicyClient(gateURL, nil)),
			review.WithRulesetImpactChecker(review.NewHTTPRulesetImpactClient(gateURL, nil)),
		)
		tp.Logger.Info("configured Stravin Gate policy & ruleset impact clients", "url", gateURL)
	}
	opts = append(opts, review.WithSignatureVerifier(review.NewSignatureVerifier(keyProvider)))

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
		opts = append(opts, review.WithGitDataClient(review.NewCoreGitDataClient(
			conn,
			review.WithInternalGRPCToken(os.Getenv(review.EnvInternalGRPCToken)),
		)))
		tp.Logger.Info("configured Core GitData gRPC client", "addr", coreAddr)
	}

	if valkeyAddr := strings.TrimSpace(os.Getenv("VALKEY_ADDR")); valkeyAddr != "" {
		routePub, routeErr := review.NewValkeyRouteMapPublisher(review.ValkeyRouteMapConfig{Addr: valkeyAddr})
		if routeErr != nil {
			return routeErr
		}
		defer func() { _ = routePub.Close() }()
		opts = append(opts, review.WithRouteMapPublisher(routePub))
		tp.Logger.Info("configured Valkey route map publisher", "addr", valkeyAddr)
	}

	var js jetstream.JetStream
	if natsURL := os.Getenv("NATS_URL"); natsURL != "" {
		nc, pub, natsErr := events.Connect(natsURL)
		if natsErr != nil {
			return natsErr
		}
		defer nc.Close()
		opts = append(opts, review.WithEventPublisher(pub))

		jsConn, jsErr := jetstream.New(nc)
		if jsErr != nil {
			return jsErr
		}
		js = jsConn
		tp.Logger.Info("connected to NATS JetStream", "url", natsURL)
	}

	svc := review.NewService(store, opts...)

	if strings.EqualFold(os.Getenv("STRAVIN_DEV_SEED"), "true") {
		seedTenant := envOr("STRAVIN_DEV_TENANT", "default")
		if seedErr := svc.SeedDevRepositories(tenant.WithTenant(ctx, seedTenant)); seedErr != nil {
			tp.Logger.Warn("dev repository seed failed; continuing", "tenant", seedTenant, "err", seedErr)
		} else {
			tp.Logger.Info("seeded dev repositories", "tenant", seedTenant)
		}
	}

	if js != nil {
		consumer := review.NewCoreRefConsumer(svc, tp.Logger)
		go func() {
			if cErr := consumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
				tp.Logger.Error("STRAVIN_CORE ref consumer stopped", "err", cErr)
			}
		}()
		langConsumer := review.NewLanguageStatsConsumer(svc, tp.Logger)
		go func() {
			if cErr := langConsumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
				tp.Logger.Error("STRAVIN_CORE language stats consumer stopped", "err", cErr)
			}
		}()
		authOrgConsumer := review.NewAuthOrgConsumer(svc, tp.Logger)
		go func() {
			if cErr := authOrgConsumer.StartJetStream(ctx, js); cErr != nil && !errors.Is(cErr, context.Canceled) {
				tp.Logger.Error("STRAVIN_AUTH org deleted consumer stopped", "err", cErr)
			}
		}()
	}

	go svc.BackfillLanguagesWithRetry(ctx, tp.Logger, 6, 2*time.Second)

	var handlerOpts []review.HandlerOption
	if authURL := strings.TrimSpace(os.Getenv("STRAVIN_AUTH_URL")); authURL != "" {
		handlerOpts = append(handlerOpts, review.WithRBACChecker(rbac.NewHTTPChecker(authURL, nil)))
	}
	if internalTok := strings.TrimSpace(os.Getenv(review.EnvInternalGRPCToken)); internalTok != "" {
		handlerOpts = append(handlerOpts, review.WithInternalToken(internalTok))
	}

	addr := envOr("STRAVIN_REVIEW_ADDR", ":8082")
	srv := transport.NewHTTPServer(addr, telemetry.HTTPMiddleware("stravin-review", review.NewHandler(svc, handlerOpts...)))

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-review", "addr", addr)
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
