package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultS3Region  = "us-east-1"
	defaultS3Timeout = 10 * time.Second
)

// S3AvatarStoreConfig configures the path-style SigV4 S3/Floci avatar store.
type S3AvatarStoreConfig struct {
	Endpoint       string
	Bucket         string
	Region         string
	AccessKey      string
	SecretKey      string
	ForcePathStyle bool
	HTTPClient     *http.Client
	Now            func() time.Time
}

// S3AvatarObjectStore stores custom avatar binaries in S3 or Floci using AWS SigV4 path-style requests.
type S3AvatarObjectStore struct {
	endpoint       *url.URL
	bucket         string
	region         string
	accessKey      string
	secretKey      string
	forcePathStyle bool
	client         *http.Client
	now            func() time.Time

	bucketMu      sync.Mutex
	bucketEnsured bool
}

// NewS3AvatarObjectStore constructs a validated S3/Floci AvatarObjectStore.
func NewS3AvatarObjectStore(cfg S3AvatarStoreConfig) (*S3AvatarObjectStore, error) {
	rawEndpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if rawEndpoint == "" {
		return nil, fmt.Errorf("%w: S3 avatar endpoint is required", ErrInvalidInput)
	}
	parsed, err := url.Parse(rawEndpoint)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid S3 avatar endpoint %q", ErrInvalidInput, cfg.Endpoint)
	}
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, fmt.Errorf("%w: S3 avatar bucket is required", ErrInvalidInput)
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = defaultS3Region
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultS3Timeout}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &S3AvatarObjectStore{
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

// EnsureBucket idempotently creates the configured S3/Floci bucket if it does not yet exist.
func (s *S3AvatarObjectStore) EnsureBucket(ctx context.Context) error {
	s.bucketMu.Lock()
	if s.bucketEnsured {
		s.bucketMu.Unlock()
		return nil
	}
	s.bucketMu.Unlock()

	targetURL := s.bucketURL()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, nil) //nolint:gosec // configured S3/Floci endpoint validated at construction
	if err != nil {
		return err
	}
	s.signRequest(req, nil)

	resp, err := s.client.Do(req) //nolint:gosec // configured S3/Floci endpoint validated at construction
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

// Get fetches a custom avatar object from S3/Floci, returning ErrNotFound on 404.
func (s *S3AvatarObjectStore) Get(ctx context.Context, key string) (AvatarObject, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(key), nil)
	if err != nil {
		return AvatarObject{}, err
	}
	s.signRequest(req, nil)

	resp, err := s.client.Do(req) //nolint:gosec // configured S3/Floci endpoint validated at construction
	if err != nil {
		return AvatarObject{}, fmt.Errorf("s3 get avatar: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return AvatarObject{}, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return AvatarObject{}, fmt.Errorf("s3 get avatar: unexpected status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxAvatarUploadBytes+1))
	if err != nil {
		return AvatarObject{}, fmt.Errorf("s3 read avatar: %w", err)
	}
	if len(data) > MaxAvatarUploadBytes {
		return AvatarObject{}, fmt.Errorf("%w: stored avatar exceeds size limit", ErrPayloadTooLarge)
	}

	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct != "image/png" && ct != "image/jpeg" {
		switch detectAvatarMagic(data) {
		case avatarKindJPEG:
			ct = "image/jpeg"
		default:
			ct = "image/png"
		}
	}

	return AvatarObject{
		Data:        data,
		ContentType: ct,
		ETag:        strongAvatarETag(data),
	}, nil
}

// Put writes or overwrites a custom avatar object in S3/Floci, ensuring the bucket exists first.
func (s *S3AvatarObjectStore) Put(ctx context.Context, key string, obj AvatarObject) error {
	if err := s.EnsureBucket(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(key), bytes.NewReader(obj.Data)) //nolint:gosec // configured S3/Floci endpoint validated at construction
	if err != nil {
		return err
	}
	if obj.ContentType != "" {
		req.Header.Set("Content-Type", obj.ContentType)
	}
	req.ContentLength = int64(len(obj.Data))
	s.signRequest(req, obj.Data)

	resp, err := s.client.Do(req) //nolint:gosec // configured S3/Floci endpoint validated at construction
	if err != nil {
		return fmt.Errorf("s3 put avatar: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("s3 put avatar: unexpected status %d", resp.StatusCode)
	}
	return nil
}

// Delete removes a custom avatar object from S3/Floci (idempotent on 404).
func (s *S3AvatarObjectStore) Delete(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(key), nil) //nolint:gosec // configured S3/Floci endpoint validated at construction
	if err != nil {
		return err
	}
	s.signRequest(req, nil)

	resp, err := s.client.Do(req) //nolint:gosec // configured S3/Floci endpoint validated at construction
	if err != nil {
		return fmt.Errorf("s3 delete avatar: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return fmt.Errorf("s3 delete avatar: unexpected status %d", resp.StatusCode)
	}
}

func (s *S3AvatarObjectStore) bucketURL() string {
	u := *s.endpoint
	if s.forcePathStyle {
		u.Path = strings.TrimRight(u.Path, "/") + "/" + url.PathEscape(s.bucket)
	} else {
		u.Host = s.bucket + "." + u.Host
		u.Path = "/"
	}
	return u.String()
}

func (s *S3AvatarObjectStore) objectURL(key string) string {
	escapedKey := escapeS3ObjectKey(key)
	u := *s.endpoint
	if s.forcePathStyle {
		u.Path = strings.TrimRight(u.Path, "/") + "/" + url.PathEscape(s.bucket) + "/" + escapedKey
	} else {
		u.Host = s.bucket + "." + u.Host
		u.Path = "/" + escapedKey
	}
	return u.String()
}

func escapeS3ObjectKey(key string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(key), "/")
	parts := strings.Split(trimmed, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (s *S3AvatarObjectStore) signRequest(req *http.Request, payload []byte) {
	payloadHash := sha256Hex(payload)
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if s.accessKey == "" || s.secretKey == "" {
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
	headerNames := make([]string, 0, len(headersToSign))
	for k := range headersToSign {
		headerNames = append(headerNames, k)
	}
	sort.Strings(headerNames)

	var canonicalHeaders strings.Builder
	for _, k := range headerNames {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(headersToSign[k])
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(headerNames, ";")

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		req.URL.RawQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	signingKey := deriveSigV4Key(s.secretKey, dateStamp, s.region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))
	authHeader := fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.accessKey, credentialScope, signedHeaders, signature,
	)
	req.Header.Set("Authorization", authHeader)
}

func deriveSigV4Key(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
