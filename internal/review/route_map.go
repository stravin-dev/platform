package review

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultValkeyRouteKeyPrefix matches stravin-dev/core/internal/edge/route_map.go:
	// route:repo:{full_path}.
	DefaultValkeyRouteKeyPrefix = "route:repo:"

	defaultRouteValkeyDialTimeout = 200 * time.Millisecond
	defaultRouteValkeyOpTimeout   = 100 * time.Millisecond
	defaultRouteValkeyPoolSize    = 16
)

// RouteMapEntry matches stravin-core's ValkeyRouteResolver JSON payload format.
type RouteMapEntry struct {
	RootTenantID  string `json:"root_tenant_id"`
	RepoID        string `json:"repo_id"`
	CanonicalPath string `json:"canonical_path,omitempty"`
}

// RouteMapPublisher publishes and removes repository route map entries consumed by stravin-edge.
type RouteMapPublisher interface {
	PublishRepoRoute(ctx context.Context, fullPath, rootTenantID, repoID string) error
	DeleteRepoRoute(ctx context.Context, fullPath string) error
}

// ValkeyRouteKey returns the canonical Valkey key read by stravin-edge.
func ValkeyRouteKey(fullPath string) string {
	cleaned := strings.Trim(strings.ToLower(strings.TrimSpace(fullPath)), "/")
	return DefaultValkeyRouteKeyPrefix + cleaned
}

// ValkeyRouteMapConfig configures a pooled RESP2 ValkeyRouteMapPublisher.
type ValkeyRouteMapConfig struct {
	Addr         string
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	PoolSize     int
}

// ValkeyRouteMapPublisher writes route:repo:{full_path} entries to Valkey over RESP2
// using a pooled TCP connection with zero external dependencies.
type ValkeyRouteMapPublisher struct {
	addr         string
	dialTimeout  time.Duration
	readTimeout  time.Duration
	writeTimeout time.Duration

	mu     sync.Mutex
	closed bool
	pool   chan net.Conn
}

var _ RouteMapPublisher = (*ValkeyRouteMapPublisher)(nil)

// NewValkeyRouteMapPublisher constructs a ValkeyRouteMapPublisher.
func NewValkeyRouteMapPublisher(cfg ValkeyRouteMapConfig) (*ValkeyRouteMapPublisher, error) {
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		return nil, fmt.Errorf("%w: valkey address is required", ErrInvalidArgument)
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultRouteValkeyDialTimeout
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = defaultRouteValkeyOpTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultRouteValkeyOpTimeout
	}
	if cfg.PoolSize <= 0 {
		cfg.PoolSize = defaultRouteValkeyPoolSize
	}
	return &ValkeyRouteMapPublisher{
		addr:         addr,
		dialTimeout:  cfg.DialTimeout,
		readTimeout:  cfg.ReadTimeout,
		writeTimeout: cfg.WriteTimeout,
		pool:         make(chan net.Conn, cfg.PoolSize),
	}, nil
}

// Close closes all idle pooled TCP connections.
func (p *ValkeyRouteMapPublisher) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	close(p.pool)
	p.mu.Unlock()

	var errs []error
	for conn := range p.pool {
		if err := conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// PublishRepoRoute writes SET route:repo:{full_path} {"root_tenant_id":"...","repo_id":"...","canonical_path":"..."}.
func (p *ValkeyRouteMapPublisher) PublishRepoRoute(ctx context.Context, fullPath, rootTenantID, repoID string) error {
	cleaned := strings.Trim(strings.ToLower(strings.TrimSpace(fullPath)), "/")
	rootTenantID = strings.TrimSpace(rootTenantID)
	repoID = strings.TrimSpace(repoID)
	if cleaned == "" || rootTenantID == "" || repoID == "" {
		return fmt.Errorf("%w: full_path, root_tenant_id, and repo_id are required", ErrInvalidArgument)
	}
	raw, err := json.Marshal(RouteMapEntry{
		RootTenantID:  rootTenantID,
		RepoID:        repoID,
		CanonicalPath: cleaned,
	})
	if err != nil {
		return fmt.Errorf("marshal route map entry: %w", err)
	}
	return p.execCommand(ctx, "SET", ValkeyRouteKey(cleaned), string(raw))
}

// DeleteRepoRoute writes DEL route:repo:{full_path}.
func (p *ValkeyRouteMapPublisher) DeleteRepoRoute(ctx context.Context, fullPath string) error {
	cleaned := strings.Trim(strings.ToLower(strings.TrimSpace(fullPath)), "/")
	if cleaned == "" {
		return nil
	}
	return p.execCommand(ctx, "DEL", ValkeyRouteKey(cleaned))
}

func (p *ValkeyRouteMapPublisher) execCommand(ctx context.Context, args ...string) error {
	for attempt := range 2 {
		conn, fromPool, err := p.acquireConn(ctx)
		if err != nil {
			return err
		}
		_, err = p.roundTrip(ctx, conn, args...)
		if err == nil {
			p.releaseConn(conn)
			return nil
		}
		_ = conn.Close()
		if !fromPool || attempt == 1 || ctx.Err() != nil {
			return err
		}
	}
	return errors.New("review: valkey route map command failed")
}

func (p *ValkeyRouteMapPublisher) acquireConn(ctx context.Context) (net.Conn, bool, error) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return nil, false, errors.New("review: valkey route map publisher closed")
	}
	select {
	case conn, ok := <-p.pool:
		if ok && conn != nil {
			return conn, true, nil
		}
	default:
	}
	dialer := net.Dialer{Timeout: p.dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", p.addr)
	if err != nil {
		return nil, false, fmt.Errorf("dial valkey %s: %w", p.addr, err)
	}
	return conn, false, nil
}

func (p *ValkeyRouteMapPublisher) releaseConn(conn net.Conn) {
	if conn == nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		_ = conn.Close()
		return
	}
	select {
	case p.pool <- conn:
	default:
		_ = conn.Close()
	}
}

func (p *ValkeyRouteMapPublisher) roundTrip(ctx context.Context, conn net.Conn, args ...string) (any, error) {
	p.applyDeadline(ctx, conn, p.writeTimeout)
	if err := writeRouteRESPArray(conn, args...); err != nil {
		return nil, err
	}
	p.applyDeadline(ctx, conn, p.readTimeout)
	return readRouteRESPReply(bufio.NewReader(conn))
}

func (p *ValkeyRouteMapPublisher) applyDeadline(ctx context.Context, conn net.Conn, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
}

func writeRouteRESPArray(conn net.Conn, args ...string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(arg), arg)
	}
	_, err := conn.Write([]byte(b.String()))
	return err
}

func readRouteRESPReply(br *bufio.Reader) (any, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" {
		return nil, errors.New("empty valkey reply")
	}
	switch line[0] {
	case '+':
		return line[1:], nil
	case '-':
		return nil, fmt.Errorf("valkey error: %s", line[1:])
	case ':':
		return strconv.ParseInt(line[1:], 10, 64)
	case '$':
		n, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, fmt.Errorf("invalid bulk length %q: %w", line, err)
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := br.Read(buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	default:
		return nil, fmt.Errorf("unexpected valkey reply %q", line)
	}
}

// MemoryRouteMapPublisher is an in-memory RouteMapPublisher for unit tests.
type MemoryRouteMapPublisher struct {
	mu      sync.RWMutex
	entries map[string]RouteMapEntry // key: ValkeyRouteKey(fullPath)
}

var _ RouteMapPublisher = (*MemoryRouteMapPublisher)(nil)

// NewMemoryRouteMapPublisher constructs an empty MemoryRouteMapPublisher.
func NewMemoryRouteMapPublisher() *MemoryRouteMapPublisher {
	return &MemoryRouteMapPublisher{
		entries: make(map[string]RouteMapEntry),
	}
}

// PublishRepoRoute stores route:repo:{full_path} in memory.
func (m *MemoryRouteMapPublisher) PublishRepoRoute(_ context.Context, fullPath, rootTenantID, repoID string) error {
	cleaned := strings.Trim(strings.ToLower(strings.TrimSpace(fullPath)), "/")
	rootTenantID = strings.TrimSpace(rootTenantID)
	repoID = strings.TrimSpace(repoID)
	if cleaned == "" || rootTenantID == "" || repoID == "" {
		return fmt.Errorf("%w: full_path, root_tenant_id, and repo_id are required", ErrInvalidArgument)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[ValkeyRouteKey(cleaned)] = RouteMapEntry{
		RootTenantID:  rootTenantID,
		RepoID:        repoID,
		CanonicalPath: cleaned,
	}
	return nil
}

// DeleteRepoRoute deletes route:repo:{full_path} from memory.
func (m *MemoryRouteMapPublisher) DeleteRepoRoute(_ context.Context, fullPath string) error {
	cleaned := strings.Trim(strings.ToLower(strings.TrimSpace(fullPath)), "/")
	if cleaned == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, ValkeyRouteKey(cleaned))
	return nil
}

// Lookup returns the stored RouteMapEntry for fullPath, if present.
func (m *MemoryRouteMapPublisher) Lookup(fullPath string) (RouteMapEntry, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[ValkeyRouteKey(fullPath)]
	return e, ok
}
