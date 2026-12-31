package llmpool

import (
	"context"
	"errors"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

type fakeProvider struct {
	calls int32
	fn    func(n int32) error
}

func (f *fakeProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := atomic.AddInt32(&f.calls, 1)
		if err := f.fn(n); err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		msg := llm.NewTextMessage(llm.RoleAssistant, "ok")
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
	}
}

func testReq() llm.Request {
	return llm.Request{Model: "m", Messages: []llm.Message{llm.NewTextMessage(llm.RoleUser, "hi")}}
}

func TestFailoverOnHardFailureAndBreakerTrip(t *testing.T) {
	h := NewRegistry(nil, nil)
	p1 := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 401, Message: "HTTP 401: bad key"} }}
	p2 := &fakeProvider{fn: func(n int32) error { return nil }}
	chain := New([]*Member{
		{ID: 1, Name: "a", Rank: RankActive, Prov: p1},
		{ID: 2, Name: "b", Rank: 0, Prov: p2},
	}, h, nil)
	var text string
	for ev, err := range chain.Stream(context.Background(), testReq()) {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ev.Kind == llm.EventTextDelta {
			text += ev.Text
		}
	}
	if text != "ok" {
		t.Fatalf("expected fallback reply, got %q", text)
	}
	if !h.IsOpen(1) {
		t.Fatal("401 hard failure should trip profile 1's breaker")
	}
	if h.IsOpen(2) {
		t.Fatal("healthy profile 2 should not be open")
	}
	// Second call should skip profile 1 entirely.
	before := atomic.LoadInt32(&p1.calls)
	for _, err := range chain.Stream(context.Background(), testReq()) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if atomic.LoadInt32(&p1.calls) != before {
		t.Fatal("open profile 1 should be skipped")
	}
}

func TestTransientFailureTripsAfterThreshold(t *testing.T) {
	h := NewRegistry(nil, nil)
	h.SetPolicy(2, 0)
	fail := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 503, Message: "HTTP 503: down"} }}
	chain := New([]*Member{{ID: 7, Name: "a", Rank: RankActive, Prov: fail}}, h, nil)
	_ = chain
	// 1st failure -> degraded not open
	_, _ = collect(chain.Stream(context.Background(), testReq()))
	if h.IsOpen(7) {
		t.Fatal("should not trip after one transient failure with breakerAfter=2")
	}
	_, _ = collect(chain.Stream(context.Background(), testReq()))
	if !h.IsOpen(7) {
		t.Fatal("should trip after two consecutive transient failures")
	}
}

func collect(seq iter.Seq2[llm.StreamEvent, error]) (string, error) {
	var s string
	var err error
	for ev, e := range seq {
		if e != nil {
			err = e
			break
		}
		if ev.Kind == llm.EventTextDelta {
			s += ev.Text
		}
	}
	return s, err
}

func TestAllMembersFailReturnsExhausted(t *testing.T) {
	h := NewRegistry(nil, nil)
	f1 := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 402, Message: "no credit"} }}
	f2 := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 500, Message: "boom"} }}
	chain := New([]*Member{{ID: 1, Prov: f1, Rank: RankActive}, {ID: 2, Prov: f2}}, h, nil)
	_, err := collect(chain.Stream(context.Background(), testReq()))
	if err == nil || !strings.Contains(err.Error(), "all profiles unavailable") {
		t.Fatalf("expected exhausted error, got %v", err)
	}
	if !h.IsOpen(1) || h.IsOpen(2) {
		t.Fatalf("402 should trip immediately, single 500 should only degrade: open1=%v open2=%v", h.IsOpen(1), h.IsOpen(2))
	}
}

func TestContextCancelNoFailover(t *testing.T) {
	h := NewRegistry(nil, nil)
	f1 := &fakeProvider{fn: func(n int32) error { return context.Canceled }}
	f2 := &fakeProvider{fn: func(n int32) error { return nil }}
	chain := New([]*Member{{ID: 1, Prov: f1, Rank: RankActive}, {ID: 2, Prov: f2}}, h, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := collect(chain.Stream(ctx, testReq()))
	if err == nil {
		t.Fatal("expected canceled error")
	}
	if atomic.LoadInt32(&f2.calls) != 0 {
		t.Fatal("ctx canceled should not fail over")
	}
	if h.IsOpen(1) {
		t.Fatal("ctx cancel must not trip breaker")
	}
}

func TestContentRefusalFailsOverWithoutTrip(t *testing.T) {
	h := NewRegistry(nil, nil)
	f1 := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 400, Message: "cyber_policy flagged"} }}
	f2 := &fakeProvider{fn: func(n int32) error { return nil }}
	chain := New([]*Member{{ID: 1, Prov: f1, Rank: RankActive}, {ID: 2, Prov: f2}}, h, nil)
	text, err := collect(chain.Stream(context.Background(), testReq()))
	if err != nil || text != "ok" {
		t.Fatalf("expected failover on content refusal: text=%q err=%v", text, err)
	}
	if h.IsOpen(1) || h.Get(1).Fails != 0 {
		t.Fatalf("content refusal must not count against health: %+v", h.Get(1))
	}
}

func TestRuleOverrideFailoverAndReject(t *testing.T) {
	h := NewRegistry(nil, nil)
	f1 := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 418, Message: "teapot"} }}
	f2 := &fakeProvider{fn: func(n int32) error { return nil }}
	// Rule: 418 failover.
	chain := New([]*Member{{ID: 1, Prov: f1, Rank: RankActive, Rules: []Rule{{Status: "418", Action: "failover"}}}, {ID: 2, Prov: f2}}, h, nil)
	text, err := collect(chain.Stream(context.Background(), testReq()))
	if err != nil || text != "ok" {
		t.Fatalf("418 rule should fail over: %v", err)
	}
	// Rule: reject.
	h2 := NewRegistry(nil, nil)
	f3 := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 418, Message: "teapot"} }}
	f4 := &fakeProvider{fn: func(n int32) error { return nil }}
	chain2 := New([]*Member{{ID: 3, Prov: f3, Rank: RankActive, Rules: []Rule{{Status: "418", Action: "reject"}}}, {ID: 4, Prov: f4}}, h2, nil)
	_, err = collect(chain2.Stream(context.Background(), testReq()))
	if err == nil {
		t.Fatal("reject rule should surface the error")
	}
	if atomic.LoadInt32(&f4.calls) != 0 {
		t.Fatal("reject rule must not try the next profile")
	}
}

func TestCooldownExpiresAndReset(t *testing.T) {
	h := NewRegistry(nil, nil)
	h.Trip(5, "x", true)
	if !h.IsOpen(5) {
		t.Fatal("hard trip should open")
	}
	if h.Get(5).CooldownSecs() <= 0 {
		t.Fatal("cooldown seconds should be positive")
	}
	h.Reset(5)
	if h.IsOpen(5) {
		t.Fatal("reset should close breaker")
	}
	h.Trip(6, "y", false)
	// Simulate expiry.
	st := h.Get(6)
	st.OpenUntil = time.Now().Add(-time.Second)
	h.Restore(6, st)
	if h.IsOpen(6) {
		t.Fatal("expired breaker should be closed")
	}
}

func TestRegistryPersistAndRestore(t *testing.T) {
	var saved []State
	var forgotten []int64
	h := NewRegistry(func(id int64, st State) { saved = append(saved, st) }, func(id int64) { forgotten = append(forgotten, id) })
	h.Trip(9, "down", true)
	if len(saved) != 1 || saved[0].Trips != 1 {
		t.Fatalf("persist not called: %+v", saved)
	}
	h.Pass(9)
	if len(forgotten) != 1 || forgotten[0] != 9 {
		t.Fatalf("forget not called: %+v", forgotten)
	}
	h2 := NewRegistry(nil, nil)
	h2.Restore(9, State{Trips: 1, OpenUntil: time.Now().Add(time.Minute)})
	if !h2.IsOpen(9) {
		t.Fatal("restored open state should be open")
	}
	if !h2.AllOpen([]int64{9}) {
		t.Fatal("AllOpen should be true")
	}
}

func TestEqualPriorityRotates(t *testing.T) {
	ms := []*Member{{ID: 1, Rank: 5}, {ID: 2, Rank: 5}, {ID: 3, Rank: 0}}
	got := rotateGroups(ms, 1)
	if got[0].ID != 2 || got[1].ID != 1 || got[2].ID != 3 {
		t.Fatalf("unexpected rotation: %d,%d,%d", got[0].ID, got[1].ID, got[2].ID)
	}
}

func TestEstimateTokensRespectsWindow(t *testing.T) {
	h := NewRegistry(nil, nil)
	big := &fakeProvider{fn: func(n int32) error { return nil }}
	chain := New([]*Member{{ID: 1, Rank: RankActive, Prov: big, WindowTokens: 10}}, h, nil)
	p := chain.(*chainProvider)
	req := testReq()
	req.System = strings.Repeat("x", 4000)
	order := p.order(req)
	if len(order) != 1 || order[0].ID != 1 {
		t.Fatalf("when all members are too small the head must still be tried: %+v", order)
	}
	_ = errors.New
}

func TestRetrySameRuleStillFailsOverQuicklyOnPersistent429(t *testing.T) {
	h := NewRegistry(nil, nil)
	var p1Calls, p2Calls int32
	p1 := &fakeProvider{fn: func(n int32) error { p1Calls++; return &llm.Error{StatusCode: 429, Message: "HTTP 429: quota"} }}
	p2 := &fakeProvider{fn: func(n int32) error { p2Calls++; return nil }}
	m1 := &Member{ID: 1, Prov: p1, Retries: 20}
	m2 := &Member{ID: 2, Prov: p2, Retries: 20}
	p := New([]*Member{m1, m2}, h, []Rule{{Status: "429", Action: "retry_same"}})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var gotErr error
	events := 0
	for ev, err := range p.Stream(ctx, testReq()) {
		if err != nil {
			gotErr = err
			break
		}
		if ev.Kind == llm.EventTextDelta {
			events++
		}
	}
	if gotErr != nil || events == 0 {
		t.Fatalf("expected fallback member success, got events=%d err=%v", events, gotErr)
	}
	// retries capped at 2 -> at most 3 attempts on failing member (plus small backoff).
	if p1Calls > 3 {
		t.Fatalf("retry_same held onto failing member for %d calls, want <= 3", p1Calls)
	}
	if p2Calls != 1 {
		t.Fatalf("expected healthy fallback member called once, got %d", p2Calls)
	}
}

func TestRejectRuleOn5xxDoesNotBlockFailoverOrTripAccounting(t *testing.T) {
	h := NewRegistry(nil, nil)
	p1 := &fakeProvider{fn: func(n int32) error { return &llm.Error{StatusCode: 503, Message: "HTTP 503: unavailable"} }}
	p2 := &fakeProvider{fn: func(n int32) error { return nil }}
	p := New([]*Member{{ID: 11, Prov: p1}, {ID: 12, Prov: p2}}, h, []Rule{{Status: "5xx", Action: "reject"}})

	var gotErr error
	for _, err := range p.Stream(context.Background(), testReq()) {
		if err != nil {
			gotErr = err
		}
	}
	if gotErr != nil {
		t.Fatalf("5xx reject rule must not block failover to healthy member: %v", gotErr)
	}
	if st := h.Get(11); st.Fails == 0 {
		t.Fatalf("5xx outage must still record health failure even with reject rule: %+v", st)
	}
}
