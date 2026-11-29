package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalBlobStorage_SignedURLsAndSizeLimit(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rootDir := t.TempDir()
	blobs, err := NewLocalBlobStorage(
		rootDir,
		"http://127.0.0.1",
		WithBlobSigningSecret([]byte("test-blob-signing-secret-32bytes")),
		WithMaxUploadPartBytes(16),
	)
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	blobs.nowSource = func() time.Time { return now }

	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/blobs/upload/{upload_id}/{part_number}", blobs.HandleUploadPart)
	mux.HandleFunc("GET /v1/blobs/download", blobs.HandleDownload)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	blobs.SetBaseURL(srv.URL)

	ctx := context.Background()
	parts, err := blobs.MintUploadParts(ctx, "tenant-a/art/1.tar.zst", "up-1", 1, 2, 60*time.Second)
	if err != nil {
		t.Fatalf("MintUploadParts: %v", err)
	}

	// 1. Unsigned upload rejected.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, srv.URL+"/v1/blobs/upload/up-1/1", strings.NewReader("hello"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("unsigned upload: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unsigned upload status = %d, want 403", resp.StatusCode)
	}

	// 2. Tampered signature on upload rejected.
	tamperedURL := parts[0].UploadURL + "00"
	req, _ = http.NewRequestWithContext(ctx, http.MethodPut, tamperedURL, strings.NewReader("hello"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("tampered upload: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("tampered upload status = %d, want 403", resp.StatusCode)
	}

	// 3. Cross-part / cross-uploadID signature reuse rejected.
	parsedPart1, err := url.Parse(parts[0].UploadURL)
	if err != nil {
		t.Fatalf("parse part1 url: %v", err)
	}
	crossPartURL := srv.URL + "/v1/blobs/upload/up-1/2?" + parsedPart1.RawQuery
	req, _ = http.NewRequestWithContext(ctx, http.MethodPut, crossPartURL, strings.NewReader("hello"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("cross-part upload: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-part upload status = %d, want 403", resp.StatusCode)
	}

	crossUploadURL := srv.URL + "/v1/blobs/upload/up-other/1?" + parsedPart1.RawQuery
	req, _ = http.NewRequestWithContext(ctx, http.MethodPut, crossUploadURL, strings.NewReader("hello"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("cross-upload upload: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-upload upload status = %d, want 403", resp.StatusCode)
	}

	// 4. Oversized upload part rejected with 413 and leaves no partial or temp file behind.
	oversized := bytes.Repeat([]byte("A"), 32) // > 16 byte limit
	req, _ = http.NewRequestWithContext(ctx, http.MethodPut, parts[0].UploadURL, bytes.NewReader(oversized))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("oversized upload: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload status = %d, want 413", resp.StatusCode)
	}
	entries, err := os.ReadDir(filepath.Join(rootDir, "parts", "up-1"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("ReadDir parts/up-1: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 files left after oversized upload, got %d", len(entries))
	}

	// 5. Valid signed upload within size limit succeeds.
	req, _ = http.NewRequestWithContext(ctx, http.MethodPut, parts[0].UploadURL, strings.NewReader("hello-blob"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("valid upload: %v", err)
	}
	etag := resp.Header.Get("ETag")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || etag == "" {
		t.Fatalf("valid upload status=%d etag=%q", resp.StatusCode, etag)
	}

	if err := blobs.CompleteUpload(ctx, "tenant-a/art/1.tar.zst", "up-1", []PartETag{{PartNumber: 1, ETag: etag}}); err != nil {
		t.Fatalf("CompleteUpload: %v", err)
	}

	// 6. Unsigned, tampered, and cross-key download rejected.
	dlURL, _, err := blobs.MintDownloadURL(ctx, "tenant-a/art/1.tar.zst", 60*time.Second)
	if err != nil {
		t.Fatalf("MintDownloadURL: %v", err)
	}

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "unsigned", raw: srv.URL + "/v1/blobs/download?key=" + url.QueryEscape("tenant-a/art/1.tar.zst")},
		{name: "tampered-sig", raw: dlURL + "ff"},
		{name: "cross-key", raw: func() string {
			u, _ := url.Parse(dlURL)
			q := u.Query()
			q.Set("key", "tenant-b/art/2.tar.zst")
			u.RawQuery = q.Encode()
			return u.String()
		}()},
		{name: "path-traversal-unsigned", raw: srv.URL + "/v1/blobs/download?key=../../etc/passwd"},
	} {
		t.Run("download_"+tc.name, func(t *testing.T) {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, tc.raw, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("download %s: %v", tc.name, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("download %s status = %d, want 403", tc.name, resp.StatusCode)
			}
		})
	}

	// 7. Valid signed download succeeds.
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("valid download: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid download status = %d, want 200", resp.StatusCode)
	}

	// 8. Advance clock past expiry: both upload and download URLs are rejected.
	now = now.Add(61 * time.Second)

	req, _ = http.NewRequestWithContext(ctx, http.MethodPut, parts[0].UploadURL, strings.NewReader("late"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("expired upload: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expired upload status = %d, want 403", resp.StatusCode)
	}

	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("expired download: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expired download status = %d, want 403", resp.StatusCode)
	}
}

func TestTokenManager_StrictHeaderIssuerAndAudienceValidation(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	tm := NewTokenManager([]byte("test-jwt-secret-32-bytes-long!!!"))
	tm.nowSource = func() time.Time { return now }

	craftToken := func(header map[string]string, claims RuntimeTokenClaims) string {
		hJSON, err := json.Marshal(header)
		if err != nil {
			t.Fatalf("marshal header: %v", err)
		}
		pJSON, err := json.Marshal(claims)
		if err != nil {
			t.Fatalf("marshal claims: %v", err)
		}
		signingInput := base64.RawURLEncoding.EncodeToString(hJSON) + "." + base64.RawURLEncoding.EncodeToString(pJSON)
		sig := tm.sign(signingInput)
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	}

	baseClaims := RuntimeTokenClaims{
		Issuer:    tm.issuer,
		Audience:  []string{AudienceRunRuntime},
		JTI:       "jti_test_1",
		TenantID:  "acme",
		RepoID:    "repo-1",
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(60 * time.Second).Unix(),
	}

	// Valid runtime and git:read tokens.
	runtimeTok, _, err := tm.MintRuntimeToken(RuntimeTokenClaims{
		TenantID: "acme",
		RepoID:   "repo-1",
		Scopes:   []string{"artifacts:write", "cache:read"},
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintRuntimeToken: %v", err)
	}
	if _, err := tm.Verify(runtimeTok, AudienceRunRuntime); err != nil {
		t.Fatalf("Verify runtime token for runtime aud: %v", err)
	}
	if _, err := tm.Verify(runtimeTok, AudienceRunCache); err != nil {
		t.Fatalf("Verify runtime token for cache aud: %v", err)
	}
	if _, err := tm.Verify(runtimeTok, AudienceCoreEdge); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected runtime token rejected for core-edge aud, got %v", err)
	}

	gitTok, _, err := tm.MintGitReadToken(RuntimeTokenClaims{
		TenantID:  "acme",
		RepoID:    "repo-1",
		CommitOID: "0123456789abcdef0123456789abcdef01234567",
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintGitReadToken: %v", err)
	}
	if _, err := tm.Verify(gitTok, AudienceCoreEdge); err != nil {
		t.Fatalf("Verify git:read token for core-edge aud: %v", err)
	}
	if _, err := tm.Verify(gitTok, AudienceRunRuntime); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected git:read token rejected for runtime aud, got %v", err)
	}
	if _, err := tm.Verify(gitTok, AudienceRunCache); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected git:read token rejected for cache aud, got %v", err)
	}

	// Header and issuer forgery checks (even when signed with the real HMAC secret).
	badCases := []struct {
		name   string
		token  string
		expAud string
	}{
		{
			name:   "alg_none",
			token:  craftToken(map[string]string{"alg": "none", "typ": "JWT"}, baseClaims),
			expAud: AudienceRunRuntime,
		},
		{
			name:   "alg_rs256",
			token:  craftToken(map[string]string{"alg": "RS256", "typ": "JWT"}, baseClaims),
			expAud: AudienceRunRuntime,
		},
		{
			name:   "bad_typ",
			token:  craftToken(map[string]string{"alg": "HS256", "typ": "JWE"}, baseClaims),
			expAud: AudienceRunRuntime,
		},
		{
			name:   "missing_typ",
			token:  craftToken(map[string]string{"alg": "HS256"}, baseClaims),
			expAud: AudienceRunRuntime,
		},
		{
			name: "wrong_issuer",
			token: craftToken(map[string]string{"alg": "HS256", "typ": "JWT"}, func() RuntimeTokenClaims {
				c := baseClaims
				c.Issuer = "https://evil.example"
				return c
			}()),
			expAud: AudienceRunRuntime,
		},
		{
			name:   "empty_expected_audience",
			token:  runtimeTok,
			expAud: "",
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tm.Verify(tc.token, tc.expAud); !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("%s: expected ErrUnauthenticated, got %v", tc.name, err)
			}
		})
	}
}

func TestHTTP_GitReadTokenRejectedByRuntimeAndCacheEndpoints(t *testing.T) {
	svc := NewService(NewMemoryStore())
	handler := NewHandler(svc)

	gitTok, _, err := svc.Tokens().MintGitReadToken(RuntimeTokenClaims{
		TenantID:  "acme",
		RepoID:    "repo-1",
		RunID:     "run-1",
		JobID:     "job-1",
		AttemptID: "att-1",
		CommitOID: "0123456789abcdef0123456789abcdef01234567",
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("MintGitReadToken: %v", err)
	}

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "artifacts", method: http.MethodPost, path: "/v1/artifacts", body: `{"name":"dist"}`},
		{name: "cache_lookup", method: http.MethodPost, path: "/v1/cache/lookup", body: `{"primary_key":"go-mod"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+gitTok)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s: status = %d, want 401 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}
