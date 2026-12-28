package orch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

func TestCompactionSummaryKeepsAlternationAndToolChains(t *testing.T) {
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		return textMsg("SUMMARY_TEXT with EXACT_TOKEN_ABC123 and payload %27%20OR%201=1"), llm.StopEndTurn, nil
	}}
	sess, err := session.Create("s", "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "OBJECTIVE"), 1)
	// Build 5 turns of user -> assistant(tool_call) -> tool_result -> assistant(text) + user follow-ups
	turn := 1
	for i := 0; i < 8; i++ {
		turn++
		id := string(rune('a' + i))
		_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "next direction "+id), turn)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.TextBlock("running"), llm.ToolCallBlock("c"+id, "bash", `{"command":"ls"}`),
		}}, nil, turn, 1)
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "c" + id, Content: "output " + strings.Repeat("y", 120) + " " + id}), turn, 1)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("got output " + id)}}, nil, turn, 2)
	}
	compact := BuildSecurityCompactor(prov, "m", 360)
	ok, err := compact(context.Background(), sess, "m")
	if err != nil || !ok {
		t.Fatalf("compaction did not run: ok=%v err=%v", ok, err)
	}
	msgs := sess.DeriveMessages()
	hasSummary := false
	for i, m := range msgs {
		if strings.Contains(m.Text(), "SUMMARY_TEXT with EXACT_TOKEN_ABC123") {
			hasSummary = true
			if m.Role != llm.RoleUser {
				t.Fatalf("summary role is %s, expected user", m.Role)
			}
			if i == 0 || msgs[i-1].Role != llm.RoleAssistant {
				t.Fatalf("summary predecessor role = %s (want assistant)", msgs[i-1].Role)
			}
			if i+1 >= len(msgs) || msgs[i+1].Role != llm.RoleAssistant {
				t.Fatalf("summary successor role = %s (want assistant)", roleAt(msgs, i+1))
			}
		}
	}
	if !hasSummary {
		t.Fatal("DeriveMessages did not include the compaction summary")
	}
	// Verify no orphan tool results/calls: every tool result ID has a matching preceding tool call on surface.
	answered := map[string]bool{}
	called := map[string]bool{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolCall {
				called[b.ID] = true
			}
			if b.Type == llm.BlockToolResult {
				if !called[b.ToolCallID] {
					t.Fatalf("orphan tool result %s without preceding tool call", b.ToolCallID)
				}
				answered[b.ToolCallID] = true
			}
		}
		if m.Role == llm.RoleUser {
			// A user message must not follow an assistant with unfulfilled tool calls (checked above by IDs)
		}
	}
	for id := range called {
		if !answered[id] {
			t.Fatalf("unanswered tool call %s remains after compaction", id)
		}
	}
	_ = json.Marshal
}

func roleAt(m []llm.Message, i int) llm.Role {
	if i < 0 || i >= len(m) {
		return "out-of-range"
	}
	return m[i].Role
}
