// Package llmcfg turns stored model profiles (next/models) into kernel/llm
// providers: proxy + SSRF guard, custom headers, user agent, session header,
// output cap field, thinking / reasoning effort, per-profile rate limiting,
// retry wrapper, usage recording and the failover chain.
package llmcfg

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/llmpool"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/proxyhttp"
	"github.com/telagod/safeguard/next/usage"
)

// ParseHeaders parses "Name: Value" lines into a header map.
func ParseHeaders(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		val = strings.TrimSpace(val)
		if name != "" {
			out[name] = val
		}
	}
	return out
}

// ValidateHeaders checks a "Name: Value" header block before saving.
func ValidateHeaders(raw string) error {
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "" {
			return fmt.Errorf("line %d: expected 'Name: Value'", i+1)
		}
		for _, r := range name {
			if r <= 0x20 || r >= 0x7f {
				return fmt.Errorf("line %d: invalid header name %q", i+1, name)
			}
		}
	}
	return nil
}

// InjectPrivateEndpoints adds well-known local endpoints (ollama) to a guard.
func InjectPrivateEndpoints(g *netguard.Guard) {
	if g == nil {
		return
	}
	g.AllowEndpoint("127.0.0.1:11434")
	g.AllowEndpoint("localhost:11434")
}

// HTTPClientFor builds the guarded HTTP client for a profile (proxy-aware).
func HTTPClientFor(g *netguard.Guard, c *models.Config) (*http.Client, error) {
	if g == nil {
		g = netguard.New()
	}
	if strings.TrimSpace(c.Proxy) != "" {
		pu, err := g.ValidateProxyURL(context.Background(), c.Proxy)
		if err != nil {
			return nil, fmt.Errorf("profile proxy: %w", err)
		}
		// Streaming LLM calls may legitimately run for minutes; the total
		// timeout stays off and the provider's idle watchdog bounds stalls.
		return g.HTTPClientViaProxy(0, pu), nil
	}
	// Route model traffic through the platform egress proxy sandbox by default
	// so model providers never see the host's direct IP.
	if eff := proxyhttp.ProxyFor(""); eff != "" {
		if tr, terr := proxyhttp.CachedTransportForProxy(eff); terr == nil {
			return &http.Client{Timeout: 0, Transport: tr}, nil
		}
	}
	return g.HTTPClient(0), nil
}

// BuildProvider builds the bare kernel provider for one profile (no pool, no
// usage recording; wrapped by WrapProfile).
func BuildProvider(g *netguard.Guard, c *models.Config) (llm.Provider, error) {
	if c == nil {
		return nil, errors.New("nil model config")
	}
	if c.Format == models.FormatOllama {
		InjectPrivateEndpoints(g)
	}
	hc, err := HTTPClientFor(g, c)
	if err != nil {
		return nil, err
	}
	headers := ParseHeaders(c.CustomHeaders)
	if c.UserAgent != "" {
		headers["User-Agent"] = c.UserAgent
	}
	switch c.SessionHeaderMode {
	case "custom":
		if c.SessionHeaderKey != "" {
			// Stable value per profile (NOT UnixNano per call) so gateway sticky session / prompt cache holds.
			headers[c.SessionHeaderKey] = "safeguard-profile-" + strconv.FormatInt(c.ID, 10)
		}
	case "auto":
		headers["X-Session-Id"] = "safeguard-profile-" + strconv.FormatInt(c.ID, 10)
	}
	pc := llm.ProviderConfig{
		Format:          llm.Format(models.WireFormat(c.Format)),
		BaseURL:         c.BaseURL,
		APIKey:          c.APIKey,
		Model:           c.Model,
		Headers:         headers,
		HTTPClient:      hc,
		IdleTimeout:     120 * time.Second,
		MaxTokens:       c.MaxTokens,
		Temperature:     c.Temperature,
		ReasoningEffort: c.ReasoningEffort,
		ThinkingType:    c.ThinkingType,
		MaxTokensField:  c.MaxTokensField,
	}
	if c.PromptCacheKey == "session" || c.PromptCacheKey == "auto" {
		pc.PromptCacheKey = "safeguard-sess-" + strconv.FormatInt(c.ID, 10)
	}
	if pc.Format == llm.FormatAnthropic && pc.MaxTokensField != "" {
		pc.MaxTokensField = ""
	}
	return llm.NewProvider(pc)
}

// BuildRecorded builds a provider for one profile with usage recording and
// per-profile rate limiting, without retry wrapping.
func BuildRecorded(g *netguard.Guard, c *models.Config, sink usage.Sink) (llm.Provider, error) {
	p, err := BuildProvider(g, c)
	if err != nil {
		return nil, err
	}
	var out llm.Provider = p
	if sink != nil {
		out = usage.NewRecorder(out, sink, c.ID, c.Name, c.Model, c.Format)
	}
	if c.RatePerSecond > 0 || c.RatePerMinute > 0 {
		out = &rateLimited{inner: out, lim: limiterFor(c.ID, c.RatePerSecond, c.RatePerMinute)}
	}
	return out, nil
}

// retryConfig maps the profile's connect retry rule to llm.RetryConfig.
func retryConfig(c *models.Config) llm.RetryConfig {
	// Single-owner retry policy: llmpool failover + orch outer backoff handle chain recovery.
	// Keep inner retries tiny (1) to avoid 5x*16x = 80x full-context request storms on 429/5xx.
	rc := llm.RetryConfig{MaxRetries: 1, BaseBackoff: 800 * time.Millisecond, MaxBackoff: 15 * time.Second}
	if c != nil && c.Retry.Connect.Attempts != 0 {
		if c.Retry.Connect.Attempts < 0 {
			rc.MaxRetries = 0
		} else {
			rc.MaxRetries = c.Retry.Connect.Attempts
		}
	}
	if c != nil && c.Retry.Connect.IntervalMS > 0 {
		rc.BaseBackoff = time.Duration(c.Retry.Connect.IntervalMS) * time.Millisecond
		if rc.MaxBackoff < rc.BaseBackoff {
			rc.MaxBackoff = rc.BaseBackoff
		}
	}
	return rc
}

// GlobalRulesFromPolicy converts the stored global retry policy error rules.
func GlobalRulesFromPolicy(rp models.RetryPolicy) []llmpool.Rule {
	out := make([]llmpool.Rule, 0, len(rp.ErrorRules))
	for _, er := range rp.ErrorRules {
		out = append(out, llmpool.Rule{Status: er.Status, Action: er.Action, HardFailure: er.HardFailure})
	}
	return out
}

// RulesForProfile returns the profile's own error rules (overlaid on globals
// for statuses it does not mention are handled by llmpool via decide first
// matching; profile rules take precedence because they are passed as member
// rules).
func RulesForProfile(c *models.Config, global []llmpool.Rule) []llmpool.Rule {
	if c == nil || len(c.Retry.ErrorRules) == 0 {
		return global
	}
	seen := map[string]bool{}
	out := make([]llmpool.Rule, 0, len(c.Retry.ErrorRules)+len(global))
	for _, er := range c.Retry.ErrorRules {
		st := strings.ToLower(strings.TrimSpace(er.Status))
		seen[st] = true
		out = append(out, llmpool.Rule{Status: st, Action: er.Action, HardFailure: er.HardFailure})
	}
	for _, g := range global {
		if !seen[strings.ToLower(g.Status)] {
			out = append(out, g)
		}
	}
	return out
}

// BuildForRun builds the provider chain for one run.
//
// Chain resolution:
//   - explicit run.ProfileIDs (validated, enabled) first, in order;
//   - otherwise, if the run pinned a profile (ModelConfigID > 0):
//     that profile alone, unless pool bind_fallback is enabled (then it is
//     followed by the pool chain);
//   - otherwise the global pool: active profile, then the rest by priority
//     DESC (excluding pool_exclude and disabled ones) when pool.Enabled; when
//     the pool is disabled only the active profile is used.
//
// The returned provider re-resolves the chain on every Stream call so profile
// edits and breaker changes take effect without restarting the run.
func BuildForRun(g *netguard.Guard, store Lookup, sink usage.Sink, health *llmpool.Registry, poolEnabled, bindFallback bool, globalRules []llmpool.Rule, pinnedID int64, chainIDs []int64) llm.Provider {
	return &chainProvider{
		g: g, store: store, sink: sink, health: health, poolEnabled: poolEnabled,
		bindFallback: bindFallback, globalRules: globalRules, pinnedID: pinnedID, chainIDs: chainIDs,
	}
}

// Lookup is the profile source for BuildForRun (implemented by *models.Manager).
type Lookup interface {
	Resolve(ctx context.Context, id int64) (*models.Config, error)
	ListAll(ctx context.Context) ([]*models.Config, error)
}

// ResolverAdapter adapts models.Manager to Lookup (Resolve + ListAll).
type ResolverAdapter struct{ M *models.Manager }

// Resolve implements Lookup.
func (a ResolverAdapter) Resolve(ctx context.Context, id int64) (*models.Config, error) {
	return a.M.Resolve(ctx, id)
}

// ListAll implements Lookup.
func (a ResolverAdapter) ListAll(ctx context.Context) ([]*models.Config, error) {
	return a.M.ListFull(ctx)
}

type chainProvider struct {
	g            *netguard.Guard
	store        Lookup
	sink         usage.Sink
	health       *llmpool.Registry
	poolEnabled  bool
	bindFallback bool
	globalRules  []llmpool.Rule
	pinnedID     int64
	chainIDs     []int64
	// dynamicPinned optionally overrides pinnedID/chainIDs on every resolution
	// (e.g. runs that follow the platform default channel live rather than the
	// snapshot pinned when execute() started).
	dynamicPinned func() (int64, []int64)
}

// WithDynamicPinned sets a live resolver for the run's pinned profile and explicit
// chain so changing the platform default (or DB model_config_id) takes effect on
// the very next LLM request of an already-running worker without restarting it.
func WithDynamicPinned(p llm.Provider, fn func() (int64, []int64)) llm.Provider {
	if cp, ok := p.(*chainProvider); ok {
		cp.dynamicPinned = fn
	}
	return p
}

func (p *chainProvider) resolveMembers(ctx context.Context) ([]*llmpool.Member, error) {
	pinnedID, chainIDs := p.pinnedID, p.chainIDs
	if p.dynamicPinned != nil {
		pinnedID, chainIDs = p.dynamicPinned()
	}
	all, err := p.store.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*models.Config{}
	for _, c := range all {
		byID[c.ID] = c
	}
	var picked []*models.Config
	add := func(c *models.Config, active bool) {
		if c == nil || !c.Enabled {
			return
		}
		for _, x := range picked {
			if x.ID == c.ID {
				return
			}
		}
		picked = append(picked, c)
		_ = active
	}
	if len(chainIDs) > 0 {
		for _, id := range chainIDs {
			if c, ok := byID[id]; ok {
				add(c, len(picked) == 0)
			}
		}
	} else if pinnedID > 0 {
		if c, ok := byID[pinnedID]; ok {
			add(c, true)
		}
		if p.bindFallback && p.poolEnabled {
			p.appendPool(picked, all, add)
		}
	} else if p.poolEnabled {
		p.appendPool(picked, all, add)
	} else {
		for _, c := range all {
			if c.IsDefault {
				add(c, true)
				break
			}
		}
	}
	if len(picked) == 0 {
		// Fallback: any enabled profile (prefer active).
		for _, c := range all {
			if c.Enabled && c.IsDefault {
				add(c, true)
			}
		}
		if len(picked) == 0 {
			for _, c := range all {
				if c.Enabled {
					add(c, true)
				}
			}
		}
	}
	if len(picked) == 0 {
		return nil, errors.New("no enabled model profile configured")
	}
	members := make([]*llmpool.Member, 0, len(picked))
	for i, c := range picked {
		prov, berr := BuildRecorded(p.g, c, p.sink)
		if berr != nil {
			continue
		}
		rank := c.Priority
		if i == 0 && len(chainIDs) == 0 && pinnedID == 0 && c.IsDefault {
			rank = llmpool.RankActive
		}
		m := &llmpool.Member{
			ID: c.ID, Name: c.Name, Model: c.Model, Format: c.Format, Priority: c.Priority,
			Active: c.IsDefault, Rank: rank, WindowTokens: c.ContextWindowTokens(),
			Prov:    llm.WithRetry(prov, retryConfig(c)),
			Retries: 0, Rules: RulesForProfile(c, p.globalRules),
		}
		if i == 0 {
			m.Rank = llmpool.RankActive
		}
		members = append(members, m)
	}
	if len(members) == 0 {
		return nil, errors.New("no usable model profile")
	}
	return members, nil
}

func (p *chainProvider) appendPool(picked []*models.Config, all []*models.Config, add func(*models.Config, bool)) {
	// The active (default) profile heads the chain: the pool's contract says
	// the active profile goes first, then the rest by priority DESC / id ASC.
	sorted := append([]*models.Config(nil), all...)
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			better := false
			switch {
			case sorted[j].IsDefault != sorted[i].IsDefault:
				better = sorted[j].IsDefault
			case sorted[j].Priority != sorted[i].Priority:
				better = sorted[j].Priority > sorted[i].Priority
			default:
				better = sorted[j].ID < sorted[i].ID
			}
			if better {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	for _, c := range sorted {
		if c.PoolExclude {
			continue
		}
		add(c, c.IsDefault)
	}
}

type cachedChainEntry struct {
	key     string
	members []*llmpool.Member
	pool    llm.Provider
}

var chainProvCache sync.Map // *chainProvider -> *cachedChainEntry

func (p *chainProvider) resolveCached(ctx context.Context) (llm.Provider, error) {
	members, err := p.resolveMembers(ctx)
	if err != nil {
		return nil, err
	}
	// Key by member IDs + model + updated config signature so edits invalidate promptly;
	// TTL cap 15s ensures breaker/proxy settings changes still refresh.
	var sig strings.Builder
	for _, m := range members {
		fmt.Fprintf(&sig, "%d:%s:%d|", m.ID, m.Model, m.Priority)
	}
	key := sig.String() + fmt.Sprint(time.Now().Unix()/15)
	if v, ok := chainProvCache.Load(p); ok {
		e := v.(*cachedChainEntry)
		if e.key == key {
			return e.pool, nil
		}
	}
	pool := llmpool.New(members, p.health, p.globalRules)
	chainProvCache.Store(p, &cachedChainEntry{key: key, members: members, pool: pool})
	return pool, nil
}

func (p *chainProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	pool, err := p.resolveCached(ctx)
	if err != nil {
		return func(yield func(llm.StreamEvent, error) bool) {
			yield(llm.StreamEvent{}, err)
		}
	}
	return pool.Stream(ctx, req)
}

// --- rate limiting (per profile, shared across runs) ---

type rateLimiter struct {
	mu       sync.Mutex
	rps      int
	rpm      int
	lastSec  time.Time
	lastMin  time.Time
	secCount int
	minCount int
}

var (
	limitersMu sync.Mutex
	limiters   = map[int64]*rateLimiter{}
)

func limiterFor(id int64, rps, rpm int) *rateLimiter {
	limitersMu.Lock()
	defer limitersMu.Unlock()
	l, ok := limiters[id]
	if !ok {
		l = &rateLimiter{}
		limiters[id] = l
	}
	l.rps, l.rpm = rps, rpm
	return l
}

func (l *rateLimiter) wait(ctx context.Context) error {
	if l.rps <= 0 && l.rpm <= 0 {
		return nil
	}
	for {
		l.mu.Lock()
		now := time.Now()
		if l.rps > 0 {
			if now.Sub(l.lastSec) >= time.Second {
				l.lastSec = now
				l.secCount = 0
			}
			if l.secCount >= l.rps {
				d := time.Second - now.Sub(l.lastSec)
				l.mu.Unlock()
				if err := sleepCtx(ctx, d); err != nil {
					return err
				}
				continue
			}
		}
		if l.rpm > 0 {
			if now.Sub(l.lastMin) >= time.Minute {
				l.lastMin = now
				l.minCount = 0
			}
			if l.minCount >= l.rpm {
				d := time.Minute - now.Sub(l.lastMin)
				l.mu.Unlock()
				if err := sleepCtx(ctx, d); err != nil {
					return err
				}
				continue
			}
		}
		l.secCount++
		l.minCount++
		l.mu.Unlock()
		return nil
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type rateLimited struct {
	inner llm.Provider
	lim   *rateLimiter
}

func (r *rateLimited) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if err := r.lim.wait(ctx); err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		for ev, err := range r.inner.Stream(ctx, req) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

var _ = url.URL{}
