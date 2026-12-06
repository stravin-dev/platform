package run

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
)

func decodeTestJWTHeader(t *testing.T, rawToken string) map[string]string {
	t.Helper()
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		t.Fatalf("malformed jwt: got %d parts", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode jwt header: %v", err)
	}
	var hdr map[string]string
	if err := json.Unmarshal(raw, &hdr); err != nil {
		t.Fatalf("unmarshal jwt header: %v", err)
	}
	return hdr
}

func TestTokenManager_RuntimeTokenIncludesKIDAndRotatesWithOverlap(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	tm := NewTokenManager([]byte("initial-runtime-secret-32-bytes!"), WithMaxRetainedKeys(2))
	tm.nowSource = func() time.Time { return now }

	kid1 := tm.ActiveKeyID()
	if kid1 == "" {
		t.Fatal("ActiveKeyID() returned empty string")
	}

	tok1, _, err := tm.MintRuntimeToken(RuntimeTokenClaims{
		TenantID: "acme",
		RepoID:   "repo-1",
		Scopes:   []string{"artifact:read"},
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintRuntimeToken(1): %v", err)
	}
	hdr1 := decodeTestJWTHeader(t, tok1)
	if hdr1["alg"] != "HS256" || hdr1["typ"] != "JWT" || hdr1["kid"] != kid1 {
		t.Fatalf("unexpected header for tok1: %+v (want kid=%q)", hdr1, kid1)
	}

	// Rotate to key 2: both key 1 (retained) and key 2 (active) must verify during overlap.
	kid2, err := tm.RotateSecret([]byte("second-runtime-secret-32-bytes!!"))
	if err != nil {
		t.Fatalf("RotateSecret(2): %v", err)
	}
	if kid2 == "" || kid2 == kid1 {
		t.Fatalf("expected distinct kid2, got %q (kid1=%q)", kid2, kid1)
	}
	if tm.ActiveKeyID() != kid2 {
		t.Fatalf("ActiveKeyID() = %q, want %q", tm.ActiveKeyID(), kid2)
	}

	tok2, _, err := tm.MintRuntimeToken(RuntimeTokenClaims{
		TenantID: "acme",
		RepoID:   "repo-1",
		Scopes:   []string{"cache:write"},
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintRuntimeToken(2): %v", err)
	}
	hdr2 := decodeTestJWTHeader(t, tok2)
	if hdr2["kid"] != kid2 {
		t.Fatalf("tok2 kid = %q, want %q", hdr2["kid"], kid2)
	}

	if _, err := tm.Verify(tok1, AudienceRunRuntime); err != nil {
		t.Fatalf("tok1 should verify during overlap after 1 rotation: %v", err)
	}
	if _, err := tm.Verify(tok2, AudienceRunCache); err != nil {
		t.Fatalf("tok2 should verify against active key: %v", err)
	}

	// Rotate to key 3 with maxRetained=2: key 1 must be evicted while key 2 and key 3 remain valid.
	kid3, err := tm.Rotate()
	if err != nil {
		t.Fatalf("Rotate(3): %v", err)
	}
	if kid3 == "" || kid3 == kid2 || kid3 == kid1 {
		t.Fatalf("expected distinct kid3, got %q", kid3)
	}
	tok3, _, err := tm.MintRuntimeToken(RuntimeTokenClaims{
		TenantID: "acme",
		RepoID:   "repo-1",
		Scopes:   []string{"logs:write"},
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintRuntimeToken(3): %v", err)
	}

	if _, err := tm.Verify(tok1, AudienceRunRuntime); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected evicted tok1 rejected with ErrUnauthenticated, got %v", err)
	}
	if _, err := tm.Verify(tok2, AudienceRunRuntime); err != nil {
		t.Fatalf("retained tok2 should still verify: %v", err)
	}
	if _, err := tm.Verify(tok3, AudienceRunRuntime); err != nil {
		t.Fatalf("active tok3 should verify: %v", err)
	}
}

func TestTokenManager_RejectsUnknownAndMismatchedKID(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	secret1 := []byte("secret-one-32-bytes-long-0000001")
	secret2 := []byte("secret-two-32-bytes-long-0000002")
	tm := NewTokenManager(secret1, WithMaxRetainedKeys(2))
	tm.nowSource = func() time.Time { return now }

	kid2, err := tm.RotateSecret(secret2)
	if err != nil {
		t.Fatalf("RotateSecret: %v", err)
	}

	signRaw := func(header map[string]string, secret []byte) string {
		hJSON, _ := json.Marshal(header)
		pJSON, _ := json.Marshal(RuntimeTokenClaims{
			Issuer:    tm.issuer,
			Audience:  []string{AudienceRunRuntime},
			JTI:       "jti_kid_test",
			TenantID:  "acme",
			RepoID:    "repo-1",
			IssuedAt:  now.Unix(),
			ExpiresAt: now.Add(60 * time.Second).Unix(),
		})
		input := base64.RawURLEncoding.EncodeToString(hJSON) + "." + base64.RawURLEncoding.EncodeToString(pJSON)
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write([]byte(input))
		return input + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}

	// Signed with active secret, but claims an unknown kid -> must be rejected.
	unknownKIDTok := signRaw(map[string]string{"alg": "HS256", "typ": "JWT", "kid": "rtk_unknown"}, secret2)
	if _, err := tm.Verify(unknownKIDTok, AudienceRunRuntime); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected unknown kid rejected with ErrUnauthenticated, got %v", err)
	}

	// Claims kid2, but signed with secret1 -> must be rejected (no fallback when kid is specified).
	mismatchedKIDTok := signRaw(map[string]string{"alg": "HS256", "typ": "JWT", "kid": kid2}, secret1)
	if _, err := tm.Verify(mismatchedKIDTok, AudienceRunRuntime); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected mismatched kid/signature rejected with ErrUnauthenticated, got %v", err)
	}
}

func TestTokenManager_LegacyHS256TokenWithoutKIDBackwardsCompatibility(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	secret1 := []byte("legacy-secret-32-bytes-long-0001")
	tm := NewTokenManager(secret1, WithMaxRetainedKeys(2))
	tm.nowSource = func() time.Time { return now }

	mintLegacy := func(secret []byte) string {
		hJSON, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
		pJSON, _ := json.Marshal(RuntimeTokenClaims{
			Issuer:    tm.issuer,
			Audience:  []string{AudienceRunRuntime},
			JTI:       "jti_legacy_1",
			TenantID:  "acme",
			RepoID:    "repo-1",
			IssuedAt:  now.Unix(),
			ExpiresAt: now.Add(60 * time.Second).Unix(),
		})
		input := base64.RawURLEncoding.EncodeToString(hJSON) + "." + base64.RawURLEncoding.EncodeToString(pJSON)
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write([]byte(input))
		return input + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}

	legacyTok := mintLegacy(secret1)
	if _, err := tm.Verify(legacyTok, AudienceRunRuntime); err != nil {
		t.Fatalf("legacy token without kid should verify against active key: %v", err)
	}

	// Still valid during overlap after one rotation.
	if _, err := tm.Rotate(); err != nil {
		t.Fatalf("Rotate(1): %v", err)
	}
	if _, err := tm.Verify(legacyTok, AudienceRunRuntime); err != nil {
		t.Fatalf("legacy token without kid should verify during overlap: %v", err)
	}

	// Evicted after second rotation (maxRetained=2).
	if _, err := tm.Rotate(); err != nil {
		t.Fatalf("Rotate(2): %v", err)
	}
	if _, err := tm.Verify(legacyTok, AudienceRunRuntime); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected evicted legacy token rejected, got %v", err)
	}

	// Legacy token signed with wrong secret must always fail.
	badLegacy := mintLegacy([]byte("wrong-secret-32-bytes-long-99999"))
	if _, err := tm.Verify(badLegacy, AudienceRunRuntime); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected wrong-secret legacy token rejected, got %v", err)
	}
}

func TestTokenManager_ConcurrentRotateMintAndVerify(t *testing.T) {
	// Retain all 6 keys (1 initial + 5 rotations) so concurrent verifies never race with eviction.
	tm := NewTokenManager(nil, WithMaxRetainedKeys(8))

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				tok, _, err := tm.MintRuntimeToken(RuntimeTokenClaims{
					TenantID: "acme",
					RepoID:   "repo-1",
					Scopes:   []string{"artifact:read"},
				}, 60*time.Second)
				if err != nil {
					t.Errorf("MintRuntimeToken: %v", err)
					return
				}
				if _, err := tm.Verify(tok, AudienceRunRuntime); err != nil {
					t.Errorf("Verify: %v", err)
					return
				}
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 5 {
			if _, err := tm.Rotate(); err != nil {
				t.Errorf("Rotate: %v", err)
				return
			}
		}
	}()
	wg.Wait()
}

func TestTokenManager_GitReadTokenUsesAuthJWKSAndVerifiesEndToEnd(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	jwksMgr, err := auth.NewJWKSManager(auth.DefaultIssuer, 2, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}

	tm := NewTokenManager([]byte("runtime-hmac-secret-32-bytes-!!!"), WithEdgeTokenSigner(jwksMgr))
	tm.nowSource = func() time.Time { return now }

	commitOID := "0123456789abcdef0123456789abcdef01234567"
	gitTok, jti, err := tm.MintGitReadToken(RuntimeTokenClaims{
		Subject:   "job_123",
		TenantID:  "acme",
		RepoID:    "repo-1",
		JobID:     "job_123",
		RefScope:  "refs/heads/main",
		CommitOID: commitOID,
	}, 5*time.Minute) // exceeds MaxGitTokenTTL; must clamp to 120s
	if err != nil {
		t.Fatalf("MintGitReadToken: %v", err)
	}
	if jti == "" {
		t.Fatal("expected non-empty jti")
	}

	// Header must use asymmetric EdDSA + JWKS active kid (never HS256).
	hdr := decodeTestJWTHeader(t, gitTok)
	if hdr["alg"] != "EdDSA" || hdr["typ"] != "JWT" || hdr["kid"] != jwksMgr.ActiveKeyID() {
		t.Fatalf("unexpected git:read header: %+v (want alg=EdDSA kid=%q)", hdr, jwksMgr.ActiveKeyID())
	}

	// End-to-end verification via stravin-auth JWKSManager (and raw Ed25519 public key from JWKS Document as stravin-edge does).
	edgeClaims, err := jwksMgr.VerifyToken(gitTok, AudienceCoreEdge)
	if err != nil {
		t.Fatalf("jwksMgr.VerifyToken(AudienceCoreEdge): %v", err)
	}
	if edgeClaims.Iss != auth.DefaultIssuer || edgeClaims.Aud != AudienceCoreEdge ||
		edgeClaims.TenantID != "acme" || edgeClaims.RepoID != "repo-1" ||
		edgeClaims.CommitOID != commitOID || len(edgeClaims.Scopes) != 1 || edgeClaims.Scopes[0] != "git:read" {
		t.Fatalf("unexpected edge claims: %+v", edgeClaims)
	}
	if edgeClaims.Exp-edgeClaims.Iat != int64(MaxGitTokenTTL.Seconds()) {
		t.Fatalf("ttl = %ds, want clamped %ds", edgeClaims.Exp-edgeClaims.Iat, int64(MaxGitTokenTTL.Seconds()))
	}

	doc := jwksMgr.Document()
	if len(doc.Keys) != 1 || doc.Keys[0].Kid != hdr["kid"] || doc.Keys[0].Kty != "OKP" || doc.Keys[0].Crv != "Ed25519" {
		t.Fatalf("unexpected JWKS document: %+v", doc)
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(doc.Keys[0].X)
	if err != nil {
		t.Fatalf("decode jwk x: %v", err)
	}
	parts := strings.Split(gitTok, ".")
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode jwt sig: %v", err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(parts[0]+"."+parts[1]), sigBytes) {
		t.Fatal("raw Ed25519 JWKS verification failed")
	}

	// TokenManager.Verify(AudienceCoreEdge) validates via edgeSigner and populates RuntimeTokenClaims.
	rtClaims, err := tm.Verify(gitTok, AudienceCoreEdge)
	if err != nil {
		t.Fatalf("tm.Verify(AudienceCoreEdge): %v", err)
	}
	if rtClaims.TenantID != "acme" || rtClaims.RepoID != "repo-1" || rtClaims.CommitOID != commitOID || !rtClaims.HasScope("git:read") {
		t.Fatalf("unexpected RuntimeTokenClaims: %+v", rtClaims)
	}

	// Must not verify for runtime or cache audiences.
	if _, err := tm.Verify(gitTok, AudienceRunRuntime); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected git:read rejected for runtime aud, got %v", err)
	}
	if _, err := tm.Verify(gitTok, AudienceRunCache); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected git:read rejected for cache aud, got %v", err)
	}

	// Local JTI revocation still blocks verification.
	tm.RevokeJTI(jti)
	if _, err := tm.Verify(gitTok, AudienceCoreEdge); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected revoked git:read token rejected, got %v", err)
	}
}

type testPQCSigningKey struct {
	kid    string
	alg    string
	secret []byte
}

func (k *testPQCSigningKey) KID() string { return k.kid }
func (k *testPQCSigningKey) Alg() string { return k.alg }
func (k *testPQCSigningKey) JWK() auth.JWKDocument {
	return auth.JWKDocument{
		Kty: "AKP",
		Use: "sig",
		Alg: k.alg,
		Kid: k.kid,
		Pub: base64.RawURLEncoding.EncodeToString([]byte("mock-ml-dsa-pub-" + k.kid)),
	}
}
func (k *testPQCSigningKey) Sign(msg []byte) ([]byte, error) {
	mac := hmac.New(sha256.New, k.secret)
	_, _ = mac.Write(msg)
	return mac.Sum(nil), nil
}
func (k *testPQCSigningKey) Verify(msg, sig []byte) bool {
	expected, _ := k.Sign(msg)
	return hmac.Equal(expected, sig)
}

func TestTokenManager_GitReadTokenSurvivesJWKSMixedAlgorithmRotation(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	jwksMgr, err := auth.NewJWKSManager(auth.DefaultIssuer, 2, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewJWKSManager: %v", err)
	}
	tm := NewTokenManager(nil, WithEdgeTokenSigner(jwksMgr))
	tm.nowSource = func() time.Time { return now }

	commitOID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokEd, _, err := tm.MintGitReadToken(RuntimeTokenClaims{
		TenantID:  "acme",
		RepoID:    "repo-1",
		CommitOID: commitOID,
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintGitReadToken(EdDSA): %v", err)
	}

	// Rotate JWKS to a polymorphic AKP (ML-DSA-65) key.
	pqcKey := &testPQCSigningKey{kid: "key_mldsa_1", alg: "ML-DSA-65", secret: []byte("pqc-test-key")}
	if _, err := jwksMgr.RotateWithKey(pqcKey); err != nil {
		t.Fatalf("RotateWithKey(ML-DSA-65): %v", err)
	}

	tokPQC, _, err := tm.MintGitReadToken(RuntimeTokenClaims{
		TenantID:  "acme",
		RepoID:    "repo-1",
		CommitOID: commitOID,
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintGitReadToken(ML-DSA-65): %v", err)
	}
	hdrPQC := decodeTestJWTHeader(t, tokPQC)
	if hdrPQC["alg"] != "ML-DSA-65" || hdrPQC["kid"] != "key_mldsa_1" {
		t.Fatalf("unexpected PQC token header: %+v", hdrPQC)
	}

	// Overlap: both EdDSA and ML-DSA-65 tokens verify via JWKS and TokenManager.
	if _, err := tm.Verify(tokEd, AudienceCoreEdge); err != nil {
		t.Fatalf("EdDSA token should verify during overlap: %v", err)
	}
	if _, err := tm.Verify(tokPQC, AudienceCoreEdge); err != nil {
		t.Fatalf("ML-DSA-65 token should verify: %v", err)
	}

	// Another rotation evicts the EdDSA key (maxRetained=2).
	if _, err := jwksMgr.Rotate(); err != nil {
		t.Fatalf("Rotate(): %v", err)
	}
	if _, err := tm.Verify(tokEd, AudienceCoreEdge); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected evicted EdDSA token rejected, got %v", err)
	}
	if _, err := tm.Verify(tokPQC, AudienceCoreEdge); err != nil {
		t.Fatalf("retained ML-DSA-65 token should still verify: %v", err)
	}
}

func TestTokenManager_DefaultEdgeSignerIsAsymmetricJWKS(t *testing.T) {
	tm := NewTokenManager(nil)
	gitTok, _, err := tm.MintGitReadToken(RuntimeTokenClaims{
		TenantID:  "acme",
		RepoID:    "repo-1",
		CommitOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintGitReadToken: %v", err)
	}
	hdr := decodeTestJWTHeader(t, gitTok)
	if hdr["alg"] != "EdDSA" || hdr["kid"] == "" {
		t.Fatalf("default git:read token must be asymmetric EdDSA with kid, got %+v", hdr)
	}
	if _, err := tm.Verify(gitTok, AudienceCoreEdge); err != nil {
		t.Fatalf("Verify(AudienceCoreEdge): %v", err)
	}
}
