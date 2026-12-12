package agent

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/db"
)

type systemCaptureProvider struct {
	mu      sync.Mutex
	systems []string
	rawSegs [][]string
}

func (p *systemCaptureProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.mu.Lock()
	p.systems = append(p.systems, strings.Join(req.System, "\n---\n"))
	p.rawSegs = append(p.rawSegs, append([]string(nil), req.System...))
	p.mu.Unlock()
	return func(yield func(llm.StreamEvent, error) bool) {
		if yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "ok"}, nil) {
			yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
		}
	}
}

func (p *systemCaptureProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func TestChatSystemAppendixAndFindingChatWorkspace(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tasks", "findingchat-2105")
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "findingchat-2105", TaskDir: dir})
	ctx = WithChatSystemAppendix(ctx, "[Linked Finding Context]\nfinding_id=42\nprovider=openai")

	p := &systemCaptureProvider{}
	c := NewChatAgent(p, "test-model", root, nil, 100000)
	if _, err := c.Chat(ctx, "pentest", "conv-2105", "Explain impact", 1, 0, false, nil); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(p.systems) != 1 || !strings.Contains(p.systems[0], "[Linked Finding Context]") || !strings.Contains(p.systems[0], "provider=openai") {
		t.Fatalf("expected system appendix injected into Chat prompt, got %v", p.systems)
	}
	// Prefix cache invariant: dynamic finding appendix sits after DynamicBoundary
	// in its own tail segment rather than busting System[0] prefix caching.
	if len(p.rawSegs) != 1 || len(p.rawSegs[0]) < 2 || strings.Contains(p.rawSegs[0][0], "[Linked Finding Context]") {
		t.Fatalf("expected appendix separated out of static system[0] prefix segment, got %#v", p.rawSegs)
	}
	if !strings.Contains(p.systems[0], "**Sandbox paths**") {
		t.Fatalf("expected sandbox paths notice for findingchat workspace, got %q", p.systems[0])
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("expected workspace %s created: %v", dir, err)
	}
}

func TestChatRejectsMismatchedFindingChatWorkspace(t *testing.T) {
	for _, tc := range []struct{ name, agent, session, task, dir string }{
		{"another_conversation", "pentest", "conv-2105", "findingchat-2106", "tasks/findingchat-2106"},
		{"another_directory", "pentest", "conv-2105", "findingchat-2105", "tasks/findingchat-2106"},
		{"outside_tasks", "pentest", "conv-2105", "findingchat-2105", "findingchat-2105"},
		{"orchestration_auto", "auto", "conv-2105", "findingchat-2105", "tasks/findingchat-2105"},
		{"retester_agent", db.FindingRetestAgentKey, "conv-2105", "findingchat-2105", "tasks/findingchat-2105"},
		{"loot_verifier_agent", db.LootVerifierAgentKey, "conv-2105", "findingchat-2105", "tasks/findingchat-2105"},
		{"wrong_prefix", "pentest", "other-2105", "findingchat-2105", "tasks/findingchat-2105"},
		{"zero_id", "pentest", "conv-0", "findingchat-0", "tasks/findingchat-0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			p := &systemCaptureProvider{}
			c := NewChatAgent(p, "test-model", root, nil, 100000)
			ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: tc.task, TaskDir: filepath.Join(root, tc.dir)})
			if _, err := c.Chat(ctx, tc.agent, tc.session, "hello", 1, 0, false, nil); err == nil {
				t.Fatal("accepted mismatched findingchat workspace")
			}
			if len(p.systems) != 0 {
				t.Fatal("provider called before rejecting mismatched workspace")
			}
		})
	}
}
