package runner

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func sha1Hex(b []byte) string {
	sum := sha1.Sum(b)
	return hex.EncodeToString(sum[:])
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestValidateCacheKey(t *testing.T) {
	validSHA256 := sha256Hex([]byte("hello"))
	validSHA1 := "0123456789abcdef0123456789abcdef01234567"

	cases := []struct {
		name    string
		key     CacheKey
		wantErr bool
	}{
		{name: "valid sha256", key: CacheKey{TenantID: "tenant-a", RepoScope: "org/repo", Digest: validSHA256}},
		{name: "valid sha1", key: CacheKey{TenantID: "tenant-a", RepoScope: "", Digest: validSHA1}},
		{name: "empty tenant", key: CacheKey{TenantID: "", Digest: validSHA256}, wantErr: true},
		{name: "nul in tenant", key: CacheKey{TenantID: "t\x00a", Digest: validSHA256}, wantErr: true},
		{name: "nul in repo", key: CacheKey{TenantID: "t", RepoScope: "r\x00b", Digest: validSHA256}, wantErr: true},
		{name: "uppercase digest", key: CacheKey{TenantID: "t", Digest: "0123456789ABCDEF0123456789ABCDEF01234567"}, wantErr: true},
		{name: "short digest", key: CacheKey{TenantID: "t", Digest: "deadbeef"}, wantErr: true},
		{name: "path traversal digest", key: CacheKey{TenantID: "t", Digest: "../../etc/passwd000000000000000000000000"}, wantErr: true},
		{name: "non-hex digest", key: CacheKey{TenantID: "t", Digest: "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"}, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.key.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate(%+v) err = %v, wantErr = %v", tc.key, err, tc.wantErr)
			}
		})
	}
}

func TestLRUObjectStore_PutGetImmutabilityAndDigestCheck(t *testing.T) {
	store, err := NewLRUObjectStore(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatalf("NewLRUObjectStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	payload := []byte("immutable-object-content")
	digest := sha256Hex(payload)
	key := CacheKey{TenantID: "tenant-a", RepoScope: "acme/app", Digest: digest}

	meta, err := store.PutObject(key, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if meta.Size != int64(len(payload)) {
		t.Fatalf("meta.Size = %d, want %d", meta.Size, len(payload))
	}

	// Verify read-only 0444 permissions on cached file.
	fi, err := os.Stat(meta.Path)
	if err != nil {
		t.Fatalf("stat cached object: %v", err)
	}
	if fi.Mode().Perm() != 0o444 {
		t.Fatalf("cached object perm = %#o, want 0444", fi.Mode().Perm())
	}

	// Verify digest mismatch is rejected for SHA-256 keys.
	badKey := CacheKey{TenantID: "tenant-a", RepoScope: "acme/app", Digest: sha256Hex([]byte("other"))}
	if _, err := store.PutObject(badKey, bytes.NewReader(payload)); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("PutObject mismatch err = %v, want ErrDigestMismatch", err)
	}
	if _, ok := store.GetObject(badKey); ok {
		t.Fatal("mismatched SHA-256 object unexpectedly committed to cache")
	}

	// Verify 40-char SHA-1 keys are verified and reject mismatched bytes without poisoning.
	sha1Key := CacheKey{TenantID: "tenant-a", RepoScope: "acme/app", Digest: sha1Hex(payload)}
	if _, err := store.PutObject(sha1Key, bytes.NewReader(payload)); err != nil {
		t.Fatalf("PutObject(valid SHA-1): %v", err)
	}
	badSHA1Key := CacheKey{TenantID: "tenant-a", RepoScope: "acme/app", Digest: sha1Hex([]byte("other"))}
	if _, err := store.PutObject(badSHA1Key, bytes.NewReader(payload)); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("PutObject(bad SHA-1) err = %v, want ErrDigestMismatch", err)
	}
	if _, ok := store.GetObject(badSHA1Key); ok {
		t.Fatal("mismatched SHA-1 object unexpectedly committed to cache")
	}

	// Verify OpenObject returns exact bytes and updates hits.
	rc, gotMeta, err := store.OpenObject(key)
	if err != nil {
		t.Fatalf("OpenObject: %v", err)
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("ReadAll = %q, want %q", got, payload)
	}
	if gotMeta.Path != meta.Path {
		t.Fatalf("gotMeta.Path = %q, want %q", gotMeta.Path, meta.Path)
	}
}

func TestLRUObjectStore_CrossTenantIsolation(t *testing.T) {
	store, err := NewLRUObjectStore(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatalf("NewLRUObjectStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	payload := []byte("shared-content-different-tenants")
	digest := sha256Hex(payload)

	keyA := CacheKey{TenantID: "tenant-a", RepoScope: "repo-1", Digest: digest}
	keyB := CacheKey{TenantID: "tenant-b", RepoScope: "repo-1", Digest: digest}
	keyARepo2 := CacheKey{TenantID: "tenant-a", RepoScope: "repo-2", Digest: digest}

	metaA, err := store.PutObject(keyA, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("PutObject(A): %v", err)
	}

	// Tenant B and different repo scope must NOT see Tenant A's entry.
	if _, ok := store.GetObject(keyB); ok {
		t.Fatal("tenant-b unexpectedly hit tenant-a cached object")
	}
	if _, ok := store.GetObject(keyARepo2); ok {
		t.Fatal("repo-2 unexpectedly hit repo-1 cached object")
	}

	// Putting same digest under Tenant B must store a distinct file & inode.
	metaB, err := store.PutObject(keyB, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("PutObject(B): %v", err)
	}
	if metaA.Path == metaB.Path {
		t.Fatalf("tenant-a and tenant-b share cache path %q", metaA.Path)
	}
	fiA, err := os.Stat(metaA.Path)
	if err != nil {
		t.Fatalf("stat A: %v", err)
	}
	fiB, err := os.Stat(metaB.Path)
	if err != nil {
		t.Fatalf("stat B: %v", err)
	}
	if os.SameFile(fiA, fiB) {
		t.Fatal("tenant-a and tenant-b share underlying inode")
	}
}

func TestLRUObjectStore_QuotaAndLRUEviction(t *testing.T) {
	// Quota holds at most 2 objects of 100 bytes each (200 bytes total).
	store, err := NewLRUObjectStore(t.TempDir(), 200)
	if err != nil {
		t.Fatalf("NewLRUObjectStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	p1 := bytes.Repeat([]byte("a"), 100)
	p2 := bytes.Repeat([]byte("b"), 100)
	p3 := bytes.Repeat([]byte("c"), 100)
	pBig := bytes.Repeat([]byte("x"), 250)

	k1 := CacheKey{TenantID: "t1", Digest: sha256Hex(p1)}
	k2 := CacheKey{TenantID: "t1", Digest: sha256Hex(p2)}
	k3 := CacheKey{TenantID: "t1", Digest: sha256Hex(p3)}
	kBig := CacheKey{TenantID: "t1", Digest: sha256Hex(pBig)}

	m1, err := store.PutObject(k1, bytes.NewReader(p1))
	if err != nil {
		t.Fatalf("PutObject(k1): %v", err)
	}
	m2, err := store.PutObject(k2, bytes.NewReader(p2))
	if err != nil {
		t.Fatalf("PutObject(k2): %v", err)
	}

	// Touch k1 so k2 becomes the least recently used entry.
	if _, ok := store.GetObject(k1); !ok {
		t.Fatal("expected k1 hit")
	}

	// Inserting k3 must evict k2 (not k1) and delete k2 from disk.
	if _, err := store.PutObject(k3, bytes.NewReader(p3)); err != nil {
		t.Fatalf("PutObject(k3): %v", err)
	}
	if _, ok := store.GetObject(k1); !ok {
		t.Fatal("k1 should have remained cached after LRU touch")
	}
	if _, ok := store.GetObject(k2); ok {
		t.Fatal("k2 should have been evicted")
	}
	if _, err := os.Stat(m2.Path); !os.IsNotExist(err) {
		t.Fatalf("evicted k2 file still exists on disk: err=%v", err)
	}
	if _, err := os.Stat(m1.Path); err != nil {
		t.Fatalf("retained k1 file missing on disk: %v", err)
	}

	stats := store.Stats()
	if stats.UsedBytes != 200 || stats.Entries != 2 || stats.Evictions != 1 {
		t.Fatalf("unexpected stats after eviction: %+v", stats)
	}

	// Single object larger than maxBytes must fail with ErrObjectTooLarge without evicting k1/k3.
	if _, err := store.PutObject(kBig, bytes.NewReader(pBig)); !errors.Is(err, ErrObjectTooLarge) {
		t.Fatalf("PutObject(kBig) err = %v, want ErrObjectTooLarge", err)
	}
	if _, ok := store.GetObject(k1); !ok {
		t.Fatal("k1 evicted after oversized object rejection")
	}
}

func TestLRUObjectStore_SingleflightCoalescing(t *testing.T) {
	store, err := NewLRUObjectStore(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatalf("NewLRUObjectStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	payload := []byte("coalesced-blob-data")
	digest := sha256Hex(payload)
	keyA := CacheKey{TenantID: "tenant-a", RepoScope: "acme/app", Digest: digest}
	keyB := CacheKey{TenantID: "tenant-b", RepoScope: "acme/app", Digest: digest}

	var callsA atomic.Int32
	var callsB atomic.Int32
	gate := make(chan struct{})

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers+2)

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			meta, _, _, err := store.EnsureObject(context.Background(), keyA, func(ctx context.Context) (io.ReadCloser, error) {
				callsA.Add(1)
				<-gate
				return io.NopCloser(bytes.NewReader(payload)), nil
			})
			if err != nil {
				errs <- err
				return
			}
			if meta.Size != int64(len(payload)) {
				errs <- errors.New("unexpected size")
			}
		}()
	}

	// Concurrent request for Tenant B with the same digest must NOT coalesce with Tenant A.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, _, err := store.EnsureObject(context.Background(), keyB, func(ctx context.Context) (io.ReadCloser, error) {
			callsB.Add(1)
			<-gate
			return io.NopCloser(bytes.NewReader(payload)), nil
		})
		if err != nil {
			errs <- err
		}
	}()

	time.Sleep(40 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("EnsureObject worker failed: %v", err)
	}
	if got := callsA.Load(); got != 1 {
		t.Fatalf("tenant-a upstream fetch count = %d, want 1", got)
	}
	if got := callsB.Load(); got != 1 {
		t.Fatalf("tenant-b upstream fetch count = %d, want 1", got)
	}
	if stats := store.Stats(); stats.Coalesced == 0 {
		t.Fatalf("expected stats.Coalesced > 0, got %+v", stats)
	}
}

func TestMaterializeReadOnly_HardlinkAndCrossDeviceCopyFallback(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "cached.blob")
	data := []byte("readonly-materialized-payload")
	if err := os.WriteFile(src, data, 0o444); err != nil {
		t.Fatalf("write src: %v", err)
	}

	// 1. Default path uses hardlink sharing inode and 0444 permissions.
	dstLink := filepath.Join(dir, "sandbox1", "obj.blob")
	linked, err := MaterializeReadOnly(src, dstLink)
	if err != nil {
		t.Fatalf("MaterializeReadOnly(link): %v", err)
	}
	if !linked {
		t.Fatal("expected hardlink on same filesystem")
	}
	fiSrc, _ := os.Stat(src)
	fiDst, err := os.Stat(dstLink)
	if err != nil {
		t.Fatalf("stat dstLink: %v", err)
	}
	if !os.SameFile(fiSrc, fiDst) {
		t.Fatal("expected dstLink to share inode with src")
	}
	if fiDst.Mode().Perm() != 0o444 {
		t.Fatalf("dstLink perm = %#o, want 0444", fiDst.Mode().Perm())
	}

	// 2. Cross-device EXDEV falls back to immutable 0444 copy.
	dstCopy := filepath.Join(dir, "sandbox2", "obj.blob")
	linked, err = materializeReadOnlyWithLinker(src, dstCopy, func(_, _ string) error {
		return &os.LinkError{Op: "link", Old: src, New: dstCopy, Err: syscall.EXDEV}
	})
	if err != nil {
		t.Fatalf("materializeReadOnlyWithLinker(EXDEV): %v", err)
	}
	if linked {
		t.Fatal("expected copy fallback (linked=false) on EXDEV")
	}
	fiCopy, err := os.Stat(dstCopy)
	if err != nil {
		t.Fatalf("stat dstCopy: %v", err)
	}
	if os.SameFile(fiSrc, fiCopy) {
		t.Fatal("expected copy fallback to create a distinct inode")
	}
	if fiCopy.Mode().Perm() != 0o444 {
		t.Fatalf("dstCopy perm = %#o, want 0444", fiCopy.Mode().Perm())
	}
	got, err := os.ReadFile(dstCopy)
	if err != nil {
		t.Fatalf("read dstCopy: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("dstCopy content = %q, want %q", got, data)
	}
}

func makeTestGitPack(t *testing.T, content string) (commitOID string, packBytes, idxBytes []byte) {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@stravin.dev",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@stravin.dev",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte(content), 0o600); err != nil {
		t.Fatalf("write file.txt: %v", err)
	}
	runGit("add", "file.txt")
	runGit("commit", "-q", "-m", "commit "+content)
	commitOID = runGit("rev-parse", "HEAD")
	runGit("repack", "-adq")

	packPath, idxPath, err := findSinglePackPair(filepath.Join(repo, ".git", "objects", "pack"))
	if err != nil {
		t.Fatalf("findSinglePackPair: %v", err)
	}
	packBytes, err = os.ReadFile(packPath)
	if err != nil {
		t.Fatalf("read pack: %v", err)
	}
	idxBytes, err = os.ReadFile(idxPath)
	if err != nil {
		t.Fatalf("read idx: %v", err)
	}
	return commitOID, packBytes, idxBytes
}

func TestLRUObjectStore_PutGitPackVerification(t *testing.T) {
	store, err := NewLRUObjectStore(t.TempDir(), 4<<20)
	if err != nil {
		t.Fatalf("NewLRUObjectStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	commitA, packA, idxA := makeTestGitPack(t, "repo-alpha")
	commitB, _, idxB := makeTestGitPack(t, "repo-beta")

	// 1. Valid pack + idx containing commitA must succeed.
	validKey := CacheKey{TenantID: "tenant-a", RepoScope: "acme/repo", Digest: commitA}
	meta, err := store.PutGitPack(validKey, bytes.NewReader(packA), bytes.NewReader(idxA))
	if err != nil {
		t.Fatalf("PutGitPack(valid): %v", err)
	}
	if meta.CommitOID != commitA || meta.Size != int64(len(packA)+len(idxA)) {
		t.Fatalf("unexpected GitPackMeta: %+v", meta)
	}

	// 2. Corrupted .pack checksum (flipped byte in trailer) must be rejected without poisoning.
	corruptPack := append([]byte(nil), packA...)
	corruptPack[len(corruptPack)-1] ^= 0xff
	keyCorruptPack := CacheKey{TenantID: "tenant-corrupt-pack", RepoScope: "acme/repo", Digest: commitA}
	if _, err := store.PutGitPack(keyCorruptPack, bytes.NewReader(corruptPack), bytes.NewReader(idxA)); !errors.Is(err, ErrInvalidGitPack) {
		t.Fatalf("PutGitPack(corrupt pack) err = %v, want ErrInvalidGitPack", err)
	}
	if _, ok := store.GetGitPack(keyCorruptPack); ok {
		t.Fatal("corrupt pack unexpectedly poisoned cache")
	}

	// 3. Corrupted .idx checksum (flipped byte in idx trailer) must be rejected without poisoning.
	corruptIdx := append([]byte(nil), idxA...)
	corruptIdx[len(corruptIdx)-1] ^= 0xff
	keyCorruptIdx := CacheKey{TenantID: "tenant-corrupt-idx", RepoScope: "acme/repo", Digest: commitA}
	if _, err := store.PutGitPack(keyCorruptIdx, bytes.NewReader(packA), bytes.NewReader(corruptIdx)); !errors.Is(err, ErrInvalidGitPack) {
		t.Fatalf("PutGitPack(corrupt idx) err = %v, want ErrInvalidGitPack", err)
	}
	if _, ok := store.GetGitPack(keyCorruptIdx); ok {
		t.Fatal("corrupt idx unexpectedly poisoned cache")
	}

	// 4. Pack/idx checksum mismatch (valid packA paired with valid idxB) must be rejected.
	keyMismatch := CacheKey{TenantID: "tenant-mismatch", RepoScope: "acme/repo", Digest: commitB}
	if _, err := store.PutGitPack(keyMismatch, bytes.NewReader(packA), bytes.NewReader(idxB)); !errors.Is(err, ErrInvalidGitPack) {
		t.Fatalf("PutGitPack(pack/idx mismatch) err = %v, want ErrInvalidGitPack", err)
	}
	if _, ok := store.GetGitPack(keyMismatch); ok {
		t.Fatal("mismatched pack/idx unexpectedly poisoned cache")
	}

	// 5. Valid pack+idx uploaded under a commitOID absent from .idx must be rejected.
	keyMissingOID := CacheKey{TenantID: "tenant-missing-oid", RepoScope: "acme/repo", Digest: commitB}
	if _, err := store.PutGitPack(keyMissingOID, bytes.NewReader(packA), bytes.NewReader(idxA)); !errors.Is(err, ErrInvalidGitPack) {
		t.Fatalf("PutGitPack(missing commitOID) err = %v, want ErrInvalidGitPack", err)
	}
	if _, ok := store.GetGitPack(keyMissingOID); ok {
		t.Fatal("pack missing commitOID unexpectedly poisoned cache")
	}
}

func TestCacheDaemon_ShutdownPreventsFlightRespawn(t *testing.T) {
	sockDir, err := os.MkdirTemp("", "sc-")
	if err != nil {
		t.Fatalf("MkdirTemp socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "c.sock")
	daemon, err := StartCacheDaemon(CacheDaemonConfig{
		SocketPath: sock,
		CacheDir:   t.TempDir(),
		MaxBytes:   1 << 20,
	})
	if err != nil {
		t.Fatalf("StartCacheDaemon: %v", err)
	}

	// Start a flight, then shut down: abortAllFlights marks shuttingDown and drains flights.
	lease, waitFlight, shuttingDown := daemon.acquireSlot("obj:test-key")
	if lease == "" || waitFlight != nil || shuttingDown {
		t.Fatalf("initial acquireSlot = (%q, %v, %v), want leader lease", lease, waitFlight, shuttingDown)
	}
	if err := daemon.Close(); err != nil {
		t.Fatalf("daemon.Close: %v", err)
	}

	// Subsequent acquireSlot calls must observe shuttingDown and spawn zero new flights/timers.
	lease2, wait2, shuttingDown2 := daemon.acquireSlot("obj:test-key")
	if lease2 != "" || wait2 != nil || !shuttingDown2 {
		t.Fatalf("post-shutdown acquireSlot = (%q, %v, %v), want (\"\", nil, true)", lease2, wait2, shuttingDown2)
	}
	daemon.flightMu.Lock()
	remaining := len(daemon.flights)
	daemon.flightMu.Unlock()
	if remaining != 0 {
		t.Fatalf("flights map has %d entries after shutdown, want 0", remaining)
	}
}
