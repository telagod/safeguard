package llmpool

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/telagod/safeguard/llmerrors"
	"github.com/Autumn-27/norma/llm"
)

// Member is one LLM profile in the chain, already built into a provider (wrapped
// with the recorder by the caller, so a failed attempt is still recorded under
// its own profile name).
type Member struct {
	ID       int64  // llm_profiles.id
	Name     string // profile name, for logs / UI
	Model    string
	Format   string // "anthropic" | "openai"
	Priority int    // the profile's configured priority (display only)
	Active   bool   // is_default (display only)
	// Rank is the ordering key the caller assigned: higher goes first, and members
	// sharing a Rank take turns leading (load-spreading across duplicate keys).
	// The caller encodes "active profile heads the chain" as a Rank above every
	// user-settable priority, so this type needs no policy of its own.
	Rank int
	// WindowTokens is the profile's context window in tokens. A member whose
	// window can't hold the request is skipped rather than made to fail on it.
	WindowTokens  int
	Prov          llm.Provider
	RetryAttempts int
	RetryInterval time.Duration
	// Rules holds the member's resolved per-profile error rules (overlaid on
	// global policy). Empty falls back to the pool's global rules.
	Rules []llmerrors.Rule
}

// RankActive is the Rank the caller gives the chain head (the active profile, or
// an explicitly bound one) so it always outranks any configured priority.
const RankActive = int(^uint(0)>>1) - 1

// ErrExhausted is returned when every member of the chain failed.
var ErrExhausted = errors.New("LLM failover: all profiles unavailable")

// Pool is an llm.Provider that fails over across an ordered chain of members.
// It is safe for concurrent use: members are immutable after construction and
// all mutable state lives in the shared Registry.
type Pool struct {
	members []*Member // in chain order (active first, then priority DESC)
	health  *Registry
	rr      atomic.Uint64 // rotates the starting point within an equal-priority group
	rules   []llmerrors.Rule
}

// New builds a Pool over members (already in chain order). Returns nil when the
// chain is empty. A single-member chain is still a valid Pool — it just behaves
// exactly like the bare provider.
func New(members []*Member, health *Registry) *Pool {
	return NewWithPolicy(members, health, nil)
}

// NewWithPolicy builds a Pool with fallback HTTP error rules layered beneath each
// member's resolved Rules.
func NewWithPolicy(members []*Member, health *Registry, rules []llmerrors.Rule) *Pool {
	if len(members) == 0 {
		return nil
	}
	if health == nil {
		health = NewRegistry(nil, nil)
	}
	return &Pool{members: members, health: health, rules: append([]llmerrors.Rule(nil), rules...)}
}

// Members returns the chain in order (read-only).
func (p *Pool) Members() []*Member { return p.members }

// Head returns the first member of the chain.
func (p *Pool) Head() *Member { return p.members[0] }

// Stream implements llm.Provider with failover.
//
// The one hard rule: a member may only be abandoned BEFORE it has yielded any
// event. Once text or a tool_use has reached the caller, re-sending the same
// request to another model would duplicate output and corrupt the conversation
// history — so a mid-stream failure is surfaced as-is and left to the agent
// harness's resume logic. Fortunately the failures this exists for (402 no
// credit, 401 bad key, 429, 5xx) all surface during request establishment,
// before the body is read, so they always land in the safe window.
func (p *Pool) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	order := p.order(req)
	return func(yield func(llm.StreamEvent, error) bool) {
		var lastErr error
		for i, m := range order {
			var failed error
			rules := memberRules(m, p.rules)
			retries, backoff := memberRetryPolicy(m)
			for attempt := 0; ; attempt++ {
				emitted, retry := false, false
				failed = nil
				for ev, err := range m.Prov.Stream(ctx, req) {
					if err != nil && !emitted {
						d := llmerrors.Decide(rules, err)
						if d.Found {
							switch d.Action {
							case llmerrors.ActionRetry:
								if attempt < retries && ctx.Err() == nil {
									retry = true
									failed = err
									break
								}
								failed = err
							case llmerrors.ActionFailover:
								failed = err
							case llmerrors.ActionReject:
								yield(ev, err)
								return
							}
							break
						}
						if shouldFailover(ctx, err) {
							failed = err
							break // safe window: nothing reached the caller yet
						}
					}
					emitted = true
					if !yield(ev, err) {
						return // caller stopped consuming (cancel / early exit)
					}
					if err != nil {
						return // terminal error already handed to the caller
					}
				}
				if retry {
					d := backoff(attempt)
					slog.Warn("[llmpool] retrying same profile after pre-commit failure", "profile", m.Name, "model", m.Model, "backoff", d, "attempt", attempt+1, "max", retries, "reason", trimErr(failed))
					if sleepContext(ctx, d) {
						yield(llm.StreamEvent{}, ctx.Err())
						return
					}
					continue
				}
				break
			}
			if failed == nil {
				p.health.RecordCallWithRules(ctx, m.ID, true, false, nil, rules) // completed: Pass
				return
			}
			lastErr = failed
			if tripped, msg := p.health.RecordCallWithRules(ctx, m.ID, true, false, failed, rules); tripped {
				slog.Warn("[llmpool] profile breaker tripped", "profile", m.Name, "model", m.Model, "reason", msg)
			}
			if i+1 < len(order) {
				n := order[i+1]
				slog.Warn("[llmpool] LLM failover", "from_profile", m.Name, "from_model", m.Model,
					"to_profile", n.Name, "to_model", n.Model, "reason", trimErr(failed))
			}
		}
		if lastErr == nil {
			lastErr = ErrExhausted
		}
		slog.Error("[llmpool] failover chain exhausted, all profiles failed", "profiles", len(order), "last_err", trimErr(lastErr))
		yield(llm.StreamEvent{}, fmt.Errorf("%w: %v", ErrExhausted, lastErr))
	}
}

// Complete implements llm.Provider with failover for non-streaming calls. A
// non-streaming request is atomic — it never delivers partial output — so every
// failover-eligible failure lands in the safe window and the next member can be
// tried without risk of duplicated output. Mirrors Stream's health-tripping and
// chain-exhaustion behavior.
func (p *Pool) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	order := p.order(req)
	var lastErr error
	for i, m := range order {
		rules := memberRules(m, p.rules)
		retries, backoff := memberRetryPolicy(m)
		var err error
		for attempt := 0; ; attempt++ {
			msg, sr, usage, callErr := m.Prov.Complete(ctx, req)
			if callErr == nil {
				p.health.RecordCallWithRules(ctx, m.ID, false, false, nil, rules) // Pass
				return msg, sr, usage, nil
			}
			err = callErr
			d := llmerrors.Decide(rules, err)
			if d.Found {
				if d.Action == llmerrors.ActionRetry && attempt < retries && ctx.Err() == nil {
					delay := backoff(attempt)
					slog.Warn("[llmpool] retrying same profile after complete failure", "profile", m.Name, "model", m.Model, "backoff", delay, "attempt", attempt+1, "max", retries, "reason", trimErr(err))
					if sleepContext(ctx, delay) {
						return llm.Message{}, "", llm.Usage{}, ctx.Err()
					}
					continue
				}
				if d.Action == llmerrors.ActionReject {
					p.health.RecordCallWithRules(ctx, m.ID, false, false, err, rules)
					return llm.Message{}, "", llm.Usage{}, err
				}
				break
			}
			if !shouldFailover(ctx, err) {
				// Non-failover error (e.g. ctx cancel, deterministic 4xx): surface as-is
				// without tripping health. RecordCall clears the state on an atomic
				// call, matching the historical Pass here.
				p.health.RecordCallWithRules(ctx, m.ID, false, false, err, rules)
				return llm.Message{}, "", llm.Usage{}, err
			}
			break
		}
		lastErr = err
		if tripped, msg := p.health.RecordCallWithRules(ctx, m.ID, false, false, err, rules); tripped {
			slog.Warn("[llmpool] profile breaker tripped", "profile", m.Name, "model", m.Model, "reason", msg)
		}
		if i+1 < len(order) {
			n := order[i+1]
			slog.Warn("[llmpool] LLM failover", "from_profile", m.Name, "from_model", m.Model,
				"to_profile", n.Name, "to_model", n.Model, "reason", trimErr(err))
		}
	}
	if lastErr == nil {
		lastErr = ErrExhausted
	}
	slog.Error("[llmpool] failover chain exhausted, all profiles failed", "profiles", len(order), "last_err", trimErr(lastErr))
	return llm.Message{}, "", llm.Usage{}, fmt.Errorf("%w: %v", ErrExhausted, lastErr)
}

// order picks the members to try, in order: skip those in a cooling-off window
// and those whose context window can't hold this request, then rotate within each
// equal-priority group so same-priority profiles share the load. Never returns an
// empty slice — if everything is filtered out, the head of the chain is tried
// anyway, since stalling the engine is worse than one more failed request.
func (p *Pool) order(req llm.CompletionRequest) []*Member {
	est := estimateTokens(req)
	var open []*Member
	for _, m := range p.members {
		if p.health.IsOpen(m.ID) {
			continue
		}
		if m.WindowTokens > 0 && est > m.WindowTokens {
			continue // would 400 on length — not a useful failover target
		}
		open = append(open, m)
	}
	if len(open) == 0 {
		return p.members[:1] // last resort: probe the head rather than stall
	}
	return rotateGroups(open, p.rr.Add(1)-1)
}

// rotateGroups rotates each run of equal-ranked members by n, so profiles sharing
// a priority take turns going first (free load-spreading across duplicate keys).
// The chain head has its own Rank and always stays at the front.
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

// statusRe pulls the HTTP status out of the SDK's error text, which is formatted
// as "<prefix>: status <code>: <body>" (norma/llm/retry.go). The SDK exposes no
// typed error, so the string is what we have.
func memberRules(m *Member, global []llmerrors.Rule) []llmerrors.Rule {
	if m != nil && len(m.Rules) > 0 {
		return m.Rules
	}
	return global
}

func memberRetryPolicy(m *Member) (int, func(int) time.Duration) {
	retries := 2
	var interval time.Duration
	if m != nil {
		if m.RetryAttempts != 0 {
			retries = m.RetryAttempts
		}
		interval = m.RetryInterval
	}
	if retries < 0 {
		retries = 0
	}
	return retries, func(attempt int) time.Duration {
		if interval > 0 {
			return interval
		}
		d := 500 * time.Millisecond * time.Duration(1<<min(attempt, 3))
		if d > 4*time.Second {
			return 4 * time.Second
		}
		return d
	}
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

func statusOf(err error) int {
	return llmerrors.StatusOf(err)
}

// shouldFailover reports whether err justifies trying the next profile.
//
// Never fails over on context cancellation — that's the user stopping a task or a
// task-level timeout, and burning a backup key on it would both waste credit and
// pollute the run's termination diagnosis. A 400 fails over only when it is a
// provider content/safety refusal (isContentPolicyRefusal): a different model may
// accept the same request. A malformed or over-long 400 fails identically
// everywhere and is not retried.
func shouldFailover(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	switch code := statusOf(err); {
	case code == 0:
		return true // no status → transport-level failure (reset / DNS / timeout)
	case code == 400:
		// A provider content/safety refusal (e.g. OpenAI cyber_policy) is NOT
		// "identical everywhere": a non-refusing fallback model may well accept
		// the same request, so fail over to it. A malformed/over-long 400 still
		// fails identically everywhere and does not.
		return isContentPolicyRefusal(err)
	case code == 401, code == 402, code == 403, code == 404, code == 408, code == 429:
		return true
	case code >= 500:
		return true
	}
	return false
}

// isContentPolicyRefusal reports whether a 400 is a provider content/safety
// refusal (which a different model may not share) rather than a malformed
// request. Such a refusal is worth failing over to a non-refusing fallback.
//
// It matches the specific error codes providers return when they decline a
// prompt on content/safety grounds, not loose words. In particular it does NOT
// match request-shape 400s that merely contain the word "safety" — OpenAI's
// safety_identifier parameter or Gemini's safety_settings — which fail
// identically everywhere and must not trigger failover.
func isContentPolicyRefusal(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, code := range []string{
		"cyber_policy",             // OpenAI security-domain refusal
		"content_policy_violation", // OpenAI moderation refusal
		"invalid_prompt",           // OpenAI flagged-prompt refusal
		"content_filter",           // Azure OpenAI content filter (ResponsibleAIPolicyViolation)
	} {
		if strings.Contains(s, code) {
			return true
		}
	}
	return false
}

// isHardFailure reports whether the failure is deterministic (the profile will
// keep failing until a human fixes it) rather than transient. Hard failures open
// the breaker on the first occurrence.
func isHardFailure(err error) bool {
	switch statusOf(err) {
	case 401, 402, 403, 404:
		return true
	}
	return false
}

// trimErr shortens an error for logs/UI — provider bodies can be long.
func trimErr(err error) string {
	s := strings.TrimSpace(strings.ReplaceAll(err.Error(), "\n", " "))
	if len(s) > 300 {
		cut := 300
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

// estimateTokens roughly sizes a request so members whose context window clearly
// can't hold it are skipped. Deliberately crude (~3.5 chars/token) and biased to
// over-estimate slightly; it only needs to tell "fits" from "nowhere near".
//
// The response budget counts as part of the request: a provider rejects a call
// whose prompt plus max_tokens exceeds the window, and shouldFailover never
// retries a 400, so a member that can hold only the prompt is a member that
// fails the whole call.
func estimateTokens(req llm.CompletionRequest) int {
	n := 0
	for _, s := range req.System {
		n += len(s)
	}
	for _, m := range req.Messages {
		n += blocksLen(m.Content)
	}
	for _, t := range req.Tools {
		// InputSchema is a decoded map, so its serialized size isn't available
		// cheaply — charge a flat ~120 chars per top-level property instead.
		n += len(t.Name) + len(t.Description) + len(t.InputSchema)*120
	}
	if req.MaxTokens > 0 {
		n += req.MaxTokens * 7 / 2 // max_tokens is in tokens; n accumulates chars
	}
	return n * 2 / 7 // ≈ len/3.5
}

func blocksLen(bs []llm.ContentBlock) int {
	n := 0
	for _, b := range bs {
		n += len(b.Text) + len(b.Thinking) + len(b.Input) + len(b.Name)
		if len(b.Content) > 0 {
			n += blocksLen(b.Content)
		}
	}
	return n
}
