package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
)

// --- Phase 2: stale item patrol ---

func TestPatrolWakesOwnerOfStaleItem(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A goal item owned by the chief bot that has not changed for 3 hours.
	it := &store.Item{
		ID:     "itm_stale_1",
		Title:  "确认目标 T 的管理后台",
		Status: store.ItemStatusInProgress,
		Kind:   "goal",
		Origin: "operator",
		BotID:  chief.ID,
	}
	if err := st.CreateItem(ctx, it); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateItem(ctx, it.ID, "", nil, "", nil, "test"); err != nil {
		t.Fatal(err)
	}
	// Force the item's last_activity_at far into the past.
	if _, err := st.Pool().Exec(ctx, `UPDATE v2_items SET last_activity_at = now() - interval '3 hours' WHERE id=$1`, it.ID); err != nil {
		t.Fatal(err)
	}

	svc.patrolStaleItems(ctx)

	wakes, err := st.ListRecentWakeups(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range wakes {
		if w.Kind == "patrol_tick" && w.Agent == "bot:"+chief.ID && strings.Contains(string(w.Payload), it.ID) {
			found = true
			if !strings.Contains(string(w.Payload), "已 180 分钟无活动") {
				t.Errorf("patrol payload should report idle minutes, got %s", string(w.Payload))
			}
			break
		}
	}
	if !found {
		t.Fatalf("expected a patrol_tick wakeup for the stale item, got %+v", wakes)
	}

	// Second patrol in the same window must not enqueue a duplicate.
	svc.patrolStaleItems(ctx)
	wakes2, _ := st.ListRecentWakeups(ctx, 20)
	patrols := 0
	for _, w := range wakes2 {
		if w.Kind == "patrol_tick" {
			patrols++
		}
	}
	if patrols != 1 {
		t.Fatalf("patrol must dedupe within its window, got %d patrol wakeups", patrols)
	}
}

func TestPatrolSkipsFreshAndNeedsYouItems(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Fresh item: last_activity_at = now, must not be patrolled.
	fresh := &store.Item{ID: "itm_fresh_1", Title: "刚创建", Status: store.ItemStatusInProgress, Kind: "goal", Origin: "operator", BotID: chief.ID}
	if err := st.CreateItem(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	// needs_you item is waiting on the human — patrol must not nag the bot about it.
	waiting := &store.Item{ID: "itm_need_1", Title: "等主人决定", Status: store.ItemStatusNeedsYou, Kind: "goal", Origin: "operator", BotID: chief.ID}
	if err := st.CreateItem(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE v2_items SET last_activity_at = now() - interval '5 hours' WHERE id=$1`, waiting.ID); err != nil {
		t.Fatal(err)
	}

	svc.patrolStaleItems(ctx)

	wakes, _ := st.ListRecentWakeups(ctx, 20)
	for _, w := range wakes {
		if w.Kind == "patrol_tick" {
			t.Fatalf("fresh/needs_you items must not trigger patrol, got %s", string(w.Payload))
		}
	}
}

func TestPatrolBackoffRampsAfterRepeatedWakes(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	it := &store.Item{ID: "itm_backoff_1", Title: "卡住的任务", Status: store.ItemStatusInProgress, Kind: "goal", Origin: "operator", BotID: chief.ID}
	if err := st.CreateItem(ctx, it); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE v2_items SET last_activity_at = now() - interval '3 hours' WHERE id=$1`, it.ID); err != nil {
		t.Fatal(err)
	}
	svc.patrolStaleItems(ctx) // wake #1

	// Simulate a prior patrol wake a few minutes ago: backoff window (60m) is not
	// satisfied yet, so a second patrol on the same stale item must stay quiet.
	if _, err := st.Pool().Exec(ctx, `UPDATE v2_wakeups SET created_at = now() - interval '5 minutes' WHERE kind='patrol_tick'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `DELETE FROM v2_wakeups WHERE kind='patrol_tick'`); err != nil {
		t.Fatal(err)
	}
	// Re-enqueue a wake that looks like it happened 5 minutes ago (still inside backoff).
	if _, err := st.Pool().Exec(ctx, `INSERT INTO v2_wakeups (agent, kind, dedupe_key, payload, status, run_at, created_at)
        VALUES ($1, 'patrol_tick', $2, '{}'::jsonb, 'done', now() - interval '5 minutes', now() - interval '5 minutes')`,
		"bot:"+chief.ID, "patrol:"+it.ID+":1"); err != nil {
		t.Fatal(err)
	}
	svc.patrolStaleItems(ctx)
	var n int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM v2_wakeups WHERE kind='patrol_tick'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("patrol must respect per-item backoff, got %d patrol wakeups", n)
	}
}

// --- Phase 2: cross-bot knowledge retrieval ---

func TestSearchKnowledgeFindsMemoriesFromAnyBot(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMemory(ctx, "bot:other-bot-id", "目标 example.com 的管理后台路径是 /admin，已验证", "run:r1"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMemory(ctx, "bot:"+chief.ID, "主人偏好：优先验证 SSRF 而不是 XSS", "operator"); err != nil {
		t.Fatal(err)
	}

	// Build the read-only tools and call search_knowledge directly.
	var found map[string]any
	for _, tool := range svc.buildReadTools() {
		if tool.Name != "search_knowledge" {
			continue
		}
		args, _ := json.Marshal(map[string]any{"query": "example.com admin", "kind": "memory"})
		out, err := tool.Execute(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		// nonceEnvelope wraps the JSON body between the untrusted_data tags.
		start := strings.Index(out, "\n")
		end := strings.LastIndex(out, "\n</untrusted_data")
		if start < 0 || end < 0 {
			t.Fatalf("unexpected envelope: %s", out)
		}
		body := out[start+1 : end]
		if err := json.Unmarshal([]byte(body), &found); err != nil {
			t.Fatalf("decode result %q: %v", body, err)
		}
	}
	mems, _ := found["memories"].([]any)
	if len(mems) == 0 {
		t.Fatalf("expected the example.com memory from another bot, got %v", found)
	}
	first, _ := mems[0].(map[string]any)
	if !strings.Contains(first["fact"].(string), "example.com") {
		t.Errorf("unexpected memory fact: %v", first)
	}
}

func TestSearchKnowledgeRespectsToggle(t *testing.T) {
	svc, mgr, _ := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Turn the feature off and make sure buildTools removes the tool from the registry.
	patch, _ := json.Marshal(map[string]any{"agents": map[string]any{"knowledge_retrieval": false}})
	if _, err := mgr.Settings().Update(ctx, patch); err != nil {
		t.Fatal(err)
	}
	reg, err := svc.Runtime(chief.ID).buildTools(ctx, chief, "chat-1", "turn-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range reg.Definitions() {
		if d.Name == "search_knowledge" {
			t.Fatal("search_knowledge must not be registered when knowledge_retrieval=false")
		}
	}
}

// --- Phase 2: profile selection from history ---

func TestAutoSelectProfilePicksBestHistoricalProfile(t *testing.T) {
	svc, mgr, st := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Insert a second profile so there is a real choice.
	second, err := mgr.Models().Create(ctx, models.Input{
		Name: "second-profile", Format: "openai", BaseURL: "http://127.0.0.1:2/v1", Model: "other-model", APIKey: "sk-test-abcdef",
	})
	if err != nil {
		t.Fatal(err)
	}
	all, err := mgr.Models().ListFull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 2 {
		t.Fatalf("expected at least 2 model profiles, got %d", len(all))
	}
	// Give the second profile a perfect history for this bot and the default one
	// failing calls, then auto-select must pick the second.
	now := time.Now()
	for i := 0; i < 5; i++ {
		if err := st.InsertLLMUsage(ctx, &store.LLMUsage{
			Purpose: "bot:" + chief.ID, ProfileID: second.ID, ProfileName: second.Name, Model: second.Model,
			Status: "ok", LatencyMS: 800, CreatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertLLMUsage(ctx, &store.LLMUsage{
			Purpose: "bot:" + chief.ID, ProfileID: all[0].ID, ProfileName: all[0].Name, Model: all[0].Model,
			Status: "error", LatencyMS: 30000, CreatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Neither profile is the static default unless one is; force a deterministic setup.
	selPatch, _ := json.Marshal(map[string]any{"agents": map[string]any{"auto_model_select": true}})
	if _, err := mgr.Settings().Update(ctx, selPatch); err != nil {
		t.Fatal(err)
	}
	// The chief bot has no explicit profile binding, so auto-select should apply.
	got := svc.autoSelectProfile(ctx, chief)
	if got != second.ID {
		t.Fatalf("auto-select should pick the healthy profile %d, got %d", second.ID, got)
	}
	if got == 0 {
		t.Fatal("auto-select returned 0 despite sufficient history")
	}
	// The auto-selected profile must head a MULTI-member failover chain, not be a
	// single-profile pin (a pin drops every fallback under bind_fallback=false).
	chain := svc.autoSelectChain(ctx, got)
	if len(chain) < 2 {
		t.Fatalf("auto-select chain = %v, want the best profile plus at least one fallback", chain)
	}
	if chain[0] != got {
		t.Fatalf("auto-select chain head = %d, want the best profile %d", chain[0], got)
	}
	_ = llm.Request{}
}

func TestDescribeWakeupPatrolTick(t *testing.T) {
	svc, _, _ := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"item_id": "itm_1", "item_number": 3, "title": "确认目标 T 的管理后台",
		"idle_minutes": 95, "patrol_wakes": 1, "note": "巡检：#3 已 95 分钟无活动",
	})
	got := svc.Runtime(chief.ID).describeWakeup(ctx, store.Wakeup{Kind: "patrol_tick", Payload: payload})
	if !strings.Contains(got, "滞留目标巡检") || !strings.Contains(got, "#3") || !strings.Contains(got, "95 分钟") {
		t.Fatalf("patrol wakeup description must surface the item and idle time, got %q", got)
	}
}
