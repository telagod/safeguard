package agents

import (
	"context"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

func TestPreemptBackgroundTurnSignalsCancelOnlyWhenActive(t *testing.T) {
	rt := &BotRuntime{botID: "b1"}
	if rt.preemptBackgroundTurn() {
		t.Fatal("no background turn active: preempt must be a no-op")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.setBackgroundTurn(cancel, []int64{11, 22})
	if !rt.preemptBackgroundTurn() {
		t.Fatal("expected preemption of active background turn")
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("expected background turn context to be canceled")
	}
	pre, ids := rt.takeBackgroundOutcome()
	if !pre || len(ids) != 2 || ids[0] != 11 {
		t.Fatalf("unexpected background outcome: pre=%v ids=%v", pre, ids)
	}
	if rt.preemptBackgroundTurn() {
		t.Fatal("background turn already cleared: preempt must be false")
	}
}

func TestCloseInterruptedToolPairsRepairsOrphanToolUses(t *testing.T) {
	sess, err := session.Create("t1", "/tmp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "start"), 1)
	// Assistant emitted 2 tool calls; only 1 got a result before cancellation.
	a := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		{Type: llm.BlockToolCall, ID: "tc-1", Name: "bash"},
		{Type: llm.BlockToolCall, ID: "tc-2", Name: "bash"},
	}}
	_, _ = sess.AppendAssistantMessage(a, nil, 1, 1)
	_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "tc-1", Content: "ok"}), 1, 1)

	n := closeInterruptedToolPairs(sess, "preempted")
	if n != 1 {
		t.Fatalf("expected 1 orphan tool pair repaired, got %d", n)
	}
	// Idempotent on a second pass.
	if n2 := closeInterruptedToolPairs(sess, "preempted"); n2 != 0 {
		t.Fatalf("second pass must be idempotent, repaired %d", n2)
	}
	// DeriveMessages must alternate cleanly: every tool_call ID has a matching tool_result.
	answered := map[string]bool{}
	for _, m := range sess.DeriveMessages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				answered[b.ToolCallID] = true
			}
		}
	}
	if !answered["tc-1"] || !answered["tc-2"] {
		t.Fatalf("expected both tool calls answered, got %v", answered)
	}
}
