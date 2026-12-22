package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrBlockedTarget is returned when an outbound connection resolves to a
// loopback, link-local, multicast, or private IP range without opt-in.
var ErrBlockedTarget = errors.New("outbound target IP is blocked by SSRF policy")

var extraBlockedCIDRs = mustParseCIDRs([]string{
	"100.64.0.0/10",   // RFC 6598 Shared Address Space (CGNAT)
	"192.0.0.0/24",    // IETF Protocol Assignments
	"192.0.2.0/24",    // TEST-NET-1
	"198.18.0.0/15",   // Benchmarking
	"198.51.100.0/24", // TEST-NET-2
	"203.0.113.0/24",  // TEST-NET-3
	"240.0.0.0/4",     // Reserved
	"255.255.255.255/32",
})

func mustParseCIDRs(cidrs []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, raw := range cidrs {
		_, network, err := net.ParseCIDR(raw)
		if err != nil {
			panic(err)
		}
		out = append(out, network)
	}
	return out
}

// IsPrivateOrSpecialIP reports whether ip belongs to loopback, link-local
// (including cloud metadata 169.254.169.254), multicast, unspecified, private
// RFC1918/ULA, or reserved special-purpose ranges.
func IsPrivateOrSpecialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() ||
		ip.IsLoopback() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsPrivate() {
		return true
	}
	for _, cidr := range extraBlockedCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// Resolver allows tests to inject deterministic DNS resolution results.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// NewDialContext returns a DialContext function that validates destination IPs
// after DNS resolution and dials only validated IP addresses to prevent DNS
// rebinding. When allowPrivate is true, all destinations permitted by the OS
// dialer are allowed.
func NewDialContext(allowPrivate bool, base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return newDialContextWithResolver(allowPrivate, base, net.DefaultResolver)
}

func newDialContextWithResolver(allowPrivate bool, base *net.Dialer, resolver Resolver) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if base == nil {
		base = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	}
	if allowPrivate {
		return base.DialContext
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid address %q", ErrBlockedTarget, addr)
		}
		host = strings.TrimSpace(host)
		if host == "" {
			return nil, fmt.Errorf("%w: empty host", ErrBlockedTarget)
		}
		if ip := net.ParseIP(host); ip != nil {
			if IsPrivateOrSpecialIP(ip) {
				return nil, fmt.Errorf("%w: %s", ErrBlockedTarget, ip.String())
			}
			return base.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		addrs, err := resolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("%w: no resolved addresses for %q", ErrBlockedTarget, host)
		}
		for _, resolved := range addrs {
			if IsPrivateOrSpecialIP(resolved.IP) {
				return nil, fmt.Errorf("%w: resolved private/special IP %s", ErrBlockedTarget, resolved.IP.String())
			}
		}
		var lastErr error
		for _, resolved := range addrs {
			conn, dialErr := base.DialContext(ctx, network, net.JoinHostPort(resolved.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

// NewTransport builds an *http.Transport with proxy auto-detection disabled
// and optional SSRF dial-time IP validation.
func NewTransport(allowPrivate bool) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           NewDialContext(allowPrivate, &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// NewHTTPClient builds an *http.Client using NewTransport and refusing HTTP
// redirects so attackers cannot bounce requests onto internal endpoints.
func NewHTTPClient(allowPrivate bool, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: NewTransport(allowPrivate),
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ParseIntegrationBaseURL parses a service base URL, falling back to
// defaultBaseURL when raw is empty and rejecting userinfo, queries, fragments,
// or plaintext HTTP unless allowPrivate is true.
func ParseIntegrationBaseURL(raw, defaultBaseURL string, allowPrivate bool) *url.URL {
	normalized := strings.TrimRight(strings.TrimSpace(raw), "/")
	if normalized == "" {
		normalized = strings.TrimRight(strings.TrimSpace(defaultBaseURL), "/")
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && allowPrivate) {
		return nil
	}
	return parsed
}

// ResolveGatewayAPIKey returns gatewayKey when configured, or egressKey only
// when baseURL routes through a non-default origin (such as APISIX egress), so
// internal gateway keys are never sent to public third-party endpoints.
func ResolveGatewayAPIKey(baseURL *url.URL, defaultBaseURL, gatewayKey, egressKey string) string {
	if gw := strings.TrimSpace(gatewayKey); gw != "" {
		return gw
	}
	egress := strings.TrimSpace(egressKey)
	if egress == "" || baseURL == nil {
		return ""
	}
	if isSameOriginHost(baseURL, defaultBaseURL) {
		return ""
	}
	return egress
}

func isSameOriginHost(baseURL *url.URL, defaultBaseURL string) bool {
	def, err := url.Parse(strings.TrimRight(strings.TrimSpace(defaultBaseURL), "/"))
	if err != nil || def.Host == "" {
		return false
	}
	return strings.EqualFold(normalizedHostPort(baseURL), normalizedHostPort(def))
}

func normalizedHostPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := u.Host
	if h, port, err := net.SplitHostPort(host); err == nil {
		if (strings.EqualFold(u.Scheme, "https") && port == "443") || (strings.EqualFold(u.Scheme, "http") && port == "80") {
			return h
		}
	}
	return host
}
