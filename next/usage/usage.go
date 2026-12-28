// Package usage records every model call made by the next platform (main loop,
// compaction, handoff, forks, connection tests) into v2_llm_usage.
//
// Callers tag the context with WithRun / WithRound (the orchestrator passes
// them to its provider via the manager's wrapper) and llm.WithPurpose (the
// orchestrator tags auxiliary calls itself). The Recorder provider reads those
// tags on every Stream.
package usage

import (
	"context"
	"errors"
	"iter"
	"strconv"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/store"
)

type ctxKey int

const (
	runKey ctxKey = iota
	roundKey
)

// WithRun tags ctx with the run ID that owns the model call.
func WithRun(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, runKey, runID)
}

// WithRound tags ctx with the current round number.
func WithRound(ctx context.Context, round int) context.Context {
	return context.WithValue(ctx, roundKey, round)
}

// RunFrom returns the run ID stored in ctx.
func RunFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(runKey).(string)
	return v
}

// RoundFrom returns the round stored in ctx.
func RoundFrom(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	v, _ := ctx.Value(roundKey).(int)
	return v
}

// Sink is where usage rows are written (implemented by *store.Store).
type Sink interface {
	InsertLLMUsage(ctx context.Context, u *store.LLMUsage) error
}

// Recorder wraps a provider and records each call's token usage, latency and
// outcome. Record writes are asynchronous (bounded queue) so the model loop is
// never blocked on the database.
type Recorder struct {
	inner       llm.Provider
	sink        Sink
	profileID   int64
	profileName string
	model       string
	format      string

	mu     sync.Mutex
	queue  []*store.LLMUsage
	signal chan struct{}
	once   sync.Once
}

// NewRecorder builds a recording provider for one model profile.
func NewRecorder(inner llm.Provider, sink Sink, profileID int64, profileName, model, format string) *Recorder {
	r := &Recorder{inner: inner, sink: sink, profileID: profileID, profileName: profileName, model: model, format: format, signal: make(chan struct{}, 1)}
	if sink != nil {
		go r.flushLoop(context.Background())
	}
	return r
}

func (r *Recorder) flushLoop(ctx context.Context) {
	for range r.signal {
		r.flush(ctx)
	}
}

func (r *Recorder) flush(ctx context.Context) {
	r.mu.Lock()
	items := r.queue
	r.queue = nil
	r.mu.Unlock()
	for _, u := range items {
		uctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = r.sink.InsertLLMUsage(uctx, u)
		cancel()
	}
}

func (r *Recorder) enqueue(u *store.LLMUsage) {
	if r.sink == nil {
		return
	}
	r.mu.Lock()
	if len(r.queue) >= 2000 {
		// Drop oldest to keep memory bounded under DB outage.
		r.queue = r.queue[len(r.queue)-1500:]
	}
	r.queue = append(r.queue, u)
	r.mu.Unlock()
	select {
	case r.signal <- struct{}{}:
	default:
	}
}

// Flush writes all pending rows synchronously (call at shutdown / tests).
func (r *Recorder) Flush(ctx context.Context) { r.flush(ctx) }

func errorClass(err error) string {
	if err == nil {
		return ""
	}
	var le *llm.Error
	if errors.As(err, &le) {
		if le.StatusCode > 0 {
			return "http_" + strconv.Itoa(le.StatusCode)
		}
		if le.ContextExceeded {
			return "context"
		}
		return "transport"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "canceled"
	}
	return "other"
}

func usageRun(ctx context.Context) string { return RunFrom(ctx) }

func (r *Recorder) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		start := time.Now()
		var usage *llm.Usage
		var callErr error
		for ev, err := range r.inner.Stream(ctx, req) {
			if err != nil {
				callErr = err
				break
			}
			if ev.Kind == llm.EventUsage && ev.Usage != nil {
				usage = ev.Usage
			}
			if ev.Kind == llm.EventStop && ev.Usage != nil {
				usage = ev.Usage
			}
			if !yield(ev, nil) {
				// Caller stopped consuming early (canceled); record what we saw.
				callErr = context.Canceled
				break
			}
		}
		u := &store.LLMUsage{
			RunID: usageRun(ctx), Round: RoundFrom(ctx), Purpose: llm.PurposeFrom(ctx),
			ProfileID: r.profileID, ProfileName: r.profileName, Model: req.Model, Format: r.format,
			LatencyMS: time.Since(start).Milliseconds(), Status: "ok",
		}
		if u.Model == "" {
			u.Model = r.model
		}
		if usage != nil {
			u.InputTokens = usage.InputTokens
			u.OutputTokens = usage.OutputTokens
			u.CacheReadTokens = usage.CacheReadTokens
			u.CacheWriteTokens = usage.CacheWriteTokens
		}
		if callErr != nil {
			u.Status = "error"
			u.ErrorClass = errorClass(callErr)
		}
		r.enqueue(u)
		if callErr != nil {
			yield(llm.StreamEvent{}, callErr)
		}
	}
}

// WrapWithRun tags every Stream call with the run ID (and a mutable round
// held in the returned setter) so the Recorder can attribute calls.
type RunTagger struct {
	inner llm.Provider
	runID string
	round func() int
}

// NewRunTagger wraps inner to tag calls with the run id and current round.
func NewRunTagger(inner llm.Provider, runID string, round func() int) llm.Provider {
	return &RunTagger{inner: inner, runID: runID, round: round}
}

func (t *RunTagger) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	c := WithRun(ctx, t.runID)
	if t.round != nil {
		c = WithRound(c, t.round())
	}
	return t.inner.Stream(c, req)
}
