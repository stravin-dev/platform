package db

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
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

func TestRepoMigrations_AllMountedInDockerCompose(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	composeBytes, err := os.ReadFile(filepath.Join(repoRoot, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("read docker-compose.yml: %v", err)
	}

	mountRe := regexp.MustCompile(`\./(migrations/[^:\s]+\.sql):/docker-entrypoint-initdb\.d/([^:\s]+\.sql)`)
	matches := mountRe.FindAllStringSubmatch(string(composeBytes), -1)

	mountedOrder := make(map[string]string, len(matches))
	for _, m := range matches {
		src := filepath.ToSlash(m[1])
		dst := m[2]
		if prev, dup := mountedOrder[src]; dup {
			t.Errorf("migration %s mounted multiple times in docker-compose.yml (%s and %s)", src, prev, dst)
		}
		mountedOrder[src] = dst
	}

	diskFiles, err := filepath.Glob(filepath.Join(repoRoot, "migrations", "*", "*.sql"))
	if err != nil {
		t.Fatalf("glob migrations/*/*.sql: %v", err)
	}
	if len(diskFiles) == 0 {
		t.Fatal("expected at least one migration file under migrations/*/*.sql")
	}
	sort.Strings(diskFiles)

	byService := make(map[string][]string)
	for _, abs := range diskFiles {
		rel, relErr := filepath.Rel(repoRoot, abs)
		if relErr != nil {
			t.Fatalf("rel(%q): %v", abs, relErr)
		}
		rel = filepath.ToSlash(rel)
		if _, ok := mountedOrder[rel]; !ok {
			t.Errorf("migration %s is NOT mounted in docker-compose.yml under /docker-entrypoint-initdb.d/", rel)
			continue
		}
		parts := strings.Split(rel, "/")
		if len(parts) == 3 {
			byService[parts[1]] = append(byService[parts[1]], rel)
		}
	}

	// Verify per-service version order in /docker-entrypoint-initdb.d/ lexicographic execution order.
	for svc, files := range byService {
		sort.Strings(files)
		for i := 1; i < len(files); i++ {
			prevDst := mountedOrder[files[i-1]]
			currDst := mountedOrder[files[i]]
			if prevDst >= currDst {
				t.Errorf("service %s migrations mounted out of order: %s (%s) must sort before %s (%s)",
					svc, files[i-1], prevDst, files[i], currDst)
			}
		}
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
		{
			name:     "partitioned table missing partition key in PK",
			sql:      `CREATE TABLE gate.bad (tenant_id TEXT NOT NULL, id TEXT NOT NULL, occurred_at TIMESTAMPTZ NOT NULL, PRIMARY KEY (tenant_id, id)) PARTITION BY RANGE (occurred_at);`,
			wantRule: "composite-primary-key",
		},
		{
			name:     "partitioned table wrong PK order",
			sql:      `CREATE TABLE gate.bad (tenant_id TEXT NOT NULL, id TEXT NOT NULL, occurred_at TIMESTAMPTZ NOT NULL, PRIMARY KEY (occurred_at, tenant_id, id)) PARTITION BY RANGE (occurred_at);`,
			wantRule: "composite-primary-key",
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
