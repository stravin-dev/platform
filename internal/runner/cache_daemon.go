package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	cacheHeaderTenant = "X-Stravin-Tenant"
	cacheHeaderRepo   = "X-Stravin-Repo"
	cacheDummyHost    = "http://stravin-cache.local"
	cacheSocketPerm   = 0o600
	maxJSONReqBytes   = 64 << 10
)

// CacheDaemonConfig configures the optional host-local Unix domain socket LRU cache daemon.
type CacheDaemonConfig struct {
	SocketPath string
	CacheDir   string
	MaxBytes   int64
	Logger     *slog.Logger
	HTTPClient *http.Client
}

// CacheDaemon serves content-addressed object and Git pack caching over a local Unix domain socket.
type CacheDaemon struct {
	socketPath string
	store      *LRUObjectStore
	srv        *http.Server
	listener   net.Listener
	httpClient *http.Client
	logger     *slog.Logger

	closeOnce sync.Once
	serveDone chan struct{}
}

// EnsureObjectRequest asks the cache daemon to fetch (coalesced via singleflight) and cache a blob.
type EnsureObjectRequest struct {
	TenantID  string `json:"tenant_id"`
	RepoScope string `json:"repo_scope,omitempty"`
	Digest    string `json:"digest"`
	SourceURL string `json:"source_url"`
	AuthToken string `json:"auth_token,omitempty"`
}

// EnsureObjectResponse reports the cached object location and whether the request hit or coalesced.
type EnsureObjectResponse struct {
	Meta         CacheObjectMeta `json:"meta"`
	Hit          bool            `json:"hit"`
	Coalesced    bool            `json:"coalesced"`
	UsedHardlink bool            `json:"used_hardlink,omitempty"`
}

// EnsureGitPackRequest asks the cache daemon to fetch (coalesced via singleflight) and cache a
// Git commit's repacked .pack/.idx pair isolated by tenant and repository scope.
type EnsureGitPackRequest struct {
	TenantID  string `json:"tenant_id"`
	RepoScope string `json:"repo_scope,omitempty"`
	CommitOID string `json:"commit_oid"`
	RefName   string `json:"ref_name,omitempty"`
	RepoURL   string `json:"repo_url"`
	AuthToken string `json:"auth_token,omitempty"`
}

// EnsureGitPackResponse reports the cached immutable .pack/.idx paths and cache hit/coalesce status.
type EnsureGitPackResponse struct {
	Pack      GitPackMeta `json:"pack"`
	Hit       bool        `json:"hit"`
	Coalesced bool        `json:"coalesced"`
}

// StartCacheDaemon starts the host-local LRU cache daemon listening on cfg.SocketPath.
func StartCacheDaemon(cfg CacheDaemonConfig) (*CacheDaemon, error) {
	sock := filepath.Clean(strings.TrimSpace(cfg.SocketPath))
	if sock == "" || sock == "." {
		return nil, errors.New("cache daemon socket path is required")
	}
	if strings.TrimSpace(cfg.CacheDir) == "" {
		return nil, errors.New("cache daemon directory is required")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * time.Minute}
	}

	store, err := NewLRUObjectStore(cfg.CacheDir, cfg.MaxBytes)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(sock), cacheDirPerm); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("create socket parent dir: %w", err)
	}
	if fi, statErr := os.Lstat(sock); statErr == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			_ = store.Close()
			return nil, fmt.Errorf("socket path %q exists and is not a unix socket", sock)
		}
		if rmErr := os.Remove(sock); rmErr != nil {
			_ = store.Close()
			return nil, fmt.Errorf("remove stale socket: %w", rmErr)
		}
	}

	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("listen unix %s: %w", sock, err)
	}
	if err := os.Chmod(sock, cacheSocketPerm); err != nil {
		_ = ln.Close()
		_ = os.Remove(sock)
		_ = store.Close()
		return nil, fmt.Errorf("chmod unix socket: %w", err)
	}

	d := &CacheDaemon{
		socketPath: sock,
		store:      store,
		listener:   ln,
		httpClient: httpClient,
		logger:     cfg.Logger,
		serveDone:  make(chan struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", d.handleHealth)
	mux.HandleFunc("PUT /v1/objects/{digest}", d.handlePutObject)
	mux.HandleFunc("GET /v1/objects/{digest}", d.handleGetObject)
	mux.HandleFunc("POST /v1/objects/ensure", d.handleEnsureObject)
	mux.HandleFunc("POST /v1/git/ensure", d.handleEnsureGitPack)

	d.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		defer close(d.serveDone)
		if serveErr := d.srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			d.logger.Warn("cache daemon server stopped unexpectedly", "err", serveErr)
		}
	}()

	return d, nil
}

// SocketPath returns the Unix domain socket path the daemon is listening on.
func (d *CacheDaemon) SocketPath() string { return d.socketPath }

// Stats returns live cache store statistics.
func (d *CacheDaemon) Stats() CacheStats { return d.store.Stats() }

// Shutdown gracefully stops the HTTP server, closes the store, and removes the Unix socket file.
func (d *CacheDaemon) Shutdown(ctx context.Context) error {
	var shutdownErr error
	d.closeOnce.Do(func() {
		shutdownErr = d.srv.Shutdown(ctx)
		<-d.serveDone
		_ = os.Remove(d.socketPath)
		if err := d.store.Close(); err != nil && shutdownErr == nil {
			shutdownErr = err
		}
	})
	return shutdownErr
}

// Close shuts down the daemon with a default 5-second timeout.
func (d *CacheDaemon) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.Shutdown(ctx)
}

func (d *CacheDaemon) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, d.store.Stats())
}

func (d *CacheDaemon) handlePutObject(w http.ResponseWriter, r *http.Request) {
	key := CacheKey{
		TenantID:  strings.TrimSpace(r.Header.Get(cacheHeaderTenant)),
		RepoScope: strings.TrimSpace(r.Header.Get(cacheHeaderRepo)),
		Digest:    r.PathValue("digest"),
	}
	if err := key.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	meta, err := d.store.PutObject(key, r.Body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, meta)
}

func (d *CacheDaemon) handleGetObject(w http.ResponseWriter, r *http.Request) {
	key := CacheKey{
		TenantID:  strings.TrimSpace(r.Header.Get(cacheHeaderTenant)),
		RepoScope: strings.TrimSpace(r.Header.Get(cacheHeaderRepo)),
		Digest:    r.PathValue("digest"),
	}
	if err := key.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("meta") == "1" {
		meta, ok := d.store.GetObject(key)
		if !ok {
			http.Error(w, ErrCacheMiss.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, meta)
		return
	}

	f, _, err := d.store.OpenObject(key)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (d *CacheDaemon) handleEnsureObject(w http.ResponseWriter, r *http.Request) {
	var req EnsureObjectRequest
	if err := decodeJSONLimited(r.Body, &req); err != nil {
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	key := CacheKey{
		TenantID:  strings.TrimSpace(req.TenantID),
		RepoScope: strings.TrimSpace(req.RepoScope),
		Digest:    strings.TrimSpace(req.Digest),
	}
	if err := key.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateHTTPURL(req.SourceURL); err != nil {
		http.Error(w, "invalid source_url: "+err.Error(), http.StatusBadRequest)
		return
	}

	meta, hit, coalesced, err := d.store.EnsureObject(r.Context(), key, func(ctx context.Context) (io.ReadCloser, error) {
		upReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.SourceURL, nil)
		if err != nil {
			return nil, err
		}
		if req.AuthToken != "" {
			upReq.Header.Set("Authorization", "Bearer "+req.AuthToken)
		}
		resp, err := d.httpClient.Do(upReq) //#nosec G704 -- source_url is validated HTTP(S) from local owner-only UDS client
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 400 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			_ = resp.Body.Close()
			return nil, fmt.Errorf("upstream fetch returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return resp.Body, nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, EnsureObjectResponse{
		Meta:      meta,
		Hit:       hit,
		Coalesced: coalesced,
	})
}

func (d *CacheDaemon) handleEnsureGitPack(w http.ResponseWriter, r *http.Request) {
	var req EnsureGitPackRequest
	if err := decodeJSONLimited(r.Body, &req); err != nil {
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	key := CacheKey{
		TenantID:  strings.TrimSpace(req.TenantID),
		RepoScope: strings.TrimSpace(req.RepoScope),
		Digest:    strings.TrimSpace(req.CommitOID),
	}
	if err := key.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateHTTPURL(req.RepoURL); err != nil {
		http.Error(w, "invalid repo_url: "+err.Error(), http.StatusBadRequest)
		return
	}
	refName := strings.TrimSpace(req.RefName)
	if strings.HasPrefix(refName, "-") || strings.ContainsAny(refName, "\x00\r\n") {
		http.Error(w, "invalid ref_name", http.StatusBadRequest)
		return
	}

	pack, hit, coalesced, err := d.store.EnsureGitPack(r.Context(), key, func(ctx context.Context, bareDir string) error {
		_, err := fetchCommitIntoGitDir(ctx, bareDir, req.RepoURL, req.AuthToken, refName, req.CommitOID)
		return err
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, EnsureGitPackResponse{
		Pack:      pack,
		Hit:       hit,
		Coalesced: coalesced,
	})
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http or https URL with a host")
	}
	return nil
}

func decodeJSONLimited(r io.Reader, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r, maxJSONReqBytes))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCacheKey), errors.Is(err, ErrDigestMismatch):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrCacheMiss):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrObjectTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

// CacheClient communicates with a host-local CacheDaemon over its Unix domain socket.
type CacheClient struct {
	socketPath string
	httpClient *http.Client
}

// NewCacheClient creates a client connected to the CacheDaemon listening at socketPath.
func NewCacheClient(socketPath string) *CacheClient {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		MaxIdleConns:    32,
		IdleConnTimeout: 30 * time.Second,
	}
	return &CacheClient{
		socketPath: socketPath,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   2 * time.Minute,
		},
	}
}

// Health queries the cache daemon's live operational statistics.
func (c *CacheClient) Health(ctx context.Context) (CacheStats, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cacheDummyHost+"/v1/health", nil)
	if err != nil {
		return CacheStats{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return CacheStats{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return CacheStats{}, readHTTPError(resp)
	}
	var stats CacheStats
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		return CacheStats{}, err
	}
	return stats, nil
}

// PutObject uploads a content-addressed blob into the tenant-scoped cache.
func (c *CacheClient) PutObject(ctx context.Context, key CacheKey, r io.Reader) (CacheObjectMeta, error) {
	if err := key.Validate(); err != nil {
		return CacheObjectMeta{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, cacheDummyHost+"/v1/objects/"+key.Digest, r)
	if err != nil {
		return CacheObjectMeta{}, err
	}
	req.Header.Set(cacheHeaderTenant, key.TenantID)
	req.Header.Set(cacheHeaderRepo, key.RepoScope)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return CacheObjectMeta{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return CacheObjectMeta{}, readHTTPError(resp)
	}
	var meta CacheObjectMeta
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return CacheObjectMeta{}, err
	}
	return meta, nil
}

// GetObject streams a cached object's bytes from the daemon. The caller must close the returned reader.
func (c *CacheClient) GetObject(ctx context.Context, key CacheKey) (io.ReadCloser, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cacheDummyHost+"/v1/objects/"+key.Digest, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(cacheHeaderTenant, key.TenantID)
	req.Header.Set(cacheHeaderRepo, key.RepoScope)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		return nil, readHTTPError(resp)
	}
	return resp.Body, nil
}

// GetObjectMeta retrieves a cached object's metadata and local read-only path.
func (c *CacheClient) GetObjectMeta(ctx context.Context, key CacheKey) (CacheObjectMeta, error) {
	if err := key.Validate(); err != nil {
		return CacheObjectMeta{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cacheDummyHost+"/v1/objects/"+key.Digest+"?meta=1", nil)
	if err != nil {
		return CacheObjectMeta{}, err
	}
	req.Header.Set(cacheHeaderTenant, key.TenantID)
	req.Header.Set(cacheHeaderRepo, key.RepoScope)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return CacheObjectMeta{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return CacheObjectMeta{}, readHTTPError(resp)
	}
	var meta CacheObjectMeta
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return CacheObjectMeta{}, err
	}
	return meta, nil
}

// MaterializeObject places a cached object into dstPath as an immutable 0444 hardlink (or atomic
// 0444 copy fallback if cross-device or across a filesystem boundary).
func (c *CacheClient) MaterializeObject(ctx context.Context, key CacheKey, dstPath string) (bool, error) {
	meta, err := c.GetObjectMeta(ctx, key)
	if err != nil {
		return false, err
	}
	linked, err := MaterializeReadOnly(meta.Path, dstPath)
	if err == nil {
		return linked, nil
	}
	// If cached file is unreachable on client filesystem, stream over UDS and write 0444 atomically.
	rc, getErr := c.GetObject(ctx, key)
	if getErr != nil {
		return false, err
	}
	defer func() { _ = rc.Close() }()
	if err := writeReaderReadOnlyAtomic(rc, dstPath); err != nil {
		return false, err
	}
	return false, nil
}

// EnsureObject ensures key is cached (coalesced via singleflight on miss) and optionally materializes
// it read-only to dstPath when dstPath is non-empty.
func (c *CacheClient) EnsureObject(ctx context.Context, key CacheKey, sourceURL, authToken, dstPath string) (EnsureObjectResponse, error) {
	if err := key.Validate(); err != nil {
		return EnsureObjectResponse{}, err
	}
	var out EnsureObjectResponse
	err := c.postJSON(ctx, "/v1/objects/ensure", EnsureObjectRequest{
		TenantID:  key.TenantID,
		RepoScope: key.RepoScope,
		Digest:    key.Digest,
		SourceURL: sourceURL,
		AuthToken: authToken,
	}, &out)
	if err != nil {
		return EnsureObjectResponse{}, err
	}
	if strings.TrimSpace(dstPath) != "" {
		linked, matErr := MaterializeReadOnly(out.Meta.Path, dstPath)
		if matErr != nil {
			rc, getErr := c.GetObject(ctx, key)
			if getErr != nil {
				return EnsureObjectResponse{}, matErr
			}
			defer func() { _ = rc.Close() }()
			if wErr := writeReaderReadOnlyAtomic(rc, dstPath); wErr != nil {
				return EnsureObjectResponse{}, wErr
			}
		} else {
			out.UsedHardlink = linked
		}
	}
	return out, nil
}

// EnsureGitPack ensures a Git commit's repacked .pack/.idx pair is cached in the daemon.
func (c *CacheClient) EnsureGitPack(ctx context.Context, req EnsureGitPackRequest) (EnsureGitPackResponse, error) {
	var out EnsureGitPackResponse
	if err := c.postJSON(ctx, "/v1/git/ensure", req, &out); err != nil {
		return EnsureGitPackResponse{}, err
	}
	return out, nil
}

// CheckoutCommit initializes workspaceDir, materializes the cached immutable .pack/.idx pair via
// read-only hardlinks (or 0444 copy fallback), and checks out commitOID in detached HEAD mode.
func (c *CacheClient) CheckoutCommit(
	ctx context.Context,
	workspaceDir, tenantID, repoScope, repoURL, authToken, refName, commitOID string,
	onLog func(line string),
) error {
	commitOID = strings.TrimSpace(commitOID)
	if !IsValidHexDigest(commitOID) {
		return fmt.Errorf("cached checkout requires valid commit OID, got %q", commitOID)
	}
	res, err := c.EnsureGitPack(ctx, EnsureGitPackRequest{
		TenantID:  tenantID,
		RepoScope: repoScope,
		CommitOID: commitOID,
		RefName:   strings.TrimSpace(refName),
		RepoURL:   repoURL,
		AuthToken: authToken,
	})
	if err != nil {
		return err
	}
	if onLog != nil {
		mode := "miss"
		if res.Hit {
			mode = "hit"
		} else if res.Coalesced {
			mode = "coalesced"
		}
		onLog(fmt.Sprintf("Checking out %s via local cache (%s)", commitOID, mode))
	}

	if err := runGitCmd(ctx, workspaceDir, "init", "-q"); err != nil {
		return fmt.Errorf("git init: %w", err)
	}
	packDir := filepath.Join(workspaceDir, ".git", "objects", "pack")
	packDst := filepath.Join(packDir, "pack-"+commitOID+".pack")
	idxDst := filepath.Join(packDir, "pack-"+commitOID+".idx")

	if _, err := MaterializeReadOnly(res.Pack.PackPath, packDst); err != nil {
		return fmt.Errorf("materialize git pack: %w", err)
	}
	if _, err := MaterializeReadOnly(res.Pack.IdxPath, idxDst); err != nil {
		return fmt.Errorf("materialize git idx: %w", err)
	}
	if err := runGitCmd(ctx, workspaceDir, "checkout", "-q", "--detach", commitOID); err != nil {
		return fmt.Errorf("git checkout %s: %w", commitOID, err)
	}
	return nil
}

func (c *CacheClient) postJSON(ctx context.Context, endpoint string, payload, dst any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cacheDummyHost+endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return readHTTPError(resp)
	}
	if dst != nil {
		if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
			return err
		}
	}
	return nil
}

func readHTTPError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(string(body))
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s", ErrCacheMiss, msg)
	}
	return fmt.Errorf("cache daemon returned %d: %s", resp.StatusCode, msg)
}

func writeReaderReadOnlyAtomic(r io.Reader, dstPath string) error {
	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dstDir, ".stravin-cache-stream-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(cacheFilePerm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
