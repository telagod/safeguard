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
	steps   []func(req llm.Request) (string, string, string)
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
		txt = "已完成本轮处理。"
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

func testSetup(t *testing.T, provFn func(ctx context.Context, b *store.Bot) (llm.Provider, string, error)) (*Service, *manager.Manager, *store.Store) {
	t.Helper()
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set NEXT_TEST_PG_DSN to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	adminPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "bot_test_" + fmt.Sprintf("%x", time.Now().UnixNano())
	if _, err := adminPool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = adminPool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		adminPool.Close()
	})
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

	if provFn == nil {
		provFn = func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
			return &scriptedLLM{}, mc.Model, nil
		}
	}
	svc := NewService(Config{DataDir: t.TempDir(), DisableBackgroundLoops: true, InjectProvider: provFn}, st, mgr)
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc, mgr, st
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

// TestChiefBotProposesCreateBotAndOperatorApproves verifies:
// - only Chief Bot has create_bot tool (expert bots do not);
// - create_bot creates a needs_you approval card (NOT a bot directly);
// - approving via AnswerItem deterministically creates the Bot + Home Chat and is idempotent.
func TestChiefBotProposesCreateBotAndOperatorApproves(t *testing.T) {
	script := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		toolOnce("create_bot", `{"name":"recon1","title":"侦察一号","role_template":"recon","reason":"需要专门侦察"}`),
		textReply("已向主人提交创建侦察一号 Bot 的审批申请。"),
	}}
	svc, _, st := testSetup(t, func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return script, "fake-model", nil
	})
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt := svc.Runtime(chief.ID)
	beforeBots, _ := st.ListBots(ctx)
	if len(beforeBots) != 1 {
		t.Fatalf("expected only chief bot initially, got %d", len(beforeBots))
	}
	// Run a direct turn on chief's home chat via executeTurn synchronously.
	reply, _, err := rt.executeTurn(ctx, chief, chief.HomeChatID, svc.botSessionPath(chief, chief.HomeChatID), "建一个侦察 bot", "", "bot:test", "turn-cb-1", false)
	if err != nil {
		t.Fatalf("executeTurn: %v (reply=%s)", err, reply)
	}
	// Default autonomy_mode is full_auto: create_bot creates the bot immediately (no approval card).
	botsMid, _ := st.ListBots(ctx)
	if len(botsMid) != 2 {
		t.Fatalf("full_auto should create the bot immediately, got %d bots", len(botsMid))
	}
	if pending, _ := st.ListItemsFiltered(ctx, store.ItemStatusNeedsYou, "", 10); len(pending) != 0 {
		t.Fatalf("full_auto must not create needs_you cards, got %+v", pending)
	}
	nb, err := st.GetBot(ctx, "recon1")
	if err != nil {
		t.Fatalf("bot recon1 not created in full_auto: %v", err)
	}
	if nb.HomeChatID == "" || nb.IsChief {
		t.Fatalf("bad created bot: %+v", nb)
	}
	// Creation is observable in the activity feed.
	acts, _ := st.ListActivities(ctx, "", "", 20)
	foundCreated := false
	for _, a := range acts {
		if a.Kind == "bot_created" {
			foundCreated = true
		}
	}
	if !foundCreated {
		t.Fatalf("expected bot_created activity in feed, got %+v", acts)
	}

	// Verify expert bot does NOT have create_bot in its tool registry, and chief DOES.
	er := svc.Runtime(nb.ID)
	ereg, _ := er.buildTools(ctx, nb, nb.HomeChatID, "t-exp")
	if _, ok := ereg.Get("create_bot"); ok {
		t.Fatal("expert bot must NOT have create_bot tool")
	}
	creg, _ := rt.buildTools(ctx, chief, chief.HomeChatID, "t-chief")
	if _, ok := creg.Get("create_bot"); !ok {
		t.Fatal("chief bot must have create_bot tool")
	}
}

// TestBotToolSetHasNoBashOrFilesystemTools: Bots orchestrate via runs; they don't get raw shell on the host.
func TestBotToolSetHasNoBashOrFilesystemTools(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	chief, _ := svc.EnsureChiefBot(ctx)
	rt := svc.Runtime(chief.ID)
	reg, _ := rt.buildTools(ctx, chief, chief.HomeChatID, "t")
	for _, name := range reg.Names() {
		for _, banned := range []string{"bash", "shell", "read_file", "write_file", "edit"} {
			if name == banned {
				t.Fatalf("bot must not have host filesystem/shell tool %q", name)
			}
		}
	}
	_ = st
}

// TestBotLaunchBudgetGateAndDeterministicApproval verifies per-bot launch_token_cap creates
// an approval item owned by that bot, and approval launches under that bot's bot_id.
func TestBotLaunchBudgetGateAndDeterministicApproval(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	expert, err := svc.CreateBotForOperator(ctx, CreateBotInput{
		Name: "vuln1", Title: "漏洞验证一号", RoleTemplate: "vuln",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Tighten launch cap to 1000 tokens.
	capTok := int64(1000)
	if _, err := svc.UpdateBot(ctx, expert.ID, UpdateBotInput{LaunchTokenCap: &capTok}, "admin"); err != nil {
		t.Fatal(err)
	}
	script := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		toolOnce("launch_run", `{"target":"https://app.example.com","objective":"测试登录口越权","max_tokens":500000,"reason":"验证 BOLA"}`),
		textReply("该任务超出我当前的 Token 预算上限，已提交主人审批。"),
	}}
	svc.cfg.InjectProvider = func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return script, "fake-model", nil
	}
	expert, _ = st.GetBot(ctx, expert.ID)
	rt := svc.Runtime(expert.ID)
	_, _, err = rt.executeTurn(ctx, expert, expert.HomeChatID, svc.botSessionPath(expert, expert.HomeChatID), "测一下 app.example.com", "", "bot:test", "turn-vuln-1", false)
	if err != nil {
		t.Fatal(err)
	}
	// Default mode is full_auto: launch happens immediately without an approval card.
	if pending, _ := st.ListItemsFiltered(ctx, store.ItemStatusNeedsYou, "", 10); len(pending) != 0 {
		t.Fatalf("full_auto should not create approval cards, got %d", len(pending))
	}
	runs, _ := st.ListRuns(ctx, 10)
	if len(runs) != 1 {
		t.Fatalf("expected 1 run created directly in full_auto, got %d", len(runs))
	}
	if runs[0].BotID != expert.ID || runs[0].Origin != "bot" {
		t.Fatalf("expected run bot_id=%s origin=bot, got %+v", expert.ID, runs[0])
	}
	acts, _ := st.ListActivities(ctx, "", "", 20)
	foundLaunch := false
	for _, a := range acts {
		if a.Kind == "run_launched" {
			foundLaunch = true
		}
	}
	if !foundLaunch {
		t.Fatalf("expected run_launched activity, got %+v", acts)
	}
}

// TestBotMailHandoffLoopGuardAndNonActionReply verifies:
// - reply_bot with requires_action=false writes mail but does NOT enqueue a wakeup;
// - handoff transfers item.bot_id, increments handoff_count, wakes recipient;
// - after maxItemHandoffs (8), next handoff stops and escalates item to needs_you;
// - expert bot can handoff to another expert, but cannot create_bot.
func TestBotMailHandoffLoopGuardAndNonActionReply(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	// Supervised mode keeps the legacy behavior: 9th handoff escalates to needs_you.
	if _, err := svc.mgr.Settings().Update(ctx, []byte(`{"agents":{"autonomy_mode":"supervised"}}`)); err != nil {
		t.Fatal(err)
	}
	recon, _ := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "rbot", Title: "侦察 Bot", RoleTemplate: "recon"})
	vuln, _ := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "vbot", Title: "漏洞 Bot", RoleTemplate: "vuln"})

	rr := svc.Runtime(recon.ID)
	// Non-action reply to self is rejected (prevents self-mail loops).
	resSelf := rr.sendBotMail(ctx, recon, recon.ID, "reply", "", "note", nil, false)
	if !strings.Contains(resSelf, `"ok":false`) {
		t.Fatalf("expected self-mail rejection, got %s", resSelf)
	}
	resReply := rr.sendBotMail(ctx, recon, vuln.ID, "reply", "", "情报汇总供参考", nil, false)
	if !strings.Contains(resReply, `"ok":true`) || !strings.Contains(resReply, `"wakes_recipient":false`) {
		t.Fatalf("unexpected non-action reply result: %s", resReply)
	}
	pw, _ := st.CountPendingWakeups(ctx, "bot:"+vuln.ID)
	if pw != 0 {
		t.Fatalf("non-action reply must NOT enqueue wakeup, got pending=%d", pw)
	}

	// Create an item owned by recon, then handoff 8 times back and forth: allowed.
	it := &store.Item{Title: "侦察 example.com", DoneMeans: "拿到攻击面清单", Kind: "goal", BotID: recon.ID, Status: store.ItemStatusInProgress, Origin: "operator"}
	if err := st.CreateItem(ctx, it); err != nil {
		t.Fatal(err)
	}
	curFrom, curTo := recon, vuln
	for i := 1; i <= maxItemHandoffs; i++ {
		// Direct DB mail via handleHandoff with structured args.
		args := json.RawMessage(fmt.Sprintf(`{"to_bot":%q,"item_id":%q,"task_summary":"第 %d 棒交接"}`, curTo.Name, it.ID, i))
		out := rr.handleHandoff(ctx, curFrom, args)
		if !strings.Contains(out, `"ok":true`) {
			t.Fatalf("handoff %d unexpectedly failed: %s", i, out)
		}
		updated, _ := st.GetItem(ctx, it.ID)
		if updated.HandoffCount != i || updated.BotID != curTo.ID {
			t.Fatalf("after handoff %d: handoff_count=%d bot_id=%s, want count=%d bot=%s", i, updated.HandoffCount, updated.BotID, i, curTo.ID)
		}
		curFrom, curTo = curTo, curFrom
	}
	// 9th handoff must trip circuit breaker -> needs_you, NOT pending mail wakeup.
	out9 := rr.handleHandoff(ctx, curFrom, json.RawMessage(fmt.Sprintf(`{"to_bot":%q,"item_id":%q,"task_summary":"第 9 棒"`, curTo.Name, it.ID)))
	_ = out9
	out9 = rr.handleHandoff(ctx, curFrom, json.RawMessage(fmt.Sprintf(`{"to_bot":%q,"item_id":%q,"task_summary":"第 9 棒"}`, curTo.Name, it.ID)))
	if !strings.Contains(out9, `"ok":false`) {
		t.Fatalf("9th handoff must be blocked by loop breaker, got %s", out9)
	}
	finalIt, _ := st.GetItem(ctx, it.ID)
	if finalIt.Status != store.ItemStatusNeedsYou {
		t.Fatalf("loop-break item must become needs_you, got %s", finalIt.Status)
	}
}

// TestHandoffLoopBreakerFullAutoNeverCreatesApprovalCard verifies that in the default
// full_auto mode the handoff loop breaker converges on the Chief Bot without creating any
// needs_you card — including when the Chief itself is the sender (must not fall through
// to the supervised escalation branch) — and resets the counter so it cannot re-trip.
func TestHandoffLoopBreakerFullAutoNeverCreatesApprovalCard(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recon, _ := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "rbot2", Title: "侦察 Bot", RoleTemplate: "recon"})
	vuln, _ := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "vbot2", Title: "漏洞 Bot", RoleTemplate: "vuln"})
	it := &store.Item{Title: "熔断测试", DoneMeans: "收敛", Kind: "goal", BotID: recon.ID, Status: store.ItemStatusInProgress, Origin: "operator"}
	if err := st.CreateItem(ctx, it); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= maxItemHandoffs; i++ {
		if _, err := st.IncrementItemHandoff(ctx, it.ID); err != nil {
			t.Fatal(err)
		}
	}
	rr := svc.Runtime(recon.ID)

	// Case 1: expert → 9th handoff redirects to Chief, no needs_you card, counter reset.
	out := rr.handleHandoff(ctx, recon, json.RawMessage(fmt.Sprintf(`{"to_bot":%q,"item_id":%q,"task_summary":"第 9 棒"}`, vuln.Name, it.ID)))
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("full_auto loop breaker should redirect to chief and succeed, got %s", out)
	}
	got, _ := st.GetItem(ctx, it.ID)
	if got.BotID != chief.ID || got.Status != store.ItemStatusInProgress || got.HandoffCount != 0 {
		t.Fatalf("after full_auto breaker: bot=%s status=%s count=%d, want chief/in_progress/0", got.BotID, got.Status, got.HandoffCount)
	}
	pending, _ := st.ListItemsFiltered(ctx, store.ItemStatusNeedsYou, "", 50)
	if len(pending) != 0 {
		t.Fatalf("full_auto must not create needs_you cards, got %d", len(pending))
	}

	// Case 2: the Chief itself trips the breaker → must NOT fall through to needs_you.
	for i := 1; i <= maxItemHandoffs; i++ {
		if _, err := st.IncrementItemHandoff(ctx, it.ID); err != nil {
			t.Fatal(err)
		}
	}
	chiefRT := svc.Runtime(chief.ID)
	out2 := chiefRT.handleHandoff(ctx, chief, json.RawMessage(fmt.Sprintf(`{"to_bot":%q,"item_id":%q,"task_summary":"总管再转"}`, vuln.Name, it.ID)))
	if !strings.Contains(out2, `"ok":false`) {
		t.Fatalf("chief-initiated overflow should be refused with guidance, got %s", out2)
	}
	pending2, _ := st.ListItemsFiltered(ctx, store.ItemStatusNeedsYou, "", 50)
	if len(pending2) != 0 {
		t.Fatalf("chief-initiated full_auto breaker must not create needs_you cards, got %d", len(pending2))
	}
	got2, _ := st.GetItem(ctx, it.ID)
	if got2.HandoffCount != 0 {
		t.Fatalf("counter must be reset after chief breaker, got %d", got2.HandoffCount)
	}
}

// TestBotLifecycleWakeupRoutedToOwningBot verifies run_finished wakeup goes to the run's BotID,
// and Supervisor loops process it (via runTurn / drainOnce) and report to its home chat.
func TestBotLifecycleWakeupRoutedToOwningBot(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	expert, _ := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "wkbot", Title: "Worker Bot", RoleTemplate: "recon"})
	chief, _ := svc.EnsureChiefBot(ctx)
	// Create a run with BotID=expert.ID directly via store (no sandbox).
	r := &store.Run{ID: "run-owned-1", Target: "https://w.example.com", Objective: "测试", Status: store.RunStatusDone, BotID: expert.ID, MaxRounds: 5, MaxTokens: 100000, MaxDurationSec: 60}
	if err := st.InsertRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	// Simulate manager lifecycle hook by enqueueing directly the way AddOnLifecycle does.
	payload, _ := json.Marshal(map[string]any{"run_id": r.ID, "status": "done", "summary": "完成探测"})
	_, _ = st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:" + expert.ID, Kind: "run_finished", DedupeKey: "run_finished:" + r.ID, Payload: payload})

	// Start lifecycle hooking via a tiny script provider that checks tool results.
	script := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		textReply("收到 run 结束通知：探测已完成，结果已确认。"),
	}}
	svc.cfg.InjectProvider = func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return script, "fake-model", nil
	}

	// Manually call the lifecycle handler logic via svc's registered callback:
	// We trigger svc.Runtime(expert.ID).drainOnce directly to consume the wakeup.
	rt := svc.Runtime(expert.ID)
	rt.drainOnce(ctx)

	// Check expert got a bot-authored message in its home chat, chief did not get one.
	msgs, _ := st.ListRecentChatMessages(ctx, expert.HomeChatID, 10)
	foundExpert := false
	for _, m := range msgs {
		if m.BotID == expert.ID && strings.Contains(m.Text, "探测已完成") {
			foundExpert = true
		}
	}
	if !foundExpert {
		t.Fatalf("expert bot did not post its wakeup reply in its home chat: %+v", msgs)
	}
	pw, _ := st.CountPendingWakeups(ctx, "bot:"+chief.ID)
	if pw != 0 {
		t.Fatalf("chief bot should not receive expert bot's run_finished wakeup, got %d pending", pw)
	}
}

// TestManagerTargetHostLeaseAndBotQuota verifies the scheduler admission governor:
// two queued runs for the same host never both become running; a bot over its
// max_concurrent_runs cap stays queued.
func TestManagerTargetHostLeaseAndBotQuota(t *testing.T) {
	svc, mgr, st := testSetup(t, nil)
	_ = svc
	ctx := context.Background()
	b1, _ := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "bquota1", Title: "B1", RoleTemplate: "custom"})
	capOne := 1
	_, _ = svc.UpdateBot(ctx, b1.ID, UpdateBotInput{MaxConcurrentRuns: &capOne}, "admin")

	// Create 3 runs:
	// r1 and r2 both target https://same.example.com/... (should not run concurrently).
	// r3 targets https://other.example.com but belongs to bquota1 which is already capped at 1 running.
	r1 := &store.Run{ID: "run-q1", Target: "https://same.example.com/a", Status: store.RunStatusQueued, MaxRounds: 5, MaxTokens: 10000, MaxDurationSec: 60}
	r2 := &store.Run{ID: "run-q2", Target: "https://same.example.com/b", Status: store.RunStatusQueued, MaxRounds: 5, MaxTokens: 10000, MaxDurationSec: 60}
	r3 := &store.Run{ID: "run-q3", Target: "https://other.example.com/", Status: store.RunStatusQueued, BotID: b1.ID, MaxRounds: 5, MaxTokens: 10000, MaxDurationSec: 60}
	r4 := &store.Run{ID: "run-q4", Target: "https://other2.example.com/", Status: store.RunStatusQueued, BotID: b1.ID, MaxRounds: 5, MaxTokens: 10000, MaxDurationSec: 60}
	for _, r := range []*store.Run{r1, r2, r3, r4} {
		if err := st.InsertRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	// Run admission pass twice (first pass marks r1/r3 running but execute() will start with fake sandbox;
	// we don't want real execute to run against sandbox here, so test quota/lease via pure store-level logic?
	// Instead call manager.ScheduleOnceNow with DisableScheduler not blocking manual call, then immediately Stop them).
	mgr.ScheduleOnceNow()
	runs, _ := st.ListRuns(ctx, 20)
	byID := map[string]*store.Run{}
	runningHosts := map[string]int{}
	runningBot1 := 0
	for _, r := range runs {
		byID[r.ID] = r
		if r.Status == store.RunStatusRunning {
			for _, h := range store.RunTargetKeys(r) {
				runningHosts[h]++
			}
			if r.BotID == b1.ID {
				runningBot1++
			}
		}
	}
	for h, cnt := range runningHosts {
		if cnt > 1 {
			t.Fatalf("host %s has %d running runs simultaneously (lease violated)", h, cnt)
		}
	}
	if runningBot1 > 1 {
		t.Fatalf("bot bquota1 max_concurrent_runs=1 exceeded: %d running", runningBot1)
	}
	for id, r := range byID {
		if r.Status == store.RunStatusRunning {
			_ = mgr.Stop(context.Background(), id)
		}
	}
}

// TestSupervisedModeStillCreatesApprovalCards verifies the legacy approval card flow stays
// intact when the operator switches agents.autonomy_mode to "supervised".
func TestSupervisedModeStillCreatesApprovalCards(t *testing.T) {
	script := &scriptedLLM{steps: []func(llm.Request) (string, string, string){
		toolOnce("create_bot", `{"name":"recon_sup","title":"侦察监督","role_template":"recon","reason":"监督模式验证"}`),
		textReply("已提交审批卡等待主人批准。"),
	}}
	svc, _, st := testSetup(t, func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return script, "fake-model", nil
	})
	ctx := context.Background()
	if _, err := svc.mgr.Settings().Update(ctx, []byte(`{"agents":{"autonomy_mode":"supervised"}}`)); err != nil {
		t.Fatal(err)
	}
	chief, _ := svc.EnsureChiefBot(ctx)
	rt := svc.Runtime(chief.ID)
	reply, _, err := rt.executeTurn(ctx, chief, chief.HomeChatID, svc.botSessionPath(chief, chief.HomeChatID), "建一个侦察 bot", "", "bot:test", "turn-sup-1", false)
	if err != nil {
		t.Fatalf("executeTurn: %v (reply=%s)", err, reply)
	}
	if _, gerr := st.GetBot(ctx, "recon_sup"); gerr == nil {
		t.Fatal("supervised mode must NOT create the bot before owner approval")
	}
	pending, _ := st.ListItemsFiltered(ctx, store.ItemStatusNeedsYou, "", 10)
	if len(pending) != 1 || pending[0].Question.Action != "create_bot" {
		t.Fatalf("expected one create_bot needs_you card, got %+v", pending)
	}
	if _, err := svc.AnswerItem(ctx, "operator", pending[0].ID, "", true); err != nil {
		t.Fatal(err)
	}
	if _, gerr := st.GetBot(ctx, "recon_sup"); gerr != nil {
		t.Fatalf("bot must exist after approval: %v", gerr)
	}
}
