package auth

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJWKSManager_MintRotateAndEdgeCompatibility(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	mgr, err := NewJWKSManager("https://auth.stravin.internal", 2, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewJWKSManager() error: %v", err)
	}

	commitOID := "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b"
	tok1, err := mgr.MintToken(MintTokenRequest{
		TenantID:  "acme",
		Subject:   "usr_01",
		Audience:  "stravin-edge",
		RepoID:    "monorepo",
		CommitOID: commitOID,
		RefGlobs:  []string{"refs/heads/main"},
		Scopes:    []string{ScopeGitRead},
		RevEpoch:  2,
		TTL:       5 * time.Minute, // must be clamped to MaxGitTokenTTL (120s) when commit_oid is set
	})
	if err != nil {
		t.Fatalf("MintToken() error: %v", err)
	}
	if tok1.ExpiresIn != 120 {
		t.Fatalf("commit_oid-pinned token ExpiresIn = %d, want 120", tok1.ExpiresIn)
	}
	if !strings.HasPrefix(tok1.JTI, "jti_") {
		t.Fatalf("jti = %q, want jti_ prefix", tok1.JTI)
	}

	// Verify JWKS document matches RFC 7517 Ed25519 format expected by stravin-edge ParseJWKS.
	doc := mgr.Document()
	if len(doc.Keys) != 1 {
		t.Fatalf("jwks keys len = %d, want 1", len(doc.Keys))
	}
	jwk := doc.Keys[0]
	if jwk.Kty != "OKP" || jwk.Crv != "Ed25519" || jwk.Use != "sig" || jwk.Alg != "EdDSA" || jwk.Kid != tok1.KeyID {
		t.Fatalf("unexpected jwk fields: %+v", jwk)
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(jwk.X)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		t.Fatalf("invalid Ed25519 x coordinate: len=%d err=%v", len(pubBytes), err)
	}

	// Verify raw signature directly as stravin-edge does.
	parts := strings.Split(tok1.AccessToken, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(parts[0]+"."+parts[1]), sigBytes) {
		t.Fatal("stravin-edge raw Ed25519 signature verification failed")
	}

	claims, err := mgr.VerifyToken(tok1.AccessToken, "stravin-edge")
	if err != nil {
		t.Fatalf("VerifyToken() error: %v", err)
	}
	if claims.TenantID != "acme" || claims.Sub != "usr_01" || claims.RepoID != "monorepo" || claims.CommitOID != commitOID || claims.RevEpoch != 2 {
		t.Fatalf("unexpected verified claims: %+v", claims)
	}

	// Rotate keypair once: both old token and new token must verify during overlap.
	kid2, err := mgr.Rotate()
	if err != nil {
		t.Fatalf("Rotate() #1 error: %v", err)
	}
	if kid2 == tok1.KeyID {
		t.Fatal("expected distinct kid after rotation")
	}
	if len(mgr.Document().Keys) != 2 {
		t.Fatalf("expected 2 keys during rotation overlap, got %d", len(mgr.Document().Keys))
	}
	if _, err := mgr.VerifyToken(tok1.AccessToken, "stravin-edge"); err != nil {
		t.Fatalf("token from previous key should still verify during overlap: %v", err)
	}

	// Rotate again past maxRetained=2: oldest key (tok1) is evicted.
	if _, err := mgr.Rotate(); err != nil {
		t.Fatalf("Rotate() #2 error: %v", err)
	}
	if _, err := mgr.VerifyToken(tok1.AccessToken, "stravin-edge"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized after key eviction, got %v", err)
	}

	// Wrong audience and expiration checks
	tok2, err := mgr.MintToken(MintTokenRequest{
		TenantID: "acme",
		Subject:  "usr_01",
		Audience: "stravin-edge",
		Scopes:   []string{ScopeGitWrite},
		TTL:      30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.VerifyToken(tok2.AccessToken, "wrong-aud"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for wrong audience, got %v", err)
	}
	now = now.Add(31 * time.Second)
	if _, err := mgr.VerifyToken(tok2.AccessToken, "stravin-edge"); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired after TTL, got %v", err)
	}

	// Ensure JWKS JSON serializes cleanly
	rawJSON, err := json.Marshal(mgr.Document())
	if err != nil || !strings.Contains(string(rawJSON), `"Ed25519"`) {
		t.Fatalf("unexpected JWKS JSON: %s (err=%v)", string(rawJSON), err)
	}
}

// startFakeValkey runs a minimal in-process RESP2 server for testing ValkeyRevocationStore.
func startFakeValkey(t *testing.T) (addr string, commands func() [][]string, cleanup func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}

	var (
		mu   sync.Mutex
		kv   = make(map[string]string)
		cmds [][]string
	)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					args, err := readTestRESPCommand(br)
					if err != nil || len(args) == 0 {
						return
					}
					mu.Lock()
					cmds = append(cmds, args)
					op := strings.ToUpper(args[0])
					switch op {
					case "SET":
						kv[args[1]] = args[2]
						mu.Unlock()
						_, _ = c.Write([]byte("+OK\r\n"))
					case "EXISTS":
						_, ok := kv[args[1]]
						mu.Unlock()
						if ok {
							_, _ = c.Write([]byte(":1\r\n"))
						} else {
							_, _ = c.Write([]byte(":0\r\n"))
						}
					case "GET":
						v, ok := kv[args[1]]
						mu.Unlock()
						if !ok {
							_, _ = c.Write([]byte("$-1\r\n"))
						} else {
							_, _ = fmt.Fprintf(c, "$%d\r\n%s\r\n", len(v), v)
						}
					default:
						mu.Unlock()
						_, _ = c.Write([]byte("-ERR unknown command\r\n"))
					}
				}
			}(conn)
		}
	}()

	getCmds := func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		out := make([][]string, len(cmds))
		copy(out, cmds)
		return out
	}
	return ln.Addr().String(), getCmds, func() { _ = ln.Close() }
}

func readTestRESPCommand(br *bufio.Reader) ([]string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("expected RESP array, got %q", line)
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for range n {
		lenLine, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimSpace(lenLine)
		sz, err := strconv.Atoi(lenLine[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := br.Read(buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}

func TestValkeyRevocationStore_ExactWireKeyFormat(t *testing.T) {
	addr, getCmds, cleanup := startFakeValkey(t)
	defer cleanup()

	store, err := NewValkeyRevocationStore(ValkeyRevocationConfig{Addr: addr})
	if err != nil {
		t.Fatalf("NewValkeyRevocationStore() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	revoked, err := store.IsJTIRevoked(ctx, "acme", "jti_123")
	if err != nil || revoked {
		t.Fatalf("IsJTIRevoked(before) = (%v, %v), want (false, nil)", revoked, err)
	}

	if err := store.RevokeJTI(ctx, "acme", "jti_123", 45*time.Second); err != nil {
		t.Fatalf("RevokeJTI() error: %v", err)
	}
	revoked, err = store.IsJTIRevoked(ctx, "acme", "jti_123")
	if err != nil || !revoked {
		t.Fatalf("IsJTIRevoked(after) = (%v, %v), want (true, nil)", revoked, err)
	}

	if err := store.SetRevocationEpoch(ctx, "acme", "usr_01", 4); err != nil {
		t.Fatalf("SetRevocationEpoch() error: %v", err)
	}
	epoch, err := store.GetRevocationEpoch(ctx, "acme", "usr_01")
	if err != nil || epoch != 4 {
		t.Fatalf("GetRevocationEpoch() = (%d, %v), want (4, nil)", epoch, err)
	}

	// Verify exact key format matches stravin-edge: auth:jti:revoked:{tenant}:{jti}
	cmds := getCmds()
	foundSet := false
	for _, c := range cmds {
		if len(c) == 5 && c[0] == "SET" && c[1] == "auth:jti:revoked:acme:jti_123" && c[2] == "1" && c[3] == "PX" && c[4] == "45000" {
			foundSet = true
		}
	}
	if !foundSet {
		t.Fatalf("did not observe exact Valkey SET command for auth:jti:revoked:acme:jti_123 in %v", cmds)
	}
}
