package transport_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/pkg/transport"
)

type testPKI struct {
	caFile         string
	serverCertFile string
	serverKeyFile  string
	clientCertFile string
	clientKeyFile  string
}

func generateTestPKI(t *testing.T) testPKI {
	t.Helper()
	dir := t.TempDir()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "stravin-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caFile := filepath.Join(dir, "ca.crt")
	writePEM(t, caFile, "CERTIFICATE", caDER)

	issue := func(name string, serial int64, extUsage x509.ExtKeyUsage) (string, string) {
		key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if keyErr != nil {
			t.Fatalf("generate %s key: %v", name, keyErr)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: name},
			DNSNames:     []string{"localhost"},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{extUsage},
		}
		der, certErr := x509.CreateCertificate(rand.Reader, tmpl, caTmpl, &key.PublicKey, caKey)
		if certErr != nil {
			t.Fatalf("create %s cert: %v", name, certErr)
		}
		keyDER, marshErr := x509.MarshalECPrivateKey(key)
		if marshErr != nil {
			t.Fatalf("marshal %s key: %v", name, marshErr)
		}
		certPath := filepath.Join(dir, name+".crt")
		keyPath := filepath.Join(dir, name+".key")
		writePEM(t, certPath, "CERTIFICATE", der)
		writePEM(t, keyPath, "EC PRIVATE KEY", keyDER)
		return certPath, keyPath
	}

	sCert, sKey := issue("server", 2, x509.ExtKeyUsageServerAuth)
	cCert, cKey := issue("client", 3, x509.ExtKeyUsageClientAuth)
	return testPKI{
		caFile:         caFile,
		serverCertFile: sCert,
		serverKeyFile:  sKey,
		clientCertFile: cCert,
		clientKeyFile:  cKey,
	}
}

func writePEM(t *testing.T, path, blockType string, der []byte) {
	t.Helper()
	data := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestTLS13MTLSNegotiatesX25519MLKEM768(t *testing.T) {
	pki := generateTestPKI(t)

	serverTLS, err := transport.LoadServerTLSConfig(transport.TLSConfig{
		CertFile: pki.serverCertFile,
		KeyFile:  pki.serverKeyFile,
		CAFile:   pki.caFile,
	})
	if err != nil {
		t.Fatalf("LoadServerTLSConfig: %v", err)
	}
	clientTLS, err := transport.LoadClientTLSConfig(transport.TLSConfig{
		CertFile:   pki.clientCertFile,
		KeyFile:    pki.clientKeyFile,
		CAFile:     pki.caFile,
		ServerName: "localhost",
	})
	if err != nil {
		t.Fatalf("LoadClientTLSConfig: %v", err)
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	serverStateCh := make(chan tls.ConnectionState, 1)
	serverErrCh := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			serverErrCh <- acceptErr
			return
		}
		defer func() { _ = conn.Close() }()
		tlsConn := conn.(*tls.Conn)
		if hsErr := tlsConn.Handshake(); hsErr != nil {
			serverErrCh <- hsErr
			return
		}
		serverStateCh <- tlsConn.ConnectionState()
		_, _ = io.Copy(io.Discard, tlsConn)
	}()

	clientConn, err := tls.Dial("tcp", ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("tls.Dial: %v", err)
	}
	clientState := clientConn.ConnectionState()
	_ = clientConn.Close()

	select {
	case srvErr := <-serverErrCh:
		t.Fatalf("server handshake error: %v", srvErr)
	case serverState := <-serverStateCh:
		if clientState.Version != tls.VersionTLS13 {
			t.Fatalf("client negotiated TLS %#x, want TLS 1.3 (%#x)", clientState.Version, tls.VersionTLS13)
		}
		if serverState.Version != tls.VersionTLS13 {
			t.Fatalf("server negotiated TLS %#x, want TLS 1.3 (%#x)", serverState.Version, tls.VersionTLS13)
		}
		if clientState.CurveID != tls.X25519MLKEM768 {
			t.Fatalf("client negotiated KEX %v, want tls.X25519MLKEM768", clientState.CurveID)
		}
		if serverState.CurveID != tls.X25519MLKEM768 {
			t.Fatalf("server negotiated KEX %v, want tls.X25519MLKEM768", serverState.CurveID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server handshake")
	}
}

func TestTLSRejectsTLS12Client(t *testing.T) {
	pki := generateTestPKI(t)

	serverTLS, err := transport.LoadServerTLSConfig(transport.TLSConfig{
		CertFile: pki.serverCertFile,
		KeyFile:  pki.serverKeyFile,
	})
	if err != nil {
		t.Fatalf("LoadServerTLSConfig: %v", err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.(*tls.Conn).Handshake()
	}()

	caPEM, err := os.ReadFile(pki.caFile)
	if err != nil {
		t.Fatalf("read ca: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)

	_, dialErr := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		MinVersion: tls.VersionTLS12,
		MaxVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: "localhost",
	})
	if dialErr == nil {
		t.Fatal("expected TLS 1.2 client handshake to fail against TLS 1.3 server")
	}
}

func TestGRPCDialOptionsFailClosedAndOptIn(t *testing.T) {
	pki := generateTestPKI(t)

	t.Run("fails closed without TLS or AllowInsecure", func(t *testing.T) {
		_, err := transport.GRPCDialOptions(transport.GRPCConfig{})
		if err == nil {
			t.Fatal("expected error when neither TLS nor AllowInsecure is configured")
		}
	})

	t.Run("rejects partial client cert without key", func(t *testing.T) {
		_, err := transport.GRPCDialOptions(transport.GRPCConfig{
			TLS: transport.TLSConfig{CertFile: pki.clientCertFile},
		})
		if err == nil {
			t.Fatal("expected error when CertFile is set without KeyFile")
		}
	})

	t.Run("allows explicit local dev opt-in", func(t *testing.T) {
		opts, err := transport.GRPCDialOptions(transport.GRPCConfig{AllowInsecure: true})
		if err != nil {
			t.Fatalf("GRPCDialOptions(AllowInsecure): %v", err)
		}
		if len(opts) == 0 {
			t.Fatal("expected non-empty dial options")
		}
	})

	t.Run("accepts TLS 1.3 mTLS credentials", func(t *testing.T) {
		opts, err := transport.GRPCDialOptions(transport.GRPCConfig{
			TLS: transport.TLSConfig{
				CertFile:   pki.clientCertFile,
				KeyFile:    pki.clientKeyFile,
				CAFile:     pki.caFile,
				ServerName: "localhost",
			},
		})
		if err != nil {
			t.Fatalf("GRPCDialOptions(TLS): %v", err)
		}
		if len(opts) == 0 {
			t.Fatal("expected non-empty dial options")
		}
	})
}

func TestLoadGRPCConfigFromEnv(t *testing.T) {
	t.Setenv("STRAVIN_GRPC_TLS_CERT", "/etc/certs/client.crt")
	t.Setenv("STRAVIN_GRPC_TLS_KEY", "/etc/certs/client.key")
	t.Setenv("STRAVIN_GRPC_TLS_CA", "/etc/certs/ca.crt")
	t.Setenv("STRAVIN_GRPC_TLS_SERVER_NAME", "stravin-node.internal")
	t.Setenv("STRAVIN_GRPC_ALLOW_INSECURE", "true")

	cfg := transport.LoadGRPCConfigFromEnv()
	if cfg.TLS.CertFile != "/etc/certs/client.crt" ||
		cfg.TLS.KeyFile != "/etc/certs/client.key" ||
		cfg.TLS.CAFile != "/etc/certs/ca.crt" ||
		cfg.TLS.ServerName != "stravin-node.internal" ||
		!cfg.AllowInsecure {
		t.Fatalf("unexpected GRPCConfig from env: %+v", cfg)
	}
}

func TestHTTPMaxHeaderBytesAndPQCTokenRequest(t *testing.T) {
	if transport.MinPQCMaxHeaderBytes < 32<<10 {
		t.Fatalf("MinPQCMaxHeaderBytes = %d, want >= 32768", transport.MinPQCMaxHeaderBytes)
	}
	if transport.DefaultMaxHeaderBytes < transport.MinPQCMaxHeaderBytes {
		t.Fatalf("DefaultMaxHeaderBytes = %d, want >= %d", transport.DefaultMaxHeaderBytes, transport.MinPQCMaxHeaderBytes)
	}

	got, err := transport.ResolveMaxHeaderBytes("")
	if err != nil || got != transport.DefaultMaxHeaderBytes {
		t.Fatalf("ResolveMaxHeaderBytes(\"\") = (%d, %v), want (%d, nil)", got, err, transport.DefaultMaxHeaderBytes)
	}

	got, err = transport.ResolveMaxHeaderBytes("65536")
	if err != nil || got != 65536 {
		t.Fatalf("ResolveMaxHeaderBytes(\"65536\") = (%d, %v), want (65536, nil)", got, err)
	}

	if _, err := transport.ResolveMaxHeaderBytes("16384"); err == nil {
		t.Fatal("expected error for MaxHeaderBytes < 32 KB")
	}

	srv := transport.NewHTTPServer("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Get("Authorization")) < 12000 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	if srv.MaxHeaderBytes < transport.MinPQCMaxHeaderBytes {
		t.Fatalf("srv.MaxHeaderBytes = %d, want >= %d", srv.MaxHeaderBytes, transport.MinPQCMaxHeaderBytes)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	// Simulate an ML-DSA-87 signed JWT (~6.2 KB sig + ~6 KB claims = ~12.2 KB Bearer header).
	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/healthz", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("A", 12288))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http.Do: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for 12 KB PQC Bearer header, got %d", resp.StatusCode)
	}
}
