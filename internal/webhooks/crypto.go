package webhooks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
)

const (
	// MaxPayloadBytes caps outbound webhook JSON bodies at 1 MiB.
	MaxPayloadBytes     = 1 << 20
	secretPrefix        = "whsec_"
	sigPrefix           = "sha256="
	envelopeVersion1    = byte(1)
	envelopeHeaderFixed = 3 // 1-byte version + 2-byte big-endian keyID/encDEK length
	defaultCipherKeyID  = "local-v1"
)

// EndpointSecretAAD constructs the canonical additional authenticated data binding
// a webhook signing secret ciphertext to its owning tenant and endpoint.
func EndpointSecretAAD(tenantID, endpointID string) []byte {
	return []byte("tenant:" + tenantID + ":endpoint:" + endpointID)
}

// SecretCipher encrypts and decrypts webhook signing secrets at rest (KMS envelope seam).
type SecretCipher interface {
	Encrypt(plaintext, aad []byte) ([]byte, error)
	Decrypt(ciphertext, aad []byte) ([]byte, error)
}

// CipherOption configures an AESGCMCipher.
type CipherOption func(*AESGCMCipher)

// WithKeyID sets the key identifier embedded in the versioned ciphertext envelope header.
func WithKeyID(keyID string) CipherOption {
	return func(c *AESGCMCipher) {
		c.keyID = strings.TrimSpace(keyID)
	}
}

// AESGCMCipher implements SecretCipher using AES-256-GCM with a versioned envelope header
// ([1B version][2B big-endian keyID len][keyID][12B nonce][ct+tag]) and AAD binding,
// plus backwards-compatible read fallback for legacy unversioned [12B nonce][ct+tag] blobs.
type AESGCMCipher struct {
	aead  cipher.AEAD
	keyID string
}

// NewAESGCMCipher creates an AES-256-GCM SecretCipher from a 32-byte key.
// If key is nil or empty, a random ephemeral 32-byte key is generated (for dev/test).
func NewAESGCMCipher(key []byte, opts ...CipherOption) (*AESGCMCipher, error) {
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, fmt.Errorf("generate ephemeral cipher key: %w", err)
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
	c := &AESGCMCipher{
		aead:  aead,
		keyID: defaultCipherKeyID,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if len(c.keyID) == 0 || len(c.keyID) > math.MaxUint16 {
		return nil, fmt.Errorf("invalid cipher key id length %d", len(c.keyID))
	}
	return c, nil
}

// Encrypt seals plaintext in a versioned envelope authenticated with header || aad.
func (c *AESGCMCipher) Encrypt(plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	keyIDBytes := []byte(c.keyID)
	headerLen := envelopeHeaderFixed + len(keyIDBytes)
	out := make([]byte, headerLen+len(nonce), headerLen+len(nonce)+len(plaintext)+c.aead.Overhead())
	out[0] = envelopeVersion1
	binary.BigEndian.PutUint16(out[1:3], uint16(len(keyIDBytes)))
	copy(out[envelopeHeaderFixed:headerLen], keyIDBytes)
	copy(out[headerLen:headerLen+len(nonce)], nonce)

	return c.aead.Seal(out, nonce, plaintext, buildEnvelopeAAD(out[:headerLen], aad)), nil
}

// Decrypt opens a versioned envelope produced by Encrypt, falling back to legacy
// unversioned [12B nonce][ct+tag] (nil AAD) blobs during rollout.
func (c *AESGCMCipher) Decrypt(ciphertext, aad []byte) ([]byte, error) {
	ns := c.aead.NonceSize()
	minLegacyLen := ns + c.aead.Overhead()
	if len(ciphertext) < minLegacyLen {
		return nil, fmt.Errorf("ciphertext too short")
	}

	var versionedErr error
	if ciphertext[0] == envelopeVersion1 && len(ciphertext) >= envelopeHeaderFixed {
		keyIDLen := int(binary.BigEndian.Uint16(ciphertext[1:3]))
		headerLen := envelopeHeaderFixed + keyIDLen
		if keyIDLen > 0 && len(ciphertext) >= headerLen+minLegacyLen {
			header := ciphertext[:headerLen]
			nonce := ciphertext[headerLen : headerLen+ns]
			body := ciphertext[headerLen+ns:]
			pt, err := c.aead.Open(nil, nonce, body, buildEnvelopeAAD(header, aad))
			if err == nil {
				return pt, nil
			}
			versionedErr = err
		}
	}

	// Read-fallback for legacy unversioned [12B nonce][ct+tag] blobs encrypted with nil AAD.
	pt, legacyErr := c.aead.Open(nil, ciphertext[:ns], ciphertext[ns:], nil)
	if legacyErr == nil {
		return pt, nil
	}
	if versionedErr != nil {
		return nil, fmt.Errorf("decrypt envelope: %w", versionedErr)
	}
	return nil, legacyErr
}

func buildEnvelopeAAD(header, aad []byte) []byte {
	out := make([]byte, len(header)+len(aad))
	copy(out, header)
	copy(out[len(header):], aad)
	return out
}

// GenerateSigningSecret creates a cryptographically random whsec_<64-hex> signing secret.
func GenerateSigningSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", fmt.Errorf("generate signing secret: %w", err)
	}
	return secretPrefix + hex.EncodeToString(raw), nil
}

// SignPayload computes the X-Stravin-Signature-256 header value ("sha256=<hex>").
func SignPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return sigPrefix + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature validates an X-Stravin-Signature-256 header in constant time.
func VerifySignature(secret string, payload []byte, signatureHeader string) bool {
	if secret == "" || !strings.HasPrefix(signatureHeader, sigPrefix) {
		return false
	}
	expected := SignPayload(secret, payload)
	return hmac.Equal([]byte(expected), []byte(signatureHeader))
}

// forbiddenPayloadKeys lists secret/token fields that MUST NEVER be embedded in outbound webhooks.
var forbiddenPayloadKeys = map[string]struct{}{
	"git_token":           {},
	"scoped_git_token":    {},
	"runner_lease_token":  {},
	"oidc_assertion":      {},
	"access_token":        {},
	"refresh_token":       {},
	"signing_secret":      {},
	"signing_secret_once": {},
	"secret":              {},
	"password":            {},
	"authorization":       {},
	"private_key":         {},
}

// SanitizeEventData recursively strips any forbidden secret/token keys from JSON data
// and caps the serialized payload at MaxPayloadBytes (returning truncated=true if capped).
func SanitizeEventData(raw json.RawMessage) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), false
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return json.RawMessage(`{}`), false
	}
	cleaned := stripForbiddenKeys(decoded)
	out, err := json.Marshal(cleaned)
	if err != nil {
		return json.RawMessage(`{}`), false
	}
	if len(out) > MaxPayloadBytes {
		return json.RawMessage(`{"truncated":true}`), true
	}
	return out, false
}

func stripForbiddenKeys(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		res := make(map[string]any, len(typed))
		for k, val := range typed {
			if _, forbidden := forbiddenPayloadKeys[strings.ToLower(k)]; forbidden {
				continue
			}
			res[k] = stripForbiddenKeys(val)
		}
		return res
	case []any:
		res := make([]any, len(typed))
		for i, item := range typed {
			res[i] = stripForbiddenKeys(item)
		}
		return res
	default:
		return v
	}
}
