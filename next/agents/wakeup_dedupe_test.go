package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/store"
)

func TestWakeupDedupeConcurrentAndAfterDone(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	_ = svc
	ctx := context.Background()

	// 1) 32 concurrent producers with the same non-empty dedupe_key produce exactly 1 row.
	const N = 32
	var createdCount atomic.Int32
	ids := make([]int64, N)
	var wg sync.WaitGroup
	for i := range N {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := &store.Wakeup{Agent: "bot:test-concurrent", Kind: "run_finished", DedupeKey: "run_finished:run-conc-1", Payload: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i))}
			created, err := st.EnqueueWakeup(ctx, w)
			if err != nil {
				t.Errorf("enqueue err: %v", err)
				return
			}
			if created {
				createdCount.Add(1)
			}
			ids[i] = w.ID
		}(i)
	}
	wg.Wait()
	if got := createdCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 concurrent creator, got %d", got)
	}
	var cnt int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM v2_wakeups WHERE agent='bot:test-concurrent' AND dedupe_key='run_finished:run-conc-1'`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("expected 1 row in DB, got %d (err=%v)", cnt, err)
	}

	// 2) Same dedupe_key after completion does NOT re-insert or resurrect.
	claimed, err := st.ClaimDueWakeups(ctx, "bot:test-concurrent", 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim failed: %v len=%d", err, len(claimed))
	}
	if err := st.CompleteWakeup(ctx, claimed[0].ID, false); err != nil {
		t.Fatal(err)
	}
	created, err := st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:test-concurrent", Kind: "run_finished", DedupeKey: "run_finished:run-conc-1"})
	if err != nil || created {
		t.Fatalf("completed dedupe key must not re-insert: created=%v err=%v", created, err)
	}

	// 3) Empty dedupe_key is never deduplicated.
	for i := range 3 {
		_ = i
		ok, err := st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:no-key", Kind: "bot_mail"})
		if err != nil || !ok {
			t.Fatalf("empty dedupe key must insert every time: %v", err)
		}
	}
	_ = svc
}

func TestHeartbeatDedupeWhileClaimedAndAfterGlobalOverflow(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	_ = svc
	ctx := context.Background()
	b := &store.Bot{Name: "hbbot1", Title: "HB Bot", Enabled: true}
	if err := st.CreateBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	// Create an open item for this bot so enqueueBotHeartbeats picks it.
	it := &store.Item{Title: "ongoing", DoneMeans: "done", Status: store.ItemStatusInProgress, BotID: b.ID}
	if err := st.CreateItem(ctx, it); err != nil {
		t.Fatal(err)
	}

	// Enqueue once -> claim it (simulates bot currently thinking).
	svc.enqueueBotHeartbeats(ctx)
	claimed, err := st.ClaimDueWakeups(ctx, "bot:"+b.ID, 10)
	if err != nil || len(claimed) != 1 || claimed[0].Kind != "schedule_tick" {
		t.Fatalf("expected 1 claimed heartbeat, got %d (%v)", len(claimed), err)
	}

	// Push 150 unrelated newer wakeups to overflow ListRecentWakeups(100).
	for range 150 {
		_, _ = st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:other", Kind: "noise"})
	}
	// Call enqueueBotHeartbeats multiple times while claimed AND after completing it.
	svc.enqueueBotHeartbeats(ctx)
	if err := st.CompleteWakeup(ctx, claimed[0].ID, false); err != nil {
		t.Fatal(err)
	}
	svc.enqueueBotHeartbeats(ctx)

	var hbCount int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM v2_wakeups WHERE agent=$1 AND kind='schedule_tick'`, "bot:"+b.ID).Scan(&hbCount); err != nil {
		t.Fatal(err)
	}
	if hbCount != 1 {
		t.Fatalf("expected exactly 1 heartbeat for current bucket even while claimed/completed and after overflow, got %d", hbCount)
	}
}

func TestDrainOnceBudgetExhaustedDefersClaimedWithoutDropping(t *testing.T) {
	var calls atomic.Int32
	svc, _, st := testSetup(t, func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return &scriptedLLM{steps: []func(req llm.Request) (string, string, string){
			func(req llm.Request) (string, string, string) { calls.Add(1); return "", "", "ok" },
			func(req llm.Request) (string, string, string) { calls.Add(1); return "", "", "ok" },
		}}, "m", nil
	})
	ctx := context.Background()

	b := &store.Bot{Name: "budgetbot", Title: "Budget Bot", Enabled: true, DailyTokenBudget: 1000}
	if err := st.CreateBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	// Simulate today's usage exceeding budget via bot's own tag run_id.
	_, err := st.Pool().Exec(ctx, `INSERT INTO v2_llm_usage (run_id, purpose, model, input_tokens, output_tokens) VALUES ($1, $2, 'm', 600, 600)`, "bot:"+b.ID, "bot:"+b.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Enqueue 3 autonomous wakeups (distinct keys).
	for i := range 3 {
		_, _ = st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:" + b.ID, Kind: "schedule_tick", DedupeKey: fmt.Sprintf("k%d", i)})
	}
	rt := svc.Runtime(b.ID)
	rt.drainOnce(ctx)

	// Must have executed zero model calls and deferred all 3 back to pending (not dropped!)
	// with run_at in the future so immediate drains do not spin or lose events.
	if c := calls.Load(); c != 0 {
		t.Fatalf("budget-exhausted bot must not call model, got %d calls", c)
	}
	n, err := st.CountPendingWakeups(ctx, "bot:"+b.ID)
	if err != nil || n != 3 {
		t.Fatalf("budget-deferred wakeups must remain pending (deferred to future), got %d err=%v", n, err)
	}
	var futureCnt int
	_ = st.Pool().QueryRow(ctx, `SELECT count(*) FROM v2_wakeups WHERE agent=$1 AND status='pending' AND run_at > now() + interval '10 minutes' AND attempts = 0`, "bot:"+b.ID).Scan(&futureCnt)
	if futureCnt != 3 {
		t.Fatalf("expected 3 deferred pending rows with run_at > now+10m and attempts=0, got %d", futureCnt)
	}
	// Calling drainOnce immediately again must NOT claim future-scheduled rows (no spin).
	rt.drainOnce(ctx)
	if c := calls.Load(); c != 0 {
		t.Fatalf("deferred future wakeups must not be claimed immediately, got %d model calls", c)
	}
}

func TestHandleGetBotDoesNotTruncateAfterGlobal100Runs(t *testing.T) {
	_, _, st := testSetup(t, nil)
	ctx := context.Background()
	b := &store.Bot{Name: "oldrunsbot", Title: "Old Runs Bot", Enabled: true}
	if err := st.CreateBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	rOld := &store.Run{ID: "run-old-1", Target: "https://old.example.com", Status: store.RunStatusDone, BotID: b.ID}
	if err := st.InsertRun(ctx, rOld); err != nil {
		t.Fatal(err)
	}
	// Insert 120 newer runs belonging to other bots/operators.
	for i := range 120 {
		r := &store.Run{ID: fmt.Sprintf("run-other-%d", i), Target: fmt.Sprintf("https://other-%d.example.com", i), Status: store.RunStatusDone}
		if err := st.InsertRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	myRuns, err := st.ListRunsByBot(ctx, b.ID, 100)
	if err != nil || len(myRuns) != 1 || myRuns[0].ID != rOld.ID {
		t.Fatalf("ListRunsByBot must return bot's run regardless of global 100-run overflow: len=%d err=%v", len(myRuns), err)
	}
}

func TestWakeupMigrationCleansLegacyDuplicates(t *testing.T) {
	_, _, st := testSetup(t, nil)
	ctx := context.Background()
	// Drop ONLY the index inside this test's own schema (never public's index).
	if _, err := st.Pool().Exec(ctx, `DO $x$ BEGIN EXECUTE format('DROP INDEX IF EXISTS %I.v2_wakeups_dedupe_uniq', current_schema()); END $x$`); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		stStatus := "pending"
		if i == 1 {
			stStatus = "done"
		}
		if _, err := st.Pool().Exec(ctx, `INSERT INTO v2_wakeups (agent, kind, dedupe_key, payload, status) VALUES ('bot:dup','run_finished','run_finished:legacy', '{}', $1)`, stStatus); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE v2_wakeups SET status='done', done_at=now(), dedupe_key='' WHERE dedupe_key <> '' AND id NOT IN (SELECT max(id) FROM v2_wakeups WHERE dedupe_key <> '' GROUP BY agent, dedupe_key)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `DO $mig$ BEGIN CREATE UNIQUE INDEX v2_wakeups_dedupe_uniq ON v2_wakeups(agent, dedupe_key) WHERE dedupe_key <> ''; EXCEPTION WHEN duplicate_table THEN NULL; END $mig$`); err != nil {
		t.Fatal(err)
	}
	// Verify the index actually exists in the current schema (not skipped by public's).
	var idxCount int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = 'v2_wakeups_dedupe_uniq'`).Scan(&idxCount); err != nil || idxCount != 1 {
		t.Fatalf("unique index missing in current schema: count=%d err=%v", idxCount, err)
	}
	var total, pending int
	_ = st.Pool().QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status='pending') FROM v2_wakeups WHERE agent='bot:dup'`).Scan(&total, &pending)
	if total != 3 || pending != 1 {
		t.Fatalf("expected 3 rows with 2 auto-closed and 1 pending, got total=%d pending=%d", total, pending)
	}
}

func TestDrainOnceTransientErrorRetriesWithBackoffAndStopsAfter3(t *testing.T) {
	var calls atomic.Int32
	alwaysErr := errors.New("upstream 502 Bad Gateway")
	svc, _, st := testSetup(t, func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return &errProvider{err: alwaysErr, calls: &calls}, "m", nil
	})
	ctx := context.Background()
	b := &store.Bot{Name: "flakybot", Title: "Flaky Bot", Enabled: true}
	if err := st.CreateBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	_, _ = st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:" + b.ID, Kind: "run_finished", DedupeKey: "run_finished:flaky-run-1"})
	rt := svc.Runtime(b.ID)

	// Attempts 1 and 2 fail -> status returns to pending, attempts=1/2, run_at deferred ~2m (NOT failed!).
	for wantAttempt := 1; wantAttempt <= 2; wantAttempt++ {
		_, _ = st.Pool().Exec(ctx, `UPDATE v2_wakeups SET run_at=now() WHERE agent=$1`, "bot:"+b.ID)
		rt.drainOnce(ctx)
		var stStr string
		var att int
		var future bool
		err := st.Pool().QueryRow(ctx, `SELECT status, attempts, run_at > now() + interval '1 minute' FROM v2_wakeups WHERE agent=$1 AND dedupe_key='run_finished:flaky-run-1'`, "bot:"+b.ID).Scan(&stStr, &att, &future)
		if err != nil || stStr != "pending" || att != wantAttempt || !future {
			t.Fatalf("attempt %d: expected pending deferred with attempts=%d, got status=%s att=%d future=%v err=%v", wantAttempt, wantAttempt, stStr, att, future, err)
		}
	}

	// Force run_at to now to test attempt 3 (still retries) and attempt 4 (exhausts at maxAttempts=3).
	_, _ = st.Pool().Exec(ctx, `UPDATE v2_wakeups SET run_at=now() WHERE agent=$1`, "bot:"+b.ID)
	rt.drainOnce(ctx)
	_, _ = st.Pool().Exec(ctx, `UPDATE v2_wakeups SET run_at=now() WHERE agent=$1`, "bot:"+b.ID)
	rt.drainOnce(ctx)

	var finalStatus string
	_ = st.Pool().QueryRow(ctx, `SELECT status FROM v2_wakeups WHERE agent=$1 AND dedupe_key='run_finished:flaky-run-1'`, "bot:"+b.ID).Scan(&finalStatus)
	if finalStatus != "failed" {
		t.Fatalf("expected status=failed after exceeding maxAttempts=3, got %s", finalStatus)
	}
	finalBot, _ := st.GetBot(ctx, b.ID)
	if !strings.Contains(finalBot.LastError, "permanently failed") {
		t.Fatalf("expected bot last_error to mention exhausted wakeups, got %q", finalBot.LastError)
	}
}

type errProvider struct {
	err   error
	calls *atomic.Int32
}

func (p *errProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		p.calls.Add(1)
		yield(llm.StreamEvent{}, p.err)
	}
}

func TestDrainOnceTransientErrorRecoversAfterRetry(t *testing.T) {
	var calls atomic.Int32
	svc, _, st := testSetup(t, func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return &failThenSucceedProvider{failTimes: 2, calls: &calls}, "m", nil
	})
	ctx := context.Background()
	b := &store.Bot{Name: "recovbot", Title: "Recovery Bot", Enabled: true}
	if err := st.CreateBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	_, _ = st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:" + b.ID, Kind: "run_finished", DedupeKey: "run_finished:recov-run-1"})
	rt := svc.Runtime(b.ID)

	for attempt := 1; attempt <= 2; attempt++ {
		rt.drainOnce(ctx)
		var stStr string
		var att int
		if err := st.Pool().QueryRow(ctx, `SELECT status, attempts FROM v2_wakeups WHERE agent=$1 AND dedupe_key='run_finished:recov-run-1'`, "bot:"+b.ID).Scan(&stStr, &att); err != nil || stStr != "pending" || att != attempt {
			t.Fatalf("attempt %d: want pending attempts=%d, got %s/%d err=%v", attempt, attempt, stStr, att, err)
		}
		_, _ = st.Pool().Exec(ctx, `UPDATE v2_wakeups SET run_at=now() WHERE agent=$1`, "bot:"+b.ID)
	}
	// 3rd call succeeds -> wakeup marked done, attempts=2, bot last_error cleared.
	rt.drainOnce(ctx)
	var finalSt string
	var finalAtt int
	if err := st.Pool().QueryRow(ctx, `SELECT status, attempts FROM v2_wakeups WHERE agent=$1 AND dedupe_key='run_finished:recov-run-1'`, "bot:"+b.ID).Scan(&finalSt, &finalAtt); err != nil || finalSt != "done" || finalAtt != 2 {
		t.Fatalf("want done attempts=2 after recovery, got %s/%d err=%v", finalSt, finalAtt, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected exactly 3 model calls (2 fail + 1 success), got %d", calls.Load())
	}
	finalBot, _ := st.GetBot(ctx, b.ID)
	if finalBot.LastError != "" {
		t.Fatalf("expected last_error cleared after successful retry, got %q", finalBot.LastError)
	}
}

type failThenSucceedProvider struct {
	failTimes int
	calls     *atomic.Int32
}

func (p *failThenSucceedProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := int(p.calls.Add(1))
		if n <= p.failTimes {
			yield(llm.StreamEvent{}, errors.New("gateway timeout 504"))
			return
		}
		msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("已恢复并处理完成")}}
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "已恢复并处理完成"}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
	}
}

func TestLooksLikeNoopReportFiltersIdleChatterButKeepsRealResults(t *testing.T) {
	if !looksLikeNoopReport("NO_REPLY") || !looksLikeNoopReport("本轮不打扰主人，无需进一步动作；等你分配下一个目标。") {
		t.Fatal("idle reports with explicit no-disturb phrases must be suppressed")
	}
	// Realistic status digest containing "审批"/"needs_you" in negative context + noop ending must be suppressed.
	for _, suppress := range []string{
		"**巡检记录（03:17Z）：无变化，静默待命。**\n- Item #1：阻塞在审批卡 #4\n- 无待审批项（needs_you 为空）\n- 无事可 steer / extend / stop。不打扰主人。",
		"当前无待审批项、审批卡为空，本轮不打扰主人。",
		"**NO_REPLY**",
	} {
		if !looksLikeNoopReport(suppress) {
			t.Fatalf("must suppress no-op digest: %s", suppress)
		}
	}
	for _, keep := range []string{
		"需要你审批：我已提交审批卡 #4，请在卡片上点击批准",
		"新发现一处高危漏洞（已确认战果）",
		"审批卡 #2 已通过：已按你的批准创建 Bot osint_expert",
		"无需主人介入，但我刚发现了一个高危 SQL 注入新战果",
		"https://example.com 探测成功，标题为 Example Domain",
	} {
		if looksLikeNoopReport(keep) {
			t.Fatalf("must NOT suppress substantive report: %s", keep)
		}
	}
}
