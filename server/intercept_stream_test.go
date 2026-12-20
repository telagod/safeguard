package server

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestJudgeStreamRequiresCompleteTextOnlyReply(t *testing.T) {
	const reply = `{"decision":"allow","reason":"synthetic"}`
	begin := llm.StreamEvent{Type: llm.SEMessageStart}
	text := llm.StreamEvent{Type: llm.SETextDelta, Text: reply}
	end := llm.StreamEvent{Type: llm.SEMessageStop}
	for _, tc := range []struct {
		name   string
		events []llm.StreamEvent
	}{
		{"silent_eof", []llm.StreamEvent{text}},
		{"framed_eof", []llm.StreamEvent{begin, text}},
		{"unreported_finish", []llm.StreamEvent{text, {Type: llm.SEMessageDelta}}},
		{"thinking_cannot_finish", []llm.StreamEvent{text, {Type: llm.SEThinkingDelta, StopReason: "stop"}}},
		{"signature_cannot_finish", []llm.StreamEvent{text, {Type: llm.SEThinkingSignature, StopReason: "stop"}}},
		{"redaction_cannot_finish", []llm.StreamEvent{text, {Type: llm.SERedactedThinking, StopReason: "end_turn"}}},
		{"repeated_final_delta", []llm.StreamEvent{text, {Type: llm.SEMessageDelta, StopReason: "stop"}, {Type: llm.SEMessageDelta, StopReason: "stop"}}},
		{"conflicting_finish", []llm.StreamEvent{text, {Type: llm.SEMessageDelta, StopReason: "stop"}, {Type: llm.SEMessageStop, StopReason: "stop_sequence"}}},
		{"extra_text", []llm.StreamEvent{text, end, text}},
		{"second_message", []llm.StreamEvent{begin, text, begin, end}},
		{"second_end", []llm.StreamEvent{text, end, end}},
		{"bad_encoding", []llm.StreamEvent{{Type: llm.SETextDelta, Text: "\xff"}, end}},
		{"inconsistent_tool_fields", []llm.StreamEvent{{Type: llm.SETextDelta, Text: reply, ToolName: "noop"}, end}},
		{"over_single_delta", []llm.StreamEvent{{Type: llm.SETextDelta, Text: strings.Repeat("a", judgeMaxStreamBytes+1)}, end}},
		{"over_many_deltas", []llm.StreamEvent{text, {Type: llm.SETextDelta, Text: strings.Repeat(" ", judgeMaxStreamBytes)}, end}},
		{"hidden_volume", []llm.StreamEvent{{Type: llm.SEThinkingDelta, Text: strings.Repeat("a", judgeMaxStreamBytes)}, text, end}},
		{"over_event_limit", func() []llm.StreamEvent {
			events := make([]llm.StreamEvent, judgeMaxStreamEvents)
			for i := range events {
				events[i].Type = llm.SEMessageDelta
			}
			return append(events, text, end)
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &scriptedLLMProvider{events: tc.events}
			got, err := streamCollectText(t.Context(), p, "", "", 100)
			if err == nil || got != "" || p.calls != 1 {
				t.Fatal("invalid stream yielded a usable prefix")
			}
		})
	}
	for _, reason := range []string{"max_tokens", "length", "refusal", "tool_use", "content_filter", "unknown"} {
		t.Run(reason, func(t *testing.T) {
			p := &scriptedLLMProvider{events: []llm.StreamEvent{text, {Type: llm.SEMessageDelta, StopReason: reason}, end}}
			if got, err := streamCollectText(t.Context(), p, "", "", 100); err == nil || got != "" {
				t.Fatal("accepted unsuccessful stop reason")
			}
		})
	}
	for _, kind := range []llm.StreamEventType{llm.SEToolUseStart, llm.SEToolInputJSON, llm.SEToolUseSignature, "unrecognized"} {
		t.Run(string(kind), func(t *testing.T) {
			p := &scriptedLLMProvider{events: []llm.StreamEvent{text, {Type: kind}, end}}
			if got, err := streamCollectText(t.Context(), p, "", "", 100); err == nil || got != "" {
				t.Fatal("accepted non-text reply")
			}
		})
	}
}

func TestJudgeStreamAcceptsProviderEndMarkers(t *testing.T) {
	for _, events := range [][]llm.StreamEvent{
		{{Type: llm.SEMessageStart}, {Type: llm.SETextDelta, Text: "a"}, {Type: llm.SETextDelta, Text: "b"}, {Type: llm.SEMessageDelta, StopReason: "end_turn"}, {Type: llm.SEMessageStop}},
		{{Type: llm.SETextDelta, Text: "ab"}, {Type: llm.SEMessageDelta, StopReason: "stop"}},
		{{Type: llm.SETextDelta, Text: "ab"}, {Type: llm.SEMessageDelta, StopReason: "stop_sequence"}},
		{{Type: llm.SETextDelta, Text: "ab"}, {Type: llm.SEMessageStop, StopReason: "end_turn"}},
		{{Type: llm.SEThinkingDelta, Text: "hidden"}, {Type: llm.SETextDelta, Text: "ab"}, {Type: llm.SEMessageStop}},
	} {
		p := &scriptedLLMProvider{events: events}
		if got, err := streamCollectText(t.Context(), p, "", "", 100); err != nil || got != "ab" {
			t.Fatalf("valid provider not accepted: %q (%v)", got, err)
		}
	}
	p := &scriptedLLMProvider{events: []llm.StreamEvent{{Type: llm.SETextDelta, Text: strings.Repeat("x", judgeMaxStreamBytes)}, {Type: llm.SEMessageStop}}}
	if got, err := streamCollectText(t.Context(), p, "", "", 100); err != nil || len(got) != judgeMaxStreamBytes {
		t.Fatal("rejected stream exactly at byte budget")
	}
}

type judgeCancelProvider struct {
	scriptedLLMProvider
	ctx   context.Context
	after func()
}

func (p *judgeCancelProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.ctx = ctx
	return func(yield func(llm.StreamEvent, error) bool) {
		p.scriptedLLMProvider.Stream(ctx, req)(yield)
		if p.after != nil {
			p.after()
		}
	}
}

func TestJudgeStreamCancellationAndFailureIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := &judgeCancelProvider{}
	if got, err := streamCollectText(ctx, p, "", "", 100); !errors.Is(err, context.Canceled) || p.calls != 0 || got != "" {
		t.Fatal("called provider after cancellation")
	}
	p.events = []llm.StreamEvent{{Type: llm.SETextDelta, Text: "complete"}, {Type: llm.SEMessageStop}}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	p.after = cancel
	if got, err := streamCollectText(ctx, p, "", "", 100); !errors.Is(err, context.Canceled) || got != "" {
		t.Fatal("returned late completion to canceled operation")
	}
	p.after = nil
	p.err = errors.New("upstream fixture-only message")
	got, err := streamCollectText(t.Context(), p, "", "", 100)
	if got != "" || !errors.Is(err, p.err) || strings.Contains(err.Error(), "fixture-only") {
		t.Fatal("partial provider result or upstream error leaked into a review")
	}
	p.err = nil
	p.events = []llm.StreamEvent{{Type: llm.SEToolUseStart}}
	if _, err := streamCollectText(t.Context(), p, "", "", 100); err == nil || !errors.Is(p.ctx.Err(), context.Canceled) {
		t.Fatal("abandoned provider stream still active")
	}
}
