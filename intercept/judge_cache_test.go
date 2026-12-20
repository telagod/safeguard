package intercept

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestJudgeAllowBoundToReviewAndExecution(t *testing.T) {
	cfg := closedCfg()
	base := WithTargetScope(t.Context(), TargetScope{TaskID: "23"})
	base = WithTaskContext(base, "23", "writer", nil)
	base = WithReviewContext(base, "/workspace/i1", ReviewBackground{Source: BackgroundUserMessage, Text: "read the note"})
	const a = `{"url":"https://fixture.invalid/a?entry=one"}`
	for _, tc := range []struct {
		name, tool, first, second string
		next                      context.Context
	}{
		{"workspace", "Read", `{}`, `{}`, WithReviewWorkingDirectory(base, "/workspace/i2")},
		{"message", "Read", `{}`, `{}`, WithReviewContext(base, "/workspace/i1", ReviewBackground{Source: BackgroundUserMessage, Text: "list the notes"})},
		{"provenance", "Read", `{}`, `{}`, WithReviewContext(base, "/workspace/i1", ReviewBackground{Source: "worker_summary", Text: "read the note"})},
		{"worker", "Read", `{}`, `{}`, WithTaskContext(base, "23", "reader", nil)},
		{"intent", "Read", `{}`, `{}`, WithStatefulActor(base, "23", 3)},
		{"task", "Read", `{}`, `{}`, WithTaskContext(base, "24", "writer", nil)},
		{"conversation", "Read", `{}`, `{}`, WithConvID(base, 4)},
		{"runtime", "Read", `{}`, `{}`, WithRuntimeEgress(base)},
		{"query", "WebFetch", a, `{"url":"https://fixture.invalid/a?entry=two"}`, base},
		{"additional_parameter", "WebFetch", a, `{"url":"https://fixture.invalid/a?entry=one","format":"summary"}`, base},
		{"path_encoding", "WebFetch", `{"url":"https://fixture.invalid/a/b"}`, `{"url":"https://fixture.invalid/a%2Fb"}`, base},
		{"method_query", "LocalFixture", `{"method":"GET","url":"https://fixture.invalid/note?k=a"}`, `{"method":"GET","url":"https://fixture.invalid/note?k=b"}`, base},
		{"large_integer", "Read", `{"index":9007199254740992}`, `{"index":9007199254740993}`, base},
		{"command_bytes", "Bash", `{"command":"pwd"}`, `{"command":"pwd "}`, base},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := &judgeAllowCache{}
			f := &fakeCompleter{reply: closedReply(map[string]string{QReadOnly: "yes"})}
			d, ok := judgeWithCache(base, cache, cfg, nil, f.complete, tc.tool, json.RawMessage(tc.first))
			if !ok || d.Action != "allow" || f.calls != 1 {
				t.Fatal("missing original decision")
			}
			f.reply = closedReply(map[string]string{QDataLoss: "unknown"})
			next, ok := judgeWithCache(tc.next, cache, cfg, nil, f.complete, tc.tool, json.RawMessage(tc.second))
			if !ok || next.Action != "ask" || f.calls != 2 || string(next.ModelInput) != f.user {
				t.Fatal("a different review inherited the previous permission or audit input")
			}
		})
	}
}

func TestJudgeAllowAuditCopiesAndRetirement(t *testing.T) {
	i := New(nil)
	ctx := WithConvID(t.Context(), 101)
	cfg := closedCfg()
	f := &fakeCompleter{reply: closedReply(nil)}
	const arg = `{"name":"local"}`
	review := func() Decision {
		t.Helper()
		d, ok := judgeWithCache(ctx, i.judgeCache, cfg, nil, f.complete, "Read", json.RawMessage(arg))
		if !ok || d.Action != "allow" || len(d.JudgeAnswers) == 0 || !json.Valid(d.ModelInput) ||
			d.ModelInputDigest != digestInput(d.ModelInput) || d.JudgeAnswers[0].Evidence != "ev "+QReadOnly {
			t.Fatal("audit changed through a caller-held reference")
		}
		return d
	}
	for range 3 {
		d := review()
		d.JudgeAnswers[0].Evidence = "changed"
		d.ModelInput[0] = '!'
	}
	if f.calls != 1 || len(i.judgeCache.entries) != 1 {
		t.Fatal("identical calls were not cached")
	}
	for _, entry := range i.judgeCache.entries {
		if entry.dec.ModelInput != nil {
			t.Fatal("cached a copy of the raw review input")
		}
	}
	// An old provider may finish after a profile edit. A late write must
	// remain unreachable to all new calls.
	retired := i.judgeCache
	i.InvalidateJudgeCache()
	if retired == i.judgeCache {
		t.Fatal("provider invalidation retained cache generation")
	}
	review()
	i.SetCompleter(f.complete)
	review()
	i.Invalidate()
	review()
	if f.calls != 4 {
		t.Fatal("configuration change reused prior approval")
	}
}

func TestJudgeAllowBoundariesBeforeShortcuts(t *testing.T) {
	ctx := WithConvID(t.Context(), 2)
	cfg := closedCfg()
	f := &fakeCompleter{reply: closedReply(nil)}
	cache := &judgeAllowCache{}
	args := json.RawMessage(`{"command":"pwd"}`)
	if d, _ := judgeWithCache(ctx, cache, cfg, nil, f.complete, "Bash", args); d.Action != "allow" {
		t.Fatal("fixture did not start with a cached approval")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		cp   Completer
		args json.RawMessage
	}{
		{"missing_provider", ctx, nil, args},
		{"cancelled", cancelled, f.complete, args},
		{"over_cap", ctx, f.complete, append(bytes.Repeat([]byte{' '}, JudgeArgumentCap), args...)},
		{"runtime_over_cap", WithRuntimeEgress(ctx), f.complete, append(bytes.Repeat([]byte{' '}, JudgeArgumentCap), args...)},
		{"ambiguous", WithRuntimeEgress(ctx), f.complete, json.RawMessage(`{"command":"ls","Command":"pwd"}`)},
		{"duplicate_nested", ctx, f.complete, json.RawMessage(`{"options":[{"k":1,"k":2}]}`)},
		{"invalid_encoding", ctx, f.complete, json.RawMessage("{\"command\":\"\xff\"}")},
		{"multiple_objects", ctx, f.complete, json.RawMessage(`{} {}`)},
		{"excess_depth", ctx, f.complete, json.RawMessage(strings.Repeat("[", 129) + "0" + strings.Repeat("]", 129))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, ok := judgeWithCache(tc.ctx, cache, cfg, nil, tc.cp, "Bash", tc.args)
			if !ok || d.Action != "ask" || !d.ModelFallback || d.TimeoutAction != "deny" || f.calls != 1 {
				t.Fatal("unsafe shortcut accepted an unreviewable request")
			}
		})
	}
}

func TestJudgeAllowRetentionAndExpiry(t *testing.T) {
	ctx := WithConvID(t.Context(), 2)
	partial := WithReviewContext(ctx, "", ReviewBackground{Source: BackgroundUserMessage, Text: strings.Repeat("a", reviewTextLimit+1)})
	for _, tc := range []struct {
		ctx   context.Context
		input string
	}{
		{t.Context(), `{}`},
		{partial, `{}`},
		{ctx, `{"note":"` + strings.Repeat("a", judgeCacheMaxInput) + `"}`},
	} {
		cache := &judgeAllowCache{}
		f := &fakeCompleter{reply: closedReply(nil)}
		for range 2 {
			if d, _ := judgeWithCache(tc.ctx, cache, closedCfg(), nil, f.complete, "Read", json.RawMessage(tc.input)); d.Action != "allow" {
				t.Fatal("uncached call not reviewed")
			}
		}
		if len(cache.entries) != 0 || f.calls != 2 {
			t.Fatal("retained an unscoped, partial or oversized review")
		}
	}
	cache := &judgeAllowCache{}
	start := time.Now()
	for i := 0; i <= judgeCacheMaxEntries; i++ {
		key := judgeAllowKey{byte(i), byte(i >> 8)}
		cache.put(t.Context(), key, Decision{Action: "allow"}, start.Add(time.Duration(i)))
	}
	if _, ok := cache.get(judgeAllowKey{}, start); ok || len(cache.entries) != judgeCacheMaxEntries {
		t.Fatal("capacity exceeded or oldest entry retained")
	}
	if _, ok := cache.get(judgeAllowKey{1}, start.Add(time.Nanosecond+judgeCacheTTL)); ok {
		t.Fatal("allow valid at expiration boundary")
	}
}

// Only the reviewing goroutine uses this cache. Pause at its in-lock context
// check, after the earlier cancellation checks have necessarily succeeded.
type judgePublicationContext struct {
	context.Context
	cache   *judgeAllowCache
	entered chan struct{}
}

func (c *judgePublicationContext) Err() error {
	if c.cache.mu.TryLock() {
		c.cache.mu.Unlock()
	} else if c.Context.Err() == nil {
		close(c.entered)
		<-c.Context.Done()
	}
	return c.Context.Err()
}

func TestJudgeCancellationAtCachePublication(t *testing.T) {
	cache := &judgeAllowCache{}
	cfg := closedCfg()
	// Put the same review deadline on the observed context itself.
	ctx, cancel := context.WithTimeout(WithConvID(t.Context(), 42), time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	cfg.TimeoutSeconds = 0
	barrier := &judgePublicationContext{Context: ctx, cache: cache, entered: make(chan struct{})}
	f := &fakeCompleter{reply: closedReply(nil)}
	result := make(chan Decision, 1)
	go func() {
		d, _ := judgeWithCache(barrier, cache, cfg, nil, f.complete, "Read", benignArgs)
		result <- d
	}()
	select {
	case <-barrier.entered:
		cancel()
	case <-result:
		t.Fatal("review returned without checking cancellation under the cache lock")
	case <-ctx.Done():
		t.Fatal("review did not reach cache publication")
	}
	d := <-result
	if d.Action != "ask" || !d.ModelFallback || d.TimeoutAction != "deny" || len(cache.entries) != 0 {
		t.Fatal("canceled review returned or cached an approval")
	}
	f.reply = closedReply(map[string]string{QDataLoss: "unknown"})
	next, ok := judgeWithCache(WithConvID(t.Context(), 42), cache, cfg, nil, f.complete, "Read", benignArgs)
	if !ok || next.Action != "ask" || f.calls != 2 {
		t.Fatal("another caller inherited the canceled review")
	}
}
