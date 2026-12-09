package run

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strings"
)

const (
	secretEnvelopeVersion1    = byte(1)
	secretEnvelopeHeaderFixed = 3 // 1-byte version + 2-byte big-endian keyID length
	defaultSecretCipherKeyID  = "local-run-v1"
)

// SecretAAD constructs the canonical additional authenticated data binding
// a secret ciphertext to its owning tenant, scope, scope ID, and normalized name.
func SecretAAD(tenantID string, scope SecretScope, scopeID, name string) []byte {
	return []byte("tenant:" + tenantID + ":scope:" + string(scope) + ":scope_id:" + scopeID + ":name:" + name)
}

// SecretCipher encrypts and decrypts workflow secrets at rest (KMS envelope seam).
type SecretCipher interface {
	Encrypt(plaintext, aad []byte) ([]byte, error)
	Decrypt(ciphertext, aad []byte) ([]byte, error)
}

// SecretCipherOption configures an AESGCMSecretCipher.
type SecretCipherOption func(*AESGCMSecretCipher)

// WithSecretKeyID sets the key identifier embedded in the versioned ciphertext envelope header.
func WithSecretKeyID(keyID string) SecretCipherOption {
	return func(c *AESGCMSecretCipher) {
		c.keyID = strings.TrimSpace(keyID)
	}
}

// AESGCMSecretCipher implements SecretCipher using AES-256-GCM with a versioned envelope header
// ([1B version][2B big-endian keyID len][keyID][12B nonce][ct+tag]) and AAD binding.
type AESGCMSecretCipher struct {
	aead  cipher.AEAD
	keyID string
}

// NewAESGCMSecretCipher creates an AES-256-GCM SecretCipher from a 32-byte key.
// If key is nil or empty, a random ephemeral 32-byte key is generated (for dev/test).
func NewAESGCMSecretCipher(key []byte, opts ...SecretCipherOption) (*AESGCMSecretCipher, error) {
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, fmt.Errorf("generate ephemeral secret cipher key: %w", err)
		}
	}
	if len(key) != 32 {
		sum := sha256.Sum256(key)
		key = sum[:]
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm aead: %w", err)
	}
	c := &AESGCMSecretCipher{
		aead:  aead,
		keyID: defaultSecretCipherKeyID,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if len(c.keyID) == 0 || len(c.keyID) > math.MaxUint16 {
		return nil, fmt.Errorf("invalid secret cipher key id length %d", len(c.keyID))
	}
	return c, nil
}

// Encrypt seals plaintext in a versioned envelope authenticated with header || aad.
func (c *AESGCMSecretCipher) Encrypt(plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	keyIDBytes := []byte(c.keyID)
	headerLen := secretEnvelopeHeaderFixed + len(keyIDBytes)
	out := make([]byte, headerLen+len(nonce), headerLen+len(nonce)+len(plaintext)+c.aead.Overhead())
	out[0] = secretEnvelopeVersion1
	binary.BigEndian.PutUint16(out[1:3], uint16(len(keyIDBytes)))
	copy(out[secretEnvelopeHeaderFixed:headerLen], keyIDBytes)
	copy(out[headerLen:headerLen+len(nonce)], nonce)

	return c.aead.Seal(out, nonce, plaintext, buildSecretEnvelopeAAD(out[:headerLen], aad)), nil
}

// Decrypt opens a versioned envelope produced by Encrypt.
func (c *AESGCMSecretCipher) Decrypt(ciphertext, aad []byte) ([]byte, error) {
	ns := c.aead.NonceSize()
	minPayloadLen := ns + c.aead.Overhead()
	if len(ciphertext) < secretEnvelopeHeaderFixed+minPayloadLen {
		return nil, fmt.Errorf("ciphertext too short")
	}
	if ciphertext[0] != secretEnvelopeVersion1 {
		return nil, fmt.Errorf("unsupported secret envelope version %d", ciphertext[0])
	}
	keyIDLen := int(binary.BigEndian.Uint16(ciphertext[1:3]))
	headerLen := secretEnvelopeHeaderFixed + keyIDLen
	if keyIDLen == 0 || len(ciphertext) < headerLen+minPayloadLen {
		return nil, fmt.Errorf("invalid secret envelope header")
	}
	header := ciphertext[:headerLen]
	nonce := ciphertext[headerLen : headerLen+ns]
	body := ciphertext[headerLen+ns:]
	pt, err := c.aead.Open(nil, nonce, body, buildSecretEnvelopeAAD(header, aad))
	if err != nil {
		return nil, fmt.Errorf("decrypt secret envelope: %w", err)
	}
	return pt, nil
}

func buildSecretEnvelopeAAD(header, aad []byte) []byte {
	out := make([]byte, len(header)+len(aad))
	copy(out, header)
	copy(out[len(header):], aad)
	return out
}
