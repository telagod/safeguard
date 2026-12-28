package orch

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

func TestModelMidStreamFailureSalvageAndContinue(t *testing.T) {
	// Simulate: Turn 1 model starts streaming text "My partial plan: check /api/admin" then stream BREAKS (network error).
	// Outer loop must NOT abort the run; it salvages partial text into session and retries, eventually producing verified DONE.
	// Custom provider that emits partial text then errors on first call
	p := &partialFailProvider{}

	backend, _ := NewBackend(BackendConfig{Local: true})
	work := t.TempDir()
	o, err := New(Config{
		WorkDir: work, Provider: p, Model: "m", Backend: backend, MaxRounds: 6,
		MaxDuration: 30 * time.Second, DisableForks: true,
	}, Brief{Target: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(rep.StopReason, "error:") || rep.StopReason == "cancelled" {
		t.Fatalf("run aborted on transient stream failure instead of recovering: %+v", rep)
	}
}

type partialFailProvider struct {
	inner     llm.Provider
	failCalls int32
	calls     int32
}

func (p *partialFailProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := atomic.AddInt32(&p.calls, 1)
		if n == 1 {
			// Emit partial text and fail mid-stream (not context exceeded, no HTTP 400 code -> recoverable)
			if !yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "My partial plan: check /api/admin"}, nil) {
				return
			}
			yield(llm.StreamEvent{}, errors.New("unexpected EOF: connection reset by peer"))
			return
		}
		// After recovery: run a bash command so totalToolCalls > 0, then DONE
		// Count bash tool results already in req
		toolResults := 0
		for _, m := range req.Messages {
			if m.Role == llm.RoleTool {
				toolResults++
			}
		}
		if toolResults == 0 {
			b, _ := json.Marshal(map[string]string{"command": "echo recovered-ok"})
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("t1", "bash", string(b))}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: "t1", Name: "bash"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
			return
		}
		msg := llm.NewTextMessage(llm.RoleAssistant, "网络已恢复，继续测试完毕。\nDONE: 成功从断流中恢复并完成检查")
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: msg.Text()}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
	}
}
