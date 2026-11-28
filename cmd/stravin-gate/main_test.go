package main

import "testing"

func TestResolveTemporalAddr(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "prefers TEMPORAL_ADDRESS over TEMPORAL_ADDR",
			env: map[string]string{
				"TEMPORAL_ADDRESS": "temporal:7233",
				"TEMPORAL_ADDR":    "fallback:7233",
			},
			want: "temporal:7233",
		},
		{
			name: "falls back to TEMPORAL_ADDR when TEMPORAL_ADDRESS is empty",
			env: map[string]string{
				"TEMPORAL_ADDR": "localhost:7233",
			},
			want: "localhost:7233",
		},
		{
			name: "returns empty when neither is set",
			env:  map[string]string{},
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTemporalAddr(func(k string) string { return tc.env[k] })
			if got != tc.want {
				t.Fatalf("resolveTemporalAddr() = %q, want %q", got, tc.want)
			}
		})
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
