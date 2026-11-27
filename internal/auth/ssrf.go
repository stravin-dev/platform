package auth

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultEgressTimeout = 5 * time.Second
	maxEgressRedirects   = 3
)

var blockedEgressPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "this" network / unspecified
	netip.MustParsePrefix("10.0.0.0/8"),     // RFC 1918 private
	netip.MustParsePrefix("100.64.0.0/10"),  // RFC 6598 CGNAT
	netip.MustParsePrefix("127.0.0.0/8"),    // IPv4 loopback
	netip.MustParsePrefix("169.254.0.0/16"), // IPv4 link-local & cloud metadata (169.254.169.254)
	netip.MustParsePrefix("172.16.0.0/12"),  // RFC 1918 private
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
	netip.MustParsePrefix("192.168.0.0/16"), // RFC 1918 private
	netip.MustParsePrefix("198.18.0.0/15"),  // Benchmarking
	netip.MustParsePrefix("224.0.0.0/4"),    // IPv4 multicast
	netip.MustParsePrefix("240.0.0.0/4"),    // Reserved / broadcast
	netip.MustParsePrefix("::/128"),         // IPv6 unspecified
	netip.MustParsePrefix("::1/128"),        // IPv6 loopback
	netip.MustParsePrefix("fc00::/7"),       // IPv6 ULA (includes fd00:ec2::254)
	netip.MustParsePrefix("fe80::/10"),      // IPv6 link-local
	netip.MustParsePrefix("ff00::/8"),       // IPv6 multicast
}

// ValidateEgressIP enforces ADR-0002 / ADR-0003 SSRF egress rules on a resolved IP address.
func ValidateEgressIP(addr netip.Addr) error {
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid ip address", ErrBlockedSSRF)
	}
	unmapped := addr.Unmap()
	if !unmapped.IsGlobalUnicast() {
		return fmt.Errorf("%w: non-global-unicast ip %s", ErrBlockedSSRF, unmapped)
	}
	for _, prefix := range blockedEgressPrefixes {
		if prefix.Contains(unmapped) {
			return fmt.Errorf("%w: blocked ip range %s (%s)", ErrBlockedSSRF, unmapped, prefix)
		}
	}
	return nil
}

// ValidateEgressURL validates scheme and literal IP / localhost hostnames before outbound egress.
func ValidateEgressURL(rawURL string) error {
	return validateEgressURLWithPolicy(rawURL, false)
}

func validateEgressURLWithPolicy(rawURL string, allowLoopbackForTest bool) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%w: invalid url %q", ErrInvalidInput, rawURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && (!allowLoopbackForTest || scheme != "http") {
		return fmt.Errorf("%w: scheme %q not permitted", ErrBlockedSSRF, parsed.Scheme)
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrBlockedSSRF)
	}
	if !allowLoopbackForTest {
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
			return fmt.Errorf("%w: blocked host %q", ErrBlockedSSRF, host)
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			return ValidateEgressIP(ip)
		}
	}
	return nil
}

// SafeEgressConfig configures the SSRF-hardened outbound HTTP client.
type SafeEgressConfig struct {
	Timeout  time.Duration
	Resolver *net.Resolver
	Dialer   *net.Dialer

	// allowLoopbackForTest is strictly an unexported test-only hook for httptest.Server.
	allowLoopbackForTest bool
}

// NewSafeHTTPClient builds an SSRF-hardened *http.Client that resolves DNS immediately
// before dialing, rejects loopback/RFC1918/ULA/link-local/metadata IPs (preventing DNS
// rebinding), dials the validated literal IP directly, and enforces redirect checks.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	return newSafeHTTPClient(SafeEgressConfig{Timeout: timeout})
}

func newSafeHTTPClientForTest(timeout time.Duration) *http.Client {
	return newSafeHTTPClient(SafeEgressConfig{
		Timeout:              timeout,
		allowLoopbackForTest: true,
	})
}

func newSafeHTTPClient(cfg SafeEgressConfig) *http.Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultEgressTimeout
	}
	resolver := cfg.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := cfg.Dialer
	if dialer == nil {
		dialer = &net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}
	}

	transport := &http.Transport{
		Proxy: nil, // Never honor ambient HTTP_PROXY for IdP/JWKS egress
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return safeDialContext(ctx, resolver, dialer, network, address, cfg.allowLoopbackForTest)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxEgressRedirects {
				return fmt.Errorf("%w: too many redirects", ErrBlockedSSRF)
			}
			return validateEgressURLWithPolicy(req.URL.String(), cfg.allowLoopbackForTest)
		},
	}
}

func safeDialContext(
	ctx context.Context,
	resolver *net.Resolver,
	dialer *net.Dialer,
	network, address string,
	allowLoopbackForTest bool,
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid target address %q", ErrBlockedSSRF, address)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return nil, fmt.Errorf("%w: invalid port %q", ErrBlockedSSRF, port)
	}

	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		if !allowLoopbackForTest {
			if err := ValidateEgressIP(ip); err != nil {
				return nil, err
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
	}

	if !allowLoopbackForTest && (strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost")) {
		return nil, fmt.Errorf("%w: blocked host %q", ErrBlockedSSRF, host)
	}

	ips, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve egress host %q: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%w: no ips resolved for %q", ErrBlockedSSRF, host)
	}

	validAddrs := make([]netip.Addr, 0, len(ips))
	for _, ipAddr := range ips {
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok {
			return nil, fmt.Errorf("%w: invalid resolved ip for %q", ErrBlockedSSRF, host)
		}
		if !allowLoopbackForTest {
			if err := ValidateEgressIP(addr); err != nil {
				return nil, err
			}
		}
		validAddrs = append(validAddrs, addr.Unmap())
	}

	var lastErr error
	for _, addr := range validAddrs {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}
