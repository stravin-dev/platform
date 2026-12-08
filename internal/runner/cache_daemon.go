package runner

import (
	"bytes"
	"context"
	"encoding/binary"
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
	cacheHeaderTenant  = "X-Stravin-Tenant"
	cacheHeaderRepo    = "X-Stravin-Repo"
	cacheHeaderLeaseID = "X-Stravin-Lease-ID"
	cacheDummyHost     = "http://stravin-cache.local"
	cacheSocketPerm    = 0o600
	maxJSONReqBytes    = 64 << 10
	inflightLeaseTTL   = 2 * time.Minute
)

// CacheDaemonConfig configures the optional host-local Unix domain socket LRU cache daemon.
type CacheDaemonConfig struct {
	SocketPath string
	CacheDir   string
	MaxBytes   int64
	Logger     *slog.Logger
}

type inflightFlight struct {
	leaseID   string
	done      chan struct{}
	succeeded bool
	timer     *time.Timer
}

// CacheDaemon serves content-addressed object and Git pack caching over a local Unix domain socket.
// By design, the daemon performs zero outbound network requests and spawns zero subprocesses; it
// coordinates singleflight leader election across parallel jobs and manages immutable 0444 files
// inside os.OpenRoot(CacheDir).
type CacheDaemon struct {
	socketPath string
	store      *LRUObjectStore
	srv        *http.Server
	listener   net.Listener
	logger     *slog.Logger

	flightMu     sync.Mutex
	flights      map[string]*inflightFlight
	shuttingDown bool

	closeOnce sync.Once
	serveDone chan struct{}
}

// EnsureObjectResponse reports the cached object location and whether the request hit or coalesced.
type EnsureObjectResponse struct {
	Meta         CacheObjectMeta `json:"meta"`
	Hit          bool            `json:"hit"`
	Coalesced    bool            `json:"coalesced"`
	UsedHardlink bool            `json:"used_hardlink,omitempty"`
}

// EnsureGitPackRequest asks CacheClient to ensure a Git commit's repacked .pack/.idx pair is cached.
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

type acquireRequest struct {
	TenantID  string `json:"tenant_id"`
	RepoScope string `json:"repo_scope,omitempty"`
	Digest    string `json:"digest"`
}

type acquireObjectResponse struct {
	Status  string           `json:"status"` // "hit", "coalesced", or "miss"
	LeaseID string           `json:"lease_id,omitempty"`
	Meta    *CacheObjectMeta `json:"meta,omitempty"`
}

type acquireGitResponse struct {
	Status  string       `json:"status"` // "hit", "coalesced", or "miss"
	LeaseID string       `json:"lease_id,omitempty"`
	Pack    *GitPackMeta `json:"pack,omitempty"`
}

type abortInflightRequest struct {
	Kind      string `json:"kind"` // "obj" or "pack"
	TenantID  string `json:"tenant_id"`
	RepoScope string `json:"repo_scope,omitempty"`
	Digest    string `json:"digest"`
	LeaseID   string `json:"lease_id"`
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
		logger:     cfg.Logger,
		flights:    make(map[string]*inflightFlight),
		serveDone:  make(chan struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", d.handleHealth)
	mux.HandleFunc("PUT /v1/objects/{digest}", d.handlePutObject)
	mux.HandleFunc("GET /v1/objects/{digest}", d.handleGetObject)
	mux.HandleFunc("POST /v1/objects/acquire", d.handleAcquireObject)
	mux.HandleFunc("PUT /v1/git/{digest}", d.handlePutGitPack)
	mux.HandleFunc("POST /v1/git/acquire", d.handleAcquireGitPack)
	mux.HandleFunc("POST /v1/inflight/abort", d.handleAbortInflight)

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

// Shutdown gracefully stops the HTTP server, releases in-flight waiters, closes the store,
// and removes the Unix socket file.
func (d *CacheDaemon) Shutdown(ctx context.Context) error {
	var shutdownErr error
	d.closeOnce.Do(func() {
		d.abortAllFlights()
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

func (d *CacheDaemon) abortAllFlights() {
	d.flightMu.Lock()
	defer d.flightMu.Unlock()
	d.shuttingDown = true
	for mk, f := range d.flights {
		if f.timer != nil {
			f.timer.Stop()
		}
		delete(d.flights, mk)
		close(f.done)
	}
}

func (d *CacheDaemon) acquireSlot(mk string) (leaderLease string, waitFlight *inflightFlight, shuttingDown bool) {
	d.flightMu.Lock()
	defer d.flightMu.Unlock()
	if d.shuttingDown {
		return "", nil, true
	}
	if existing, ok := d.flights[mk]; ok {
		return "", existing, false
	}
	leaseID := randomHex(12)
	f := &inflightFlight{
		leaseID: leaseID,
		done:    make(chan struct{}),
	}
	f.timer = time.AfterFunc(inflightLeaseTTL, func() {
		d.finishSlot(mk, leaseID, false)
	})
	d.flights[mk] = f
	return leaseID, nil, false
}

func (d *CacheDaemon) finishSlot(mk, leaseID string, succeeded bool) {
	d.flightMu.Lock()
	defer d.flightMu.Unlock()
	f, ok := d.flights[mk]
	if !ok {
		return
	}
	if leaseID != "" && f.leaseID != leaseID {
		return
	}
	if f.timer != nil {
		f.timer.Stop()
	}
	f.succeeded = succeeded
	delete(d.flights, mk)
	close(f.done)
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
	d.finishSlot(key.mapKey("obj"), strings.TrimSpace(r.Header.Get(cacheHeaderLeaseID)), true)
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

func (d *CacheDaemon) handleAcquireObject(w http.ResponseWriter, r *http.Request) {
	var req acquireRequest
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

	mk := key.mapKey("obj")
	for {
		if meta, ok := d.store.GetObject(key); ok {
			writeJSON(w, acquireObjectResponse{Status: "hit", Meta: &meta})
			return
		}
		leaseID, waitFlight, shuttingDown := d.acquireSlot(mk)
		if shuttingDown {
			http.Error(w, "cache daemon shutting down", http.StatusServiceUnavailable)
			return
		}
		if waitFlight == nil {
			// Re-check once after winning leader slot in case another writer just finished.
			if meta, ok := d.store.GetObject(key); ok {
				d.finishSlot(mk, leaseID, true)
				writeJSON(w, acquireObjectResponse{Status: "hit", Meta: &meta})
				return
			}
			writeJSON(w, acquireObjectResponse{Status: "miss", LeaseID: leaseID})
			return
		}
		select {
		case <-r.Context().Done():
			http.Error(w, "request cancelled", http.StatusRequestTimeout)
			return
		case <-waitFlight.done:
			if waitFlight.succeeded {
				if meta, ok := d.store.GetObject(key); ok {
					d.store.RecordCoalesced()
					writeJSON(w, acquireObjectResponse{Status: "coalesced", Meta: &meta})
					return
				}
			}
		}
	}
}

func (d *CacheDaemon) handlePutGitPack(w http.ResponseWriter, r *http.Request) {
	key := CacheKey{
		TenantID:  strings.TrimSpace(r.Header.Get(cacheHeaderTenant)),
		RepoScope: strings.TrimSpace(r.Header.Get(cacheHeaderRepo)),
		Digest:    r.PathValue("digest"),
	}
	if err := key.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var packLen uint64
	if err := binary.Read(r.Body, binary.BigEndian, &packLen); err != nil {
		http.Error(w, "invalid pack length header", http.StatusBadRequest)
		return
	}
	if packLen > uint64(d.store.maxBytes) {
		http.Error(w, ErrObjectTooLarge.Error(), http.StatusRequestEntityTooLarge)
		return
	}

	// Read pack frame into a bounded reader, then read idx length + idx frame.
	packFrame := io.LimitReader(r.Body, int64(packLen))
	// Stage pack first using a helper reader so idx header is read right after pack completes.
	var idxLen uint64
	idxReader := &deferredFrameReader{
		src: r.Body,
		initFn: func(src io.Reader) (io.Reader, error) {
			if err := binary.Read(src, binary.BigEndian, &idxLen); err != nil {
				return nil, fmt.Errorf("invalid idx length header: %w", err)
			}
			if idxLen > uint64(d.store.maxBytes) {
				return nil, ErrObjectTooLarge
			}
			return io.LimitReader(src, int64(idxLen)), nil
		},
	}

	pack, err := d.store.PutGitPack(key, packFrame, idxReader)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	d.finishSlot(key.mapKey("pack"), strings.TrimSpace(r.Header.Get(cacheHeaderLeaseID)), true)
	writeJSON(w, pack)
}

type deferredFrameReader struct {
	src    io.Reader
	initFn func(io.Reader) (io.Reader, error)
	inner  io.Reader
}

func (d *deferredFrameReader) Read(p []byte) (int, error) {
	if d.inner == nil {
		r, err := d.initFn(d.src)
		if err != nil {
			return 0, err
		}
		d.inner = r
	}
	return d.inner.Read(p)
}

func (d *CacheDaemon) handleAcquireGitPack(w http.ResponseWriter, r *http.Request) {
	var req acquireRequest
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

	mk := key.mapKey("pack")
	for {
		if pack, ok := d.store.GetGitPack(key); ok {
			writeJSON(w, acquireGitResponse{Status: "hit", Pack: &pack})
			return
		}
		leaseID, waitFlight, shuttingDown := d.acquireSlot(mk)
		if shuttingDown {
			http.Error(w, "cache daemon shutting down", http.StatusServiceUnavailable)
			return
		}
		if waitFlight == nil {
			if pack, ok := d.store.GetGitPack(key); ok {
				d.finishSlot(mk, leaseID, true)
				writeJSON(w, acquireGitResponse{Status: "hit", Pack: &pack})
				return
			}
			writeJSON(w, acquireGitResponse{Status: "miss", LeaseID: leaseID})
			return
		}
		select {
		case <-r.Context().Done():
			http.Error(w, "request cancelled", http.StatusRequestTimeout)
			return
		case <-waitFlight.done:
			if waitFlight.succeeded {
				if pack, ok := d.store.GetGitPack(key); ok {
					d.store.RecordCoalesced()
					writeJSON(w, acquireGitResponse{Status: "coalesced", Pack: &pack})
					return
				}
			}
		}
	}
}

func (d *CacheDaemon) handleAbortInflight(w http.ResponseWriter, r *http.Request) {
	var req abortInflightRequest
	if err := decodeJSONLimited(r.Body, &req); err != nil {
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Kind != "obj" && req.Kind != "pack" {
		http.Error(w, "invalid kind", http.StatusBadRequest)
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
	d.finishSlot(key.mapKey(req.Kind), strings.TrimSpace(req.LeaseID), false)
	w.WriteHeader(http.StatusNoContent)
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
	case errors.Is(err, ErrInvalidCacheKey), errors.Is(err, ErrDigestMismatch), errors.Is(err, ErrInvalidGitPack):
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
	socketPath     string
	httpClient     *http.Client
	upstreamClient *http.Client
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
		upstreamClient: &http.Client{
			Timeout: 2 * time.Minute,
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
	return c.putObjectWithLease(ctx, key, r, "")
}

func (c *CacheClient) putObjectWithLease(ctx context.Context, key CacheKey, r io.Reader, leaseID string) (CacheObjectMeta, error) {
	if err := key.Validate(); err != nil {
		return CacheObjectMeta{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, cacheDummyHost+"/v1/objects/"+key.Digest, r)
	if err != nil {
		return CacheObjectMeta{}, err
	}
	req.Header.Set(cacheHeaderTenant, key.TenantID)
	req.Header.Set(cacheHeaderRepo, key.RepoScope)
	if leaseID != "" {
		req.Header.Set(cacheHeaderLeaseID, leaseID)
	}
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

// EnsureObject coordinates singleflight leader election with the daemon: only the first caller on
// a miss fetches sourceURL and uploads the blob; concurrent callers block until it lands and then
// materialize read-only hardlinks into their sandboxes.
func (c *CacheClient) EnsureObject(ctx context.Context, key CacheKey, sourceURL, authToken, dstPath string) (EnsureObjectResponse, error) {
	if err := key.Validate(); err != nil {
		return EnsureObjectResponse{}, err
	}
	if err := validateHTTPURL(sourceURL); err != nil {
		return EnsureObjectResponse{}, fmt.Errorf("invalid source_url: %w", err)
	}

	var acq acquireObjectResponse
	if err := c.postJSON(ctx, "/v1/objects/acquire", acquireRequest(key), &acq); err != nil {
		return EnsureObjectResponse{}, err
	}

	var out EnsureObjectResponse
	switch acq.Status {
	case "hit":
		out = EnsureObjectResponse{Meta: *acq.Meta, Hit: true}
	case "coalesced":
		out = EnsureObjectResponse{Meta: *acq.Meta, Coalesced: true}
	case "miss":
		meta, err := c.fetchAndUploadObject(ctx, key, sourceURL, authToken, acq.LeaseID)
		if err != nil {
			c.abortInflight(key, "obj", acq.LeaseID)
			return EnsureObjectResponse{}, err
		}
		out = EnsureObjectResponse{Meta: meta}
	default:
		return EnsureObjectResponse{}, fmt.Errorf("unexpected acquire status %q", acq.Status)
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

func (c *CacheClient) fetchAndUploadObject(ctx context.Context, key CacheKey, sourceURL, authToken, leaseID string) (CacheObjectMeta, error) {
	upReq, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return CacheObjectMeta{}, err
	}
	if authToken != "" {
		upReq.Header.Set("Authorization", "Bearer "+authToken)
	}
	resp, err := c.upstreamClient.Do(upReq) //#nosec G704 -- runner-side fetch from validated HTTP(S) source URL
	if err != nil {
		return CacheObjectMeta{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return CacheObjectMeta{}, fmt.Errorf("upstream fetch returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return c.putObjectWithLease(ctx, key, resp.Body, leaseID)
}

// EnsureGitPack coordinates singleflight leader election with the daemon for a Git commit's
// repacked .pack/.idx pair: only the first caller on a miss fetches from repoURL and uploads the
// packfile pair; concurrent callers coalesce on the daemon until ready.
func (c *CacheClient) EnsureGitPack(ctx context.Context, req EnsureGitPackRequest) (EnsureGitPackResponse, error) {
	key := CacheKey{
		TenantID:  strings.TrimSpace(req.TenantID),
		RepoScope: strings.TrimSpace(req.RepoScope),
		Digest:    strings.TrimSpace(req.CommitOID),
	}
	if err := key.Validate(); err != nil {
		return EnsureGitPackResponse{}, err
	}
	if err := validateHTTPURL(req.RepoURL); err != nil {
		return EnsureGitPackResponse{}, fmt.Errorf("invalid repo_url: %w", err)
	}

	var acq acquireGitResponse
	if err := c.postJSON(ctx, "/v1/git/acquire", acquireRequest(key), &acq); err != nil {
		return EnsureGitPackResponse{}, err
	}

	switch acq.Status {
	case "hit":
		return EnsureGitPackResponse{Pack: *acq.Pack, Hit: true}, nil
	case "coalesced":
		return EnsureGitPackResponse{Pack: *acq.Pack, Coalesced: true}, nil
	case "miss":
		pack, err := c.fetchAndUploadGitPack(ctx, key, req.RepoURL, req.AuthToken, req.RefName, acq.LeaseID)
		if err != nil {
			c.abortInflight(key, "pack", acq.LeaseID)
			return EnsureGitPackResponse{}, err
		}
		return EnsureGitPackResponse{Pack: pack}, nil
	default:
		return EnsureGitPackResponse{}, fmt.Errorf("unexpected acquire status %q", acq.Status)
	}
}

func (c *CacheClient) fetchAndUploadGitPack(ctx context.Context, key CacheKey, repoURL, authToken, refName, leaseID string) (GitPackMeta, error) {
	bareDir, err := os.MkdirTemp("", "stravin-cache-bare-*")
	if err != nil {
		return GitPackMeta{}, fmt.Errorf("create temp bare dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(bareDir) }()

	if err := runGitCmd(ctx, bareDir, "init", "--bare", "-q"); err != nil {
		return GitPackMeta{}, fmt.Errorf("git init --bare: %w", err)
	}
	if _, err := fetchCommitIntoGitDir(ctx, bareDir, repoURL, authToken, refName, key.Digest); err != nil {
		return GitPackMeta{}, err
	}
	if err := runGitCmd(ctx, bareDir, "update-ref", "refs/cache/head", "FETCH_HEAD"); err != nil {
		return GitPackMeta{}, fmt.Errorf("git update-ref: %w", err)
	}
	if err := runGitCmd(ctx, bareDir, "repack", "-adq"); err != nil {
		return GitPackMeta{}, fmt.Errorf("git repack: %w", err)
	}

	packPath, idxPath, err := findSinglePackPair(filepath.Join(bareDir, "objects", "pack"))
	if err != nil {
		return GitPackMeta{}, err
	}

	packFile, err := os.Open(packPath) //#nosec G304 -- packPath created inside runner-owned temp bare dir
	if err != nil {
		return GitPackMeta{}, err
	}
	defer func() { _ = packFile.Close() }()
	packInfo, err := packFile.Stat()
	if err != nil {
		return GitPackMeta{}, err
	}

	idxFile, err := os.Open(idxPath) //#nosec G304 -- idxPath created inside runner-owned temp bare dir
	if err != nil {
		return GitPackMeta{}, err
	}
	defer func() { _ = idxFile.Close() }()
	idxInfo, err := idxFile.Stat()
	if err != nil {
		return GitPackMeta{}, err
	}

	var packHdr, idxHdr [8]byte
	binary.BigEndian.PutUint64(packHdr[:], uint64(packInfo.Size()))
	binary.BigEndian.PutUint64(idxHdr[:], uint64(idxInfo.Size()))

	body := io.MultiReader(
		bytes.NewReader(packHdr[:]),
		packFile,
		bytes.NewReader(idxHdr[:]),
		idxFile,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, cacheDummyHost+"/v1/git/"+key.Digest, body)
	if err != nil {
		return GitPackMeta{}, err
	}
	req.Header.Set(cacheHeaderTenant, key.TenantID)
	req.Header.Set(cacheHeaderRepo, key.RepoScope)
	if leaseID != "" {
		req.Header.Set(cacheHeaderLeaseID, leaseID)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return GitPackMeta{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return GitPackMeta{}, readHTTPError(resp)
	}
	var pack GitPackMeta
	if err := json.NewDecoder(resp.Body).Decode(&pack); err != nil {
		return GitPackMeta{}, err
	}
	return pack, nil
}

func (c *CacheClient) abortInflight(key CacheKey, kind, leaseID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = c.postJSON(ctx, "/v1/inflight/abort", abortInflightRequest{
		Kind:      kind,
		TenantID:  key.TenantID,
		RepoScope: key.RepoScope,
		Digest:    key.Digest,
		LeaseID:   leaseID,
	}, nil)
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
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return readHTTPError(resp)
	}
	if dst != nil && resp.StatusCode == http.StatusOK {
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
