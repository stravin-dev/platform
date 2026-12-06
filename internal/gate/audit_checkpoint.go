package gate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/md5" //nolint:gosec // Content-MD5 header is mandated by S3 Object Lock PutObject API
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

const (
	// DefaultCheckpointInterval is the 5-minute external Merkle checkpoint cadence (ADR-0007 §4.3).
	DefaultCheckpointInterval = 5 * time.Minute

	// AuditCheckpointManifestVersion is the schema version of signed checkpoint manifests.
	AuditCheckpointManifestVersion = 1

	// ObjectLockModeCompliance is the S3 Object Lock WORM mode mandated by ADR-0007 §4.3.
	ObjectLockModeCompliance = "COMPLIANCE"

	// AuditHashAlgSHA384 and AuditHashAlgSHA512 provide PQC crypto-agile digest upgrades.
	AuditHashAlgSHA384 = "sha384"
	AuditHashAlgSHA512 = "sha512"

	// SigAlgEdDSA is the default local KMS signing algorithm.
	SigAlgEdDSA = "EdDSA"

	defaultCheckpointS3Region  = "us-east-1"
	defaultCheckpointS3Timeout = 15 * time.Second
	maxCheckpointObjectBytes   = 16 << 20 // 16 MiB
)

var (
	// ErrObjectLocked indicates an attempt to overwrite an immutable Object Lock compliance object.
	ErrObjectLocked = errors.New("object lock compliance: object is immutable")
	// ErrCheckpointSignatureInvalid indicates KMS signature verification failed on a checkpoint manifest.
	ErrCheckpointSignatureInvalid = errors.New("audit checkpoint signature invalid")
	// ErrCheckpointMerkleMismatch indicates the checkpoint merkle_root does not match its chain entries.
	ErrCheckpointMerkleMismatch = errors.New("audit checkpoint merkle root mismatch")
)

// CheckpointChainEntry snapshots one audit chain head inside a signed Merkle checkpoint manifest.
type CheckpointChainEntry struct {
	ChainID        string           `json:"chain_id"`
	TableName      AuditTableName   `json:"table_name"`
	ScopeType      RulesetScopeType `json:"scope_type"`
	ScopeID        string           `json:"scope_id"`
	ChainPartition int16            `json:"chain_partition"`
	HashAlg        string           `json:"hash_alg"`
	FromSeq        int64            `json:"from_seq"`
	ToSeq          int64            `json:"to_seq"`
	HeadHash       string           `json:"head_hash"`
}

// AuditCheckpointPayload is the RFC 8785 JCS-canonicalized manifest signed by the per-tenant KMS audit key.
// Includes explicit hash_alg, sig_alg, and kms_key_id per PQC crypto-agility rules.
type AuditCheckpointPayload struct {
	Version          int                    `json:"version"`
	CheckpointID     string                 `json:"checkpoint_id"`
	TenantID         string                 `json:"tenant_id"`
	PrevCheckpointID string                 `json:"prev_checkpoint_id,omitempty"`
	PrevMerkleRoot   string                 `json:"prev_merkle_root,omitempty"`
	HashAlg          string                 `json:"hash_alg"`
	SigAlg           string                 `json:"sig_alg"`
	KMSKeyID         string                 `json:"kms_key_id"`
	MerkleRoot       string                 `json:"merkle_root"`
	ChainCount       int                    `json:"chain_count"`
	Chains           []CheckpointChainEntry `json:"chains"`
	CreatedAt        time.Time              `json:"created_at"`
}

// SignedAuditCheckpoint is the immutable WORM manifest persisted in S3 Object Lock storage.
type SignedAuditCheckpoint struct {
	Payload      AuditCheckpointPayload `json:"payload"`
	SignatureB64 string                 `json:"signature_b64"`
	ObjectKey    string                 `json:"object_key,omitempty"`
	RetainUntil  *time.Time             `json:"retain_until,omitempty"`
}

// KMSSignResult holds the output of a per-tenant KMS audit key Sign operation.
type KMSSignResult struct {
	KMSKeyID  string
	SigAlg    string
	Signature []byte
}

// KMSSigner is the pluggable crypto-agile seam for signing and verifying per-tenant Merkle checkpoints.
type KMSSigner interface {
	KeyInfo(ctx context.Context, tenantID string) (kmsKeyID string, sigAlg string, err error)
	Sign(ctx context.Context, tenantID string, message []byte) (KMSSignResult, error)
	Verify(ctx context.Context, tenantID, kmsKeyID, sigAlg string, message, signature []byte) error
}

// ObjectLockPutRequest carries parameters for writing an immutable WORM checkpoint object.
type ObjectLockPutRequest struct {
	TenantID      string
	CheckpointID  string
	Key           string
	Body          []byte
	ContentType   string
	ContentSHA256 string
	LockMode      string
	RetainUntil   time.Time
}

// ObjectLockStore is the pluggable WORM storage seam for S3 Object Lock (compliance mode).
// By design it exposes NO Delete operation: Gate never holds delete permissions on anchored checkpoints.
type ObjectLockStore interface {
	PutLockedObject(ctx context.Context, req ObjectLockPutRequest) error
	GetObject(ctx context.Context, tenantID, key string) ([]byte, error)
	GetLatestCheckpoint(ctx context.Context, tenantID string) (*SignedAuditCheckpoint, error)
	ListCheckpointKeys(ctx context.Context, tenantID string, limit int) ([]string, error)
}

// CheckpointObjectKey returns the lexicographically ordered, tenant-isolated WORM key for a checkpoint.
func CheckpointObjectKey(tenantID string, createdAt time.Time, checkpointID string) string {
	ts := createdAt.UTC()
	return fmt.Sprintf(
		"audit/checkpoints/tenant=%s/dt=%s/%s-%s.json",
		strings.TrimSpace(tenantID),
		ts.Format("2006-01-02"),
		ts.Format("20060102T150405.000000Z"),
		strings.TrimSpace(checkpointID),
	)
}

func newAuditHash(hashAlg string) (hash.Hash, error) {
	switch strings.ToLower(strings.TrimSpace(hashAlg)) {
	case "", AuditHashAlgSHA256:
		return sha256.New(), nil
	case AuditHashAlgSHA384:
		return sha512.New384(), nil
	case AuditHashAlgSHA512:
		return sha512.New(), nil
	default:
		return nil, fmt.Errorf("%w: unsupported checkpoint hash_alg %q", ErrInvalidArgument, hashAlg)
	}
}

// ComputeMerkleRoot computes a domain-separated binary Merkle root (0x00 leaves, 0x01 internal nodes)
// over chains sorted deterministically by ChainID.
func ComputeMerkleRoot(hashAlg string, chains []CheckpointChainEntry) (string, error) {
	if _, err := newAuditHash(hashAlg); err != nil {
		return "", err
	}
	if len(chains) == 0 {
		h, _ := newAuditHash(hashAlg)
		_, _ = h.Write([]byte("stravin-merkle-empty-v1"))
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	sorted := make([]CheckpointChainEntry, len(chains))
	copy(sorted, chains)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ChainID < sorted[j].ChainID
	})

	level := make([][]byte, len(sorted))
	for i, entry := range sorted {
		canon, err := CanonicalizeValue(entry)
		if err != nil {
			return "", fmt.Errorf("canonicalize merkle leaf %s: %w", entry.ChainID, err)
		}
		h, _ := newAuditHash(hashAlg)
		_, _ = h.Write([]byte{0x00})
		_, _ = h.Write(canon)
		level[i] = h.Sum(nil)
	}

	for len(level) > 1 {
		nextLen := (len(level) + 1) / 2
		next := make([][]byte, nextLen)
		for i := 0; i < len(level); i += 2 {
			left := level[i]
			right := left
			if i+1 < len(level) {
				right = level[i+1]
			}
			h, _ := newAuditHash(hashAlg)
			_, _ = h.Write([]byte{0x01})
			_, _ = h.Write(left)
			_, _ = h.Write(right)
			next[i/2] = h.Sum(nil)
		}
		level = next
	}
	return hex.EncodeToString(level[0]), nil
}

// VerifyCheckpointManifest verifies both the Merkle root and KMS signature of a SignedAuditCheckpoint.
func VerifyCheckpointManifest(ctx context.Context, signer KMSSigner, cp *SignedAuditCheckpoint) error {
	if cp == nil {
		return fmt.Errorf("%w: nil checkpoint", ErrInvalidArgument)
	}
	if signer == nil {
		return fmt.Errorf("%w: nil KMSSigner", ErrInvalidArgument)
	}
	wantRoot, err := ComputeMerkleRoot(cp.Payload.HashAlg, cp.Payload.Chains)
	if err != nil {
		return err
	}
	if !strings.EqualFold(wantRoot, cp.Payload.MerkleRoot) {
		return fmt.Errorf("%w: computed %s != manifest %s", ErrCheckpointMerkleMismatch, wantRoot, cp.Payload.MerkleRoot)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cp.SignatureB64))
	if err != nil || len(sigBytes) == 0 {
		return fmt.Errorf("%w: invalid base64 signature", ErrCheckpointSignatureInvalid)
	}
	canon, err := canonicalCheckpointPayload(cp.Payload)
	if err != nil {
		return err
	}
	if err := signer.Verify(ctx, cp.Payload.TenantID, cp.Payload.KMSKeyID, cp.Payload.SigAlg, canon, sigBytes); err != nil {
		return fmt.Errorf("%w: %w", ErrCheckpointSignatureInvalid, err)
	}
	return nil
}

func canonicalCheckpointPayload(p AuditCheckpointPayload) ([]byte, error) {
	cp := p
	cp.CreatedAt = cp.CreatedAt.UTC().Truncate(time.Microsecond)
	return CanonicalizeValue(cp)
}

// --- LocalKMSSigner (in-process per-tenant KMS audit key adapter with rotation support) ---

type localTenantAuditKey struct {
	kmsKeyID string
	sigAlg   string
	pub      ed25519.PublicKey
	priv     ed25519.PrivateKey
}

// LocalKMSSigner implements KMSSigner with isolated per-tenant Ed25519 keys and key-rotation retention.
type LocalKMSSigner struct {
	mu       sync.RWMutex
	active   map[string]*localTenantAuditKey
	retained map[string]map[string]*localTenantAuditKey // tenantID -> kmsKeyID -> key
}

var _ KMSSigner = (*LocalKMSSigner)(nil)

// NewLocalKMSSigner constructs an empty LocalKMSSigner.
func NewLocalKMSSigner() *LocalKMSSigner {
	return &LocalKMSSigner{
		active:   make(map[string]*localTenantAuditKey),
		retained: make(map[string]map[string]*localTenantAuditKey),
	}
}

func (s *LocalKMSSigner) ensureKeyLocked(tenantID string) (*localTenantAuditKey, error) {
	if k, ok := s.active[tenantID]; ok {
		return k, nil
	}
	return s.rotateKeyLocked(tenantID)
}

func (s *LocalKMSSigner) rotateKeyLocked(tenantID string) (*localTenantAuditKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate tenant audit key: %w", err)
	}
	sum := sha256.Sum256(pub)
	keyID := fmt.Sprintf("arn:stravin:kms:local:%s:key/audit-%s", tenantID, hex.EncodeToString(sum[:8]))
	k := &localTenantAuditKey{
		kmsKeyID: keyID,
		sigAlg:   SigAlgEdDSA,
		pub:      pub,
		priv:     priv,
	}
	s.active[tenantID] = k
	if s.retained[tenantID] == nil {
		s.retained[tenantID] = make(map[string]*localTenantAuditKey)
	}
	s.retained[tenantID][keyID] = k
	return k, nil
}

// RotateTenantKey generates a new active KMS audit key for tenantID while retaining old keys for verification.
func (s *LocalKMSSigner) RotateTenantKey(tenantID string) (string, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return "", fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.rotateKeyLocked(tenantID)
	if err != nil {
		return "", err
	}
	return k.kmsKeyID, nil
}

func (s *LocalKMSSigner) KeyInfo(_ context.Context, tenantID string) (string, string, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return "", "", fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.ensureKeyLocked(tenantID)
	if err != nil {
		return "", "", err
	}
	return k.kmsKeyID, k.sigAlg, nil
}

func (s *LocalKMSSigner) Sign(_ context.Context, tenantID string, message []byte) (KMSSignResult, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return KMSSignResult{}, fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	s.mu.Lock()
	k, err := s.ensureKeyLocked(tenantID)
	s.mu.Unlock()
	if err != nil {
		return KMSSignResult{}, err
	}
	sig := ed25519.Sign(k.priv, message)
	return KMSSignResult{
		KMSKeyID:  k.kmsKeyID,
		SigAlg:    k.sigAlg,
		Signature: sig,
	}, nil
}

func (s *LocalKMSSigner) Verify(_ context.Context, tenantID, kmsKeyID, sigAlg string, message, signature []byte) error {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" || strings.TrimSpace(kmsKeyID) == "" {
		return fmt.Errorf("%w: tenant_id and kms_key_id are required", ErrInvalidArgument)
	}
	s.mu.RLock()
	tenantKeys := s.retained[tenantID]
	k := tenantKeys[kmsKeyID]
	s.mu.RUnlock()
	if k == nil {
		return fmt.Errorf("%w: unknown kms_key_id %q for tenant %q", ErrCheckpointSignatureInvalid, kmsKeyID, tenantID)
	}
	if sigAlg != "" && sigAlg != k.sigAlg {
		return fmt.Errorf("%w: sig_alg mismatch got %q want %q", ErrCheckpointSignatureInvalid, sigAlg, k.sigAlg)
	}
	if !ed25519.Verify(k.pub, message, signature) {
		return ErrCheckpointSignatureInvalid
	}
	return nil
}

// --- AWSKMSSigner (SigV4 HTTP adapter for AWS KMS / Floci, PQC crypto-agile) ---

// AWSKMSSignerConfig configures the AWS KMS / Floci audit checkpoint signer.
type AWSKMSSignerConfig struct {
	Endpoint         string
	Region           string
	AccessKey        string
	SecretKey        string
	SigningAlgorithm string                                                     // e.g. "ECDSA_SHA_256" or "ML_DSA_65"
	KeyIDResolver    func(ctx context.Context, tenantID string) (string, error) // per-tenant KMS key ID/ARN
	HTTPClient       *http.Client
	Now              func() time.Time
}

// AWSKMSSigner calls AWS KMS / Floci Sign & Verify over SigV4 HTTP without external SDK bloat.
type AWSKMSSigner struct {
	endpoint   *url.URL
	region     string
	accessKey  string
	secretKey  string
	sigAlg     string
	resolveKey func(ctx context.Context, tenantID string) (string, error)
	client     *http.Client
	now        func() time.Time
}

var _ KMSSigner = (*AWSKMSSigner)(nil)

// NewAWSKMSSigner constructs a validated AWSKMSSigner.
func NewAWSKMSSigner(cfg AWSKMSSignerConfig) (*AWSKMSSigner, error) {
	raw := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if raw == "" {
		return nil, fmt.Errorf("%w: KMS endpoint is required", ErrInvalidArgument)
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid KMS endpoint %q", ErrInvalidArgument, cfg.Endpoint)
	}
	if cfg.KeyIDResolver == nil {
		return nil, fmt.Errorf("%w: per-tenant KeyIDResolver is required", ErrInvalidArgument)
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = defaultCheckpointS3Region
	}
	sigAlg := strings.TrimSpace(cfg.SigningAlgorithm)
	if sigAlg == "" {
		sigAlg = "ECDSA_SHA_256"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultCheckpointS3Timeout}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &AWSKMSSigner{
		endpoint:   parsed,
		region:     region,
		accessKey:  strings.TrimSpace(cfg.AccessKey),
		secretKey:  strings.TrimSpace(cfg.SecretKey),
		sigAlg:     sigAlg,
		resolveKey: cfg.KeyIDResolver,
		client:     client,
		now:        nowFn,
	}, nil
}

func (k *AWSKMSSigner) KeyInfo(ctx context.Context, tenantID string) (string, string, error) {
	keyID, err := k.resolveKey(ctx, tenantID)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(keyID) == "" {
		return "", "", fmt.Errorf("%w: empty KMS key ID for tenant %q", ErrInvalidArgument, tenantID)
	}
	return keyID, k.sigAlg, nil
}

func (k *AWSKMSSigner) Sign(ctx context.Context, tenantID string, message []byte) (KMSSignResult, error) {
	keyID, err := k.resolveKey(ctx, tenantID)
	if err != nil {
		return KMSSignResult{}, err
	}
	body, err := json.Marshal(map[string]any{
		"KeyId":            keyID,
		"Message":          base64.StdEncoding.EncodeToString(message),
		"MessageType":      "RAW",
		"SigningAlgorithm": k.sigAlg,
	})
	if err != nil {
		return KMSSignResult{}, err
	}
	respBody, err := k.doKMSRequest(ctx, "TrentService.Sign", body)
	if err != nil {
		return KMSSignResult{}, err
	}
	var out struct {
		KeyId            string `json:"KeyId"`
		Signature        string `json:"Signature"`
		SigningAlgorithm string `json:"SigningAlgorithm"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return KMSSignResult{}, fmt.Errorf("decode KMS Sign response: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(out.Signature)
	if err != nil || len(sig) == 0 {
		return KMSSignResult{}, fmt.Errorf("decode KMS signature: %w", err)
	}
	resKeyID := out.KeyId
	if resKeyID == "" {
		resKeyID = keyID
	}
	resAlg := out.SigningAlgorithm
	if resAlg == "" {
		resAlg = k.sigAlg
	}
	return KMSSignResult{
		KMSKeyID:  resKeyID,
		SigAlg:    resAlg,
		Signature: sig,
	}, nil
}

func (k *AWSKMSSigner) Verify(ctx context.Context, tenantID, kmsKeyID, sigAlg string, message, signature []byte) error {
	keyID := strings.TrimSpace(kmsKeyID)
	if keyID == "" {
		var err error
		keyID, err = k.resolveKey(ctx, tenantID)
		if err != nil {
			return err
		}
	}
	alg := strings.TrimSpace(sigAlg)
	if alg == "" {
		alg = k.sigAlg
	}
	body, err := json.Marshal(map[string]any{
		"KeyId":            keyID,
		"Message":          base64.StdEncoding.EncodeToString(message),
		"MessageType":      "RAW",
		"Signature":        base64.StdEncoding.EncodeToString(signature),
		"SigningAlgorithm": alg,
	})
	if err != nil {
		return err
	}
	respBody, err := k.doKMSRequest(ctx, "TrentService.Verify", body)
	if err != nil {
		return err
	}
	var out struct {
		SignatureValid bool `json:"SignatureValid"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return fmt.Errorf("decode KMS Verify response: %w", err)
	}
	if !out.SignatureValid {
		return ErrCheckpointSignatureInvalid
	}
	return nil
}

func (k *AWSKMSSigner) doKMSRequest(ctx context.Context, target string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.endpoint.String()+"/", bytes.NewReader(body)) //nolint:gosec // configured KMS endpoint validated at construction
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", target)
	signSigV4Request(req, body, k.region, "kms", k.accessKey, k.secretKey, k.now().UTC())

	resp, err := k.client.Do(req) //nolint:gosec // configured KMS endpoint validated at construction
	if err != nil {
		return nil, fmt.Errorf("kms %s: %w", target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kms %s returned HTTP %d: %s", target, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return respBody, nil
}

// --- MemoryObjectLockStore (in-memory WORM compliance store for local dev & tests) ---

type lockedObjectEntry struct {
	tenantID    string
	key         string
	body        []byte
	lockMode    string
	retainUntil time.Time
	storedAt    time.Time
}

// MemoryObjectLockStore implements ObjectLockStore with strict WORM compliance enforcement
// and constant-time tenant isolation.
type MemoryObjectLockStore struct {
	mu       sync.RWMutex
	objects  map[string]lockedObjectEntry // key -> entry
	byTenant map[string][]string          // tenantID -> sorted keys
}

var _ ObjectLockStore = (*MemoryObjectLockStore)(nil)

// NewMemoryObjectLockStore constructs an empty MemoryObjectLockStore.
func NewMemoryObjectLockStore() *MemoryObjectLockStore {
	return &MemoryObjectLockStore{
		objects:  make(map[string]lockedObjectEntry),
		byTenant: make(map[string][]string),
	}
}

func (m *MemoryObjectLockStore) PutLockedObject(_ context.Context, req ObjectLockPutRequest) error {
	if strings.TrimSpace(req.TenantID) == "" || strings.TrimSpace(req.Key) == "" {
		return fmt.Errorf("%w: tenant_id and key are required", ErrInvalidArgument)
	}
	if req.LockMode != ObjectLockModeCompliance {
		return fmt.Errorf("%w: lock_mode must be %s", ErrInvalidArgument, ObjectLockModeCompliance)
	}
	if req.RetainUntil.IsZero() {
		return fmt.Errorf("%w: retain_until is required for compliance object lock", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.objects[req.Key]; exists {
		return fmt.Errorf("%w: key %s already locked", ErrObjectLocked, req.Key)
	}
	m.objects[req.Key] = lockedObjectEntry{
		tenantID:    req.TenantID,
		key:         req.Key,
		body:        append([]byte(nil), req.Body...),
		lockMode:    req.LockMode,
		retainUntil: req.RetainUntil.UTC(),
		storedAt:    time.Now().UTC(),
	}
	m.byTenant[req.TenantID] = append(m.byTenant[req.TenantID], req.Key)
	sort.Strings(m.byTenant[req.TenantID])
	return nil
}

func (m *MemoryObjectLockStore) GetObject(_ context.Context, tenantID, key string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.objects[key]
	if !ok || !tenant.Match(tenantID, e.tenantID) {
		return nil, ErrNotFound
	}
	return append([]byte(nil), e.body...), nil
}

func (m *MemoryObjectLockStore) ListCheckpointKeys(_ context.Context, tenantID string, limit int) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := m.byTenant[tenantID]
	out := make([]string, len(keys))
	copy(out, keys)
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (m *MemoryObjectLockStore) GetLatestCheckpoint(ctx context.Context, tenantID string) (*SignedAuditCheckpoint, error) {
	keys, err := m.ListCheckpointKeys(ctx, tenantID, 0)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, ErrNotFound
	}
	latestKey := keys[len(keys)-1]
	raw, err := m.GetObject(ctx, tenantID, latestKey)
	if err != nil {
		return nil, err
	}
	var cp SignedAuditCheckpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return nil, fmt.Errorf("unmarshal latest checkpoint %s: %w", latestKey, err)
	}
	if !tenant.Match(tenantID, cp.Payload.TenantID) {
		return nil, ErrTenantMismatch
	}
	cp.ObjectKey = latestKey
	return &cp, nil
}

// --- S3ObjectLockStore (SigV4 HTTP adapter for S3 / Floci with Object Lock Compliance Mode) ---

// S3ObjectLockStoreConfig configures the S3 / Floci Object Lock compliance store.
type S3ObjectLockStoreConfig struct {
	Endpoint       string
	Bucket         string
	Region         string
	AccessKey      string
	SecretKey      string
	ForcePathStyle bool
	HTTPClient     *http.Client
	Now            func() time.Time
}

// S3ObjectLockStore writes signed Merkle checkpoints to S3 with Object Lock compliance headers.
// By design it has no Delete method.
type S3ObjectLockStore struct {
	endpoint       *url.URL
	bucket         string
	region         string
	accessKey      string
	secretKey      string
	forcePathStyle bool
	client         *http.Client
	now            func() time.Time
}

var _ ObjectLockStore = (*S3ObjectLockStore)(nil)

// NewS3ObjectLockStore constructs a validated S3ObjectLockStore.
func NewS3ObjectLockStore(cfg S3ObjectLockStoreConfig) (*S3ObjectLockStore, error) {
	raw := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if raw == "" {
		return nil, fmt.Errorf("%w: S3 checkpoint endpoint is required", ErrInvalidArgument)
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid S3 checkpoint endpoint %q", ErrInvalidArgument, cfg.Endpoint)
	}
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, fmt.Errorf("%w: S3 checkpoint bucket is required", ErrInvalidArgument)
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = defaultCheckpointS3Region
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultCheckpointS3Timeout}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &S3ObjectLockStore{
		endpoint:       parsed,
		bucket:         bucket,
		region:         region,
		accessKey:      strings.TrimSpace(cfg.AccessKey),
		secretKey:      strings.TrimSpace(cfg.SecretKey),
		forcePathStyle: cfg.ForcePathStyle,
		client:         client,
		now:            nowFn,
	}, nil
}

func (s *S3ObjectLockStore) PutLockedObject(ctx context.Context, req ObjectLockPutRequest) error {
	if strings.TrimSpace(req.TenantID) == "" || strings.TrimSpace(req.Key) == "" {
		return fmt.Errorf("%w: tenant_id and key are required", ErrInvalidArgument)
	}
	if req.LockMode != ObjectLockModeCompliance {
		return fmt.Errorf("%w: lock_mode must be %s", ErrInvalidArgument, ObjectLockModeCompliance)
	}
	if req.RetainUntil.IsZero() {
		return fmt.Errorf("%w: retain_until is required", ErrInvalidArgument)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(req.Key), bytes.NewReader(req.Body)) //nolint:gosec // configured S3 endpoint validated at construction
	if err != nil {
		return err
	}
	ct := req.ContentType
	if ct == "" {
		ct = "application/json"
	}
	md5Sum := md5.Sum(req.Body) //nolint:gosec // Content-MD5 required by S3 Object Lock PutObject
	httpReq.Header.Set("Content-Type", ct)
	httpReq.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(md5Sum[:]))
	httpReq.Header.Set("x-amz-object-lock-mode", ObjectLockModeCompliance)
	httpReq.Header.Set("x-amz-object-lock-retain-until-date", req.RetainUntil.UTC().Format(time.RFC3339))
	signSigV4Request(httpReq, req.Body, s.region, "s3", s.accessKey, s.secretKey, s.now().UTC())

	resp, err := s.client.Do(httpReq) //nolint:gosec // configured S3 endpoint validated at construction
	if err != nil {
		return fmt.Errorf("s3 put locked checkpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusConflict {
		return ErrObjectLocked
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("s3 put locked checkpoint: unexpected status %d", resp.StatusCode)
	}
	return nil
}

func (s *S3ObjectLockStore) GetObject(ctx context.Context, tenantID, key string) ([]byte, error) {
	expectedPrefix := fmt.Sprintf("audit/checkpoints/tenant=%s/", strings.TrimSpace(tenantID))
	if !strings.HasPrefix(key, expectedPrefix) {
		return nil, ErrTenantMismatch
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(key), nil) //nolint:gosec // configured S3 endpoint validated at construction
	if err != nil {
		return nil, err
	}
	signSigV4Request(httpReq, nil, s.region, "s3", s.accessKey, s.secretKey, s.now().UTC())
	resp, err := s.client.Do(httpReq) //nolint:gosec // configured S3 endpoint validated at construction
	if err != nil {
		return nil, fmt.Errorf("s3 get checkpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("s3 get checkpoint: unexpected status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxCheckpointObjectBytes))
}

func (s *S3ObjectLockStore) ListCheckpointKeys(ctx context.Context, tenantID string, limit int) ([]string, error) {
	prefix := fmt.Sprintf("audit/checkpoints/tenant=%s/", strings.TrimSpace(tenantID))
	u := s.bucketURL() + "?list-type=2&prefix=" + url.QueryEscape(prefix)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil) //nolint:gosec // configured S3 endpoint validated at construction
	if err != nil {
		return nil, err
	}
	signSigV4Request(httpReq, nil, s.region, "s3", s.accessKey, s.secretKey, s.now().UTC())
	resp, err := s.client.Do(httpReq) //nolint:gosec // configured S3 endpoint validated at construction
	if err != nil {
		return nil, fmt.Errorf("s3 list checkpoints: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("s3 list checkpoints: unexpected status %d", resp.StatusCode)
	}
	var parsed struct {
		Contents []struct {
			Key string `xml:"Key"`
		} `xml:"Contents"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, maxCheckpointObjectBytes)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode s3 list checkpoints: %w", err)
	}
	keys := make([]string, 0, len(parsed.Contents))
	for _, c := range parsed.Contents {
		if strings.HasPrefix(c.Key, prefix) {
			keys = append(keys, c.Key)
		}
	}
	sort.Strings(keys)
	if limit > 0 && len(keys) > limit {
		keys = keys[len(keys)-limit:]
	}
	return keys, nil
}

func (s *S3ObjectLockStore) GetLatestCheckpoint(ctx context.Context, tenantID string) (*SignedAuditCheckpoint, error) {
	keys, err := s.ListCheckpointKeys(ctx, tenantID, 0)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, ErrNotFound
	}
	latestKey := keys[len(keys)-1]
	raw, err := s.GetObject(ctx, tenantID, latestKey)
	if err != nil {
		return nil, err
	}
	var cp SignedAuditCheckpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return nil, fmt.Errorf("unmarshal latest checkpoint %s: %w", latestKey, err)
	}
	if !tenant.Match(tenantID, cp.Payload.TenantID) {
		return nil, ErrTenantMismatch
	}
	cp.ObjectKey = latestKey
	return &cp, nil
}

func (s *S3ObjectLockStore) bucketURL() string {
	base := strings.TrimRight(s.endpoint.String(), "/")
	if s.forcePathStyle {
		return base + "/" + url.PathEscape(s.bucket)
	}
	u := *s.endpoint
	u.Host = s.bucket + "." + u.Host
	return strings.TrimRight(u.String(), "/")
}

func (s *S3ObjectLockStore) objectURL(key string) string {
	parts := strings.Split(strings.TrimLeft(key, "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return s.bucketURL() + "/" + strings.Join(parts, "/")
}

func signSigV4Request(req *http.Request, payload []byte, region, service, accessKey, secretKey string, now time.Time) {
	payloadHash := sha256HexBytes(payload)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	if accessKey == "" || secretKey == "" {
		return
	}
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	req.Header.Set("x-amz-date", amzDate)

	host := req.URL.Host
	req.Host = host

	headersToSign := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	for _, hdr := range []string{"content-md5", "content-type", "x-amz-object-lock-mode", "x-amz-object-lock-retain-until-date", "x-amz-target"} {
		if v := strings.TrimSpace(req.Header.Get(hdr)); v != "" {
			headersToSign[hdr] = v
		}
	}
	names := make([]string, 0, len(headersToSign))
	for k := range headersToSign {
		names = append(names, k)
	}
	sort.Strings(names)

	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(headersToSign[k])
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(names, ";")
	canonURI := req.URL.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonQuery := canonicalizeQuery(req.URL.Query())
	canonReq := strings.Join([]string{
		req.Method,
		canonURI,
		canonQuery,
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256HexBytes([]byte(canonReq)),
	}, "\n")

	kDate := hmacSHA256Bytes([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256Bytes(kDate, region)
	kService := hmacSHA256Bytes(kRegion, service)
	kSigning := hmacSHA256Bytes(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256Bytes(kSigning, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHeaders, signature,
	))
}

func canonicalizeQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256Bytes(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

// --- AuditCheckpointJob (5-minute scheduled & on-demand Merkle checkpoint anchor) ---

// AuditCheckpointJobConfig configures the external Merkle checkpoint job (ADR-0007 §4.3).
type AuditCheckpointJobConfig struct {
	Interval       time.Duration
	HashAlg        string
	RetentionYears int
	Events         *GateEventPublisher
	Logger         *slog.Logger
	Now            func() time.Time
}

// AuditCheckpointJob computes per-tenant Merkle roots over all audit chain heads, signs them
// with a per-tenant KMS audit key, anchors them to S3 Object Lock (compliance mode), and emits
// gate.audit.checkpoint events for SIEM delivery.
type AuditCheckpointJob struct {
	store          AuditStore
	signer         KMSSigner
	objectLock     ObjectLockStore
	events         *GateEventPublisher
	interval       time.Duration
	hashAlg        string
	retentionYears int
	logger         *slog.Logger
	now            func() time.Time
}

// NewAuditCheckpointJob constructs an AuditCheckpointJob.
func NewAuditCheckpointJob(store AuditStore, signer KMSSigner, objectLock ObjectLockStore, cfg AuditCheckpointJobConfig) *AuditCheckpointJob {
	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultCheckpointInterval
	}
	hashAlg := strings.TrimSpace(cfg.HashAlg)
	if hashAlg == "" {
		hashAlg = AuditHashAlgSHA256
	}
	retention := cfg.RetentionYears
	if retention <= 0 {
		retention = DefaultAuditRetentionYears
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &AuditCheckpointJob{
		store:          store,
		signer:         signer,
		objectLock:     objectLock,
		events:         cfg.Events,
		interval:       interval,
		hashAlg:        hashAlg,
		retentionYears: retention,
		logger:         logger,
		now:            nowFn,
	}
}

// Start runs the periodic checkpoint loop (every 5 minutes by default) until ctx is canceled.
func (j *AuditCheckpointJob) Start(ctx context.Context) error {
	ticker := time.NewTicker(j.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if _, err := j.RunAllTenants(ctx); err != nil {
				j.logger.ErrorContext(ctx, "scheduled audit checkpoint cycle failed", "err", err)
			}
		}
	}
}

// RunAllTenants executes CheckpointTenant once for every tenant with audit chains.
func (j *AuditCheckpointJob) RunAllTenants(ctx context.Context) ([]*SignedAuditCheckpoint, error) {
	tenants, err := j.store.ListAuditTenants(ctx)
	if err != nil {
		return nil, err
	}
	var out []*SignedAuditCheckpoint
	for _, tid := range tenants {
		cp, cpErr := j.CheckpointTenant(ctx, tid)
		if cpErr != nil {
			return out, cpErr
		}
		if cp != nil {
			out = append(out, cp)
		}
	}
	return out, nil
}

// CheckpointTenant builds, KMS-signs, and anchors an immutable Object Lock Merkle checkpoint for tenantID.
// Returns (nil, nil) when tenantID has no populated audit chains (head_seq > 0).
func (j *AuditCheckpointJob) CheckpointTenant(ctx context.Context, tenantID string) (*SignedAuditCheckpoint, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	if j.store == nil || j.signer == nil || j.objectLock == nil {
		return nil, fmt.Errorf("%w: store, signer, and objectLock are required", ErrInvalidArgument)
	}

	heads, err := j.store.ListAuditChainHeads(ctx, tenantID, "", "")
	if err != nil {
		return nil, fmt.Errorf("list audit chain heads: %w", err)
	}
	activeHeads := make([]*AuditChainHead, 0, len(heads))
	for _, h := range heads {
		if h != nil && h.HeadSeq > 0 {
			activeHeads = append(activeHeads, h)
		}
	}
	if len(activeHeads) == 0 {
		return nil, nil
	}
	sort.Slice(activeHeads, func(i, j int) bool {
		return activeHeads[i].ID < activeHeads[j].ID
	})

	prevSeqByChain := make(map[string]int64)
	var prevID, prevRoot string
	if prev, prevErr := j.objectLock.GetLatestCheckpoint(ctx, tenantID); prevErr == nil && prev != nil {
		prevID = prev.Payload.CheckpointID
		prevRoot = prev.Payload.MerkleRoot
		for _, c := range prev.Payload.Chains {
			prevSeqByChain[c.ChainID] = c.ToSeq
		}
	}

	entries := make([]CheckpointChainEntry, len(activeHeads))
	for i, h := range activeHeads {
		chainHashAlg := h.HashAlg
		if chainHashAlg == "" {
			chainHashAlg = AuditHashAlgSHA256
		}
		entries[i] = CheckpointChainEntry{
			ChainID:        h.ID,
			TableName:      h.TableName,
			ScopeType:      h.ScopeType,
			ScopeID:        h.ScopeID,
			ChainPartition: h.ChainPartition,
			HashAlg:        chainHashAlg,
			FromSeq:        prevSeqByChain[h.ID],
			ToSeq:          h.HeadSeq,
			HeadHash:       h.HeadHash,
		}
	}

	merkleRoot, err := ComputeMerkleRoot(j.hashAlg, entries)
	if err != nil {
		return nil, err
	}
	kmsKeyID, sigAlg, err := j.signer.KeyInfo(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("resolve tenant kms key: %w", err)
	}

	rawID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	checkpointID := "chk_" + rawID
	now := j.now().UTC().Truncate(time.Microsecond)

	payload := AuditCheckpointPayload{
		Version:          AuditCheckpointManifestVersion,
		CheckpointID:     checkpointID,
		TenantID:         tenantID,
		PrevCheckpointID: prevID,
		PrevMerkleRoot:   prevRoot,
		HashAlg:          j.hashAlg,
		SigAlg:           sigAlg,
		KMSKeyID:         kmsKeyID,
		MerkleRoot:       merkleRoot,
		ChainCount:       len(entries),
		Chains:           entries,
		CreatedAt:        now,
	}
	canon, err := canonicalCheckpointPayload(payload)
	if err != nil {
		return nil, err
	}
	signRes, err := j.signer.Sign(ctx, tenantID, canon)
	if err != nil {
		return nil, fmt.Errorf("sign audit checkpoint: %w", err)
	}
	if signRes.KMSKeyID != "" && signRes.KMSKeyID != payload.KMSKeyID || (signRes.SigAlg != "" && signRes.SigAlg != payload.SigAlg) {
		// Re-sign if KMS returned canonical ARN or algorithm differing from KeyInfo.
		if signRes.KMSKeyID != "" {
			payload.KMSKeyID = signRes.KMSKeyID
		}
		if signRes.SigAlg != "" {
			payload.SigAlg = signRes.SigAlg
		}
		canon, err = canonicalCheckpointPayload(payload)
		if err != nil {
			return nil, err
		}
		signRes, err = j.signer.Sign(ctx, tenantID, canon)
		if err != nil {
			return nil, fmt.Errorf("re-sign audit checkpoint: %w", err)
		}
	}

	retainUntil := now.AddDate(j.retentionYears, 0, 0)
	objKey := CheckpointObjectKey(tenantID, now, checkpointID)
	signed := &SignedAuditCheckpoint{
		Payload:      payload,
		SignatureB64: base64.StdEncoding.EncodeToString(signRes.Signature),
		ObjectKey:    objKey,
		RetainUntil:  &retainUntil,
	}
	manifestBytes, err := json.Marshal(signed)
	if err != nil {
		return nil, fmt.Errorf("marshal signed checkpoint: %w", err)
	}

	if err := j.objectLock.PutLockedObject(ctx, ObjectLockPutRequest{
		TenantID:      tenantID,
		CheckpointID:  checkpointID,
		Key:           objKey,
		Body:          manifestBytes,
		ContentType:   "application/json",
		ContentSHA256: sha256HexBytes(manifestBytes),
		LockMode:      ObjectLockModeCompliance,
		RetainUntil:   retainUntil,
	}); err != nil {
		return nil, fmt.Errorf("anchor checkpoint to object lock: %w", err)
	}

	if j.events != nil {
		evtPayload := AuditCheckpointEventPayload{
			Priority:         EventPriorityNormal,
			Title:            fmt.Sprintf("Audit Merkle checkpoint anchored (%s)", checkpointID),
			BodySnippet:      fmt.Sprintf("Anchored %d audit chain(s) with Merkle root %s.", len(entries), merkleRoot[:12]),
			ThreadKey:        fmt.Sprintf("%s:audit:checkpoint:%s", tenantID, checkpointID),
			CheckpointID:     checkpointID,
			PrevCheckpointID: prevID,
			HashAlg:          payload.HashAlg,
			SigAlg:           payload.SigAlg,
			KMSKeyID:         payload.KMSKeyID,
			MerkleRoot:       merkleRoot,
			SignatureB64:     signed.SignatureB64,
			ObjectKey:        objKey,
			ChainCount:       len(entries),
			Chains:           entries,
			RetainUntil:      &retainUntil,
			CreatedAt:        now,
		}
		if pubErr := j.events.Publish(ctx, EventAuditCheckpoint, "evt_"+checkpointID, tenantID, "", "svc:stravin-gate", evtPayload); pubErr != nil {
			j.logger.WarnContext(ctx, "failed to publish audit.checkpoint event", "tenant_id", tenantID, "checkpoint_id", checkpointID, "err", pubErr)
		}
	}

	return signed, nil
}
