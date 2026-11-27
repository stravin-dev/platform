package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRepoMigrations_PassGeoReadyGuardrails(t *testing.T) {
	migrationsDir := filepath.Join("..", "..", "migrations")
	violations, err := ValidateMigrationsDir(migrationsDir)
	if err != nil {
		t.Fatalf("ValidateMigrationsDir(%q) error: %v", migrationsDir, err)
	}
	for _, v := range violations {
		t.Errorf("Geo-Ready guardrail violation: %s", v.String())
	}
}

func TestValidateMigrationSQL_CatchesViolations(t *testing.T) {
	cases := []struct {
		name     string
		sql      string
		wantRule string
	}{
		{
			name:     "missing composite primary key",
			sql:      `CREATE TABLE auth.bad (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL);`,
			wantRule: "composite-primary-key",
		},
		{
			name:     "wrong primary key order",
			sql:      `CREATE TABLE auth.bad (id TEXT NOT NULL, tenant_id TEXT NOT NULL, PRIMARY KEY (id, tenant_id));`,
			wantRule: "composite-primary-key",
		},
		{
			name:     "uses BIGSERIAL",
			sql:      `CREATE TABLE auth.bad (tenant_id TEXT NOT NULL, id BIGSERIAL, PRIMARY KEY (tenant_id, id));`,
			wantRule: "no-serial-sequences",
		},
		{
			name:     "secondary index missing leading tenant_id",
			sql:      `CREATE INDEX idx_bad_email ON auth.principals (email, tenant_id);`,
			wantRule: "index-leading-tenant-id",
		},
		{
			name:     "advisory lock",
			sql:      `SELECT pg_advisory_lock(42);`,
			wantRule: "no-advisory-locks",
		},
		{
			name:     "LISTEN statement",
			sql:      `LISTEN stravin_events;`,
			wantRule: "no-listen-notify",
		},
		{
			name:     "NOTIFY statement",
			sql:      `NOTIFY stravin_events, 'payload';`,
			wantRule: "no-listen-notify",
		},
		{
			name:     "CREATE EXTENSION",
			sql:      `CREATE EXTENSION IF NOT EXISTS "uuid-ossp";`,
			wantRule: "no-postgres-extensions",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidateMigrationSQL("test.sql", tc.sql)
			if len(got) == 0 {
				t.Fatalf("expected violation %q, got none", tc.wantRule)
			}
			found := false
			for _, v := range got {
				if v.Rule == tc.wantRule {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected rule %q in %+v", tc.wantRule, got)
			}
		})
	}
}

func TestApplyMigrationsDir_PostgresIdempotency(t *testing.T) {
	dsn := os.Getenv("STRAVIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("STRAVIN_TEST_POSTGRES_DSN not set; skipping live Postgres idempotency test")
	}

	ctx := context.Background()
	pool, err := NewPool(ctx, Config{DSN: dsn})
	if err != nil {
		t.Fatalf("NewPool() error: %v", err)
	}
	defer pool.Close()

	migrationsDir := filepath.Join("..", "..", "migrations")
	for i := range 2 {
		applied, err := ApplyMigrationsDir(ctx, pool, migrationsDir)
		if err != nil {
			t.Fatalf("run %d ApplyMigrationsDir() error: %v", i+1, err)
		}
		if len(applied) < 2 {
			t.Fatalf("run %d expected at least 2 migrations applied, got %d", i+1, len(applied))
		}
	}
}
