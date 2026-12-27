package session_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

func TestSurfaceProjectionAndReplace(t *testing.T) {
	s, err := session.Create("t1", "/tmp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, _ = s.Append(session.EventTurnStart, map[string]int{"turn": 1}, session.WithoutSurface(1, 0))
	_, _ = s.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "u1"), 1)
	// Non-surface tool/call trace must NOT appear in DeriveMessages.
	_, _ = s.Append(session.EventToolCall, session.ToolCallData{CallID: "c1", Name: "bash"}, session.WithoutSurface(1, 1))
	_, _ = s.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		llm.ToolCallBlock("c1", "bash", `{}`),
	}}, nil, 1, 1)
	// Empty assistant message (usage-only) skipped in surface.
	_, _ = s.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant}, nil, 1, 1)
	_, _ = s.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "c1", Content: "ok"}), 1, 1)

	msgs := s.DeriveMessages()
	// Expect: user u1, assistant(tool_call), tool(result); empty assistant skipped.
	if len(msgs) != 3 {
		t.Fatalf("expected 3 surface messages, got %d", len(msgs))
	}
	if s.SurfaceNodes() == nil || len(s.SurfaceNodes()) != 4 {
		t.Fatalf("empty assistant should still be a surface node: %v", s.SurfaceNodes())
	}
}

func TestSessionJSONLReopenAndCrashRepair(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	s, err := session.Create("crash-1", "/tmp", path)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "do stuff"), 1)
	_, _ = s.Append(session.EventTurnStart, map[string]int{"turn": 1}, session.WithoutSurface(1, 0))
	_, _ = s.Append(session.EventStepStart, map[string]int{"turn": 1, "step": 1}, session.WithoutSurface(1, 1))
	_, _ = s.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		llm.ToolCallBlock("a", "bash", `{"command":"rm -rf /tmp/x"}`),
		llm.ToolCallBlock("b", "bash", `{"command":"ls"}`),
	}}, nil, 1, 1)
	// Call "a" started but crashed mid-flight; call "b" never started.
	_, _ = s.Append(session.EventToolCall, session.ToolCallData{Turn: 1, Step: 1, CallID: "a", Name: "bash"}, session.WithoutSurface(1, 1))
	_ = s.Sync()
	_ = s.Close()

	// Simulate a torn final line appended after crash.
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = f.WriteString(`{"seq":99,"type":"user/message",`)
	_ = f.Close()

	reopened, err := session.Open(path)
	if err != nil {
		t.Fatalf("open after crash: %v", err)
	}
	defer reopened.Close()

	msgs := reopened.DeriveMessages()
	// Every tool call must have a tool result so the next API request is valid.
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
			t.Fatalf("crash repair left unpaired tool call %s: called=%d answered=%d (msgs=%+v)", id, n, answered[id], msgs)
		}
	}
	if len(called) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(called))
	}

	// Verify turn/end reason = interrupted was recorded in log.
	hasInterrupted := false
	for _, e := range reopened.Events() {
		if e.Type == session.EventTurnEnd && strings.Contains(string(e.Data), "interrupted") {
			hasInterrupted = true
		}
	}
	if !hasInterrupted {
		t.Fatal("missing interrupted turn/end closer")
	}

	// Reopen again: must NOT add duplicate closers (balanced now).
	before := len(reopened.Events())
	reopened2, err := session.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened2.Close()
	if after := len(reopened2.Events()); after != before {
		t.Fatalf("idempotent reopen failed: before=%d after=%d", before, after)
	}
}
