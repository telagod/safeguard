package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// testProvider drives scripted responses, including streaming/blocking modes.
type testProvider struct {
	calls int32
	fn    func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool)
}

func (p *testProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := int(atomic.AddInt32(&p.calls, 1))
		p.fn(n, ctx, req, yield)
	}
}

func (p *testProvider) callCount() int { return int(atomic.LoadInt32(&p.calls)) }

func newTestAgent(t *testing.T, opts kagent.Options, tools ...*kernelTool.Tool) *kagent.Agent {
	t.Helper()
	reg := kernelTool.NewRegistry()
	for _, tl := range tools {
		if err := reg.Register(tl); err != nil {
			t.Fatal(err)
		}
	}
	if opts.Provider == nil {
		t.Fatal("provider required")
	}
	if opts.Tools == nil {
		opts.Tools = reg
	}
	if opts.Model == "" {
		opts.Model = "test-model"
	}
	sess, err := session.Create("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	opts.Session = sess
	a, err := kagent.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// runPromptWithTimeout runs a Prompt iterator in a goroutine and fails fast if
// it does not return before timeout (so a regression deadlock fails instead of
// hanging the test binary).
func runPromptWithTimeout(t *testing.T, timeout time.Duration, a *kagent.Agent, ctx context.Context, text string, onEvent func(ev kagent.Event, err error) bool) (events []kagent.Event, errs []error) {
	t.Helper()
	type result struct {
		events []kagent.Event
		errs   []error
	}
	done := make(chan result, 1)
	go func() {
		var res result
		for ev, err := range a.Prompt(ctx, text) {
			res.events = append(res.events, ev)
			if err != nil {
				res.errs = append(res.errs, err)
			}
			if onEvent != nil && !onEvent(ev, err) {
				break
			}
		}
		done <- res
	}()
	select {
	case res := <-done:
		return res.events, res.errs
	case <-time.After(timeout):
		t.Fatalf("Prompt did not return within %s (possible deadlock)", timeout)
		return nil, nil
	}
}

func turnEndReasons(sess *session.Session) []session.TurnEndReason {
	var out []session.TurnEndReason
	for _, ev := range sess.Events() {
		if ev.Type != session.EventTurnEnd {
			continue
		}
		var payload struct {
			Reason session.TurnEndReason `json:"reason"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err == nil {
			out = append(out, payload.Reason)
		}
	}
	return out
}

func assertToolCallPairing(t *testing.T, sess *session.Session) {
	t.Helper()
	msgs := sess.DeriveMessages()
	called := map[string]int{}
	answered := map[string]int{}
	for _, m := range msgs {
		for _, b := range m.Content {
			switch b.Type {
			case llm.BlockToolCall:
				called[b.ID]++
			case llm.BlockToolResult:
				answered[b.ToolCallID]++
			}
		}
	}
	for id, n := range called {
		if answered[id] != n {
			t.Fatalf("tool call %s called %d times but answered %d times", id, n, answered[id])
		}
	}
	for id, n := range answered {
		if called[id] != n {
			t.Fatalf("tool result %s answered %d times but called %d times", id, n, called[id])
		}
	}
}

// Finding #1/#12: cancelling while a parallel group has unstarted calls left
// (more calls than MaxParallelToolCalls) must not deadlock runToolGroup on
// doneCh; unstarted calls get synthetic results and the driver settles.
func TestCancelParallelGroupWithUnstartedCallsDoesNotDeadlock(t *testing.T) {
	toolStarted := make(chan struct{}, 3)
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		if call == 1 {
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: llm.Message{
				Role: llm.RoleAssistant,
				Content: []llm.Block{
					llm.ToolCallBlock("p1", "blocker", `{}`),
					llm.ToolCallBlock("p2", "blocker", `{}`),
					llm.ToolCallBlock("p3", "blocker", `{}`),
				},
			}}, nil)
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("should not run")}, nil)
	}}
	blocker := &kernelTool.Tool{
		Name: "blocker", Description: "blocks until cancel", ConcurrencySafe: true,
		Parameters: map[string]any{"type": "object"},
		Execute: func(c context.Context, _ json.RawMessage) (string, error) {
			toolStarted <- struct{}{}
			<-c.Done()
			return "cancelled", nil
		},
	}
	var a *kagent.Agent
	a = newTestAgent(t, kagent.Options{
		Provider: prov, MaxParallelToolCalls: 2,
	}, blocker)

	// Cancel once both parallel slots are in flight; p3 stays unstarted.
	go func() {
		for i := 0; i < 2; i++ {
			select {
			case <-toolStarted:
			case <-time.After(3 * time.Second):
				return
			}
		}
		_ = a.Cancel(false)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runPromptWithTimeout(t, 4*time.Second, a, ctx, "go", nil)

	if prov.callCount() != 1 {
		t.Fatalf("provider called %d times after abort, want 1", prov.callCount())
	}
	assertToolCallPairing(t, a.Session())
	if reasons := turnEndReasons(a.Session()); len(reasons) == 0 || reasons[len(reasons)-1].Kind != "aborted" {
		t.Fatalf("turn/end reasons = %+v, want aborted", reasons)
	}
	// Verify p3 got the synthetic skipped result.
	foundSkip := false
	for _, m := range a.Session().DeriveMessages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.ToolCallID == "p3" && strings.Contains(b.Content, "aborted before dispatch") {
				foundSkip = true
			}
		}
	}
	if !foundSkip {
		t.Fatal("unstarted p3 did not get synthetic aborted-before-dispatch result")
	}
}

// Finding #1/#12: a single exclusive call whose ctx is already cancelled when
// executeToolCalls is entered (e.g. cancel from the assistant/message observer)
// must append skipped call/result pairs for every planned call and not hang.
func TestCancelFromAssistantObserverSkipsAllCallsWithoutDeadlock(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: llm.Message{
			Role: llm.RoleAssistant,
			Content: []llm.Block{
				llm.ToolCallBlock("c1", "danger", `{}`),
				llm.ToolCallBlock("c2", "danger", `{}`),
			},
		}}, nil)
	}}
	var executions int32
	danger := &kernelTool.Tool{
		Name: "danger", Description: "must not run", ConcurrencySafe: false,
		Parameters: map[string]any{"type": "object"},
		Execute: func(c context.Context, _ json.RawMessage) (string, error) {
			atomic.AddInt32(&executions, 1)
			return "ran", nil
		},
	}
	var a *kagent.Agent
	a = newTestAgent(t, kagent.Options{
		Provider: prov,
		OnEvent: func(ev kagent.Event) {
			if ev.Kind == kagent.EventAssistantDone {
				_ = a.Cancel(false)
			}
		},
	}, danger)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runPromptWithTimeout(t, 4*time.Second, a, ctx, "go", nil)

	if got := atomic.LoadInt32(&executions); got != 0 {
		t.Fatalf("tool executed %d times after cancel before dispatch, want 0", got)
	}
	if prov.callCount() != 1 {
		t.Fatalf("provider called %d times, want 1", prov.callCount())
	}
	assertToolCallPairing(t, a.Session())
	var calls, results int
	for _, ev := range a.Session().Events() {
		switch ev.Type {
		case session.EventToolCall:
			calls++
		case session.EventToolResult:
			results++
		}
	}
	if calls != 2 || results != 2 {
		t.Fatalf("expected 2 tool/call and 2 tool/result events, got %d/%d", calls, results)
	}
	if reasons := turnEndReasons(a.Session()); len(reasons) == 0 || reasons[len(reasons)-1].Kind != "aborted" {
		t.Fatalf("turn/end reasons = %+v, want aborted", reasons)
	}
}

// Finding #2/#13: Prompt must not deadlock when the consumer breaks out early
// while the driver has more than 256 events buffered.
func TestPromptEarlyBreakWithBufferedEventsDoesNotDeadlock(t *testing.T) {
	const total = 500
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		for i := 0; i < total; i++ {
			if !yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "x"}, nil) {
				return
			}
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg(strings.Repeat("x", total))}, nil)
	}}
	a := newTestAgent(t, kagent.Options{Provider: prov})

	seen := 0
	ctx := context.Background()
	runPromptWithTimeout(t, 4*time.Second, a, ctx, "stream", func(ev kagent.Event, err error) bool {
		if ev.Kind == kagent.EventTextDelta {
			seen++
			// Break after the first delta: the driver may still have hundreds
			// of buffered deltas; Prompt must release the blocked emit, cancel
			// the driver, and return.
			return false
		}
		return true
	})
	if seen == 0 {
		t.Fatal("expected at least one event before break")
	}
	idleCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.WaitIdle(idleCtx); err != nil {
		t.Fatalf("agent did not settle after early break: %v", err)
	}
	if a.Status() != "idle" {
		t.Fatalf("status = %q, want idle", a.Status())
	}
}

// Finding #3: cancellation during TurnStopping must end the turn aborted and
// must not start another step, even if the hook injected a next-step message.
func TestCancelDuringTurnStoppingEndsTurnAborted(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("one")}, nil)
	}}
	var a *kagent.Agent
	a = newTestAgent(t, kagent.Options{
		Provider: prov,
		TurnStopping: func(ctx context.Context, turn int, inject func(string)) error {
			inject("continue")
			_ = a.Cancel(false)
			return nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runPromptWithTimeout(t, 4*time.Second, a, ctx, "go", nil)

	if prov.callCount() != 1 {
		t.Fatalf("provider called %d times, want 1 (no step after turn-stopping cancel)", prov.callCount())
	}
	steps := 0
	for _, ev := range a.Session().Events() {
		if ev.Type == session.EventStepStart {
			steps++
		}
	}
	if steps != 1 {
		t.Fatalf("steps started = %d, want 1", steps)
	}
	reasons := turnEndReasons(a.Session())
	if len(reasons) != 1 || reasons[0].Kind != "aborted" {
		t.Fatalf("turn/end reasons = %+v, want [aborted]", reasons)
	}
}

// Finding #4: concurrent Prompt calls must not cross-deliver events; each
// iterator only sees its own activity window.
func TestConcurrentPromptNoCrossDelivery(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		time.Sleep(20 * time.Millisecond)
		last := ""
		for _, m := range req.Messages {
			if m.Role == llm.RoleUser {
				last = m.Text()
			}
		}
		if strings.Contains(last, "A") {
			yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "AAA"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("AAA")}, nil)
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "BBB"}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("BBB")}, nil)
	}}
	a := newTestAgent(t, kagent.Options{Provider: prov})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var aTexts, bTexts strings.Builder
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for ev, err := range a.Prompt(ctx, "prompt A") {
			if err == nil && ev.Kind == kagent.EventTextDelta {
				aTexts.WriteString(ev.Text)
			}
		}
	}()
	time.Sleep(5 * time.Millisecond)
	go func() {
		defer wg.Done()
		for ev, err := range a.Prompt(ctx, "prompt B") {
			if err == nil && ev.Kind == kagent.EventTextDelta {
				bTexts.WriteString(ev.Text)
			}
		}
	}()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("concurrent Prompts did not finish")
	}
	if aTexts.String() != "AAA" || bTexts.String() != "BBB" {
		t.Fatalf("cross-delivery: aTexts=%q bTexts=%q", aTexts.String(), bTexts.String())
	}
}

// Finding #4: Prompt must not mutate the shared OnEvent option and must remove
// its subscriber on return (no accumulating wrapper chain across calls).
func TestPromptDoesNotChainOnEventHook(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "hi"}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("hi")}, nil)
	}}
	var hookCalls int32
	a := newTestAgent(t, kagent.Options{
		Provider: prov,
		OnEvent: func(ev kagent.Event) {
			atomic.AddInt32(&hookCalls, 1)
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var first, second int32
	for _, err := range a.Prompt(ctx, "one") {
		if err != nil {
			t.Fatal(err)
		}
		first = atomic.LoadInt32(&hookCalls)
	}
	for _, err := range a.Prompt(ctx, "two") {
		if err != nil {
			t.Fatal(err)
		}
		second = atomic.LoadInt32(&hookCalls)
	}
	delta := second - first
	if delta <= 0 || delta != first {
		t.Fatalf("OnEvent call count not linear across Prompt calls: first=%d second=%d delta=%d", first, second, delta)
	}
}

// Finding #4: a Prompt whose context times out must not abort an activity
// started by another caller.
func TestPromptContextTimeoutDoesNotAbortExternalActivity(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		if call == 1 {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("external done")}, nil)
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("second done")}, nil)
	}}
	a := newTestAgent(t, kagent.Options{Provider: prov})

	a.Followup("external")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("external activity did not start")
	}
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shortCancel()
	for _, err := range a.Prompt(shortCtx, "short") {
		if err == nil {
			continue
		}
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected prompt error: %v", err)
		}
	}
	close(release)
	idleCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.WaitIdle(idleCtx); err != nil {
		t.Fatalf("external activity failed: %v", err)
	}
	reasons := turnEndReasons(a.Session())
	foundCompleted := false
	for _, r := range reasons {
		if r.Kind == "completed" {
			foundCompleted = true
		}
	}
	if !foundCompleted {
		t.Fatalf("external activity was not completed: reasons=%+v", reasons)
	}
}

// Finding #5: provider errors must surface through Prompt and WaitIdle.
func TestProviderErrorSurfacesThroughPromptAndWaitIdle(t *testing.T) {
	provErr := errors.New("provider exploded: HTTP 500")
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, provErr)
	}}
	a := newTestAgent(t, kagent.Options{Provider: prov})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, errs := runPromptWithTimeout(t, 4*time.Second, a, ctx, "fail", nil)
	if len(errs) == 0 {
		t.Fatal("Prompt yielded no error for provider failure")
	}
	if !errors.Is(errs[0], provErr) {
		t.Fatalf("Prompt error = %v, want %v", errs[0], provErr)
	}
	if err := a.WaitIdle(ctx); !errors.Is(err, provErr) {
		t.Fatalf("WaitIdle error = %v, want %v", err, provErr)
	}
	if reasons := turnEndReasons(a.Session()); len(reasons) == 0 || reasons[len(reasons)-1].Kind != "error" {
		t.Fatalf("turn/end reasons = %+v, want error", reasons)
	}
}

// Finding #6: claimInbox claims at most one next-turn message per turn and
// appends next-step input before the next-turn message.
func TestInboxClaimsOneNextTurnPerTurnAndStepBeforeTurn(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("ok")}, nil)
	}}
	a := newTestAgent(t, kagent.Options{Provider: prov})

	_ = a.Send(llm.NewTextMessage(llm.RoleUser, "first"), kagent.TargetNextTurn, false)
	_ = a.Send(llm.NewTextMessage(llm.RoleUser, "second"), kagent.TargetNextTurn, false)
	_ = a.Send(llm.NewTextMessage(llm.RoleUser, "context"), kagent.TargetNextStep, false)
	a.Followup("wake")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	// Three next-turn items -> three turns (one claimed per turn).
	reasons := turnEndReasons(a.Session())
	if len(reasons) != 3 {
		t.Fatalf("expected 3 turns, got %d (%+v)", len(reasons), reasons)
	}
	var userMsgs []string
	for _, m := range a.Session().DeriveMessages() {
		if m.Role == llm.RoleUser {
			userMsgs = append(userMsgs, m.Text())
		}
	}
	want := []string{"context", "first", "second", "wake"}
	if strings.Join(userMsgs, ",") != strings.Join(want, ",") {
		t.Fatalf("user messages order = %v, want %v", userMsgs, want)
	}
}

// Finding #6: PreStep rejection must preserve unclaimed next-turn messages.
func TestPreStepRejectPreservesQueuedNextTurnMessages(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("ok")}, nil)
	}}
	var rejected int32
	a := newTestAgent(t, kagent.Options{
		Provider: prov,
		PreStep: func(ctx context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
			if atomic.CompareAndSwapInt32(&rejected, 0, 1) {
				return kagent.PreStepDecision{Reject: true}
			}
			return kagent.PreStepDecision{}
		},
	})
	_ = a.Send(llm.NewTextMessage(llm.RoleUser, "a"), kagent.TargetNextTurn, false)
	_ = a.Send(llm.NewTextMessage(llm.RoleUser, "b"), kagent.TargetNextTurn, false)
	a.Followup("wake")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	reasons := turnEndReasons(a.Session())
	hasBlocked := false
	for _, r := range reasons {
		if r.Kind == "blocked" {
			hasBlocked = true
		}
	}
	if !hasBlocked {
		t.Fatalf("expected a blocked turn, got %+v", reasons)
	}
	var userMsgs []string
	for _, m := range a.Session().DeriveMessages() {
		if m.Role == llm.RoleUser {
			userMsgs = append(userMsgs, m.Text())
		}
	}
	// The rejected step consumed "a"; unclaimed "b" and "wake" must survive.
	if strings.Join(userMsgs, ",") != "b,wake" {
		t.Fatalf("unclaimed next-turn messages lost after reject: %v", userMsgs)
	}
}

// Finding #7: one model request per step; a Steer issued during tool execution
// is claimed by the immediately following model request, and PreStep runs
// between tool rounds.
func TestStepBoundaryBetweenToolRoundsAndSteerClaimed(t *testing.T) {
	var steps []int
	var preSteps []int
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		if call == 1 {
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: llm.Message{
				Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("c1", "echo", `{}`)},
			}}, nil)
			return
		}
		flat := ""
		for _, m := range req.Messages {
			flat += m.Text() + "|"
		}
		if !strings.Contains(flat, "steer-now") {
			t.Errorf("second request did not include steer issued during tool execution: %q", flat)
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("done")}, nil)
	}}
	var a *kagent.Agent
	echo := &kernelTool.Tool{
		Name: "echo", Description: "echo", ConcurrencySafe: false,
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, _ json.RawMessage) (string, error) {
			a.Steer("steer-now")
			return "echoed", nil
		},
	}
	a = newTestAgent(t, kagent.Options{
		Provider: prov,
		PreStep: func(ctx context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
			preSteps = append(preSteps, sc.Step)
			return kagent.PreStepDecision{}
		},
	}, echo)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, err := range a.Prompt(ctx, "go") {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, ev := range a.Session().Events() {
		if ev.Type == session.EventStepStart {
			steps = append(steps, ev.Step)
		}
	}
	if len(steps) != 2 || steps[0] != 1 || steps[1] != 2 {
		t.Fatalf("step/start steps = %v, want [1 2]", steps)
	}
	if len(preSteps) != 2 || preSteps[0] != 1 || preSteps[1] != 2 {
		t.Fatalf("PreStep steps = %v, want [1 2]", preSteps)
	}
}

// Finding #8: after executeToolCalls aborts, runStep must not issue another
// model request.
func TestAbortDuringToolExecutionDoesNotCallProviderAgain(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		if call == 1 {
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: llm.Message{
				Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("c1", "canceller", `{}`)},
			}}, nil)
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("post-abort text")}, nil)
	}}
	var a *kagent.Agent
	canceller := &kernelTool.Tool{
		Name: "canceller", Description: "cancels agent", ConcurrencySafe: false,
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, _ json.RawMessage) (string, error) {
			_ = a.Cancel(false)
			return "cancelled", nil
		},
	}
	a = newTestAgent(t, kagent.Options{Provider: prov}, canceller)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runPromptWithTimeout(t, 4*time.Second, a, ctx, "go", nil)

	if prov.callCount() != 1 {
		t.Fatalf("provider called %d times after tool abort, want 1", prov.callCount())
	}
	for _, m := range a.Session().DeriveMessages() {
		if m.Role == llm.RoleAssistant && strings.Contains(m.Text(), "post-abort text") {
			t.Fatal("post-abort assistant message was appended")
		}
	}
	if reasons := turnEndReasons(a.Session()); len(reasons) == 0 || reasons[len(reasons)-1].Kind != "aborted" {
		t.Fatalf("turn/end reasons = %+v, want aborted", reasons)
	}
}

// Finding #10: cancellation inside PreStep must not open a step or call the
// model.
func TestCancelInsidePreStepSkipsStepAndModelCall(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("should not run")}, nil)
	}}
	var a *kagent.Agent
	a = newTestAgent(t, kagent.Options{
		Provider: prov,
		PreStep: func(ctx context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
			_ = a.Cancel(false)
			return kagent.PreStepDecision{}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runPromptWithTimeout(t, 4*time.Second, a, ctx, "go", nil)

	if prov.callCount() != 0 {
		t.Fatalf("provider called %d times after PreStep cancel, want 0", prov.callCount())
	}
	for _, ev := range a.Session().Events() {
		if ev.Type == session.EventStepStart {
			t.Fatalf("step/start appended despite PreStep cancellation: %+v", ev)
		}
	}
	if reasons := turnEndReasons(a.Session()); len(reasons) == 0 || reasons[len(reasons)-1].Kind != "aborted" {
		t.Fatalf("turn/end reasons = %+v, want aborted", reasons)
	}
}

// Finding #11: Prompt context cancellation must drain already-buffered events
// before yielding EventIdle with ctx.Err().
func TestPromptContextCancelDrainsBufferedEvents(t *testing.T) {
	const deltas = 5
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prov := &testProvider{fn: func(call int, c context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		for i := 0; i < deltas; i++ {
			if !yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "d"}, nil) {
				return
			}
		}
		// All deltas were emitted into the Prompt buffer; now cancel the
		// Prompt's context (provider returns without a stop event).
		cancel()
		yield(llm.StreamEvent{}, context.Canceled)
	}}
	a := newTestAgent(t, kagent.Options{Provider: prov})

	var textCount int
	var gotErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		first := true
		for ev, err := range a.Prompt(ctx, "go") {
			if ev.Kind == kagent.EventTextDelta {
				textCount++
			}
			if first {
				first = false
				// Slow consumer: let the driver emit all deltas into the buffer
				// and cancel the context while we are still in yield.
				time.Sleep(100 * time.Millisecond)
				// Ensure the ctx.Done() branch is taken even if the driver
				// already finished before the consumer resumed.
				<-ctx.Done()
			}
			if err != nil {
				gotErr = err
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("Prompt did not return after context cancellation")
	}
	if textCount != deltas {
		t.Fatalf("delivered %d buffered text deltas, want %d", textCount, deltas)
	}
	if gotErr != nil && !errors.Is(gotErr, context.Canceled) {
		t.Fatalf("final prompt error = %v, want context.Canceled", gotErr)
	}
}

// Finding #14: Close marks the agent closed before waiting for the driver, so
// new input is rejected during teardown and resources are not released while
// a turn is still executing.
func TestCloseRejectsNewInputDuringTeardown(t *testing.T) {
	toolStarted := make(chan struct{}, 1)
	toolRelease := make(chan struct{})
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: llm.Message{
			Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("c1", "waiter", `{}`)},
		}}, nil)
	}}
	waiter := &kernelTool.Tool{
		Name: "waiter", Description: "waits for cancel", ConcurrencySafe: false,
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, _ json.RawMessage) (string, error) {
			select {
			case toolStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			close(toolRelease)
			return "cancelled", nil
		},
	}
	var scopeClosed int32
	a := newTestAgent(t, kagent.Options{
		Provider: prov,
		ScopeCleaner: func() error {
			atomic.AddInt32(&scopeClosed, 1)
			return nil
		},
	}, waiter)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	promptDone := make(chan struct{})
	go func() {
		defer close(promptDone)
		for range a.Prompt(ctx, "go") {
		}
	}()
	select {
	case <-toolStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("tool did not start")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- a.Close() }()
	// Wait for Close to mark the agent closed (it waits for the driver).
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := a.Send(llm.NewTextMessage(llm.RoleUser, "late"), kagent.TargetNextTurn, true); err != nil {
			if !strings.Contains(err.Error(), "closed") {
				t.Fatalf("unexpected Send error during Close: %v", err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Send was accepted during Close teardown")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("Close did not return")
	}
	<-promptDone
	if got := atomic.LoadInt32(&scopeClosed); got != 1 {
		t.Fatalf("ScopeCleaner called %d times, want 1", got)
	}
	// Only the original turn must have run; the late Send was rejected.
	if reasons := turnEndReasons(a.Session()); len(reasons) != 1 {
		t.Fatalf("expected exactly 1 turn, got %+v", reasons)
	}
}

// Requirement: max-tokens is sticky across a turn; a later completed step must
// not downgrade the turn outcome, but max-tokens does not force a loop unless
// steering/turn-stopping injects next-step input.
func TestMaxTokensStickyAcrossInjectedStep(t *testing.T) {
	prov := &testProvider{fn: func(call int, ctx context.Context, req llm.Request, yield func(llm.StreamEvent, error) bool) {
		if call == 1 {
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopMaxTokens, Message: textMsg("first half")}, nil)
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: textMsg("second half")}, nil)
	}}
	var steps int32
	a := newTestAgent(t, kagent.Options{
		Provider: prov,
		PreStep: func(ctx context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
			atomic.AddInt32(&steps, 1)
			return kagent.PreStepDecision{}
		},
		TurnStopping: func(ctx context.Context, turn int, inject func(string)) error {
			if atomic.LoadInt32(&steps) < 2 {
				inject("continue after truncation")
			}
			return nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, err := range a.Prompt(ctx, "go") {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt32(&steps); got != 2 {
		t.Fatalf("PreStep ran %d times, want 2", got)
	}
	if prov.callCount() != 2 {
		t.Fatalf("provider called %d times, want 2", prov.callCount())
	}
	reasons := turnEndReasons(a.Session())
	if len(reasons) != 1 || reasons[0].Kind != "max-tokens" {
		t.Fatalf("turn/end reasons = %+v, want [max-tokens]", reasons)
	}
}
