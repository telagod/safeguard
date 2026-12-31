// Package llmpool implements LLM failover for the next platform: a Provider
// decorator over an ordered chain of model profiles that moves to the next
// profile when the current one cannot serve the request (no credit, bad key,
// rate limited, server error, network failure) and keeps a process-wide
// circuit breaker per profile that survives restarts.
//
// Semantics follow the main panel's llmpool: the active profile heads the
// chain, then the rest by priority DESC (pool_exclude ones skipped); members
// sharing a priority take turns going first; a deterministic failure
// (401/402/403/404) trips the breaker immediately, transient failures after
// `breakerAfter` consecutive failures; cooldowns follow 1m/5m/30m unless a
// fixed cooldown is configured; a success clears the state.
package llmpool

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/store"
)

// ErrExhausted is returned when every member of the chain failed.
var ErrExhausted = errors.New("LLM failover: all profiles unavailable")

// backoff is the cooling-off ladder by trip count.
var backoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// State is one profile's breaker state.
type State struct {
	Fails     int       `json:"fails"`
	Trips     int       `json:"trips"`
	OpenUntil time.Time `json:"open_until"`
	LastError string    `json:"last_error,omitempty"`
	LastAt    time.Time `json:"last_at"`
}

// Open reports whether the breaker is open.
func (s State) Open() bool { return time.Now().Before(s.OpenUntil) }

// CooldownSecs returns the remaining cooldown in whole seconds.
func (s State) CooldownSecs() int {
	d := time.Until(s.OpenUntil)
	if d <= 0 {
		return 0
	}
	return int(d.Seconds() + 0.5)
}

// Registry is the process-wide breaker registry.
type Registry struct {
	mu sync.Mutex
	m  map[int64]*State

	persist func(id int64, st State)
	forget  func(id int64)

	softTrip int
	cooldown time.Duration
}

// NewRegistry builds a registry; persist/forget may be nil.
func NewRegistry(persist func(id int64, st State), forget func(id int64)) *Registry {
	return &Registry{m: map[int64]*State{}, persist: persist, forget: forget}
}

// SetPolicy configures breakerAfter (0 = default 3) and a fixed cooldown
// (0 = the 1m/5m/30m ladder).
func (r *Registry) SetPolicy(breakerAfter int, cooldown time.Duration) {
	r.mu.Lock()
	r.softTrip, r.cooldown = breakerAfter, cooldown
	r.mu.Unlock()
}

// Policy returns the configured breakerAfter and cooldown.
func (r *Registry) Policy() (int, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tripAfterLocked(), r.cooldown
}

func (r *Registry) tripAfterLocked() int {
	if r.softTrip <= 0 {
		return 3
	}
	return r.softTrip
}

func (r *Registry) coolForLocked(trips int) time.Duration {
	if r.cooldown > 0 {
		return r.cooldown
	}
	if trips-1 < len(backoff) {
		return backoff[trips-1]
	}
	return backoff[len(backoff)-1]
}

// Restore seeds state loaded from the DB at startup.
func (r *Registry) Restore(id int64, st State) {
	r.mu.Lock()
	cp := st
	r.m[id] = &cp
	r.mu.Unlock()
}

// Get returns a copy of one profile's state.
func (r *Registry) Get(id int64) State {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.m[id]; st != nil {
		return *st
	}
	return State{}
}

// IsOpen reports whether profile id is cooling down.
func (r *Registry) IsOpen(id int64) bool { return r.Get(id).Open() }

// Pass clears a profile's breaker state after a successful call.
func (r *Registry) Pass(id int64) {
	r.mu.Lock()
	st := r.m[id]
	if st == nil || (st.Fails == 0 && st.Trips == 0 && st.OpenUntil.IsZero()) {
		r.mu.Unlock()
		return
	}
	delete(r.m, id)
	r.mu.Unlock()
	if r.forget != nil {
		r.forget(id)
	}
}

// Trip records one failed call. hard=true opens the breaker immediately.
func (r *Registry) Trip(id int64, errMsg string, hard bool) (tripped bool) {
	r.mu.Lock()
	st := r.m[id]
	if st == nil {
		st = &State{}
		r.m[id] = st
	}
	st.Fails++
	st.LastError = errMsg
	st.LastAt = time.Now()
	if hard || st.Fails >= r.tripAfterLocked() {
		st.Trips++
		st.OpenUntil = time.Now().Add(r.coolForLocked(st.Trips))
		st.Fails = 0
		tripped = true
	}
	cp := *st
	r.mu.Unlock()
	if r.persist != nil {
		r.persist(id, cp)
	}
	return tripped
}

// Reset clears one profile's state (or every profile when id == 0).
func (r *Registry) Reset(id int64) {
	r.mu.Lock()
	ids := []int64{}
	if id == 0 {
		for k := range r.m {
			ids = append(ids, k)
		}
		r.m = map[int64]*State{}
	} else {
		if _, ok := r.m[id]; ok {
			ids = append(ids, id)
		}
		delete(r.m, id)
	}
	r.mu.Unlock()
	if r.forget != nil {
		for _, i := range ids {
			r.forget(i)
		}
	}
}

// Snapshot copies all states.
func (r *Registry) Snapshot() map[int64]State {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int64]State, len(r.m))
	for k, v := range r.m {
		out[k] = *v
	}
	return out
}

// AllOpen reports whether every given profile id is currently cooling down.
func (r *Registry) AllOpen(ids []int64) bool {
	if len(ids) == 0 {
		return false
	}
	for _, id := range ids {
		if !r.IsOpen(id) {
			return false
		}
	}
	return true
}

// Member is one entry in a failover chain.
type Member struct {
	ID       int64
	Name     string
	Model    string
	Format   string
	Priority int
	Active   bool
	Rank     int
	// WindowTokens is the profile's context window; members too small for the
	// request are skipped.
	WindowTokens int
	Prov         llm.Provider
	// Retries controls pre-commit retries for this member (-1 = none; 0 =
	// default 1; n = n retries).
	Retries   int
	RetryWait time.Duration
	Rules     []Rule
}

// Rule mirrors an error policy rule (status "429"/"5xx", action).
type Rule struct {
	Status      string
	Action      string // retry_same | failover | reject
	HardFailure bool
}

// RankActive is the rank given to the chain head.
const RankActive = int(^uint(0)>>1) - 1

type chainProvider struct {
	members []*Member
	health  *Registry
	rr      atomic.Uint64
	rules   []Rule
}

// New builds a failover provider over members (already in chain order). An
// empty slice returns nil. A single-member chain is still a valid provider.
func New(members []*Member, health *Registry, globalRules []Rule) llm.Provider {
	if len(members) == 0 {
		return nil
	}
	if health == nil {
		health = NewRegistry(nil, nil)
	}
	return &chainProvider{members: members, health: health, rules: append([]Rule(nil), globalRules...)}
}

// ErrIsExhausted reports whether err is the chain-exhausted error.
func ErrIsExhausted(err error) bool { return errors.Is(err, ErrExhausted) }

func (p *chainProvider) order(req llm.Request) []*Member {
	est := estimateTokens(req)
	open := make([]*Member, 0, len(p.members))
	for _, m := range p.members {
		if p.health.IsOpen(m.ID) {
			continue
		}
		if m.WindowTokens > 0 && est > m.WindowTokens {
			continue
		}
		open = append(open, m)
	}
	if len(open) == 0 {
		// All breakers are open: probe the soonest-to-recover members first
		// rather than hammering members[0] for every caller.
		all := append([]*Member(nil), p.members...)
		sort.SliceStable(all, func(i, j int) bool {
			return p.health.Get(all[i].ID).OpenUntil.Before(p.health.Get(all[j].ID).OpenUntil)
		})
		return all
	}
	// Soft-degrade members that are failing right now but whose breaker hasn't
	// tripped yet (e.g. 1-2 consecutive 502s): keep them in the chain but after
	// healthy members so callers do not hit a known-bad profile first every time.
	rotated := rotateGroups(open, p.rr.Add(1)-1)
	if len(rotated) > 1 {
		healthy := make([]*Member, 0, len(rotated))
		degraded := make([]*Member, 0, len(rotated))
		now := time.Now()
		for _, m := range rotated {
			st := p.health.Get(m.ID)
			if st.Fails > 0 && !st.LastAt.IsZero() && now.Sub(st.LastAt) < 5*time.Minute {
				degraded = append(degraded, m)
			} else {
				healthy = append(healthy, m)
			}
		}
		if len(degraded) > 0 && len(healthy) > 0 {
			return append(healthy, degraded...)
		}
	}
	return rotated
}

func rotateGroups(in []*Member, n uint64) []*Member {
	out := make([]*Member, 0, len(in))
	for i := 0; i < len(in); {
		j := i + 1
		for j < len(in) && in[j].Rank == in[i].Rank {
			j++
		}
		g := in[i:j]
		if len(g) > 1 {
			off := int(n % uint64(len(g)))
			for k := range g {
				out = append(out, g[(k+off)%len(g)])
			}
		} else {
			out = append(out, g...)
		}
		i = j
	}
	return out
}

func (p *chainProvider) rulesFor(m *Member) []Rule {
	if m != nil && len(m.Rules) > 0 {
		return m.Rules
	}
	return p.rules
}

func (p *chainProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	order := p.order(req)
	return func(yield func(llm.StreamEvent, error) bool) {
		var lastErr error
		for i, m := range order {
			rules := p.rulesFor(m)
			retries := 1
			if m.Retries != 0 {
				retries = m.Retries
			}
			if retries < 0 {
				retries = 0
			}
			// Safety ceiling on per-member retry_same pre-commit attempts: a large
			// configured retry count on a failing 429/5xx channel must never trap the
			// request retrying the dead channel for minutes instead of failing over.
			if retries > 2 {
				retries = 2
			}
			// Each member serves with its own configured model: gaining via
			// failover must not resend the caller's model name (e.g. the default
			// profile's) to a provider that hosts a differently named model.
			memberReq := req
			if m.Model != "" {
				memberReq.Model = m.Model
			}
			var failed error
			for attempt := 0; ; attempt++ {
				emitted, retry := false, false
				failed = nil
				for ev, err := range m.Prov.Stream(ctx, memberReq) {
					if err != nil && !emitted {
						if d := decide(rules, err); d.found {
							switch d.action {
							case "retry_same":
								if attempt < retries && ctx.Err() == nil {
									retry = true
									failed = err
									break
								}
								failed = err
							case "failover":
								failed = err
							case "reject":
								// Never let a reject rule block failover for channel-level
								// outages (408/429/5xx); only request-shape 4xx errors reject.
								code := statusOf(err)
								if code == 408 || code == 429 || code >= 500 {
									failed = err
									break
								}
								yield(ev, err)
								return
							}
							break
						}
						if shouldFailover(ctx, err) {
							failed = err
							break
						}
					}
					emitted = true
					if !yield(ev, err) {
						return
					}
					if err != nil {
						return
					}
				}
				if retry {
					d := m.RetryWait
					if d <= 0 {
						d = 500 * time.Millisecond * time.Duration(1<<min(attempt, 3))
						if d > 4*time.Second {
							d = 4 * time.Second
						}
					}
					if d > 3*time.Second {
						d = 3 * time.Second
					}
					if sleepContext(ctx, d) {
						yield(llm.StreamEvent{}, ctx.Err())
						return
					}
					continue
				}
				break
			}
			if failed == nil {
				p.health.Pass(m.ID)
				return
			}
			lastErr = failed
			p.recordFailure(ctx, m, failed, rules)
			_ = i
		}
		if lastErr == nil {
			lastErr = ErrExhausted
		}
		var wrapped error = fmt.Errorf("%w: %w", ErrExhausted, lastErr)
		// If the whole pool failed solely because context is exceeded (all members rejected with context-length),
		// wrap ErrContextExceeded too so outer compaction/compaction logic can trigger instead of blind retries.
		if llm.IsContextExceeded(lastErr) {
			wrapped = &poolExhaustedContextErr{err: wrapped}
		}
		yield(llm.StreamEvent{}, wrapped)
	}
}

func (p *chainProvider) recordFailure(ctx context.Context, m *Member, err error, rules []Rule) {
	if m.ID == 0 {
		return
	}
	if d := decide(rules, err); d.found {
		if d.action == "reject" {
			// A user "reject" rule for 4xx request-level errors (400/422/413) is a
			// request problem, not profile health; however 408/429/5xx and transport
			// errors always indicate profile unavailability and MUST still trip
			// breaker health so other members are preferred on the next call.
			code := statusOf(err)
			if code != 408 && code != 429 && code < 500 {
				return
			}
		}
		if isContentRefusal(err) && !d.hard {
			// A content/safety refusal is the model's own policy, not an outage:
			// fail over without penalising the profile's health.
			return
		}
		p.health.Trip(m.ID, trimErr(err), d.hard)
		return
	}
	if !shouldFailover(ctx, err) {
		return
	}
	if isContentRefusal(err) {
		// A content/safety refusal is the model's own policy, not an outage:
		// fail over without penalising the profile's health.
		return
	}
	p.health.Trip(m.ID, trimErr(err), isHardFailure(err))
}

type decision struct {
	found  bool
	action string
	hard   bool
}

func decide(rules []Rule, err error) decision {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return decision{}
	}
	code := statusOf(err)
	if code == 0 {
		return decision{}
	}
	exact, family := itoa(code), itoa(code/100)+"xx"
	for _, want := range []string{exact, family} {
		for _, r := range rules {
			if strings.EqualFold(strings.TrimSpace(r.Status), want) {
				return decision{found: true, action: r.Action, hard: r.HardFailure}
			}
		}
	}
	// Built-in defaults: 401/402/403/404 hard-fail, 408/429/5xx fail over.
	switch {
	case code == 401 || code == 402 || code == 403 || code == 404:
		return decision{found: true, action: "failover", hard: true}
	case code == 408 || code == 429 || code >= 500:
		return decision{found: true, action: "failover"}
	case code == 400 && isContentRefusal(err):
		return decision{found: true, action: "failover"}
	case code == 413:
		return decision{found: true, action: "reject"}
	}
	return decision{}
}

// shouldFailover reports whether err justifies trying the next profile.
func shouldFailover(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if code := statusOf(err); code != 0 {
		switch code {
		case 400:
			return isContentRefusal(err)
		case 401, 402, 403, 404, 408, 429:
			return true
		default:
			return code >= 500
		}
	}
	return true
}

func isContentRefusal(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, code := range []string{"cyber_policy", "content_policy_violation", "invalid_prompt", "content_filter"} {
		if strings.Contains(s, code) {
			return true
		}
	}
	return false
}

func isHardFailure(err error) bool {
	switch statusOf(err) {
	case 401, 402, 403, 404:
		return true
	}
	return false
}

func statusOf(err error) int {
	if err == nil {
		return 0
	}
	var le *llm.Error
	if errors.As(err, &le) && le.StatusCode > 0 {
		return le.StatusCode
	}
	return 0
}

func trimErr(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	r := []rune(s)
	if len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-t.C:
		return false
	}
}

// estimateTokens roughly sizes a request (~3.5 chars/token) so members with a
// small window are skipped rather than failing.
func estimateTokens(req llm.Request) int {
	n := len(req.System)
	for _, m := range req.Messages {
		for _, b := range m.Content {
			n += len(b.Text) + len(b.Content) + len(b.ArgumentsJSON) + len(b.Name) + 16
		}
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description) + 200
	}
	if req.MaxTokens > 0 {
		n += req.MaxTokens * 7 / 2
	}
	return n * 2 / 7
}

// SnapshotFromStore is a helper to restore breaker state from the store.
func RestoreFromStore(r *Registry, rows []store.LLMHealth) {
	for _, h := range rows {
		r.Restore(h.ProfileID, State{Fails: h.Fails, Trips: h.Trips, OpenUntil: h.OpenUntil, LastError: h.LastError, LastAt: h.LastAt})
	}
}

type poolExhaustedContextErr struct{ err error }

func (e *poolExhaustedContextErr) Error() string { return e.err.Error() }
func (e *poolExhaustedContextErr) Unwrap() error { return e.err }
