package runner

import (
	"bytes"
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha1" //#nosec G505 -- SHA-1 required for Git object/packfile digest verification
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sync/singleflight"
)

const (
	// DefaultCacheMaxBytes is the default bounded disk quota (2 GiB) for the host-local LRU cache.
	DefaultCacheMaxBytes int64 = 2 << 30

	cacheDirPerm  = 0o700
	cacheFilePerm = 0o444
	maxScopeLen   = 256
)

var (
	// ErrInvalidCacheKey indicates a malformed tenant_id, repo_scope, or hex digest.
	ErrInvalidCacheKey = errors.New("invalid cache key")
	// ErrDigestMismatch indicates streamed blob content did not match its SHA-1 or SHA-256 digest.
	ErrDigestMismatch = errors.New("content digest mismatch")
	// ErrInvalidGitPack indicates a corrupted, mismatched, or incomplete Git .pack/.idx pair.
	ErrInvalidGitPack = errors.New("invalid git pack")
	// ErrObjectTooLarge indicates a single object or pack exceeds the configured max_bytes quota.
	ErrObjectTooLarge = errors.New("object exceeds cache quota")
	// ErrCacheMiss indicates the requested object is not present in the local cache.
	ErrCacheMiss = errors.New("cache object not found")
)

// CacheKey uniquely identifies a cached content-addressed object or Git pack
// isolated by tenant and optional repository scope.
type CacheKey struct {
	TenantID  string `json:"tenant_id"`
	RepoScope string `json:"repo_scope,omitempty"`
	Digest    string `json:"digest"`
}

// Validate checks that TenantID is non-empty, RepoScope is safe, and Digest is a valid lowercase
// SHA-1 (40 hex chars) or SHA-256 (64 hex chars) digest.
func (k CacheKey) Validate() error {
	if err := validateScopePart(k.TenantID, true); err != nil {
		return fmt.Errorf("%w: tenant_id: %w", ErrInvalidCacheKey, err)
	}
	if err := validateScopePart(k.RepoScope, false); err != nil {
		return fmt.Errorf("%w: repo_scope: %w", ErrInvalidCacheKey, err)
	}
	if !IsValidHexDigest(k.Digest) {
		return fmt.Errorf("%w: digest must be 40 or 64 lowercase hex chars", ErrInvalidCacheKey)
	}
	return nil
}

// IsValidHexDigest reports whether s is a valid 40-char (SHA-1) or 64-char (SHA-256) lowercase hex string.
func IsValidHexDigest(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validateScopePart(s string, required bool) error {
	if required && strings.TrimSpace(s) == "" {
		return errors.New("must not be empty")
	}
	if len(s) > maxScopeLen {
		return errors.New("exceeds maximum length")
	}
	if strings.ContainsRune(s, '\x00') {
		return errors.New("contains NUL byte")
	}
	return nil
}

func (k CacheKey) namespaceHash() string {
	h := sha256.New()
	_, _ = io.WriteString(h, k.TenantID)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, k.RepoScope)
	return hex.EncodeToString(h.Sum(nil))
}

func (k CacheKey) mapKey(kind string) string {
	return kind + ":" + k.namespaceHash() + ":" + k.Digest
}

// CacheObjectMeta describes a single cached immutable object on disk.
type CacheObjectMeta struct {
	Digest string `json:"digest"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
}

// GitPackMeta describes a cached immutable Git .pack/.idx pair on disk.
type GitPackMeta struct {
	CommitOID string `json:"commit_oid"`
	PackPath  string `json:"pack_path"`
	IdxPath   string `json:"idx_path"`
	Size      int64  `json:"size"`
}

// CacheStats reports live operational metrics for the host-local LRU cache.
type CacheStats struct {
	Entries   int   `json:"entries"`
	UsedBytes int64 `json:"used_bytes"`
	MaxBytes  int64 `json:"max_bytes"`
	Hits      int64 `json:"hits"`
	Misses    int64 `json:"misses"`
	Coalesced int64 `json:"coalesced"`
	Evictions int64 `json:"evictions"`
}

type lruEntry struct {
	mapKey   string
	relPaths []string // relative paths inside os.Root to remove on eviction
	size     int64
}

// LRUObjectStore manages a bounded-quota, tenant-isolated, content-addressed object and Git pack
// cache backed by os.OpenRoot for strict filesystem containment and singleflight coalescing.
type LRUObjectStore struct {
	rootDir  string
	root     *os.Root
	maxBytes int64

	mu        sync.Mutex
	order     *list.List
	entries   map[string]*list.Element
	usedBytes int64
	hits      int64
	misses    int64
	coalesced int64
	evictions int64

	sf singleflight.Group
}

// NewLRUObjectStore initializes an LRUObjectStore rooted at rootDir with the given byte quota.
func NewLRUObjectStore(rootDir string, maxBytes int64) (*LRUObjectStore, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(rootDir))
	if cleanRoot == "" || cleanRoot == "." {
		return nil, fmt.Errorf("invalid cache root directory %q", rootDir)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	if err := os.MkdirAll(cleanRoot, cacheDirPerm); err != nil {
		return nil, fmt.Errorf("create cache root: %w", err)
	}
	root, err := os.OpenRoot(cleanRoot)
	if err != nil {
		return nil, fmt.Errorf("open cache root: %w", err)
	}
	for _, sub := range []string{"objects", "packs", "tmp"} {
		if err := root.MkdirAll(sub, cacheDirPerm); err != nil {
			_ = root.Close()
			return nil, fmt.Errorf("create cache subdir %s: %w", sub, err)
		}
	}
	// Clean any stale temp files from an earlier crash.
	if err := cleanRootDir(root, "tmp"); err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("clean cache tmp dir: %w", err)
	}

	return &LRUObjectStore{
		rootDir:  cleanRoot,
		root:     root,
		maxBytes: maxBytes,
		order:    list.New(),
		entries:  make(map[string]*list.Element),
	}, nil
}

// Close releases the underlying os.Root handle.
func (s *LRUObjectStore) Close() error {
	if s.root == nil {
		return nil
	}
	return s.root.Close()
}

// Stats returns a point-in-time snapshot of cache usage and hit/miss counters.
func (s *LRUObjectStore) Stats() CacheStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return CacheStats{
		Entries:   len(s.entries),
		UsedBytes: s.usedBytes,
		MaxBytes:  s.maxBytes,
		Hits:      s.hits,
		Misses:    s.misses,
		Coalesced: s.coalesced,
		Evictions: s.evictions,
	}
}

func (s *LRUObjectStore) objectRelPath(key CacheKey) string {
	ns := key.namespaceHash()
	return path.Join("objects", ns, key.Digest[:2], key.Digest)
}

func (s *LRUObjectStore) packRelPaths(key CacheKey) (packRel, idxRel string) {
	ns := key.namespaceHash()
	base := path.Join("packs", ns, key.Digest[:2], key.Digest)
	return base + ".pack", base + ".idx"
}

func (s *LRUObjectStore) absPath(rel string) string {
	return filepath.Join(s.rootDir, filepath.FromSlash(rel))
}

// GetObject checks whether key is cached, refreshes its LRU recency, and returns its metadata.
func (s *LRUObjectStore) GetObject(key CacheKey) (CacheObjectMeta, bool) {
	if err := key.Validate(); err != nil {
		return CacheObjectMeta{}, false
	}
	mk := key.mapKey("obj")
	s.mu.Lock()
	defer s.mu.Unlock()

	elem, ok := s.entries[mk]
	if !ok {
		s.misses++
		return CacheObjectMeta{}, false
	}
	ent := elem.Value.(*lruEntry)
	if _, err := s.root.Stat(ent.relPaths[0]); err != nil {
		s.removeLocked(elem, false)
		s.misses++
		return CacheObjectMeta{}, false
	}
	s.order.MoveToFront(elem)
	s.hits++
	return CacheObjectMeta{
		Digest: key.Digest,
		Path:   s.absPath(ent.relPaths[0]),
		Size:   ent.size,
	}, true
}

// OpenObject opens a cached object read-only via os.Root and refreshes its LRU recency.
func (s *LRUObjectStore) OpenObject(key CacheKey) (*os.File, CacheObjectMeta, error) {
	if err := key.Validate(); err != nil {
		return nil, CacheObjectMeta{}, err
	}
	mk := key.mapKey("obj")
	s.mu.Lock()
	elem, ok := s.entries[mk]
	if !ok {
		s.misses++
		s.mu.Unlock()
		return nil, CacheObjectMeta{}, ErrCacheMiss
	}
	ent := elem.Value.(*lruEntry)
	rel := ent.relPaths[0]
	size := ent.size
	s.order.MoveToFront(elem)
	s.hits++
	s.mu.Unlock()

	f, err := s.root.Open(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, CacheObjectMeta{}, ErrCacheMiss
		}
		return nil, CacheObjectMeta{}, err
	}
	return f, CacheObjectMeta{
		Digest: key.Digest,
		Path:   s.absPath(rel),
		Size:   size,
	}, nil
}

// PutObject streams data into a temporary file, verifies SHA-1 (40-char) or SHA-256 (64-char)
// digest, enforces maxBytes via LRU eviction, and atomically commits the file with read-only 0444 permissions.
func (s *LRUObjectStore) PutObject(key CacheKey, data io.Reader) (CacheObjectMeta, error) {
	if err := key.Validate(); err != nil {
		return CacheObjectMeta{}, err
	}
	h, err := digestHasherForHexLen(len(key.Digest))
	if err != nil {
		return CacheObjectMeta{}, err
	}
	tmpRel, size, err := s.stageReaderToTemp(data, s.maxBytes, h)
	if err != nil {
		return CacheObjectMeta{}, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = s.root.Remove(tmpRel)
		}
	}()

	gotDigest := hex.EncodeToString(h.Sum(nil))
	if gotDigest != key.Digest {
		return CacheObjectMeta{}, fmt.Errorf("%w: got %s want %s", ErrDigestMismatch, gotDigest, key.Digest)
	}

	destRel := s.objectRelPath(key)
	if err := s.root.MkdirAll(path.Dir(destRel), cacheDirPerm); err != nil {
		return CacheObjectMeta{}, fmt.Errorf("mkdir object bucket: %w", err)
	}
	if err := s.root.Chmod(tmpRel, cacheFilePerm); err != nil {
		return CacheObjectMeta{}, fmt.Errorf("chmod staged object: %w", err)
	}

	mk := key.mapKey("obj")
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.evictForLocked(size, mk); err != nil {
		return CacheObjectMeta{}, err
	}
	if err := s.root.Rename(tmpRel, destRel); err != nil {
		return CacheObjectMeta{}, fmt.Errorf("commit cached object: %w", err)
	}
	cleanupTmp = false

	s.recordLocked(mk, []string{destRel}, size)
	return CacheObjectMeta{
		Digest: key.Digest,
		Path:   s.absPath(destRel),
		Size:   size,
	}, nil
}

// EnsureObject returns a cached object on hit or coalesces concurrent misses via singleflight.
func (s *LRUObjectStore) EnsureObject(
	ctx context.Context,
	key CacheKey,
	fetchFn func(context.Context) (io.ReadCloser, error),
) (meta CacheObjectMeta, hit bool, coalesced bool, err error) {
	if err := key.Validate(); err != nil {
		return CacheObjectMeta{}, false, false, err
	}
	if cached, ok := s.GetObject(key); ok {
		return cached, true, false, nil
	}

	sfKey := key.mapKey("obj")
	val, err, shared := s.sf.Do(sfKey, func() (any, error) {
		// Re-check cache after entering singleflight in case a prior flight just finished.
		if cached, ok := s.peekObject(key); ok {
			return cached, nil
		}
		rc, fetchErr := fetchFn(ctx)
		if fetchErr != nil {
			return CacheObjectMeta{}, fetchErr
		}
		defer func() { _ = rc.Close() }()
		return s.PutObject(key, rc)
	})
	if err != nil {
		return CacheObjectMeta{}, false, shared, err
	}
	if shared {
		s.mu.Lock()
		s.coalesced++
		s.mu.Unlock()
	}
	return val.(CacheObjectMeta), false, shared, nil
}

// RecordCoalesced increments the coalesced request counter for UDS singleflight waiters.
func (s *LRUObjectStore) RecordCoalesced() {
	s.mu.Lock()
	s.coalesced++
	s.mu.Unlock()
}

// PutGitPack streams a repacked .pack and .idx pair into temporary files inside os.Root,
// verifies pack/idx headers, checksums, and commitOID membership, enforces maxBytes via LRU
// eviction, and atomically commits both with read-only 0444 permissions.
func (s *LRUObjectStore) PutGitPack(key CacheKey, packReader io.Reader, idxReader io.Reader) (GitPackMeta, error) {
	if err := key.Validate(); err != nil {
		return GitPackMeta{}, err
	}
	packTmpRel, packSize, err := s.stageReaderToTemp(packReader, s.maxBytes, nil)
	if err != nil {
		return GitPackMeta{}, fmt.Errorf("stage pack: %w", err)
	}
	cleanupPack := true
	defer func() {
		if cleanupPack {
			_ = s.root.Remove(packTmpRel)
		}
	}()

	idxTmpRel, idxSize, err := s.stageReaderToTemp(idxReader, s.maxBytes-packSize, nil)
	if err != nil {
		return GitPackMeta{}, fmt.Errorf("stage idx: %w", err)
	}
	cleanupIdx := true
	defer func() {
		if cleanupIdx {
			_ = s.root.Remove(idxTmpRel)
		}
	}()

	totalSize := packSize + idxSize
	if totalSize > s.maxBytes {
		return GitPackMeta{}, ErrObjectTooLarge
	}

	if err := s.verifyGitPackAndIdx(key.Digest, packTmpRel, packSize, idxTmpRel, idxSize); err != nil {
		return GitPackMeta{}, err
	}

	packDestRel, idxDestRel := s.packRelPaths(key)
	if err := s.root.MkdirAll(path.Dir(packDestRel), cacheDirPerm); err != nil {
		return GitPackMeta{}, fmt.Errorf("mkdir pack bucket: %w", err)
	}
	if err := s.root.Chmod(packTmpRel, cacheFilePerm); err != nil {
		return GitPackMeta{}, fmt.Errorf("chmod pack: %w", err)
	}
	if err := s.root.Chmod(idxTmpRel, cacheFilePerm); err != nil {
		return GitPackMeta{}, fmt.Errorf("chmod idx: %w", err)
	}

	mk := key.mapKey("pack")
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.evictForLocked(totalSize, mk); err != nil {
		return GitPackMeta{}, err
	}
	if err := s.root.Rename(packTmpRel, packDestRel); err != nil {
		return GitPackMeta{}, fmt.Errorf("commit pack: %w", err)
	}
	cleanupPack = false
	if err := s.root.Rename(idxTmpRel, idxDestRel); err != nil {
		_ = s.root.Remove(packDestRel)
		return GitPackMeta{}, fmt.Errorf("commit idx: %w", err)
	}
	cleanupIdx = false

	s.recordLocked(mk, []string{packDestRel, idxDestRel}, totalSize)
	return GitPackMeta{
		CommitOID: key.Digest,
		PackPath:  s.absPath(packDestRel),
		IdxPath:   s.absPath(idxDestRel),
		Size:      totalSize,
	}, nil
}

// GetGitPack checks whether a Git commit's .pack/.idx pair is cached and refreshes its LRU recency.
func (s *LRUObjectStore) GetGitPack(key CacheKey) (GitPackMeta, bool) {
	if err := key.Validate(); err != nil {
		return GitPackMeta{}, false
	}
	mk := key.mapKey("pack")
	s.mu.Lock()
	defer s.mu.Unlock()

	elem, ok := s.entries[mk]
	if !ok {
		s.misses++
		return GitPackMeta{}, false
	}
	ent := elem.Value.(*lruEntry)
	if len(ent.relPaths) != 2 {
		s.removeLocked(elem, false)
		s.misses++
		return GitPackMeta{}, false
	}
	for _, rel := range ent.relPaths {
		if _, err := s.root.Stat(rel); err != nil {
			s.removeLocked(elem, false)
			s.misses++
			return GitPackMeta{}, false
		}
	}
	s.order.MoveToFront(elem)
	s.hits++
	return GitPackMeta{
		CommitOID: key.Digest,
		PackPath:  s.absPath(ent.relPaths[0]),
		IdxPath:   s.absPath(ent.relPaths[1]),
		Size:      ent.size,
	}, true
}

// EnsureGitPack returns a cached Git .pack/.idx pair on hit, or coalesces concurrent misses via
// singleflight, invoking fetchFn to populate a temporary bare repo, repacking it into a single
// immutable packfile pair, and storing both under the tenant-isolated LRU quota.
func (s *LRUObjectStore) EnsureGitPack(
	ctx context.Context,
	key CacheKey,
	fetchFn func(ctx context.Context, bareDir string) error,
) (meta GitPackMeta, hit bool, coalesced bool, err error) {
	if err := key.Validate(); err != nil {
		return GitPackMeta{}, false, false, err
	}
	if cached, ok := s.GetGitPack(key); ok {
		return cached, true, false, nil
	}

	sfKey := key.mapKey("pack")
	val, err, shared := s.sf.Do(sfKey, func() (any, error) {
		if cached, ok := s.peekGitPack(key); ok {
			return cached, nil
		}
		return s.fetchAndStoreGitPack(ctx, key, fetchFn)
	})
	if err != nil {
		return GitPackMeta{}, false, shared, err
	}
	if shared {
		s.mu.Lock()
		s.coalesced++
		s.mu.Unlock()
	}
	return val.(GitPackMeta), false, shared, nil
}

func (s *LRUObjectStore) fetchAndStoreGitPack(
	ctx context.Context,
	key CacheKey,
	fetchFn func(ctx context.Context, bareDir string) error,
) (GitPackMeta, error) {
	bareRel := path.Join("tmp", "bare-"+randomHex(12))
	if err := s.root.MkdirAll(bareRel, cacheDirPerm); err != nil {
		return GitPackMeta{}, fmt.Errorf("create temp bare dir: %w", err)
	}
	bareAbs := s.absPath(bareRel)
	defer func() { _ = os.RemoveAll(bareAbs) }()

	if err := runGitCmd(ctx, bareAbs, "init", "--bare", "-q"); err != nil {
		return GitPackMeta{}, fmt.Errorf("git init --bare: %w", err)
	}
	if err := fetchFn(ctx, bareAbs); err != nil {
		return GitPackMeta{}, err
	}
	// Pin FETCH_HEAD to a ref so git repack includes all fetched objects in the packfile.
	if err := runGitCmd(ctx, bareAbs, "update-ref", "refs/cache/head", "FETCH_HEAD"); err != nil {
		return GitPackMeta{}, fmt.Errorf("git update-ref: %w", err)
	}
	// Repack all fetched objects into a single .pack/.idx pair so materialization is O(1) hardlinks.
	if err := runGitCmd(ctx, bareAbs, "repack", "-adq"); err != nil {
		return GitPackMeta{}, fmt.Errorf("git repack: %w", err)
	}

	packDir := filepath.Join(bareAbs, "objects", "pack")
	packFile, idxFile, err := findSinglePackPair(packDir)
	if err != nil {
		return GitPackMeta{}, err
	}

	packTmpRel, packSize, err := s.stageFileToTemp(packFile, s.maxBytes)
	if err != nil {
		return GitPackMeta{}, fmt.Errorf("stage pack: %w", err)
	}
	cleanupPack := true
	defer func() {
		if cleanupPack {
			_ = s.root.Remove(packTmpRel)
		}
	}()

	idxTmpRel, idxSize, err := s.stageFileToTemp(idxFile, s.maxBytes-packSize)
	if err != nil {
		return GitPackMeta{}, fmt.Errorf("stage idx: %w", err)
	}
	cleanupIdx := true
	defer func() {
		if cleanupIdx {
			_ = s.root.Remove(idxTmpRel)
		}
	}()

	totalSize := packSize + idxSize
	if totalSize > s.maxBytes {
		return GitPackMeta{}, ErrObjectTooLarge
	}

	if err := s.verifyGitPackAndIdx(key.Digest, packTmpRel, packSize, idxTmpRel, idxSize); err != nil {
		return GitPackMeta{}, err
	}

	packDestRel, idxDestRel := s.packRelPaths(key)
	if err := s.root.MkdirAll(path.Dir(packDestRel), cacheDirPerm); err != nil {
		return GitPackMeta{}, fmt.Errorf("mkdir pack bucket: %w", err)
	}
	if err := s.root.Chmod(packTmpRel, cacheFilePerm); err != nil {
		return GitPackMeta{}, fmt.Errorf("chmod pack: %w", err)
	}
	if err := s.root.Chmod(idxTmpRel, cacheFilePerm); err != nil {
		return GitPackMeta{}, fmt.Errorf("chmod idx: %w", err)
	}

	mk := key.mapKey("pack")
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.evictForLocked(totalSize, mk); err != nil {
		return GitPackMeta{}, err
	}
	if err := s.root.Rename(packTmpRel, packDestRel); err != nil {
		return GitPackMeta{}, fmt.Errorf("commit pack: %w", err)
	}
	cleanupPack = false
	if err := s.root.Rename(idxTmpRel, idxDestRel); err != nil {
		_ = s.root.Remove(packDestRel)
		return GitPackMeta{}, fmt.Errorf("commit idx: %w", err)
	}
	cleanupIdx = false

	s.recordLocked(mk, []string{packDestRel, idxDestRel}, totalSize)
	return GitPackMeta{
		CommitOID: key.Digest,
		PackPath:  s.absPath(packDestRel),
		IdxPath:   s.absPath(idxDestRel),
		Size:      totalSize,
	}, nil
}

func findSinglePackPair(packDir string) (packPath, idxPath string, err error) {
	entries, err := os.ReadDir(packDir)
	if err != nil {
		return "", "", fmt.Errorf("read pack dir: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".pack") {
			packPath = filepath.Join(packDir, name)
			idxPath = filepath.Join(packDir, strings.TrimSuffix(name, ".pack")+".idx")
			if _, statErr := os.Stat(idxPath); statErr == nil {
				return packPath, idxPath, nil
			}
		}
	}
	return "", "", errors.New("repacked bare repository contains no .pack/.idx pair")
}

func (s *LRUObjectStore) peekObject(key CacheKey) (CacheObjectMeta, bool) {
	mk := key.mapKey("obj")
	s.mu.Lock()
	defer s.mu.Unlock()
	elem, ok := s.entries[mk]
	if !ok {
		return CacheObjectMeta{}, false
	}
	ent := elem.Value.(*lruEntry)
	if _, err := s.root.Stat(ent.relPaths[0]); err != nil {
		return CacheObjectMeta{}, false
	}
	s.order.MoveToFront(elem)
	return CacheObjectMeta{
		Digest: key.Digest,
		Path:   s.absPath(ent.relPaths[0]),
		Size:   ent.size,
	}, true
}

func (s *LRUObjectStore) peekGitPack(key CacheKey) (GitPackMeta, bool) {
	mk := key.mapKey("pack")
	s.mu.Lock()
	defer s.mu.Unlock()
	elem, ok := s.entries[mk]
	if !ok {
		return GitPackMeta{}, false
	}
	ent := elem.Value.(*lruEntry)
	if len(ent.relPaths) != 2 {
		return GitPackMeta{}, false
	}
	for _, rel := range ent.relPaths {
		if _, err := s.root.Stat(rel); err != nil {
			return GitPackMeta{}, false
		}
	}
	s.order.MoveToFront(elem)
	return GitPackMeta{
		CommitOID: key.Digest,
		PackPath:  s.absPath(ent.relPaths[0]),
		IdxPath:   s.absPath(ent.relPaths[1]),
		Size:      ent.size,
	}, true
}

func digestHasherForHexLen(hexLen int) (hash.Hash, error) {
	switch hexLen {
	case 40:
		return sha1.New(), nil //#nosec G401 -- SHA-1 required for 40-char Git/object content digest verification
	case 64:
		return sha256.New(), nil
	default:
		return nil, fmt.Errorf("%w: unsupported digest length %d", ErrInvalidCacheKey, hexLen)
	}
}

// verifyGitPackAndIdx validates a staged Git .pack and v2 .idx pair before committing:
//   - .pack header ("PACK", version 2 or 3) and trailing checksum over pack body
//   - .idx v2 header ("\xfftOc", version 2), monotonic fanout table matching pack object count,
//     embedded pack checksum matching .pack trailer, and trailing idx checksum over idx body
//   - commitOID membership in the .idx sorted OID table
func (s *LRUObjectStore) verifyGitPackAndIdx(commitOID, packRel string, packSize int64, idxRel string, idxSize int64) error {
	wantOID, err := hex.DecodeString(commitOID)
	if err != nil {
		return fmt.Errorf("%w: invalid commit OID hex: %w", ErrInvalidCacheKey, err)
	}
	hashSize := len(wantOID)

	packTrailer, packObjCount, err := s.verifyStagedPack(packRel, packSize, len(commitOID), hashSize)
	if err != nil {
		return err
	}
	return s.verifyStagedIdx(idxRel, idxSize, len(commitOID), hashSize, packObjCount, packTrailer, wantOID)
}

func (s *LRUObjectStore) verifyStagedPack(packRel string, packSize int64, hexLen, hashSize int) (trailer []byte, objCount uint32, err error) {
	const packHeaderLen = 12
	if packSize < packHeaderLen+int64(hashSize) {
		return nil, 0, fmt.Errorf("%w: pack file too small (%d bytes)", ErrInvalidGitPack, packSize)
	}
	f, err := s.root.Open(packRel)
	if err != nil {
		return nil, 0, fmt.Errorf("open staged pack: %w", err)
	}
	defer func() { _ = f.Close() }()

	h, err := digestHasherForHexLen(hexLen)
	if err != nil {
		return nil, 0, err
	}

	var hdr [packHeaderLen]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return nil, 0, fmt.Errorf("%w: read pack header: %w", ErrInvalidGitPack, err)
	}
	if string(hdr[0:4]) != "PACK" {
		return nil, 0, fmt.Errorf("%w: invalid pack magic", ErrInvalidGitPack)
	}
	version := binary.BigEndian.Uint32(hdr[4:8])
	if version != 2 && version != 3 {
		return nil, 0, fmt.Errorf("%w: unsupported pack version %d", ErrInvalidGitPack, version)
	}
	objCount = binary.BigEndian.Uint32(hdr[8:12])
	_, _ = h.Write(hdr[:])

	bodyLen := packSize - packHeaderLen - int64(hashSize)
	if _, err := io.CopyN(h, f, bodyLen); err != nil {
		return nil, 0, fmt.Errorf("%w: read pack body: %w", ErrInvalidGitPack, err)
	}

	trailer = make([]byte, hashSize)
	if _, err := io.ReadFull(f, trailer); err != nil {
		return nil, 0, fmt.Errorf("%w: read pack trailer: %w", ErrInvalidGitPack, err)
	}
	if !bytes.Equal(h.Sum(nil), trailer) {
		return nil, 0, fmt.Errorf("%w: pack checksum mismatch", ErrInvalidGitPack)
	}
	return trailer, objCount, nil
}

func (s *LRUObjectStore) verifyStagedIdx(
	idxRel string,
	idxSize int64,
	hexLen, hashSize int,
	packObjCount uint32,
	packTrailer, wantOID []byte,
) error {
	const (
		idxHeaderLen = 8
		fanoutCount  = 256
		fanoutBytes  = fanoutCount * 4
		oidTableOff  = idxHeaderLen + fanoutBytes
	)
	minHeaderAndTrailers := int64(oidTableOff) + 2*int64(hashSize)
	if idxSize < minHeaderAndTrailers {
		return fmt.Errorf("%w: idx file too small (%d bytes)", ErrInvalidGitPack, idxSize)
	}
	f, err := s.root.Open(idxRel)
	if err != nil {
		return fmt.Errorf("open staged idx: %w", err)
	}
	defer func() { _ = f.Close() }()

	h, err := digestHasherForHexLen(hexLen)
	if err != nil {
		return err
	}

	var hdr [idxHeaderLen]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return fmt.Errorf("%w: read idx header: %w", ErrInvalidGitPack, err)
	}
	if hdr[0] != 0xff || hdr[1] != 't' || hdr[2] != 'O' || hdr[3] != 'c' {
		return fmt.Errorf("%w: invalid idx magic", ErrInvalidGitPack)
	}
	if version := binary.BigEndian.Uint32(hdr[4:8]); version != 2 {
		return fmt.Errorf("%w: unsupported idx version %d", ErrInvalidGitPack, version)
	}
	_, _ = h.Write(hdr[:])

	var fanoutRaw [fanoutBytes]byte
	if _, err := io.ReadFull(f, fanoutRaw[:]); err != nil {
		return fmt.Errorf("%w: read idx fanout: %w", ErrInvalidGitPack, err)
	}
	_, _ = h.Write(fanoutRaw[:])

	var fanout [fanoutCount]uint32
	var prev uint32
	for i := range fanoutCount {
		v := binary.BigEndian.Uint32(fanoutRaw[i*4 : (i+1)*4])
		if v < prev {
			return fmt.Errorf("%w: non-monotonic idx fanout table", ErrInvalidGitPack)
		}
		fanout[i] = v
		prev = v
	}
	totalObjects := fanout[fanoutCount-1]
	if totalObjects != packObjCount {
		return fmt.Errorf("%w: idx object count %d does not match pack object count %d", ErrInvalidGitPack, totalObjects, packObjCount)
	}

	// Each object occupies hashSize (OID) + 4 (CRC32) + 4 (offset) bytes, plus optional 8-byte large offsets.
	perObjBytes := uint64(hashSize + 8)
	if uint64(totalObjects) > uint64(idxSize-minHeaderAndTrailers)/perObjBytes {
		return fmt.Errorf("%w: idx size %d too small for %d objects", ErrInvalidGitPack, idxSize, totalObjects)
	}
	minIdxSize := minHeaderAndTrailers + int64(totalObjects)*int64(perObjBytes)
	if idxSize < minIdxSize || (idxSize-minIdxSize)%8 != 0 {
		return fmt.Errorf("%w: invalid idx size %d for %d objects", ErrInvalidGitPack, idxSize, totalObjects)
	}

	bodyLen := idxSize - minHeaderAndTrailers
	if _, err := io.CopyN(h, f, bodyLen); err != nil {
		return fmt.Errorf("%w: read idx body: %w", ErrInvalidGitPack, err)
	}

	idxPackChecksum := make([]byte, hashSize)
	if _, err := io.ReadFull(f, idxPackChecksum); err != nil {
		return fmt.Errorf("%w: read idx pack checksum: %w", ErrInvalidGitPack, err)
	}
	if !bytes.Equal(idxPackChecksum, packTrailer) {
		return fmt.Errorf("%w: idx pack checksum does not match pack trailer", ErrInvalidGitPack)
	}
	_, _ = h.Write(idxPackChecksum)

	idxTrailer := make([]byte, hashSize)
	if _, err := io.ReadFull(f, idxTrailer); err != nil {
		return fmt.Errorf("%w: read idx trailer: %w", ErrInvalidGitPack, err)
	}
	if !bytes.Equal(h.Sum(nil), idxTrailer) {
		return fmt.Errorf("%w: idx checksum mismatch", ErrInvalidGitPack)
	}

	// Binary search the sorted OID table for wantOID using the fanout bounds.
	firstByte := wantOID[0]
	var lo uint32
	if firstByte > 0 {
		lo = fanout[firstByte-1] //#nosec G602 -- firstByte is uint8 in [1,255], fanout has 256 entries
	}
	hi := fanout[firstByte]
	entry := make([]byte, hashSize)
	for lo < hi {
		mid := lo + (hi-lo)/2
		off := int64(oidTableOff) + int64(mid)*int64(hashSize)
		if _, err := f.ReadAt(entry, off); err != nil {
			return fmt.Errorf("%w: read idx OID entry: %w", ErrInvalidGitPack, err)
		}
		cmp := bytes.Compare(entry, wantOID)
		if cmp == 0 {
			return nil
		}
		if cmp < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return fmt.Errorf("%w: commit OID not present in pack index", ErrInvalidGitPack)
}

func (s *LRUObjectStore) stageReaderToTemp(r io.Reader, limit int64, h hash.Hash) (tmpRel string, size int64, err error) {
	if limit < 0 {
		return "", 0, ErrObjectTooLarge
	}
	tmpRel = path.Join("tmp", "obj-"+randomHex(12))
	f, err := s.root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, fmt.Errorf("create staged temp file: %w", err)
	}
	dst := io.Writer(f)
	if h != nil {
		dst = io.MultiWriter(f, h)
	}
	limited := io.LimitReader(r, limit+1)
	n, copyErr := io.Copy(dst, limited)
	closeErr := f.Close()
	if copyErr != nil {
		_ = s.root.Remove(tmpRel)
		return "", 0, fmt.Errorf("write staged object: %w", copyErr)
	}
	if closeErr != nil {
		_ = s.root.Remove(tmpRel)
		return "", 0, fmt.Errorf("close staged object: %w", closeErr)
	}
	if n > limit {
		_ = s.root.Remove(tmpRel)
		return "", 0, ErrObjectTooLarge
	}
	return tmpRel, n, nil
}

func (s *LRUObjectStore) stageFileToTemp(srcPath string, limit int64) (tmpRel string, size int64, err error) {
	f, err := os.Open(srcPath) //#nosec G304 -- srcPath is produced inside store-owned temp bare dir
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	return s.stageReaderToTemp(f, limit, nil)
}

func (s *LRUObjectStore) evictForLocked(incomingSize int64, replacingKey string) error {
	if incomingSize > s.maxBytes {
		return ErrObjectTooLarge
	}
	effectiveUsed := s.usedBytes
	if existing, ok := s.entries[replacingKey]; ok {
		effectiveUsed -= existing.Value.(*lruEntry).size
	}
	for effectiveUsed+incomingSize > s.maxBytes {
		tail := s.order.Back()
		if tail == nil {
			break
		}
		ent := tail.Value.(*lruEntry)
		if ent.mapKey == replacingKey {
			// Move replacingKey to front so we evict other entries first.
			s.order.MoveToFront(tail)
			if s.order.Len() == 1 {
				break
			}
			continue
		}
		effectiveUsed -= ent.size
		s.removeLocked(tail, true)
	}
	return nil
}

func (s *LRUObjectStore) recordLocked(mk string, relPaths []string, size int64) {
	if existing, ok := s.entries[mk]; ok {
		ent := existing.Value.(*lruEntry)
		s.usedBytes -= ent.size
		ent.relPaths = relPaths
		ent.size = size
		s.usedBytes += size
		s.order.MoveToFront(existing)
		return
	}
	ent := &lruEntry{
		mapKey:   mk,
		relPaths: relPaths,
		size:     size,
	}
	elem := s.order.PushFront(ent)
	s.entries[mk] = elem
	s.usedBytes += size
}

func (s *LRUObjectStore) removeLocked(elem *list.Element, countEviction bool) {
	ent := elem.Value.(*lruEntry)
	s.order.Remove(elem)
	delete(s.entries, ent.mapKey)
	s.usedBytes -= ent.size
	if s.usedBytes < 0 {
		s.usedBytes = 0
	}
	if countEviction {
		s.evictions++
	}
	for _, rel := range ent.relPaths {
		_ = s.root.Remove(rel)
	}
}

func cleanRootDir(root *os.Root, sub string) error {
	f, err := root.Open(sub)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	names, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		_ = root.RemoveAll(path.Join(sub, name))
	}
	return nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b)
}

// MaterializeReadOnly places an immutable (0444) reference to srcPath at dstPath, preferring a
// zero-copy hardlink and falling back to an atomic 0444 copy on cross-device or link errors.
func MaterializeReadOnly(srcPath, dstPath string) (linked bool, err error) {
	return materializeReadOnlyWithLinker(srcPath, dstPath, os.Link)
}

func materializeReadOnlyWithLinker(srcPath, dstPath string, linkFn func(oldname, newname string) error) (bool, error) {
	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o750); err != nil {
		return false, fmt.Errorf("create destination parent dir: %w", err)
	}
	_ = os.Remove(dstPath)

	if err := linkFn(srcPath, dstPath); err == nil {
		return true, nil
	}

	// Cross-device (EXDEV) or hardlink-unsupported filesystem: fall back to atomic 0444 copy.
	if err := copyFileReadOnlyAtomic(srcPath, dstPath); err != nil {
		return false, err
	}
	return false, nil
}

func copyFileReadOnlyAtomic(srcPath, dstPath string) error {
	src, err := os.Open(srcPath) //#nosec G304 -- srcPath is a validated cache path
	if err != nil {
		return fmt.Errorf("open cached source: %w", err)
	}
	defer func() { _ = src.Close() }()

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".stravin-cache-copy-*")
	if err != nil {
		return fmt.Errorf("create copy temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("copy cached object: %w", err)
	}
	if err := tmp.Chmod(cacheFilePerm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod copied object: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close copied object: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return fmt.Errorf("rename copied object: %w", err)
	}
	cleanup = false
	return nil
}
