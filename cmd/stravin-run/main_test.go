package main

import (
	"testing"

	"stravin.dev/platform/internal/run"
)

func TestResolveTemporalAddress(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "TEMPORAL_ADDRESS only",
			env: map[string]string{
				"TEMPORAL_ADDRESS": "temporal:7233",
			},
			want: "temporal:7233",
		},
		{
			name: "TEMPORAL_ADDR fallback only",
			env: map[string]string{
				"TEMPORAL_ADDR": "127.0.0.1:7233",
			},
			want: "127.0.0.1:7233",
		},
		{
			name: "TEMPORAL_ADDRESS takes precedence over TEMPORAL_ADDR",
			env: map[string]string{
				"TEMPORAL_ADDRESS": "temporal:7233",
				"TEMPORAL_ADDR":    "legacy:7233",
			},
			want: "temporal:7233",
		},
		{
			name: "whitespace TEMPORAL_ADDRESS falls back to TEMPORAL_ADDR",
			env: map[string]string{
				"TEMPORAL_ADDRESS": "   ",
				"TEMPORAL_ADDR":    "fallback:7233",
			},
			want: "fallback:7233",
		},
		{
			name: "neither set returns empty",
			env:  map[string]string{},
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTemporalAddress(func(k string) string {
				return tc.env[k]
			})
			if got != tc.want {
				t.Fatalf("resolveTemporalAddress() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewDAGActivities_AllCallbacksWired(t *testing.T) {
	svc := run.NewService(run.NewMemoryStore())
	acts := svc.NewDAGActivities()
	if acts == nil {
		t.Fatal("expected non-nil DAGActivities")
	}
	if acts.CheckReuse == nil {
		t.Fatal("expected CheckReuse callback to be non-nil")
	}
	if acts.DispatchJob == nil {
		t.Fatal("expected DispatchJob callback to be non-nil")
	}
	if acts.CancelRun == nil {
		t.Fatal("expected CancelRun callback to be non-nil")
	}
	if acts.CompleteRun == nil {
		t.Fatal("expected CompleteRun callback to be non-nil")
	}
}

func TestNewTemporalClientOptions_WiresOTel(t *testing.T) {
	opts, err := newTemporalClientOptions("temporal:7233", "default")
	if err != nil {
		t.Fatalf("newTemporalClientOptions() error: %v", err)
	}
	if opts.HostPort != "temporal:7233" {
		t.Fatalf("HostPort = %q, want %q", opts.HostPort, "temporal:7233")
	}
	if opts.Namespace != "default" {
		t.Fatalf("Namespace = %q, want %q", opts.Namespace, "default")
	}
	if len(opts.Interceptors) != 1 || opts.Interceptors[0] == nil {
		t.Fatalf("expected 1 non-nil Temporal OTel interceptor, got %d", len(opts.Interceptors))
	}
	if opts.MetricsHandler == nil {
		t.Fatal("expected non-nil Temporal OTel MetricsHandler")
	}
}
