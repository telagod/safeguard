// Package agent implements a minimal streaming agent loop over a session log
// and a tool registry. Its loop semantics mirror DSH's ReactLoopAgent:
//   - Every request is derived from the session log's model-visible surface.
//   - A turn runs steps until the model finishes without tool calls, hits
//     max-tokens (sticky for the turn), gets blocked, errors or aborts.
//   - Each step issues one model request; after a tool batch the next model
//     request opens a new step (PreStep and next-step steering run between
//     every model request).
//   - Tool calls run through a root registry with parallel groups and
//     exclusive barriers; results commit strictly in model order.
//   - Abort stops starting new calls, drains started calls, and records
//     synthetic error results for unstarted calls so replay stays valid.
package agent

import (
	"context"
	"errors"
	"iter"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	"github.com/telagod/safeguard/kernel/tool"
)

// InboxTarget selects where queued user input enters the loop.
type InboxTarget string

const (
	TargetNextTurn InboxTarget = "next-turn" // claimed at a new turn boundary
	TargetNextStep InboxTarget = "next-step" // claimed before the next model step
)

// EventKind classifies outward-facing loop events.
type EventKind string

const (
	EventTurnStart     EventKind = "turn/start"
	EventTurnEnd       EventKind = "turn/end"
	EventStepStart     EventKind = "step/start"
	EventStepEnd       EventKind = "step/end"
	EventTextDelta     EventKind = "text_delta"
	EventThinkingDelta EventKind = "thinking_delta"
	EventToolCall      EventKind = "tool/call"
	EventToolResult    EventKind = "tool/result"
	EventAssistantDone EventKind = "assistant/message"
	EventCompacted     EventKind = "compaction/summary"
	EventError         EventKind = "error"
	EventIdle          EventKind = "idle"
)

// Event is one outward-facing loop event.
type Event struct {
	Kind       EventKind
	Turn       int
	Step       int
	Text       string
	Call       llm.Block
	Result     tool.Result
	Message    llm.Message
	Usage      *llm.Usage
	StopReason llm.StopReason
	Reason     session.TurnEndReason
	Err        error
}

// ExecutionMode classifies how a call may be scheduled in a batch.
type ExecutionMode int

const (
	// ModeExclusive runs alone as a barrier between parallel groups.
	ModeExclusive ExecutionMode = iota
	// ModeParallel may run concurrently with sibling ModeParallel calls.
	ModeParallel
)

// Classifier determines the live execution mode of a tool call.
type Classifier func(call llm.Block) ExecutionMode

// StepContext is passed to PreStep hooks.
type StepContext struct {
	Turn  int
	Step  int
	CWD   string
	Model string
}

// PreStepDecision accepts or rejects entering a step.
type PreStepDecision struct {
	Reject  bool
	Claimed []llm.Message // nil = keep originally claimed messages
}

// Compactor summarizes/replaces older surface history on context overflow.
// Optional: nil in minimal preset.
type Compactor func(ctx context.Context, sess *session.Session, model string) (bool, error)

// ToolContextEnricher wraps each tool execution's context (e.g. to attach a
// per-agent persistent shell scope). Optional.
type ToolContextEnricher func(ctx context.Context) context.Context

// Options configures one Agent loop.
type Options struct {
	// SystemPrompt is the frozen persona string. In minimal preset it is
	// complete: no runtime context snapshots are appended.
	SystemPrompt string
	Model        string
	Provider     llm.Provider
	Tools        *tool.Registry
	Session      *session.Session
	MaxTokens    int
	// Model request extras forwarded to llm.Request on every step.
	ReasoningEffort string
	Temperature     *float64
	ThinkingType    string
	ThinkingBudget  int
	MaxTokensField  string
	// MaxParallelToolCalls caps parallel tool bodies per batch (default 10).
	MaxParallelToolCalls int
	// Classifier overrides per-tool concurrency classification.
	// Default: uses Tool.ConcurrencySafe.
	Classifier Classifier
	// PreStep runs before appending claimed step input (optional).
	PreStep func(ctx context.Context, sc StepContext, claimed []llm.Message) PreStepDecision
	// TurnStopping runs when a turn is about to finish with an empty next-step
	// inbox. It may inject input via inject() to continue autonomously.
	TurnStopping func(ctx context.Context, turn int, inject func(text string)) error
	// Compact handles context-length rejections (optional; nil = fail on context exceeded).
	Compact Compactor
	// MaxCompactionsPerTurn bounds context compactions inside one turn (default 3).
	MaxCompactionsPerTurn int
	// OnEvent receives loop events from the driver goroutine (protected by
	// internal mutex so UI observers never race).
	OnEvent func(ev Event)
	// Hooks wires tool pre/post execute guards into the tool pipeline.
	Hooks tool.Hooks
	// ToolContextEnricher attaches per-agent state to every tool call's context.
	// ScopeCleaner is closed when the agent closes.
	ToolContextEnricher ToolContextEnricher
	// KeepSessionOpen makes Close() flush but NOT close the underlying Session
	// file. Required when the Session handle is pooled/reused across turns (e.g.
	// the Bot session cache): closing it leaves the writer nil so later appends
	// only live in memory and are lost on restart.
	KeepSessionOpen bool
	ScopeCleaner    func() error
}

// subscriber is one event listener (one active Prompt iterator). Events are
// delivered with backpressure through a buffered channel; when the iterator
// stops consuming (early break, context cancel, return) it closes abort via
// stop() so a blocked driver emit is released immediately instead of hanging
// on a full buffer.
type subscriber struct {
	id       int64
	ch       chan Event
	abort    chan struct{}
	stopOnce sync.Once
}

// Agent is a single stateful loop driver over a Session.
type Agent struct {
	mu    sync.Mutex
	subMu sync.Mutex
	opts  Options
	sess  *session.Session
	reg   *tool.Registry

	inboxNextTurn []llm.Message
	inboxNextStep []llm.Message

	running   bool
	cancel    context.CancelFunc
	turn      int
	lastStep  int
	wakeLatch bool
	idleCh    chan struct{}
	closed    bool
	runErr    error

	lastHeader string // canonical JSON of last logged request/header

	// promptGate serializes Prompt activities so each Prompt iterator owns a
	// clean event window (no cross-delivery between concurrent Prompts).
	promptGate chan struct{}

	nextSubID int64
	subs      map[int64]*subscriber
}

// New creates an Agent for sess. Does not start running until Run/Prompt/Send.
func New(opts Options) (*Agent, error) {
	if opts.Provider == nil {
		return nil, errors.New("agent provider is required")
	}
	if opts.Tools == nil {
		opts.Tools = tool.NewRegistry()
	}
	if opts.MaxParallelToolCalls <= 0 {
		opts.MaxParallelToolCalls = 10
	}
	if opts.MaxCompactionsPerTurn <= 0 {
		opts.MaxCompactionsPerTurn = 3
	}
	if opts.Session == nil {
		var err error
		opts.Session, err = session.Create("", "", "")
		if err != nil {
			return nil, err
		}
	}
	a := &Agent{
		opts: opts, sess: opts.Session, reg: opts.Tools,
		idleCh:     make(chan struct{}),
		promptGate: make(chan struct{}, 1),
		subs:       map[int64]*subscriber{},
	}
	for _, ev := range opts.Session.Events() {
		if ev.Type == session.EventTurnStart && ev.Turn > a.turn {
			a.turn = ev.Turn
		}
		if ev.Type == session.EventRequestHeader {
			a.lastHeader = string(ev.Data)
		}
	}
	return a, nil
}

// Session returns the underlying session log.
func (a *Agent) Session() *session.Session { return a.sess }

// Status returns "running" or "idle".
func (a *Agent) Status() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running {
		return "running"
	}
	return "idle"
}

// subscribe registers a per-iterator event listener.
func (a *Agent) subscribe(buf int) *subscriber {
	a.subMu.Lock()
	defer a.subMu.Unlock()
	a.nextSubID++
	sub := &subscriber{
		id:    a.nextSubID,
		ch:    make(chan Event, buf),
		abort: make(chan struct{}),
	}
	a.subs[sub.id] = sub
	return sub
}

// unsubscribe removes a subscriber.
func (a *Agent) unsubscribe(sub *subscriber) {
	a.subMu.Lock()
	delete(a.subs, sub.id)
	a.subMu.Unlock()
}

// stop releases any driver blocked sending to this subscriber. It is
// idempotent and safe to call from any goroutine.
func (s *subscriber) stop() {
	s.stopOnce.Do(func() { close(s.abort) })
}

// emit delivers ev to the configured OnEvent hook and every registered
// subscriber. Delivery uses backpressure per subscriber but is always
// interruptible: a subscriber that called stop() (iterator returned or broke
// out of its range) is skipped, so a full buffer can never deadlock the driver.
func (a *Agent) emit(ev Event) {
	if hook := a.opts.OnEvent; hook != nil {
		hook(ev)
	}
	a.subMu.Lock()
	subs := make([]*subscriber, 0, len(a.subs))
	for _, sub := range a.subs {
		subs = append(subs, sub)
	}
	a.subMu.Unlock()
	for _, sub := range subs {
		select {
		case <-sub.abort:
			continue
		default:
		}
		select {
		case sub.ch <- ev:
		case <-sub.abort:
		}
	}
}

// Send queues a message into target inbox. If wakeup is true and the agent is
// idle, starts a driver immediately.
func (a *Agent) Send(m llm.Message, target InboxTarget, wakeup bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return errors.New("agent is closed")
	}
	if target == TargetNextStep {
		a.inboxNextStep = append(a.inboxNextStep, m)
	} else {
		a.inboxNextTurn = append(a.inboxNextTurn, m)
	}
	if wakeup {
		a.wakeLatch = true
		if !a.running {
			a.startDriverLocked(context.Background())
		}
	}
	return nil
}

const promptBufferSize = 256

// Prompt queues text as a next-turn prompt and streams loop events until the
// agent activity you own becomes idle. Sequential Prompt calls continue the
// same session.
//
// Each Prompt owns its own activity window: it waits for any other running
// activity to finish, then starts the driver with its own text and observes
// events through a per-Prompt subscriber (removed on return). Concurrent
// Prompt calls therefore serialize rather than cross-deliver events or share
// an unauthorized driver. Cancellation of this Prompt's context only aborts
// the driver this Prompt started.
func (a *Agent) Prompt(ctx context.Context, text string) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		// Serialize Prompt activities, honoring ctx while waiting.
		select {
		case a.promptGate <- struct{}{}:
		case <-ctx.Done():
			yield(Event{}, ctx.Err())
			return
		}
		defer func() { <-a.promptGate }()

		// Wait for an external activity (Followup/Send) to become idle before
		// starting this Prompt's own window. Never cancel that external work.
		for {
			a.mu.Lock()
			if a.closed {
				a.mu.Unlock()
				yield(Event{}, errors.New("agent is closed"))
				return
			}
			if !a.running {
				a.mu.Unlock()
				break
			}
			idleCh := a.idleCh
			a.mu.Unlock()
			select {
			case <-ctx.Done():
				yield(Event{}, ctx.Err())
				return
			case <-idleCh:
			}
		}

		sub := a.subscribe(promptBufferSize)
		defer a.unsubscribe(sub)
		defer sub.stop()

		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			yield(Event{}, errors.New("agent is closed"))
			return
		}
		if text != "" {
			a.inboxNextTurn = append(a.inboxNextTurn, llm.NewTextMessage(llm.RoleUser, text))
		}
		a.wakeLatch = true
		// The driver context is independent of this iterator's context so an
		// early consumer break does not leave half-state; we call Cancel
		// explicitly below when stopping early.
		a.startDriverLocked(context.Background())
		idleCh := a.idleCh
		a.mu.Unlock()

		// drain yields every event currently buffered for this subscriber. It
		// returns false when the consumer broke out of the range.
		drain := func() bool {
			for {
				select {
				case ev := <-sub.ch:
					if !yield(ev, nil) {
						return false
					}
				default:
					return true
				}
			}
		}
		// abandon releases a blocked emit and aborts the driver this Prompt
		// owns, waiting for it to settle so resources are quiescent. It only
		// cancels if the driver it started is still the active activity (a
		// followup could have started a new one after ours finished).
		abandon := func() {
			sub.stop()
			a.mu.Lock()
			owned := a.running && a.idleCh == idleCh
			cancel := a.cancel
			a.mu.Unlock()
			if owned && cancel != nil {
				cancel()
			}
			<-idleCh
		}

		for {
			select {
			case <-ctx.Done():
				abandon()
				// Deliver events already buffered before reporting cancel.
				drain()
				yield(Event{Kind: EventIdle}, ctx.Err())
				return
			case <-idleCh:
				if !drain() {
					abandon()
					return
				}
				a.mu.Lock()
				err := a.runErr
				a.mu.Unlock()
				if err != nil {
					a.emit(Event{Kind: EventError, Err: err})
					yield(Event{Kind: EventError, Err: err}, err)
					return
				}
				return
			case ev := <-sub.ch:
				if !yield(ev, nil) {
					abandon()
					return
				}
			}
		}
	}
}

// Followup enqueues text for the next turn and wakes an idle driver.
func (a *Agent) Followup(text string) {
	_ = a.Send(llm.NewTextMessage(llm.RoleUser, text), TargetNextTurn, true)
}

// Steer enqueues text for the next step and wakes the driver.
func (a *Agent) Steer(text string) {
	_ = a.Send(llm.NewTextMessage(llm.RoleUser, text), TargetNextStep, true)
}

// Inject adds context before the next step without waking the driver.
func (a *Agent) Inject(text string) {
	_ = a.Send(llm.NewTextMessage(llm.RoleUser, text), TargetNextStep, false)
}

// Cancel aborts the active activity. When keepInbox is false, queued input is discarded.
func (a *Agent) Cancel(keepInbox bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !keepInbox {
		a.inboxNextTurn = nil
		a.inboxNextStep = nil
		a.wakeLatch = false
	}
	if a.cancel != nil {
		a.cancel()
	}
	return nil
}

// WaitIdle blocks until the agent becomes idle and returns the error of the
// last activity (nil when it finished cleanly).
func (a *Agent) WaitIdle(ctx context.Context) error {
	for {
		a.mu.Lock()
		running := a.running
		ch := a.idleCh
		err := a.runErr
		a.mu.Unlock()
		if !running {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

// Close cancels active work and releases session and tool resources.
func (a *Agent) Close() error {
	a.mu.Lock()
	a.closed = true
	a.inboxNextTurn = nil
	a.inboxNextStep = nil
	a.wakeLatch = false
	cancel := a.cancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	ctx, cancelWait := context.WithTimeout(context.Background(), 10*time.Second)
	err := a.WaitIdle(ctx)
	cancelWait()
	if err != nil {
		// Teardown cannot safely release tools/session while the driver may
		// still be executing a turn.
		return err
	}
	if a.opts.ScopeCleaner != nil {
		_ = a.opts.ScopeCleaner()
	}
	if a.opts.KeepSessionOpen {
		return a.sess.Sync()
	}
	return a.sess.Close()
}

func (a *Agent) startDriverLocked(ctx context.Context) {
	if a.closed {
		return
	}
	a.running = true
	a.runErr = nil
	a.wakeLatch = false
	runCtx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	a.idleCh = make(chan struct{})
	idleCh := a.idleCh
	go func() {
		curCtx := runCtx
		curCancel := cancel
		for {
			// kick runs turns until the inbox is empty or ctx is cancelled.
			// Pending next-turn input left after a cancelled turn is replayed
			// on a fresh context at convergence.
			err := a.kick(curCtx)
			curCancel()
			a.mu.Lock()
			if a.closed {
				a.mu.Unlock()
				break
			}
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				if a.runErr == nil {
					a.runErr = err
				}
			}
			hasNextTurn := len(a.inboxNextTurn) > 0
			if !hasNextTurn {
				a.mu.Unlock()
				break
			}
			// Replay queued next-turn work on a fresh context.
			newCtx, newCancel := context.WithCancel(context.Background())
			curCtx, curCancel = newCtx, newCancel
			a.cancel = newCancel
			a.wakeLatch = false
			a.mu.Unlock()
		}
		a.mu.Lock()
		a.running = false
		a.cancel = nil
		a.wakeLatch = false
		close(idleCh)
		a.mu.Unlock()
	}()
}

// kick runs turns until there is no pending input or ctx is cancelled.
func (a *Agent) kick(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		a.mu.Lock()
		hasWork := len(a.inboxNextTurn) > 0 || len(a.inboxNextStep) > 0
		a.mu.Unlock()
		if !hasWork {
			return nil
		}
		if err := a.runTurn(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.mu.Lock()
			nextPending := len(a.inboxNextTurn) > 0
			a.mu.Unlock()
			if !nextPending {
				return err
			}
		}
	}
}

func (a *Agent) runTurn(ctx context.Context) error {
	a.mu.Lock()
	turn := a.turn + 1
	a.turn = turn
	a.lastStep = 0
	a.mu.Unlock()

	if _, err := a.sess.Append(session.EventTurnStart, map[string]int{"turn": turn}, session.WithoutSurface(turn, 0)); err != nil {
		return err
	}
	a.emit(Event{Kind: EventTurnStart, Turn: turn})

	turnReason := session.TurnEndReason{Kind: "completed"}
	turnEnded := false
	// The first step of a turn claims at most one queued next-turn message
	// (plus all next-step input); later steps only claim next-step input.
	claimNextTurn := true

	for {
		if err := ctx.Err(); err != nil {
			turnReason = session.TurnEndReason{Kind: "aborted", Detail: err.Error()}
			a.endTurn(turn, turnReason)
			return ctx.Err()
		}
		a.mu.Lock()
		step := a.lastStep + 1
		a.lastStep = step
		a.mu.Unlock()

		claimed := a.claimInbox(claimNextTurn)
		claimNextTurn = false
		if a.opts.PreStep != nil {
			dec := a.opts.PreStep(ctx, StepContext{Turn: turn, Step: step, CWD: a.sess.CWD(), Model: a.opts.Model}, claimed)
			if err := ctx.Err(); err != nil {
				turnReason = session.TurnEndReason{Kind: "aborted", Detail: err.Error()}
				a.endTurn(turn, turnReason)
				return err
			}
			if dec.Reject {
				// The claimed messages for this proposed step are consumed; any
				// unclaimed next-turn input remains queued for later turns.
				turnReason = session.TurnEndReason{Kind: "blocked"}
				break
			}
			if dec.Claimed != nil {
				claimed = dec.Claimed
			}
		}
		if turnEnded && len(claimed) == 0 {
			break
		}
		if step == 1 && len(claimed) == 0 {
			turnReason = session.TurnEndReason{Kind: "completed"}
			break
		}

		if _, err := a.sess.Append(session.EventStepStart, map[string]int{"turn": turn, "step": step}, session.WithoutSurface(turn, step)); err != nil {
			return err
		}
		a.emit(Event{Kind: EventStepStart, Turn: turn, Step: step})

		for _, m := range claimed {
			if _, err := a.sess.AppendUserMessage(m, turn); err != nil {
				a.endTurnWithStep(turn, step, session.TurnEndReason{Kind: "error", Error: err.Error()})
				return err
			}
		}

		stepEnd, executedTools, stepErr := a.runStep(ctx, turn, step)
		_, _ = a.sess.Append(session.EventStepEnd, map[string]int{"turn": turn, "step": step}, session.WithoutSurface(turn, step))
		a.emit(Event{Kind: EventStepEnd, Turn: turn, Step: step})
		_ = a.sess.Sync()

		if stepErr != nil {
			if ctx.Err() != nil || errors.Is(stepErr, context.Canceled) {
				turnReason = session.TurnEndReason{Kind: "aborted", Detail: "aborted"}
				a.endTurn(turn, turnReason)
				return context.Canceled
			}
			turnReason = session.TurnEndReason{Kind: "error", Error: stepErr.Error()}
			a.endTurn(turn, turnReason)
			return stepErr
		}

		if executedTools && stepEnd.Kind == "completed" {
			// A tool batch completed normally: the turn is not ending yet. The
			// next model request opens a new step (PreStep and next-step
			// steering run before it), so turnEnded stays false regardless of
			// the step's completed placeholder reason.
			continue
		}
		if turnReason.Kind != "max-tokens" {
			turnReason = stepEnd
		}
		// max-tokens stays sticky: a later completed step must not downgrade
		// the turn outcome.
		turnEnded = turnReason.Kind == "completed" || turnReason.Kind == "max-tokens"

		// A max-tokens step never executes tools and stops unless
		// steering/turn-stopping injects.
		if turnEnded && a.pendingNextStepCount() == 0 && a.opts.TurnStopping != nil {
			err := a.opts.TurnStopping(ctx, turn, func(txt string) {
				_ = a.Send(llm.NewTextMessage(llm.RoleUser, txt), TargetNextStep, false)
			})
			if err != nil {
				if ctx.Err() != nil {
					turnReason = session.TurnEndReason{Kind: "aborted", Detail: ctx.Err().Error()}
					a.endTurn(turn, turnReason)
					return ctx.Err()
				}
				turnReason = session.TurnEndReason{Kind: "error", Error: err.Error()}
				a.endTurn(turn, turnReason)
				return err
			}
			if err := ctx.Err(); err != nil {
				turnReason = session.TurnEndReason{Kind: "aborted", Detail: err.Error()}
				a.endTurn(turn, turnReason)
				return err
			}
		}
		if turnEnded && a.pendingNextStepCount() == 0 {
			break
		}
	}
	a.endTurn(turn, turnReason)
	return nil
}

func (a *Agent) endTurnWithStep(turn, step int, reason session.TurnEndReason) {
	_, _ = a.sess.Append(session.EventStepEnd, map[string]int{"turn": turn, "step": step}, session.WithoutSurface(turn, step))
	a.endTurn(turn, reason)
}

func (a *Agent) endTurn(turn int, reason session.TurnEndReason) {
	_, _ = a.sess.Append(session.EventTurnEnd, map[string]any{"turn": turn, "reason": reason}, session.WithoutSurface(turn, 0))
	_ = a.sess.Sync()
	a.emit(Event{Kind: EventTurnEnd, Turn: turn, Reason: reason})
}

// claimInbox claims the input for one step: all next-step input followed by,
// when claimNextTurn is true, at most ONE next-turn message (DSH claims one
// queued turn per turn boundary). Remaining next-turn messages stay queued
// for later turns.
func (a *Agent) claimInbox(claimNextTurn bool) []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []llm.Message
	if len(a.inboxNextStep) > 0 {
		out = append(out, a.inboxNextStep...)
		a.inboxNextStep = nil
	}
	if claimNextTurn && len(a.inboxNextTurn) > 0 {
		out = append(out, a.inboxNextTurn[0])
		a.inboxNextTurn = a.inboxNextTurn[1:]
	}
	return out
}

func (a *Agent) pendingNextStepCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.inboxNextStep)
}
