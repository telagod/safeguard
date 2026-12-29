// Package netguard is the SSRF guard for every outbound "test/check" call the
// next platform makes to a user-supplied URL: LLM base URLs, model listing,
// proxy-pool health checks, intelligence providers' proxies and notification
// channel tests.
//
// Policy: only public unicast addresses may be dialed, every redirect hop is
// re-validated, and the dial itself re-checks the resolved IP (so a DNS answer
// that changes between validation and connect cannot reach an internal
// address). Exact host:port entries in SAFEGUARD_NEXT_PRIVATE_ENDPOINTS (for
// example "127.0.0.1:11434") are allowed through for local model servers.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

// EnvPrivateEndpoints is the comma-separated allow-list of exact host:port
// entries that may be dialed on loopback / private addresses.
const EnvPrivateEndpoints = "SAFEGUARD_NEXT_PRIVATE_ENDPOINTS"

// Guard validates and dials outbound URLs.
type Guard struct {
	allow map[string]bool
	// DialTimeout bounds one connection attempt.
	DialTimeout time.Duration
}

// New builds a Guard from the env allow-list (extra entries may be appended).
func New(extra ...string) *Guard {
	g := &Guard{allow: map[string]bool{}, DialTimeout: 10 * time.Second}
	for _, raw := range []string{os.Getenv(EnvPrivateEndpoints)} {
		for _, e := range strings.Split(raw, ",") {
			if e = strings.TrimSpace(e); e != "" {
				g.allow[strings.ToLower(e)] = true
			}
		}
	}
	for _, e := range extra {
		if e = strings.TrimSpace(e); e != "" {
			g.allow[strings.ToLower(e)] = true
		}
	}
	return g
}

// AllowEndpoint adds one exact host:port to the private allow-list.
func (g *Guard) AllowEndpoint(hostport string) {
	if g.allow == nil {
		g.allow = map[string]bool{}
	}
	g.allow[strings.ToLower(strings.TrimSpace(hostport))] = true
}

// Allowed reports whether hostport is on the private allow-list.
func (g *Guard) Allowed(hostport string) bool { return g.allow[strings.ToLower(hostport)] }

// IsPublicIP reports whether ip is a globally routable unicast address.
func IsPublicIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	// Reserved / special-purpose ranges.
	for _, pfx := range specialRanges {
		if pfx.Contains(ip) {
			return false
		}
	}
	return true
}

var specialRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("100::/64"),        // discard
}

// CheckHostPort validates that dialing host:port is allowed. An allow-listed
// exact host:port passes without DNS resolution.
func (g *Guard) CheckHostPort(ctx context.Context, host, port string) error {
	if host == "" {
		return errors.New("empty host")
	}
	if g.Allowed(net.JoinHostPort(host, port)) {
		return nil
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if IsPublicIP(ip) {
			return nil
		}
		return fmt.Errorf("address %s is not public (set %s to allow an exact host:port)", host, EnvPrivateEndpoints)
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("resolve %s: no addresses", host)
	}
	for _, ip := range ips {
		if !IsPublicIP(ip) {
			return fmt.Errorf("%s resolves to non-public address %s", host, ip.Unmap())
		}
	}
	return nil
}

// ValidateURL parses rawURL and checks scheme + host + port.
func (g *Guard) ValidateURL(ctx context.Context, rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return nil, fmt.Errorf("unsupported URL scheme %q (want http or https)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("URL has no host")
	}
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	if err := g.CheckHostPort(ctx, host, port); err != nil {
		return nil, err
	}
	return u, nil
}

// ValidateProxyURL checks a proxy URL (http, https or socks5).
func (g *Guard) ValidateProxyURL(ctx context.Context, rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q (want http, https or socks5)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("proxy URL has no host")
	}
	port := u.Port()
	if port == "" {
		return nil, errors.New("proxy URL has no port")
	}
	if err := g.CheckHostPort(ctx, host, port); err != nil {
		return nil, err
	}
	return u, nil
}

// DialContext is an http.Transport DialContext that re-validates the resolved
// IP against the guard immediately before connecting.
func (g *Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: g.DialTimeout, KeepAlive: 30 * time.Second}
	if g.Allowed(net.JoinHostPort(host, port)) {
		return d.DialContext(ctx, network, addr)
	}
	if ip, perr := netip.ParseAddr(host); perr == nil {
		if !IsPublicIP(ip) {
			return nil, fmt.Errorf("blocked dial to non-public address %s", host)
		}
		return d.DialContext(ctx, network, addr)
	}
	ips, lerr := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if lerr != nil {
		return nil, lerr
	}
	var lastErr error
	for _, ip := range ips {
		if !IsPublicIP(ip) {
			continue
		}
		c, derr := d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if derr == nil {
			return c, nil
		}
		lastErr = derr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no public address for %s", host)
	}
	return nil, lastErr
}

// HTTPClient returns a client whose transport dials through the guard and whose
// redirect handling re-validates every hop (at most 5). A non-positive timeout
// means no total request timeout (used for streaming LLM calls, where the
// caller enforces an idle watchdog instead).
func (g *Guard) HTTPClient(timeout time.Duration) *http.Client {
	if timeout < 0 {
		timeout = 0
	}
	tr := &http.Transport{
		Proxy:                 nil, // proxy routing is explicit per call, never ambient
		DialContext:           g.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if _, err := g.ValidateURL(req.Context(), req.URL.String()); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
}

// HTTPClientViaProxy returns a client routed through an explicit proxy URL,
// with the target validation still enforced by the guard's dialer for direct
// connections. The proxy host itself is validated by ValidateProxyURL.
func (g *Guard) HTTPClientViaProxy(timeout time.Duration, proxyURL *url.URL) *http.Client {
	c := g.HTTPClient(timeout)
	if proxyURL == nil {
		return c
	}
	tr := c.Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(proxyURL)
	c.Transport = tr
	return c
}
