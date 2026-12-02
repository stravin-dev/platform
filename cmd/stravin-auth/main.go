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

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/pkg/db"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

func main() {
	if err := run(); err != nil {
		slog.Error("stravin-auth failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tp, err := telemetry.Bootstrap(ctx, telemetry.Config{
		ServiceName: "stravin-auth",
		LogLevel:    slog.LevelInfo,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var store auth.Store = auth.NewMemoryStore()
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		pool, err := db.NewPool(ctx, db.Config{DSN: dsn, SearchPath: "auth"})
		if err != nil {
			return err
		}
		defer pool.Close()
		pgStore := auth.NewPostgresStore(pool)
		if schemaErr := pgStore.EnsureSchema(ctx); schemaErr != nil {
			return schemaErr
		}
		store = pgStore
		tp.Logger.Info("connected to postgres store")
	}

	var revocations auth.RevocationStore = auth.NewMemoryRevocationStore(nil)
	if valkeyAddr := strings.TrimSpace(os.Getenv("VALKEY_ADDR")); valkeyAddr != "" {
		vs, err := auth.NewValkeyRevocationStore(auth.ValkeyRevocationConfig{Addr: valkeyAddr})
		if err != nil {
			return err
		}
		defer func() { _ = vs.Close() }()
		revocations = vs
		tp.Logger.Info("configured valkey revocation store", "addr", valkeyAddr)
	}

	var pub events.Publisher
	if natsURL := strings.TrimSpace(os.Getenv("NATS_URL")); natsURL != "" {
		nc, jsPub, err := events.Connect(natsURL)
		if err != nil {
			tp.Logger.Warn("nats connection failed; continuing without event publishing", "url", natsURL, "err", err)
		} else {
			defer nc.Close()
			if streamErr := events.EnsureStream(ctx, jsPub.JetStream(), "STRAVIN_AUTH", []string{"stravin.auth.>"}); streamErr != nil {
				tp.Logger.Warn("failed to ensure STRAVIN_AUTH jetstream stream; continuing", "err", streamErr)
			}
			pub = jsPub
			tp.Logger.Info("connected to nats jetstream", "url", natsURL)
		}
	}

	jwksMgr, err := auth.NewJWKSManager(envOr("STRAVIN_AUTH_ISSUER", auth.DefaultIssuer), 3, nil)
	if err != nil {
		return err
	}

	var avatarStore auth.AvatarObjectStore = auth.NewMemoryAvatarObjectStore()
	if s3Endpoint := strings.TrimSpace(os.Getenv("STRAVIN_AVATAR_S3_ENDPOINT")); s3Endpoint != "" {
		s3Store, s3Err := auth.NewS3AvatarObjectStore(auth.S3AvatarStoreConfig{
			Endpoint:       s3Endpoint,
			Bucket:         envOr("STRAVIN_AVATAR_S3_BUCKET", "stravin-avatars"),
			Region:         envOr("STRAVIN_AVATAR_S3_REGION", "us-east-1"),
			AccessKey:      envOr("STRAVIN_AVATAR_S3_ACCESS_KEY", "test"),
			SecretKey:      envOr("STRAVIN_AVATAR_S3_SECRET_KEY", "test"),
			ForcePathStyle: true,
		})
		if s3Err != nil {
			return s3Err
		}
		if ensureErr := s3Store.EnsureBucket(ctx); ensureErr != nil {
			tp.Logger.Warn("failed to ensure avatar s3 bucket on startup; will retry on first write", "endpoint", s3Endpoint, "err", ensureErr)
		}
		avatarStore = s3Store
		tp.Logger.Info("configured s3 avatar object store", "endpoint", s3Endpoint, "bucket", envOr("STRAVIN_AVATAR_S3_BUCKET", "stravin-avatars"))
	}

	var repoChecker auth.RepoCollisionChecker
	if reviewURL := strings.TrimSpace(os.Getenv("STRAVIN_REVIEW_URL")); reviewURL != "" {
		repoChecker = &auth.HTTPRepoCollisionChecker{BaseURL: reviewURL}
		tp.Logger.Info("configured stravin-review repo collision checker", "url", reviewURL)
	}

	svc, err := auth.NewService(auth.ServiceConfig{
		Store: store,
		WebAuthn: auth.NewWebAuthnVerifier(auth.WebAuthnConfig{
			RPID:     envOr("STRAVIN_AUTH_RP_ID", "localhost"),
			RPOrigin: envOr("STRAVIN_AUTH_RP_ORIGIN", "http://localhost:8080"),
		}),
		JWKS:                 jwksMgr,
		Revocations:          revocations,
		Events:               pub,
		AvatarStore:          avatarStore,
		RepoCollisionChecker: repoChecker,
	})
	if err != nil {
		return err
	}

	if strings.EqualFold(os.Getenv("STRAVIN_DEV_SEED"), "true") {
		seedTenant := envOr("STRAVIN_DEV_TENANT", "default")
		if err := svc.SeedDevProfiles(tenant.WithTenant(ctx, seedTenant)); err != nil {
			tp.Logger.Warn("dev profile seed failed; continuing", "tenant", seedTenant, "err", err)
		} else {
			tp.Logger.Info("seeded dev profiles", "tenant", seedTenant)
		}
	}

	addr := envOr("STRAVIN_AUTH_ADDR", ":8081")
	secureCookies := strings.EqualFold(os.Getenv("STRAVIN_AUTH_SECURE_COOKIES"), "true")
	srv := &http.Server{
		Addr:              addr,
		Handler:           telemetry.HTTPMiddleware("stravin-auth", auth.NewHTTPHandler(svc, secureCookies)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		tp.Logger.Info("starting stravin-auth", "addr", addr, "kid", jwksMgr.ActiveKeyID())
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
