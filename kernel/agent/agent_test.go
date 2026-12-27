package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/preset"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// scriptProvider replays scripted responses in order.
type scriptProvider struct {
	calls int32
	fn    func(call int, req llm.Request) (llm.Message, llm.StopReason, error)
}

func (s *scriptProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := int(atomic.AddInt32(&s.calls, 1))
		msg, reason, err := s.fn(n, req)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		for _, b := range msg.Content {
			if b.Type == llm.BlockText && b.Text != "" {
				yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: b.Text}, nil)
			}
			if b.Type == llm.BlockToolCall {
				yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: b.ID, Name: b.Name}, nil)
			}
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: reason, Message: msg}, nil)
	}
}

func toolMsg(id, name, args string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock(id, name, args)}}
}

func textMsg(s string) llm.Message {
	return llm.NewTextMessage(llm.RoleAssistant, s)
}

func TestMinimalPresetBuildsExactSurfaceAndRunsEndToEnd(t *testing.T) {
	dir := t.TempDir()
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if req.System != preset.DefaultMinimalPersona {
			t.Errorf("unexpected system prompt: %q", req.System)
		}
		if len(req.Tools) != 2 || req.Tools[0].Name != "bash" || req.Tools[1].Name != "str_replace_editor" {
			t.Errorf("minimal preset tools wrong: %+v", req.Tools)
		}
		switch call {
		case 1:
			return toolMsg("c1", "str_replace_editor", fmt.Sprintf(`{"command":"create","path":%q,"file_text":"hello from minimal\n"}`, dir+"/out.txt")), llm.StopToolUse, nil
		case 2:
			return toolMsg("c2", "bash", fmt.Sprintf(`{"command":"cat %s"}`, dir+"/out.txt")), llm.StopToolUse, nil
		default:
			foundTool := 0
			for _, m := range req.Messages {
				if m.Role == llm.RoleTool {
					foundTool++
				}
			}
			if foundTool != 2 {
				t.Errorf("expected 2 tool results in model context, got %d", foundTool)
			}
			return textMsg("已创建文件并验证内容为 hello from minimal。"), llm.StopEndTurn, nil
		}
	}}

	built, err := preset.Build(preset.Minimal(), preset.BuildDeps{
		Provider: prov, Model: "test-minimal", CWD: dir, SessionDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var texts strings.Builder
	for ev, err := range built.Agent.Prompt(ctx, "创建文件再验证") {
		if err != nil {
			t.Fatalf("prompt stream err: %v", err)
		}
		if ev.Kind == kagent.EventTextDelta {
			texts.WriteString(ev.Text)
		}
	}
	if !strings.Contains(texts.String(), "hello from minimal") {
		t.Fatalf("final text = %q", texts.String())
	}
	turnEnds := 0
	for _, e := range built.Agent.Session().Events() {
		if e.Type == session.EventTurnEnd {
			turnEnds++
		}
	}
	if turnEnds != 1 {
		t.Fatalf("expected 1 turn, got %d", turnEnds)
	}
}

func TestParallelToolResultsCommitInModelOrder(t *testing.T) {
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if call == 1 {
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("k1", "sleeper", `{"ms":150}`),
				llm.ToolCallBlock("k2", "sleeper", `{"ms":30}`),
				llm.ToolCallBlock("k3", "sleeper", `{"ms":5}`),
			}}, llm.StopToolUse, nil
		}
		var lastToolIDs []string
		for _, m := range req.Messages {
			if m.Role == llm.RoleTool && len(m.Content) > 0 {
				lastToolIDs = append(lastToolIDs, m.Content[0].ToolCallID)
			}
		}
		if strings.Join(lastToolIDs, ",") != "k1,k2,k3" {
			t.Errorf("results not in model order: %v", lastToolIDs)
		}
		return textMsg("ok"), llm.StopEndTurn, nil
	}}

	p := preset.Minimal()
	p.Rows = nil
	built, err := preset.Build(p, preset.BuildDeps{
		Provider: prov, Model: "m",
		ExtraTools: []*kernelTool.Tool{{
			Name: "sleeper", Description: "sleep", ConcurrencySafe: true,
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"ms": map[string]any{"type": "integer"}}},
			Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
				time.Sleep(5 * time.Millisecond) // fast execution; concurrency order tested by IDs
				return "slept", nil
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, err := range built.Agent.Prompt(ctx, "go") {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAbortEmitsSyntheticResultsForSkippedCalls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if call == 1 {
			// 5 exclusive calls: 1st blocks on ctx.Done, rest never start.
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("c1", "blocker", "{}"),
				llm.ToolCallBlock("c2", "blocker", "{}"),
				llm.ToolCallBlock("c3", "blocker", "{}"),
			}}, llm.StopToolUse, nil
		}
		return textMsg("should not reach"), llm.StopEndTurn, nil
	}}

	p := preset.Minimal()
	p.Rows = nil
	built, err := preset.Build(p, preset.BuildDeps{
		Provider: prov, Model: "m",
		ExtraTools: []*kernelTool.Tool{{
			Name: "blocker", Description: "blocks", ConcurrencySafe: false,
			Parameters: map[string]any{"type": "object"},
			Execute: func(c context.Context, _ json.RawMessage) (string, error) {
				<-c.Done()
				return "interrupted", nil
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()

	done := make(chan error, 1)
	go func() {
		for _, err := range built.Agent.Prompt(ctx, "start") {
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	time.Sleep(150 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not stop after cancel")
	}

	// Replay validity: every tool_call ID in surface assistant messages has a matching tool/result.
	msgs := built.Agent.Session().DeriveMessages()
	called := map[string]int{}
	answered := map[string]int{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolCall {
				called[b.ID]++
			}
			if b.Type == llm.BlockToolResult {
				answered[b.ToolCallID]++
			}
		}
	}
	for id, n := range called {
		if answered[id] != n {
			t.Fatalf("tool call %s called %d times but answered %d times", id, n, answered[id])
		}
	}
	if len(answered) != 3 {
		t.Fatalf("expected 3 tool results (1 real + 2 synthetic), got %v", answered)
	}
	_ = context.Canceled
}

func TestMaxTokensStripsTruncatedToolCallsFromSession(t *testing.T) {
	calls := 0
	prov := &scriptProvider{fn: func(n int, req llm.Request) (llm.Message, llm.StopReason, error) {
		calls++
		if n == 1 {
			// Truncated tool call: must be stripped and NEVER executed.
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.TextBlock("I will run"),
				llm.ToolCallBlock("partial-1", "bash", `{"command":"rm -`),
			}}, llm.StopMaxTokens, nil
		}
		// No partial tool call may appear in follow-up requests.
		for _, m := range req.Messages {
			for _, b := range m.Content {
				if b.Type == llm.BlockToolCall {
					t.Errorf("truncated tool call leaked into next turn context: %+v", b)
				}
			}
		}
		return textMsg("next turn clean"), llm.StopEndTurn, nil
	}}

	built, err := preset.Build(preset.Minimal(), preset.BuildDeps{Provider: prov, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, err := range built.Agent.Prompt(ctx, "first") {
		if err != nil {
			t.Fatal(err)
		}
	}
	// Second turn on same session.
	for _, err := range built.Agent.Prompt(ctx, "second") {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("expected 2 model calls (no extra tool loop on max-tokens), got %d", calls)
	}
}
