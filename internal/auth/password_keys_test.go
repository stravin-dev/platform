package auth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func fastHasher() *PasswordHasher {
	return NewPasswordHasher(Argon2Params{
		MemoryKiB: 8 * 1024,
		Time:      1,
		Threads:   1,
		SaltLen:   16,
		KeyLen:    32,
	})
}

func TestPasswordHasher_Argon2id(t *testing.T) {
	h := fastHasher()

	hash1, err := h.Hash("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("Hash() error: %v", err)
	}
	if !strings.HasPrefix(hash1, "$argon2id$v=19$") {
		t.Fatalf("expected argon2id PHC prefix, got %q", hash1)
	}
	hash2, err := h.Hash("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("Hash() second call error: %v", err)
	}
	if hash1 == hash2 {
		t.Fatal("expected unique random salts for identical passwords")
	}

	ok, err := h.Verify("correct-horse-battery-staple", hash1)
	if err != nil || !ok {
		t.Fatalf("Verify(correct) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = h.Verify("wrong-password", hash1)
	if err != nil || ok {
		t.Fatalf("Verify(wrong) = (%v, %v), want (false, nil)", ok, err)
	}

	if _, err := h.Hash("short"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for short password, got %v", err)
	}
	if _, err := h.Verify("password123", "$bcrypt$2a$10$invalid"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for non-argon2id hash, got %v", err)
	}
}

func generateTestSSHEd25519(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " alice@stravin"
}

func TestParseSSHPublicKey(t *testing.T) {
	edLine := generateTestSSHEd25519(t)
	parsed, err := ParseSSHPublicKey(edLine)
	if err != nil {
		t.Fatalf("ParseSSHPublicKey(ed25519) error: %v", err)
	}
	if parsed.Algorithm != ssh.KeyAlgoED25519 {
		t.Fatalf("algorithm = %q, want %q", parsed.Algorithm, ssh.KeyAlgoED25519)
	}
	if !strings.HasPrefix(parsed.Fingerprint, "SHA256:") {
		t.Fatalf("fingerprint = %q, want SHA256: prefix", parsed.Fingerprint)
	}

	// ECDSA P-256
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	ecSSH, err := ssh.NewPublicKey(&ecPriv.PublicKey)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey(ecdsa): %v", err)
	}
	if _, err := ParseSSHPublicKey(string(ssh.MarshalAuthorizedKey(ecSSH))); err != nil {
		t.Fatalf("ParseSSHPublicKey(ecdsa) error: %v", err)
	}

	// Weak 1024-bit RSA must be rejected
	weakRSA, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("rsa.GenerateKey(1024): %v", err)
	}
	weakSSH, err := ssh.NewPublicKey(&weakRSA.PublicKey)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey(weak rsa): %v", err)
	}
	if _, err := ParseSSHPublicKey(string(ssh.MarshalAuthorizedKey(weakSSH))); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for 1024-bit RSA key, got %v", err)
	}

	if _, err := ParseSSHPublicKey("not-a-valid-key"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for garbage key, got %v", err)
	}
}

func buildTestArmoredGPGKey(t *testing.T, uid string, seed byte) string {
	t.Helper()
	// Construct a minimal valid RFC 4880 v4 Ed25519 (alg 22) Public-Key packet + User ID packet.
	pubBody := make([]byte, 0, 48)
	pubBody = append(pubBody, 4)                                                       // v4
	pubBody = append(pubBody, 0x67, 0x00, 0x00, 0x01)                                  // creation timestamp
	pubBody = append(pubBody, 22)                                                      // EdDSA (Ed25519)
	pubBody = append(pubBody, 9, 0x2B, 0x06, 0x01, 0x04, 0x01, 0xDA, 0x47, 0x0F, 0x01) // Ed25519 OID
	keyData := make([]byte, 33)
	keyData[0] = 0x40
	for i := 1; i < len(keyData); i++ {
		keyData[i] = seed + byte(i)
	}
	var mpiBits [2]byte
	binary.BigEndian.PutUint16(mpiBits[:], uint16(len(keyData)*8))
	pubBody = append(pubBody, mpiBits[:]...)
	pubBody = append(pubBody, keyData...)

	var raw []byte
	// New-format Tag 6 (Public-Key): 0xC0 | 6 = 0xC6
	raw = append(raw, 0xC0|6, byte(len(pubBody)))
	raw = append(raw, pubBody...)

	// New-format Tag 13 (User ID): 0xC0 | 13 = 0xCD
	uidBytes := []byte(uid)
	raw = append(raw, 0xC0|13, byte(len(uidBytes)))
	raw = append(raw, uidBytes...)

	crc := crc24OpenPGP(raw)
	crcBytes := []byte{byte(crc >> 16), byte(crc >> 8), byte(crc)}

	return strings.Join([]string{
		"-----BEGIN PGP PUBLIC KEY BLOCK-----",
		"Comment: Stravin Test Key",
		"",
		base64.StdEncoding.EncodeToString(raw),
		"=" + base64.StdEncoding.EncodeToString(crcBytes),
		"-----END PGP PUBLIC KEY BLOCK-----",
	}, "\n")
}

func TestParseGPGPublicKey(t *testing.T) {
	armored := buildTestArmoredGPGKey(t, "Alice Developer <Alice@Example.com>", 0x11)
	parsed, err := ParseGPGPublicKey(armored)
	if err != nil {
		t.Fatalf("ParseGPGPublicKey() error: %v", err)
	}
	if len(parsed.Fingerprint) != 40 {
		t.Fatalf("fingerprint len = %d, want 40 hex chars (%q)", len(parsed.Fingerprint), parsed.Fingerprint)
	}
	if parsed.KeyID != parsed.Fingerprint[len(parsed.Fingerprint)-16:] {
		t.Fatalf("keyID %q does not match last 16 chars of fingerprint %q", parsed.KeyID, parsed.Fingerprint)
	}
	if parsed.Algorithm != "gpg-ed25519" {
		t.Fatalf("algorithm = %q, want gpg-ed25519", parsed.Algorithm)
	}
	if len(parsed.Emails) != 1 || parsed.Emails[0] != "alice@example.com" {
		t.Fatalf("emails = %v, want [alice@example.com]", parsed.Emails)
	}

	// Corrupt CRC24 must fail
	badCRC := strings.Replace(armored, "\n=", "\n=AAAA", 1)
	if _, err := ParseGPGPublicKey(badCRC); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad CRC24, got %v", err)
	}
	if _, err := ParseGPGPublicKey("not an openpgp key"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for non-armored text, got %v", err)
	}
}

func TestPATHelpers(t *testing.T) {
	plain, prefix, hash, err := GeneratePAT()
	if err != nil {
		t.Fatalf("GeneratePAT() error: %v", err)
	}
	if !strings.HasPrefix(plain, PATPrefix) {
		t.Fatalf("pat %q missing prefix %q", plain, PATPrefix)
	}
	if !strings.HasPrefix(plain, prefix) {
		t.Fatalf("pat %q does not start with display prefix %q", plain, prefix)
	}
	if hash == plain || len(hash) != 64 {
		t.Fatalf("expected 64-char sha256 hex digest, got len=%d", len(hash))
	}

	scopes, err := ValidatePATScopes([]string{"git:read", "review:write", "git:read"})
	if err != nil {
		t.Fatalf("ValidatePATScopes() error: %v", err)
	}
	if len(scopes) != 2 {
		t.Fatalf("expected deduplicated 2 scopes, got %v", scopes)
	}
	if !HasScope(scopes, ScopeGitRead) || HasScope(scopes, ScopeGitWrite) {
		t.Fatalf("unexpected HasScope results for %v", scopes)
	}
	if !HasScope([]string{ScopeAdmin}, ScopeGitWrite) {
		t.Fatal("admin scope must satisfy any required scope")
	}
	if _, err := ValidatePATScopes([]string{"bogus:scope"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown scope, got %v", err)
	}
}
