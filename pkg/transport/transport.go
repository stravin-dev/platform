// Package transport provides post-quantum-ready TLS 1.3 transport helpers for
// internal gRPC clients, OTLP exporters, and HTTP servers across Stravin Platform.
package transport

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	// MinPQCMaxHeaderBytes is the minimum HTTP request header buffer size (32 KiB)
	// required to accommodate ML-DSA-65/87 signed Bearer and Gate Merge Tokens.
	MinPQCMaxHeaderBytes = 32 << 10

	// DefaultMaxHeaderBytes is the default HTTP request header buffer size (64 KiB)
	// configured on all Stravin Platform HTTP servers.
	DefaultMaxHeaderBytes = 64 << 10

	// DefaultReadHeaderTimeout bounds slow-loris header reads on platform HTTP servers.
	DefaultReadHeaderTimeout = 10 * time.Second
)

// TLSConfig holds PEM file paths and server-name settings for TLS 1.3 / mTLS.
type TLSConfig struct {
	CertFile   string
	KeyFile    string
	CAFile     string
	ServerName string
}

// GRPCConfig controls transport security for internal gRPC clients (e.g. Core GitData).
type GRPCConfig struct {
	TLS           TLSConfig
	AllowInsecure bool
}

// LoadServerTLSConfig constructs a TLS 1.3 server configuration.
// Go 1.26 negotiates hybrid post-quantum X25519MLKEM768 key exchange by default
// when CurvePreferences is left unset. When CAFile is non-empty, mutual TLS
// (RequireAndVerifyClientCert) is enforced.
func LoadServerTLSConfig(cfg TLSConfig) (*tls.Config, error) {
	if cfg.CertFile == "" || cfg.KeyFile == "" {
		return nil, errors.New("transport: server TLS requires both cert and key files")
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("transport: load server TLS keypair: %w", err)
	}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	if cfg.CAFile != "" {
		pool, poolErr := loadCertPool(cfg.CAFile)
		if poolErr != nil {
			return nil, fmt.Errorf("transport: load server TLS CA: %w", poolErr)
		}
		tlsCfg.ClientCAs = pool
		tlsCfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return tlsCfg, nil
}

// LoadClientTLSConfig constructs a TLS 1.3 client configuration.
// Go 1.26 negotiates hybrid post-quantum X25519MLKEM768 key exchange by default
// when CurvePreferences is left unset. When CertFile and KeyFile are both set,
// client certificates are presented for mTLS (e.g. SPIFFE workload identities).
func LoadClientTLSConfig(cfg TLSConfig) (*tls.Config, error) {
	if (cfg.CertFile != "") != (cfg.KeyFile != "") {
		return nil, errors.New("transport: both TLS cert and key files must be set for mTLS")
	}
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: cfg.ServerName,
	}
	if cfg.CAFile != "" {
		pool, err := loadCertPool(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("transport: load client TLS CA: %w", err)
		}
		tlsCfg.RootCAs = pool
	}
	if cfg.CertFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("transport: load client TLS keypair: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	return tlsCfg, nil
}

// LoadGRPCConfigFromEnv reads internal gRPC TLS/mTLS settings from environment variables,
// matching stravin-dev/core's internal RPC transport conventions.
func LoadGRPCConfigFromEnv() GRPCConfig {
	allowRaw := strings.TrimSpace(os.Getenv("STRAVIN_GRPC_ALLOW_INSECURE"))
	return GRPCConfig{
		TLS: TLSConfig{
			CertFile:   strings.TrimSpace(os.Getenv("STRAVIN_GRPC_TLS_CERT")),
			KeyFile:    strings.TrimSpace(os.Getenv("STRAVIN_GRPC_TLS_KEY")),
			CAFile:     strings.TrimSpace(os.Getenv("STRAVIN_GRPC_TLS_CA")),
			ServerName: strings.TrimSpace(os.Getenv("STRAVIN_GRPC_TLS_SERVER_NAME")),
		},
		AllowInsecure: isTruthy(allowRaw),
	}
}

// GRPCDialOptions validates cfg and returns gRPC transport dial options.
// It fails closed unless TLS 1.3 credentials are configured or AllowInsecure
// is explicitly opted in for local development.
func GRPCDialOptions(cfg GRPCConfig) ([]grpc.DialOption, error) {
	hasCert := cfg.TLS.CertFile != ""
	hasKey := cfg.TLS.KeyFile != ""
	if hasCert != hasKey {
		return nil, errors.New("transport: both STRAVIN_GRPC_TLS_CERT and STRAVIN_GRPC_TLS_KEY must be set")
	}
	hasTLS := hasCert || cfg.TLS.CAFile != "" || cfg.TLS.ServerName != ""

	switch {
	case hasTLS:
		tlsCfg, err := LoadClientTLSConfig(cfg.TLS)
		if err != nil {
			return nil, err
		}
		return []grpc.DialOption{grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg))}, nil
	case cfg.AllowInsecure:
		return []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, nil
	default:
		return nil, errors.New("transport: internal gRPC TLS credentials required unless STRAVIN_GRPC_ALLOW_INSECURE=true")
	}
}

// DialInternalGRPC creates a gRPC client connection to addr using LoadGRPCConfigFromEnv.
func DialInternalGRPC(addr string) (*grpc.ClientConn, error) {
	opts, err := GRPCDialOptions(LoadGRPCConfigFromEnv())
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(addr, opts...)
}

// ResolveMaxHeaderBytes parses an optional HTTP max-header-bytes override and
// enforces the >= 32 KiB floor required for PQC-signed tokens.
func ResolveMaxHeaderBytes(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultMaxHeaderBytes, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("transport: invalid STRAVIN_HTTP_MAX_HEADER_BYTES %q: %w", raw, err)
	}
	if n < MinPQCMaxHeaderBytes {
		return 0, fmt.Errorf("transport: STRAVIN_HTTP_MAX_HEADER_BYTES (%d) must be >= %d (32 KiB) for PQC token readiness", n, MinPQCMaxHeaderBytes)
	}
	return n, nil
}

// NewHTTPServer builds a platform http.Server with PQC-ready >= 32 KiB header buffers
// and a bounded ReadHeaderTimeout.
func NewHTTPServer(addr string, handler http.Handler) *http.Server {
	maxHeaderBytes, err := ResolveMaxHeaderBytes(os.Getenv("STRAVIN_HTTP_MAX_HEADER_BYTES"))
	if err != nil {
		maxHeaderBytes = DefaultMaxHeaderBytes
	}
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: DefaultReadHeaderTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

func loadCertPool(caFile string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(caFile) //nolint:gosec // operator-configured CA path
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("no valid PEM certificates in %s", caFile)
	}
	return pool, nil
}

func isTruthy(v string) bool {
	return strings.EqualFold(v, "true") || v == "1"
}
