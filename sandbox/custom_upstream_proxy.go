package sandbox

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

const (
	UpstreamProxyModeDirect  = "direct"
	UpstreamProxyModeProxy   = "proxy"
	UpstreamProxyModeBlocked = "blocked"

	UpstreamProxyFileName   = "upstream-proxy.json"
	RunnerUpstreamProxyFile = "_upstream_proxy.json"
	EnvUpstreamProxyFile    = "SAFEGUARD_UPSTREAM_PROXY_FILE"

	upstreamDialTimeout = 15 * time.Second
	maxUpstreamTries    = 3
)

// ErrProxyBlocked indicates egress is refused because global proxy isolation
// is active and no healthy upstream proxy is available.
var ErrProxyBlocked = errors.New("egress blocked: upstream proxy unavailable")

// UpstreamProxyConfig describes the runner-synchronized upstream egress proxy
// posture enforced by safeguard-egress-proxy and DockerBackend.
type UpstreamProxyConfig struct {
	Mode       string   `json:"mode"`                  // "direct" | "proxy" | "blocked"
	RotateMode string   `json:"rotate_mode,omitempty"` // "off" | "interval" | "per_request"
	Proxies    []string `json:"proxies,omitempty"`     // http/https/socks5 URLs
	Reason     string   `json:"reason,omitempty"`      // sanitized reason when blocked
}

func normalizeUpstreamProxyMode(raw string) string {
	m := strings.ToLower(strings.TrimSpace(raw))
	if m == "" {
		return UpstreamProxyModeDirect
	}
	return m
}

func normalizeUpstreamProxyConfig(cfg UpstreamProxyConfig) UpstreamProxyConfig {
	out := UpstreamProxyConfig{
		Mode:       normalizeUpstreamProxyMode(cfg.Mode),
		RotateMode: strings.ToLower(strings.TrimSpace(cfg.RotateMode)),
		Reason:     strings.TrimSpace(cfg.Reason),
	}
	if len(cfg.Proxies) > 0 {
		out.Proxies = make([]string, 0, len(cfg.Proxies))
		for _, p := range cfg.Proxies {
			if p = strings.TrimSpace(p); p != "" {
				out.Proxies = append(out.Proxies, p)
			}
		}
	}
	return out
}

// validateUpstreamProxyURL parses p without quoting credentials or raw addresses in errors.
func validateUpstreamProxyURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("upstream proxy address is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("upstream proxy address is not a valid URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5":
	case "":
		return nil, errors.New("upstream proxy address is missing a scheme")
	default:
		return nil, errors.New("unsupported upstream proxy scheme (use http, https, or socks5)")
	}
	if u.Host == "" {
		return nil, errors.New("upstream proxy address is missing a host")
	}
	return u, nil
}

// ValidateUpstreamProxyConfig checks cfg without leaking credentials or hosts.
func ValidateUpstreamProxyConfig(cfg UpstreamProxyConfig) error {
	norm := normalizeUpstreamProxyConfig(cfg)
	switch norm.Mode {
	case UpstreamProxyModeDirect, UpstreamProxyModeBlocked:
		return nil
	case UpstreamProxyModeProxy:
		if len(norm.Proxies) == 0 {
			return errors.New("upstream proxy mode requires at least one proxy URL")
		}
		for _, p := range norm.Proxies {
			if _, err := validateUpstreamProxyURL(p); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid upstream proxy mode %q", norm.Mode)
	}
}

// UpstreamProxyStore watches a runner-managed upstream-proxy.json file inside
// the egress-proxy container and enforces fail-closed upstream dialing.
type UpstreamProxyStore struct {
	path       string
	mu         sync.RWMutex
	cached     UpstreamProxyConfig
	parsed     []*url.URL
	hasMod     bool
	mod        time.Time
	size       int64
	orderMu    sync.Mutex
	order      []int // shuffled rotation cycle over parsed URLs
	orderPos   int
	trMu       sync.Mutex
	transports map[string]*http.Transport
}

// NewUpstreamProxyStore returns a store backed by path (empty -> always direct).
func NewUpstreamProxyStore(path string) *UpstreamProxyStore {
	return &UpstreamProxyStore{
		path:   strings.TrimSpace(path),
		cached: UpstreamProxyConfig{Mode: UpstreamProxyModeDirect},
	}
}

// Config loads and caches the current upstream proxy configuration.
// If the file is missing, direct mode is returned; if the file exists but
// cannot be read, parsed, or validated, it fails closed into blocked mode.
func (s *UpstreamProxyStore) Config() (UpstreamProxyConfig, error) {
	cfg, _, err := s.snapshot()
	return cfg, err
}

func (s *UpstreamProxyStore) snapshot() (UpstreamProxyConfig, []*url.URL, error) {
	if s == nil || s.path == "" {
		return UpstreamProxyConfig{Mode: UpstreamProxyModeDirect}, nil, nil
	}
	st, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.mu.Lock()
			s.cached = UpstreamProxyConfig{Mode: UpstreamProxyModeDirect}
			s.parsed = nil
			s.hasMod = false
			s.mu.Unlock()
			s.pruneTransports(nil)
			return UpstreamProxyConfig{Mode: UpstreamProxyModeDirect}, nil, nil
		}
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is unreadable",
		}, nil, nil
	}

	s.mu.RLock()
	if s.hasMod && st.ModTime().Equal(s.mod) && st.Size() == s.size {
		cfg := s.cached
		urls := s.parsed
		s.mu.RUnlock()
		return cfg, urls, nil
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	st2, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.cached = UpstreamProxyConfig{Mode: UpstreamProxyModeDirect}
			s.parsed = nil
			s.hasMod = false
			go s.pruneTransports(nil)
			return s.cached, nil, nil
		}
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is unreadable",
		}, nil, nil
	}
	if s.hasMod && st2.ModTime().Equal(s.mod) && st2.Size() == s.size {
		return s.cached, s.parsed, nil
	}

	raw, err := os.ReadFile(s.path)
	if err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is unreadable",
		}, nil, nil
	}
	var cfg UpstreamProxyConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is malformed",
		}, nil, nil
	}
	cfg = normalizeUpstreamProxyConfig(cfg)
	if err := ValidateUpstreamProxyConfig(cfg); err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is invalid",
		}, nil, nil
	}
	var urls []*url.URL
	if cfg.Mode == UpstreamProxyModeProxy {
		urls = make([]*url.URL, 0, len(cfg.Proxies))
		for _, p := range cfg.Proxies {
			u, perr := validateUpstreamProxyURL(p)
			if perr != nil {
				return UpstreamProxyConfig{
					Mode:   UpstreamProxyModeBlocked,
					Reason: "upstream proxy configuration has invalid URL",
				}, nil, nil
			}
			urls = append(urls, u)
		}
	}
	s.cached = cfg
	s.parsed = urls
	s.mod = st2.ModTime()
	s.size = st2.Size()
	s.hasMod = true
	cachedCfg, cachedURLs := s.cached, s.parsed
	go s.pruneTransports(cachedURLs)
	return cachedCfg, cachedURLs, nil
}

func (s *UpstreamProxyStore) selectCandidates(cfg UpstreamProxyConfig, urls []*url.URL) []*url.URL {
	n := len(urls)
	if n == 0 {
		return nil
	}
	if cfg.RotateMode == "per_request" && n > 1 {
		// Use a shuffled cycle (shuffle bag) instead of a fixed sequential order:
		// every n fresh connections still hit every proxy exactly once, but a short
		// retry burst does not deterministically land in one long run of blocked
		// exits. Fallback candidates (for dial failures) come from the same cycle
		// and are distinct from the primary one.
		s.orderMu.Lock()
		if len(s.order) != n {
			s.order = make([]int, n)
			for i := range s.order {
				s.order[i] = i
			}
			rand.Shuffle(n, func(i, j int) { s.order[i], s.order[j] = s.order[j], s.order[i] })
			s.orderPos = 0
		}
		if s.orderPos >= n {
			rand.Shuffle(n, func(i, j int) { s.order[i], s.order[j] = s.order[j], s.order[i] })
			s.orderPos = 0
		}
		startPos := s.orderPos
		s.orderPos++
		limit := min(n, maxUpstreamTries)
		out := make([]*url.URL, 0, limit)
		for i := 0; i < limit; i++ {
			out = append(out, urls[s.order[(startPos+i)%n]])
		}
		s.orderMu.Unlock()
		return out
	}
	return []*url.URL{urls[0]}
}

func blockedProxyError(reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "all configured upstream proxies are unavailable"
	}
	return fmt.Errorf("%w: %s", ErrProxyBlocked, reason)
}

// DialThroughUpstream opens a TCP tunnel to targetAddr via the configured
// upstream proxy without ever falling back to a direct connection.
func (s *UpstreamProxyStore) DialThroughUpstream(ctx context.Context, targetAddr string) (net.Conn, error) {
	cfg, urls, _ := s.snapshot()
	switch cfg.Mode {
	case UpstreamProxyModeBlocked:
		return nil, blockedProxyError(cfg.Reason)
	case UpstreamProxyModeDirect:
		return nil, blockedProxyError("upstream proxy store is in direct mode")
	case UpstreamProxyModeProxy:
		candidates := s.selectCandidates(cfg, urls)
		if len(candidates) == 0 {
			return nil, blockedProxyError("no valid upstream proxies configured")
		}
		var lastErr error
		for _, pu := range candidates {
			conn, err := dialViaUpstreamProxy(ctx, pu, targetAddr)
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, fmt.Errorf("%w: %w", ErrProxyBlocked, lastErr)
	default:
		return nil, blockedProxyError("unknown upstream proxy mode")
	}
}

// RoundTripPlainHTTP forwards a plain-HTTP request through the configured
// upstream proxy without ever falling back to direct dialing.
func (s *UpstreamProxyStore) RoundTripPlainHTTP(ctx context.Context, req *http.Request) (*http.Response, error) {
	cfg, urls, _ := s.snapshot()
	switch cfg.Mode {
	case UpstreamProxyModeBlocked:
		return nil, blockedProxyError(cfg.Reason)
	case UpstreamProxyModeDirect:
		return nil, blockedProxyError("upstream proxy store is in direct mode")
	case UpstreamProxyModeProxy:
		candidates := s.selectCandidates(cfg, urls)
		if len(candidates) == 0 {
			return nil, blockedProxyError("no valid upstream proxies configured")
		}
		// Never replay non-rewindable bodies across multiple proxies.
		if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
			candidates = candidates[:1]
		}
		var lastErr error
		for i, pu := range candidates {
			attemptReq := req
			if i > 0 {
				attemptReq = req.Clone(ctx)
				if req.GetBody != nil {
					body, berr := req.GetBody()
					if berr != nil {
						return nil, fmt.Errorf("%w: failed to rewind request body", ErrProxyBlocked)
					}
					attemptReq.Body = body
				}
			}
			resp, err := s.roundTripOnceViaProxy(ctx, pu, attemptReq)
			if err == nil {
				return resp, nil
			}
			lastErr = err
		}
		return nil, fmt.Errorf("%w: %w", ErrProxyBlocked, lastErr)
	default:
		return nil, blockedProxyError("unknown upstream proxy mode")
	}
}

func (s *UpstreamProxyStore) transportFor(pu *url.URL) *http.Transport {
	if pu == nil {
		return nil
	}
	key := pu.String()
	if s == nil {
		dialer := &net.Dialer{Timeout: upstreamDialTimeout, KeepAlive: 30 * time.Second}
		return &http.Transport{
			Proxy:                 http.ProxyURL(pu),
			MaxIdleConns:          128,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       60 * time.Second,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   upstreamDialTimeout,
			ResponseHeaderTimeout: upstreamDialTimeout,
		}
	}
	s.trMu.Lock()
	defer s.trMu.Unlock()
	if s.transports == nil {
		s.transports = map[string]*http.Transport{}
	}
	if tr := s.transports[key]; tr != nil {
		return tr
	}
	dialer := &net.Dialer{Timeout: upstreamDialTimeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(pu),
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       60 * time.Second,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   upstreamDialTimeout,
		ResponseHeaderTimeout: upstreamDialTimeout,
	}
	s.transports[key] = tr
	return tr
}

func (s *UpstreamProxyStore) pruneTransports(active []*url.URL) {
	if s == nil {
		return
	}
	keep := make(map[string]struct{}, len(active))
	for _, u := range active {
		if u != nil {
			keep[u.String()] = struct{}{}
		}
	}
	s.trMu.Lock()
	var stale []*http.Transport
	for k, tr := range s.transports {
		if _, ok := keep[k]; !ok {
			stale = append(stale, tr)
			delete(s.transports, k)
		}
	}
	s.trMu.Unlock()
	for _, tr := range stale {
		tr.CloseIdleConnections()
	}
}

func (s *UpstreamProxyStore) roundTripOnceViaProxy(ctx context.Context, pu *url.URL, req *http.Request) (*http.Response, error) {
	tr := s.transportFor(pu)
	r := req.WithContext(ctx)
	resp, err := tr.RoundTrip(r)
	if err != nil {
		return nil, sanitizeUpstreamErr(err)
	}
	if resp.StatusCode == http.StatusProxyAuthRequired {
		_ = resp.Body.Close()
		return nil, errors.New("upstream proxy authentication failed (407)")
	}
	return resp, nil
}

func dialViaUpstreamProxy(ctx context.Context, proxyURL *url.URL, targetAddr string) (net.Conn, error) {
	if proxyURL == nil || proxyURL.Host == "" {
		return nil, errors.New("invalid upstream proxy URL")
	}
	dctx, cancel := context.WithTimeout(ctx, upstreamDialTimeout)
	defer cancel()

	scheme := strings.ToLower(proxyURL.Scheme)
	if scheme == "socks5" {
		var auth *proxy.Auth
		if proxyURL.User != nil {
			pass, _ := proxyURL.User.Password()
			auth = &proxy.Auth{
				User:     proxyURL.User.Username(),
				Password: pass,
			}
		}
		dialer := &net.Dialer{Timeout: upstreamDialTimeout, KeepAlive: 30 * time.Second}
		sd, err := proxy.SOCKS5("tcp", proxyURL.Host, auth, dialer)
		if err != nil {
			return nil, sanitizeUpstreamErr(err)
		}
		dc, ok := sd.(interface {
			DialContext(ctx context.Context, network, addr string) (net.Conn, error)
		})
		if !ok {
			return nil, errors.New("SOCKS5 dialer missing DialContext")
		}
		conn, err := dc.DialContext(dctx, "tcp", targetAddr)
		if err != nil {
			if conn != nil {
				_ = conn.Close()
			}
			return nil, sanitizeUpstreamErr(err)
		}
		return conn, nil
	}

	dialer := &net.Dialer{Timeout: upstreamDialTimeout, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(dctx, "tcp", proxyURL.Host)
	if err != nil {
		return nil, sanitizeUpstreamErr(err)
	}
	if scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname()})
		if err := tlsConn.HandshakeContext(dctx); err != nil {
			_ = conn.Close()
			return nil, sanitizeUpstreamErr(err)
		}
		conn = tlsConn
	}

	connectReq := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		pass, _ := proxyURL.User.Password()
		creds := proxyURL.User.Username() + ":" + pass
		connectReq.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)))
	}

	type connectRes struct {
		br   *bufio.Reader
		resp *http.Response
		err  error
	}
	ch := make(chan connectRes, 1)
	go func() {
		if err := connectReq.Write(conn); err != nil {
			ch <- connectRes{err: err}
			return
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, connectReq)
		ch <- connectRes{br: br, resp: resp, err: err}
	}()

	var res connectRes
	select {
	case <-dctx.Done():
		_ = conn.Close()
		<-ch
		return nil, sanitizeUpstreamErr(dctx.Err())
	case res = <-ch:
	}

	if res.err != nil {
		_ = conn.Close()
		return nil, sanitizeUpstreamErr(res.err)
	}
	if res.resp != nil && res.resp.Body != nil {
		_ = res.resp.Body.Close()
	}
	if res.resp == nil {
		_ = conn.Close()
		return nil, errors.New("upstream proxy returned empty CONNECT response")
	}
	if res.resp.StatusCode == http.StatusProxyAuthRequired {
		_ = conn.Close()
		return nil, errors.New("upstream proxy authentication failed (407)")
	}
	if res.resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("upstream proxy CONNECT failed (HTTP %d)", res.resp.StatusCode)
	}
	if res.br != nil && res.br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: res.br}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

// sanitizeUpstreamErr strips host/URL/credential details and maps network failures
// into fixed diagnostic reasons.
func sanitizeUpstreamErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("upstream proxy timed out")
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "407") || strings.Contains(low, "proxy authentication required"):
		return errors.New("upstream proxy authentication failed (407)")
	case strings.Contains(low, "socks"):
		return errors.New("SOCKS5 upstream proxy handshake or auth failed")
	case strings.Contains(low, "connection refused"):
		return errors.New("upstream proxy connection refused")
	case strings.Contains(low, "no such host"):
		return errors.New("upstream proxy host DNS lookup failed")
	case strings.Contains(low, "tls:") || strings.Contains(low, "x509:"):
		return errors.New("TLS handshake failed with upstream proxy")
	default:
		return errors.New("upstream proxy connection failed")
	}
}

func writeUpstreamProxyFile(path string, cfg UpstreamProxyConfig, chownWorker bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("upstream proxy file path is empty")
	}
	norm := normalizeUpstreamProxyConfig(cfg)
	if err := ValidateUpstreamProxyConfig(norm); err != nil {
		return err
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".upstream-proxy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if chownWorker {
		_ = os.Chown(tmpName, WorkerUID, WorkerGID)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	success = true
	return nil
}

func loadRunnerUpstreamProxyConfig(auditRoot string) UpstreamProxyConfig {
	if strings.TrimSpace(auditRoot) == "" {
		return UpstreamProxyConfig{Mode: UpstreamProxyModeDirect}
	}
	p := filepath.Join(auditRoot, RunnerUpstreamProxyFile)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return UpstreamProxyConfig{Mode: UpstreamProxyModeDirect}
		}
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "persisted upstream proxy config unreadable",
		}
	}
	var cfg UpstreamProxyConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "persisted upstream proxy config malformed",
		}
	}
	cfg = normalizeUpstreamProxyConfig(cfg)
	if err := ValidateUpstreamProxyConfig(cfg); err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "persisted upstream proxy config invalid",
		}
	}
	return cfg
}
