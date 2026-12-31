package llm

import (
	"context"
	"errors"
	"iter"
	"math"
	"math/rand/v2"
	"time"
)

// RetryConfig configures resilient model retries around a Provider.
type RetryConfig struct {
	MaxRetries        int           // retries AFTER the initial attempt (default 4)
	BaseBackoff       time.Duration // default 500ms
	MaxBackoff        time.Duration // default 30s
	MaxElapsed        time.Duration // total budget across retries (0 = unlimited except ctx)
	StreamIdleTimeout time.Duration // reserved; ProviderConfig.IdleTimeout governs stream
}

// RetryPolicy returns the default retry policy: 4 retries, 500ms exponential
// backoff capped at 30s with jitter, retrying 429, 5xx, network/idle timeouts,
// never 4xx context-length errors (handled by compaction instead).
func RetryPolicy() RetryConfig {
	return RetryConfig{MaxRetries: 4, BaseBackoff: 500 * time.Millisecond, MaxBackoff: 30 * time.Second}
}

// WithRetry wraps a Provider with bounded retry for transient failures.
// Retries only happen when the model call has not yet emitted any assistant
// text/tool events to the caller, so partial output is never duplicated on
// the caller's stream. Once events have been yielded, a mid-stream failure is
// surfaced immediately.
func WithRetry(p Provider, cfg RetryConfig) Provider {
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 0
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = 500 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	return &retryProvider{inner: p, cfg: cfg}
}

type retryProvider struct {
	inner Provider
	cfg   RetryConfig
}

func (r *retryProvider) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		start := time.Now()
		for attempt := 0; ; attempt++ {
			var (
				lastErr   error
				emitted   bool // meaningful assistant content was yielded to the caller
				stopEarly bool
			)
			for ev, err := range r.inner.Stream(ctx, req) {
				if err != nil {
					lastErr = err
					break
				}
				// Meaningful assistant content: text/thinking deltas or tool call
				// start/delta. Usage-only events (and an explicit Stop without
				// prior content) are not user-visible content, so retrying after
				// them cannot duplicate anything the caller received.
				switch ev.Kind {
				case EventTextDelta, EventThinkingDelta, EventToolCallStart, EventToolCallDelta:
					emitted = true
				}
				if !yield(ev, nil) {
					stopEarly = true
					break
				}
			}
			if stopEarly {
				return
			}
			if lastErr == nil {
				return
			}
			// If the caller already received partial assistant content, do not
			// silently replay the turn (would duplicate streamed text/tool calls).
			if emitted || ctx.Err() != nil {
				yield(StreamEvent{}, firstNonNil(ctx.Err(), lastErr))
				return
			}
			if IsContextExceeded(lastErr) {
				yield(StreamEvent{}, lastErr)
				return
			}
			var le *Error
			if errors.As(lastErr, &le) && !le.Retryable {
				yield(StreamEvent{}, lastErr)
				return
			}
			if attempt >= r.cfg.MaxRetries {
				yield(StreamEvent{}, lastErr)
				return
			}
			backoff := r.backoff(attempt)
			if ra := RetryAfterFor(lastErr); ra > backoff {
				backoff = ra
			}
			if backoff > 2*time.Minute {
				backoff = 2 * time.Minute
			}
			if r.cfg.MaxElapsed > 0 && time.Since(start)+backoff > r.cfg.MaxElapsed {
				yield(StreamEvent{}, lastErr)
				return
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				yield(StreamEvent{}, ctx.Err())
				return
			case <-timer.C:
			}
		}
	}
}

func (r *retryProvider) backoff(attempt int) time.Duration {
	f := math.Pow(2, float64(attempt))
	d := time.Duration(float64(r.cfg.BaseBackoff) * math.Min(f, 16))
	if d > r.cfg.MaxBackoff {
		d = r.cfg.MaxBackoff
	}
	// ±20% jitter.
	jitter := float64(d) * (0.8 + 0.4*rand.Float64())
	return time.Duration(jitter)
}

func firstNonNil(a, b error) error {
	if a != nil {
		return a
	}
	return b
}
