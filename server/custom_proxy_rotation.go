package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
	"github.com/telagod/safeguard/traffic"
)

const (
	settingProxyPoolRotateMode        = "proxy_pool_rotate_mode"
	settingProxyPoolRotateIntervalSec = "proxy_pool_rotate_interval_sec"
	settingProxyPoolSkipUnhealthy     = "proxy_pool_skip_unhealthy"

	proxyRotateModeOff        = "off"
	proxyRotateModeInterval   = "interval"
	proxyRotateModePerRequest = "per_request"
	proxyRotateModeSticky     = "sticky"

	defaultProxyRotateIntervalSec = 300
	minProxyRotateIntervalSec     = 30
	maxProxyRotateIntervalSec     = 86400
	proxyRotateTickInterval       = 10 * time.Second
	proxyWatchdogInterval         = 60 * time.Second
	proxyHealthCacheTTL           = 5 * time.Minute
	proxyRecheckCooldown          = 30 * time.Second
	proxyCheckAllConcurrency      = 4
)

// ErrProxyUnavailable indicates global proxy or proxy pool IP isolation is active
// and every configured proxy is currently unavailable (fail-closed, no direct fallback).
var ErrProxyUnavailable = errors.New("all configured proxies are unavailable")

// ProxyIsolationStatus summarizes the effective egress isolation posture.
type ProxyIsolationStatus struct {
	Configured bool   `json:"configured"`
	Status     string `json:"status"` // "direct" | "healthy" | "unverified" | "unavailable"
	Error      string `json:"error,omitempty"`
}

// ProxyPoolRotationConfig holds multi-IP proxy pool rotation settings persisted in settings.
type ProxyPoolRotationConfig struct {
	Mode          string `json:"proxy_pool_rotate_mode"`
	IntervalSec   int    `json:"proxy_pool_rotate_interval_sec"`
	SkipUnhealthy bool   `json:"proxy_pool_skip_unhealthy"`
}

func defaultProxyPoolRotationConfig() ProxyPoolRotationConfig {
	return ProxyPoolRotationConfig{
		Mode:          proxyRotateModeOff,
		IntervalSec:   defaultProxyRotateIntervalSec,
		SkipUnhealthy: true,
	}
}

func validateProxyPoolRotationConfig(cfg ProxyPoolRotationConfig) (ProxyPoolRotationConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = proxyRotateModeOff
	}
	switch mode {
	case proxyRotateModeOff, proxyRotateModeInterval, proxyRotateModePerRequest, proxyRotateModeSticky:
	default:
		return ProxyPoolRotationConfig{}, fmt.Errorf("proxy_pool_rotate_mode must be %q, %q, %q or %q", proxyRotateModeOff, proxyRotateModeInterval, proxyRotateModePerRequest, proxyRotateModeSticky)
	}
	if cfg.IntervalSec == 0 {
		cfg.IntervalSec = defaultProxyRotateIntervalSec
	}
	if cfg.IntervalSec < minProxyRotateIntervalSec || cfg.IntervalSec > maxProxyRotateIntervalSec {
		return ProxyPoolRotationConfig{}, fmt.Errorf("proxy_pool_rotate_interval_sec must be between %d and %d", minProxyRotateIntervalSec, maxProxyRotateIntervalSec)
	}
	cfg.Mode = mode
	return cfg, nil
}

// ProxyPoolRotationConfig returns the stored proxy pool rotation settings with defaults.
func (m *Manager) ProxyPoolRotationConfig() ProxyPoolRotationConfig {
	def := defaultProxyPoolRotationConfig()
	if m == nil || m.pg == nil {
		return def
	}
	if v, ok, err := m.pg.GetSettingCached(settingProxyPoolRotateMode, 3*time.Second); err == nil && ok {
		mode := strings.ToLower(strings.TrimSpace(v))
		if mode == proxyRotateModeOff || mode == proxyRotateModeInterval || mode == proxyRotateModePerRequest {
			def.Mode = mode
		}
	}
	if v, ok, err := m.pg.GetSettingCached(settingProxyPoolRotateIntervalSec, 3*time.Second); err == nil && ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= minProxyRotateIntervalSec && n <= maxProxyRotateIntervalSec {
			def.IntervalSec = n
		}
	}
	if v, ok, err := m.pg.GetSettingCached(settingProxyPoolSkipUnhealthy, 3*time.Second); err == nil && ok {
		def.SkipUnhealthy = v == "true" || v == "1"
	}
	return def
}

// SetProxyPoolRotationConfig validates and persists proxy pool rotation settings.
func (m *Manager) SetProxyPoolRotationConfig(cfg ProxyPoolRotationConfig) error {
	norm, err := validateProxyPoolRotationConfig(cfg)
	if err != nil {
		return err
	}
	if m == nil || m.pg == nil {
		return fmt.Errorf("database unavailable")
	}
	if err := m.pg.SetSetting(settingProxyPoolRotateMode, norm.Mode); err != nil {
		return err
	}
	if err := m.pg.SetSetting(settingProxyPoolRotateIntervalSec, strconv.Itoa(norm.IntervalSec)); err != nil {
		return err
	}
	return m.pg.SetBool(settingProxyPoolSkipUnhealthy, norm.SkipUnhealthy)
}

// classifyProxyProbeError maps Go HTTP/SOCKS/TLS transport errors into fixed
// sanitized diagnostic strings without exposing hostnames or credentials.
func classifyProxyProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "proxy did not respond within 15s"
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "proxy authentication required") || strings.Contains(low, "407"):
		// Keep exact string compatibility with TestTestGlobalProxyMapsProxyAuthRequired.
		return "proxy authentication failed"
	case strings.Contains(low, "connection refused"):
		return "proxy connection refused"
	case strings.Contains(low, "no such host"):
		return "proxy host DNS lookup failed"
	case strings.Contains(low, "socks"):
		return "SOCKS5 proxy handshake/auth failed"
	case strings.Contains(low, "tls:") || strings.Contains(low, "x509:"):
		return "TLS handshake failed through proxy"
	default:
		return "could not connect through the proxy"
	}
}

// probeProxyAddress checks connectivity and detects the egress IP through rawProxy.
// Raw proxy URLs, credentials, and raw transport errors are never returned.
func probeProxyAddress(ctx context.Context, rawProxy string) (ok bool, latencyMS int64, ip string, errMsg string) {
	proxy := strings.TrimSpace(rawProxy)
	if proxy == "" {
		return false, 0, "", "no proxy configured"
	}
	pu, err := traffic.ValidateProxyURL(proxy)
	if err != nil {
		return false, 0, "", "invalid proxy address: use http://, https:// or socks5://host:port"
	}
	tr := &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, globalProxyTestURL, nil)
	if err != nil {
		return false, 0, "", "failed to create probe request"
	}
	start := time.Now()
	resp, err := (&http.Client{Transport: tr}).Do(req)
	latencyMS = time.Since(start).Milliseconds()
	if err != nil {
		return false, latencyMS, "", classifyProxyProbeError(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusProxyAuthRequired {
			return false, latencyMS, "", "proxy authentication failed"
		}
		return false, latencyMS, "", "unexpected response: " + resp.Status
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(string(body))); err == nil {
		ip = addr.String()
	}
	return true, latencyMS, ip, ""
}

// proxyProbeTimeout bounds one proxy health probe.
var proxyProbeTimeout = 15 * time.Second

// proxyProbeFn performs one connectivity probe; tests may replace it.
var proxyProbeFn = probeProxyAddress

// probeProxy runs one probe under its own timeout so a slow or dead proxy can
// never expire a deadline shared with other pool entries.
func probeProxy(ctx context.Context, rawProxy string) (ok bool, latencyMS int64, ip string, errMsg string) {
	pctx, cancel := context.WithTimeout(ctx, proxyProbeTimeout)
	defer cancel()
	return proxyProbeFn(pctx, rawProxy)
}

type proxyProbeOutcome struct {
	entry   db.ProxyPoolEntry
	skipped bool // parent context ended before this entry was probed; keep prior state
	ok      bool
	ip      string
	errMsg  string
}

// probeProxyEntries probes entries concurrently, each with its own per-probe
// timeout inside probeProxyAddress. The parent context bounds the overall work
// only when the server itself is shutting down: an expired probe never poisons
// the other entries, and unstarted entries are marked skipped instead of being
// recorded as health-check failures.
func probeProxyEntries(ctx context.Context, entries []db.ProxyPoolEntry) []proxyProbeOutcome {
	outcomes := make([]proxyProbeOutcome, len(entries))
	if len(entries) == 0 {
		return outcomes
	}
	sem := make(chan struct{}, proxyCheckAllConcurrency)
	var wg sync.WaitGroup
	for i, e := range entries {
		outcomes[i].entry = e
		wg.Add(1)
		go func(idx int, item db.ProxyPoolEntry) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				outcomes[idx].skipped = true
				outcomes[idx].errMsg = classifyProxyProbeError(ctx.Err())
				return
			}
			ok, _, ip, errMsg := probeProxy(ctx, item.Address)
			outcomes[idx].ok = ok
			outcomes[idx].ip = ip
			outcomes[idx].errMsg = errMsg
		}(i, e)
	}
	wg.Wait()
	return outcomes
}

// staleProxyPoolEntries returns enabled entries whose health is unknown or older
// than ttl. Used by the periodic refresh so stale failures recover automatically
// instead of excluding working proxies forever.
func staleProxyPoolEntries(entries []db.ProxyPoolEntry, now time.Time, ttl time.Duration) []db.ProxyPoolEntry {
	out := make([]db.ProxyPoolEntry, 0, len(entries))
	for _, e := range entries {
		if !e.Enabled {
			continue
		}
		if e.LastCheckAt != nil && now.Sub(*e.LastCheckAt) < ttl {
			continue
		}
		out = append(out, e)
	}
	return out
}

// filterEligibleProxyEntries selects enabled entries eligible for routing or rotation.
// Fails closed (returns nil) if no enabled entry exists OR if every enabled entry
// has failed its latest health check.
func filterEligibleProxyEntries(entries []db.ProxyPoolEntry, skipUnhealthy bool) []db.ProxyPoolEntry {
	enabled := make([]db.ProxyPoolEntry, 0, len(entries))
	hasHealthyOrUntested := false
	for _, e := range entries {
		if !e.Enabled {
			continue
		}
		enabled = append(enabled, e)
		if e.LastCheckOK == nil || *e.LastCheckOK {
			hasHealthyOrUntested = true
		}
	}
	if len(enabled) == 0 || !hasHealthyOrUntested {
		return nil
	}
	if !skipUnhealthy {
		return enabled
	}
	healthy := make([]db.ProxyPoolEntry, 0, len(enabled))
	for _, e := range enabled {
		if e.LastCheckOK == nil || *e.LastCheckOK {
			healthy = append(healthy, e)
		}
	}
	return healthy
}

// selectNextProxyPoolCandidate selects the next enabled pool entry in rotation order.
// Returns eligibleCount (number of candidates under the current health policy) and hasCandidate.
func selectNextProxyPoolCandidate(entries []db.ProxyPoolEntry, skipUnhealthy bool) (next db.ProxyPoolEntry, eligibleCount int, hasCandidate bool) {
	candidates := filterEligibleProxyEntries(entries, skipUnhealthy)
	if len(candidates) == 0 {
		return db.ProxyPoolEntry{}, 0, false
	}
	activeIdx := -1
	for i, c := range candidates {
		if c.Active {
			activeIdx = i
			break
		}
	}
	if activeIdx < 0 {
		return candidates[0], len(candidates), true
	}
	return candidates[(activeIdx+1)%len(candidates)], len(candidates), true
}

func eligiblePerRequestProxyURLs(entries []db.ProxyPoolEntry, skipUnhealthy bool) []*url.URL {
	urls, _, _ := eligibleProxyRunnerList(entries, skipUnhealthy)
	return urls
}

// eligibleProxyRunnerList returns valid urls plus their raw strings and opaque
// pool ids in the same order. ProxyIDs let the sandbox router/audit identify a
// failing pool entry without ever logging its address or credentials.
func eligibleProxyRunnerList(entries []db.ProxyPoolEntry, skipUnhealthy bool) ([]*url.URL, []string, []string) {
	candidates := filterEligibleProxyEntries(entries, skipUnhealthy)
	urls := make([]*url.URL, 0, len(candidates))
	raw := make([]string, 0, len(candidates))
	ids := make([]string, 0, len(candidates))
	for _, c := range candidates {
		u, err := traffic.ValidateProxyURL(c.Address)
		if err != nil {
			continue
		}
		urls = append(urls, u)
		raw = append(raw, u.String())
		ids = append(ids, strconv.FormatInt(c.ID, 10))
	}
	return urls, raw, ids
}

func newStickyProxyPicker(urls []*url.URL) func(*http.Request) (*url.URL, error) {
	var mu sync.Mutex
	assigned := map[string]int{}
	var seq uint64
	return func(req *http.Request) (*url.URL, error) {
		if len(urls) == 0 {
			return nil, errors.New("no healthy proxy pool entries available")
		}
		if len(urls) == 1 {
			return urls[0], nil
		}
		host := ""
		if req != nil {
			if req.URL != nil {
				host = strings.ToLower(req.URL.Hostname())
			}
			if host == "" {
				host = strings.ToLower(req.Host)
			}
		}
		if host == "" {
			host = "_"
		}
		mu.Lock()
		defer mu.Unlock()
		if idx, ok := assigned[host]; ok && idx < len(urls) {
			return urls[idx], nil
		}
		if len(assigned) > 2048 {
			clear(assigned)
		}
		idx := int(seq % uint64(len(urls)))
		seq++
		assigned[host] = idx
		return urls[idx], nil
	}
}

func proxyAddrFingerprint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

type upstreamProxySyncClient interface {
	SetUpstreamProxy(ctx context.Context, cfg sandbox.UpstreamProxyConfig) error
}

type proxyPoolRotator struct {
	s *Server

	mu              sync.Mutex
	lastRotatedAt   time.Time
	entryErrors     map[int64]string
	manualHash      string
	manualCheckedAt time.Time
	manualOK        *bool
	manualErr       string
	lastWatchdogAt  time.Time

	rotateMu        sync.Mutex
	syncMu          sync.Mutex
	runnerSyncMu    sync.Mutex
	probeMu         sync.Mutex
	refreshMu       sync.Mutex
	rrCounter       atomic.Uint64
	configGen       atomic.Uint64
	syncedRunnerGen atomic.Uint64
}

func newProxyPoolRotator(s *Server) *proxyPoolRotator {
	return &proxyPoolRotator{
		s:             s,
		lastRotatedAt: time.Now(),
		entryErrors:   map[int64]string{},
	}
}

func (s *Server) initCustomProxyRotation() {
	if s == nil || s.m == nil {
		return
	}
	s.proxyRotator = newProxyPoolRotator(s)
	s.proxyRotator.Sync()
	if s.engine != nil {
		s.engine.SetProxyCheck(s.checkProxyIsolationForEngine)
	}
	agent.SetProxyIsolationGuard(&agent.ProxyIsolationGuard{
		IsConfigured:  s.m.IsProxyIsolationActive,
		Check:         s.checkProxyIsolationForTool,
		OnUnavailable: s.pauseTaskForProxyUnavailable,
	})
	if s.m.enrich != nil {
		s.m.enrich.SetProxyGuard(s.checkProxyIsolationForTool)
	}
	if s.ctx != nil {
		go s.proxyRotator.verifyOnStartup(s.ctx)
		go s.proxyRotator.loop(s.ctx)
	}
}

func (s *Server) syncCustomProxyRotation() {
	if s != nil && s.proxyRotator != nil {
		s.proxyRotator.Sync()
	}
}

func (r *proxyPoolRotator) SetEntryError(id int64, ok bool, errMsg string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if ok || strings.TrimSpace(errMsg) == "" {
		delete(r.entryErrors, id)
	} else {
		r.entryErrors[id] = strings.TrimSpace(errMsg)
	}
	r.mu.Unlock()
}

func (r *proxyPoolRotator) EntryLastError(id int64) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entryErrors[id]
}

func (r *proxyPoolRotator) RecordManualProxyCheck(raw string, ok bool, errMsg string) {
	if r == nil {
		return
	}
	fp := proxyAddrFingerprint(raw)
	if fp == "" {
		return
	}
	okVal := ok
	r.mu.Lock()
	r.manualHash = fp
	r.manualCheckedAt = time.Now()
	r.manualOK = &okVal
	if ok {
		r.manualErr = ""
	} else {
		r.manualErr = strings.TrimSpace(errMsg)
	}
	r.mu.Unlock()
}

func (r *proxyPoolRotator) ClearManualProxyCheckIfChanged(raw string) {
	if r == nil {
		return
	}
	fp := proxyAddrFingerprint(raw)
	r.mu.Lock()
	if fp == "" || r.manualHash != fp {
		r.manualHash = ""
		r.manualCheckedAt = time.Time{}
		r.manualOK = nil
		r.manualErr = ""
	}
	r.mu.Unlock()
}

func (r *proxyPoolRotator) IsolationStatus() ProxyIsolationStatus {
	if r == nil || r.s == nil || r.s.m == nil {
		return ProxyIsolationStatus{Status: "direct"}
	}
	cfg := r.s.m.ProxyPoolRotationConfig()
	globalProxy := strings.TrimSpace(r.s.m.GlobalProxy())
	var entries []db.ProxyPoolEntry
	var listErr error
	if r.s.m.pg != nil {
		entries, listErr = r.s.m.pg.ListProxyPool()
	}
	return r.computeIsolationStatus(cfg, globalProxy, entries, listErr)
}

func (r *proxyPoolRotator) computeIsolationStatus(cfg ProxyPoolRotationConfig, globalProxy string, entries []db.ProxyPoolEntry, listErr error) ProxyIsolationStatus {
	hasActiveEntry := false
	for _, e := range entries {
		if e.Active {
			hasActiveEntry = true
			break
		}
	}
	poolMode := hasActiveEntry || cfg.Mode != proxyRotateModeOff
	configured := globalProxy != "" || poolMode
	if !configured {
		return ProxyIsolationStatus{Configured: false, Status: "direct"}
	}
	if listErr != nil && poolMode {
		return ProxyIsolationStatus{
			Configured: true,
			Status:     "unavailable",
			Error:      "failed to read proxy pool",
		}
	}
	if poolMode {
		enabledCount := 0
		hasHealthy := false
		var firstErr string
		r.mu.Lock()
		for _, e := range entries {
			if !e.Enabled {
				continue
			}
			enabledCount++
			if e.LastCheckOK != nil && *e.LastCheckOK {
				hasHealthy = true
			} else if e.LastCheckOK != nil && !*e.LastCheckOK && firstErr == "" {
				firstErr = r.entryErrors[e.ID]
			}
		}
		r.mu.Unlock()
		if enabledCount == 0 {
			return ProxyIsolationStatus{
				Configured: true,
				Status:     "unavailable",
				Error:      "no enabled proxy pool entries configured",
			}
		}
		eligible := filterEligibleProxyEntries(entries, cfg.SkipUnhealthy)
		if len(eligible) == 0 {
			if firstErr == "" {
				firstErr = "all enabled proxies failed health check"
			}
			return ProxyIsolationStatus{
				Configured: true,
				Status:     "unavailable",
				Error:      firstErr,
			}
		}
		if hasHealthy {
			return ProxyIsolationStatus{Configured: true, Status: "healthy"}
		}
		return ProxyIsolationStatus{Configured: true, Status: "unverified"}
	}

	// Single manual proxy mode.
	if _, err := traffic.ValidateProxyURL(globalProxy); err != nil {
		return ProxyIsolationStatus{
			Configured: true,
			Status:     "unavailable",
			Error:      "configured global proxy is invalid",
		}
	}
	fp := proxyAddrFingerprint(globalProxy)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.manualHash == fp && r.manualOK != nil {
		if *r.manualOK {
			return ProxyIsolationStatus{Configured: true, Status: "healthy"}
		}
		errMsg := r.manualErr
		if errMsg == "" {
			errMsg = "proxy check failed"
		}
		return ProxyIsolationStatus{
			Configured: true,
			Status:     "unavailable",
			Error:      errMsg,
		}
	}
	return ProxyIsolationStatus{Configured: true, Status: "unverified"}
}

func failClosedUpstreamPicker(reason string) func(*http.Request) (*url.URL, error) {
	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "all configured proxies are unavailable"
	}
	err := fmt.Errorf("%w (%s): direct connection refused for IP isolation", ErrProxyUnavailable, msg)
	return func(*http.Request) (*url.URL, error) {
		return nil, err
	}
}

func (r *proxyPoolRotator) pushRunnerUpstreamProxy(ctx context.Context, gen uint64, cfg sandbox.UpstreamProxyConfig) error {
	if r == nil || r.s == nil || r.s.sandboxClient == nil {
		r.syncedRunnerGen.Store(gen)
		return nil
	}
	client, ok := r.s.sandboxClient.(upstreamProxySyncClient)
	if !ok {
		r.syncedRunnerGen.Store(gen)
		return nil
	}
	r.runnerSyncMu.Lock()
	defer r.runnerSyncMu.Unlock()
	if gen < r.configGen.Load() {
		// Newer generation already queued/applied.
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.SetUpstreamProxy(sctx, cfg); err != nil {
		log.Printf("[proxy-isolation] failed to sync upstream proxy config (mode=%s) to runner: %v", cfg.Mode, err)
		return err
	}
	r.syncedRunnerGen.Store(gen)
	return nil
}

func (r *proxyPoolRotator) Sync() {
	if r == nil || r.s == nil || r.s.m == nil {
		return
	}
	t := r.s.m.Traffic()

	r.syncMu.Lock()
	gen := r.configGen.Add(1)
	cfg := r.s.m.ProxyPoolRotationConfig()
	globalProxy := strings.TrimSpace(r.s.m.GlobalProxy())
	var entries []db.ProxyPoolEntry
	var listErr error
	if r.s.m.pg != nil {
		entries, listErr = r.s.m.pg.ListProxyPool()
	}
	st := r.computeIsolationStatus(cfg, globalProxy, entries, listErr)
	hasActiveEntry := false
	for _, e := range entries {
		if e.Active {
			hasActiveEntry = true
			break
		}
	}
	poolMode := hasActiveEntry || cfg.Mode != proxyRotateModeOff

	var picker func(*http.Request) (*url.URL, error)
	var runnerCfg sandbox.UpstreamProxyConfig

	switch {
	case !st.Configured:
		picker = nil
		runnerCfg = sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeDirect}
	case st.Status == "unavailable":
		picker = failClosedUpstreamPicker(st.Error)
		runnerCfg = sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeBlocked, Reason: st.Error}
		log.Printf("[proxy-isolation] BLOCKED: all configured proxies unavailable (%s); direct fallback refused", st.Error)
	case poolMode && (cfg.Mode == proxyRotateModePerRequest || cfg.Mode == proxyRotateModeSticky):
		urls, rawList, ids := eligibleProxyRunnerList(entries, cfg.SkipUnhealthy)
		if len(urls) == 0 {
			reason := st.Error
			if reason == "" {
				reason = "no healthy proxy pool entries available"
			}
			picker = failClosedUpstreamPicker(reason)
			runnerCfg = sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeBlocked, Reason: reason}
		} else {
			if cfg.Mode == proxyRotateModeSticky {
				picker = newStickyProxyPicker(urls)
			} else {
				n := uint64(len(urls))
				picker = func(*http.Request) (*url.URL, error) {
					idx := r.rrCounter.Add(1) - 1
					return urls[idx%n], nil
				}
			}
			runnerCfg = sandbox.UpstreamProxyConfig{
				Mode:       sandbox.UpstreamProxyModeProxy,
				RotateMode: cfg.Mode,
				Proxies:    rawList,
				ProxyIDs:   ids,
			}
		}
	default:
		if _, err := traffic.ValidateProxyURL(globalProxy); err != nil {
			picker = failClosedUpstreamPicker("configured global proxy is invalid")
			runnerCfg = sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeBlocked, Reason: "configured global proxy is invalid"}
		} else {
			picker = nil // Traffic.upstream already holds globalProxy
			runnerCfg = sandbox.UpstreamProxyConfig{
				Mode:       sandbox.UpstreamProxyModeProxy,
				RotateMode: cfg.Mode,
				Proxies:    []string{globalProxy},
			}
		}
	}
	if t != nil {
		t.SetUpstreamProxyPicker(picker)
	}
	r.syncMu.Unlock()

	runnerCfg = r.withPrivateProxy(runnerCfg)
	ctx := r.s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	_ = r.pushRunnerUpstreamProxy(ctx, gen, runnerCfg)
}

func (r *proxyPoolRotator) withPrivateProxy(cfg sandbox.UpstreamProxyConfig) sandbox.UpstreamProxyConfig {
	if r == nil || r.s == nil || r.s.m == nil {
		return cfg
	}
	if proxy := strings.TrimSpace(r.s.m.PrivateEgressProxy()); proxy != "" {
		cfg.PrivateProxies = []string{proxy}
	}
	return cfg
}

func (r *proxyPoolRotator) currentRunnerConfig() sandbox.UpstreamProxyConfig {
	cfg := r.s.m.ProxyPoolRotationConfig()
	globalProxy := strings.TrimSpace(r.s.m.GlobalProxy())
	var entries []db.ProxyPoolEntry
	var listErr error
	if r.s.m.pg != nil {
		entries, listErr = r.s.m.pg.ListProxyPool()
	}
	st := r.computeIsolationStatus(cfg, globalProxy, entries, listErr)
	hasActiveEntry := false
	for _, e := range entries {
		if e.Active {
			hasActiveEntry = true
			break
		}
	}
	poolMode := hasActiveEntry || cfg.Mode != proxyRotateModeOff
	if !st.Configured {
		return r.withPrivateProxy(sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeDirect})
	}
	if st.Status == "unavailable" {
		return r.withPrivateProxy(sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeBlocked, Reason: st.Error})
	}
	if poolMode && (cfg.Mode == proxyRotateModePerRequest || cfg.Mode == proxyRotateModeSticky) {
		urls, rawList, ids := eligibleProxyRunnerList(entries, cfg.SkipUnhealthy)
		if len(urls) == 0 {
			return r.withPrivateProxy(sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeBlocked, Reason: "no healthy proxy pool entries available"})
		}
		return r.withPrivateProxy(sandbox.UpstreamProxyConfig{
			Mode:       sandbox.UpstreamProxyModeProxy,
			RotateMode: cfg.Mode,
			Proxies:    rawList,
			ProxyIDs:   ids,
		})
	}
	if _, err := traffic.ValidateProxyURL(globalProxy); err != nil {
		return r.withPrivateProxy(sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeBlocked, Reason: "configured global proxy is invalid"})
	}
	return r.withPrivateProxy(sandbox.UpstreamProxyConfig{Mode: sandbox.UpstreamProxyModeProxy, RotateMode: cfg.Mode, Proxies: []string{globalProxy}})
}

func (r *proxyPoolRotator) lastCheckTiming(poolMode bool, globalProxy string, entries []db.ProxyPoolEntry) (newestCheck, newestOK time.Time) {
	if poolMode {
		for _, e := range entries {
			if !e.Enabled || e.LastCheckAt == nil {
				continue
			}
			if e.LastCheckAt.After(newestCheck) {
				newestCheck = *e.LastCheckAt
			}
			if e.LastCheckOK != nil && *e.LastCheckOK && e.LastCheckAt.After(newestOK) {
				newestOK = *e.LastCheckAt
			}
		}
		return newestCheck, newestOK
	}
	fp := proxyAddrFingerprint(globalProxy)
	r.mu.Lock()
	if r.manualHash == fp && r.manualOK != nil {
		newestCheck = r.manualCheckedAt
		if *r.manualOK {
			newestOK = r.manualCheckedAt
		}
	}
	r.mu.Unlock()
	return newestCheck, newestOK
}

// EnsureProxyAvailable enforces fail-closed proxy IP isolation before starting,
// resuming, or executing outbound operations whenever a proxy or pool is configured.
func (r *proxyPoolRotator) EnsureProxyAvailable(ctx context.Context, allowRecheck bool) error {
	if r == nil || r.s == nil || r.s.m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !r.s.m.IsProxyIsolationActive() {
		return nil
	}

	checkFreshness := func() (st ProxyIsolationStatus, poolMode bool, globalProxy string, entries []db.ProxyPoolEntry, newestCheck, newestOK time.Time) {
		cfg := r.s.m.ProxyPoolRotationConfig()
		globalProxy = strings.TrimSpace(r.s.m.GlobalProxy())
		var listErr error
		if r.s.m.pg != nil {
			entries, listErr = r.s.m.pg.ListProxyPool()
		}
		for _, e := range entries {
			if e.Active {
				poolMode = true
				break
			}
		}
		if cfg.Mode != proxyRotateModeOff {
			poolMode = true
		}
		st = r.computeIsolationStatus(cfg, globalProxy, entries, listErr)
		newestCheck, newestOK = r.lastCheckTiming(poolMode, globalProxy, entries)
		return
	}

	st, _, _, _, newestCheck, newestOK := checkFreshness()
	if !st.Configured {
		return nil
	}
	if st.Status == "unavailable" {
		if !allowRecheck || (!newestCheck.IsZero() && time.Since(newestCheck) < proxyRecheckCooldown) {
			return fmt.Errorf("%w (%s): direct connection refused to protect IP isolation", ErrProxyUnavailable, st.Error)
		}
	}
	if st.Status == "healthy" && !newestOK.IsZero() && time.Since(newestOK) <= proxyHealthCacheTTL {
		if agent.SandboxRequired() && r.s.sandboxClient != nil && r.syncedRunnerGen.Load() < r.configGen.Load() {
			gen := r.configGen.Load()
			if err := r.pushRunnerUpstreamProxy(ctx, gen, r.currentRunnerConfig()); err != nil {
				return fmt.Errorf("sandbox upstream proxy sync failed; refusing execution to preserve IP isolation: %w", err)
			}
		}
		return nil
	}

	r.probeMu.Lock()
	defer r.probeMu.Unlock()

	var poolMode bool
	var globalProxy string
	var entries []db.ProxyPoolEntry
	st, poolMode, globalProxy, entries, newestCheck, newestOK = checkFreshness()
	if !st.Configured {
		return nil
	}
	if st.Status == "unavailable" && (!allowRecheck || (!newestCheck.IsZero() && time.Since(newestCheck) < proxyRecheckCooldown)) {
		return fmt.Errorf("%w (%s): direct connection refused to protect IP isolation", ErrProxyUnavailable, st.Error)
	}
	if st.Status == "healthy" && !newestOK.IsZero() && time.Since(newestOK) <= proxyHealthCacheTTL {
		if agent.SandboxRequired() && r.s.sandboxClient != nil && r.syncedRunnerGen.Load() < r.configGen.Load() {
			gen := r.configGen.Load()
			if err := r.pushRunnerUpstreamProxy(ctx, gen, r.currentRunnerConfig()); err != nil {
				return fmt.Errorf("sandbox upstream proxy sync failed; refusing execution to preserve IP isolation: %w", err)
			}
		}
		return nil
	}

	if !poolMode {
		ok, _, _, errMsg := probeProxy(ctx, globalProxy)
		r.RecordManualProxyCheck(globalProxy, ok, errMsg)
		r.Sync()
		if !ok {
			outErr := fmt.Errorf("%w (%s): direct connection refused to protect IP isolation", ErrProxyUnavailable, errMsg)
			go r.s.pauseTasksForProxyUnavailable(outErr)
			return outErr
		}
		return nil
	}

	var enabled []db.ProxyPoolEntry
	var active *db.ProxyPoolEntry
	for i := range entries {
		if entries[i].Enabled {
			enabled = append(enabled, entries[i])
			if entries[i].Active {
				cp := entries[i]
				active = &cp
			}
		}
	}
	if len(enabled) == 0 {
		r.Sync()
		outErr := fmt.Errorf("%w (no enabled proxy pool entries configured): direct connection refused to protect IP isolation", ErrProxyUnavailable)
		go r.s.pauseTasksForProxyUnavailable(outErr)
		return outErr
	}

	// Probe active entry first when present. probeProxyAddress applies its own
	// 15s timeout; never share a single deadline across the whole pool.
	var firstHealthy *db.ProxyPoolEntry
	var firstErr string
	if active != nil {
		probeOK, _, ip, errMsg := probeProxy(ctx, active.Address)
		if _, recErr := r.s.m.pg.RecordProxyPoolCheck(active.ID, probeOK, ip); recErr != nil {
			log.Printf("[proxy-pool] record active check id=%d failed: %v", active.ID, recErr)
		}
		r.SetEntryError(active.ID, probeOK, errMsg)
		if probeOK {
			r.Sync()
			return nil
		}
		firstErr = errMsg
	}

	// Active entry missing or unhealthy: probe remaining enabled entries concurrently.
	// Each goroutine gets its own probe deadline; a slow/failed active probe cannot
	// expire the context and falsely mark every other entry unhealthy.
	var remaining []db.ProxyPoolEntry
	for _, e := range enabled {
		if active != nil && e.ID == active.ID {
			continue
		}
		remaining = append(remaining, e)
	}
	outcomes := probeProxyEntries(ctx, remaining)

	for _, o := range outcomes {
		if o.entry.ID == 0 || o.skipped {
			continue
		}
		if _, recErr := r.s.m.pg.RecordProxyPoolCheck(o.entry.ID, o.ok, o.ip); recErr != nil {
			log.Printf("[proxy-pool] record check id=%d failed: %v", o.entry.ID, recErr)
		}
		r.SetEntryError(o.entry.ID, o.ok, o.errMsg)
		if o.ok && firstHealthy == nil {
			cp := o.entry
			firstHealthy = &cp
		} else if !o.ok && firstErr == "" {
			firstErr = o.errMsg
		}
	}

	if firstHealthy != nil {
		if _, _, err := r.s.m.ActivateProxyPoolEntry(firstHealthy.ID); err != nil {
			log.Printf("[proxy-pool] failover activate id=%d failed: %v", firstHealthy.ID, err)
		} else {
			_ = r.s.rebuildAgentsForProxy()
			log.Printf("[proxy-pool] auto-failover activated healthy proxy id=%d label=%q", firstHealthy.ID, firstHealthy.Label)
		}
		r.Sync()
		return nil
	}

	r.Sync()
	if firstErr == "" {
		firstErr = "all enabled proxies failed health check"
	}
	outErr := fmt.Errorf("%w (%s): direct connection refused to protect IP isolation", ErrProxyUnavailable, firstErr)
	go r.s.pauseTasksForProxyUnavailable(outErr)
	return outErr
}

func (r *proxyPoolRotator) hasActiveRunningTasks() bool {
	if r == nil || r.s == nil || r.s.m == nil {
		return false
	}
	for _, task := range r.s.m.List() {
		lc := task.lifecycleSnapshot()
		if !lc.Paused && !isTerminalStatus(lc.Status) {
			return true
		}
	}
	return false
}

// refreshStalePoolEntries re-probes enabled pool entries whose last check is
// missing or older than proxyHealthCacheTTL. This recovers entries that were
// marked unhealthy by an earlier transient failure (or by an old shared-deadline
// bug) so per-request/interval rotation can use the whole healthy pool again.
// Each probe has its own timeout via probeProxyAddress.
func (r *proxyPoolRotator) refreshStalePoolEntries(ctx context.Context) {
	if r == nil || r.s == nil || r.s.m == nil || r.s.m.pg == nil || !r.s.m.IsProxyIsolationActive() {
		return
	}
	if !r.refreshMu.TryLock() {
		return // a refresh is already running
	}
	defer r.refreshMu.Unlock()

	cfg := r.s.m.ProxyPoolRotationConfig()
	entries, err := r.s.m.pg.ListProxyPool()
	if err != nil {
		return
	}
	hasPool := cfg.Mode != proxyRotateModeOff
	for _, e := range entries {
		if e.Active {
			hasPool = true
			break
		}
	}
	if !hasPool {
		return
	}
	stale := staleProxyPoolEntries(entries, time.Now(), proxyHealthCacheTTL)
	if len(stale) == 0 {
		return
	}
	changed := false
	for _, o := range probeProxyEntries(ctx, stale) {
		if o.entry.ID == 0 || o.skipped {
			continue
		}
		if _, recErr := r.s.m.pg.RecordProxyPoolCheck(o.entry.ID, o.ok, o.ip); recErr != nil {
			log.Printf("[proxy-pool] record refresh id=%d failed: %v", o.entry.ID, recErr)
			continue
		}
		r.SetEntryError(o.entry.ID, o.ok, o.errMsg)
		changed = true
	}
	if changed {
		r.Sync()
	}
}

func (r *proxyPoolRotator) verifyOnStartup(ctx context.Context) {
	if r == nil || r.s == nil || r.s.m == nil || !r.s.m.IsProxyIsolationActive() {
		return
	}
	// Populate in-memory sanitized failure reasons on startup and pause any live tasks if all proxies fail.
	if err := r.EnsureProxyAvailable(ctx, true); err != nil {
		log.Printf("[proxy-isolation] startup verification blocked: %v", err)
		r.s.pauseTasksForProxyUnavailable(err)
		return
	}
	// The active entry may already be healthy while the rest of the pool still
	// carries stale failed marks from an earlier outage; refresh them so rotation
	// has the full healthy pool available.
	r.refreshStalePoolEntries(ctx)
}

func (r *proxyPoolRotator) loop(ctx context.Context) {
	ticker := time.NewTicker(proxyRotateTickInterval)
	defer ticker.Stop()
	r.mu.Lock()
	r.lastWatchdogAt = time.Now()
	r.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tick()
			r.watchdogTick(ctx)
		}
	}
}

func (r *proxyPoolRotator) watchdogTick(ctx context.Context) {
	if r == nil || r.s == nil || r.s.m == nil || !r.s.m.IsProxyIsolationActive() {
		return
	}
	r.mu.Lock()
	due := time.Since(r.lastWatchdogAt) >= proxyWatchdogInterval
	if due {
		r.lastWatchdogAt = time.Now()
	}
	r.mu.Unlock()
	if !due {
		return
	}
	// Periodically refresh stale/unhealthy entries even while the active proxy is
	// healthy, so failed marks recover and the per-request pool does not shrink
	// to the active entry forever. The internal 5m TTL makes this cheap.
	r.refreshStalePoolEntries(ctx)
	if !r.hasActiveRunningTasks() {
		return
	}
	if err := r.EnsureProxyAvailable(ctx, false); err != nil {
		r.s.pauseTasksForProxyUnavailable(err)
	}
}

func (r *proxyPoolRotator) tick() {
	if r == nil || r.s == nil || r.s.m == nil || r.s.m.pg == nil {
		return
	}
	cfg := r.s.m.ProxyPoolRotationConfig()
	if cfg.Mode != proxyRotateModeInterval {
		return
	}
	r.mu.Lock()
	due := time.Since(r.lastRotatedAt) >= time.Duration(cfg.IntervalSec)*time.Second
	r.mu.Unlock()
	if !due {
		return
	}
	r.rotateMu.Lock()
	defer r.rotateMu.Unlock()

	// Re-check timing under rotateMu so concurrent manual/scheduled ticks never double-step.
	r.mu.Lock()
	due = time.Since(r.lastRotatedAt) >= time.Duration(cfg.IntervalSec)*time.Second
	r.mu.Unlock()
	if !due {
		return
	}

	entries, err := r.s.m.pg.ListProxyPool()
	if err != nil {
		log.Printf("[proxy-pool] timed rotation list failed: %v", err)
		return
	}
	hasActive := false
	for _, e := range entries {
		if e.Active {
			hasActive = true
			break
		}
	}
	// Only rotate automatically while a pool entry is active (manual proxy / direct clears active).
	if !hasActive {
		r.markRotated()
		return
	}
	next, count, ok := selectNextProxyPoolCandidate(entries, cfg.SkipUnhealthy)
	if !ok {
		r.Sync()
		r.s.pauseTasksForProxyUnavailable(ErrProxyUnavailable)
		r.markRotated()
		return
	}
	if count <= 1 && next.Active {
		r.markRotated()
		return
	}
	if _, _, err := r.s.m.ActivateProxyPoolEntry(next.ID); err != nil {
		log.Printf("[proxy-pool] timed rotation activate id=%d failed: %v", next.ID, err)
		return
	} else {
		_ = r.s.rebuildAgentsForProxy()
		log.Printf("[proxy-pool] rotated active proxy to id=%d label=%q", next.ID, next.Label)
	}
	r.markRotated()
	r.Sync()
}

func (r *proxyPoolRotator) markRotated() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.lastRotatedAt = time.Now()
	r.mu.Unlock()
}

// activateFirstEligiblePoolEntry ensures a pool entry is active when rotation is enabled.
func (s *Server) activateFirstEligiblePoolEntry(skipUnhealthy bool) (activated bool, err error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return false, nil
	}
	active, err := s.m.pg.ActiveProxyPoolEntry()
	if err != nil {
		return false, err
	}
	if active != nil {
		return false, nil
	}
	entries, err := s.m.pg.ListProxyPool()
	if err != nil {
		return false, err
	}
	next, _, ok := selectNextProxyPoolCandidate(entries, skipUnhealthy)
	if !ok {
		return false, nil
	}
	if _, _, err := s.m.ActivateProxyPoolEntry(next.ID); err != nil {
		return false, err
	}
	if s.proxyRotator != nil {
		s.proxyRotator.markRotated()
	}
	return true, nil
}

func (s *Server) checkProxyIsolationReady(ctx context.Context) error {
	if s == nil || s.m == nil || !s.m.IsProxyIsolationActive() {
		return nil
	}
	if s.proxyRotator == nil {
		return nil
	}
	return s.proxyRotator.EnsureProxyAvailable(ctx, true)
}

func (s *Server) checkProxyIsolationForEngine(ctx context.Context) error {
	if s == nil || s.m == nil || !s.m.IsProxyIsolationActive() {
		return nil
	}
	if s.proxyRotator == nil {
		return nil
	}
	// Task starts happen once (startup restore / resume), so re-validate a stale
	// unavailable state instead of trusting an old DB failure mark. This also
	// avoids the startup race where tasks are refused before verifyOnStartup
	// finishes probing the active entry.
	return s.proxyRotator.EnsureProxyAvailable(ctx, true)
}

func (s *Server) checkProxyIsolationForTool(ctx context.Context) error {
	if s == nil || s.m == nil || !s.m.IsProxyIsolationActive() {
		return nil
	}
	if s.proxyRotator == nil {
		return nil
	}
	return s.proxyRotator.EnsureProxyAvailable(ctx, false)
}

func (s *Server) pauseTaskForProxyUnavailable(taskID string, proxyErr error) {
	if s == nil || s.m == nil {
		return
	}
	task, ok := s.m.Task(taskID)
	if !ok || task == nil {
		return
	}
	lc := task.lifecycleSnapshot()
	if lc.Paused || isTerminalStatus(lc.Status) {
		return
	}
	log.Printf("[proxy-isolation] pausing task %s (%v): direct connection fallback refused", taskID, proxyErr)
	if _, err := s.applyTaskControlWithCause(task, "pause", agent.AbortProxyUnavailable); err != nil {
		log.Printf("[proxy-isolation] task %s pause: %v", taskID, err)
		return
	}
	if task.Store != nil {
		reason := "all configured proxies are unavailable"
		if proxyErr != nil {
			reason = proxyErr.Error()
		}
		_, _ = task.Store.AppendActivity(db.Activity{
			Kind:    "system",
			IsError: true,
			Summary: fmt.Sprintf("Proxy IP isolation blocked execution (%s): task paused without direct fallback", reason),
		})
	}
}

func (s *Server) pauseTasksForProxyUnavailable(proxyErr error) {
	if s == nil || s.m == nil {
		return
	}
	for _, task := range s.m.List() {
		s.pauseTaskForProxyUnavailable(task.ID, proxyErr)
	}
}

func (s *Server) proxyPoolEntryDTOWithError(e db.ProxyPoolEntry) proxyPoolDTO {
	dto := proxyPoolEntryDTO(e)
	if e.LastCheckOK != nil && !*e.LastCheckOK && s != nil && s.proxyRotator != nil {
		dto.LastCheckError = s.proxyRotator.EntryLastError(e.ID)
	}
	return dto
}

func (s *Server) proxyPoolCheck(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad proxy pool entry id")
		return
	}
	e, err := pg.GetProxyPoolEntry(id)
	if err != nil {
		proxyPoolWriteErr(w, err)
		return
	}
	probeOK, latencyMS, ip, errMsg := probeProxyAddress(r.Context(), e.Address)
	updated, err := pg.RecordProxyPoolCheck(id, probeOK, ip)
	if err != nil {
		proxyPoolWriteErr(w, err)
		return
	}
	if s.proxyRotator != nil {
		s.proxyRotator.SetEntryError(id, probeOK, errMsg)
	}
	log.Printf("[proxy-pool] check id=%d label=%q ok=%v latency_ms=%d error=%q", e.ID, e.Label, probeOK, latencyMS, errMsg)
	s.syncCustomProxyRotation()
	if s.proxyRotator != nil {
		if st := s.proxyRotator.IsolationStatus(); st.Status == "unavailable" {
			s.pauseTasksForProxyUnavailable(fmt.Errorf("%w (%s)", ErrProxyUnavailable, st.Error))
		}
	}
	resp := map[string]any{
		"ok":         probeOK,
		"entry":      s.proxyPoolEntryDTOWithError(updated),
		"latency_ms": latencyMS,
	}
	if ip != "" {
		resp["ip"] = ip
	}
	if errMsg != "" {
		resp["error"] = errMsg
	}
	writeJSON(w, 200, resp)
}

func (s *Server) proxyPoolCheckAll(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	entries, err := pg.ListProxyPool()
	if err != nil {
		proxyPoolStoreErr(w, err)
		return
	}
	var toCheck []db.ProxyPoolEntry
	for _, e := range entries {
		if e.Enabled {
			toCheck = append(toCheck, e)
		}
	}
	type probeOutcome struct {
		id     int64
		label  string
		ok     bool
		ip     string
		errMsg string
	}
	outcomes := make([]probeOutcome, len(toCheck))
	sem := make(chan struct{}, proxyCheckAllConcurrency)
	var wg sync.WaitGroup
	for i, e := range toCheck {
		wg.Add(1)
		go func(idx int, item db.ProxyPoolEntry) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-r.Context().Done():
				outcomes[idx] = probeOutcome{id: item.ID, label: item.Label, ok: false, errMsg: classifyProxyProbeError(r.Context().Err())}
				return
			}
			probeOK, _, ip, errMsg := probeProxyAddress(r.Context(), item.Address)
			outcomes[idx] = probeOutcome{id: item.ID, label: item.Label, ok: probeOK, ip: ip, errMsg: errMsg}
		}(i, e)
	}
	wg.Wait()

	var okCount, failedCount int
	errMap := map[string]string{}
	for _, res := range outcomes {
		if res.id == 0 {
			continue
		}
		if _, err := pg.RecordProxyPoolCheck(res.id, res.ok, res.ip); err != nil {
			proxyPoolStoreErr(w, err)
			return
		}
		if s.proxyRotator != nil {
			s.proxyRotator.SetEntryError(res.id, res.ok, res.errMsg)
		}
		if res.ok {
			okCount++
		} else {
			failedCount++
			if res.errMsg != "" {
				errMap[strconv.FormatInt(res.id, 10)] = res.errMsg
			}
			log.Printf("[proxy-pool] check id=%d label=%q failed: %s", res.id, res.label, res.errMsg)
		}
	}
	log.Printf("[proxy-pool] check-all summary: checked=%d ok=%d failed=%d", okCount+failedCount, okCount, failedCount)
	s.syncCustomProxyRotation()
	if s.proxyRotator != nil {
		if st := s.proxyRotator.IsolationStatus(); st.Status == "unavailable" {
			s.pauseTasksForProxyUnavailable(fmt.Errorf("%w (%s)", ErrProxyUnavailable, st.Error))
		}
	}

	latest, err := pg.ListProxyPool()
	if err != nil {
		proxyPoolStoreErr(w, err)
		return
	}
	dtos := make([]proxyPoolDTO, 0, len(latest))
	for _, e := range latest {
		dtos = append(dtos, s.proxyPoolEntryDTOWithError(e))
	}
	writeJSON(w, 200, map[string]any{
		"entries":      dtos,
		"checked":      okCount + failedCount,
		"ok_count":     okCount,
		"failed_count": failedCount,
		"errors":       errMap,
		"all_failed":   okCount+failedCount > 0 && okCount == 0,
	})
}

func (s *Server) proxyPoolRotate(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	if s.proxyRotator != nil {
		s.proxyRotator.rotateMu.Lock()
		defer s.proxyRotator.rotateMu.Unlock()
	}
	entries, err := pg.ListProxyPool()
	if err != nil {
		proxyPoolStoreErr(w, err)
		return
	}
	cfg := s.m.ProxyPoolRotationConfig()
	next, count, hasCandidate := selectNextProxyPoolCandidate(entries, cfg.SkipUnhealthy)
	if !hasCandidate {
		enabledCount := 0
		for _, e := range entries {
			if e.Enabled {
				enabledCount++
			}
		}
		if enabledCount > 0 {
			errReason := "all enabled entries failed health check"
			if s.proxyRotator != nil {
				if st := s.proxyRotator.IsolationStatus(); st.Error != "" {
					errReason = st.Error
				}
			}
			writeErr(w, http.StatusServiceUnavailable, fmt.Sprintf("%s (%s): refusing to rotate or fall back to direct connection", ErrProxyUnavailable.Error(), errReason))
			return
		}
		writeErr(w, 409, "no enabled proxy pool entries available")
		return
	}
	if count <= 1 && next.Active {
		writeErr(w, 409, "at least two enabled proxy pool entries are required to rotate")
		return
	}
	e, applied, err := s.m.ActivateProxyPoolEntry(next.ID)
	if err != nil {
		proxyPoolWriteErr(w, err)
		return
	}
	applied.Agents = s.rebuildAgentsForProxy()
	if s.proxyRotator != nil {
		s.proxyRotator.markRotated()
	}
	s.syncCustomProxyRotation()
	dto := s.proxyPoolEntryDTOWithError(e)
	dto.Applied = &applied
	writeJSON(w, 200, map[string]any{
		"rotated": true,
		"entry":   dto,
	})
}
