package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math/big"
	"strings"
	"testing"
)

func buildTestRSAJWKAndSig(t *testing.T, bits int, input []byte) (oidcJWK, []byte) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatalf("rsa.GenerateKey(%d): %v", bits, err)
	}
	digest := sha256.Sum256(input)
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("rsa.SignPKCS1v15: %v", err)
	}
	jwk := oidcJWK{
		Kty: "RSA",
		Use: "sig",
		Alg: "RS256",
		Kid: "test-rsa",
		N:   base64.RawURLEncoding.EncodeToString(priv.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes()),
	}
	return jwk, sig
}

func TestVerifyJWKSignature_RSAModulusFloor(t *testing.T) {
	input := []byte("eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ1c2VyXzEifQ")

	t.Run("rejects 1024-bit RSA key", func(t *testing.T) {
		jwk, sig := buildTestRSAJWKAndSig(t, 1024, input)
		err := verifyJWKSignature("RS256", jwk, input, sig)
		if err == nil {
			t.Fatalf("expected 1024-bit RSA JWK to be rejected, got nil")
		}
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
		if !strings.Contains(err.Error(), "2048") {
			t.Fatalf("expected error to mention 2048-bit floor, got %v", err)
		}
	})

	t.Run("accepts 2048-bit RSA key", func(t *testing.T) {
		jwk, sig := buildTestRSAJWKAndSig(t, 2048, input)
		if err := verifyJWKSignature("RS256", jwk, input, sig); err != nil {
			t.Fatalf("expected 2048-bit RSA JWK to be accepted, got %v", err)
		}
	})
}
