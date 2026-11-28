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
