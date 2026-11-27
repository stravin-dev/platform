package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"stravin.dev/platform/pkg/db"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func run() error {
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "PostgreSQL connection DSN")
	dir := flag.String("dir", "./migrations", "Path to SQL migrations directory")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := db.NewPool(ctx, db.Config{DSN: *dsn})
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer pool.Close()

	applied, err := db.ApplyMigrationsDir(ctx, pool, *dir)
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	fmt.Printf("applied %d migration(s): %v\n", len(applied), applied)
	return nil
}
