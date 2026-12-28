package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/store"
)

type scriptedLLM struct {
	mu      sync.Mutex
	steps   []func(req llm.Request) (string, string, string) // returns (toolName, argsJSON, text)
	calls   int
	purpose []string
}

func (s *scriptedLLM) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	s.mu.Lock()
	idx := s.calls
	s.calls++
	s.purpose = append(s.purpose, llm.PurposeFrom(ctx))
	var tool, args, txt string
	if len(s.steps) > 0 {
		fn := s.steps[0]
		s.steps = s.steps[1:]
		tool, args, txt = fn(req)
	} else {
		txt = "收到，我会跟进处理。"
	}
	s.mu.Unlock()
	return func(yield func(llm.StreamEvent, error) bool) {
		if tool != "" {
			id := "tc-" + tool + "-" + itoaSmall(idx)
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock(id, tool, args)}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: id, Name: tool}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
			return
		}
		if txt == "" {
			txt = "已完成本轮处理。"
		}
		msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock(txt)}}
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: txt}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
	}
}

func itoaSmall(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func toolOnce(name, args string) func(llm.Request) (string, string, string) {
	return func(llm.Request) (string, string, string) { return name, args, "" }
}

func textReply(txt string) func(llm.Request) (string, string, string) {
	return func(llm.Request) (string, string, string) { return "", "", txt }
}

func testSetup(t *testing.T, chatLLM, supLLM *scriptedLLM) (*Service, *manager.Manager, *store.Store, context.CancelFunc) {
	t.Helper()
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set NEXT_TEST_PG_DSN to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// Isolate per-test in a fresh schema so parallel runs don't collide.
	schema := "agent_test_" + fmt.Sprintf("%x", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(ctx, `SET search_path TO `+schema+`, public`)
	// Apply SET on a dedicated DSN so every new pool connection uses it.
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool2, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool2.Close()
		_, _ = pool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		pool.Close()
	})
	pool = pool2
	st := store.New(pool)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	box, err := models.NewSecretBox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mm := models.NewManager(st, box)
	mc, err := mm.Create(ctx, models.Input{
		Name: "fake-profile", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "fake-model", APIKey: "sk-test-1234567890", IsDefault: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sms := settings.NewManager(st, box)
	mgr, err := manager.New(manager.Config{
		DataDir: t.TempDir(), Settings: sms, DisableScheduler: true, MaxConcurrent: 2,
		InjectLLM: func(cfg *models.Config) (llm.Provider, string, error) { return &scriptedLLM{}, cfg.Model, nil },
	}, st, mm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)

	svc := NewService(Config{
		DataDir: t.TempDir(),
		InjectProvider: func(ctx context.Context, role string) (llm.Provider, string, error) {
			if role == "supervisor" {
				return supLLM, mc.Model, nil
			}
			return chatLLM, mc.Model, nil
		},
	}, st, mgr)
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	// Do not run the background supervisor loop in deterministic tests:
	// tests call svc.supervisor.drainOnce(ctx) explicitly after cancelling the auto loop.
	svc.cancel()
	return svc, mgr, st, func() {}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition did not become true within timeout")
}

func TestChatDelegatesAndSupervisorLaunchesWithinBudget(t *testing.T) {
	chatLLM := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		toolOnce("delegate_to_supervisor", `{"instruction":"对 https://example.com 做一次聚焦的 XSS 测试"}`),
		textReply("已转交主管处理，主管会决定具体任务拆分。"),
	}}
	supLLM := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		toolOnce("launch_run", `{"target":"https://example.com","objective":"聚焦测试 XSS","max_tokens":1000000,"reason":"主人通过对话要求"}`),
		textReply("已为你创建 1 个针对 https://example.com 的聚焦测试任务。"),
	}}
	svc, _, st, cleanup := testSetup(t, chatLLM, supLLM)
	defer cleanup()
	ctx := context.Background()

	homeID, err := svc.HomeChatID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	turnID, err := svc.Chat().SendMessage(ctx, homeID, "帮我测一下 example.com 的 XSS")
	if err != nil {
		t.Fatal(err)
	}
	// Chat finishes its turn: chat itself must NOT have created any run.
	waitFor(t, 5*time.Second, func() bool {
		msgs, _ := st.ListChatMessages(ctx, homeID, 0, 50)
		for _, m := range msgs {
			if m.Role == "assistant" && m.Author == "chat" && m.TurnID == turnID {
				return true
			}
		}
		return false
	})
	runs, _ := st.ListRuns(ctx, 10)
	if len(runs) != 0 {
		t.Fatalf("chat agent created runs directly: %d", len(runs))
	}
	// Verify wakeup enqueued for supervisor; run it deterministically.
	svc.supervisor.drainOnce(ctx)

	runs, _ = st.ListRuns(ctx, 10)
	if len(runs) != 1 {
		t.Fatalf("expected 1 run created by supervisor, got %d", len(runs))
	}
	if runs[0].Origin != "supervisor" || runs[0].Target != "https://example.com" {
		t.Fatalf("unexpected run origin/target: %+v", runs[0])
	}
	// Verify audit actor attribution.
	audits, err := st.ListAudit(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	foundSup, foundChat := false, false
	for _, a := range audits {
		if a.Actor == "agent:supervisor" && a.Action == "run.create" {
			foundSup = true
		}
		if a.Actor == "agent:chat" && a.Action == "supervisor.delegate" {
			foundChat = true
		}
	}
	if !foundSup || !foundChat {
		t.Fatalf("missing agent audit attribution: sup=%v chat=%v audits=%+v", foundSup, foundChat, audits)
	}
	// Supervisor summary posted back into the originating chat.
	msgs, _ := st.ListChatMessages(ctx, homeID, 0, 50)
	foundSupMsg := false
	for _, m := range msgs {
		if m.Author == "supervisor" && strings.Contains(m.Text, "example.com") {
			foundSupMsg = true
		}
	}
	if !foundSupMsg {
		t.Fatalf("supervisor summary was not posted into originating chat: %+v", msgs)
	}
}

func TestSupervisorOverBudgetCreatesApprovalAndAnswerIsIdempotent(t *testing.T) {
	chatLLM := &scriptedLLM{}
	supLLM := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		toolOnce("launch_run", `{"target":"https://pub.example.com","objective":"测试公网目标","allow_public_egress":true,"reason":"目标在公网"}`),
		textReply("该目标需要公网出站，已向主人提交审批卡片。"),
	}}
	svc, _, st, cleanup := testSetup(t, chatLLM, supLLM)
	defer cleanup()
	ctx := context.Background()

	if _, err := svc.Supervisor().Instruct(ctx, "admin", "开公网任务", nil); err != nil {
		t.Fatal(err)
	}
	svc.supervisor.drainOnce(ctx)

	runs, _ := st.ListRuns(ctx, 10)
	if len(runs) != 0 {
		t.Fatalf("supervisor bypassed approval gate for allow_public_egress: %d runs", len(runs))
	}
	items, err := st.ListItems(ctx, store.ItemStatusNeedsYou, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 needs_you item, got %v err=%v", items, err)
	}
	// Supervisor cannot self-approve: AnswerItem is only reachable from HTTP/tool with human actor.
	updated, err := svc.AnswerItem(ctx, "admin", itoaSmall(int(items[0].Number)), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != store.ItemStatusDone || updated.Question.Answer == "" {
		t.Fatalf("unexpected answered item: %+v", updated)
	}
	runs, _ = st.ListRuns(ctx, 10)
	if len(runs) != 1 || !runs[0].AllowPublicEgress {
		t.Fatalf("approved action did not launch the requested run: %+v", runs)
	}
	// Re-answering an already-answered item must fail (no duplicate run).
	if _, err := svc.AnswerItem(ctx, "admin", itoaSmall(int(items[0].Number)), "", true); err == nil {
		t.Fatal("second AnswerItem on non-needs_you item must fail")
	}
	runs, _ = st.ListRuns(ctx, 10)
	if len(runs) != 1 {
		t.Fatalf("duplicate run created after repeated approval: %d", len(runs))
	}
}

func TestLaunchDispatchKeyDeduplicatesSameTurnRetries(t *testing.T) {
	supLLM := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		// Two identical launch_run tool calls in one supervisor turn (parallel/retry).
		toolOnce("launch_run", `{"target":"example.org","objective":"test dedupe","max_tokens":1000000,"reason":"dedupe"}`),
		toolOnce("launch_run", `{"target":"example.org","objective":"test dedupe","max_tokens":1000000,"reason":"dedupe"}`),
		textReply("完成"),
	}}
	// Script returns only one tool per model call; simulate model-level retry across two turns by direct tool invocation:
	_ = supLLM
	svc, _, st, cleanup := testSetup(t, &scriptedLLM{}, supLLM)
	defer cleanup()
	ctx := context.Background()

	supLLM.steps = []func(llm.Request) (string, string, string){textReply("ok")}
	svc.supervisor.drainOnce(ctx) // no wakeups -> no-op

	// Two manual executions with the same wakeup + identical args share dispatch key.
	// Use Supervisor tools directly via buildTools and Execute with the same turnMeta ctx.
	tools, err := svc.supervisor.buildTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var launchTool = func() (execFn func(context.Context, json.RawMessage) (string, error)) {
		for _, tl := range tools {
			if tl.Name == "launch_run" {
				return tl.Execute
			}
		}
		t.Fatal("launch_run tool not found")
		return nil
	}()
	cctx := withTurnMeta(ctx, "turn-fixed-1")
	args := json.RawMessage(`{"target":"example.org","objective":"test dedupe","max_tokens":1000000,"reason":"dedupe"}`)
	if _, err := launchTool(cctx, args); err != nil {
		t.Fatal(err)
	}
	if _, err := launchTool(cctx, args); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.ListRuns(ctx, 10)
	if len(runs) != 1 {
		t.Fatalf("dispatch key idempotency failed: got %d runs, want 1", len(runs))
	}
}

func TestFacadeStrictModeAndDirectMode(t *testing.T) {
	svc, _, st, cleanup := testSetup(t, &scriptedLLM{}, &scriptedLLM{})
	defer cleanup()
	ctx := context.Background()
	f := NewFacade(svc)

	in := manager.CreateInput{Target: "https://example.net", MaxTokens: 500000}
	run, err := f.CreateRun(ctx, "admin", in)
	if err != nil || run.Origin != "operator" {
		t.Fatalf("direct operator create failed: run=%v err=%v", run, err)
	}

	_, err = svc.mgr.Settings().Update(ctx, json.RawMessage(`{"agents":{"strict_supervisor_dispatch":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	run2, err := f.CreateRun(ctx, "admin", in)
	var de *DelegatedError
	if run2 != nil || !isDelegatedErr(err, &de) {
		t.Fatalf("expected DelegatedError in strict mode, got run=%v err=%v", run2, err)
	}
	runs, _ := st.ListRuns(ctx, 10)
	if len(runs) != 1 {
		t.Fatalf("strict mode still created run directly: %d", len(runs))
	}
}

func isDelegatedErr(err error, target **DelegatedError) bool {
	for err != nil {
		de, ok := err.(*DelegatedError)
		if ok {
			*target = de
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestWakeupCrashRecoveryRequeuesStaleClaims(t *testing.T) {
	_, _, st, cleanup := testSetup(t, &scriptedLLM{}, &scriptedLLM{})
	defer cleanup()
	ctx := context.Background()
	w := &store.Wakeup{Agent: "supervisor", Kind: "operator_instruction", Payload: json.RawMessage(`{"text":"x"}`)}
	if err := st.EnqueueWakeup(ctx, w); err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimDueWakeups(ctx, "supervisor", 5)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim failed: %v", err)
	}
	// Freshly claimed rows are not requeued (maxAge 2 minutes).
	if n, _ := st.RequeueStaleWakeups(ctx, 2*time.Minute); n != 0 {
		t.Fatalf("fresh claim was wrongly requeued: %d", n)
	}
	// Simulate crashed worker claimed 10 minutes ago.
	if _, err := st.Exec(ctx, `UPDATE v2_wakeups SET claimed_at = now() - interval '10 minutes' WHERE id=$1`, w.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := st.RequeueStaleWakeups(ctx, 2*time.Minute); err != nil || n != 1 {
		t.Fatalf("stale claim not requeued: n=%d err=%v", n, err)
	}
	again, err := st.ClaimDueWakeups(ctx, "supervisor", 5)
	if err != nil || len(again) != 1 || again[0].ID != w.ID {
		t.Fatalf("requeued wakeup not claimable: %+v err=%v", again, err)
	}
}
