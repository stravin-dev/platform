package telemetry

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestBootstrapAndShutdown(t *testing.T) {
	var buf bytes.Buffer
	p, err := Bootstrap(context.Background(), Config{
		ServiceName:    "stravin-test",
		ServiceVersion: "0.1.0",
		LogLevel:       slog.LevelInfo,
		LogWriter:      &buf,
	})
	if err != nil {
		t.Fatalf("Bootstrap() error: %v", err)
	}

	p.Logger.Info("service booted")
	if !strings.Contains(buf.String(), `"service":"stravin-test"`) {
		t.Fatalf("expected structured service attribute in log, got %s", buf.String())
	}

	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
}
