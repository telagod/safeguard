package sandbox

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// Upstream routing bounds. A request must not inherit the egress proxy's old
// sequential 3x15s budget: workers cut curls off at 25-30s, leaving only an
// opaque code=000. The hedge starts a second candidate shortly after the first
// and every attempt has its own short deadline, while the caller/sidecar still
// fails closed (no direct fallback).
const (
	upstreamAttemptTimeout = 7 * time.Second
	upstreamTotalTimeout   = 9 * time.Second
	upstreamHedgeDelay     = 250 * time.Millisecond
	upstreamDialTimeout    = upstreamAttemptTimeout
	maxUpstreamTries       = 3

	upstreamCooldownBase      = 15 * time.Second
	upstreamCooldownMax       = 2 * time.Minute
	upstreamRateLimitCooldown = 15 * time.Second
	upstreamAffinityTTL       = 10 * time.Minute
	upstreamHealthRetention   = 30 * time.Minute
)

// Stable sanitized error codes surfaced in audit records and the
// X-Safeguard-Egress-Error response header.
const (
	EgressErrorPolicyDenied        = "policy_denied"
	EgressErrorUpstreamBlocked     = "upstream_blocked"
	EgressErrorUpstreamTimeout     = "upstream_timeout"
	EgressErrorUpstreamUnavailable = "upstream_unavailable"
	EgressErrorUpstreamAuth        = "upstream_auth_failed"
	EgressErrorUpstreamCooldown    = "upstream_cooldown"
	EgressErrorRateLimited         = "target_rate_limited"
	EgressErrorHeader              = "X-Safeguard-Egress-Error"
)

// UpstreamMeta identifies the upstream candidate that served or failed a
// request. ProxyID is an opaque operator-side pool entry id, never a URL or
// credential.
type UpstreamMeta struct {
	ProxyID    string
	Attempts   int
	ErrorCode  string
	StatusCode int
}

// UpstreamProxyError reports a failure after trying upstream candidate(s).
// Err wraps ErrProxyBlocked for callers that distinguish proxy isolation from
// policy denials, while Code carries the structured reason.
type UpstreamProxyError struct {
	Code     string
	ProxyID  string
	Attempts int
	Err      error
}

func (e *UpstreamProxyError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	if e.Code != "" {
		return e.Code
	}
	return ErrProxyBlocked.Error()
}

func (e *UpstreamProxyError) Unwrap() error { return e.Err }

func newUpstreamProxyError(code, proxyID string, attempts int, target string, cause error) *UpstreamProxyError {
	if cause == nil {
		cause = errors.New("upstream proxy failed")
	}
	// Preserve errors.Is(err, ErrProxyBlocked) for existing callers while the
	// inner message stays sanitized (never a URL/credential).
	return &UpstreamProxyError{
		Code:     code,
		ProxyID:  proxyID,
		Attempts: attempts,
		Err:      fmt.Errorf("%w: %w", ErrProxyBlocked, cause),
	}
}

// UpstreamErrorCode extracts the sanitized error code for audit/UI use.
func UpstreamErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var ue *UpstreamProxyError
	if errors.As(err, &ue) && ue != nil && ue.Code != "" {
		return ue.Code
	}
	if errors.Is(err, ErrProxyBlocked) {
		return EgressErrorUpstreamBlocked
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return EgressErrorUpstreamTimeout
	}
	return EgressErrorUpstreamUnavailable
}

// UpstreamErrorMeta extracts the full sanitized metadata for audit logs.
func UpstreamErrorMeta(err error) UpstreamMeta {
	if err == nil {
		return UpstreamMeta{}
	}
	var ue *UpstreamProxyError
	if errors.As(err, &ue) && ue != nil {
		return UpstreamMeta{ProxyID: ue.ProxyID, Attempts: ue.Attempts, ErrorCode: ue.Code}
	}
	return UpstreamMeta{ErrorCode: UpstreamErrorCode(err)}
}

func writeEgressError(w http.ResponseWriter, status int, code, msg string) {
	if code != "" {
		w.Header().Set(EgressErrorHeader, code)
	}
	http.Error(w, msg, status)
}

func writeUpstreamHTTPError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	code := EgressErrorUpstreamUnavailable
	var ue *UpstreamProxyError
	switch {
	case errors.As(err, &ue) && ue != nil:
		code = ue.Code
		switch ue.Code {
		case EgressErrorUpstreamTimeout:
			status = http.StatusGatewayTimeout
		case EgressErrorUpstreamAuth, EgressErrorUpstreamCooldown:
			status = http.StatusServiceUnavailable
		default:
			status = http.StatusBadGateway
		}
	case errors.Is(err, context.DeadlineExceeded):
		code = EgressErrorUpstreamTimeout
		status = http.StatusGatewayTimeout
	case errors.Is(err, ErrProxyBlocked):
		code = EgressErrorUpstreamBlocked
		status = http.StatusServiceUnavailable
	default:
		if errors.Is(err, context.Canceled) {
			status = 499
		}
	}
	msg := "egress upstream unavailable"
	if err != nil && !errors.Is(err, context.Canceled) {
		msg = err.Error()
	}
	writeEgressError(w, status, code, msg)
}

func socks5ReplyForUpstreamError(err error) byte {
	if err == nil {
		return 0x00
	}
	var ue *UpstreamProxyError
	if errors.As(err, &ue) && ue != nil {
		switch ue.Code {
		case EgressErrorUpstreamTimeout:
			return 0x04 // host unreachable
		case EgressErrorUpstreamAuth, EgressErrorUpstreamCooldown:
			return 0x02 // ruleset/auth refusal (keeps pre-existing 407 behavior)
		}
	}
	if errors.Is(err, ErrProxyBlocked) {
		return 0x02
	}
	return 0x04
}

type upstreamCandidate struct {
	idx int
	url *url.URL
	id  string
}

type upstreamHealthState struct {
	failures         int
	cooldownUntil    time.Time
	rateLimitedUntil time.Time
	lastFailure      time.Time
	lastSuccess      time.Time
	lastLatency      time.Duration
	lastCode         string
}

// UpstreamProxyHealth is the sanitized per-exit view exposed to the platform.
// It carries opaque pool ids and counts/timestamps only — never a URL, host or
// credential.
type UpstreamProxyHealth struct {
	ProxyID            string `json:"proxy_id"`
	GlobalCooldown     bool   `json:"global_cooldown,omitempty"`
	FailingTargets     int    `json:"failing_targets,omitempty"`
	CooldownTargets    int    `json:"cooldown_targets,omitempty"`
	RateLimitedTargets int    `json:"rate_limited_targets,omitempty"`
	LastFailure        string `json:"last_failure,omitempty"`
	LastSuccess        string `json:"last_success,omitempty"`
	LastErrorCode      string `json:"last_error_code,omitempty"`
}

// UpstreamHealthSnapshot summarizes one store's passive routing health.
type UpstreamHealthSnapshot struct {
	Mode        string                `json:"mode"`
	ProxyCount  int                   `json:"proxy_count"`
	TargetCount int                   `json:"target_count,omitempty"`
	Proxies     []UpstreamProxyHealth `json:"proxies"`
}

// EgressRouterHealth is written by the shared router to the host data volume
// so the panel can show real passive health without exposing pool addresses.
type EgressRouterHealth struct {
	UpdatedAt string                 `json:"updated_at"`
	Public    UpstreamHealthSnapshot `json:"public"`
	Private   UpstreamHealthSnapshot `json:"private"`
}

type upstreamAffinity struct {
	idx     int
	expires time.Time
}

func normalizeUpstreamTarget(target string) string {
	t := strings.ToLower(strings.TrimSpace(target))
	if t == "" {
		return ""
	}
	if h, p, err := net.SplitHostPort(t); err == nil {
		return h + ":" + p
	}
	return t
}

func (s *UpstreamProxyStore) resetRoutingState() {
	if s == nil {
		return
	}
	s.orderMu.Lock()
	s.order = nil
	s.orderPos = 0
	s.orderMu.Unlock()
	s.healthMu.Lock()
	s.health = nil
	s.globalCooldown = nil
	s.affinity = nil
	s.healthMu.Unlock()
}

func (s *UpstreamProxyStore) healthySet(n int, now time.Time, targetKey string) ([]bool, int) {
	ok := make([]bool, n)
	for i := range ok {
		ok[i] = true
	}
	if s == nil {
		return ok, -1
	}
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	for idx, until := range s.globalCooldown {
		if idx >= 0 && idx < n && now.Before(until) {
			ok[idx] = false
		}
	}
	if targetKey != "" {
		if st := s.health[targetKey]; st != nil {
			for idx, h := range st {
				if idx < 0 || idx >= n || h == nil {
					continue
				}
				if now.Before(h.cooldownUntil) || now.Before(h.rateLimitedUntil) {
					ok[idx] = false
				}
			}
		}
	}
	affIdx := -1
	if targetKey != "" {
		if a, exists := s.affinity[targetKey]; exists && now.Before(a.expires) && a.idx >= 0 && a.idx < n && ok[a.idx] {
			affIdx = a.idx
		}
	}
	return ok, affIdx
}

func (s *UpstreamProxyStore) nextCycleOrderLocked(n int) []int {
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
	start := s.orderPos
	s.orderPos++
	out := make([]int, n)
	for i := 0; i < n; i++ {
		out[i] = s.order[(start+i)%n]
	}
	return out
}

func (s *UpstreamProxyStore) candidateFor(idx int, urls []*url.URL, ids []string) upstreamCandidate {
	id := ""
	if idx >= 0 && idx < len(ids) {
		id = ids[idx]
	}
	return upstreamCandidate{idx: idx, url: urls[idx], id: id}
}

func (s *UpstreamProxyStore) pickCandidates(cfg UpstreamProxyConfig, urls []*url.URL, ids []string, target string) []upstreamCandidate {
	n := len(urls)
	if n == 0 {
		return nil
	}
	now := time.Now()
	targetKey := normalizeUpstreamTarget(target)
	healthy, affIdx := s.healthySet(n, now, targetKey)
	anyHealthy := false
	for _, h := range healthy {
		if h {
			anyHealthy = true
			break
		}
	}
	if !anyHealthy {
		return nil
	}
	build := func(primary int, cycle []int) []upstreamCandidate {
		out := make([]upstreamCandidate, 0, min(n, maxUpstreamTries))
		seen := make(map[int]bool, maxUpstreamTries)
		if primary >= 0 && healthy[primary] && !seen[primary] {
			out = append(out, s.candidateFor(primary, urls, ids))
			seen[primary] = true
		}
		for _, idx := range cycle {
			if len(out) >= maxUpstreamTries {
				break
			}
			if idx >= 0 && idx < n && healthy[idx] && !seen[idx] {
				out = append(out, s.candidateFor(idx, urls, ids))
				seen[idx] = true
			}
		}
		return out
	}

	switch {
	case cfg.RotateMode == "per_request" && n > 1:
		s.orderMu.Lock()
		cycle := s.nextCycleOrderLocked(n)
		s.orderMu.Unlock()
		return build(-1, cycle)
	case cfg.RotateMode == "sticky" && n > 1:
		s.orderMu.Lock()
		var cycle []int
		if affIdx >= 0 {
			// Preserve the affinity without consuming another primary slot;
			// use a fresh order snapshot as fallback ordering.
			cycle = s.currentCycleOrderLocked(n)
		} else {
			cycle = s.nextCycleOrderLocked(n)
		}
		s.orderMu.Unlock()
		primary := affIdx
		if primary < 0 {
			for _, idx := range cycle {
				if healthy[idx] {
					primary = idx
					break
				}
			}
			if primary >= 0 && targetKey != "" {
				s.healthMu.Lock()
				if s.affinity == nil {
					s.affinity = map[string]upstreamAffinity{}
				}
				s.affinity[targetKey] = upstreamAffinity{idx: primary, expires: now.Add(upstreamAffinityTTL)}
				s.healthMu.Unlock()
			}
		}
		return build(primary, cycle)
	default:
		// Single endpoint or fixed/interval selection: keep the configured
		// primary, but fail fast while it is in cooldown.
		if healthy[0] {
			return []upstreamCandidate{s.candidateFor(0, urls, ids)}
		}
		for i := 0; i < n; i++ {
			if healthy[i] {
				return []upstreamCandidate{s.candidateFor(i, urls, ids)}
			}
		}
		return nil
	}
}

func (s *UpstreamProxyStore) currentCycleOrderLocked(n int) []int {
	if len(s.order) != n {
		s.order = make([]int, n)
		for i := range s.order {
			s.order[i] = i
		}
		rand.Shuffle(n, func(i, j int) { s.order[i], s.order[j] = s.order[j], s.order[i] })
		s.orderPos = 0
	}
	if s.orderPos >= n {
		s.orderPos = 0
	}
	out := make([]int, n)
	for i := 0; i < n; i++ {
		out[i] = s.order[(s.orderPos+i)%n]
	}
	return out
}

func (s *UpstreamProxyStore) recordSuccess(idx int, targetKey string, latency time.Duration) {
	if s == nil || idx < 0 {
		return
	}
	now := time.Now()
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	delete(s.globalCooldown, idx)
	if targetKey == "" {
		return
	}
	if s.health == nil {
		s.health = map[string]map[int]*upstreamHealthState{}
	}
	st := s.health[targetKey]
	if st == nil {
		st = map[int]*upstreamHealthState{}
		s.health[targetKey] = st
	}
	h := st[idx]
	if h == nil {
		h = &upstreamHealthState{}
		st[idx] = h
	}
	h.failures = 0
	h.cooldownUntil = time.Time{}
	h.rateLimitedUntil = time.Time{}
	h.lastSuccess = now
	h.lastLatency = latency
	h.lastCode = ""
	s.pruneHealthLocked(now)
}

func (s *UpstreamProxyStore) recordFailure(idx int, targetKey, code string, global bool) {
	if s == nil || idx < 0 {
		return
	}
	now := time.Now()
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if global {
		if s.globalCooldown == nil {
			s.globalCooldown = map[int]time.Time{}
		}
		s.globalCooldown[idx] = now.Add(upstreamCooldownBase)
	}
	if targetKey == "" {
		return
	}
	if s.health == nil {
		s.health = map[string]map[int]*upstreamHealthState{}
	}
	st := s.health[targetKey]
	if st == nil {
		st = map[int]*upstreamHealthState{}
		s.health[targetKey] = st
	}
	h := st[idx]
	if h == nil {
		h = &upstreamHealthState{}
		st[idx] = h
	}
	h.failures++
	h.lastFailure = now
	h.lastCode = code
	backoff := upstreamCooldownBase
	for i := 1; i < h.failures && backoff < upstreamCooldownMax; i++ {
		backoff *= 2
	}
	if backoff > upstreamCooldownMax {
		backoff = upstreamCooldownMax
	}
	h.cooldownUntil = now.Add(backoff)
	if a, ok := s.affinity[targetKey]; ok && a.idx == idx {
		delete(s.affinity, targetKey)
	}
	s.pruneHealthLocked(now)
}

func (s *UpstreamProxyStore) recordRateLimit(idx int, targetKey string) {
	if s == nil || idx < 0 || targetKey == "" {
		return
	}
	now := time.Now()
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if s.health == nil {
		s.health = map[string]map[int]*upstreamHealthState{}
	}
	st := s.health[targetKey]
	if st == nil {
		st = map[int]*upstreamHealthState{}
		s.health[targetKey] = st
	}
	h := st[idx]
	if h == nil {
		h = &upstreamHealthState{}
		st[idx] = h
	}
	h.rateLimitedUntil = now.Add(upstreamRateLimitCooldown)
	h.lastFailure = now
	h.lastCode = EgressErrorRateLimited
	if a, ok := s.affinity[targetKey]; ok && a.idx == idx {
		delete(s.affinity, targetKey)
	}
	s.pruneHealthLocked(now)
}

func (s *UpstreamProxyStore) pruneHealthLocked(now time.Time) {
	if len(s.health) <= 2048 {
		return
	}
	for target, st := range s.health {
		for idx, h := range st {
			if h == nil || (now.Sub(h.lastFailure) > upstreamHealthRetention && now.Sub(h.lastSuccess) > upstreamHealthRetention) {
				delete(st, idx)
			}
		}
		if len(st) == 0 {
			delete(s.health, target)
		}
	}
	if len(s.affinity) > 4096 {
		for target, a := range s.affinity {
			if now.After(a.expires) {
				delete(s.affinity, target)
			}
		}
	}
}

// HealthSnapshot returns sanitized passive health for the current upstream
// configuration. It uses opaque proxy ids (never addresses/credentials).
func (s *UpstreamProxyStore) HealthSnapshot() UpstreamHealthSnapshot {
	cfg, urls, ids, _ := s.snapshotFull()
	out := UpstreamHealthSnapshot{
		Mode:       cfg.Mode,
		ProxyCount: len(urls),
		Proxies:    make([]UpstreamProxyHealth, len(urls)),
	}
	for i := range urls {
		id := ""
		if i < len(ids) {
			id = ids[i]
		}
		if id == "" {
			id = fmt.Sprintf("proxy-%d", i+1)
		}
		out.Proxies[i].ProxyID = id
	}
	if s == nil {
		return out
	}
	now := time.Now()
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if len(urls) > 0 {
		for idx := range urls {
			if until := s.globalCooldown[idx]; now.Before(until) {
				out.Proxies[idx].GlobalCooldown = true
			}
		}
		type latest struct {
			fail time.Time
			succ time.Time
			code string
		}
		latestByProxy := make([]latest, len(out.Proxies))
		for _, st := range s.health {
			out.TargetCount++
			for idx, h := range st {
				if h == nil || idx < 0 || idx >= len(out.Proxies) {
					continue
				}
				p := &out.Proxies[idx]
				if now.Before(h.rateLimitedUntil) {
					p.RateLimitedTargets++
				} else if now.Before(h.cooldownUntil) {
					p.CooldownTargets++
				}
				if h.failures > 0 && now.Before(h.cooldownUntil) {
					p.FailingTargets++
				}
			}
		}
		// Second pass merges the newest failure/success timestamp per proxy.
		for _, st := range s.health {
			for idx, h := range st {
				if h == nil || idx < 0 || idx >= len(out.Proxies) {
					continue
				}
				if h.lastFailure.After(latestByProxy[idx].fail) {
					latestByProxy[idx].fail = h.lastFailure
					latestByProxy[idx].code = h.lastCode
				}
				if h.lastSuccess.After(latestByProxy[idx].succ) {
					latestByProxy[idx].succ = h.lastSuccess
				}
			}
		}
		for idx := range out.Proxies {
			if !latestByProxy[idx].fail.IsZero() {
				out.Proxies[idx].LastFailure = latestByProxy[idx].fail.UTC().Format(time.RFC3339Nano)
			}
			if !latestByProxy[idx].succ.IsZero() {
				out.Proxies[idx].LastSuccess = latestByProxy[idx].succ.UTC().Format(time.RFC3339Nano)
			}
			out.Proxies[idx].LastErrorCode = latestByProxy[idx].code
		}
	}
	return out
}

func classifyUpstreamErr(err error) (code string, global bool) {
	if err == nil {
		return EgressErrorUpstreamUnavailable, false
	}
	var ue *UpstreamProxyError
	if errors.As(err, &ue) && ue != nil && ue.Code != "" {
		global := ue.Code == EgressErrorUpstreamAuth || ue.Code == EgressErrorUpstreamUnavailable
		return ue.Code, global
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return EgressErrorUpstreamTimeout, false
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "timed out") || strings.Contains(low, "http 504") || strings.Contains(low, "deadline exceeded"):
		return EgressErrorUpstreamTimeout, false
	case strings.Contains(low, "407") || strings.Contains(low, "authentication"):
		return EgressErrorUpstreamAuth, true
	case strings.Contains(low, "connection refused") || strings.Contains(low, "no such host") || strings.Contains(low, "dns lookup failed") ||
		strings.Contains(low, "tls handshake failed") || strings.Contains(low, "socks5"):
		return EgressErrorUpstreamUnavailable, true
	case strings.Contains(low, "connect failed (http"):
		return EgressErrorUpstreamUnavailable, false
	default:
		return EgressErrorUpstreamUnavailable, false
	}
}

type upstreamDialResult struct {
	cand    upstreamCandidate
	conn    net.Conn
	err     error
	skipped bool
}

// dialCandidatesHedged tries candidates with staggered starts. The first
// successful CONNECT/tunnel wins; losers are canceled and any late connection
// is closed. Failures are recorded per (target, candidate) for passive health.
func (s *UpstreamProxyStore) dialCandidatesHedged(ctx context.Context, targetAddr string, candidates []upstreamCandidate) (net.Conn, UpstreamMeta, error) {
	if len(candidates) == 0 {
		return nil, UpstreamMeta{ErrorCode: EgressErrorUpstreamCooldown}, newUpstreamProxyError(EgressErrorUpstreamCooldown, "", 0, targetAddr, errors.New("all upstream proxies are temporarily unavailable for this target"))
	}
	targetKey := normalizeUpstreamTarget(targetAddr)
	raceCtx, cancel := context.WithTimeout(ctx, upstreamTotalTimeout)
	defer cancel()
	var winnerSet atomic.Bool
	var attempts atomic.Int32
	results := make(chan upstreamDialResult, len(candidates))

	for i, cand := range candidates {
		go func(i int, cand upstreamCandidate) {
			if i > 0 {
				timer := time.NewTimer(time.Duration(i) * upstreamHedgeDelay)
				select {
				case <-raceCtx.Done():
					timer.Stop()
					results <- upstreamDialResult{cand: cand, skipped: true}
					return
				case <-timer.C:
				}
			}
			attempts.Add(1)
			actx, acancel := context.WithTimeout(raceCtx, upstreamAttemptTimeout)
			defer acancel()
			start := time.Now()
			conn, err := dialViaUpstreamProxy(actx, cand.url, targetAddr)
			if err != nil {
				// Do not penalize a candidate whose attempt was canceled only
				// because another candidate won or the caller disconnected.
				if !(raceCtx.Err() != nil && (ctx.Err() != nil || winnerSet.Load())) {
					code, global := classifyUpstreamErr(err)
					if rctx := raceCtx.Err(); rctx != nil && ctx.Err() == nil && !winnerSet.Load() {
						code = EgressErrorUpstreamTimeout
					}
					s.recordFailure(cand.idx, targetKey, code, global)
				}
				results <- upstreamDialResult{cand: cand, err: err}
				return
			}
			if raceCtx.Err() != nil || winnerSet.Load() {
				_ = conn.Close()
				results <- upstreamDialResult{cand: cand, skipped: true}
				return
			}
			// Latency is tracked only for the successful candidate once the
			// coordinator accepts it; keep it here as a hint through a wrapper.
			_ = start
			results <- upstreamDialResult{cand: cand, conn: conn}
		}(i, cand)
	}

	pending := len(candidates)
	var lastErr error
	lastCand := candidates[0]
	attempted := 0
	for pending > 0 {
		select {
		case <-raceCtx.Done():
			if ctx.Err() != nil {
				return nil, UpstreamMeta{ProxyID: lastCand.id, Attempts: attempted, ErrorCode: EgressErrorUpstreamUnavailable}, ctx.Err()
			}
			id := lastCand.id
			n := attempted
			if n == 0 {
				n = int(attempts.Load())
			}
			return nil, UpstreamMeta{ProxyID: id, Attempts: n, ErrorCode: EgressErrorUpstreamTimeout},
				newUpstreamProxyError(EgressErrorUpstreamTimeout, id, n, targetKey, errors.New("upstream proxy timed out"))
		case res := <-results:
			pending--
			if res.skipped {
				continue
			}
			attempted++
			if res.conn != nil {
				if winnerSet.CompareAndSwap(false, true) {
					cancel()
					// Drain any already in-flight losers and close their
					// connections; goroutines never block because cap=len.
					go func(remaining int) {
						for ; remaining > 0; remaining-- {
							r := <-results
							if r.conn != nil {
								_ = r.conn.Close()
							}
						}
					}(pending)
					s.recordSuccess(res.cand.idx, targetKey, 0)
					return res.conn, UpstreamMeta{ProxyID: res.cand.id, Attempts: attempted}, nil
				}
				_ = res.conn.Close()
				continue
			}
			lastCand = res.cand
			lastErr = res.err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("upstream proxy unavailable")
	}
	code, _ := classifyUpstreamErr(lastErr)
	if code == "" {
		code = EgressErrorUpstreamUnavailable
	}
	return nil, UpstreamMeta{ProxyID: lastCand.id, Attempts: attempted, ErrorCode: code},
		newUpstreamProxyError(code, lastCand.id, attempted, targetKey, sanitizeUpstreamErr(lastErr))
}

type upstreamHTTPResult struct {
	cand    upstreamCandidate
	resp    *http.Response
	err     error
	skipped bool
}

func cloneRequestForUpstream(ctx context.Context, req *http.Request, hasGetBody bool) (*http.Request, error) {
	clone := req.Clone(ctx)
	if req.Body == nil || req.Body == http.NoBody {
		return clone, nil
	}
	if !hasGetBody {
		return clone, nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	clone.Body = body
	return clone, nil
}

func (s *UpstreamProxyStore) roundTripCandidatesHedged(ctx context.Context, req *http.Request, targetKey string, candidates []upstreamCandidate) (*http.Response, upstreamCandidate, UpstreamMeta, error) {
	if len(candidates) == 0 {
		return nil, upstreamCandidate{}, UpstreamMeta{ErrorCode: EgressErrorUpstreamCooldown},
			newUpstreamProxyError(EgressErrorUpstreamCooldown, "", 0, targetKey, errors.New("all upstream proxies are temporarily unavailable for this target"))
	}
	replayable := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
	if !replayable && len(candidates) > 1 {
		candidates = candidates[:1]
	}
	// raceCtx bounds only header-selection / racing phase. Winner response bodies must NOT
	// be bound to raceCtx (cancelling raceCtx on return used to sever the winner's body stream).
	raceCtx, raceCancel := context.WithTimeout(ctx, upstreamTotalTimeout)
	defer raceCancel()
	var winnerSet atomic.Bool
	var attempts atomic.Int32
	results := make(chan upstreamHTTPResult, len(candidates))
	cancels := make([]context.CancelFunc, 0, len(candidates))
	for i, cand := range candidates {
		candCtx, candCancel := context.WithCancel(ctx)
		cancels = append(cancels, candCancel)
		go func(i int, cand upstreamCandidate, actx context.Context, cancelBody context.CancelFunc) {
			if i > 0 {
				timer := time.NewTimer(time.Duration(i) * upstreamHedgeDelay)
				select {
				case <-raceCtx.Done():
					timer.Stop()
					cancelBody()
					results <- upstreamHTTPResult{cand: cand, skipped: true}
					return
				case <-timer.C:
				}
			}
			attempts.Add(1)
			attemptReq, cerr := cloneRequestForUpstream(actx, req, replayable)
			if cerr != nil {
				cancelBody()
				results <- upstreamHTTPResult{cand: cand, err: cerr}
				return
			}
			resp, err := s.roundTripOnceViaProxy(actx, cand.url, attemptReq)
			if err != nil {
				cancelBody()
				if !(raceCtx.Err() != nil && (ctx.Err() != nil || winnerSet.Load())) {
					code, global := classifyUpstreamErr(err)
					if rctx := raceCtx.Err(); rctx != nil && ctx.Err() == nil && !winnerSet.Load() {
						code = EgressErrorUpstreamTimeout
					}
					s.recordFailure(cand.idx, targetKey, code, global)
				}
				results <- upstreamHTTPResult{cand: cand, err: err}
				return
			}
			if raceCtx.Err() != nil || winnerSet.Load() {
				_ = resp.Body.Close()
				cancelBody()
				results <- upstreamHTTPResult{cand: cand, skipped: true}
				return
			}
			results <- upstreamHTTPResult{cand: cand, resp: resp}
		}(i, cand, candCtx, candCancel)
	}
	pending := len(candidates)
	var lastErr error
	lastCand := candidates[0]
	attempted := 0
	for pending > 0 {
		select {
		case <-raceCtx.Done():
			// Cancel all candidates on hard timeout / caller cancel.
			for _, c := range cancels {
				c()
			}
			if ctx.Err() != nil {
				return nil, upstreamCandidate{}, UpstreamMeta{ProxyID: lastCand.id, Attempts: attempted, ErrorCode: EgressErrorUpstreamUnavailable}, ctx.Err()
			}
			n := attempted
			if n == 0 {
				n = int(attempts.Load())
			}
			return nil, lastCand, UpstreamMeta{ProxyID: lastCand.id, Attempts: n, ErrorCode: EgressErrorUpstreamTimeout},
				newUpstreamProxyError(EgressErrorUpstreamTimeout, lastCand.id, n, targetKey, errors.New("upstream proxy timed out"))
		case res := <-results:
			pending--
			if res.skipped {
				continue
			}
			attempted++
			if res.resp != nil {
				if winnerSet.CompareAndSwap(false, true) {
					// Cancel losing candidates after their pending results drain so winner body remains live.
					go func(remaining int) {
						for ; remaining > 0; remaining-- {
							r := <-results
							if r.resp != nil && r.resp.Body != nil {
								_ = r.resp.Body.Close()
							}
						}
					}(pending)
					s.recordSuccess(res.cand.idx, targetKey, 0)
					return res.resp, res.cand, UpstreamMeta{ProxyID: res.cand.id, Attempts: attempted}, nil
				}
				_ = res.resp.Body.Close()
				continue
			}
			lastCand = res.cand
			lastErr = res.err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("upstream proxy unavailable")
	}
	code, _ := classifyUpstreamErr(lastErr)
	if code == "" {
		code = EgressErrorUpstreamUnavailable
	}
	return nil, lastCand, UpstreamMeta{ProxyID: lastCand.id, Attempts: attempted, ErrorCode: code},
		newUpstreamProxyError(code, lastCand.id, attempted, targetKey, sanitizeUpstreamErr(lastErr))
}

// isPrivateEgressAddr reports whether addr belongs to a non-public/reserved
// range that must use the explicit private egress route when one is configured.
func isPrivateEgressAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	return IsDefaultDeniedAddr(addr)
}
