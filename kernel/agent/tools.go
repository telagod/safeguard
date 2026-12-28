package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	"github.com/telagod/safeguard/kernel/tool"
)

// runStep executes one model request (plus internal context-overflow retries)
// and schedules its tool calls. It issues exactly ONE model request per step:
// when the model requested tools and the batch completed normally, it returns
// the step result with the executed-tools flag set and runTurn opens a new step
// for the next model request (so PreStep and next-step steering run between
// every model request). When the context is cancelled (before dispatch, during
// the stream, or during tool execution) it returns reason "aborted" and no tool
// execution occurs after cancellation.
func (a *Agent) runStep(ctx context.Context, turn, step int) (session.TurnEndReason, bool, error) {
	system := a.opts.SystemPrompt
	tools := a.reg.Definitions()
	compactions := 0

	for {
		if err := ctx.Err(); err != nil {
			return session.TurnEndReason{Kind: "aborted", Detail: err.Error()}, false, context.Canceled
		}
		headerKey := fmt.Sprintf("%s|%s|%s|%d|%v", system, a.opts.Model, a.opts.SystemPrompt, a.opts.MaxTokens, toolNamesOf(tools))
		if a.lastHeader != headerKey {
			reason := "initial"
			if a.lastHeader != "" {
				reason = "change"
			}
			_, _ = a.sess.Append(session.EventRequestHeader, map[string]any{
				"header": map[string]any{"model": a.opts.Model, "system": system, "tools": tools},
				"reason": reason,
			}, session.WithoutSurface(turn, step))
			a.lastHeader = headerKey
		}
		msgs := a.sess.DeriveMessages()
		req := llm.Request{
			Model: a.opts.Model, System: system, Messages: msgs,
			Tools: tools, MaxTokens: a.opts.MaxTokens,
			ReasoningEffort: a.opts.ReasoningEffort, Temperature: a.opts.Temperature,
			ThinkingType: a.opts.ThinkingType, ThinkingBudget: a.opts.ThinkingBudget,
			MaxTokensField: a.opts.MaxTokensField,
		}

		var (
			accText     string
			accThinking string
			finalMsg    llm.Message
			stopReason  llm.StopReason
			usage       *llm.Usage
			streamErr   error
		)
		type toolFrag struct{ id, name, args string }
		frags := map[int]*toolFrag{}
		var order []int

		for ev, err := range a.opts.Provider.Stream(ctx, req) {
			if err != nil {
				streamErr = err
				break
			}
			switch ev.Kind {
			case llm.EventTextDelta:
				accText += ev.Text
				a.emit(Event{Kind: EventTextDelta, Turn: turn, Step: step, Text: ev.Text})
			case llm.EventThinkingDelta:
				accThinking += ev.Text
				a.emit(Event{Kind: EventThinkingDelta, Turn: turn, Step: step, Text: ev.Text})
			case llm.EventToolCallStart:
				frag, ok := frags[ev.Index]
				if !ok {
					frag = &toolFrag{}
					frags[ev.Index] = frag
					order = append(order, ev.Index)
				}
				if ev.ID != "" {
					frag.id = ev.ID
				}
				if ev.Name != "" {
					frag.name = ev.Name
				}
			case llm.EventToolCallDelta:
				frag, ok := frags[ev.Index]
				if !ok {
					frag = &toolFrag{}
					frags[ev.Index] = frag
					order = append(order, ev.Index)
				}
				frag.args += ev.Text
			case llm.EventUsage:
				if ev.Usage != nil {
					u := *ev.Usage
					usage = &u
				}
			case llm.EventStop:
				finalMsg = ev.Message
				stopReason = ev.StopReason
				if ev.Usage != nil {
					u := *ev.Usage
					usage = &u
				}
			}
		}

		if streamErr != nil || ctx.Err() != nil {
			if ctx.Err() != nil || errors.Is(streamErr, context.Canceled) {
				// Preserve streamed text already delivered to the user, never
				// unexecuted partial tool calls.
				if accText != "" || accThinking != "" {
					blocks := []llm.Block{}
					if accThinking != "" {
						blocks = append(blocks, llm.Block{Type: llm.BlockThinking, Text: accThinking})
					}
					if accText != "" {
						blocks = append(blocks, llm.TextBlock(accText))
					}
					partial := llm.Message{Role: llm.RoleAssistant, Content: blocks}
					_, _ = a.sess.AppendAssistantMessage(partial, usage, turn, step)
					a.emit(Event{Kind: EventAssistantDone, Turn: turn, Step: step, Message: partial, Usage: usage})
				}
				return session.TurnEndReason{Kind: "aborted"}, false, context.Canceled
			}
			if llm.IsContextExceeded(streamErr) && a.opts.Compact != nil && compactions < a.opts.MaxCompactionsPerTurn {
				ok, cerr := a.opts.Compact(ctx, a.sess, a.opts.Model)
				if cerr != nil {
					return session.TurnEndReason{}, false, cerr
				}
				if ok {
					compactions++
					a.emit(Event{Kind: EventCompacted, Turn: turn, Step: step})
					continue
				}
			}
			return session.TurnEndReason{}, false, streamErr
		}

		if finalMsg.Role == "" {
			blocks := []llm.Block{}
			if accThinking != "" {
				blocks = append(blocks, llm.Block{Type: llm.BlockThinking, Text: accThinking})
			}
			if accText != "" {
				blocks = append(blocks, llm.TextBlock(accText))
			}
			for i, idx := range order {
				f := frags[idx]
				id := f.id
				if id == "" {
					id = fmt.Sprintf("call_go_%d_%d", step, i+1)
				}
				blocks = append(blocks, llm.ToolCallBlock(id, f.name, f.args))
			}
			finalMsg = llm.Message{Role: llm.RoleAssistant, Content: blocks}
		}
		if stopReason == "" {
			if len(finalMsg.ToolCalls()) > 0 {
				stopReason = llm.StopToolUse
			} else {
				stopReason = llm.StopEndTurn
			}
		}

		if stopReason == llm.StopMaxTokens {
			// DSH rule: strip tool_call blocks from a max-tokens truncated assistant
			// message before recording it (never execute truncated tool calls).
			// Content may become empty: still log the usage anchor on the surface;
			// session.DeriveMessages skips empty assistant messages automatically.
			stripped := make([]llm.Block, 0, len(finalMsg.Content))
			for _, b := range finalMsg.Content {
				if b.Type != llm.BlockToolCall {
					stripped = append(stripped, b)
				}
			}
			finalMsg.Content = stripped
		}
		if _, err := a.sess.AppendAssistantMessage(finalMsg, usage, turn, step); err != nil {
			return session.TurnEndReason{}, false, err
		}
		_ = a.sess.Sync() // checkpoint before tool execution
		a.emit(Event{Kind: EventAssistantDone, Turn: turn, Step: step, Message: finalMsg, Usage: usage, StopReason: stopReason})

		if stopReason == llm.StopMaxTokens {
			return session.TurnEndReason{Kind: "max-tokens"}, false, nil
		}
		calls := finalMsg.ToolCalls()
		if len(calls) == 0 {
			return session.TurnEndReason{Kind: "completed"}, false, nil
		}
		executed := a.executeToolCalls(ctx, turn, step, calls)
		if ctx.Err() != nil {
			// Cancellation landed before dispatch or mid-batch: the batch is
			// balanced with synthetic results; never issue another model request.
			return session.TurnEndReason{Kind: "aborted"}, executed, context.Canceled
		}
		return session.TurnEndReason{Kind: "completed"}, executed, nil
	}
}

// executeToolCalls schedules one assistant step's tool calls like DSH:
//   - Calls run in groups by live ExecutionMode; parallel groups use a rolling
//     pool bounded by MaxParallelToolCalls.
//   - Results commit strictly in model order.
//   - On cancellation: stop starting new calls, drain started calls, commit
//     their results, and append synthetic error results for unstarted calls
//     so every tool_call has a matching tool/result in the session log.
//
// It reports whether any tool call was executed (dispatched and run) in this
// batch; a batch where cancellation prevented any dispatch reports false.
func (a *Agent) executeToolCalls(ctx context.Context, turn, step int, calls []llm.Block) bool {
	planned := len(calls)
	if planned == 0 {
		return false
	}
	if ctx.Err() != nil {
		for _, call := range calls {
			a.appendSkippedToolCall(turn, step, call)
		}
		_ = a.sess.Sync()
		return false
	}
	executedAny := false
	next := 0
	aborted := false
	for next < planned {
		if err := ctx.Err(); err != nil {
			aborted = true
			break
		}
		mode := a.executionMode(calls[next])
		groupEnd := next + 1
		if mode == ModeParallel {
			for groupEnd < planned && a.executionMode(calls[groupEnd]) == ModeParallel {
				groupEnd++
			}
		}
		group := calls[next:groupEnd]
		groupAborted, started := a.runToolGroup(ctx, turn, step, group, mode == ModeParallel)
		if started {
			executedAny = true
		}
		next = groupEnd
		if groupAborted {
			aborted = true
			break
		}
	}
	if aborted {
		for i := next; i < planned; i++ {
			a.appendSkippedToolCall(turn, step, calls[i])
		}
	}
	_ = a.sess.Sync()
	return executedAny
}

func (a *Agent) executionMode(call llm.Block) ExecutionMode {
	if a.opts.Classifier != nil {
		return a.opts.Classifier(call)
	}
	if t, ok := a.reg.Get(call.Name); ok && t.ConcurrencySafe {
		return ModeParallel
	}
	return ModeExclusive
}

type slotResult struct {
	done   bool
	result tool.Result
}

// runToolGroup executes one exclusive barrier or parallel pool. It returns
// whether the group finished in an aborted state and whether at least one call
// was dispatched.
//
// The scheduling loop only waits on doneCh when calls are in flight, so a
// cancellation with unstarted calls remaining can never block forever.
func (a *Agent) runToolGroup(ctx context.Context, turn, step int, group []llm.Block, parallel bool) (aborted bool, started bool) {
	var mu sync.Mutex
	slots := make([]slotResult, len(group))
	doneCh := make(chan struct{}, len(group))
	nextToStart := 0
	committed := 0
	inFlight := 0
	aborted = ctx.Err() != nil
	maxPar := max(1, a.opts.MaxParallelToolCalls)

	execOne := func(cctx context.Context, call llm.Block) tool.Result {
		return tool.ExecuteBatch(cctx, a.reg, []llm.Block{call}, tool.BatchOptions{
			MaxParallel: 1, Hooks: a.opts.Hooks,
		})[0]
	}

	commitReady := func() {
		for {
			mu.Lock()
			ready := committed < len(group) && slots[committed].done
			var res tool.Result
			var call llm.Block
			if ready {
				call = group[committed]
				res = slots[committed].result
				committed++
			}
			mu.Unlock()
			if !ready {
				return
			}
			md := session.MessageData{Message: llm.Message{Role: llm.RoleTool, Content: []llm.Block{res.Block()}}}
			_, _ = a.sess.Append(session.EventToolResult, md, session.WithSurface(session.AppendSurface, turn, step))
			a.emit(Event{Kind: EventToolResult, Turn: turn, Step: step, Call: call, Result: res})
		}
	}

	logStart := func(call llm.Block) {
		_, _ = a.sess.Append(session.EventToolCall, session.ToolCallData{
			Turn: turn, Step: step, CallID: call.ID, Name: call.Name, Arguments: call.ArgumentsJSON,
		}, session.WithoutSurface(turn, step))
		a.emit(Event{Kind: EventToolCall, Turn: turn, Step: step, Call: call})
	}

	for (!aborted && nextToStart < len(group)) || inFlight > 0 {
		if !aborted && ctx.Err() != nil {
			aborted = true
		}
		commitReady()
		if aborted && inFlight == 0 {
			break
		}

		if !aborted && nextToStart < len(group) && (!parallel || inFlight < maxPar) {
			idx := nextToStart
			nextToStart++
			call := group[idx]
			logStart(call)
			started = true

			cctx := ctx
			if a.opts.ToolContextEnricher != nil {
				cctx = a.opts.ToolContextEnricher(cctx)
			}
			if !parallel {
				res := execOne(cctx, call)
				mu.Lock()
				slots[idx] = slotResult{done: true, result: res}
				mu.Unlock()
				continue
			}

			inFlight++
			go func(index int, call llm.Block) {
				res := execOne(cctx, call)
				mu.Lock()
				slots[index] = slotResult{done: true, result: res}
				mu.Unlock()
				doneCh <- struct{}{}
			}(idx, call)
			continue
		}

		if inFlight == 0 {
			// Nothing in flight and nothing startable (cancelled or awaiting a
			// slot that can never free): leave the loop instead of blocking.
			break
		}
		<-doneCh
		inFlight--
	}
	commitReady()

	// Unstarted calls in this group get synthetic skipped results.
	for i := nextToStart; i < len(group); i++ {
		a.appendSkippedToolCall(turn, step, group[i])
	}
	return aborted || ctx.Err() != nil, started
}

func (a *Agent) appendSkippedToolCall(turn, step int, block llm.Block) {
	_, _ = a.sess.Append(session.EventToolCall, session.ToolCallData{
		Turn: turn, Step: step, CallID: block.ID, Name: block.Name, Arguments: block.ArgumentsJSON,
	}, session.WithoutSurface(turn, step))
	a.emit(Event{Kind: EventToolCall, Turn: turn, Step: step, Call: block})
	res := tool.Result{
		ToolCallID: block.ID, Name: block.Name,
		Content: "Error: tool call aborted before dispatch", IsError: true,
	}
	md := session.MessageData{Message: llm.Message{Role: llm.RoleTool, Content: []llm.Block{res.Block()}}}
	_, _ = a.sess.Append(session.EventToolResult, md, session.WithSurface(session.AppendSurface, turn, step))
	a.emit(Event{Kind: EventToolResult, Turn: turn, Step: step, Call: block, Result: res})
}

func toolNamesOf(defs []llm.ToolDef) []string {
	out := make([]string, len(defs))
	for i, d := range defs {
		out[i] = d.Name
	}
	return out
}
