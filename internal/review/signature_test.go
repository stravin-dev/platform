package review

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"golang.org/x/crypto/ssh"

	"stravin.dev/platform/pkg/tenant"
)

func buildRawGitCommit(treeOID, authorEmail, committerEmail, message, armoredSig string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "tree %s\n", treeOID)
	fmt.Fprintf(&b, "author Alice <%s> 1732700000 +0000\n", authorEmail)
	fmt.Fprintf(&b, "committer Alice <%s> 1732700000 +0000\n", committerEmail)
	if armoredSig != "" {
		lines := strings.Split(strings.TrimRight(armoredSig, "\n"), "\n")
		for i, line := range lines {
			if i == 0 {
				fmt.Fprintf(&b, "gpgsig %s\n", line)
			} else {
				fmt.Fprintf(&b, " %s\n", line)
			}
		}
	}
	fmt.Fprintf(&b, "\n%s\n", message)
	return b.String()
}

func generateTestPGPKey(t *testing.T, name, email string) (*openpgp.Entity, string, string) {
	t.Helper()
	entity, err := openpgp.NewEntity(name, "test", email, nil)
	if err != nil {
		t.Fatalf("openpgp.NewEntity: %v", err)
	}
	var pubBuf bytes.Buffer
	w, err := armor.Encode(&pubBuf, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatalf("armor.Encode pub: %v", err)
	}
	if err := entity.Serialize(w); err != nil {
		t.Fatalf("entity.Serialize: %v", err)
	}
	_ = w.Close()
	fp := strings.ToUpper(hex.EncodeToString(entity.PrimaryKey.Fingerprint))
	return entity, pubBuf.String(), fp
}

func signPGPCommit(t *testing.T, entity *openpgp.Entity, unsignedPayload string) string {
	t.Helper()
	var sigBuf bytes.Buffer
	if err := openpgp.ArmoredDetachSign(&sigBuf, entity, strings.NewReader(unsignedPayload), nil); err != nil {
		t.Fatalf("ArmoredDetachSign: %v", err)
	}
	return sigBuf.String()
}

func generateTestSSHKey(t *testing.T) (ssh.Signer, string, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("ssh.NewSignerFromKey: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	return signer, authorized, ssh.FingerprintSHA256(sshPub)
}

func signSSHCommit(t *testing.T, signer ssh.Signer, unsignedPayload string) string {
	t.Helper()
	var magic [6]byte
	copy(magic[:], "SSHSIG")
	sum := sha256.Sum256([]byte(unsignedPayload))

	toSign := ssh.Marshal(sshSigMessage{
		Magic:         magic,
		Namespace:     "git",
		Reserved:      "",
		HashAlgorithm: "sha256",
		Hash:          sum[:],
	})
	rawSig, err := signer.Sign(rand.Reader, toSign)
	if err != nil {
		t.Fatalf("signer.Sign: %v", err)
	}
	blob := ssh.Marshal(sshSigBlob{
		Magic:         magic,
		Version:       1,
		PublicKey:     signer.PublicKey().Marshal(),
		Namespace:     "git",
		Reserved:      "",
		HashAlgorithm: "sha256",
		Signature:     ssh.Marshal(rawSig),
	})
	b64 := base64.StdEncoding.EncodeToString(blob)
	return fmt.Sprintf("%s\n%s\n%s", sshSigBegin, b64, sshSigEnd)
}

func TestSignatureVerifier_GPG(t *testing.T) {
	entity, armoredPub, fp := generateTestPGPKey(t, "Alice", "alice@acme.dev")
	unsigned := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "alice@acme.dev", "alice@acme.dev", "feat: add pgp", "")
	sig := signPGPCommit(t, entity, unsigned)
	signedCommit := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "alice@acme.dev", "alice@acme.dev", "feat: add pgp", sig)

	keys := NewInMemoryPublicKeyProvider()
	keys.AddKey(PublicKey{
		KeyID:            "gpg-1",
		TenantID:         "acme",
		PrincipalID:      "usr_alice",
		KeyType:          KeyTypeGPG,
		PublicKeyArmored: armoredPub,
		Fingerprint:      fp,
		VerifiedEmails:   []string{"alice@acme.dev"},
	})
	verifier := NewSignatureVerifier(keys)

	// 1. Valid GPG signature -> VERIFIED
	res, err := verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "aaaa1111",
		RawCommit: signedCommit,
	})
	if err != nil {
		t.Fatalf("Verify(valid GPG) error: %v", err)
	}
	if res.Status != SignatureStatusVerified || res.SignerPrincipalID != "usr_alice" || res.KeyFingerprint != fp {
		t.Fatalf("expected VERIFIED GPG result, got %+v", res)
	}

	// 2. Tampered commit payload -> INVALID_SIGNATURE
	tampered := strings.Replace(signedCommit, "feat: add pgp", "feat: TAMPERED", 1)
	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "aaaa2222",
		RawCommit: tampered,
	})
	if err != nil || res.Status != SignatureStatusInvalidSignature {
		t.Fatalf("expected INVALID_SIGNATURE for tampered GPG commit, got status=%s err=%v", res.Status, err)
	}

	// 3. Unknown key (other tenant) -> UNKNOWN_KEY
	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "other-tenant",
		RepoID:    "core",
		CommitOID: "aaaa3333",
		RawCommit: signedCommit,
	})
	if err != nil || res.Status != SignatureStatusUnknownKey {
		t.Fatalf("expected UNKNOWN_KEY for unregistered tenant, got status=%s err=%v", res.Status, err)
	}

	// 4. Email mismatch -> EMAIL_MISMATCH
	otherEntity, otherPub, otherFP := generateTestPGPKey(t, "Bob", "bob@acme.dev")
	mismatchUnsigned := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "spoof@evil.dev", "spoof@evil.dev", "spoof", "")
	mismatchSig := signPGPCommit(t, otherEntity, mismatchUnsigned)
	mismatchCommit := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "spoof@evil.dev", "spoof@evil.dev", "spoof", mismatchSig)
	keys.AddKey(PublicKey{
		KeyID:            "gpg-2",
		TenantID:         "acme",
		PrincipalID:      "usr_bob",
		KeyType:          KeyTypeGPG,
		PublicKeyArmored: otherPub,
		Fingerprint:      otherFP,
		VerifiedEmails:   []string{"bob@acme.dev"},
	})
	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "aaaa4444",
		RawCommit: mismatchCommit,
	})
	if err != nil || res.Status != SignatureStatusEmailMismatch {
		t.Fatalf("expected EMAIL_MISMATCH for GPG commit, got status=%s err=%v", res.Status, err)
	}

	// 5. Expired key -> KEY_EXPIRED
	past := time.Now().UTC().Add(-time.Hour)
	expiredKeys := NewInMemoryPublicKeyProvider()
	expiredKeys.AddKey(PublicKey{
		KeyID:            "gpg-exp",
		TenantID:         "acme",
		PrincipalID:      "usr_alice",
		KeyType:          KeyTypeGPG,
		PublicKeyArmored: armoredPub,
		Fingerprint:      fp,
		VerifiedEmails:   []string{"alice@acme.dev"},
		ExpiresAt:        &past,
	})
	res, err = NewSignatureVerifier(expiredKeys).Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "aaaa5555",
		RawCommit: signedCommit,
	})
	if err != nil || res.Status != SignatureStatusKeyExpired {
		t.Fatalf("expected KEY_EXPIRED, got status=%s err=%v", res.Status, err)
	}

	// 6. Unsigned commit -> UNVERIFIED
	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "aaaa6666",
		RawCommit: unsigned,
	})
	if err != nil || res.Status != SignatureStatusUnverified {
		t.Fatalf("expected UNVERIFIED for unsigned commit, got status=%s err=%v", res.Status, err)
	}
}

func TestSignatureVerifier_GPG_VerifiedEmailsOnly(t *testing.T) {
	// Key has a self-asserted OpenPGP UID for victim@acme.dev, but stravin-auth
	// only verified attacker@acme.dev for this principal.
	entity, armoredPub, fp := generateTestPGPKey(t, "Victim", "victim@acme.dev")

	keys := NewInMemoryPublicKeyProvider()
	keys.AddKey(PublicKey{
		KeyID:            "gpg-spoof",
		TenantID:         "acme",
		PrincipalID:      "usr_attacker",
		KeyType:          KeyTypeGPG,
		PublicKeyArmored: armoredPub,
		Fingerprint:      fp,
		VerifiedEmails:   []string{"attacker@acme.dev"},
	})
	verifier := NewSignatureVerifier(keys)

	// 1. Commit claiming the self-asserted UID email (not in VerifiedEmails) -> EMAIL_MISMATCH
	spoofUnsigned := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "victim@acme.dev", "victim@acme.dev", "spoofed commit", "")
	spoofSig := signPGPCommit(t, entity, spoofUnsigned)
	spoofCommit := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "victim@acme.dev", "victim@acme.dev", "spoofed commit", spoofSig)

	res, err := verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "cccc1111",
		RawCommit: spoofCommit,
	})
	if err != nil {
		t.Fatalf("Verify(unverified UID email) error: %v", err)
	}
	if res.Status != SignatureStatusEmailMismatch {
		t.Fatalf("expected EMAIL_MISMATCH for unverified OpenPGP UID email, got status=%s", res.Status)
	}

	// 2. Commit using an email present in VerifiedEmails -> VERIFIED
	legitUnsigned := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "attacker@acme.dev", "attacker@acme.dev", "legit commit", "")
	legitSig := signPGPCommit(t, entity, legitUnsigned)
	legitCommit := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "attacker@acme.dev", "attacker@acme.dev", "legit commit", legitSig)

	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "cccc2222",
		RawCommit: legitCommit,
	})
	if err != nil {
		t.Fatalf("Verify(verified email) error: %v", err)
	}
	if res.Status != SignatureStatusVerified || res.SignerPrincipalID != "usr_attacker" || res.KeyFingerprint != fp {
		t.Fatalf("expected VERIFIED for key.VerifiedEmails match, got %+v", res)
	}

	// 3. Key with no VerifiedEmails must not fall back to OpenPGP UID -> EMAIL_MISMATCH
	emptyKeys := NewInMemoryPublicKeyProvider()
	emptyKeys.AddKey(PublicKey{
		KeyID:            "gpg-no-verified",
		TenantID:         "acme",
		PrincipalID:      "usr_attacker",
		KeyType:          KeyTypeGPG,
		PublicKeyArmored: armoredPub,
		Fingerprint:      fp,
		VerifiedEmails:   nil,
	})
	res, err = NewSignatureVerifier(emptyKeys).Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "cccc3333",
		RawCommit: spoofCommit,
	})
	if err != nil {
		t.Fatalf("Verify(no VerifiedEmails) error: %v", err)
	}
	if res.Status != SignatureStatusEmailMismatch {
		t.Fatalf("expected EMAIL_MISMATCH when VerifiedEmails is empty, got status=%s", res.Status)
	}
}

func TestSignatureVerifier_SSH(t *testing.T) {
	signer, authorizedKey, fp := generateTestSSHKey(t)
	unsigned := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "alice@acme.dev", "alice@acme.dev", "feat: add sshsig", "")
	sig := signSSHCommit(t, signer, unsigned)
	signedCommit := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "alice@acme.dev", "alice@acme.dev", "feat: add sshsig", sig)

	keys := NewInMemoryPublicKeyProvider()
	keys.AddKey(PublicKey{
		KeyID:            "ssh-1",
		TenantID:         "acme",
		PrincipalID:      "usr_alice",
		KeyType:          KeyTypeSSH,
		PublicKeyArmored: authorizedKey,
		Fingerprint:      fp,
		VerifiedEmails:   []string{"alice@acme.dev"},
	})
	verifier := NewSignatureVerifier(keys)

	// 1. Valid SSHSIG -> VERIFIED
	res, err := verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "bbbb1111",
		RawCommit: signedCommit,
	})
	if err != nil {
		t.Fatalf("Verify(valid SSH) error: %v", err)
	}
	if res.Status != SignatureStatusVerified || res.SignerPrincipalID != "usr_alice" || res.KeyFingerprint != fp {
		t.Fatalf("expected VERIFIED SSH result, got %+v", res)
	}

	// 2. Tampered commit payload -> INVALID_SIGNATURE
	tampered := strings.Replace(signedCommit, "feat: add sshsig", "feat: TAMPERED", 1)
	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "bbbb2222",
		RawCommit: tampered,
	})
	if err != nil || res.Status != SignatureStatusInvalidSignature {
		t.Fatalf("expected INVALID_SIGNATURE for tampered SSH commit, got status=%s err=%v", res.Status, err)
	}

	// 3. Unknown key -> UNKNOWN_KEY
	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "other-tenant",
		RepoID:    "core",
		CommitOID: "bbbb3333",
		RawCommit: signedCommit,
	})
	if err != nil || res.Status != SignatureStatusUnknownKey {
		t.Fatalf("expected UNKNOWN_KEY, got status=%s err=%v", res.Status, err)
	}

	// 4. Email mismatch -> EMAIL_MISMATCH
	mismatchUnsigned := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "other@evil.dev", "other@evil.dev", "spoof", "")
	mismatchSig := signSSHCommit(t, signer, mismatchUnsigned)
	mismatchCommit := buildRawGitCommit("4b825dc642cb6eb9a060e54bf8d69288fbee4904", "other@evil.dev", "other@evil.dev", "spoof", mismatchSig)
	res, err = verifier.Verify(context.Background(), CommitVerificationInput{
		TenantID:  "acme",
		RepoID:    "core",
		CommitOID: "bbbb4444",
		RawCommit: mismatchCommit,
	})
	if err != nil || res.Status != SignatureStatusEmailMismatch {
		t.Fatalf("expected EMAIL_MISMATCH for SSH commit, got status=%s err=%v", res.Status, err)
	}
}

func TestHTTPPublicKeyProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(tenant.HeaderName) != "acme" {
			http.Error(w, "missing tenant", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []PublicKey{{
				KeyID:       "k1",
				TenantID:    "acme",
				PrincipalID: "usr_alice",
				KeyType:     KeyTypeSSH,
			}},
		})
	}))
	defer srv.Close()

	provider := &HTTPPublicKeyProvider{BaseURL: srv.URL}
	keys, err := provider.ListPublicKeys(context.Background(), "acme")
	if err != nil || len(keys) != 1 || keys[0].PrincipalID != "usr_alice" {
		t.Fatalf("ListPublicKeys() keys=%+v err=%v", keys, err)
	}
}
