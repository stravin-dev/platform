package auth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// ValkeyJTIKeyPrefix matches stravin-dev/core/internal/edge/jti_revocation.go:
	// auth:jti:revoked:{tenant_id}:{jti}.
	ValkeyJTIKeyPrefix = "auth:jti:revoked:"
	// ValkeyRevEpochPrefix matches platform-auth.md §6: auth:rev_epoch:{tenant_id}:{principal_id}.
	ValkeyRevEpochPrefix = "auth:rev_epoch:"
	// ValkeyClaimsEpochPrefix matches ADR-0007 §5.1 / platform-auth.md §6:
	// auth:claims_epoch:{tenant_id}:{principal_id}.
	ValkeyClaimsEpochPrefix = "auth:claims_epoch:"
	// ValkeyClaimsCachePrefix matches ADR-0007 §5.1 / platform-auth.md §4.10:
	// auth:claims:{tenant_id}:{principal_id}:{claims_epoch}:{repo_id}.
	ValkeyClaimsCachePrefix = "auth:claims:"

	defaultValkeyDialTimeout = 200 * time.Millisecond
	defaultValkeyOpTimeout   = 100 * time.Millisecond
	defaultValkeyPoolSize    = 16
)

// RevocationStore is the GoF Strategy interface for writing and querying the
// low-latency Valkey jti deny-list, principal revocation epoch, and O(1) claims_epoch.
type RevocationStore interface {
	RevokeJTI(ctx context.Context, tenantID, jti string, ttl time.Duration) error
	IsJTIRevoked(ctx context.Context, tenantID, jti string) (bool, error)
	SetRevocationEpoch(ctx context.Context, tenantID, principalID string, epoch int64) error
	GetRevocationEpoch(ctx context.Context, tenantID, principalID string) (int64, error)
	IncrementClaimsEpoch(ctx context.Context, tenantID, principalID string) (int64, error)
	GetClaimsEpoch(ctx context.Context, tenantID, principalID string) (int64, error)
}

// ValkeyJTIKey returns the canonical Valkey key read by stravin-edge.
func ValkeyJTIKey(tenantID, jti string) string {
	return ValkeyJTIKeyPrefix + tenantID + ":" + jti
}

// ValkeyRevEpochKey returns the canonical Valkey key for a principal's revocation epoch.
func ValkeyRevEpochKey(tenantID, principalID string) string {
	return ValkeyRevEpochPrefix + tenantID + ":" + principalID
}

// ValkeyClaimsEpochKey returns the canonical Valkey key for a principal's O(1) claims invalidation epoch.
func ValkeyClaimsEpochKey(tenantID, principalID string) string {
	return ValkeyClaimsEpochPrefix + tenantID + ":" + principalID
}

// ValkeyClaimsCacheKey returns the versioned edge claims cache key per ADR-0007 §5.1:
// auth:claims:{tenant_id}:{principal_id}:{claims_epoch}:{repo_id}.
func ValkeyClaimsCacheKey(tenantID, principalID string, claimsEpoch int64, repoID string) string {
	return ValkeyClaimsCachePrefix + tenantID + ":" + principalID + ":" + strconv.FormatInt(claimsEpoch, 10) + ":" + repoID
}

// ValkeyRevocationConfig configures a pooled RESP2 ValkeyRevocationStore.
type ValkeyRevocationConfig struct {
	Addr         string
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	PoolSize     int
}

// ValkeyRevocationStore writes jti deny-list entries and principal revocation epochs
// to Valkey over RESP2 using a pooled TCP connection with zero external dependencies.
type ValkeyRevocationStore struct {
	addr         string
	dialTimeout  time.Duration
	readTimeout  time.Duration
	writeTimeout time.Duration

	mu     sync.Mutex
	closed bool
	pool   chan net.Conn
}

var _ RevocationStore = (*ValkeyRevocationStore)(nil)

// NewValkeyRevocationStore constructs a ValkeyRevocationStore.
func NewValkeyRevocationStore(cfg ValkeyRevocationConfig) (*ValkeyRevocationStore, error) {
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		return nil, fmt.Errorf("%w: valkey address is required", ErrInvalidInput)
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultValkeyDialTimeout
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = defaultValkeyOpTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultValkeyOpTimeout
	}
	if cfg.PoolSize <= 0 {
		cfg.PoolSize = defaultValkeyPoolSize
	}
	return &ValkeyRevocationStore{
		addr:         addr,
		dialTimeout:  cfg.DialTimeout,
		readTimeout:  cfg.ReadTimeout,
		writeTimeout: cfg.WriteTimeout,
		pool:         make(chan net.Conn, cfg.PoolSize),
	}, nil
}

// Close closes all idle pooled TCP connections.
func (s *ValkeyRevocationStore) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.pool)
	s.mu.Unlock()

	var errs []error
	for conn := range s.pool {
		if err := conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// RevokeJTI writes SET auth:jti:revoked:{tenant_id}:{jti} 1 PX <ttl_ms> to Valkey.
func (s *ValkeyRevocationStore) RevokeJTI(ctx context.Context, tenantID, jti string, ttl time.Duration) error {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(jti) == "" {
		return fmt.Errorf("%w: tenant_id and jti are required", ErrInvalidInput)
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs < 1000 {
		ttlMs = 1000
	}
	key := ValkeyJTIKey(tenantID, jti)
	_, err := s.execCommand(ctx, "SET", key, "1", "PX", strconv.FormatInt(ttlMs, 10))
	return err
}

// IsJTIRevoked checks EXISTS auth:jti:revoked:{tenant_id}:{jti} in Valkey.
func (s *ValkeyRevocationStore) IsJTIRevoked(ctx context.Context, tenantID, jti string) (bool, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(jti) == "" {
		return false, fmt.Errorf("%w: tenant_id and jti are required", ErrInvalidInput)
	}
	resp, err := s.execCommand(ctx, "EXISTS", ValkeyJTIKey(tenantID, jti))
	if err != nil {
		return false, err
	}
	n, ok := resp.(int64)
	if !ok {
		return false, fmt.Errorf("unexpected valkey EXISTS response %T", resp)
	}
	return n > 0, nil
}

// SetRevocationEpoch writes SET auth:rev_epoch:{tenant_id}:{principal_id} <epoch> to Valkey.
func (s *ValkeyRevocationStore) SetRevocationEpoch(ctx context.Context, tenantID, principalID string, epoch int64) error {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(principalID) == "" {
		return fmt.Errorf("%w: tenant_id and principal_id are required", ErrInvalidInput)
	}
	_, err := s.execCommand(ctx, "SET", ValkeyRevEpochKey(tenantID, principalID), strconv.FormatInt(epoch, 10))
	return err
}

// GetRevocationEpoch reads GET auth:rev_epoch:{tenant_id}:{principal_id} from Valkey.
func (s *ValkeyRevocationStore) GetRevocationEpoch(ctx context.Context, tenantID, principalID string) (int64, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(principalID) == "" {
		return 0, fmt.Errorf("%w: tenant_id and principal_id are required", ErrInvalidInput)
	}
	resp, err := s.execCommand(ctx, "GET", ValkeyRevEpochKey(tenantID, principalID))
	if err != nil {
		return 0, err
	}
	if resp == nil {
		return 0, nil
	}
	str, ok := resp.(string)
	if !ok {
		return 0, fmt.Errorf("unexpected valkey GET response %T", resp)
	}
	return strconv.ParseInt(str, 10, 64)
}

// IncrementClaimsEpoch atomically runs INCR auth:claims_epoch:{tenant_id}:{principal_id}
// in Valkey, orphaning every repo claims cache entry for that principal in O(1).
func (s *ValkeyRevocationStore) IncrementClaimsEpoch(ctx context.Context, tenantID, principalID string) (int64, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(principalID) == "" {
		return 0, fmt.Errorf("%w: tenant_id and principal_id are required", ErrInvalidInput)
	}
	resp, err := s.execCommand(ctx, "INCR", ValkeyClaimsEpochKey(tenantID, principalID))
	if err != nil {
		return 0, err
	}
	n, ok := resp.(int64)
	if !ok {
		return 0, fmt.Errorf("unexpected valkey INCR response %T", resp)
	}
	return n, nil
}

// GetClaimsEpoch reads GET auth:claims_epoch:{tenant_id}:{principal_id} from Valkey (0 if unset).
func (s *ValkeyRevocationStore) GetClaimsEpoch(ctx context.Context, tenantID, principalID string) (int64, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(principalID) == "" {
		return 0, fmt.Errorf("%w: tenant_id and principal_id are required", ErrInvalidInput)
	}
	resp, err := s.execCommand(ctx, "GET", ValkeyClaimsEpochKey(tenantID, principalID))
	if err != nil {
		return 0, err
	}
	if resp == nil {
		return 0, nil
	}
	str, ok := resp.(string)
	if !ok {
		return 0, fmt.Errorf("unexpected valkey GET response %T", resp)
	}
	return strconv.ParseInt(str, 10, 64)
}

func (s *ValkeyRevocationStore) execCommand(ctx context.Context, args ...string) (any, error) {
	for attempt := range 2 {
		conn, fromPool, err := s.acquireConn(ctx)
		if err != nil {
			return nil, err
		}
		resp, err := s.roundTrip(ctx, conn, args...)
		if err == nil {
			s.releaseConn(conn)
			return resp, nil
		}
		_ = conn.Close()
		if !fromPool || attempt == 1 || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, errors.New("auth: valkey command failed")
}

func (s *ValkeyRevocationStore) acquireConn(ctx context.Context) (net.Conn, bool, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, false, errors.New("auth: valkey revocation store closed")
	}
	select {
	case conn, ok := <-s.pool:
		if ok && conn != nil {
			return conn, true, nil
		}
	default:
	}
	dialer := net.Dialer{Timeout: s.dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return nil, false, fmt.Errorf("dial valkey %s: %w", s.addr, err)
	}
	return conn, false, nil
}

func (s *ValkeyRevocationStore) releaseConn(conn net.Conn) {
	if conn == nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		_ = conn.Close()
		return
	}
	select {
	case s.pool <- conn:
	default:
		_ = conn.Close()
	}
}

func (s *ValkeyRevocationStore) roundTrip(ctx context.Context, conn net.Conn, args ...string) (any, error) {
	s.applyDeadline(ctx, conn, s.writeTimeout)
	if err := writeRESPArray(conn, args...); err != nil {
		return nil, err
	}
	s.applyDeadline(ctx, conn, s.readTimeout)
	return readRESPReply(bufio.NewReader(conn))
}

func (s *ValkeyRevocationStore) applyDeadline(ctx context.Context, conn net.Conn, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
}

func writeRESPArray(conn net.Conn, args ...string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(arg), arg)
	}
	_, err := conn.Write([]byte(b.String()))
	return err
}

func readRESPReply(br *bufio.Reader) (any, error) {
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

// MemoryRevocationStore is an in-memory RevocationStore with TTL expiration
// for unit tests and local standalone runs without Valkey.
type MemoryRevocationStore struct {
	mu           sync.RWMutex
	now          func() time.Time
	jtis         map[string]time.Time
	epochs       map[string]int64
	claimsEpochs map[string]int64
}

var _ RevocationStore = (*MemoryRevocationStore)(nil)

// NewMemoryRevocationStore constructs a MemoryRevocationStore.
func NewMemoryRevocationStore(nowFn func() time.Time) *MemoryRevocationStore {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &MemoryRevocationStore{
		now:          nowFn,
		jtis:         make(map[string]time.Time),
		epochs:       make(map[string]int64),
		claimsEpochs: make(map[string]int64),
	}
}

// RevokeJTI stores auth:jti:revoked:{tenant_id}:{jti} with TTL.
func (m *MemoryRevocationStore) RevokeJTI(_ context.Context, tenantID, jti string, ttl time.Duration) error {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(jti) == "" {
		return fmt.Errorf("%w: tenant_id and jti are required", ErrInvalidInput)
	}
	if ttl <= 0 {
		ttl = time.Second
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jtis[ValkeyJTIKey(tenantID, jti)] = m.now().Add(ttl)
	return nil
}

// IsJTIRevoked returns true if the jti entry exists and has not expired.
func (m *MemoryRevocationStore) IsJTIRevoked(_ context.Context, tenantID, jti string) (bool, error) {
	key := ValkeyJTIKey(tenantID, jti)
	m.mu.RLock()
	exp, ok := m.jtis[key]
	m.mu.RUnlock()
	if !ok {
		return false, nil
	}
	if !m.now().Before(exp) {
		m.mu.Lock()
		delete(m.jtis, key)
		m.mu.Unlock()
		return false, nil
	}
	return true, nil
}

// SetRevocationEpoch stores the principal revocation epoch.
func (m *MemoryRevocationStore) SetRevocationEpoch(_ context.Context, tenantID, principalID string, epoch int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.epochs[ValkeyRevEpochKey(tenantID, principalID)] = epoch
	return nil
}

// GetRevocationEpoch reads the principal revocation epoch (0 if unset).
func (m *MemoryRevocationStore) GetRevocationEpoch(_ context.Context, tenantID, principalID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.epochs[ValkeyRevEpochKey(tenantID, principalID)], nil
}

// IncrementClaimsEpoch atomically increments the principal's claims_epoch counter.
func (m *MemoryRevocationStore) IncrementClaimsEpoch(_ context.Context, tenantID, principalID string) (int64, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(principalID) == "" {
		return 0, fmt.Errorf("%w: tenant_id and principal_id are required", ErrInvalidInput)
	}
	key := ValkeyClaimsEpochKey(tenantID, principalID)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.claimsEpochs[key]++
	return m.claimsEpochs[key], nil
}

// GetClaimsEpoch reads the principal's claims_epoch counter (0 if unset).
func (m *MemoryRevocationStore) GetClaimsEpoch(_ context.Context, tenantID, principalID string) (int64, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(principalID) == "" {
		return 0, fmt.Errorf("%w: tenant_id and principal_id are required", ErrInvalidInput)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.claimsEpochs[ValkeyClaimsEpochKey(tenantID, principalID)], nil
}
