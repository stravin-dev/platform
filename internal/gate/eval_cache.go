package gate

import (
	"bufio"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// DefaultEvalCacheTTL is the 60s TTL for viewer-independent merge-box evaluations (ADR-0007 §4.7).
	DefaultEvalCacheTTL = 60 * time.Second

	// DefaultCoalesceWindow is the 250-500ms trailing-edge window for invalidation bursts (ADR-0007 §4.7).
	DefaultCoalesceWindow = 300 * time.Millisecond

	// DefaultMemoryEvalCacheMaxEntries bounds in-memory eval cache entries and revision pointer maps.
	DefaultMemoryEvalCacheMaxEntries = 4096

	defaultEvalValkeyDialTimeout = 200 * time.Millisecond
	defaultEvalValkeyOpTimeout   = 100 * time.Millisecond
	defaultEvalValkeyPoolSize    = 16
	defaultRevPointerTTLSeconds  = 86400
	defaultRevPointerTTL         = time.Duration(defaultRevPointerTTLSeconds) * time.Second
	maxRESPBulkLen               = 4 << 20
	maxRESPArrayLen              = 64
)

// EvalCacheKey returns the canonical viewer-independent Valkey key (ADR-0007 §4.7):
// (tenant_id, repo_id, pr_id, base_oid, head_oid, ruleset_set_version, review_state_rev, checks_state_rev).
func EvalCacheKey(tenantID, repoID, prID, baseOID, headOID, rulesetSetVersion string, reviewStateRev int64, checksStateRev string) string {
	return fmt.Sprintf("gate:eval:%s:%s:%s:%s:%s:%s:%d:%s",
		tenantID, repoID, prID, baseOID, headOID, rulesetSetVersion, reviewStateRev, checksStateRev)
}

// ChecksStateRevKey returns the Valkey revision pointer key for a commit's checks_state_rev.
func ChecksStateRevKey(tenantID, repoID, commitOID string) string {
	return fmt.Sprintf("gate:rev:checks:%s:%s:%s", tenantID, repoID, commitOID)
}

// RulesetSetVersionKey returns the Valkey revision pointer key for a repository's ruleset_set_version.
func RulesetSetVersionKey(tenantID, repoID string) string {
	return fmt.Sprintf("gate:rev:rulesets:%s:%s", tenantID, repoID)
}

// EvalCacheStore abstracts the viewer-independent merge-box evaluation cache (Valkey or in-memory).
type EvalCacheStore interface {
	Lookup(ctx context.Context, tenantID, repoID, prID, baseOID, headOID string, reviewStateRev int64) (outcome *RulesetEvaluationOutcome, rulesetSetVersion string, checksStateRev string, hit bool, err error)
	Store(ctx context.Context, tenantID, repoID, prID, baseOID, headOID, rulesetSetVersion string, reviewStateRev int64, checksStateRev string, outcome *RulesetEvaluationOutcome, ttl time.Duration) error
	BumpChecksStateRev(ctx context.Context, tenantID, repoID, commitOID string, rev int64) error
	SetRulesetSetVersion(ctx context.Context, tenantID, repoID, version string) error
}

type lruItem[V any] struct {
	key       string
	value     V
	expiresAt time.Time
}

type boundedLRU[V any] struct {
	maxEntries int
	order      *list.List
	items      map[string]*list.Element
}

func newBoundedLRU[V any](maxEntries int) *boundedLRU[V] {
	if maxEntries <= 0 {
		maxEntries = DefaultMemoryEvalCacheMaxEntries
	}
	return &boundedLRU[V]{
		maxEntries: maxEntries,
		order:      list.New(),
		items:      make(map[string]*list.Element),
	}
}

func (c *boundedLRU[V]) get(key string, now time.Time) (V, bool) {
	var zero V
	elem, ok := c.items[key]
	if !ok {
		return zero, false
	}
	item := elem.Value.(*lruItem[V])
	if !item.expiresAt.IsZero() && now.After(item.expiresAt) {
		c.order.Remove(elem)
		delete(c.items, key)
		return zero, false
	}
	c.order.MoveToFront(elem)
	return item.value, true
}

func (c *boundedLRU[V]) put(key string, val V, expiresAt time.Time, now time.Time) {
	if elem, ok := c.items[key]; ok {
		item := elem.Value.(*lruItem[V])
		item.value = val
		item.expiresAt = expiresAt
		c.order.MoveToFront(elem)
		return
	}
	item := &lruItem[V]{key: key, value: val, expiresAt: expiresAt}
	c.items[key] = c.order.PushFront(item)
	c.evictOverflow(now)
}

func (c *boundedLRU[V]) evictOverflow(now time.Time) {
	// First drop expired tail entries, then evict LRU tail until within maxEntries.
	for c.order.Len() > c.maxEntries {
		tail := c.order.Back()
		if tail == nil {
			break
		}
		item := tail.Value.(*lruItem[V])
		c.order.Remove(tail)
		delete(c.items, item.key)
	}
	for tail := c.order.Back(); tail != nil; {
		item := tail.Value.(*lruItem[V])
		if item.expiresAt.IsZero() || !now.After(item.expiresAt) {
			break
		}
		prev := tail.Prev()
		c.order.Remove(tail)
		delete(c.items, item.key)
		tail = prev
	}
}

func (c *boundedLRU[V]) len() int {
	return len(c.items)
}

type checksRevEntry struct {
	strVal string
	intVal int64
}

// MemoryEvalCache is a thread-safe, bounded-LRU in-memory EvalCacheStore with identical key and revision pointer semantics.
type MemoryEvalCache struct {
	mu         sync.Mutex
	now        func() time.Time
	entries    *boundedLRU[[]byte]
	checksRev  *boundedLRU[checksRevEntry]
	rulesetVer *boundedLRU[string]
}

// NewMemoryEvalCache constructs an in-memory EvalCacheStore bounded to DefaultMemoryEvalCacheMaxEntries.
func NewMemoryEvalCache(nowFn func() time.Time) *MemoryEvalCache {
	return NewMemoryEvalCacheWithLimit(nowFn, DefaultMemoryEvalCacheMaxEntries)
}

// NewMemoryEvalCacheWithLimit constructs an in-memory EvalCacheStore bounded to maxEntries per map.
func NewMemoryEvalCacheWithLimit(nowFn func() time.Time, maxEntries int) *MemoryEvalCache {
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMemoryEvalCacheMaxEntries
	}
	return &MemoryEvalCache{
		now:        nowFn,
		entries:    newBoundedLRU[[]byte](maxEntries),
		checksRev:  newBoundedLRU[checksRevEntry](maxEntries),
		rulesetVer: newBoundedLRU[string](maxEntries),
	}
}

func (m *MemoryEvalCache) Lookup(_ context.Context, tenantID, repoID, prID, baseOID, headOID string, reviewStateRev int64) (*RulesetEvaluationOutcome, string, string, bool, error) {
	now := m.now()
	m.mu.Lock()
	rv, ok := m.rulesetVer.get(RulesetSetVersionKey(tenantID, repoID), now)
	if !ok || rv == "" {
		rv = "0"
	}
	cr := "0"
	if ce, ok := m.checksRev.get(ChecksStateRevKey(tenantID, repoID, headOID), now); ok && ce.strVal != "" {
		cr = ce.strVal
	}
	key := EvalCacheKey(tenantID, repoID, prID, baseOID, headOID, rv, reviewStateRev, cr)
	payload, hit := m.entries.get(key, now)
	m.mu.Unlock()

	if !hit {
		return nil, rv, cr, false, nil
	}
	var out RulesetEvaluationOutcome
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, rv, cr, false, nil
	}
	return &out, rv, cr, true, nil
}

func (m *MemoryEvalCache) Store(_ context.Context, tenantID, repoID, prID, baseOID, headOID, rulesetSetVersion string, reviewStateRev int64, checksStateRev string, outcome *RulesetEvaluationOutcome, ttl time.Duration) error {
	if outcome == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = DefaultEvalCacheTTL
	}
	if rulesetSetVersion == "" {
		rulesetSetVersion = "0"
	}
	if checksStateRev == "" {
		checksStateRev = "0"
	}
	raw, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	key := EvalCacheKey(tenantID, repoID, prID, baseOID, headOID, rulesetSetVersion, reviewStateRev, checksStateRev)
	now := m.now()
	m.mu.Lock()
	m.entries.put(key, raw, now.Add(ttl), now)
	m.mu.Unlock()
	return nil
}

func (m *MemoryEvalCache) BumpChecksStateRev(_ context.Context, tenantID, repoID, commitOID string, rev int64) error {
	k := ChecksStateRevKey(tenantID, repoID, commitOID)
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, _ := m.checksRev.get(k, now)
	if rev > 0 {
		if rev > cur.intVal {
			cur.intVal = rev
			cur.strVal = strconv.FormatInt(rev, 10)
			m.checksRev.put(k, cur, now.Add(defaultRevPointerTTL), now)
		}
		return nil
	}
	cur.intVal++
	cur.strVal = strconv.FormatInt(cur.intVal, 10)
	m.checksRev.put(k, cur, now.Add(defaultRevPointerTTL), now)
	return nil
}

func (m *MemoryEvalCache) SetRulesetSetVersion(_ context.Context, tenantID, repoID, version string) error {
	k := RulesetSetVersionKey(tenantID, repoID)
	now := m.now()
	val := strings.TrimSpace(version)
	if val == "" {
		val = strconv.FormatInt(now.UnixNano(), 10)
	}
	m.mu.Lock()
	m.rulesetVer.put(k, val, now.Add(defaultRevPointerTTL), now)
	m.mu.Unlock()
	return nil
}

// ValkeyEvalCacheConfig configures a pooled RESP2 ValkeyEvalCache.
type ValkeyEvalCacheConfig struct {
	Addr         string
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	PoolSize     int
}

// ValkeyEvalCache implements EvalCacheStore over pooled RESP2 TCP connections with zero external dependencies.
// Warm hits execute a single Lua EVAL round trip reading (ruleset_set_version, checks_state_rev, cached_outcome).
type ValkeyEvalCache struct {
	addr         string
	dialTimeout  time.Duration
	readTimeout  time.Duration
	writeTimeout time.Duration

	mu     sync.Mutex
	closed bool
	pool   chan net.Conn
}

var _ EvalCacheStore = (*ValkeyEvalCache)(nil)

const valkeyEvalLookupLua = `local rv = redis.call('GET', KEYS[1]) or '0'
local cr = redis.call('GET', KEYS[2]) or '0'
local key = ARGV[1] .. ':' .. rv .. ':' .. ARGV[2] .. ':' .. cr
local val = redis.call('GET', key)
return {rv, cr, val or ''}`

// NewValkeyEvalCache constructs a pooled RESP2 ValkeyEvalCache.
func NewValkeyEvalCache(cfg ValkeyEvalCacheConfig) (*ValkeyEvalCache, error) {
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		return nil, fmt.Errorf("%w: valkey address is required", ErrInvalidArgument)
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultEvalValkeyDialTimeout
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = defaultEvalValkeyOpTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultEvalValkeyOpTimeout
	}
	if cfg.PoolSize <= 0 {
		cfg.PoolSize = defaultEvalValkeyPoolSize
	}
	return &ValkeyEvalCache{
		addr:         addr,
		dialTimeout:  cfg.DialTimeout,
		readTimeout:  cfg.ReadTimeout,
		writeTimeout: cfg.WriteTimeout,
		pool:         make(chan net.Conn, cfg.PoolSize),
	}, nil
}

// Close closes all idle pooled TCP connections.
func (v *ValkeyEvalCache) Close() error {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil
	}
	v.closed = true
	close(v.pool)
	v.mu.Unlock()

	var errs []error
	for conn := range v.pool {
		if err := conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Lookup resolves (ruleset_set_version, checks_state_rev) and fetches the cached outcome in 1 Valkey RTT.
func (v *ValkeyEvalCache) Lookup(ctx context.Context, tenantID, repoID, prID, baseOID, headOID string, reviewStateRev int64) (*RulesetEvaluationOutcome, string, string, bool, error) {
	prefix := fmt.Sprintf("gate:eval:%s:%s:%s:%s:%s", tenantID, repoID, prID, baseOID, headOID)
	revRulesetsKey := RulesetSetVersionKey(tenantID, repoID)
	revChecksKey := ChecksStateRevKey(tenantID, repoID, headOID)

	parts, err := v.execArray(ctx, "EVAL", valkeyEvalLookupLua, "2", revRulesetsKey, revChecksKey, prefix, strconv.FormatInt(reviewStateRev, 10))
	if err != nil {
		return nil, "0", "0", false, err
	}
	if len(parts) < 3 {
		return nil, "0", "0", false, nil
	}
	rv, cr, raw := parts[0], parts[1], parts[2]
	if rv == "" {
		rv = "0"
	}
	if cr == "" {
		cr = "0"
	}
	if raw == "" {
		return nil, rv, cr, false, nil
	}
	var out RulesetEvaluationOutcome
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, rv, cr, false, nil
	}
	return &out, rv, cr, true, nil
}

// Store writes the viewer-independent evaluation outcome with a 60s TTL.
func (v *ValkeyEvalCache) Store(ctx context.Context, tenantID, repoID, prID, baseOID, headOID, rulesetSetVersion string, reviewStateRev int64, checksStateRev string, outcome *RulesetEvaluationOutcome, ttl time.Duration) error {
	if outcome == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = DefaultEvalCacheTTL
	}
	if rulesetSetVersion == "" {
		rulesetSetVersion = "0"
	}
	if checksStateRev == "" {
		checksStateRev = "0"
	}
	raw, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	key := EvalCacheKey(tenantID, repoID, prID, baseOID, headOID, rulesetSetVersion, reviewStateRev, checksStateRev)
	ttlSecs := strconv.Itoa(max(1, int(ttl.Seconds())))
	return v.execSimple(ctx, "SET", key, string(raw), "EX", ttlSecs)
}

// BumpChecksStateRev updates the lightweight Valkey checks_state_rev pointer for a commit.
func (v *ValkeyEvalCache) BumpChecksStateRev(ctx context.Context, tenantID, repoID, commitOID string, rev int64) error {
	key := ChecksStateRevKey(tenantID, repoID, commitOID)
	if rev > 0 {
		return v.execSimple(ctx, "SET", key, strconv.FormatInt(rev, 10), "EX", strconv.Itoa(defaultRevPointerTTLSeconds))
	}
	return v.execSimple(ctx, "INCR", key)
}

// SetRulesetSetVersion updates the lightweight Valkey ruleset_set_version pointer for a repository.
func (v *ValkeyEvalCache) SetRulesetSetVersion(ctx context.Context, tenantID, repoID, version string) error {
	key := RulesetSetVersionKey(tenantID, repoID)
	if strings.TrimSpace(version) == "" {
		return v.execSimple(ctx, "INCR", key)
	}
	return v.execSimple(ctx, "SET", key, strings.TrimSpace(version), "EX", strconv.Itoa(defaultRevPointerTTLSeconds))
}

func (v *ValkeyEvalCache) acquireConn(ctx context.Context) (net.Conn, error) {
	v.mu.Lock()
	closed := v.closed
	v.mu.Unlock()
	if closed {
		return nil, errors.New("valkey eval cache is closed")
	}
	select {
	case conn, ok := <-v.pool:
		if ok && conn != nil {
			return conn, nil
		}
	default:
	}
	d := net.Dialer{Timeout: v.dialTimeout}
	return d.DialContext(ctx, "tcp", v.addr)
}

func (v *ValkeyEvalCache) releaseConn(conn net.Conn, broken bool) {
	if conn == nil {
		return
	}
	if broken {
		_ = conn.Close()
		return
	}
	v.mu.Lock()
	closed := v.closed
	v.mu.Unlock()
	if closed {
		_ = conn.Close()
		return
	}
	select {
	case v.pool <- conn:
	default:
		_ = conn.Close()
	}
}

func writeRESPCommand(w *bufio.Writer, args ...string) error {
	if _, err := fmt.Fprintf(w, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, a := range args {
		if _, err := fmt.Fprintf(w, "$%d\r\n%s\r\n", len(a), a); err != nil {
			return err
		}
	}
	return w.Flush()
}

func readRESPValue(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if len(line) == 0 {
		return "", errors.New("empty RESP response")
	}
	switch line[0] {
	case '+', ':':
		return line[1:], nil
	case '-':
		return "", errors.New("valkey error: " + line[1:])
	case '$':
		n, err := strconv.Atoi(line[1:])
		if err != nil {
			return "", err
		}
		if n < 0 {
			return "", nil
		}
		if n > maxRESPBulkLen {
			return "", fmt.Errorf("RESP bulk string length %d exceeds max %d", n, maxRESPBulkLen)
		}
		buf := make([]byte, n+2)
		if err := readFullBuf(r, buf); err != nil {
			return "", err
		}
		return string(buf[:n]), nil
	default:
		return "", fmt.Errorf("unexpected RESP prefix %q", line[0])
	}
}

func readFullBuf(r *bufio.Reader, buf []byte) error {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return err
		}
	}
	return nil
}

func (v *ValkeyEvalCache) execSimple(ctx context.Context, args ...string) error {
	conn, err := v.acquireConn(ctx)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(v.writeTimeout))
	w := bufio.NewWriter(conn)
	if err := writeRESPCommand(w, args...); err != nil {
		v.releaseConn(conn, true)
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(v.readTimeout))
	r := bufio.NewReader(conn)
	if _, err := readRESPValue(r); err != nil {
		v.releaseConn(conn, true)
		return err
	}
	v.releaseConn(conn, false)
	return nil
}

func (v *ValkeyEvalCache) execArray(ctx context.Context, args ...string) ([]string, error) {
	conn, err := v.acquireConn(ctx)
	if err != nil {
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(v.writeTimeout))
	w := bufio.NewWriter(conn)
	if err := writeRESPCommand(w, args...); err != nil {
		v.releaseConn(conn, true)
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(v.readTimeout))
	r := bufio.NewReader(conn)
	line, err := r.ReadString('\n')
	if err != nil {
		v.releaseConn(conn, true)
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if len(line) == 0 || line[0] != '*' {
		v.releaseConn(conn, true)
		return nil, fmt.Errorf("expected RESP array, got %q", line)
	}
	count, err := strconv.Atoi(line[1:])
	if err != nil || count < 0 || count > maxRESPArrayLen {
		v.releaseConn(conn, true)
		return nil, fmt.Errorf("invalid RESP array length %q", line)
	}
	out := make([]string, 0, count)
	for range count {
		elem, err := readRESPValue(r)
		if err != nil {
			v.releaseConn(conn, true)
			return nil, err
		}
		out = append(out, elem)
	}
	v.releaseConn(conn, false)
	return out, nil
}

// EvalCoalescer coordinates (pr_id, base_oid, head_oid) singleflight and 250-500ms trailing-edge
// invalidation burst coalescing (ADR-0007 §4.7).
type EvalCoalescer struct {
	sf     singleflight.Group
	window time.Duration

	mu     sync.Mutex
	timers map[string]*time.Timer
}

// NewEvalCoalescer creates an EvalCoalescer with the given trailing-edge window (defaults to 300ms).
func NewEvalCoalescer(window time.Duration) *EvalCoalescer {
	if window <= 0 {
		window = DefaultCoalesceWindow
	}
	return &EvalCoalescer{
		window: window,
		timers: make(map[string]*time.Timer),
	}
}

// Do deduplicates concurrent cache misses for the exact (tenant, repo, pr_id, base_oid, head_oid) tuple.
// Including base_oid ensures base-branch advances never coalesce onto stale-base evaluations.
func (c *EvalCoalescer) Do(tenantID, repoID, prID, baseOID, headOID string, fn func() (*RulesetEvaluationOutcome, error)) (*RulesetEvaluationOutcome, error) {
	key := fmt.Sprintf("%s|%s|%s|%s|%s", tenantID, repoID, prID, baseOID, headOID)
	v, err, _ := c.sf.Do(key, func() (any, error) {
		return fn()
	})
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, nil
	}
	return v.(*RulesetEvaluationOutcome), nil
}

// ScheduleInvalidation coalesces bursts of invalidation events (e.g. 50 matrix jobs finishing together)
// into one trailing-edge callback after c.window.
func (c *EvalCoalescer) ScheduleInvalidation(key string, fn func()) {
	if c == nil || fn == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.timers[key]; ok {
		existing.Stop()
	}
	c.timers[key] = time.AfterFunc(c.window, func() {
		c.mu.Lock()
		delete(c.timers, key)
		c.mu.Unlock()
		fn()
	})
}

// Stop cancels all pending trailing-edge timers (used on graceful shutdown and test cleanup).
func (c *EvalCoalescer) Stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, t := range c.timers {
		t.Stop()
		delete(c.timers, k)
	}
}
