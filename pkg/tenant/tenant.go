// Package tenant enforces mandatory tenant_id propagation and constant-time isolation.
package tenant

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	// HeaderName is the canonical HTTP header carrying the tenant identifier.
	HeaderName = "X-Stravin-Tenant-ID"
	// MetadataKey is the canonical lowercase gRPC metadata key carrying tenant_id.
	MetadataKey = "x-stravin-tenant-id"
)

// ErrMissingTenant indicates a request or context omitted a mandatory tenant_id.
var ErrMissingTenant = errors.New("tenant_id is required")

type contextKey struct{}

// WithTenant attaches a trimmed tenant_id to ctx.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, contextKey{}, strings.TrimSpace(tenantID))
}

// FromContext extracts the mandatory tenant_id from ctx.
func FromContext(ctx context.Context) (string, error) {
	v, ok := ctx.Value(contextKey{}).(string)
	if !ok || strings.TrimSpace(v) == "" {
		return "", ErrMissingTenant
	}
	return v, nil
}

// Match performs a constant-time comparison of two non-empty tenant IDs.
func Match(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

// HTTPMiddleware rejects requests missing X-Stravin-Tenant-ID and injects tenant_id into ctx.
func HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := strings.TrimSpace(r.Header.Get(HeaderName))
		if tenantID == "" {
			http.Error(w, ErrMissingTenant.Error(), http.StatusBadRequest)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithTenant(r.Context(), tenantID)))
	})
}

// UnaryServerInterceptor rejects gRPC unary calls missing x-stravin-tenant-id metadata.
func UnaryServerInterceptor() grpc.UnaryServerInterceptor {
	return func(
		ctx context.Context,
		req any,
		_ *grpc.UnaryServerInfo,
		handler grpc.UnaryHandler,
	) (any, error) {
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.InvalidArgument, ErrMissingTenant.Error())
		}
		vals := md.Get(MetadataKey)
		if len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
			return nil, status.Error(codes.InvalidArgument, ErrMissingTenant.Error())
		}
		return handler(WithTenant(ctx, vals[0]), req)
	}
}
