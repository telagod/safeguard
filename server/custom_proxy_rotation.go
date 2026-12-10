package server

import (
	"context"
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

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
)

const (
	settingProxyPoolRotateMode        = "proxy_pool_rotate_mode"
	settingProxyPoolRotateIntervalSec = "proxy_pool_rotate_interval_sec"
	settingProxyPoolSkipUnhealthy     = "proxy_pool_skip_unhealthy"

	proxyRotateModeOff        = "off"
	proxyRotateModeInterval   = "interval"
	proxyRotateModePerRequest = "per_request"

	defaultProxyRotateIntervalSec = 300
	minProxyRotateIntervalSec     = 30
	maxProxyRotateIntervalSec     = 86400
	proxyRotateTickInterval       = 10 * time.Second
	proxyCheckAllConcurrency      = 4
)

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
	case proxyRotateModeOff, proxyRotateModeInterval, proxyRotateModePerRequest:
	default:
		return ProxyPoolRotationConfig{}, fmt.Errorf("proxy_pool_rotate_mode must be %q, %q or %q", proxyRotateModeOff, proxyRotateModeInterval, proxyRotateModePerRequest)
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
	if v, ok, err := m.pg.GetSetting(settingProxyPoolRotateMode); err == nil && ok {
		mode := strings.ToLower(strings.TrimSpace(v))
		if mode == proxyRotateModeOff || mode == proxyRotateModeInterval || mode == proxyRotateModePerRequest {
			def.Mode = mode
		}
	}
	if v, ok, err := m.pg.GetSetting(settingProxyPoolRotateIntervalSec); err == nil && ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= minProxyRotateIntervalSec && n <= maxProxyRotateIntervalSec {
			def.IntervalSec = n
		}
	}
	def.SkipUnhealthy = m.pg.GetBool(settingProxyPoolSkipUnhealthy, true)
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
		msg := "could not connect through the proxy"
		if errors.Is(err, context.DeadlineExceeded) {
			msg = "proxy did not respond within 15s"
		}
		return false, latencyMS, "", msg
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

func filterEligibleProxyEntries(entries []db.ProxyPoolEntry, skipUnhealthy bool) []db.ProxyPoolEntry {
	enabled := make([]db.ProxyPoolEntry, 0, len(entries))
	for _, e := range entries {
		if e.Enabled {
			enabled = append(enabled, e)
		}
	}
	if len(enabled) == 0 || !skipUnhealthy {
		return enabled
	}
	healthy := make([]db.ProxyPoolEntry, 0, len(enabled))
	for _, e := range enabled {
		if e.LastCheckOK == nil || *e.LastCheckOK {
			healthy = append(healthy, e)
		}
	}
	// Fall back to all enabled entries if every enabled node failed its last check,
	// so temporary probe failures never strand rotation permanently.
	if len(healthy) > 0 {
		return healthy
	}
	return enabled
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
	candidates := filterEligibleProxyEntries(entries, skipUnhealthy)
	urls := make([]*url.URL, 0, len(candidates))
	for _, c := range candidates {
		u, err := traffic.ValidateProxyURL(c.Address)
		if err != nil {
			continue
		}
		urls = append(urls, u)
	}
	return urls
}

type proxyPoolRotator struct {
	s *Server

	mu            sync.Mutex
	lastRotatedAt time.Time
	rotateMu      sync.Mutex
	syncMu        sync.Mutex
	rrCounter     atomic.Uint64
}

func newProxyPoolRotator(s *Server) *proxyPoolRotator {
	return &proxyPoolRotator{
		s:             s,
		lastRotatedAt: time.Now(),
	}
}

func (s *Server) initCustomProxyRotation() {
	if s == nil || s.m == nil {
		return
	}
	s.proxyRotator = newProxyPoolRotator(s)
	s.proxyRotator.Sync()
	if s.ctx != nil {
		go s.proxyRotator.loop(s.ctx)
	}
}

func (s *Server) syncCustomProxyRotation() {
	if s != nil && s.proxyRotator != nil {
		s.proxyRotator.Sync()
	}
}

func (r *proxyPoolRotator) Sync() {
	if r == nil || r.s == nil || r.s.m == nil {
		return
	}
	t := r.s.m.Traffic()
	if t == nil || r.s.m.pg == nil {
		if t != nil {
			t.SetUpstreamProxyPicker(nil)
		}
		return
	}
	r.syncMu.Lock()
	defer r.syncMu.Unlock()

	cfg := r.s.m.ProxyPoolRotationConfig()
	if cfg.Mode != proxyRotateModePerRequest {
		t.SetUpstreamProxyPicker(nil)
		return
	}
	entries, err := r.s.m.pg.ListProxyPool()
	if err != nil {
		log.Printf("[proxy-pool] list entries for per-request rotation: %v", err)
		t.SetUpstreamProxyPicker(nil)
		return
	}
	urls := eligiblePerRequestProxyURLs(entries, cfg.SkipUnhealthy)
	if len(urls) == 0 {
		t.SetUpstreamProxyPicker(nil)
		return
	}
	n := uint64(len(urls))
	t.SetUpstreamProxyPicker(func(*http.Request) *url.URL {
		idx := r.rrCounter.Add(1) - 1
		return urls[idx%n]
	})
}

func (r *proxyPoolRotator) loop(ctx context.Context) {
	ticker := time.NewTicker(proxyRotateTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tick()
		}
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
	if !ok || (count <= 1 && next.Active) {
		r.markRotated()
		return
	}
	if _, applied, err := r.s.m.ActivateProxyPoolEntry(next.ID); err != nil {
		log.Printf("[proxy-pool] timed rotation activate id=%d failed: %v", next.ID, err)
		return
	} else {
		_ = applied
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
	s.syncCustomProxyRotation()
	resp := map[string]any{
		"ok":         probeOK,
		"entry":      proxyPoolEntryDTO(updated),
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
		id int64
		ok bool
		ip string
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
				return
			}
			probeOK, _, ip, _ := probeProxyAddress(r.Context(), item.Address)
			outcomes[idx] = probeOutcome{id: item.ID, ok: probeOK, ip: ip}
		}(i, e)
	}
	wg.Wait()

	var okCount, failedCount int
	for _, res := range outcomes {
		if res.id == 0 {
			continue
		}
		if _, err := pg.RecordProxyPoolCheck(res.id, res.ok, res.ip); err != nil {
			proxyPoolStoreErr(w, err)
			return
		}
		if res.ok {
			okCount++
		} else {
			failedCount++
		}
	}
	s.syncCustomProxyRotation()

	latest, err := pg.ListProxyPool()
	if err != nil {
		proxyPoolStoreErr(w, err)
		return
	}
	dtos := make([]proxyPoolDTO, 0, len(latest))
	for _, e := range latest {
		dtos = append(dtos, proxyPoolEntryDTO(e))
	}
	writeJSON(w, 200, map[string]any{
		"entries":      dtos,
		"checked":      okCount + failedCount,
		"ok_count":     okCount,
		"failed_count": failedCount,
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
	dto := proxyPoolEntryDTO(e)
	dto.Applied = &applied
	writeJSON(w, 200, map[string]any{
		"rotated": true,
		"entry":   dto,
	})
}
