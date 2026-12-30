package sandbox

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
)

// ErrProxyBlocked indicates egress is refused because global proxy isolation
// is active and no healthy upstream proxy is available.
var ErrProxyBlocked = errors.New("egress blocked: upstream proxy unavailable")

// UpstreamProxyConfig describes the runner-synchronized upstream egress proxy
// posture enforced by safeguard-egress-proxy and DockerBackend.
type UpstreamProxyConfig struct {
	Mode           string   `json:"mode"`                      // "direct" | "proxy" | "blocked"
	RotateMode     string   `json:"rotate_mode,omitempty"`     // "off" | "interval" | "per_request" | "sticky"
	Proxies        []string `json:"proxies,omitempty"`         // http/https/socks5 URLs
	ProxyIDs       []string `json:"proxy_ids,omitempty"`       // opaque ids parallel to Proxies (audit/health only)
	PrivateProxies []string `json:"private_proxies,omitempty"` // optional private/VPC egress proxy URLs
	Reason         string   `json:"reason,omitempty"`          // sanitized reason when blocked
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
	if len(cfg.ProxyIDs) == len(out.Proxies) && len(cfg.ProxyIDs) > 0 {
		out.ProxyIDs = make([]string, len(cfg.ProxyIDs))
		for i, id := range cfg.ProxyIDs {
			out.ProxyIDs[i] = strings.TrimSpace(id)
		}
	}
	if len(cfg.PrivateProxies) > 0 {
		out.PrivateProxies = make([]string, 0, len(cfg.PrivateProxies))
		for _, p := range cfg.PrivateProxies {
			if p = strings.TrimSpace(p); p != "" {
				out.PrivateProxies = append(out.PrivateProxies, p)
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
	case UpstreamProxyModeProxy:
		if len(norm.Proxies) == 0 {
			return errors.New("upstream proxy mode requires at least one proxy URL")
		}
		for _, p := range norm.Proxies {
			if _, err := validateUpstreamProxyURL(p); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("invalid upstream proxy mode %q", norm.Mode)
	}
	for _, p := range norm.PrivateProxies {
		if _, err := validateUpstreamProxyURL(p); err != nil {
			return err
		}
	}
	return nil
}

// UpstreamProxyStore watches a runner-managed upstream-proxy.json file inside
// the egress-proxy container and enforces fail-closed upstream dialing.
type UpstreamProxyStore struct {
	path           string
	private        bool
	mu             sync.RWMutex
	cached         UpstreamProxyConfig
	parsed         []*url.URL
	cachedIDs      []string
	hasMod         bool
	mod            time.Time
	size           int64
	orderMu        sync.Mutex
	order          []int // shuffled rotation cycle over parsed URLs
	orderPos       int
	healthMu       sync.Mutex
	health         map[string]map[int]*upstreamHealthState
	globalCooldown map[int]time.Time
	affinity       map[string]upstreamAffinity
	trMu           sync.Mutex
	transports     map[string]*http.Transport
}

// NewUpstreamProxyStore returns a store backed by path (empty -> always direct).
func NewUpstreamProxyStore(path string) *UpstreamProxyStore {
	return &UpstreamProxyStore{
		path:   strings.TrimSpace(path),
		cached: UpstreamProxyConfig{Mode: UpstreamProxyModeDirect},
	}
}

// NewPrivateUpstreamProxyStore returns a store that reads the same config
// file's private_proxies list. No private proxy configured is direct (callers
// fall back to the public path); an invalid private list fails closed.
func NewPrivateUpstreamProxyStore(path string) *UpstreamProxyStore {
	return &UpstreamProxyStore{
		path:    strings.TrimSpace(path),
		private: true,
		cached:  UpstreamProxyConfig{Mode: UpstreamProxyModeDirect},
	}
}

// Config loads and caches the current upstream proxy configuration.
// If the file is missing, direct mode is returned; if the file exists but
// cannot be read, parsed, or validated, it fails closed into blocked mode.
func (s *UpstreamProxyStore) Config() (UpstreamProxyConfig, error) {
	cfg, _, _, err := s.snapshotFull()
	return cfg, err
}

func makeDirectConfig() UpstreamProxyConfig {
	return UpstreamProxyConfig{Mode: UpstreamProxyModeDirect}
}

func alignProxyIDs(ids []string, n int) []string {
	if len(ids) != n || n == 0 {
		return nil
	}
	out := make([]string, n)
	for i, id := range ids {
		out[i] = strings.TrimSpace(id)
	}
	return out
}

func (s *UpstreamProxyStore) snapshotFull() (UpstreamProxyConfig, []*url.URL, []string, error) {
	if s == nil || s.path == "" {
		return makeDirectConfig(), nil, nil, nil
	}
	st, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.mu.Lock()
			s.cached = makeDirectConfig()
			s.parsed = nil
			s.cachedIDs = nil
			s.hasMod = false
			s.mu.Unlock()
			s.resetRoutingState()
			s.pruneTransports(nil)
			return makeDirectConfig(), nil, nil, nil
		}
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is unreadable",
		}, nil, nil, nil
	}

	s.mu.RLock()
	if s.hasMod && st.ModTime().Equal(s.mod) && st.Size() == s.size {
		cfg := s.cached
		urls := s.parsed
		ids := s.cachedIDs
		s.mu.RUnlock()
		return cfg, urls, ids, nil
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	st2, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.cached = makeDirectConfig()
			s.parsed = nil
			s.cachedIDs = nil
			s.hasMod = false
			s.mu.Unlock()
			s.resetRoutingState()
			s.pruneTransports(nil)
			s.mu.Lock()
			return makeDirectConfig(), nil, nil, nil
		}
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is unreadable",
		}, nil, nil, nil
	}
	if s.hasMod && st2.ModTime().Equal(s.mod) && st2.Size() == s.size {
		return s.cached, s.parsed, s.cachedIDs, nil
	}

	raw, err := os.ReadFile(s.path)
	if err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is unreadable",
		}, nil, nil, nil
	}
	var base UpstreamProxyConfig
	if err := json.Unmarshal(raw, &base); err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is malformed",
		}, nil, nil, nil
	}
	base = normalizeUpstreamProxyConfig(base)
	if err := ValidateUpstreamProxyConfig(base); err != nil {
		return UpstreamProxyConfig{
			Mode:   UpstreamProxyModeBlocked,
			Reason: "upstream proxy configuration is invalid",
		}, nil, nil, nil
	}

	var effective UpstreamProxyConfig
	var rawURLs []string
	if s.private {
		if len(base.PrivateProxies) == 0 {
			effective = makeDirectConfig()
		} else {
			effective = UpstreamProxyConfig{
				Mode:       UpstreamProxyModeProxy,
				RotateMode: "off",
				Proxies:    append([]string(nil), base.PrivateProxies...),
			}
			rawURLs = base.PrivateProxies
		}
	} else {
		effective = base
		if base.Mode == UpstreamProxyModeProxy {
			rawURLs = base.Proxies
		}
	}
	var urls []*url.URL
	if effective.Mode == UpstreamProxyModeProxy {
		urls = make([]*url.URL, 0, len(rawURLs))
		for _, p := range rawURLs {
			u, perr := validateUpstreamProxyURL(p)
			if perr != nil {
				return UpstreamProxyConfig{
					Mode:   UpstreamProxyModeBlocked,
					Reason: "upstream proxy configuration has invalid URL",
				}, nil, nil, nil
			}
			urls = append(urls, u)
		}
	}
	var ids []string
	if !s.private && effective.Mode == UpstreamProxyModeProxy {
		ids = alignProxyIDs(base.ProxyIDs, len(urls))
	}
	s.cached = effective
	s.parsed = urls
	s.cachedIDs = ids
	s.mod = st2.ModTime()
	s.size = st2.Size()
	s.hasMod = true
	s.resetRoutingState()
	cachedCfg, cachedURLs, cachedIDs := s.cached, s.parsed, s.cachedIDs
	go s.pruneTransports(cachedURLs)
	return cachedCfg, cachedURLs, cachedIDs, nil
}

func (s *UpstreamProxyStore) selectCandidates(cfg UpstreamProxyConfig, urls []*url.URL) []*url.URL {
	cands := s.pickCandidates(cfg, urls, nil, "")
	if len(cands) == 0 {
		return nil
	}
	out := make([]*url.URL, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.url)
	}
	return out
}

func blockedProxyError(reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "all configured upstream proxies are unavailable"
	}
	return fmt.Errorf("%w: %s", ErrProxyBlocked, reason)
}

// DialThroughUpstreamMeta opens a TCP tunnel to targetAddr via the configured
// upstream proxy without ever falling back to a direct connection.
func (s *UpstreamProxyStore) DialThroughUpstreamMeta(ctx context.Context, targetAddr string) (net.Conn, UpstreamMeta, error) {
	cfg, urls, ids, _ := s.snapshotFull()
	switch cfg.Mode {
	case UpstreamProxyModeBlocked:
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamBlocked}, blockedProxyError(cfg.Reason)
	case UpstreamProxyModeDirect:
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamBlocked}, blockedProxyError("upstream proxy store is in direct mode")
	case UpstreamProxyModeProxy:
		candidates := s.pickCandidates(cfg, urls, ids, targetAddr)
		if len(candidates) == 0 {
			return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamCooldown},
				newUpstreamProxyError(EgressErrorUpstreamCooldown, "", 0, targetAddr, errors.New("all upstream proxies are temporarily unavailable for this target"))
		}
		return s.dialCandidatesHedged(ctx, targetAddr, candidates)
	default:
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamBlocked}, blockedProxyError("unknown upstream proxy mode")
	}
}

// DialThroughUpstream opens a tunnel and returns only the connection and error.
func (s *UpstreamProxyStore) DialThroughUpstream(ctx context.Context, targetAddr string) (net.Conn, error) {
	conn, _, err := s.DialThroughUpstreamMeta(ctx, targetAddr)
	return conn, err
}

// RoundTripPlainHTTPMeta forwards a plain-HTTP request through the configured
// upstream proxy without ever falling back to direct dialing.
func (s *UpstreamProxyStore) RoundTripPlainHTTPMeta(ctx context.Context, req *http.Request) (*http.Response, UpstreamMeta, error) {
	cfg, urls, ids, _ := s.snapshotFull()
	switch cfg.Mode {
	case UpstreamProxyModeBlocked:
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamBlocked}, blockedProxyError(cfg.Reason)
	case UpstreamProxyModeDirect:
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamBlocked}, blockedProxyError("upstream proxy store is in direct mode")
	case UpstreamProxyModeProxy:
		target := ""
		if req != nil {
			if req.URL != nil && req.URL.Host != "" {
				target = req.URL.Host
			} else if req.Host != "" {
				target = req.Host
			}
		}
		candidates := s.pickCandidates(cfg, urls, ids, target)
		if len(candidates) == 0 {
			return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamCooldown},
				newUpstreamProxyError(EgressErrorUpstreamCooldown, "", 0, target, errors.New("all upstream proxies are temporarily unavailable for this target"))
		}
		// Never replay non-rewindable bodies across multiple proxies.
		if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
			candidates = candidates[:1]
		}
		targetKey := normalizeUpstreamTarget(target)
		totalCtx, cancel := context.WithTimeout(ctx, upstreamTotalTimeout)
		remaining := candidates
		for len(remaining) > 0 {
			resp, winner, meta, err := s.roundTripCandidatesHedged(totalCtx, req, targetKey, remaining)
			if err != nil {
				cancel()
				return nil, meta, err
			}
			if resp.StatusCode == http.StatusTooManyRequests && len(remaining) > 1 &&
				(req.Body == nil || req.Body == http.NoBody || req.GetBody != nil) {
				s.recordRateLimit(winner.idx, targetKey)
				if resp.Body != nil {
					_ = resp.Body.Close()
				}
				next := make([]upstreamCandidate, 0, len(remaining)-1)
				for _, c := range remaining {
					if c.idx != winner.idx {
						next = append(next, c)
					}
				}
				remaining = next
				if len(remaining) == 0 {
					break
				}
				continue
			}
			resp.Body = &bodyCancelOnClose{ReadCloser: resp.Body, cancel: cancel}
			return resp, meta, nil
		}
		cancel()
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamCooldown},
			newUpstreamProxyError(EgressErrorUpstreamCooldown, "", len(candidates), target, errors.New("all upstream proxies returned HTTP 429"))
	default:
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamBlocked}, blockedProxyError("unknown upstream proxy mode")
	}
}

// RoundTripPlainHTTP forwards a plain-HTTP request and returns the response.
func (s *UpstreamProxyStore) RoundTripPlainHTTP(ctx context.Context, req *http.Request) (*http.Response, error) {
	resp, _, err := s.RoundTripPlainHTTPMeta(ctx, req)
	return resp, err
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
	// A shared egress router returns its sanitized upstream failure with this
	// header on otherwise successful plain-HTTP proxy responses. Turn it back
	// into a typed error so sidecar audit/error mapping stays accurate.
	if resp.StatusCode >= 500 {
		if code := strings.TrimSpace(resp.Header.Get(EgressErrorHeader)); code != "" {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			msg := strings.TrimSpace(string(body))
			if msg == "" {
				msg = "upstream egress router error"
			}
			return nil, &UpstreamProxyError{
				Code: code,
				Err:  fmt.Errorf("%w: %s", ErrProxyBlocked, msg),
			}
		}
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
	if existing, rerr := os.ReadFile(path); rerr == nil && string(existing) == string(raw) {
		return nil
	}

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

type bodyCancelOnClose struct {
	io.ReadCloser
	cancel func()
}

func (b *bodyCancelOnClose) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}
