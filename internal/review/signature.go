package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"golang.org/x/crypto/ssh"

	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	KeyTypeGPG = "gpg"
	KeyTypeSSH = "ssh"

	pgpSigBegin = "-----BEGIN PGP SIGNATURE-----"
	sshSigBegin = "-----BEGIN SSH SIGNATURE-----"
	sshSigEnd   = "-----END SSH SIGNATURE-----"
)

// PublicKey represents a user's registered GPG or SSH signing key managed by stravin-auth.
type PublicKey struct {
	KeyID            string     `json:"key_id"`
	TenantID         string     `json:"tenant_id"`
	PrincipalID      string     `json:"principal_id"`
	KeyType          string     `json:"key_type"` // "gpg" | "ssh"
	PublicKeyArmored string     `json:"public_key_armored"`
	Fingerprint      string     `json:"fingerprint"`
	VerifiedEmails   []string   `json:"verified_emails"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	Revoked          bool       `json:"revoked"`
}

// PublicKeyProvider is the key-lookup seam fetching user GPG/SSH keys from stravin-auth.
type PublicKeyProvider interface {
	ListPublicKeys(ctx context.Context, tenantID string) ([]PublicKey, error)
}

// InMemoryPublicKeyProvider is a thread-safe in-memory adapter for unit tests and local dev.
type InMemoryPublicKeyProvider struct {
	mu   sync.RWMutex
	keys map[string][]PublicKey
}

// NewInMemoryPublicKeyProvider creates an empty InMemoryPublicKeyProvider.
func NewInMemoryPublicKeyProvider() *InMemoryPublicKeyProvider {
	return &InMemoryPublicKeyProvider{
		keys: make(map[string][]PublicKey),
	}
}

// AddKey registers a public key for a tenant.
func (p *InMemoryPublicKeyProvider) AddKey(k PublicKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys[k.TenantID] = append(p.keys[k.TenantID], k)
}

// ListPublicKeys returns all keys registered for tenantID.
func (p *InMemoryPublicKeyProvider) ListPublicKeys(_ context.Context, tenantID string) ([]PublicKey, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	src := p.keys[tenantID]
	out := make([]PublicKey, len(src))
	copy(out, src)
	return out, nil
}

// HTTPPublicKeyProvider fetches registered GPG/SSH public keys from stravin-auth over HTTP.
type HTTPPublicKeyProvider struct {
	BaseURL string
	Client  *http.Client
}

// ListPublicKeys calls GET {BaseURL}/v1/signing-keys with mandatory X-Stravin-Tenant-ID header.
func (p *HTTPPublicKeyProvider) ListPublicKeys(ctx context.Context, tenantID string) ([]PublicKey, error) {
	client := p.Client
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	endpoint := strings.TrimRight(p.BaseURL, "/") + "/v1/signing-keys"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //nolint:gosec // BaseURL is service-configured stravin-auth address
	if err != nil {
		return nil, fmt.Errorf("build signing-keys request: %w", err)
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := client.Do(req) //nolint:gosec // BaseURL is service-configured stravin-auth address
	if err != nil {
		return nil, fmt.Errorf("fetch signing keys from stravin-auth: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("stravin-auth signing-keys returned status %d", resp.StatusCode)
	}
	var payload struct {
		Keys []PublicKey `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode signing keys: %w", err)
	}
	return payload.Keys, nil
}

// CommitVerificationInput supplies the commit payload and metadata for signature verification.
// Either RawCommit (full raw Git commit object text including gpgsig header) or explicit
// SignedPayload + Signature + Email fields may be provided.
type CommitVerificationInput struct {
	TenantID       string `json:"tenant_id"`
	RepoID         string `json:"repo_id"`
	CommitOID      string `json:"commit_oid"`
	RawCommit      string `json:"raw_commit,omitempty"`
	SignedPayload  string `json:"signed_payload,omitempty"`
	Signature      string `json:"signature,omitempty"`
	AuthorEmail    string `json:"author_email,omitempty"`
	CommitterEmail string `json:"committer_email,omitempty"`
}

// SignatureVerificationResult is the structured output of verifying a commit signature.
type SignatureVerificationResult struct {
	Status            SignatureStatus `json:"status"`
	SignerPrincipalID string          `json:"signer_principal_id,omitempty"`
	KeyFingerprint    string          `json:"key_fingerprint,omitempty"`
	KeyType           string          `json:"key_type,omitempty"`
	VerifiedAt        time.Time       `json:"verified_at"`
}

// SignatureVerifier verifies OpenPGP (GPG) and OpenSSH (SSHSIG) Git commit signatures.
type SignatureVerifier struct {
	keys PublicKeyProvider
	now  func() time.Time
}

// NewSignatureVerifier constructs a SignatureVerifier using keys for key lookup.
func NewSignatureVerifier(keys PublicKeyProvider) *SignatureVerifier {
	return &SignatureVerifier{
		keys: keys,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

// Verify checks a commit's GPG or SSH signature against the tenant's registered public keys.
func (v *SignatureVerifier) Verify(ctx context.Context, in CommitVerificationInput) (SignatureVerificationResult, error) {
	now := v.now()
	res := SignatureVerificationResult{
		Status:     SignatureStatusUnverified,
		VerifiedAt: now,
	}

	payload := in.SignedPayload
	sig := strings.TrimSpace(in.Signature)
	authorEmail := strings.TrimSpace(in.AuthorEmail)
	committerEmail := strings.TrimSpace(in.CommitterEmail)

	if in.RawCommit != "" {
		parsedPayload, parsedSig, parsedAuthor, parsedCommitter := ParseRawGitCommit(in.RawCommit)
		if payload == "" {
			payload = parsedPayload
		}
		if sig == "" {
			sig = strings.TrimSpace(parsedSig)
		}
		if authorEmail == "" {
			authorEmail = parsedAuthor
		}
		if committerEmail == "" {
			committerEmail = parsedCommitter
		}
	}

	if sig == "" {
		return res, nil
	}
	if v.keys == nil {
		res.Status = SignatureStatusUnknownKey
		return res, nil
	}

	keys, err := v.keys.ListPublicKeys(ctx, in.TenantID)
	if err != nil {
		return res, fmt.Errorf("list public keys: %w", err)
	}

	switch {
	case strings.Contains(sig, pgpSigBegin):
		res.KeyType = KeyTypeGPG
		return v.verifyPGP(payload, sig, authorEmail, committerEmail, keys, now), nil
	case strings.Contains(sig, sshSigBegin):
		res.KeyType = KeyTypeSSH
		return v.verifySSH(payload, sig, authorEmail, committerEmail, keys, now), nil
	default:
		res.Status = SignatureStatusInvalidSignature
		return res, nil
	}
}

// ParseRawGitCommit extracts the unsigned commit payload (with gpgsig header removed),
// the armored signature block, and author/committer emails from a raw Git commit object.
func ParseRawGitCommit(raw string) (payload, signature, authorEmail, committerEmail string) {
	headerPart, bodyPart, hasBody := strings.Cut(raw, "\n\n")
	lines := strings.Split(headerPart, "\n")

	var outHeaders []string
	var sigLines []string
	inSig := false

	for _, line := range lines {
		if inSig {
			if strings.HasPrefix(line, " ") {
				sigLines = append(sigLines, line[1:])
				continue
			}
			inSig = false
		}
		if strings.HasPrefix(line, "gpgsig ") {
			inSig = true
			sigLines = append(sigLines, strings.TrimPrefix(line, "gpgsig "))
			continue
		}
		if strings.HasPrefix(line, "author ") {
			authorEmail = extractAngleEmail(line)
		} else if strings.HasPrefix(line, "committer ") {
			committerEmail = extractAngleEmail(line)
		}
		outHeaders = append(outHeaders, line)
	}

	payload = strings.Join(outHeaders, "\n")
	if hasBody {
		payload += "\n\n" + bodyPart
	}
	signature = strings.Join(sigLines, "\n")
	return payload, signature, authorEmail, committerEmail
}

func extractAngleEmail(line string) string {
	start := strings.IndexByte(line, '<')
	end := strings.IndexByte(line, '>')
	if start >= 0 && end > start+1 {
		return strings.TrimSpace(line[start+1 : end])
	}
	return ""
}

func (v *SignatureVerifier) verifyPGP(payload, sig, authorEmail, committerEmail string, keys []PublicKey, now time.Time) SignatureVerificationResult {
	res := SignatureVerificationResult{
		Status:     SignatureStatusUnknownKey,
		KeyType:    KeyTypeGPG,
		VerifiedAt: now,
	}

	var matchedKey *PublicKey
	var matchedEntity *openpgp.Entity
	anyGPGKey := false

	for i := range keys {
		k := &keys[i]
		if !strings.EqualFold(k.KeyType, KeyTypeGPG) || k.Revoked {
			continue
		}
		keyring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(k.PublicKeyArmored))
		if err != nil || len(keyring) == 0 {
			continue
		}
		anyGPGKey = true

		signer, verifyErr := openpgp.CheckArmoredDetachedSignature(
			keyring,
			strings.NewReader(payload),
			strings.NewReader(sig),
			nil,
		)
		if verifyErr == nil && signer != nil {
			matchedKey = k
			matchedEntity = signer
			break
		}
		// Check if signature was issued by this key but payload was tampered (invalid signature vs unknown key).
		if strings.Contains(strings.ToLower(verifyErr.Error()), "invalid signature") {
			res.Status = SignatureStatusInvalidSignature
			res.KeyFingerprint = k.Fingerprint
		}
	}

	if matchedKey == nil || matchedEntity == nil {
		if !anyGPGKey {
			res.Status = SignatureStatusUnknownKey
		}
		return res
	}

	fp := matchedKey.Fingerprint
	if fp == "" && matchedEntity.PrimaryKey != nil {
		fp = strings.ToUpper(hex.EncodeToString(matchedEntity.PrimaryKey.Fingerprint))
	}
	res.KeyFingerprint = fp
	res.SignerPrincipalID = matchedKey.PrincipalID

	if matchedKey.ExpiresAt != nil && now.After(*matchedKey.ExpiresAt) {
		res.Status = SignatureStatusKeyExpired
		return res
	}
	if !emailMatchesKey(authorEmail, committerEmail, matchedKey, matchedEntity) {
		res.Status = SignatureStatusEmailMismatch
		return res
	}
	res.Status = SignatureStatusVerified
	return res
}

type sshSigBlob struct {
	Magic         [6]byte
	Version       uint32
	PublicKey     []byte
	Namespace     string
	Reserved      string
	HashAlgorithm string
	Signature     []byte
}

type sshSigMessage struct {
	Magic         [6]byte
	Namespace     string
	Reserved      string
	HashAlgorithm string
	Hash          []byte
}

func (v *SignatureVerifier) verifySSH(payload, sig, authorEmail, committerEmail string, keys []PublicKey, now time.Time) SignatureVerificationResult {
	res := SignatureVerificationResult{
		Status:     SignatureStatusInvalidSignature,
		KeyType:    KeyTypeSSH,
		VerifiedAt: now,
	}

	rawBlob, err := decodeSSHSigArmor(sig)
	if err != nil {
		return res
	}
	var blob sshSigBlob
	if err := ssh.Unmarshal(rawBlob, &blob); err != nil {
		return res
	}
	if string(blob.Magic[:]) != "SSHSIG" || blob.Version != 1 || blob.Namespace != "git" {
		return res
	}

	embeddedPub, err := ssh.ParsePublicKey(blob.PublicKey)
	if err != nil {
		return res
	}
	sigFP := ssh.FingerprintSHA256(embeddedPub)
	res.KeyFingerprint = sigFP

	var matchedKey *PublicKey
	for i := range keys {
		k := &keys[i]
		if !strings.EqualFold(k.KeyType, KeyTypeSSH) || k.Revoked {
			continue
		}
		pub, _, _, _, parseErr := ssh.ParseAuthorizedKey([]byte(k.PublicKeyArmored))
		if parseErr != nil {
			continue
		}
		if ssh.FingerprintSHA256(pub) == sigFP {
			matchedKey = k
			break
		}
	}
	if matchedKey == nil {
		res.Status = SignatureStatusUnknownKey
		return res
	}

	res.SignerPrincipalID = matchedKey.PrincipalID

	var digest []byte
	switch blob.HashAlgorithm {
	case "sha256":
		sum := sha256.Sum256([]byte(payload))
		digest = sum[:]
	case "sha512":
		sum := sha512.Sum512([]byte(payload))
		digest = sum[:]
	default:
		res.Status = SignatureStatusInvalidSignature
		return res
	}

	var parsedSig ssh.Signature
	if err := ssh.Unmarshal(blob.Signature, &parsedSig); err != nil {
		res.Status = SignatureStatusInvalidSignature
		return res
	}

	signedMsg := ssh.Marshal(sshSigMessage{
		Magic:         blob.Magic,
		Namespace:     blob.Namespace,
		Reserved:      blob.Reserved,
		HashAlgorithm: blob.HashAlgorithm,
		Hash:          digest,
	})
	if err := embeddedPub.Verify(signedMsg, &parsedSig); err != nil {
		res.Status = SignatureStatusInvalidSignature
		return res
	}

	if matchedKey.ExpiresAt != nil && now.After(*matchedKey.ExpiresAt) {
		res.Status = SignatureStatusKeyExpired
		return res
	}
	if !emailMatchesKey(authorEmail, committerEmail, matchedKey, nil) {
		res.Status = SignatureStatusEmailMismatch
		return res
	}

	res.Status = SignatureStatusVerified
	return res
}

func decodeSSHSigArmor(armored string) ([]byte, error) {
	start := strings.Index(armored, sshSigBegin)
	end := strings.Index(armored, sshSigEnd)
	if start < 0 || end < 0 || end <= start {
		return nil, fmt.Errorf("missing SSH signature armor boundaries")
	}
	body := armored[start+len(sshSigBegin) : end]
	var clean bytes.Buffer
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			clean.WriteString(trimmed)
		}
	}
	return base64.StdEncoding.DecodeString(clean.String())
}

func emailMatchesKey(authorEmail, committerEmail string, key *PublicKey, pgpEntity *openpgp.Entity) bool {
	candidates := make([]string, 0, 2)
	if e := strings.ToLower(strings.TrimSpace(committerEmail)); e != "" {
		candidates = append(candidates, e)
	}
	if e := strings.ToLower(strings.TrimSpace(authorEmail)); e != "" {
		candidates = append(candidates, e)
	}
	if len(candidates) == 0 {
		return false
	}

	allowed := make(map[string]struct{}, len(key.VerifiedEmails)+2)
	for _, e := range key.VerifiedEmails {
		if norm := strings.ToLower(strings.TrimSpace(e)); norm != "" {
			allowed[norm] = struct{}{}
		}
	}
	if pgpEntity != nil {
		for _, ident := range pgpEntity.Identities {
			if ident != nil && ident.UserId != nil {
				if norm := strings.ToLower(strings.TrimSpace(ident.UserId.Email)); norm != "" {
					allowed[norm] = struct{}{}
				}
			}
		}
	}

	for _, c := range candidates {
		if _, ok := allowed[c]; ok {
			return true
		}
	}
	return false
}
