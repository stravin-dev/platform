package index

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestIdentifierAtByteCol_Uint32Bounds(t *testing.T) {
	tests := []struct {
		name string
		line string
		col  uint32
		want string
	}{
		{name: "empty_line_max_uint32", line: "", col: math.MaxUint32, want: ""},
		{name: "start_of_line", line: "func Alpha() {}", col: 0, want: "func"},
		{name: "mid_ident", line: "func Alpha() {}", col: 6, want: "Alpha"},
		{name: "trailing_ident_max_int32", line: "alpha beta", col: math.MaxInt32, want: "beta"},
		{name: "trailing_ident_above_int32", line: "alpha beta", col: math.MaxInt32 + 1, want: "beta"},
		{name: "trailing_ident_max_uint32", line: "alpha beta", col: math.MaxUint32, want: "beta"},
		{name: "non_ident_end_max_uint32", line: "func Alpha() {}", col: math.MaxUint32, want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := identifierAtByteCol(tc.line, tc.col); got != tc.want {
				t.Fatalf("identifierAtByteCol(%q, %d) = %q, want %q", tc.line, tc.col, got, tc.want)
			}
		})
	}
}

func TestResolveSymbol_Uint32LineAndColBounds(t *testing.T) {
	eng := NewEngine()
	ctx := tenant.WithTenant(context.Background(), "tenant-a")
	_, err := eng.Reindex(ctx, ReindexRequest{
		RepoID:    "acme/bounds",
		RefName:   "refs/heads/main",
		CommitOID: "1111111111111111111111111111111111111111",
		Files: []FileChange{
			{
				Path:    "pkg/main.go",
				Content: "package main\nfunc TargetFunc() {}\nvar x = TargetFunc\n",
			},
		},
	})
	if err != nil {
		t.Fatalf("Reindex: %v", err)
	}

	for _, line := range []uint32{math.MaxInt32, math.MaxInt32 + 1, math.MaxUint32} {
		res, err := eng.GotoDefinition(ctx, SymbolPositionRequest{
			RepoID: "acme/bounds",
			Path:   "pkg/main.go",
			Line:   line,
			Col:    math.MaxUint32,
		})
		if err != nil {
			t.Fatalf("Definition(line=%d): unexpected err %v", line, err)
		}
		if len(res.Locations) != 0 {
			t.Fatalf("Definition(line=%d): got %d locations, want 0", line, len(res.Locations))
		}
	}

	// Valid line with col = MaxUint32 clamps to end-of-line identifier without overflow.
	res, err := eng.GotoDefinition(ctx, SymbolPositionRequest{
		RepoID: "acme/bounds",
		Path:   "pkg/main.go",
		Line:   2,
		Col:    math.MaxUint32,
	})
	if err != nil {
		t.Fatalf("Definition(line=2, col=MaxUint32): %v", err)
	}
	if len(res.Locations) != 1 || res.Locations[0].StartLine != 1 {
		t.Fatalf("Definition(line=2, col=MaxUint32): got %+v, want 1 location on line 1", res.Locations)
	}

	// HTTP query with max uint32 line and col must not panic or fail.
	handler := NewHandler(eng)
	req := httptest.NewRequest(
		http.MethodGet,
		"/v1/index/definition?repo_id=acme/bounds&path=pkg/main.go&line=4294967295&col=4294967295",
		nil,
	)
	req.Header.Set(tenant.HeaderName, "tenant-a")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP /v1/index/definition max uint32: status=%d body=%s", rec.Code, rec.Body.String())
	}
}
