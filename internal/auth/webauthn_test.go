package auth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
)

// Minimal CBOR encoder helpers for constructing realistic WebAuthn test vectors.
func cborAppendHead(dst []byte, major byte, n uint64) []byte {
	m := major << 5
	switch {
	case n < 24:
		return append(dst, m|byte(n))
	case n <= 0xFF:
		return append(dst, m|24, byte(n))
	case n <= 0xFFFF:
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		return append(append(dst, m|25), b[:]...)
	default:
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		return append(append(dst, m|26), b[:]...)
	}
}

func cborUint(n uint64) []byte { return cborAppendHead(nil, 0, n) }
func cborNeg(n int64) []byte   { return cborAppendHead(nil, 1, uint64(-1-n)) }
func cborBytes(b []byte) []byte {
	return append(cborAppendHead(nil, 2, uint64(len(b))), b...)
}
func cborText(s string) []byte {
	return append(cborAppendHead(nil, 3, uint64(len(s))), []byte(s)...)
}

func encodeCOSEEd25519(pub ed25519.PublicKey) []byte {
	// Map of 4 entries: {1: 1 (OKP), 3: -8 (EdDSA), -1: 6 (Ed25519), -2: x}
	out := cborAppendHead(nil, 5, 4)
	out = append(out, cborUint(1)...)
	out = append(out, cborUint(1)...)
	out = append(out, cborUint(3)...)
	out = append(out, cborNeg(coseAlgEdDSA)...)
	out = append(out, cborNeg(-1)...)
	out = append(out, cborUint(6)...)
	out = append(out, cborNeg(-2)...)
	out = append(out, cborBytes(pub)...)
	return out
}

func encodeCOSEES256(pub *ecdsa.PublicKey) []byte {
	// Map of 5 entries: {1: 2 (EC2), 3: -7 (ES256), -1: 1 (P-256), -2: x, -3: y}
	uncompressed, err := pub.Bytes()
	if err != nil {
		panic(err)
	}
	x := uncompressed[1:33]
	y := uncompressed[33:65]
	out := cborAppendHead(nil, 5, 5)
	out = append(out, cborUint(1)...)
	out = append(out, cborUint(2)...)
	out = append(out, cborUint(3)...)
	out = append(out, cborNeg(coseAlgES256)...)
	out = append(out, cborNeg(-1)...)
	out = append(out, cborUint(1)...)
	out = append(out, cborNeg(-2)...)
	out = append(out, cborBytes(x)...)
	out = append(out, cborNeg(-3)...)
	out = append(out, cborBytes(y)...)
	return out
}

func buildAttestationObject(rpID string, credID, coseKey []byte, signCount uint32) string {
	rpHash := sha256.Sum256([]byte(rpID))
	authData := make([]byte, 0, 37+18+len(credID)+len(coseKey))
	authData = append(authData, rpHash[:]...)
	authData = append(authData, 0x41) // UP | AT
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	authData = append(authData, sc[:]...)
	authData = append(authData, make([]byte, 16)...) // AAGUID
	var idLen [2]byte
	binary.BigEndian.PutUint16(idLen[:], uint16(len(credID)))
	authData = append(authData, idLen[:]...)
	authData = append(authData, credID...)
	authData = append(authData, coseKey...)

	// CBOR map: {"fmt": "none", "authData": authData, "attStmt": {}}
	att := cborAppendHead(nil, 5, 3)
	att = append(att, cborText("fmt")...)
	att = append(att, cborText("none")...)
	att = append(att, cborText("authData")...)
	att = append(att, cborBytes(authData)...)
	att = append(att, cborText("attStmt")...)
	att = append(att, cborAppendHead(nil, 5, 0)...)
	return base64.RawURLEncoding.EncodeToString(att)
}

func buildClientDataJSON(t *testing.T, typ, challenge, origin string) (raw []byte, encoded string) {
	t.Helper()
	b, err := json.Marshal(map[string]string{
		"type":      typ,
		"challenge": challenge,
		"origin":    origin,
	})
	if err != nil {
		t.Fatalf("json.Marshal clientData: %v", err)
	}
	return b, base64.RawURLEncoding.EncodeToString(b)
}

func buildAssertionAuthData(rpID string, flags byte, signCount uint32) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	out := make([]byte, 0, 37)
	out = append(out, rpHash[:]...)
	out = append(out, flags)
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	out = append(out, sc[:]...)
	return out
}

func TestWebAuthnVerifier_Ed25519AndES256(t *testing.T) {
	v := NewWebAuthnVerifier(WebAuthnConfig{
		RPID:     "stravin.local",
		RPOrigin: "https://stravin.local",
	})

	t.Run("Ed25519 passkey register and assert", func(t *testing.T) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		challenge, err := NewChallenge()
		if err != nil {
			t.Fatal(err)
		}
		credID := []byte("cred-ed25519-001")
		_, cdB64 := buildClientDataJSON(t, "webauthn.create", challenge, "https://stravin.local")
		attB64 := buildAttestationObject("stravin.local", credID, encodeCOSEEd25519(pub), 1)

		reg, err := v.VerifyRegistration(challenge, RegistrationPayload{
			ClientDataJSON:    cdB64,
			AttestationObject: attB64,
		})
		if err != nil {
			t.Fatalf("VerifyRegistration() error: %v", err)
		}
		if reg.SignCount != 1 {
			t.Fatalf("signCount = %d, want 1", reg.SignCount)
		}

		// Assert with advancing signCount=2
		loginChal, _ := NewChallenge()
		cdRaw, loginCDB64 := buildClientDataJSON(t, "webauthn.get", loginChal, "https://stravin.local")
		authData := buildAssertionAuthData("stravin.local", 0x01, 2)
		cdHash := sha256.Sum256(cdRaw)
		sig := ed25519.Sign(priv, append(append([]byte(nil), authData...), cdHash[:]...))

		cred := PasskeyCredential{
			CredentialID:  reg.CredentialID,
			PublicKeyCOSE: reg.PublicKeyCOSE,
			SignCount:     reg.SignCount,
		}
		nextCount, err := v.VerifyAssertion(loginChal, cred, AssertionPayload{
			CredentialID:      reg.CredentialID,
			ClientDataJSON:    loginCDB64,
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(authData),
			Signature:         base64.RawURLEncoding.EncodeToString(sig),
		})
		if err != nil {
			t.Fatalf("VerifyAssertion() error: %v", err)
		}
		if nextCount != 2 {
			t.Fatalf("nextCount = %d, want 2", nextCount)
		}

		// Cloned authenticator (non-advancing signCount=2 <= 2) must be rejected
		cred.SignCount = nextCount
		if _, err := v.VerifyAssertion(loginChal, cred, AssertionPayload{
			CredentialID:      reg.CredentialID,
			ClientDataJSON:    loginCDB64,
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(authData),
			Signature:         base64.RawURLEncoding.EncodeToString(sig),
		}); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for non-advancing sign_count, got %v", err)
		}
	})

	t.Run("ES256 P-256 passkey register, assert, and bad origin/signature rejection", func(t *testing.T) {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		challenge, _ := NewChallenge()
		credID := []byte("cred-es256-001")
		_, cdB64 := buildClientDataJSON(t, "webauthn.create", challenge, "https://stravin.local")
		attB64 := buildAttestationObject("stravin.local", credID, encodeCOSEES256(&priv.PublicKey), 0)

		reg, err := v.VerifyRegistration(challenge, RegistrationPayload{
			ClientDataJSON:    cdB64,
			AttestationObject: attB64,
		})
		if err != nil {
			t.Fatalf("VerifyRegistration(ES256) error: %v", err)
		}

		loginChal, _ := NewChallenge()
		cdRaw, loginCDB64 := buildClientDataJSON(t, "webauthn.get", loginChal, "https://stravin.local")
		authData := buildAssertionAuthData("stravin.local", 0x01, 0)
		cdHash := sha256.Sum256(cdRaw)
		digest := sha256.Sum256(append(append([]byte(nil), authData...), cdHash[:]...))
		sig, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
		if err != nil {
			t.Fatal(err)
		}

		cred := PasskeyCredential{
			CredentialID:  reg.CredentialID,
			PublicKeyCOSE: reg.PublicKeyCOSE,
			SignCount:     0,
		}
		if _, err := v.VerifyAssertion(loginChal, cred, AssertionPayload{
			CredentialID:      reg.CredentialID,
			ClientDataJSON:    loginCDB64,
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(authData),
			Signature:         base64.RawURLEncoding.EncodeToString(sig),
		}); err != nil {
			t.Fatalf("VerifyAssertion(ES256) error: %v", err)
		}

		// Tampered signature must fail
		sig[len(sig)-1] ^= 0xFF
		if _, err := v.VerifyAssertion(loginChal, cred, AssertionPayload{
			CredentialID:      reg.CredentialID,
			ClientDataJSON:    loginCDB64,
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(authData),
			Signature:         base64.RawURLEncoding.EncodeToString(sig),
		}); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for tampered signature, got %v", err)
		}

		// Wrong origin must fail
		_, badOriginCD := buildClientDataJSON(t, "webauthn.create", challenge, "https://evil.example")
		if _, err := v.VerifyRegistration(challenge, RegistrationPayload{
			ClientDataJSON:    badOriginCD,
			AttestationObject: attB64,
		}); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for wrong origin, got %v", err)
		}
	})
}

func encodeNestedCBORArray(depth int) []byte {
	out := make([]byte, 0, depth+1)
	for range depth {
		out = cborAppendHead(out, 4, 1)
	}
	return append(out, cborUint(0)...)
}

func encodeNestedCBORMap(depth int) []byte {
	out := make([]byte, 0, depth*2+1)
	for range depth {
		out = cborAppendHead(out, 5, 1)
		out = append(out, cborUint(1)...)
	}
	return append(out, cborUint(0)...)
}

func TestWebAuthnCBOR_MaxDepth(t *testing.T) {
	v := NewWebAuthnVerifier(WebAuthnConfig{
		RPID:     "stravin.local",
		RPOrigin: "https://stravin.local",
	})
	challenge, err := NewChallenge()
	if err != nil {
		t.Fatal(err)
	}
	_, cdB64 := buildClientDataJSON(t, "webauthn.create", challenge, "https://stravin.local")

	tests := []struct {
		name    string
		payload []byte
	}{
		{name: "nested arrays depth 20", payload: encodeNestedCBORArray(20)},
		{name: "nested arrays depth 10000", payload: encodeNestedCBORArray(10000)},
		{name: "nested maps depth 20", payload: encodeNestedCBORMap(20)},
		{name: "nested maps depth 10000", payload: encodeNestedCBORMap(10000)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := v.VerifyRegistration(challenge, RegistrationPayload{
				ClientDataJSON:    cdB64,
				AttestationObject: base64.RawURLEncoding.EncodeToString(tc.payload),
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
		})
	}
}

func TestWebAuthnCBOR_UnhashableMapKeys(t *testing.T) {
	v := NewWebAuthnVerifier(WebAuthnConfig{
		RPID:     "stravin.local",
		RPOrigin: "https://stravin.local",
	})
	challenge, err := NewChallenge()
	if err != nil {
		t.Fatal(err)
	}
	_, cdB64 := buildClientDataJSON(t, "webauthn.create", challenge, "https://stravin.local")

	mapWithKey := func(encodedKey []byte) []byte {
		out := cborAppendHead(nil, 5, 1)
		out = append(out, encodedKey...)
		return append(out, cborUint(1)...)
	}

	tests := []struct {
		name    string
		payload []byte
	}{
		{name: "byte string key", payload: mapWithKey(cborBytes([]byte("k")))},
		{name: "array key", payload: mapWithKey(cborAppendHead(nil, 4, 0))},
		{name: "map key", payload: mapWithKey(cborAppendHead(nil, 5, 0))},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := v.VerifyRegistration(challenge, RegistrationPayload{
				ClientDataJSON:    cdB64,
				AttestationObject: base64.RawURLEncoding.EncodeToString(tc.payload),
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
		})
	}
}
