package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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

func TestArchiveFormatTraversalRejected_HTTPAndService(t *testing.T) {
	blobs, err := NewLocalBlobStorage(
		t.TempDir(),
		"http://127.0.0.1",
		WithBlobSigningSecret([]byte("test-blob-signing-secret-32bytes")),
	)
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	svc := NewService(NewMemoryStore(), WithBlobStorage(blobs))
	srv := httptest.NewServer(NewHandler(svc))
	defer srv.Close()
	blobs.SetBaseURL(srv.URL)

	ctx := context.Background()

	// Seed a victim cache blob in tenant-b / refs/heads/main on LocalBlobStorage.
	victimClaims := RuntimeTokenClaims{
		Subject:         "job_victim",
		TenantID:        "tenant-b",
		RepoID:          "victim-repo",
		RunID:           "run_victim",
		JobID:           "job_victim",
		AttemptID:       "att_1",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolProtected,
		Scopes:          []string{"cache:read", "cache:write", "artifact:read", "artifact:write"},
	}
	victimRes, err := svc.ReserveCache(ctx, victimClaims, ReserveCacheInput{
		PrimaryKey:    "main-deps-v1",
		Version:       "v1",
		ArchiveFormat: "tar.zst",
	})
	if err != nil {
		t.Fatalf("ReserveCache victim: %v", err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, victimRes.Parts[0].UploadURL, strings.NewReader("victim-secret-payload"))
	putResp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("PUT victim part: %v", err)
	}
	victimETag := putResp.Header.Get("ETag")
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT victim status = %d, want 200", putResp.StatusCode)
	}
	if _, err := svc.CommitCache(ctx, victimClaims, victimRes.CacheID, CommitCacheInput{
		UploadID:      victimRes.UploadID,
		ArchiveSHA256: "sha-victim",
		TotalBytes:    int64(len("victim-secret-payload")),
		ETags:         []PartETag{{PartNumber: 1, ETag: victimETag}},
	}); err != nil {
		t.Fatalf("CommitCache victim: %v", err)
	}

	// Mint untrusted-pr token for attacker in tenant-a.
	attackerTok, _, err := svc.Tokens().MintRuntimeToken(RuntimeTokenClaims{
		Subject:         "job_attacker",
		TenantID:        "tenant-a",
		RepoID:          "attacker-repo",
		RunID:           "run_attacker",
		JobID:           "job_attacker",
		AttemptID:       "att_1",
		RefScope:        "refs/pull/99/merge",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolUntrustedPR,
		Scopes:          []string{"artifact:read", "artifact:write", "cache:read", "cache:write"},
	}, MaxRuntimeTokenTTL)
	if err != nil {
		t.Fatalf("MintRuntimeToken attacker: %v", err)
	}

	maliciousFormats := []struct {
		name   string
		format string
	}{
		{
			name:   "cross_tenant_cache_traversal",
			format: "tar.zst/../../../../../../tenants/tenant-b/repos/victim-repo/cache/" + victimRes.CacheID + ".tar.zst",
		},
		{
			name:   "cross_branch_cache_traversal",
			format: "tar.zst/../../cache/cch_main.tar.zst",
		},
		{
			name:   "dot_dot_prefix",
			format: "../evil",
		},
		{
			name:   "backslash_traversal",
			format: `tar.zst\..\..\evil`,
		},
		{
			name:   "unsupported_format",
			format: "tar.bz2",
		},
		{
			name:   "uppercase_format",
			format: "TAR.ZST",
		},
		{
			name:   "whitespace_padded",
			format: " tar.zst ",
		},
	}

	postJSON := func(path string, payload any) *http.Response {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+attackerTok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return resp
	}

	for _, tc := range maliciousFormats {
		t.Run("artifact_"+tc.name, func(t *testing.T) {
			resp := postJSON("/v1/artifacts", CreateArtifactInput{
				Name:          "art-" + tc.name,
				ArchiveFormat: tc.format,
			})
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("POST /v1/artifacts format=%q: status = %d, want 400 (body=%s)", tc.format, resp.StatusCode, string(body))
			}
		})

		t.Run("cache_"+tc.name, func(t *testing.T) {
			resp := postJSON("/v1/cache/reserve", ReserveCacheInput{
				PrimaryKey:    "key-" + tc.name,
				Version:       "v1",
				ArchiveFormat: tc.format,
			})
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("POST /v1/cache/reserve format=%q: status = %d, want 400 (body=%s)", tc.format, resp.StatusCode, string(body))
			}
		})
	}

	// Verify allowlisted formats (and empty default) succeed for both endpoints.
	for i, fmtVal := range []string{"", "tar.zst", "tar.gz", "zip"} {
		resp := postJSON("/v1/artifacts", CreateArtifactInput{
			Name:          "valid-art-" + strconv.Itoa(i),
			ArchiveFormat: fmtVal,
		})
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/artifacts valid format=%q: status = %d, want 201 (body=%s)", fmtVal, resp.StatusCode, string(body))
		}

		resp = postJSON("/v1/cache/reserve", ReserveCacheInput{
			PrimaryKey:    "valid-cache-" + strconv.Itoa(i),
			Version:       "v1",
			ArchiveFormat: fmtVal,
		})
		body, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/cache/reserve valid format=%q: status = %d, want 201 (body=%s)", fmtVal, resp.StatusCode, string(body))
		}
	}

	// Verify victim's cached payload is completely intact.
	hit, err := svc.LookupCache(ctx, victimClaims, LookupCacheInput{
		PrimaryKey: "main-deps-v1",
		Version:    "v1",
	})
	if err != nil || hit.CacheHit != CacheHitExact {
		t.Fatalf("LookupCache victim: hit=%+v err=%v", hit, err)
	}
	dlReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, hit.DownloadURL, nil)
	dlResp, err := srv.Client().Do(dlReq)
	if err != nil {
		t.Fatalf("GET victim download: %v", err)
	}
	gotVictim, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || string(gotVictim) != "victim-secret-payload" {
		t.Fatalf("victim payload corrupted: status=%d body=%q", dlResp.StatusCode, string(gotVictim))
	}
}

func TestBlobKeySiblingComponentsValidation(t *testing.T) {
	blobs, err := NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1")
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	svc := NewService(NewMemoryStore(), WithBlobStorage(blobs))
	ctx := context.Background()

	baseClaims := RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "acme/platform",
		RunID:           "run_1",
		JobID:           "job_1",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"artifact:write", "cache:write"},
	}

	// Valid canonical org/repo ID succeeds.
	if _, err := svc.CreateArtifact(ctx, baseClaims, CreateArtifactInput{Name: "ok-art"}); err != nil {
		t.Fatalf("CreateArtifact with canonical RepoID: %v", err)
	}
	if _, err := svc.ReserveCache(ctx, baseClaims, ReserveCacheInput{PrimaryKey: "ok-key", Version: "v1"}); err != nil {
		t.Fatalf("ReserveCache with canonical RepoID: %v", err)
	}

	badClaimCases := []struct {
		name   string
		mutate func(*RuntimeTokenClaims)
		cache  bool
	}{
		{name: "tenant_traversal", mutate: func(c *RuntimeTokenClaims) { c.TenantID = "../other" }, cache: true},
		{name: "tenant_slash", mutate: func(c *RuntimeTokenClaims) { c.TenantID = "a/b" }, cache: true},
		{name: "tenant_empty", mutate: func(c *RuntimeTokenClaims) { c.TenantID = "" }, cache: true},
		{name: "repo_traversal", mutate: func(c *RuntimeTokenClaims) { c.RepoID = "acme/../../evil" }, cache: true},
		{name: "repo_backslash", mutate: func(c *RuntimeTokenClaims) { c.RepoID = `acme\evil` }, cache: true},
		{name: "repo_empty_segment", mutate: func(c *RuntimeTokenClaims) { c.RepoID = "acme//app" }, cache: true},
		{name: "repo_empty", mutate: func(c *RuntimeTokenClaims) { c.RepoID = "" }, cache: true},
		{name: "run_traversal", mutate: func(c *RuntimeTokenClaims) { c.RunID = "../run_other" }, cache: false},
		{name: "run_slash", mutate: func(c *RuntimeTokenClaims) { c.RunID = "a/b" }, cache: false},
		{name: "run_empty", mutate: func(c *RuntimeTokenClaims) { c.RunID = "" }, cache: false},
	}

	for _, tc := range badClaimCases {
		t.Run("artifact_"+tc.name, func(t *testing.T) {
			c := baseClaims
			tc.mutate(&c)
			if _, err := svc.CreateArtifact(ctx, c, CreateArtifactInput{Name: "art-" + tc.name}); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("CreateArtifact %s: expected ErrInvalidArgument, got %v", tc.name, err)
			}
		})
		if tc.cache {
			t.Run("cache_"+tc.name, func(t *testing.T) {
				c := baseClaims
				tc.mutate(&c)
				if _, err := svc.ReserveCache(ctx, c, ReserveCacheInput{PrimaryKey: "k-" + tc.name, Version: "v1"}); !errors.Is(err, ErrInvalidArgument) {
					t.Fatalf("ReserveCache %s: expected ErrInvalidArgument, got %v", tc.name, err)
				}
			})
		}
	}
}

func TestBlobStorage_RejectsTraversalAndMalformedObjectKeys(t *testing.T) {
	blobs, err := NewLocalBlobStorage(
		t.TempDir(),
		"http://127.0.0.1",
		WithBlobSigningSecret([]byte("test-blob-signing-secret-32bytes")),
	)
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	s3Blobs := NewS3PresignedBlobStorage("http://127.0.0.1:4566", "bucket", "us-west-2", "ak", []byte("sk"))
	ctx := context.Background()

	badKeys := []struct {
		name string
		key  string
	}{
		{name: "in_root_dot_dot_traversal", key: "tenants/a/repos/r/cache/cch_1.tar.zst/../../../../../../tenants/b/repos/r/cache/cch_victim.tar.zst"},
		{name: "escape_root_dot_dot", key: "../../etc/passwd"},
		{name: "dot_segment", key: "tenants/a/./repos/r/cache/cch_1.tar.zst"},
		{name: "empty_segment", key: "tenants/a//repos/r/cache/cch_1.tar.zst"},
		{name: "leading_slash", key: "/tenants/a/repos/r/cache/cch_1.tar.zst"},
		{name: "trailing_slash", key: "tenants/a/repos/r/cache/cch_1.tar.zst/"},
		{name: "backslash", key: `tenants/a\..\b/cache/cch_1.tar.zst`},
		{name: "nul_byte", key: "tenants/a/repos/r/cache/cch_1.tar.zst\x00.txt"},
		{name: "empty", key: ""},
	}

	for _, tc := range badKeys {
		t.Run("local_"+tc.name, func(t *testing.T) {
			if _, err := blobs.MintUploadParts(ctx, tc.key, "up-1", 1, 1, 60*time.Second); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("Local.MintUploadParts(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
			if err := blobs.CompleteUpload(ctx, tc.key, "up-1", []PartETag{{PartNumber: 1, ETag: `"e"`}}); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("Local.CompleteUpload(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
			if _, _, err := blobs.MintDownloadURL(ctx, tc.key, 60*time.Second); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("Local.MintDownloadURL(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
			if err := blobs.DeleteObject(ctx, tc.key); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("Local.DeleteObject(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
		})

		t.Run("s3_"+tc.name, func(t *testing.T) {
			if _, err := s3Blobs.MintUploadParts(ctx, tc.key, "up-1", 1, 1, 60*time.Second); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("S3.MintUploadParts(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
			if err := s3Blobs.CompleteUpload(ctx, tc.key, "up-1", []PartETag{{PartNumber: 1, ETag: `"e"`}}); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("S3.CompleteUpload(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
			if _, _, err := s3Blobs.MintDownloadURL(ctx, tc.key, 60*time.Second); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("S3.MintDownloadURL(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
			if err := s3Blobs.DeleteObject(ctx, tc.key); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("S3.DeleteObject(%q): got %v, want ErrInvalidArgument", tc.key, err)
			}
		})
	}

	// Even if a traversal key were somehow signed, HandleDownload must still reject it with 400.
	traversalKey := "tenants/a/repos/r/cache/cch_1.tar.zst/../../../../../../tenants/b/repos/r/cache/cch_victim.tar.zst"
	exp := time.Now().UTC().Add(60 * time.Second).Unix()
	q := url.Values{}
	q.Set("key", traversalKey)
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", blobs.signURL(http.MethodGet, downloadResource(traversalKey), exp))
	req := httptest.NewRequest(http.MethodGet, "/v1/blobs/download?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	blobs.HandleDownload(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("HandleDownload signed traversal key: status = %d, want 400", rec.Code)
	}

	// Symlink inside objects/ pointing outside rootDir must be blocked by os.OpenRoot containment.
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	symlinkDir := filepath.Join(blobs.rootDir, "objects", "tenants", "a")
	if err := os.MkdirAll(symlinkDir, 0o750); err != nil {
		t.Fatalf("mkdir symlink dir: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(symlinkDir, "escape.tar.zst")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	escapeKey := "tenants/a/escape.tar.zst"
	qEscape := url.Values{}
	qEscape.Set("key", escapeKey)
	qEscape.Set("exp", strconv.FormatInt(exp, 10))
	qEscape.Set("sig", blobs.signURL(http.MethodGet, downloadResource(escapeKey), exp))
	reqEscape := httptest.NewRequest(http.MethodGet, "/v1/blobs/download?"+qEscape.Encode(), nil)
	recEscape := httptest.NewRecorder()
	blobs.HandleDownload(recEscape, reqEscape)
	if recEscape.Code == http.StatusOK || strings.Contains(recEscape.Body.String(), "top-secret") {
		t.Fatalf("HandleDownload followed symlink outside root: status=%d body=%q", recEscape.Code, recEscape.Body.String())
	}
}

func TestBlobStorage_MintUploadParts_BoundsAndOverflow(t *testing.T) {
	blobs, err := NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1", WithBlobSigningSecret([]byte("secret-32bytes-for-bounds-tests!")))
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	s3Blobs := NewS3PresignedBlobStorage("", "bucket", "us-east-1", "AKIA", []byte("secret"))
	ctx := context.Background()

	invalidCases := []struct {
		name      string
		startPart int
		count     int
	}{
		{name: "zero_start", startPart: 0, count: 1},
		{name: "negative_start", startPart: -1, count: 1},
		{name: "zero_count", startPart: 1, count: 0},
		{name: "negative_count", startPart: 1, count: -5},
		{name: "count_exceeds_max", startPart: 1, count: MaxMultipartParts + 1},
		{name: "start_exceeds_max", startPart: MaxMultipartParts + 1, count: 1},
		{name: "range_exceeds_max", startPart: MaxMultipartParts, count: 2},
		{name: "start_plus_count_overflow", startPart: math.MaxInt, count: 2},
		{name: "count_max_int_overflow", startPart: 2, count: math.MaxInt},
		{name: "both_max_int_overflow", startPart: math.MaxInt, count: math.MaxInt},
	}

	for _, tc := range invalidCases {
		t.Run("local_"+tc.name, func(t *testing.T) {
			if _, err := blobs.MintUploadParts(ctx, "tenants/a/art/1.tar.zst", "up-1", tc.startPart, tc.count, 60*time.Second); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("Local.MintUploadParts(%d, %d): got %v, want ErrInvalidArgument", tc.startPart, tc.count, err)
			}
		})
		t.Run("s3_"+tc.name, func(t *testing.T) {
			if _, err := s3Blobs.MintUploadParts(ctx, "tenants/a/art/1.tar.zst", "up-1", tc.startPart, tc.count, 60*time.Second); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("S3.MintUploadParts(%d, %d): got %v, want ErrInvalidArgument", tc.startPart, tc.count, err)
			}
		})
	}

	// Exact upper boundary must still succeed.
	localParts, err := blobs.MintUploadParts(ctx, "tenants/a/art/1.tar.zst", "up-1", MaxMultipartParts, 1, 60*time.Second)
	if err != nil || len(localParts) != 1 || localParts[0].PartNumber != MaxMultipartParts {
		t.Fatalf("Local.MintUploadParts boundary: parts=%v err=%v", localParts, err)
	}
	s3Parts, err := s3Blobs.MintUploadParts(ctx, "tenants/a/art/1.tar.zst", "up-1", MaxMultipartParts, 1, 60*time.Second)
	if err != nil || len(s3Parts) != 1 || s3Parts[0].PartNumber != MaxMultipartParts {
		t.Fatalf("S3.MintUploadParts boundary: parts=%v err=%v", s3Parts, err)
	}
}
