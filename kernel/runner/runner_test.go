package runner_test

import (
	"context"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/preset"
	"github.com/telagod/safeguard/kernel/runner"
)

type fakeProvider struct {
	calls int32
	fn    func(call int, req llm.Request) (llm.Message, llm.StopReason)
}

func (f *fakeProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := int(atomic.AddInt32(&f.calls, 1))
		msg, reason := f.fn(n, req)
		for _, b := range msg.Content {
			if b.Type == llm.BlockText && b.Text != "" {
				yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: b.Text}, nil)
			}
			if b.Type == llm.BlockToolCall {
				yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: b.ID, Name: b.Name}, nil)
				yield(llm.StreamEvent{Kind: llm.EventToolCallDelta, Text: b.ArgumentsJSON}, nil)
			}
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: reason, Message: msg}, nil)
	}
}

func TestRunnerContinuesAfterPrematureStopUntilDone(t *testing.T) {
	// Round 1: model calls bash once then stops without DONE -> runner must push verify.
	// Round 2: model claims DONE without running tools -> allowed because totalToolCalls>0? Here also run bash then DONE.
	prov := &fakeProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason) {
		switch call {
		case 1:
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("b1", "bash", `{"command":"echo step1"}`),
			}}, llm.StopToolUse
		case 2:
			// Stops after bash without DONE marker -> premature stop.
			return llm.NewTextMessage(llm.RoleAssistant, "我已经检查了，看起来没问题。"), llm.StopEndTurn
		case 3:
			// After verify prompt, verify via tool then DONE.
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("b2", "bash", `{"command":"echo proven-ok"}`),
			}}, llm.StopToolUse
		default:
			return llm.NewTextMessage(llm.RoleAssistant, "验证通过，输出为 proven-ok。\nDONE: 目标已验证可访问"), llm.StopEndTurn
		}
	}}

	r := runner.New(runner.Config{MaxRounds: 10, MaxDuration: 20 * time.Second}, preset.BuildDeps{
		Provider: prov, Model: "m", CWD: t.TempDir(),
	})
	var final *runner.Result
	var sawVerify bool
	for item, err := range r.Run(context.Background(), "验证 example.test 可达") {
		if err != nil {
			t.Fatal(err)
		}
		if item.Status != nil && item.Status.Kind == "verify" {
			sawVerify = true
		}
		if item.Result != nil {
			final = item.Result
		}
	}
	if !sawVerify {
		t.Fatal("expected a verify continuation after premature stop without DONE")
	}
	if final == nil || !final.Done || final.Rounds != 2 {
		t.Fatalf("unexpected result: %+v", final)
	}
	if !strings.Contains(final.Summary, "proven-ok") {
		t.Fatalf("summary lost result text: %q", final.Summary)
	}
}

func TestRunnerStopsAfterIdleLimitWithoutTools(t *testing.T) {
	prov := &fakeProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason) {
		return llm.NewTextMessage(llm.RoleAssistant, "我会先分析目标，然后再开始。"), llm.StopEndTurn
	}}
	r := runner.New(runner.Config{MaxRounds: 10, IdlePromptLimit: 2, MaxDuration: 10 * time.Second}, preset.BuildDeps{
		Provider: prov, Model: "m", CWD: t.TempDir(),
	})
	var final *runner.Result
	for item, err := range r.Run(context.Background(), "做点事") {
		if err != nil {
			t.Fatal(err)
		}
		if item.Result != nil {
			final = item.Result
		}
	}
	if final == nil || final.Done || final.StopReason != "idle_without_action" || final.Rounds != 2 {
		t.Fatalf("expected stop after 2 idle rounds, got %+v", final)
	}
}

func TestRunnerInjectsRepeatCommandHint(t *testing.T) {
	prov := &fakeProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason) {
		if call%2 == 1 {
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("c", "bash", `{"command":"true"}`),
			}}, llm.StopToolUse
		}
		if call >= 7 {
			return llm.NewTextMessage(llm.RoleAssistant, "好。\nDONE: 完成"), llm.StopEndTurn
		}
		return llm.NewTextMessage(llm.RoleAssistant, "继续"), llm.StopEndTurn
	}}
	r := runner.New(runner.Config{MaxRounds: 6, RepeatCommandLimit: 3, MaxDuration: 20 * time.Second}, preset.BuildDeps{
		Provider: prov, Model: "m", CWD: t.TempDir(),
	})
	sawHint := false
	for item, err := range r.Run(context.Background(), "跑命令") {
		if err != nil {
			t.Fatal(err)
		}
		if item.Agent != nil && string(item.Agent.Kind) == "tool/result" && strings.Contains(item.Agent.Result.Content, "<hint>Same command repeated") {
			sawHint = true
		}
	}
	if !sawHint {
		t.Fatal("expected repeat-command hint in bash tool result")
	}
}
