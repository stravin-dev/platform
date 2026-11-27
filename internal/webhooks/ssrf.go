package webhooks

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// HostResolver abstracts DNS resolution for deterministic SSRF and DNS-rebinding testing.
type HostResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// SSRFConfig controls outbound URL and socket-level SSRF isolation.
type SSRFConfig struct {
	// AllowPrivateNetworks permits loopback/private/link-local targets (dev/test override ONLY).
	AllowPrivateNetworks bool
	// RequireHTTPS enforces https:// URLs when true (default in production).
	RequireHTTPS bool
	// Resolver optionally overrides net.DefaultResolver for DNS lookups.
	Resolver HostResolver
}

// DefaultProductionSSRFConfig returns strict production SSRF defaults (HTTPS only, public IPs only).
func DefaultProductionSSRFConfig() SSRFConfig {
	return SSRFConfig{
		AllowPrivateNetworks: false,
		RequireHTTPS:         true,
		Resolver:             net.DefaultResolver,
	}
}

var blockedPrefixes = mustParsePrefixes(
	"0.0.0.0/8",          // "This" network / unspecified
	"10.0.0.0/8",         // RFC1918 private
	"100.64.0.0/10",      // CGNAT (RFC6598)
	"127.0.0.0/8",        // Loopback
	"169.254.0.0/16",     // Link-local & cloud metadata (169.254.169.254)
	"172.16.0.0/12",      // RFC1918 private
	"192.0.0.0/24",       // IETF protocol assignments
	"192.0.2.0/24",       // TEST-NET-1
	"192.168.0.0/16",     // RFC1918 private
	"198.18.0.0/15",      // Benchmarking
	"198.51.100.0/24",    // TEST-NET-2
	"203.0.113.0/24",     // TEST-NET-3
	"224.0.0.0/4",        // Multicast
	"240.0.0.0/4",        // Reserved / future use
	"255.255.255.255/32", // Broadcast
	"::/128",             // Unspecified IPv6
	"::1/128",            // Loopback IPv6
	"fc00::/7",           // ULA IPv6
	"fe80::/10",          // Link-local IPv6
	"ff00::/8",           // Multicast IPv6
	"2001:db8::/32",      // Documentation IPv6
)

func mustParsePrefixes(raws ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raws))
	for _, r := range raws {
		out = append(out, netip.MustParsePrefix(r))
	}
	return out
}

// IsBlockedIP reports whether ip falls into loopback, private, link-local, ULA, multicast,
// unspecified, or cloud metadata ranges (including IPv4-mapped IPv6 addresses).
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return isBlockedAddr(addr)
}

func isBlockedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidateWebhookURL checks URL syntax, scheme policy, and literal IP restrictions.
func ValidateWebhookURL(rawURL string, cfg SSRFConfig) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid webhook url", ErrInvalidArgument)
	}
	scheme := strings.ToLower(u.Scheme)
	switch {
	case scheme == "https":
		// always allowed
	case scheme == "http" && !cfg.RequireHTTPS:
		// allowed only when HTTPS requirement is explicitly relaxed (e.g. local tests)
	case scheme == "http":
		return nil, fmt.Errorf("%w: got http://", ErrInsecureScheme)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidArgument, u.Scheme)
	}

	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidArgument)
	}
	if !cfg.AllowPrivateNetworks {
		if ip := net.ParseIP(host); ip != nil && IsBlockedIP(ip) {
			return nil, fmt.Errorf("%w: literal IP %s is not permitted", ErrSSRFBlocked, ip.String())
		}
		lower := strings.ToLower(host)
		if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
			return nil, fmt.Errorf("%w: localhost target is not permitted", ErrSSRFBlocked)
		}
	}
	return u, nil
}

// SafeDialer resolves DNS, validates every resolved IP against SSRF ranges, and connects
// directly to the validated IP with a socket-level Control hook to prevent DNS rebinding.
type SafeDialer struct {
	cfg     SSRFConfig
	timeout time.Duration
}

// NewSafeDialer constructs an SSRF-isolated dialer.
func NewSafeDialer(cfg SSRFConfig, timeout time.Duration) *SafeDialer {
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &SafeDialer{cfg: cfg, timeout: timeout}
}

// DialContext resolves host, rejects any blocked IP, and dials the validated IP directly.
func (d *SafeDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: split host/port: %w", ErrInvalidArgument, err)
	}

	var targetIPs []net.IP
	if literal := net.ParseIP(host); literal != nil {
		targetIPs = []net.IP{literal}
	} else {
		resolved, lookupErr := d.cfg.Resolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, fmt.Errorf("resolve host %q: %w", host, lookupErr)
		}
		if len(resolved) == 0 {
			return nil, fmt.Errorf("%w: host %q resolved to no addresses", ErrSSRFBlocked, host)
		}
		for _, r := range resolved {
			targetIPs = append(targetIPs, r.IP)
		}
	}

	var validatedIP net.IP
	for _, ip := range targetIPs {
		if !d.cfg.AllowPrivateNetworks && IsBlockedIP(ip) {
			return nil, fmt.Errorf("%w: resolved IP %s is blocked", ErrSSRFBlocked, ip.String())
		}
		if validatedIP == nil {
			validatedIP = ip
		}
	}

	dialer := &net.Dialer{
		Timeout:   d.timeout,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			if d.cfg.AllowPrivateNetworks {
				return nil
			}
			sockHost, _, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return fmt.Errorf("%w: invalid socket address", ErrSSRFBlocked)
			}
			sockIP := net.ParseIP(sockHost)
			if IsBlockedIP(sockIP) {
				return fmt.Errorf("%w: socket target %s is blocked", ErrSSRFBlocked, sockHost)
			}
			return nil
		},
	}

	return dialer.DialContext(ctx, network, net.JoinHostPort(validatedIP.String(), port))
}

// NewSafeHTTPClient builds an *http.Client using SafeDialer and SSRF-checked redirect handling.
func NewSafeHTTPClient(cfg SSRFConfig, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	sd := NewSafeDialer(cfg, timeout)
	transport := &http.Transport{
		DialContext:           sd.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("stopped after 3 redirects")
			}
			if _, err := ValidateWebhookURL(req.URL.String(), cfg); err != nil {
				return err
			}
			return nil
		},
	}
}
