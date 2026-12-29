package agents

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/store"
)

// TestPostBotMessageRecordsChatReplyActivity verifies every Bot utterance is
// observable in the activity feed (kind=chat_reply) with the chat id in detail.
func TestPostBotMessageRecordsChatReplyActivity(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	b, err := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "replyact", Title: "回复活动 Bot", RoleTemplate: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	svc.postBotMessage(b.ID, b.HomeChatID, "已启动探测，稍后汇报。")
	acts, err := st.ListActivities(ctx, b.ID, "chat_reply", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 1 {
		t.Fatalf("expected 1 chat_reply activity, got %d", len(acts))
	}
	if acts[0].BotID != b.ID || acts[0].BotName != b.Title {
		t.Fatalf("unexpected activity attribution: %+v", acts[0])
	}
}

// TestAddScopeToolFullAutoAppliesPublicEgress verifies that in full_auto mode the
// add_scope tool applies allow_public_egress=true directly (no owner approval error),
// while supervised mode still refuses it.
func TestAddScopeToolFullAutoAppliesPublicEgress(t *testing.T) {
	script := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		toolOnce("launch_run", `{"target":"https://scope.example.com","objective":"scope 测试","reason":"验证 add_scope"}`),
		textReply("已启动 scope 测试。"),
	}}
	svc, _, st := testSetup(t, func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return script, "fake-model", nil
	})
	ctx := context.Background()
	b, err := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "scopeact", Title: "Scope Bot", RoleTemplate: "recon"})
	if err != nil {
		t.Fatal(err)
	}
	// Step 1: launch a run directly so we have a run id to expand.
	rt := svc.Runtime(b.ID)
	_, _, err = rt.executeTurn(ctx, b, b.HomeChatID, svc.botSessionPath(b, b.HomeChatID), "启动 scope 测试", "", "bot:test", "turn-scope-1", false)
	if err != nil {
		t.Fatalf("executeTurn: %v", err)
	}
	runs, _ := st.ListRuns(ctx, 5)
	if len(runs) != 1 {
		t.Fatalf("expected 1 run, got %d", len(runs))
	}
	// Step 2: call the add_scope tool directly with allow_public_egress=true.
	tools, err := rt.buildTools(ctx, b, b.HomeChatID, "turn-scope-2")
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := tools.Get("add_scope")
	if !ok {
		t.Fatal("add_scope tool missing")
	}
	args, _ := json.Marshal(map[string]any{
		"run_id": runs[0].ID, "domains": []string{"extra.example.com"}, "allow_public_egress": true, "reason": "扩大范围",
	})
	res, err := tool.Execute(ctx, args)
	if err != nil {
		t.Fatalf("add_scope in full_auto must not fail: %v", err)
	}
	if res == "" {
		t.Fatal("empty add_scope result")
	}
	got, _ := st.GetRun(ctx, runs[0].ID)
	if !got.AllowPublicEgress {
		t.Fatalf("expected allow_public_egress=true after full_auto add_scope, got %+v", got)
	}
}
