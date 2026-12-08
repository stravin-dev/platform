package runner_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

	"stravin.dev/platform/internal/runner"
)

func startBenchGitEdgeServer(b *testing.B, fileCount, fileSizeBytes int) (*httptest.Server, string, *atomic.Int64, *atomic.Int64) {
	b.Helper()

	tmp := b.TempDir()
	work := filepath.Join(tmp, "work")
	bare := filepath.Join(tmp, "bare.git")

	runGit := func(dir string, args ...string) string {
		b.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Bench",
			"GIT_AUTHOR_EMAIL=bench@stravin.dev",
			"GIT_COMMITTER_NAME=Bench",
			"GIT_COMMITTER_EMAIL=bench@stravin.dev",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			b.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	if err := os.MkdirAll(work, 0o755); err != nil {
		b.Fatalf("mkdir work: %v", err)
	}
	runGit(tmp, "init", "--bare", bare)
	runGit(bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	runGit(bare, "config", "uploadpack.allowReachableSHA1InWant", "true")
	runGit(work, "init", "-b", "main")

	// Deterministic pseudo-incompressible payload per file so packs have realistic size.
	for i := range fileCount {
		buf := make([]byte, fileSizeBytes)
		h := sha256.Sum256([]byte(fmt.Sprintf("bench-file-%d", i)))
		for off := 0; off < len(buf); off += len(h) {
			h = sha256.Sum256(h[:])
			copy(buf[off:], h[:])
		}
		full := filepath.Join(work, fmt.Sprintf("pkg/file_%03d.bin", i))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			b.Fatalf("mkdir parent: %v", err)
		}
		if err := os.WriteFile(full, buf, 0o600); err != nil {
			b.Fatalf("write file: %v", err)
		}
	}
	runGit(work, "add", ".")
	runGit(work, "commit", "-m", "benchmark fixture")
	commitOID := runGit(work, "rev-parse", "HEAD")
	runGit(work, "push", bare, "HEAD:refs/heads/main")

	var fetchCalls atomic.Int64
	var bytesServed atomic.Int64
	const prefix = "/bench-tenant/bench-repo.git"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		sub := strings.TrimPrefix(r.URL.Path, prefix)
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
			resp := append([]byte("001e"+header+"0000"), out...)
			bytesServed.Add(int64(len(resp)))
			_, _ = w.Write(resp)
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
			bytesServed.Add(int64(stdout.Len()))
			_, _ = w.Write(stdout.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	b.Cleanup(srv.Close)
	return srv, commitOID, &fetchCalls, &bytesServed
}

func benchShortSocketPath(b *testing.B) string {
	b.Helper()
	dir, err := os.MkdirTemp("", "sb-")
	if err != nil {
		b.Fatalf("MkdirTemp: %v", err)
	}
	b.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "c.sock")
}

// BenchmarkMultiJobFanoutCheckout_ColdNoCache measures 8 parallel job checkouts fetching directly
// from stravin-edge with the cache daemon disabled (default path).
func BenchmarkMultiJobFanoutCheckout_ColdNoCache(b *testing.B) {
	const fanout = 8
	edgeSrv, commitOID, fetchCalls, bytesServed := startBenchGitEdgeServer(b, 16, 64<<10) // ~1 MiB repo
	repoURL := edgeSrv.URL + "/bench-tenant/bench-repo.git"

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		iterDir, err := os.MkdirTemp("", "bench-cold-*")
		if err != nil {
			b.Fatalf("MkdirTemp: %v", err)
		}
		var wg sync.WaitGroup
		errs := make(chan error, fanout)
		for j := range fanout {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ws := filepath.Join(iterDir, fmt.Sprintf("job-%d", idx))
				if err := os.MkdirAll(ws, 0o755); err != nil {
					errs <- err
					return
				}
				if err := directCheckoutBench(context.Background(), ws, repoURL, "refs/heads/main", commitOID); err != nil {
					errs <- err
				}
			}(j)
		}
		wg.Wait()
		close(errs)
		_ = os.RemoveAll(iterDir)
		for err := range errs {
			b.Fatalf("cold checkout failed: %v", err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(fetchCalls.Load())/float64(b.N), "upstream_fetches/op")
	b.ReportMetric(float64(bytesServed.Load())/float64(b.N), "upstream_bytes/op")
}

// BenchmarkMultiJobFanoutCheckout_WarmCacheDaemon measures 8 parallel job checkouts served from a
// warm host-local LRU cache daemon over UDS using read-only 0444 hard-linked packfiles.
func BenchmarkMultiJobFanoutCheckout_WarmCacheDaemon(b *testing.B) {
	const fanout = 8
	edgeSrv, commitOID, fetchCalls, bytesServed := startBenchGitEdgeServer(b, 16, 64<<10) // ~1 MiB repo
	repoURL := edgeSrv.URL + "/bench-tenant/bench-repo.git"

	sock := benchShortSocketPath(b)
	daemon, err := runner.StartCacheDaemon(runner.CacheDaemonConfig{
		SocketPath: sock,
		CacheDir:   b.TempDir(),
		MaxBytes:   128 << 20,
	})
	if err != nil {
		b.Fatalf("StartCacheDaemon: %v", err)
	}
	defer func() { _ = daemon.Close() }()

	client := runner.NewCacheClient(sock)
	// Warm the cache once before timing.
	if _, err := client.EnsureGitPack(context.Background(), runner.EnsureGitPackRequest{
		TenantID:  "bench-tenant",
		RepoScope: "bench-tenant/bench-repo",
		CommitOID: commitOID,
		RefName:   "refs/heads/main",
		RepoURL:   repoURL,
	}); err != nil {
		b.Fatalf("warm EnsureGitPack: %v", err)
	}
	fetchCalls.Store(0)
	bytesServed.Store(0)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		iterDir, err := os.MkdirTemp("", "bench-warm-*")
		if err != nil {
			b.Fatalf("MkdirTemp: %v", err)
		}
		var wg sync.WaitGroup
		errs := make(chan error, fanout)
		for j := range fanout {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ws := filepath.Join(iterDir, fmt.Sprintf("job-%d", idx))
				if err := os.MkdirAll(ws, 0o755); err != nil {
					errs <- err
					return
				}
				if err := client.CheckoutCommit(context.Background(), ws, "bench-tenant", "bench-tenant/bench-repo", repoURL, "", "refs/heads/main", commitOID, nil); err != nil {
					errs <- err
				}
			}(j)
		}
		wg.Wait()
		close(errs)
		_ = os.RemoveAll(iterDir)
		for err := range errs {
			b.Fatalf("warm checkout failed: %v", err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(fetchCalls.Load())/float64(b.N), "upstream_fetches/op")
	b.ReportMetric(float64(bytesServed.Load())/float64(b.N), "upstream_bytes/op")
}

// BenchmarkObjectMaterialize_Hardlink measures zero-copy 0444 hardlink materialization of a 1 MiB blob.
func BenchmarkObjectMaterialize_Hardlink(b *testing.B) {
	dir := b.TempDir()
	payload := bytes.Repeat([]byte("stravin-object-"), 64<<10) // ~960 KiB
	sum := sha256.Sum256(payload)
	src := filepath.Join(dir, hex.EncodeToString(sum[:]))
	if err := os.WriteFile(src, payload, 0o444); err != nil {
		b.Fatalf("write src: %v", err)
	}
	dstDir := filepath.Join(dir, "sandboxes")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		b.Fatalf("mkdir dstDir: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		dst := filepath.Join(dstDir, fmt.Sprintf("obj-%d", i))
		if _, err := runner.MaterializeReadOnly(src, dst); err != nil {
			b.Fatalf("MaterializeReadOnly: %v", err)
		}
		_ = os.Remove(dst)
	}
}

func directCheckoutBench(ctx context.Context, ws, repoURL, refName, commitOID string) error {
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = ws
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		return cmd.Run()
	}
	if err := run("init", "-q"); err != nil {
		return err
	}
	if err := run("-c", "credential.helper=", "-c", "core.askPass=true", "fetch", "--depth=1", "--no-tags", repoURL, commitOID); err != nil {
		if err := run("-c", "credential.helper=", "-c", "core.askPass=true", "fetch", "--no-tags", repoURL, refName); err != nil {
			return err
		}
	}
	return run("checkout", "-q", "--detach", commitOID)
}
