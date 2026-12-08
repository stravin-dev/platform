package runner_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/runner"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

func testSHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// shortSocketPath creates a short Unix socket path under /tmp or t.TempDir() so macOS's 104-byte
// sun_path limit is never exceeded by deep test temp directories.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc-")
	if err != nil {
		t.Fatalf("MkdirTemp socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "c.sock")
}

func TestCacheDaemon_UDSLifecycleAndPermissions(t *testing.T) {
	sock := shortSocketPath(t)
	daemon, err := runner.StartCacheDaemon(runner.CacheDaemonConfig{
		SocketPath: sock,
		CacheDir:   t.TempDir(),
		MaxBytes:   4 << 20,
	})
	if err != nil {
		t.Fatalf("StartCacheDaemon: %v", err)
	}

	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("expected unix socket mode, got %v", fi.Mode())
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket perm = %#o, want 0600", fi.Mode().Perm())
	}

	client := runner.NewCacheClient(sock)
	stats, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if stats.MaxBytes != 4<<20 || stats.Entries != 0 {
		t.Fatalf("unexpected initial stats: %+v", stats)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := daemon.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("expected socket removed on shutdown, stat err = %v", err)
	}
}

func TestCacheDaemon_PutGetMaterializeAndTenantIsolation(t *testing.T) {
	sock := shortSocketPath(t)
	daemon, err := runner.StartCacheDaemon(runner.CacheDaemonConfig{
		SocketPath: sock,
		CacheDir:   t.TempDir(),
		MaxBytes:   4 << 20,
	})
	if err != nil {
		t.Fatalf("StartCacheDaemon: %v", err)
	}
	defer func() { _ = daemon.Close() }()

	client := runner.NewCacheClient(sock)
	ctx := context.Background()

	payload := []byte("action-blob-immutable-v1")
	digest := testSHA256Hex(payload)
	keyA := runner.CacheKey{TenantID: "tenant-alpha", RepoScope: "acme/core", Digest: digest}
	keyB := runner.CacheKey{TenantID: "tenant-beta", RepoScope: "acme/core", Digest: digest}

	meta, err := client.PutObject(ctx, keyA, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("PutObject(A): %v", err)
	}
	if meta.Size != int64(len(payload)) {
		t.Fatalf("PutObject size = %d, want %d", meta.Size, len(payload))
	}

	// Tenant B must not be able to read or materialize Tenant A's object.
	if _, err := client.GetObject(ctx, keyB); err == nil {
		t.Fatal("tenant-beta unexpectedly read tenant-alpha object")
	}

	// Tenant A can materialize a read-only hardlink into a job sandbox.
	dst := filepath.Join(t.TempDir(), "sandbox", "action.blob")
	linked, err := client.MaterializeObject(ctx, keyA, dst)
	if err != nil {
		t.Fatalf("MaterializeObject(A): %v", err)
	}
	if !linked {
		t.Fatal("expected hardlink materialization on same host filesystem")
	}
	fiSrc, err := os.Stat(meta.Path)
	if err != nil {
		t.Fatalf("stat cached: %v", err)
	}
	fiDst, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat dst: %v", err)
	}
	if !os.SameFile(fiSrc, fiDst) {
		t.Fatal("expected materialized file to share inode with cached object")
	}
	if fiDst.Mode().Perm() != 0o444 {
		t.Fatalf("materialized perm = %#o, want 0444", fiDst.Mode().Perm())
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read materialized: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("materialized content = %q, want %q", got, payload)
	}
}

func TestCacheDaemon_EnsureObjectSingleflightOverUDS(t *testing.T) {
	payload := bytes.Repeat([]byte("stravin-action-layer-"), 1024)
	digest := testSHA256Hex(payload)

	var upstreamHits atomic.Int32
	gate := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-blob-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		upstreamHits.Add(1)
		<-gate
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer upstream.Close()

	sock := shortSocketPath(t)
	daemon, err := runner.StartCacheDaemon(runner.CacheDaemonConfig{
		SocketPath: sock,
		CacheDir:   t.TempDir(),
		MaxBytes:   16 << 20,
	})
	if err != nil {
		t.Fatalf("StartCacheDaemon: %v", err)
	}
	defer func() { _ = daemon.Close() }()

	client := runner.NewCacheClient(sock)
	key := runner.CacheKey{TenantID: "tenant-sf", RepoScope: "acme/actions", Digest: digest}

	const concurrency = 12
	var wg sync.WaitGroup
	errs := make(chan error, concurrency)
	sandboxes := t.TempDir()

	for i := range concurrency {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			dst := filepath.Join(sandboxes, "job-"+string(rune('a'+idx)), "layer.bin")
			res, err := client.EnsureObject(context.Background(), key, upstream.URL+"/blob", "test-blob-token", dst)
			if err != nil {
				errs <- err
				return
			}
			if res.Meta.Size != int64(len(payload)) {
				errs <- io.ErrUnexpectedEOF
				return
			}
			got, err := os.ReadFile(dst)
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(got, payload) {
				errs <- io.ErrShortWrite
			}
		}(i)
	}

	time.Sleep(50 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("EnsureObject concurrent call failed: %v", err)
	}
	if got := upstreamHits.Load(); got != 1 {
		t.Fatalf("upstream HTTP fetches = %d, want 1 (singleflight coalesced)", got)
	}
}

func startCountingGitEdgeServer(t *testing.T, coreTenant, coreRepo, expectedToken string, files map[string]string) (*httptest.Server, string, *atomic.Int32) {
	t.Helper()

	tmp := t.TempDir()
	work := filepath.Join(tmp, "work")
	bare := filepath.Join(tmp, "bare.git")

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@stravin.dev",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@stravin.dev",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	runGit(tmp, "init", "--bare", bare)
	runGit(bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	runGit(bare, "config", "uploadpack.allowReachableSHA1InWant", "true")
	runGit(work, "init", "-b", "main")
	for name, content := range files {
		full := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir parent: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	runGit(work, "add", ".")
	runGit(work, "commit", "-m", "initial commit")
	commitOID := runGit(work, "rev-parse", "HEAD")
	runGit(work, "push", bare, "HEAD:refs/heads/main")

	var fetchCalls atomic.Int32
	expectedPrefix := "/" + coreTenant + "/" + coreRepo + ".git"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if expectedToken != "" && r.Header.Get("Authorization") != "Bearer "+expectedToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.URL.Path, expectedPrefix) {
			http.NotFound(w, r)
			return
		}
		sub := strings.TrimPrefix(r.URL.Path, expectedPrefix)
		switch sub {
		case "/info/refs":
			fetchCalls.Add(1)
			cmd := exec.Command("git", "upload-pack", "--stateless-rpc", "--advertise-refs", bare)
			out, err := cmd.Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			header := "# service=git-upload-pack\n"
			_, _ = w.Write([]byte("001e" + header + "0000"))
			_, _ = w.Write(out)
		case "/git-upload-pack":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			cmd := exec.Command("git", "upload-pack", "--stateless-rpc", bare)
			cmd.Stdin = bytes.NewReader(body)
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if err := cmd.Run(); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			_, _ = w.Write(stdout.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, commitOID, &fetchCalls
}

func TestCacheDaemon_ParallelAgentCheckoutsCoalesceAndIsolateTenants(t *testing.T) {
	const (
		coreTenant = "default"
		coreRepo   = "repo_parallel"
		edgeToken  = "secret-parallel-edge-token"
	)

	edgeSrv, commitOID, uploadPackCalls := startCountingGitEdgeServer(t, coreTenant, coreRepo, edgeToken, map[string]string{
		"README.md":   "# parallel cached checkout\n",
		"src/main.go": "package main\nfunc main() {}\n",
	})

	sock := shortSocketPath(t)
	daemon, err := runner.StartCacheDaemon(runner.CacheDaemonConfig{
		SocketPath: sock,
		CacheDir:   t.TempDir(),
		MaxBytes:   32 << 20,
	})
	if err != nil {
		t.Fatalf("StartCacheDaemon: %v", err)
	}
	defer func() { _ = daemon.Close() }()

	svc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(svc))
	defer runSrv.Close()

	const parallelJobs = 6
	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	jobIDs := make([]string, 0, parallelJobs)
	for range parallelJobs {
		_, jobs, err := svc.CreateWorkflowRun(ctxA, run.CreateRunInput{
			RepoID:       "acme/parallel",
			CoreTenantID: coreTenant,
			CoreRepoID:   coreRepo,
			WorkflowPath: ".stravin/workflows/ci.yml",
			TriggerEvent: "push",
			RefName:      "refs/heads/main",
			CommitOID:    commitOID,
			Spec: workflow.WorkflowIR{
				Name: "Cached Checkout",
				Jobs: []workflow.JobIR{{
					ID:     "check",
					RunsOn: []string{"ubuntu-latest"},
					Steps: []workflow.StepIR{{
						ID: "verify",
						Run: `set -e
test "$(cat README.md)" = "# parallel cached checkout"
test -f src/main.go
test -z "${STRAVIN_CORE_EDGE_TOKEN:-}"
# Verify packfile is read-only (0444)
for p in .git/objects/pack/*.pack; do
  test -f "$p"
  test ! -w "$p"
done
`,
					}},
				}},
			},
		})
		if err != nil {
			t.Fatalf("CreateWorkflowRun: %v", err)
		}
		jobIDs = append(jobIDs, jobs[0].ID)
	}

	var wg sync.WaitGroup
	errs := make(chan error, parallelJobs)
	for i, jobID := range jobIDs {
		wg.Add(1)
		go func(idx int, jid string) {
			defer wg.Done()
			agent := runner.NewAgent(runner.AgentConfig{
				RunURL:           runSrv.URL,
				TenantID:         "tenant-a",
				RunnerPool:       run.PoolDefault,
				RunnerInstanceID: "runner-cached-" + string(rune('a'+idx)),
				JobID:            jid,
				Labels:           []string{"ubuntu-latest"},
				CoreEdgeURL:      edgeSrv.URL,
				CoreEdgeToken:    edgeToken,
				CacheSocketPath:  sock,
			})
			conc, err := agent.RunOnce(context.Background())
			if err != nil {
				errs <- err
				return
			}
			if conc != run.ConclusionSuccess {
				errs <- io.ErrUnexpectedEOF
			}
		}(i, jobID)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("parallel cached agent failed: %v", err)
	}

	if got := uploadPackCalls.Load(); got != 1 {
		t.Fatalf("upstream git-upload-pack calls for %d parallel jobs = %d, want 1", parallelJobs, got)
	}

	// Second tenant checking out the same commit must NOT reuse tenant-a's cache entry.
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")
	_, _, err = svc.CreateWorkflowRun(ctxB, run.CreateRunInput{
		RepoID:       "acme/parallel",
		CoreTenantID: coreTenant,
		CoreRepoID:   coreRepo,
		WorkflowPath: ".stravin/workflows/ci.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    commitOID,
		Spec: workflow.WorkflowIR{
			Name: "Tenant B Checkout",
			Jobs: []workflow.JobIR{{
				ID:     "check",
				RunsOn: []string{"ubuntu-latest"},
				Steps: []workflow.StepIR{{
					ID:  "verify",
					Run: `test "$(cat README.md)" = "# parallel cached checkout"`,
				}},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun(tenant-b): %v", err)
	}

	agentB := runner.NewAgent(runner.AgentConfig{
		RunURL:           runSrv.URL,
		TenantID:         "tenant-b",
		RunnerPool:       run.PoolDefault,
		RunnerInstanceID: "runner-tenant-b",
		Labels:           []string{"ubuntu-latest"},
		CoreEdgeURL:      edgeSrv.URL,
		CoreEdgeToken:    edgeToken,
		CacheSocketPath:  sock,
	})
	conc, err := agentB.RunOnce(context.Background())
	if err != nil || conc != run.ConclusionSuccess {
		t.Fatalf("tenant-b RunOnce = (%s, %v), want (SUCCESS, nil)", conc, err)
	}
	if got := uploadPackCalls.Load(); got != 2 {
		t.Fatalf("upstream git-upload-pack calls after tenant-b = %d, want 2 (no cross-tenant cache hit)", got)
	}
}

func TestCacheDaemon_RejectsUnsafeInputs(t *testing.T) {
	sock := shortSocketPath(t)
	daemon, err := runner.StartCacheDaemon(runner.CacheDaemonConfig{
		SocketPath: sock,
		CacheDir:   t.TempDir(),
		MaxBytes:   4 << 20,
	})
	if err != nil {
		t.Fatalf("StartCacheDaemon: %v", err)
	}
	defer func() { _ = daemon.Close() }()

	client := runner.NewCacheClient(sock)
	ctx := context.Background()

	// Reject non-HTTP source URL (e.g. file:// SSRF/local-read attempt).
	badKey := runner.CacheKey{TenantID: "tenant-a", Digest: testSHA256Hex([]byte("x"))}
	if _, err := client.EnsureObject(ctx, badKey, "file:///etc/passwd", "", ""); err == nil {
		t.Fatal("expected file:// source_url to be rejected")
	}

	// Reject invalid digest with traversal characters.
	traversalKey := runner.CacheKey{TenantID: "tenant-a", Digest: "../../etc/passwd"}
	if _, err := client.PutObject(ctx, traversalKey, bytes.NewReader([]byte("x"))); err == nil {
		t.Fatal("expected path traversal digest to be rejected")
	}

	// Reject 40-char SHA-1 object mismatch over UDS HTTP PUT without poisoning the cache.
	badSHA1Key := runner.CacheKey{
		TenantID:  "tenant-a",
		RepoScope: "acme/core",
		Digest:    "0123456789abcdef0123456789abcdef01234567",
	}
	if _, err := client.PutObject(ctx, badSHA1Key, bytes.NewReader([]byte("poisoned-bytes"))); err == nil {
		t.Fatal("expected mismatched 40-char SHA-1 PutObject to be rejected")
	}
	if _, err := client.GetObject(ctx, badSHA1Key); err == nil {
		t.Fatal("mismatched 40-char SHA-1 object unexpectedly cached")
	}
}
