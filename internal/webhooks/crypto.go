package webhooks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const (
	// MaxPayloadBytes caps outbound webhook JSON bodies at 1 MiB.
	MaxPayloadBytes = 1 << 20
	secretPrefix    = "whsec_"
	sigPrefix       = "sha256="
)

// SecretCipher encrypts and decrypts webhook signing secrets at rest (KMS envelope seam).
type SecretCipher interface {
	Encrypt(plaintext []byte) ([]byte, error)
	Decrypt(ciphertext []byte) ([]byte, error)
}

// AESGCMCipher implements SecretCipher using AES-256-GCM.
type AESGCMCipher struct {
	aead cipher.AEAD
}

// NewAESGCMCipher creates an AES-256-GCM SecretCipher from a 32-byte key.
// If key is nil or empty, a random ephemeral 32-byte key is generated (for dev/test).
func NewAESGCMCipher(key []byte) (*AESGCMCipher, error) {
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
	return &AESGCMCipher{aead: aead}, nil
}

// Encrypt seals plaintext with a fresh random nonce prefixed to the ciphertext.
func (c *AESGCMCipher) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	return c.aead.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt opens ciphertext produced by Encrypt.
func (c *AESGCMCipher) Decrypt(ciphertext []byte) ([]byte, error) {
	ns := c.aead.NonceSize()
	if len(ciphertext) < ns {
		return nil, fmt.Errorf("ciphertext too short")
	}
	return c.aead.Open(nil, ciphertext[:ns], ciphertext[ns:], nil)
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
