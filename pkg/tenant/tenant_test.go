package tenant

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestContextAndMatch(t *testing.T) {
	if _, err := FromContext(context.Background()); !errors.Is(err, ErrMissingTenant) {
		t.Fatalf("expected ErrMissingTenant, got %v", err)
	}

	ctx := WithTenant(context.Background(), "  tenant-acme  ")
	got, err := FromContext(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "tenant-acme" {
		t.Fatalf("got %q, want tenant-acme", got)
	}

	if !Match("tenant-acme", got) {
		t.Fatal("expected Match to succeed for identical non-empty tenant IDs")
	}
	if Match("tenant-acme", "tenant-other") {
		t.Fatal("expected Match to reject different tenant IDs")
	}
	if Match("", "") {
		t.Fatal("expected Match to reject empty tenant IDs")
	}
}

func TestHTTPMiddleware(t *testing.T) {
	var seen string
	h := HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := FromContext(r.Context())
		if err != nil {
			t.Errorf("missing tenant in handler: %v", err)
		}
		seen = id
		w.WriteHeader(http.StatusOK)
	}))

	// Missing header rejected with 400.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", rec.Code)
	}

	// Valid header propagates tenant_id.
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(HeaderName, "tenant-42")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rec.Code)
	}
	if seen != "tenant-42" {
		t.Fatalf("seen=%q, want tenant-42", seen)
	}
}

func TestUnaryServerInterceptor(t *testing.T) {
	interceptor := UnaryServerInterceptor()
	handler := func(ctx context.Context, _ any) (any, error) {
		return FromContext(ctx)
	}

	// Missing metadata rejected with InvalidArgument.
	_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{}, handler)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("code=%v, want InvalidArgument", status.Code(err))
	}

	// Valid metadata propagates tenant_id.
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(MetadataKey, "tenant-grpc"))
	res, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{}, handler)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res != "tenant-grpc" {
		t.Fatalf("res=%v, want tenant-grpc", res)
	}
}
