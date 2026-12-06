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

// mockAKPSigningKey simulates an RFC 9864 Algorithm Key Pair (e.g. ML-DSA-65)
// with a non-64-byte signature to test polymorphic SigningKey agility.
type mockAKPSigningKey struct {
	kid     string
	alg     string
	pub     []byte
	signErr error
}

func (k *mockAKPSigningKey) KID() string { return k.kid }
func (k *mockAKPSigningKey) Alg() string { return k.alg }
func (k *mockAKPSigningKey) JWK() JWKDocument {
	return JWKDocument{
		Kty: "AKP",
		Use: "sig",
		Alg: k.alg,
		Kid: k.kid,
		Pub: base64.RawURLEncoding.EncodeToString(k.pub),
	}
}

func (k *mockAKPSigningKey) Sign(msg []byte) ([]byte, error) {
	if k.signErr != nil {
		return nil, k.signErr
	}
	// Deterministic 128-byte signature (distinct from Ed25519's 64-byte size)
	// bound to both key material and message.
	sig := make([]byte, 128)
	for i := range sig {
		sig[i] = k.pub[i%len(k.pub)] ^ msg[i%len(msg)] ^ byte(i)
	}
	return sig, nil
}

func (k *mockAKPSigningKey) Verify(msg, sig []byte) bool {
	if len(sig) != 128 {
		return false
	}
	expected, err := k.Sign(msg)
	if err != nil || len(expected) != len(sig) {
		return false
	}
	var diff byte
	for i := range sig {
		diff |= sig[i] ^ expected[i]
	}
	return diff == 0
}

func TestJWKSManager_MixedAlgorithmRotationAndAKP(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mgr, err := NewJWKSManager("https://auth.stravin.internal", 2, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewJWKSManager() error: %v", err)
	}

	// 1. Mint token with default Ed25519 key.
	tokEd, err := mgr.MintToken(MintTokenRequest{
		TenantID: "acme",
		Subject:  "usr_01",
		Audience: "stravin-edge",
		Scopes:   []string{ScopeGitRead},
		TTL:      2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(EdDSA) error: %v", err)
	}

	// 2. Rotate to an RFC 9864 AKP key (ML-DSA-65).
	akpKey := &mockAKPSigningKey{
		kid: "key_akp_mldsa65_01",
		alg: "ML-DSA-65",
		pub: []byte("mock-ml-dsa-65-public-key-material-32bytes!!"),
	}
	gotKID, err := mgr.RotateWithKey(akpKey)
	if err != nil {
		t.Fatalf("RotateWithKey(AKP) error: %v", err)
	}
	if gotKID != akpKey.kid || mgr.ActiveKeyID() != akpKey.kid {
		t.Fatalf("active kid = %q (returned %q), want %q", mgr.ActiveKeyID(), gotKID, akpKey.kid)
	}

	// 3. Mint token with the active AKP key.
	tokAKP, err := mgr.MintToken(MintTokenRequest{
		TenantID: "acme",
		Subject:  "usr_02",
		Audience: "stravin-edge",
		Scopes:   []string{ScopeGitWrite},
		TTL:      2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(AKP) error: %v", err)
	}
	if tokAKP.KeyID != akpKey.kid {
		t.Fatalf("tokAKP.KeyID = %q, want %q", tokAKP.KeyID, akpKey.kid)
	}

	// Verify JWT header carries alg=ML-DSA-65 and non-64-byte signature.
	akpParts := strings.Split(tokAKP.AccessToken, ".")
	if len(akpParts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(akpParts))
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(akpParts[0])
	if err != nil {
		t.Fatalf("decode AKP header: %v", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		t.Fatalf("unmarshal AKP header: %v", err)
	}
	if hdr.Alg != "ML-DSA-65" || hdr.Kid != akpKey.kid || hdr.Typ != "JWT" {
		t.Fatalf("unexpected AKP JWT header: %+v", hdr)
	}
	akpSig, err := base64.RawURLEncoding.DecodeString(akpParts[2])
	if err != nil || len(akpSig) != 128 {
		t.Fatalf("expected 128-byte AKP signature, got len=%d err=%v", len(akpSig), err)
	}

	// 4. JWKS document must contain both AKP (active) and OKP (retained) with clean JSON fields.
	doc := mgr.Document()
	if len(doc.Keys) != 2 {
		t.Fatalf("Document().Keys len = %d, want 2", len(doc.Keys))
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal JWKS document: %v", err)
	}
	var parsedDoc struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(rawDoc, &parsedDoc); err != nil {
		t.Fatalf("unmarshal JWKS document: %v", err)
	}
	akpJSON := parsedDoc.Keys[0]
	if akpJSON["kty"] != "AKP" || akpJSON["alg"] != "ML-DSA-65" || akpJSON["kid"] != akpKey.kid {
		t.Fatalf("unexpected AKP JWK JSON: %v", akpJSON)
	}
	if akpJSON["pub"] != base64.RawURLEncoding.EncodeToString(akpKey.pub) {
		t.Fatalf("unexpected AKP JWK pub: %v", akpJSON["pub"])
	}
	if _, hasCrv := akpJSON["crv"]; hasCrv {
		t.Fatalf("AKP JWK must omit crv, got %v", akpJSON)
	}
	if _, hasX := akpJSON["x"]; hasX {
		t.Fatalf("AKP JWK must omit x, got %v", akpJSON)
	}
	okpJSON := parsedDoc.Keys[1]
	if okpJSON["kty"] != "OKP" || okpJSON["crv"] != "Ed25519" || okpJSON["alg"] != "EdDSA" || okpJSON["kid"] != tokEd.KeyID {
		t.Fatalf("unexpected OKP JWK JSON: %v", okpJSON)
	}
	if _, hasPub := okpJSON["pub"]; hasPub {
		t.Fatalf("OKP JWK must omit pub, got %v", okpJSON)
	}

	// 5. Cross-key verification: both EdDSA and AKP tokens verify simultaneously.
	claimsEd, err := mgr.VerifyToken(tokEd.AccessToken, "stravin-edge")
	if err != nil {
		t.Fatalf("VerifyToken(EdDSA during overlap) error: %v", err)
	}
	if claimsEd.Sub != "usr_01" {
		t.Fatalf("claimsEd.Sub = %q, want usr_01", claimsEd.Sub)
	}
	claimsAKP, err := mgr.VerifyToken(tokAKP.AccessToken, "stravin-edge")
	if err != nil {
		t.Fatalf("VerifyToken(AKP) error: %v", err)
	}
	if claimsAKP.Sub != "usr_02" {
		t.Fatalf("claimsAKP.Sub = %q, want usr_02", claimsAKP.Sub)
	}

	// 6. Algorithm confusion check: AKP kid with EdDSA alg header must be rejected.
	forgedHdr := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"alg":"EdDSA","typ":"JWT","kid":%q}`, akpKey.kid)))
	forgedToken := forgedHdr + "." + akpParts[1] + "." + akpParts[2]
	if _, err := mgr.VerifyToken(forgedToken, "stravin-edge"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for alg mismatch, got %v", err)
	}

	// Tampered AKP signature must be rejected.
	tamperedSig := append([]byte(nil), akpSig...)
	tamperedSig[0] ^= 0xff
	tamperedToken := akpParts[0] + "." + akpParts[1] + "." + base64.RawURLEncoding.EncodeToString(tamperedSig)
	if _, err := mgr.VerifyToken(tamperedToken, "stravin-edge"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for tampered AKP signature, got %v", err)
	}

	// 7. Rotate back to a new default Ed25519 key: maxRetained=2 evicts oldest Ed25519,
	// retaining AKP + newest Ed25519.
	kidEd2, err := mgr.Rotate()
	if err != nil {
		t.Fatalf("Rotate() back to Ed25519 error: %v", err)
	}
	if kidEd2 == tokEd.KeyID || kidEd2 == akpKey.kid {
		t.Fatalf("expected new distinct kid, got %q", kidEd2)
	}
	if _, err := mgr.VerifyToken(tokEd.AccessToken, "stravin-edge"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected oldest EdDSA token evicted, got %v", err)
	}
	if _, err := mgr.VerifyToken(tokAKP.AccessToken, "stravin-edge"); err != nil {
		t.Fatalf("retained AKP token should still verify: %v", err)
	}
	tokEd2, err := mgr.MintToken(MintTokenRequest{
		TenantID: "acme",
		Subject:  "usr_03",
		Audience: "stravin-edge",
		Scopes:   []string{ScopeGitRead},
		TTL:      2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(EdDSA #2) error: %v", err)
	}
	if _, err := mgr.VerifyToken(tokEd2.AccessToken, "stravin-edge"); err != nil {
		t.Fatalf("VerifyToken(EdDSA #2) error: %v", err)
	}
}

func TestJWKSManager_RotateWithKeyValidationAndSignError(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mgr, err := NewJWKSManager("https://auth.stravin.internal", 3, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewJWKSManager() error: %v", err)
	}

	if _, err := mgr.RotateWithKey(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RotateWithKey(nil) = %v, want ErrInvalidInput", err)
	}
	if _, err := mgr.RotateWithKey(&mockAKPSigningKey{kid: "", alg: "ML-DSA-65", pub: []byte("pub")}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RotateWithKey(empty kid) = %v, want ErrInvalidInput", err)
	}
	if _, err := mgr.RotateWithKey(&mockAKPSigningKey{kid: "key_1", alg: "", pub: []byte("pub")}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RotateWithKey(empty alg) = %v, want ErrInvalidInput", err)
	}
	if _, err := mgr.RotateWithKey(&mockAKPSigningKey{kid: "key_none", alg: "none", pub: []byte("pub")}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RotateWithKey(alg=none) = %v, want ErrInvalidInput", err)
	}

	// Duplicate KID must be rejected.
	dupKID := mgr.ActiveKeyID()
	if _, err := mgr.RotateWithKey(&mockAKPSigningKey{kid: dupKID, alg: "ML-DSA-65", pub: []byte("pub")}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RotateWithKey(duplicate kid) = %v, want ErrInvalidInput", err)
	}

	// Sign error propagation in MintToken.
	errSign := errors.New("hsm unavailable")
	if _, err := mgr.RotateWithKey(&mockAKPSigningKey{
		kid:     "key_failing",
		alg:     "ML-DSA-65",
		pub:     []byte("pub"),
		signErr: errSign,
	}); err != nil {
		t.Fatalf("RotateWithKey(failing key) error: %v", err)
	}
	if _, err := mgr.MintToken(MintTokenRequest{
		TenantID: "acme",
		Subject:  "usr_01",
		Audience: "stravin-edge",
		Scopes:   []string{ScopeGitRead},
	}); !errors.Is(err, errSign) {
		t.Fatalf("MintToken(sign error) = %v, want wrapped %v", err, errSign)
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
