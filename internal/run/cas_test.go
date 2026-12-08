package run

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestCAS_EndToEndLoopbackDirectBypass(t *testing.T) {
	t.Parallel()

	blobs, err := NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1", WithBlobSigningSecret([]byte("cas-test-secret-0123456789abcdef")))
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	svc := NewService(NewMemoryStore(), WithBlobStorage(blobs))
	ts := httptest.NewServer(NewHandler(svc))
	defer ts.Close()
	blobs.SetBaseURL(ts.URL)

	mainClaims := RuntimeTokenClaims{
		Subject:         "job_cas_1",
		TenantID:        "acme",
		RepoID:          "acme/monorepo",
		RunID:           "run_cas_1",
		JobID:           "job_cas_1",
		AttemptID:       "att_01",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	tok, _, err := svc.Tokens().MintRuntimeToken(mainClaims, MaxRuntimeTokenTTL)
	if err != nil {
		t.Fatalf("MintRuntimeToken: %v", err)
	}

	payload := []byte("compiled-object-file-bytes-deterministic-cas")
	digest := sha256Hex(payload)
	otherDigest := sha256Hex([]byte("missing-blob"))

	doJSON := func(method, path, bearer string, body any) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal %s %s: %v", method, path, mErr)
			}
			rdr = bytes.NewReader(raw)
		}
		req, rErr := http.NewRequest(method, ts.URL+path, rdr)
		if rErr != nil {
			t.Fatalf("new req: %v", rErr)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("do %s %s: %v", method, path, dErr)
		}
		return resp
	}

	// 1. Batch FindMissingBlobs: both digests missing initially.
	resp := doJSON(http.MethodPost, "/v1/cache/cas/blobs/missing", tok, FindMissingCASBlobsInput{
		Digests: []CASDigest{
			{Hash: digest, SizeBytes: int64(len(payload))},
			{Hash: otherDigest, SizeBytes: 12},
			{Hash: digest, SizeBytes: int64(len(payload))}, // duplicate should deduplicate
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("FindMissingBlobs status=%d, want 200", resp.StatusCode)
	}
	var missingRes FindMissingCASBlobsResult
	if err := json.NewDecoder(resp.Body).Decode(&missingRes); err != nil {
		t.Fatalf("decode missing: %v", err)
	}
	_ = resp.Body.Close()
	if len(missingRes.MissingDigests) != 2 {
		t.Fatalf("expected 2 deduplicated missing digests, got %d", len(missingRes.MissingDigests))
	}

	// 2. Presign upload URL -> 201 Created with signed loopback PUT URL.
	resp = doJSON(http.MethodPost, "/v1/cache/cas/blobs/"+digest+"/upload", tok, PresignCASBlobUploadInput{
		SizeBytes: int64(len(payload)),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PresignCASBlobUpload status=%d, want 201", resp.StatusCode)
	}
	var uploadRes PresignCASBlobUploadResult
	if err := json.NewDecoder(resp.Body).Decode(&uploadRes); err != nil {
		t.Fatalf("decode uploadRes: %v", err)
	}
	_ = resp.Body.Close()
	if uploadRes.AlreadyExists || uploadRes.UploadURL == "" || uploadRes.Mode != "loopback_put" {
		t.Fatalf("unexpected presign upload result: %+v", uploadRes)
	}

	// 3. Direct PUT to presigned URL with NO Authorization header (direct bypass parity).
	putReq, err := http.NewRequest(http.MethodPut, uploadRes.UploadURL, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("new PUT req: %v", err)
	}
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("direct PUT: %v", err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("direct PUT status=%d, want 200", putResp.StatusCode)
	}
	if gotETag := putResp.Header.Get("ETag"); gotETag != `"`+digest+`"` {
		t.Fatalf("direct PUT ETag=%q, want %q", gotETag, `"`+digest+`"`)
	}

	// 4. Commit CAS blob.
	resp = doJSON(http.MethodPost, "/v1/cache/cas/blobs/"+digest+"/commit", tok, CommitCASBlobInput{
		SizeBytes: int64(len(payload)),
	})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CommitCASBlob status=%d, want 200", resp.StatusCode)
	}

	// 5. Re-presigning an already committed blob returns 200 with already_exists=true.
	resp = doJSON(http.MethodPost, "/v1/cache/cas/blobs/"+digest+"/upload", tok, PresignCASBlobUploadInput{
		SizeBytes: int64(len(payload)),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-presign status=%d, want 200", resp.StatusCode)
	}
	var dupRes PresignCASBlobUploadResult
	_ = json.NewDecoder(resp.Body).Decode(&dupRes)
	_ = resp.Body.Close()
	if !dupRes.AlreadyExists || dupRes.UploadURL != "" {
		t.Fatalf("expected already_exists=true and empty upload_url, got %+v", dupRes)
	}

	// 6. FindMissingBlobs now returns only otherDigest.
	resp = doJSON(http.MethodPost, "/v1/cache/cas/blobs/missing", tok, FindMissingCASBlobsInput{
		Digests: []CASDigest{
			{Hash: digest, SizeBytes: int64(len(payload))},
			{Hash: otherDigest, SizeBytes: 12},
		},
	})
	var afterMissing FindMissingCASBlobsResult
	_ = json.NewDecoder(resp.Body).Decode(&afterMissing)
	_ = resp.Body.Close()
	if len(afterMissing.MissingDigests) != 1 || afterMissing.MissingDigests[0].Hash != otherDigest {
		t.Fatalf("expected only otherDigest missing, got %+v", afterMissing.MissingDigests)
	}

	// 7. Get presigned download URL and fetch raw bytes directly (no Authorization header).
	resp = doJSON(http.MethodGet, "/v1/cache/cas/blobs/"+digest, tok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GetCASBlobDownload status=%d, want 200", resp.StatusCode)
	}
	var dlRes CASBlobDownloadResult
	_ = json.NewDecoder(resp.Body).Decode(&dlRes)
	_ = resp.Body.Close()
	if dlRes.DownloadURL == "" || dlRes.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected download result: %+v", dlRes)
	}
	getResp, err := http.Get(dlRes.DownloadURL)
	if err != nil {
		t.Fatalf("direct GET: %v", err)
	}
	gotBytes, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("direct GET mismatch: status=%d got=%q want=%q", getResp.StatusCode, gotBytes, payload)
	}

	// 8. Action-result cache PUT & GET.
	cmdDigest := sha256Hex([]byte("go build ./cmd/app"))
	inputDigest := sha256Hex([]byte("merkle-tree-root-v1"))
	actionDigest := ComputeCASActionDigest(cmdDigest, inputDigest, "linux/amd64")

	resp = doJSON(http.MethodGet, "/v1/cache/cas/actions/"+actionDigest, tok, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 before action put, got %d", resp.StatusCode)
	}

	resp = doJSON(http.MethodPut, "/v1/cache/cas/actions/"+actionDigest, tok, PutCASActionResultInput{
		CommandDigest:   cmdDigest,
		InputRootDigest: inputDigest,
		PlatformHash:    "linux/amd64",
		OutputFiles: []CASActionOutputFile{
			{Path: "bin/app", Digest: digest, SizeBytes: int64(len(payload)), IsExecutable: true},
		},
		StdoutDigest: digest,
		ExitCode:     0,
	})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PutCASActionResult status=%d, want 200", resp.StatusCode)
	}

	resp = doJSON(http.MethodGet, "/v1/cache/cas/actions/"+actionDigest, tok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GetCASActionResult status=%d, want 200", resp.StatusCode)
	}
	var gotAction CASActionResult
	_ = json.NewDecoder(resp.Body).Decode(&gotAction)
	_ = resp.Body.Close()
	if gotAction.ActionDigest != actionDigest || gotAction.CommandDigest != cmdDigest ||
		gotAction.InputRootDigest != inputDigest || len(gotAction.OutputFiles) != 1 ||
		gotAction.OutputFiles[0].Path != "bin/app" || !gotAction.OutputFiles[0].IsExecutable {
		t.Fatalf("unexpected action result: %+v", gotAction)
	}
}

func TestCAS_S3PresignedDirectBypassURLs(t *testing.T) {
	t.Parallel()

	s3Blobs := NewS3PresignedBlobStorage("https://s3.us-west-2.amazonaws.com", "stravin-cas", "us-west-2", "AKIA_TEST", []byte("secret-key"))
	svc := NewService(NewMemoryStore(), WithBlobStorage(s3Blobs))
	ctx := tenant.WithTenant(context.Background(), "acme")

	claims := RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "acme/app",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	dg := sha256Hex([]byte("s3-direct-blob"))

	up, err := svc.PresignCASBlobUpload(ctx, claims, dg, PresignCASBlobUploadInput{SizeBytes: 14})
	if err != nil {
		t.Fatalf("PresignCASBlobUpload: %v", err)
	}
	if up.Mode != "presigned_multipart" || !strings.HasPrefix(up.UploadURL, "https://s3.us-west-2.amazonaws.com/stravin-cas/tenants/acme/repos/acme/app/cas/") {
		t.Fatalf("expected direct S3 presigned PUT URL, got mode=%q url=%q", up.Mode, up.UploadURL)
	}
	if !strings.Contains(up.UploadURL, "X-Amz-Signature=") {
		t.Fatalf("missing SigV4 signature in upload URL: %s", up.UploadURL)
	}

	if _, err := svc.CommitCASBlob(ctx, claims, dg, CommitCASBlobInput{SizeBytes: 14}); err != nil {
		t.Fatalf("CommitCASBlob: %v", err)
	}
	dl, err := svc.GetCASBlobDownloadURL(ctx, claims, dg)
	if err != nil {
		t.Fatalf("GetCASBlobDownloadURL: %v", err)
	}
	if !strings.HasPrefix(dl.DownloadURL, "https://s3.us-west-2.amazonaws.com/stravin-cas/tenants/acme/repos/acme/app/cas/") ||
		!strings.Contains(dl.DownloadURL, "X-Amz-Expires=120") {
		t.Fatalf("expected direct S3 presigned GET URL with 120s TTL, got %q", dl.DownloadURL)
	}
}

func TestCAS_SecurityAuthTenancyAndPoolIsolation(t *testing.T) {
	t.Parallel()

	blobs, err := NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1", WithMaxUploadPartBytes(32))
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	svc := NewService(NewMemoryStore(), WithBlobStorage(blobs))
	ts := httptest.NewServer(NewHandler(svc))
	defer ts.Close()
	blobs.SetBaseURL(ts.URL)

	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")

	mainClaims := RuntimeTokenClaims{
		TenantID:        "tenant-a",
		RepoID:          "org/repo",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	prClaims := RuntimeTokenClaims{
		TenantID:        "tenant-a",
		RepoID:          "org/repo",
		RefScope:        "refs/pull/42/merge",
		BaseRefScope:    "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolUntrustedPR,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	gateClaims := RuntimeTokenClaims{
		TenantID:        "tenant-a",
		RepoID:          "org/repo",
		RefScope:        "refs/stravin/gate/main",
		BaseRefScope:    "refs/pull/42/merge", // even if base_ref_scope is a PR, gate MUST NOT read it
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolGate,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	tenantBClaims := RuntimeTokenClaims{
		TenantID:        "tenant-b",
		RepoID:          "org/repo",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}

	// 1. Untrusted PR cannot write to main or gate scopes.
	forgedPRClaims := prClaims
	forgedPRClaims.RefScope = "refs/heads/main"
	dgMain := sha256Hex([]byte("main-blob"))
	if _, err := svc.PresignCASBlobUpload(ctxA, forgedPRClaims, dgMain, PresignCASBlobUploadInput{SizeBytes: 9}); !errors.Is(err, ErrPoolIsolationViolation) {
		t.Fatalf("expected ErrPoolIsolationViolation for untrusted-pr writing to main, got %v", err)
	}
	forgedGateClaims := prClaims
	forgedGateClaims.RefScope = "refs/stravin/gate/main"
	if _, err := svc.PresignCASBlobUpload(ctxA, forgedGateClaims, dgMain, PresignCASBlobUploadInput{SizeBytes: 9}); !errors.Is(err, ErrPoolIsolationViolation) {
		t.Fatalf("expected ErrPoolIsolationViolation for untrusted-pr writing to gate, got %v", err)
	}

	// 2. Seed a blob & action in main, and another in untrusted-pr.
	if _, err := svc.PresignCASBlobUpload(ctxA, mainClaims, dgMain, PresignCASBlobUploadInput{SizeBytes: 9}); err != nil {
		t.Fatalf("presign main: %v", err)
	}
	if _, err := svc.CommitCASBlob(ctxA, mainClaims, dgMain, CommitCASBlobInput{SizeBytes: 9}); err != nil {
		t.Fatalf("commit main: %v", err)
	}

	dgPR := sha256Hex([]byte("pr-poison-blob"))
	if _, err := svc.PresignCASBlobUpload(ctxA, prClaims, dgPR, PresignCASBlobUploadInput{SizeBytes: 14}); err != nil {
		t.Fatalf("presign pr: %v", err)
	}
	if _, err := svc.CommitCASBlob(ctxA, prClaims, dgPR, CommitCASBlobInput{SizeBytes: 14}); err != nil {
		t.Fatalf("commit pr: %v", err)
	}

	cmdD := sha256Hex([]byte("cmd"))
	inD := sha256Hex([]byte("in"))
	prActionD := ComputeCASActionDigest(cmdD, inD, "pr")
	if _, err := svc.PutCASActionResult(ctxA, prClaims, prActionD, PutCASActionResultInput{
		CommandDigest:   cmdD,
		InputRootDigest: inD,
		OutputFiles:     []CASActionOutputFile{{Path: "out.o", Digest: dgPR, SizeBytes: 14}},
	}); err != nil {
		t.Fatalf("PutCASActionResult pr: %v", err)
	}

	// 3. Untrusted PR can read both its own blob and fallback main blob.
	prMissing, err := svc.FindMissingCASBlobs(ctxA, prClaims, FindMissingCASBlobsInput{
		Digests: []CASDigest{{Hash: dgMain, SizeBytes: 9}, {Hash: dgPR, SizeBytes: 14}},
	})
	if err != nil || len(prMissing.MissingDigests) != 0 {
		t.Fatalf("pr should see main + own pr blob, missing=%+v err=%v", prMissing.MissingDigests, err)
	}

	// 4. Gate pool MUST see main blob, MUST NOT see untrusted-pr blob or action result.
	gateMissing, err := svc.FindMissingCASBlobs(ctxA, gateClaims, FindMissingCASBlobsInput{
		Digests: []CASDigest{{Hash: dgMain, SizeBytes: 9}, {Hash: dgPR, SizeBytes: 14}},
	})
	if err != nil {
		t.Fatalf("gate FindMissingCASBlobs: %v", err)
	}
	if len(gateMissing.MissingDigests) != 1 || gateMissing.MissingDigests[0].Hash != dgPR {
		t.Fatalf("gate must treat untrusted-pr blob as missing, got %+v", gateMissing.MissingDigests)
	}
	if _, err := svc.GetCASBlobDownloadURL(ctxA, gateClaims, dgPR); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gate must not download untrusted-pr blob, got %v", err)
	}
	if _, err := svc.GetCASActionResult(ctxA, gateClaims, prActionD); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gate must not read untrusted-pr action result, got %v", err)
	}

	// 5. Cross-tenant isolation: tenant-b cannot see tenant-a's main blob.
	bMissing, err := svc.FindMissingCASBlobs(ctxB, tenantBClaims, FindMissingCASBlobsInput{
		Digests: []CASDigest{{Hash: dgMain, SizeBytes: 9}},
	})
	if err != nil || len(bMissing.MissingDigests) != 1 {
		t.Fatalf("tenant-b must not see tenant-a blob, missing=%+v err=%v", bMissing.MissingDigests, err)
	}

	// 6. Revoked token and missing scopes rejected over HTTP.
	tok, jti, err := svc.Tokens().MintRuntimeToken(mainClaims, MaxRuntimeTokenTTL)
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	svc.Tokens().RevokeJTI(jti)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/cache/cas/blobs/"+dgMain, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("revoked token req: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token status=%d, want 401", resp.StatusCode)
	}

	// 7. Loopback PUT /v1/blobs/object enforces signature and max size cap (32B).
	unsignedReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/v1/blobs/object?key=tenants/tenant-a/repos/org/repo/cas/x/"+dgMain, bytes.NewReader([]byte("x")))
	unsignedResp, err := http.DefaultClient.Do(unsignedReq)
	if err != nil {
		t.Fatalf("unsigned PUT: %v", err)
	}
	_ = unsignedResp.Body.Close()
	if unsignedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("unsigned PUT status=%d, want 403", unsignedResp.StatusCode)
	}

	signedURL, _, err := blobs.MintUploadURL(ctxA, "tenants/tenant-a/repos/org/repo/cas/x/"+dgMain, 60*time.Second)
	if err != nil {
		t.Fatalf("MintUploadURL: %v", err)
	}
	bigReq, _ := http.NewRequest(http.MethodPut, signedURL, bytes.NewReader(bytes.Repeat([]byte("a"), 64)))
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatalf("oversized PUT: %v", err)
	}
	_ = bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized PUT status=%d, want 413", bigResp.StatusCode)
	}
}

func TestCAS_ValidationAndCaps(t *testing.T) {
	t.Parallel()

	svc := NewService(NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "acme")
	claims := RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "acme/app",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}

	// Empty digests rejected.
	if _, err := svc.FindMissingCASBlobs(ctx, claims, FindMissingCASBlobsInput{}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty digests: got %v, want ErrInvalidArgument", err)
	}

	// Exceeding MaxCASFindMissingDigests (512) rejected.
	tooMany := make([]CASDigest, MaxCASFindMissingDigests+1)
	for i := range tooMany {
		tooMany[i] = CASDigest{Hash: sha256Hex([]byte(fmt.Sprintf("blob-%d", i))), SizeBytes: 1}
	}
	if _, err := svc.FindMissingCASBlobs(ctx, claims, FindMissingCASBlobsInput{Digests: tooMany}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("513 digests: got %v, want ErrInvalidArgument", err)
	}

	// Exactly MaxCASFindMissingDigests (512) succeeds.
	if res, err := svc.FindMissingCASBlobs(ctx, claims, FindMissingCASBlobsInput{Digests: tooMany[:MaxCASFindMissingDigests]}); err != nil || len(res.MissingDigests) != MaxCASFindMissingDigests {
		t.Fatalf("512 digests: len=%d err=%v", len(res.MissingDigests), err)
	}

	// Invalid digest formats rejected.
	for _, bad := range []string{"", "short", strings.Repeat("A", 64), strings.Repeat("g", 64), "../" + strings.Repeat("a", 61)} {
		if err := ValidateSHA256Digest(bad); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("ValidateSHA256Digest(%q): got %v, want ErrInvalidArgument", bad, err)
		}
	}

	// Oversized blob rejected with ErrPayloadTooLarge.
	validD := sha256Hex([]byte("ok"))
	if _, err := svc.PresignCASBlobUpload(ctx, claims, validD, PresignCASBlobUploadInput{SizeBytes: MaxSingleCacheBytes + 1}); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized blob: got %v, want ErrPayloadTooLarge", err)
	}

	// Path traversal in action result output_files rejected.
	if _, err := svc.PutCASActionResult(ctx, claims, validD, PutCASActionResultInput{
		CommandDigest:   validD,
		InputRootDigest: validD,
		OutputFiles:     []CASActionOutputFile{{Path: "../escape", Digest: validD, SizeBytes: 1}},
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("traversal output path: got %v, want ErrInvalidArgument", err)
	}
}

func TestCAS_AsyncLRUEviction(t *testing.T) {
	t.Parallel()

	blobs, err := NewLocalBlobStorage(t.TempDir(), "http://127.0.0.1")
	if err != nil {
		t.Fatalf("NewLocalBlobStorage: %v", err)
	}
	store := NewMemoryStore()
	svc := NewService(store, WithBlobStorage(blobs), WithCASQuotaBytes(1000))
	ctx := tenant.WithTenant(context.Background(), "acme")
	claims := RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "acme/app",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}

	d1 := sha256Hex([]byte("blob-1"))
	d2 := sha256Hex([]byte("blob-2"))
	d3 := sha256Hex([]byte("blob-3"))

	commitBlob := func(dg string, size int64) CASBlob {
		t.Helper()
		if _, err := svc.PresignCASBlobUpload(ctx, claims, dg, PresignCASBlobUploadInput{SizeBytes: size}); err != nil {
			t.Fatalf("presign %s: %v", dg, err)
		}
		b, err := svc.CommitCASBlob(ctx, claims, dg, CommitCASBlobInput{SizeBytes: size})
		if err != nil {
			t.Fatalf("commit %s: %v", dg, err)
		}
		if err := blobs.PutObject(ctx, b.S3Key, "application/octet-stream", bytes.Repeat([]byte("x"), int(size))); err != nil {
			t.Fatalf("PutObject %s: %v", dg, err)
		}
		svc.WaitBackground()
		return b
	}

	b1 := commitBlob(d1, 400)
	b2 := commitBlob(d2, 400)
	// Make b2 clearly older than b1 so b2 is the LRU victim when b3 pushes total to 1200 > 1000.
	_ = store.TouchCASBlobAccessed(ctx, "acme", b2.ID, time.Now().UTC().Add(-2*time.Hour))
	_ = store.TouchCASBlobAccessed(ctx, "acme", b1.ID, time.Now().UTC().Add(-1*time.Minute))

	commitBlob(d3, 400)

	// b2 must be evicted from both store and backing LocalBlobStorage.
	if _, err := svc.GetCASBlobDownloadURL(ctx, claims, d2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected LRU victim d2 to be evicted, got %v", err)
	}
	if _, err := blobs.GetObject(ctx, b2.S3Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected LRU victim d2 backing object to be deleted, got %v", err)
	}
	// b1 and b3 must remain present.
	if _, err := svc.GetCASBlobDownloadURL(ctx, claims, d1); err != nil {
		t.Fatalf("expected d1 to remain, got %v", err)
	}
	if _, err := svc.GetCASBlobDownloadURL(ctx, claims, d3); err != nil {
		t.Fatalf("expected d3 to remain, got %v", err)
	}
}

func TestPostgresStore_CASBatchedZeroNPlus1AndEnsureSchema(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	d1 := sha256Hex([]byte("pg-blob-1"))
	d2 := sha256Hex([]byte("pg-blob-2"))
	actD := sha256Hex([]byte("pg-action-1"))
	filesJSON, _ := json.Marshal([]CASActionOutputFile{{Path: "out.o", Digest: d1, SizeBytes: 42}})

	fq := &fakePGXQuerier{
		rowsSeq: []*fakePGXRows{
			{
				// FindPresentCASBlobs single batched query
				data: [][]any{
					{"acme", "casb_1", "acme/app", "refs/heads/main", PoolDefault, d1, int64(42), string(CacheStatusCommitted), "tenants/acme/repos/acme/app/cas/x/" + d1, now, &now, now},
				},
			},
			{
				// LookupCASBlob single batched query returning both untrusted PR and main rows
				data: [][]any{
					{"acme", "casb_pr", "acme/app", "refs/pull/9/merge", PoolUntrustedPR, d1, int64(42), string(CacheStatusCommitted), "k-pr", now, &now, now},
					{"acme", "casb_main", "acme/app", "refs/heads/main", PoolDefault, d1, int64(42), string(CacheStatusCommitted), "k-main", now, &now, now},
				},
			},
			{
				// LookupCASActionResult single batched query
				data: [][]any{
					{"acme", "casa_1", "acme/app", "refs/heads/main", PoolDefault, actD, d1, d2, "linux/amd64", filesJSON, "", "", 0, now, now, now},
				},
			},
		},
	}
	store := newPostgresStoreWithQuerier(fq)

	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	ddl := fq.recorded[0].sql
	for _, want := range []string{"run.cas_blobs", "run.cas_action_results", "idx_cas_blobs_tenant_scope_digest", "idx_cas_action_results_tenant_scope_digest"} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("EnsureSchema DDL missing %q", want)
		}
	}

	// Single batched SQL query for 50 digests across 3 ref scopes (zero N+1).
	digests := make([]string, 50)
	for i := range digests {
		digests[i] = sha256Hex([]byte(fmt.Sprintf("batch-%d", i)))
	}
	digests[0] = d1
	scopes := []string{"refs/pull/9/merge", "refs/heads/release", "refs/heads/main"}

	found, err := store.FindPresentCASBlobs(context.Background(), "acme", "acme/app", scopes, digests)
	if err != nil || len(found) != 1 || found[0].Digest != d1 {
		t.Fatalf("FindPresentCASBlobs: found=%+v err=%v", found, err)
	}
	if len(fq.recorded) != 2 {
		t.Fatalf("expected exactly 1 SQL query for FindPresentCASBlobs (total 2 with DDL), got %d", len(fq.recorded))
	}
	batchSQL := fq.recorded[1].sql
	if !strings.Contains(batchSQL, "WHERE tenant_id = $1") || !strings.Contains(batchSQL, "ref_scope = ANY($3)") || !strings.Contains(batchSQL, "digest = ANY($4)") {
		t.Fatalf("expected leading tenant_id + ANY($3)/ANY($4) batched query, got: %s", batchSQL)
	}

	// LookupCASBlob with excludeUntrusted=true skips PR row and picks main in 1 query.
	blob, ok, err := store.LookupCASBlob(context.Background(), "acme", "acme/app", []string{"refs/pull/9/merge", "refs/heads/main"}, d1, true)
	if err != nil || !ok || blob.ID != "casb_main" {
		t.Fatalf("LookupCASBlob excludeUntrusted: ok=%v blob=%+v err=%v", ok, blob, err)
	}

	// LookupCASActionResult returns action in 1 query.
	act, ok, err := store.LookupCASActionResult(context.Background(), "acme", "acme/app", scopes, actD, true)
	if err != nil || !ok || act.ID != "casa_1" || len(act.OutputFiles) != 1 {
		t.Fatalf("LookupCASActionResult: ok=%v act=%+v err=%v", ok, act, err)
	}
}

// ---- Microbenchmarks (Performance Guardrails) ----

func BenchmarkLookupCache_Existing(b *testing.B) {
	svc := NewService(NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "acme")
	claims := RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "acme/monorepo",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	res, err := svc.ReserveCache(ctx, claims, ReserveCacheInput{
		PrimaryKey: "go-linux-amd64-bench",
		Version:    "v1",
	})
	if err != nil {
		b.Fatalf("ReserveCache: %v", err)
	}
	if _, err := svc.CommitCache(ctx, claims, res.CacheID, CommitCacheInput{
		UploadID:      res.UploadID,
		ArchiveSHA256: sha256Hex([]byte("bench-archive")),
		TotalBytes:    1024,
		ETags:         []PartETag{{PartNumber: 1, ETag: `"e1"`}},
	}); err != nil {
		b.Fatalf("CommitCache: %v", err)
	}

	in := LookupCacheInput{
		PrimaryKey:  "go-linux-amd64-bench",
		RestoreKeys: []string{"go-linux-amd64-"},
		Version:     "v1",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out, err := svc.LookupCache(ctx, claims, in)
		if err != nil || out.CacheHit != CacheHitExact {
			b.Fatalf("LookupCache: hit=%s err=%v", out.CacheHit, err)
		}
	}
}

func benchmarkFindMissingCASBlobs(b *testing.B, batchSize int) {
	svc := NewService(NewMemoryStore(), WithCASQuotaBytes(1<<30))
	ctx := tenant.WithTenant(context.Background(), "acme")
	claims := RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "acme/monorepo",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}

	digests := make([]CASDigest, batchSize)
	for i := range batchSize {
		dg := sha256Hex([]byte(fmt.Sprintf("bench-cas-blob-%d", i)))
		digests[i] = CASDigest{Hash: dg, SizeBytes: 4096}
		if i%2 == 0 {
			if _, err := svc.PresignCASBlobUpload(ctx, claims, dg, PresignCASBlobUploadInput{SizeBytes: 4096}); err != nil {
				b.Fatalf("PresignCASBlobUpload: %v", err)
			}
			if _, err := svc.CommitCASBlob(ctx, claims, dg, CommitCASBlobInput{SizeBytes: 4096}); err != nil {
				b.Fatalf("CommitCASBlob: %v", err)
			}
		}
	}
	svc.WaitBackground()

	in := FindMissingCASBlobsInput{Digests: digests}
	wantMissing := batchSize / 2
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res, err := svc.FindMissingCASBlobs(ctx, claims, in)
		if err != nil || len(res.MissingDigests) != wantMissing {
			b.Fatalf("FindMissingCASBlobs: missing=%d err=%v", len(res.MissingDigests), err)
		}
	}
}

func BenchmarkFindMissingCASBlobs_Batch64(b *testing.B) {
	benchmarkFindMissingCASBlobs(b, 64)
}

func BenchmarkFindMissingCASBlobs_Batch512(b *testing.B) {
	benchmarkFindMissingCASBlobs(b, 512)
}

func BenchmarkGetCASActionResult_Hit(b *testing.B) {
	svc := NewService(NewMemoryStore())
	ctx := tenant.WithTenant(context.Background(), "acme")
	claims := RuntimeTokenClaims{
		TenantID:        "acme",
		RepoID:          "acme/monorepo",
		RefScope:        "refs/heads/main",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      PoolDefault,
		Scopes:          []string{"cache:read", "cache:write"},
	}
	cmdD := sha256Hex([]byte("go test ./..."))
	inD := sha256Hex([]byte("input-tree"))
	actD := ComputeCASActionDigest(cmdD, inD, "linux/amd64")
	outD := sha256Hex([]byte("output-binary"))

	if _, err := svc.PutCASActionResult(ctx, claims, actD, PutCASActionResultInput{
		CommandDigest:   cmdD,
		InputRootDigest: inD,
		PlatformHash:    "linux/amd64",
		OutputFiles:     []CASActionOutputFile{{Path: "bin/app", Digest: outD, SizeBytes: 8192, IsExecutable: true}},
		ExitCode:        0,
	}); err != nil {
		b.Fatalf("PutCASActionResult: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res, err := svc.GetCASActionResult(ctx, claims, actD)
		if err != nil || res.ActionDigest != actD {
			b.Fatalf("GetCASActionResult: err=%v", err)
		}
	}
}
