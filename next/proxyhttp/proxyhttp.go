// Package proxyhttp provides the mandatory platform egress-sandbox HTTP client.
// Every non-task external HTTP call made by the platform process (credential
// probing, intelligence lookups, CVE feeds, orch-platform bridge) MUST route
// through the platform egress proxy sandbox (http://platform-egress:3128),
// never directly from the host/application container.
package proxyhttp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/next/compliance"
)

// DefaultProxyURL is the in-compose address of the platform egress proxy sandbox.
const DefaultProxyURL = "http://platform-egress:3128"

// EnvProxyURL overrides the platform egress proxy sandbox address (mainly for tests
// and deployments with a custom proxy sandbox DNS name).
const EnvProxyURL = "SAFEGUARD_PLATFORM_EGRESS_PROXY"

// AllowDirectEnv, when explicitly set to "1", permits direct requests in unit tests
// or local development without a proxy sandbox. Production never sets it.
const AllowDirectEnv = "SAFEGUARD_ALLOW_DIRECT_NON_SANDBOX"

var (
	mu        sync.Mutex
	transport *http.Transport
)

// ProxyURL returns the configured platform egress-sandbox proxy URL.
func ProxyURL() string {
	v := strings.TrimSpace(os.Getenv(EnvProxyURL))
	if v == "" {
		v = DefaultProxyURL
	}
	return v
}

// sharedTransport returns a long-lived transport that dials ONLY the proxy
// sandbox (never target hosts directly; proxy resolves target DNS remotely).
func sharedTransport() (*http.Transport, error) {
	mu.Lock()
	defer mu.Unlock()
	if transport != nil {
		return transport, nil
	}
	pu, err := url.Parse(ProxyURL())
	if err != nil || pu.Host == "" {
		return nil, fmt.Errorf("invalid platform egress proxy URL")
	}
	if pu.Scheme != "http" && pu.Scheme != "https" {
		return nil, fmt.Errorf("platform egress proxy must be http/https")
	}
	proxyHost := pu.Hostname()
	transport = &http.Transport{
		Proxy: http.ProxyURL(pu),
		// Custom DialContext: allow dialing ONLY the proxy host itself. This blocks
		// any non-proxied/accidental direct connection from ever reaching an external IP.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h, _, herr := net.SplitHostPort(addr)
			if herr != nil || !strings.EqualFold(strings.TrimSuffix(h, "."), strings.TrimSuffix(proxyHost, ".")) {
				return nil, errors.New("direct outbound dial blocked: all platform HTTP must traverse the egress proxy sandbox")
			}
			d := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
			return d.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     false, // through CONNECT tunnel HTTP/2 still negotiated over TLS by client when configured; keep default safe
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   12 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return transport, nil
}

// NewTransport builds an isolated transport through the proxy sandbox (for callers
// needing custom TLS settings like InsecureSkipVerify on user-supplied targets).
func NewTransport(insecureTLS bool) (*http.Transport, error) {
	base, err := sharedTransport()
	if err != nil {
		return nil, err
	}
	tr := base.Clone()
	if insecureTLS {
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{}
		}
		tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		tr.TLSClientConfig.InsecureSkipVerify = true
	}
	return tr, nil
}

// Client returns an *http.Client that always talks through the egress proxy sandbox.
// No direct fallback is ever allowed in production.
func Client(timeout time.Duration) (*http.Client, error) {
	return ClientTLS(timeout, false)
}

// ClientTLS is Client with optional InsecureSkipVerify for TLS targets.
func ClientTLS(timeout time.Duration, insecureTLS bool) (*http.Client, error) {
	if allowDirect() {
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: insecureTLS}, // #nosec G402 test-only
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return nil
			},
		}, nil
	}
	tr, err := NewTransport(insecureTLS)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			// Validate every redirect hop against mainland-China compliance blocklist.
			if ok, why := compliance.IsForbiddenURL(req.URL.String()); ok {
				return fmt.Errorf("redirect blocked by compliance policy: %s", why)
			}
			// Credentials in URL/header must not leak cross-origin on redirect:
			// strip sensitive headers when host changes.
			if len(via) > 0 && !strings.EqualFold(via[0].URL.Hostname(), req.URL.Hostname()) {
				for _, h := range []string{"Authorization", "X-Goog-Api-Key", "X-Api-Key", "Api-Key", "Cookie"} {
					req.Header.Del(h)
				}
			}
			return nil
		},
	}, nil
}

// MustClient returns a client or panics if misconfigured (startup use).
func MustClient(timeout time.Duration) *http.Client {
	c, err := Client(timeout)
	if err != nil {
		panic(err)
	}
	return c
}

func allowDirect() bool {
	if strings.TrimSpace(os.Getenv(AllowDirectEnv)) == "1" {
		return true
	}
	// Unit test binaries (`*.test`) use httptest servers unless a specific
	// proxy URL is explicitly injected via EnvProxyURL.
	if strings.HasSuffix(os.Args[0], ".test") && strings.TrimSpace(os.Getenv(EnvProxyURL)) == "" {
		return true
	}
	return false
}

// ProxyFor resolves the effective proxy URL for a call: an explicit non-empty
// per-service proxy wins; otherwise the platform egress proxy sandbox is used.
// In unit tests (unless EnvProxyURL is explicitly set) "" means direct mock server.
func ProxyFor(configured string) string {
	if strings.TrimSpace(configured) != "" {
		return strings.TrimSpace(configured)
	}
	if allowDirect() {
		return ""
	}
	return ProxyURL()
}

// TransportForProxy builds a raw http.Transport that connects ONLY to the given
// proxy (http/https/socks5) without resolving or dialing target hosts locally.
func TransportForProxy(proxyStr string) (*http.Transport, error) {
	pu, err := url.Parse(proxyStr)
	if err != nil || pu.Host == "" {
		return nil, fmt.Errorf("invalid proxy URL")
	}
	proxyHost := pu.Hostname()
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(pu),
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   12 * time.Second,
		ResponseHeaderTimeout: 0, // streaming callers manage their own timeouts
	}
	// For http/https proxies, all target traffic goes via CONNECT/absolute-URI to the proxy host.
	// Restrict raw dials strictly to the proxy endpoint so nothing bypasses the proxy.
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		h, _, herr := net.SplitHostPort(addr)
		if herr != nil || !strings.EqualFold(strings.TrimSuffix(h, "."), strings.TrimSuffix(proxyHost, ".")) {
			return nil, errors.New("direct dial bypassing egress proxy blocked")
		}
		d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		return d.DialContext(ctx, network, addr)
	}
	return tr, nil
}

var (
	llmTrMu    sync.Mutex
	llmTrCache = map[string]*http.Transport{}
	insecureMu sync.Mutex
	insecureTr *http.Transport
)

// CachedTransportForProxy returns a long-lived *http.Transport per proxy URL with
// keep-alive pooling (MaxIdleConnsPerHost=64, HTTP/2 enabled) so callers never open
// fresh TCP+CONNECT handshakes per model/tool request.
func CachedTransportForProxy(proxyStr string) (*http.Transport, error) {
	if strings.TrimSpace(proxyStr) == "" {
		return sharedTransport()
	}
	llmTrMu.Lock()
	defer llmTrMu.Unlock()
	if tr, ok := llmTrCache[proxyStr]; ok {
		return tr, nil
	}
	tr, err := TransportForProxy(proxyStr)
	if err != nil {
		return nil, err
	}
	tr.MaxIdleConns = 256
	tr.MaxIdleConnsPerHost = 64
	tr.ForceAttemptHTTP2 = true
	llmTrCache[proxyStr] = tr
	return tr, nil
}

// SharedInsecureTransport is one process-wide keep-alive pool for scanner HTTP
// requests (self-signed target certs allowed), always egressing via the proxy sandbox.
func SharedInsecureTransport() (*http.Transport, error) {
	insecureMu.Lock()
	defer insecureMu.Unlock()
	if insecureTr != nil {
		return insecureTr, nil
	}
	base, err := NewTransport(true)
	if err != nil {
		return nil, err
	}
	base.MaxIdleConns = 512
	base.MaxIdleConnsPerHost = 32
	insecureTr = base
	return base, nil
}
