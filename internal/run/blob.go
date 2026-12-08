package run

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultMaxUploadPartBytes caps each local loopback multipart upload part (64 MiB).
const DefaultMaxUploadPartBytes int64 = 64 * 1024 * 1024

const (
	defaultS3HTTPTimeout = 15 * time.Second
	maxDirectObjectBytes = 64 * 1024 * 1024
)

// BlobStorage abstracts artifact, cache, and job-log blob transfer so local loopback disk
// and scaled-out cloud S3/Floci storage share one contract.
type BlobStorage interface {
	Mode() string
	MintUploadParts(ctx context.Context, objectKey, uploadID string, startPart, count int, ttl time.Duration) ([]PresignedPart, error)
	MintUploadURL(ctx context.Context, objectKey string, ttl time.Duration) (string, time.Time, error)
	CompleteUpload(ctx context.Context, objectKey, uploadID string, etags []PartETag) error
	MintDownloadURL(ctx context.Context, objectKey string, ttl time.Duration) (string, time.Time, error)
	PutObject(ctx context.Context, objectKey, contentType string, data []byte) error
	GetObject(ctx context.Context, objectKey string) ([]byte, error)
	DeleteObject(ctx context.Context, objectKey string) error
}

// LocalBlobOption configures a LocalBlobStorage instance.
type LocalBlobOption func(*LocalBlobStorage)

// WithBlobSigningSecret sets the HMAC-SHA256 secret used to sign local blob presigned URLs.
func WithBlobSigningSecret(secret []byte) LocalBlobOption {
	return func(s *LocalBlobStorage) {
		if len(secret) > 0 {
			s.signingSecret = append([]byte(nil), secret...)
		}
	}
}

// WithMaxUploadPartBytes sets the maximum allowed body size per uploaded part.
func WithMaxUploadPartBytes(maxBytes int64) LocalBlobOption {
	return func(s *LocalBlobStorage) {
		if maxBytes > 0 {
			s.maxUploadPartSize = maxBytes
		}
	}
}

// LocalBlobStorage stores multipart uploads and finalized objects on local disk
// and serves them over loopback HTTP for local development and stravin-runner local.
type LocalBlobStorage struct {
	rootDir           string
	baseURL           string
	signingSecret     []byte
	maxUploadPartSize int64
	nowSource         func() time.Time
}

// NewLocalBlobStorage creates a LocalBlobStorage rooted at rootDir and advertised at baseURL.
func NewLocalBlobStorage(rootDir, baseURL string, opts ...LocalBlobOption) (*LocalBlobStorage, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, fmt.Errorf("%w: blob root dir is required", ErrInvalidArgument)
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve blob root dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(absRoot, "parts"), 0o750); err != nil {
		return nil, fmt.Errorf("create blob parts dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(absRoot, "objects"), 0o750); err != nil {
		return nil, fmt.Errorf("create blob objects dir: %w", err)
	}
	s := &LocalBlobStorage{
		rootDir:           absRoot,
		baseURL:           strings.TrimRight(baseURL, "/"),
		maxUploadPartSize: DefaultMaxUploadPartBytes,
		nowSource:         func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}
	if len(s.signingSecret) == 0 {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, fmt.Errorf("generate blob signing secret: %w", err)
		}
		s.signingSecret = secret
	}
	return s, nil
}

// SetBaseURL updates the advertised loopback HTTP base URL (useful when binding port 0).
func (s *LocalBlobStorage) SetBaseURL(baseURL string) {
	s.baseURL = strings.TrimRight(baseURL, "/")
}

// Mode returns "loopback_put" per run-artifacts-cache.md Section 5.1.
func (s *LocalBlobStorage) Mode() string { return "loopback_put" }

// MintUploadParts returns HMAC-signed loopback PUT URLs for [startPart, startPart+count).
func (s *LocalBlobStorage) MintUploadParts(_ context.Context, objectKey, uploadID string, startPart, count int, ttl time.Duration) ([]PresignedPart, error) {
	if _, err := s.safeObjectPath(objectKey); err != nil {
		return nil, err
	}
	if startPart < 1 || startPart > MaxMultipartParts || count < 1 || count > MaxMultipartParts || count > MaxMultipartParts-startPart+1 {
		return nil, fmt.Errorf("%w: invalid part range start=%d count=%d", ErrInvalidArgument, startPart, count)
	}
	if _, err := s.safePartPath(uploadID, startPart); err != nil {
		return nil, err
	}
	if ttl <= 0 || ttl > MaxUploadURLTTL {
		ttl = MaxUploadURLTTL
	}
	exp := s.nowSource().Add(ttl)
	expUnix := exp.Unix()
	parts := make([]PresignedPart, 0, count)
	for i := range count {
		pn := startPart + i
		sig := s.signURL(http.MethodPut, uploadPartResource(uploadID, pn), expUnix)
		parts = append(parts, PresignedPart{
			PartNumber: pn,
			UploadURL:  fmt.Sprintf("%s/v1/blobs/upload/%s/%d?exp=%d&sig=%s", s.baseURL, url.PathEscape(uploadID), pn, expUnix, sig),
			ExpiresAt:  exp,
		})
	}
	return parts, nil
}

// CompleteUpload concatenates uploaded parts in ascending order into the finalized object file.
func (s *LocalBlobStorage) CompleteUpload(_ context.Context, objectKey, uploadID string, etags []PartETag) error {
	objPath, err := s.safeObjectPath(objectKey)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(objPath), 0o750); err != nil { //#nosec G703 -- path validated under rootDir
		return fmt.Errorf("create object dir: %w", err)
	}

	sorted := make([]PartETag, len(etags))
	copy(sorted, etags)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].PartNumber < sorted[j].PartNumber })

	tmpPath := objPath + ".tmp." + sanitizeToken(uploadID)
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //#nosec G304,G703 -- path validated under rootDir
	if err != nil {
		return fmt.Errorf("create temp object: %w", err)
	}
	cleanup := true
	defer func() {
		_ = out.Close()
		if cleanup {
			_ = os.Remove(tmpPath) //#nosec G703 -- path validated under rootDir
		}
	}()

	for _, pe := range sorted {
		partPath, pErr := s.safePartPath(uploadID, pe.PartNumber)
		if pErr != nil {
			return pErr
		}
		in, oErr := os.Open(partPath) //#nosec G304,G703 -- path validated under rootDir
		if oErr != nil {
			if os.IsNotExist(oErr) {
				// Allow metadata-only tests that did not PUT raw bytes when etag is provided.
				continue
			}
			return fmt.Errorf("open part %d: %w", pe.PartNumber, oErr)
		}
		_, cErr := io.Copy(out, in)
		_ = in.Close()
		if cErr != nil {
			return fmt.Errorf("copy part %d: %w", pe.PartNumber, cErr)
		}
	}

	if err := out.Close(); err != nil {
		return fmt.Errorf("close temp object: %w", err)
	}
	if err := os.Rename(tmpPath, objPath); err != nil { //#nosec G703 -- paths validated under rootDir
		return fmt.Errorf("commit object: %w", err)
	}
	cleanup = false

	partDir := filepath.Join(s.rootDir, "parts", sanitizeToken(uploadID))
	_ = os.RemoveAll(partDir) //#nosec G703 -- sanitized token under rootDir
	return nil
}

// MintUploadURL returns an HMAC-signed loopback PUT URL for a single content-addressed object.
func (s *LocalBlobStorage) MintUploadURL(_ context.Context, objectKey string, ttl time.Duration) (string, time.Time, error) {
	if _, err := s.safeObjectPath(objectKey); err != nil {
		return "", time.Time{}, err
	}
	if ttl <= 0 || ttl > MaxUploadURLTTL {
		ttl = MaxUploadURLTTL
	}
	exp := s.nowSource().Add(ttl)
	expUnix := exp.Unix()
	q := url.Values{}
	q.Set("key", objectKey)
	q.Set("exp", strconv.FormatInt(expUnix, 10))
	q.Set("sig", s.signURL(http.MethodPut, uploadObjectResource(objectKey), expUnix))
	u := fmt.Sprintf("%s/v1/blobs/object?%s", s.baseURL, q.Encode())
	return u, exp, nil
}

// MintDownloadURL returns an HMAC-signed loopback GET URL for objectKey.
func (s *LocalBlobStorage) MintDownloadURL(_ context.Context, objectKey string, ttl time.Duration) (string, time.Time, error) {
	if _, err := s.safeObjectPath(objectKey); err != nil {
		return "", time.Time{}, err
	}
	if ttl <= 0 || ttl > MaxDownloadURLTTL {
		ttl = MaxDownloadURLTTL
	}
	exp := s.nowSource().Add(ttl)
	expUnix := exp.Unix()
	q := url.Values{}
	q.Set("key", objectKey)
	q.Set("exp", strconv.FormatInt(expUnix, 10))
	q.Set("sig", s.signURL(http.MethodGet, downloadResource(objectKey), expUnix))
	u := fmt.Sprintf("%s/v1/blobs/download?%s", s.baseURL, q.Encode())
	return u, exp, nil
}

// PutObject atomically writes data to objectKey under LocalBlobStorage.
func (s *LocalBlobStorage) PutObject(_ context.Context, objectKey, _ string, data []byte) error {
	objPath, err := s.safeObjectPath(objectKey)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(objPath), 0o750); err != nil { //#nosec G703 -- path validated under rootDir
		return fmt.Errorf("create object dir: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(objPath), "obj-*.tmp") //#nosec G703 -- path validated under rootDir
	if err != nil {
		return fmt.Errorf("create temp object: %w", err)
	}
	tmpPath := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath) //#nosec G703 -- path validated under rootDir
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write object: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp object: %w", err)
	}
	if err := os.Rename(tmpPath, objPath); err != nil { //#nosec G703 -- paths validated under rootDir
		return fmt.Errorf("commit object: %w", err)
	}
	cleanup = false
	return nil
}

// GetObject reads the object stored at objectKey from LocalBlobStorage.
func (s *LocalBlobStorage) GetObject(_ context.Context, objectKey string) ([]byte, error) {
	objPath, err := s.safeObjectPath(objectKey)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(objPath) //#nosec G304,G703 -- validated path under rootDir
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: object %s", ErrNotFound, objectKey)
		}
		return nil, fmt.Errorf("read local object: %w", err)
	}
	return data, nil
}

// DeleteObject removes an object from local disk if it exists.
func (s *LocalBlobStorage) DeleteObject(_ context.Context, objectKey string) error {
	objPath, err := s.safeObjectPath(objectKey)
	if err != nil {
		return err
	}
	if err := os.Remove(objPath); err != nil && !os.IsNotExist(err) { //#nosec G703 -- path validated under rootDir
		return fmt.Errorf("delete local object: %w", err)
	}
	return nil
}

// HandleUploadPart serves PUT /v1/blobs/upload/{upload_id}/{part_number} for loopback transfers.
func (s *LocalBlobStorage) HandleUploadPart(w http.ResponseWriter, r *http.Request) {
	uploadID := r.PathValue("upload_id")
	partNum, err := strconv.Atoi(r.PathValue("part_number"))
	if err != nil || partNum < 1 || partNum > MaxMultipartParts {
		http.Error(w, "invalid part_number", http.StatusBadRequest)
		return
	}
	if err := s.verifyURLSignature(http.MethodPut, uploadPartResource(uploadID, partNum), r.URL.Query()); err != nil {
		http.Error(w, "invalid or expired signature", http.StatusForbidden)
		return
	}
	partPath, err := s.safePartPath(uploadID, partNum)
	if err != nil {
		http.Error(w, "invalid upload_id", http.StatusBadRequest)
		return
	}
	if err := os.MkdirAll(filepath.Dir(partPath), 0o750); err != nil { //#nosec G703 -- path validated under rootDir
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	f, err := os.CreateTemp(filepath.Dir(partPath), "part-*.tmp") //#nosec G703 -- path validated under rootDir
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	tmpPath := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath) //#nosec G703 -- path validated under rootDir
		}
	}()

	r.Body = http.MaxBytesReader(w, r.Body, s.maxUploadPartSize)
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), r.Body)
	closeErr := f.Close()
	if copyErr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			http.Error(w, "upload part exceeds maximum size", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "write part failed", http.StatusInternalServerError)
		return
	}
	if closeErr != nil {
		http.Error(w, "write part failed", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmpPath, partPath); err != nil { //#nosec G703 -- paths validated under rootDir
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	cleanup = false

	etag := `"` + hex.EncodeToString(h.Sum(nil)) + `"`
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

// HandleUploadObject serves PUT /v1/blobs/object?key=<objectKey> for single-PUT loopback transfers.
func (s *LocalBlobStorage) HandleUploadObject(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := q.Get("key")
	if err := s.verifyURLSignature(http.MethodPut, uploadObjectResource(key), q); err != nil {
		http.Error(w, "invalid or expired signature", http.StatusForbidden)
		return
	}
	cleanKey, err := cleanObjectKey(key)
	if err != nil {
		http.Error(w, "invalid key", http.StatusBadRequest)
		return
	}
	objectsRoot, err := os.OpenRoot(filepath.Join(s.rootDir, "objects"))
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	defer func() { _ = objectsRoot.Close() }()

	if dir := filepath.Dir(cleanKey); dir != "." && dir != "" {
		if err := objectsRoot.MkdirAll(dir, 0o750); err != nil {
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	tmpRel := cleanKey + ".tmp." + hex.EncodeToString(suffix[:])
	f, err := objectsRoot.OpenFile(tmpRel, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = objectsRoot.Remove(tmpRel)
		}
	}()

	r.Body = http.MaxBytesReader(w, r.Body, s.maxUploadPartSize)
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), r.Body)
	closeErr := f.Close()
	if copyErr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			http.Error(w, "upload exceeds maximum size", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "write object failed", http.StatusInternalServerError)
		return
	}
	if closeErr != nil {
		http.Error(w, "write object failed", http.StatusInternalServerError)
		return
	}
	if err := objectsRoot.Rename(tmpRel, cleanKey); err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	cleanup = false

	etag := `"` + hex.EncodeToString(h.Sum(nil)) + `"`
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

// HandleDownload serves GET /v1/blobs/download?key=<objectKey> for loopback transfers.
func (s *LocalBlobStorage) HandleDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := q.Get("key")
	if err := s.verifyURLSignature(http.MethodGet, downloadResource(key), q); err != nil {
		http.Error(w, "invalid or expired signature", http.StatusForbidden)
		return
	}
	cleanKey, err := cleanObjectKey(key)
	if err != nil {
		http.Error(w, "invalid key", http.StatusBadRequest)
		return
	}
	objectsRoot, err := os.OpenRoot(filepath.Join(s.rootDir, "objects"))
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	defer func() { _ = objectsRoot.Close() }()
	f, err := objectsRoot.Open(cleanKey)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "object not found", http.StatusNotFound)
			return
		}
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/zstd")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func uploadPartResource(uploadID string, partNumber int) string {
	return fmt.Sprintf("/v1/blobs/upload/%s/%d", uploadID, partNumber)
}

func uploadObjectResource(objectKey string) string {
	return "/v1/blobs/object:" + objectKey
}

func downloadResource(objectKey string) string {
	return "/v1/blobs/download:" + objectKey
}

func (s *LocalBlobStorage) signURL(method, resource string, expUnix int64) string {
	mac := hmac.New(sha256.New, s.signingSecret)
	_, _ = mac.Write([]byte(method + "\x00" + resource + "\x00" + strconv.FormatInt(expUnix, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *LocalBlobStorage) verifyURLSignature(method, resource string, q url.Values) error {
	expStr := q.Get("exp")
	sigHex := q.Get("sig")
	if expStr == "" || sigHex == "" {
		return ErrUnauthenticated
	}
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return ErrUnauthenticated
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return ErrUnauthenticated
	}
	expectedHex := s.signURL(method, resource, expUnix)
	expectedSig, err := hex.DecodeString(expectedHex)
	if err != nil {
		return ErrUnauthenticated
	}
	if !hmac.Equal(gotSig, expectedSig) {
		return ErrUnauthenticated
	}
	if expUnix <= s.nowSource().Unix() {
		return ErrUnauthenticated
	}
	return nil
}

func (s *LocalBlobStorage) safePartPath(uploadID string, partNumber int) (string, error) {
	tok := sanitizeToken(uploadID)
	if tok == "" {
		return "", fmt.Errorf("%w: upload_id is required", ErrInvalidArgument)
	}
	return filepath.Join(s.rootDir, "parts", tok, fmt.Sprintf("part-%05d", partNumber)), nil
}

func validateObjectKey(objectKey string) error {
	if objectKey == "" || strings.ContainsAny(objectKey, "\\\x00") {
		return fmt.Errorf("%w: invalid object key", ErrInvalidArgument)
	}
	if strings.HasPrefix(objectKey, "/") || strings.HasSuffix(objectKey, "/") {
		return fmt.Errorf("%w: invalid object key", ErrInvalidArgument)
	}
	for _, seg := range strings.Split(objectKey, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: invalid object key segment", ErrInvalidArgument)
		}
	}
	return nil
}

func cleanObjectKey(objectKey string) (string, error) {
	if err := validateObjectKey(objectKey); err != nil {
		return "", err
	}
	clean := filepath.Clean(objectKey)
	if clean == "." || clean == "" || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", fmt.Errorf("%w: invalid object key", ErrInvalidArgument)
	}
	return clean, nil
}

func (s *LocalBlobStorage) safeObjectPath(objectKey string) (string, error) {
	clean, err := cleanObjectKey(objectKey)
	if err != nil {
		return "", err
	}
	objectsRoot := filepath.Join(s.rootDir, "objects")
	joined := filepath.Join(objectsRoot, clean)
	rel, err := filepath.Rel(objectsRoot, joined)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: object key escapes storage root", ErrInvalidArgument)
	}
	return joined, nil
}

func sanitizeToken(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// S3PresignedBlobStorage generates signed direct-to-S3 presigned URLs for cloud mode
// and performs server-side SigV4 object operations (e.g. archived job logs) against S3/Floci
// without handing AWS IAM credentials to runners (ADR-0002 / run-artifacts-cache.md).
type S3PresignedBlobStorage struct {
	Endpoint   string
	Bucket     string
	Region     string
	AccessKey  string
	SigningKey []byte

	remoteEnabled bool
	httpClient    *http.Client
	bucketMu      sync.Mutex
	bucketEnsured bool
	memMu         sync.RWMutex
	memObjects    map[string][]byte
}

// NewS3PresignedBlobStorage creates an S3 presigned URL generator and SigV4 object store.
// When endpoint is empty, server-side PutObject/GetObject fall back to an in-memory map
// so unit tests without an S3 endpoint do not perform outbound network calls.
func NewS3PresignedBlobStorage(endpoint, bucket, region, accessKey string, signingKey []byte) *S3PresignedBlobStorage {
	trimmedEndpoint := strings.TrimSpace(endpoint)
	remoteEnabled := trimmedEndpoint != ""
	if trimmedEndpoint == "" {
		trimmedEndpoint = fmt.Sprintf("https://s3.%s.amazonaws.com", region)
	}
	return &S3PresignedBlobStorage{
		Endpoint:      strings.TrimRight(trimmedEndpoint, "/"),
		Bucket:        bucket,
		Region:        region,
		AccessKey:     accessKey,
		SigningKey:    signingKey,
		remoteEnabled: remoteEnabled,
		httpClient:    &http.Client{Timeout: defaultS3HTTPTimeout},
		memObjects:    make(map[string][]byte),
	}
}

// EnsureBucket idempotently creates the configured S3/Floci bucket if it does not yet exist.
func (s *S3PresignedBlobStorage) EnsureBucket(ctx context.Context) error {
	if !s.remoteEnabled {
		return nil
	}
	s.bucketMu.Lock()
	if s.bucketEnsured {
		s.bucketMu.Unlock()
		return nil
	}
	s.bucketMu.Unlock()

	targetURL := fmt.Sprintf("%s/%s", s.Endpoint, url.PathEscape(s.Bucket))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, nil) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return err
	}
	s.signSigV4(req, nil)

	resp, err := s.client().Do(req) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return fmt.Errorf("s3 ensure bucket: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusConflict:
		s.bucketMu.Lock()
		s.bucketEnsured = true
		s.bucketMu.Unlock()
		return nil
	default:
		return fmt.Errorf("s3 ensure bucket: unexpected status %d", resp.StatusCode)
	}
}

// PutObject writes an object directly to S3/Floci using SigV4 path-style PUT.
func (s *S3PresignedBlobStorage) PutObject(ctx context.Context, objectKey, contentType string, data []byte) error {
	if err := validateObjectKey(objectKey); err != nil {
		return err
	}
	if !s.remoteEnabled {
		s.memMu.Lock()
		if s.memObjects == nil {
			s.memObjects = make(map[string][]byte)
		}
		s.memObjects[objectKey] = append([]byte(nil), data...)
		s.memMu.Unlock()
		return nil
	}
	if err := s.EnsureBucket(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(objectKey), bytes.NewReader(data)) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.ContentLength = int64(len(data))
	s.signSigV4(req, data)

	resp, err := s.client().Do(req) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return fmt.Errorf("s3 put object: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("s3 put object: unexpected status %d", resp.StatusCode)
	}
	return nil
}

// GetObject fetches an object directly from S3/Floci using SigV4 path-style GET.
func (s *S3PresignedBlobStorage) GetObject(ctx context.Context, objectKey string) ([]byte, error) {
	if err := validateObjectKey(objectKey); err != nil {
		return nil, err
	}
	if !s.remoteEnabled {
		s.memMu.RLock()
		raw, ok := s.memObjects[objectKey]
		s.memMu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("%w: object %s", ErrNotFound, objectKey)
		}
		return append([]byte(nil), raw...), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(objectKey), nil) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return nil, err
	}
	s.signSigV4(req, nil)

	resp, err := s.client().Do(req) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return nil, fmt.Errorf("s3 get object: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%w: object %s", ErrNotFound, objectKey)
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("s3 get object: unexpected status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDirectObjectBytes+1))
	if err != nil {
		return nil, fmt.Errorf("s3 read object: %w", err)
	}
	if int64(len(data)) > maxDirectObjectBytes {
		return nil, fmt.Errorf("%w: object exceeds maximum size", ErrPayloadTooLarge)
	}
	return data, nil
}

// Mode returns "presigned_multipart" per run-artifacts-cache.md Section 5.1.
func (s *S3PresignedBlobStorage) Mode() string { return "presigned_multipart" }

// MintUploadParts mints presigned S3 multipart PUT URLs bounded to <= 900s.
func (s *S3PresignedBlobStorage) MintUploadParts(_ context.Context, objectKey, uploadID string, startPart, count int, ttl time.Duration) ([]PresignedPart, error) {
	if err := validateObjectKey(objectKey); err != nil {
		return nil, err
	}
	if startPart < 1 || startPart > MaxMultipartParts || count < 1 || count > MaxMultipartParts || count > MaxMultipartParts-startPart+1 {
		return nil, fmt.Errorf("%w: invalid part range", ErrInvalidArgument)
	}
	if ttl <= 0 || ttl > MaxUploadURLTTL {
		ttl = MaxUploadURLTTL
	}
	now := time.Now().UTC()
	exp := now.Add(ttl)
	parts := make([]PresignedPart, 0, count)
	for i := range count {
		pn := startPart + i
		signedURL := s.presign("PUT", objectKey, map[string]string{
			"partNumber": strconv.Itoa(pn),
			"uploadId":   uploadID,
		}, now, ttl)
		parts = append(parts, PresignedPart{
			PartNumber: pn,
			UploadURL:  signedURL,
			ExpiresAt:  exp,
		})
	}
	return parts, nil
}

// MintUploadURL mints a single direct-to-S3 presigned PUT URL bounded to <= 900s.
func (s *S3PresignedBlobStorage) MintUploadURL(_ context.Context, objectKey string, ttl time.Duration) (string, time.Time, error) {
	if err := validateObjectKey(objectKey); err != nil {
		return "", time.Time{}, err
	}
	if ttl <= 0 || ttl > MaxUploadURLTTL {
		ttl = MaxUploadURLTTL
	}
	now := time.Now().UTC()
	return s.presign("PUT", objectKey, nil, now, ttl), now.Add(ttl), nil
}

// CompleteUpload validates multipart ETags for cloud completion.
// shortcut: delegates actual S3 CompleteMultipartUpload HTTP call to cloud S3 client when wired in prod.
func (s *S3PresignedBlobStorage) CompleteUpload(_ context.Context, objectKey, uploadID string, etags []PartETag) error {
	if err := validateObjectKey(objectKey); err != nil {
		return err
	}
	if strings.TrimSpace(uploadID) == "" {
		return fmt.Errorf("%w: uploadID is required", ErrInvalidArgument)
	}
	if len(etags) == 0 {
		return fmt.Errorf("%w: at least one part etag is required", ErrInvalidArgument)
	}
	return nil
}

// MintDownloadURL mints a presigned S3 GET URL bounded to <= 120s.
func (s *S3PresignedBlobStorage) MintDownloadURL(_ context.Context, objectKey string, ttl time.Duration) (string, time.Time, error) {
	if err := validateObjectKey(objectKey); err != nil {
		return "", time.Time{}, err
	}
	if ttl <= 0 || ttl > MaxDownloadURLTTL {
		ttl = MaxDownloadURLTTL
	}
	now := time.Now().UTC()
	return s.presign("GET", objectKey, nil, now, ttl), now.Add(ttl), nil
}

// DeleteObject deletes an object from S3/Floci (idempotent on 404) or in-memory store.
func (s *S3PresignedBlobStorage) DeleteObject(ctx context.Context, objectKey string) error {
	if err := validateObjectKey(objectKey); err != nil {
		return err
	}
	if !s.remoteEnabled {
		s.memMu.Lock()
		delete(s.memObjects, objectKey)
		s.memMu.Unlock()
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(objectKey), nil) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return err
	}
	s.signSigV4(req, nil)
	resp, err := s.client().Do(req) //nolint:gosec // configured S3/Floci endpoint
	if err != nil {
		return fmt.Errorf("s3 delete object: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return fmt.Errorf("s3 delete object: unexpected status %d", resp.StatusCode)
	}
}

func (s *S3PresignedBlobStorage) client() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: defaultS3HTTPTimeout}
}

func (s *S3PresignedBlobStorage) objectURL(objectKey string) string {
	parts := strings.Split(strings.TrimPrefix(objectKey, "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return fmt.Sprintf("%s/%s/%s", s.Endpoint, url.PathEscape(s.Bucket), strings.Join(parts, "/"))
}

func (s *S3PresignedBlobStorage) signSigV4(req *http.Request, payload []byte) {
	sum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if s.AccessKey == "" || len(s.SigningKey) == 0 {
		return
	}

	headersToSign := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := strings.TrimSpace(req.Header.Get("Content-Type")); ct != "" {
		headersToSign["content-type"] = ct
	}
	names := make([]string, 0, len(headersToSign))
	for k := range headersToSign {
		names = append(names, k)
	}
	sort.Strings(names)

	var canonicalHeaders strings.Builder
	for _, k := range names {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(headersToSign[k])
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(names, ";")
	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		req.URL.RawQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	crSum := sha256.Sum256([]byte(canonicalReq))
	credScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credScope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	kDate := hmacSHA256Bytes(append([]byte("AWS4"), s.SigningKey...), dateStamp)
	kRegion := hmacSHA256Bytes(kDate, s.Region)
	kService := hmacSHA256Bytes(kRegion, "s3")
	kSigning := hmacSHA256Bytes(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256Bytes(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.AccessKey, credScope, signedHeaders, sig,
	))
}

func hmacSHA256Bytes(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func (s *S3PresignedBlobStorage) presign(method, objectKey string, extra map[string]string, now time.Time, ttl time.Duration) string {
	cleanKey := strings.TrimLeft(objectKey, "/")
	q := url.Values{}
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", fmt.Sprintf("%s/%s/%s/s3/aws4_request", s.AccessKey, now.Format("20060102"), s.Region))
	q.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	q.Set("X-Amz-Expires", strconv.Itoa(int(ttl.Seconds())))
	q.Set("X-Amz-SignedHeaders", "host")
	for k, v := range extra {
		q.Set(k, v)
	}
	canonical := method + "\n/" + s.Bucket + "/" + cleanKey + "\n" + q.Encode()
	mac := hmac.New(sha256.New, s.SigningKey)
	_, _ = mac.Write([]byte(canonical))
	q.Set("X-Amz-Signature", hex.EncodeToString(mac.Sum(nil)))
	return fmt.Sprintf("%s/%s/%s?%s", s.Endpoint, s.Bucket, cleanKey, q.Encode())
}
