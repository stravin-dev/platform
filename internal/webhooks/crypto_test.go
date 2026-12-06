package webhooks

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func encryptLegacyRawAESGCM(t *testing.T, key, nonce, plaintext []byte) []byte {
	t.Helper()
	if len(key) != 32 {
		sum := sha256.Sum256(key)
		key = sum[:]
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	if nonce == nil {
		nonce = make([]byte, aead.NonceSize())
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			t.Fatalf("generate nonce: %v", err)
		}
	}
	return aead.Seal(append([]byte(nil), nonce...), nonce, plaintext, nil)
}

func TestAESGCMCipher_VersionedEnvelopeRoundTrip(t *testing.T) {
	key := []byte("test-webhook-master-key-32-bytes!")
	c, err := NewAESGCMCipher(key, WithKeyID("kms-key-2026"))
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}

	aad := EndpointSecretAAD("tenant_1", "whep_abc")
	plaintext := []byte("whsec_0123456789abcdef0123456789abcdef")

	ct, err := c.Encrypt(plaintext, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	if ct[0] != envelopeVersion1 {
		t.Fatalf("version byte = %d, want %d", ct[0], envelopeVersion1)
	}
	metaLen := int(binary.BigEndian.Uint16(ct[1:3]))
	if metaLen != len("kms-key-2026") {
		t.Fatalf("keyID length = %d, want %d", metaLen, len("kms-key-2026"))
	}
	if gotKeyID := string(ct[3 : 3+metaLen]); gotKeyID != "kms-key-2026" {
		t.Fatalf("keyID = %q, want %q", gotKeyID, "kms-key-2026")
	}

	pt, err := c.Decrypt(ct, aad)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(pt, plaintext) {
		t.Fatalf("Decrypt = %q, want %q", pt, plaintext)
	}
}

func TestAESGCMCipher_DefaultKeyID(t *testing.T) {
	c, err := NewAESGCMCipher([]byte("test-webhook-master-key-32-bytes!"))
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}
	ct, err := c.Encrypt([]byte("whsec_default"), EndpointSecretAAD("t1", "whep_1"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	metaLen := int(binary.BigEndian.Uint16(ct[1:3]))
	if got := string(ct[3 : 3+metaLen]); got != defaultCipherKeyID {
		t.Fatalf("default keyID = %q, want %q", got, defaultCipherKeyID)
	}
}

func TestAESGCMCipher_AADAndHeaderTamperRejected(t *testing.T) {
	c, err := NewAESGCMCipher([]byte("test-webhook-master-key-32-bytes!"))
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}
	aad := EndpointSecretAAD("tenant_a", "whep_1")
	ct, err := c.Encrypt([]byte("whsec_secret"), aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	cases := []struct {
		name string
		blob []byte
		aad  []byte
	}{
		{"wrong tenant AAD", ct, EndpointSecretAAD("tenant_b", "whep_1")},
		{"wrong endpoint AAD", ct, EndpointSecretAAD("tenant_a", "whep_2")},
		{"nil AAD", ct, nil},
		{"tampered version byte", func() []byte { b := bytes.Clone(ct); b[0] ^= 0xff; return b }(), aad},
		{"tampered keyID byte", func() []byte { b := bytes.Clone(ct); b[3] ^= 0x01; return b }(), aad},
		{"tampered ciphertext byte", func() []byte { b := bytes.Clone(ct); b[len(b)-1] ^= 0x01; return b }(), aad},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := c.Decrypt(tc.blob, tc.aad); err == nil {
				t.Fatalf("expected Decrypt to fail for %s, got nil", tc.name)
			}
		})
	}
}

func TestAESGCMCipher_LegacyUnversionedFallback(t *testing.T) {
	key := []byte("legacy-webhook-master-key-32bytes")
	c, err := NewAESGCMCipher(key)
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}
	secret := []byte("whsec_legacy_unversioned_secret_value")
	aad := EndpointSecretAAD("tenant_legacy", "whep_legacy")

	t.Run("random nonce legacy blob", func(t *testing.T) {
		legacyBlob := encryptLegacyRawAESGCM(t, key, nil, secret)
		pt, err := c.Decrypt(legacyBlob, aad)
		if err != nil {
			t.Fatalf("Decrypt legacy blob: %v", err)
		}
		if !bytes.Equal(pt, secret) {
			t.Fatalf("Decrypt = %q, want %q", pt, secret)
		}
	})

	t.Run("legacy blob whose nonce mimics v1 header", func(t *testing.T) {
		// Nonce starts with version=0x01 and uint16 length=4 so naive version-only
		// parsing would treat it as v1; fallback must still recover the legacy blob.
		collidingNonce := []byte{envelopeVersion1, 0x00, 0x04, 't', 'e', 's', 't', 0xaa, 0xbb, 0xcc, 0xdd, 0xee}
		legacyBlob := encryptLegacyRawAESGCM(t, key, collidingNonce, secret)
		pt, err := c.Decrypt(legacyBlob, aad)
		if err != nil {
			t.Fatalf("Decrypt colliding legacy blob: %v", err)
		}
		if !bytes.Equal(pt, secret) {
			t.Fatalf("Decrypt = %q, want %q", pt, secret)
		}
	})
}

func TestAESGCMCipher_InvalidInputs(t *testing.T) {
	if _, err := NewAESGCMCipher([]byte("key"), WithKeyID("")); err == nil {
		t.Fatalf("expected error for empty keyID")
	}
	if _, err := NewAESGCMCipher([]byte("key"), WithKeyID(strings.Repeat("k", 70000))); err == nil {
		t.Fatalf("expected error for oversized keyID")
	}

	c, err := NewAESGCMCipher([]byte("key"))
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}
	if _, err := c.Decrypt([]byte("short"), nil); err == nil {
		t.Fatalf("expected error for truncated ciphertext")
	}
}

func TestService_CrossEndpointTransplantRejectedAndLegacyDelivered(t *testing.T) {
	key := []byte("service-test-master-key-32-bytes!")
	c, err := NewAESGCMCipher(key)
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}
	store := NewMemoryStore()

	var gotSig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-Stravin-Signature-256")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc, err := NewService(store,
		WithCipher(c),
		WithSSRFConfig(testSSRFConfig()),
		WithHTTPClient(srv.Client()),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ctx := tenant.WithTenant(context.Background(), "tenant_sec")
	epA, err := svc.CreateEndpoint(ctx, CreateEndpointInput{URL: srv.URL, Events: []string{"push"}})
	if err != nil {
		t.Fatalf("CreateEndpoint A: %v", err)
	}
	epB, err := svc.CreateEndpoint(ctx, CreateEndpointInput{URL: srv.URL, Events: []string{"push"}})
	if err != nil {
		t.Fatalf("CreateEndpoint B: %v", err)
	}

	// Transplant epA's ciphertext onto epB: AAD binding must reject decryption.
	epBStored, err := store.GetEndpoint(ctx, "tenant_sec", epB.Endpoint.ID)
	if err != nil {
		t.Fatalf("GetEndpoint B: %v", err)
	}
	epBStored.SigningSecretCiphertext = bytes.Clone(epA.Endpoint.SigningSecretCiphertext)
	if err := store.UpdateEndpoint(ctx, epBStored); err != nil {
		t.Fatalf("UpdateEndpoint B: %v", err)
	}
	if _, err := svc.PingEndpoint(ctx, epB.Endpoint.ID); err == nil {
		t.Fatalf("expected PingEndpoint to reject transplanted ciphertext from another endpoint")
	}

	// Replace epA's ciphertext with a legacy unversioned blob: delivery must still succeed.
	legacySecret := "whsec_legacy_endpoint_secret"
	epAStored, err := store.GetEndpoint(ctx, "tenant_sec", epA.Endpoint.ID)
	if err != nil {
		t.Fatalf("GetEndpoint A: %v", err)
	}
	epAStored.SigningSecretCiphertext = encryptLegacyRawAESGCM(t, key, nil, []byte(legacySecret))
	if err := store.UpdateEndpoint(ctx, epAStored); err != nil {
		t.Fatalf("UpdateEndpoint A: %v", err)
	}
	delivery, err := svc.PingEndpoint(ctx, epA.Endpoint.ID)
	if err != nil {
		t.Fatalf("PingEndpoint with legacy secret: %v", err)
	}
	if delivery.Status != DeliveryStatusSuccess || !strings.HasPrefix(gotSig, "sha256=") {
		t.Fatalf("unexpected delivery status=%s sig=%q", delivery.Status, gotSig)
	}
}
