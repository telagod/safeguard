package server

import (
	"context"
	"errors"
	"math"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/llmrec"
)

type checkpointUsageFixture struct {
	llm.Provider
	tokens int
}

func (p checkpointUsageFixture) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "stop", llm.Usage{InputTokens: p.tokens}, nil
}

func TestBudgetCheckpointDisabledPolicyStillAccountsForRecordedAndMissingDetail(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	m, task, id := checkpointFixture(t)
	ctx := t.Context()
	t.Cleanup(func() { _, _ = m.pg.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task.ID) })
	if err := m.pg.ReserveRunBudget(ctx, id, 0, 10, 1, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := m.pg.InsertLLMUsage(&db.LLMUsage{TaskID: task.ID, Worker: "planner", InputTokens: 60, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := m.pg.SetPaused(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.Exec(`SELECT review_task_run_budget($1,1,100,4,'review-A')`, id); err != nil {
		t.Fatal(err)
	}
	if err := m.pg.SetPaused(id, false); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(m)
	if l := e.budgetFor(task.ID); l == nil || !l.AccountingOnly() || l.State().Spent.Tokens != 100 {
		t.Fatal("disabled policy lost the checkpoint")
	}
	meter := func(n int, store *db.DB) {
		t.Helper()
		pctx, meter, ok := e.reservePlannerRound(ctx, task, false, false)
		if !ok || meter == nil {
			t.Fatal("accounting-only reservation missing")
		}
		rec := llmrec.Wrap(checkpointUsageFixture{tokens: n}, store, "fixture", "", "", "", func() bool { return false })
		if _, _, _, err := rec.Complete(llmrec.WithTaskID(llmrec.WithWorker(pctx, "planner"), task.ID), llm.CompletionRequest{}); err != nil {
			t.Fatal(err)
		}
		meter.Finish()
		if e.budgetUnavailable(task.ID) {
			t.Fatal("receipt prevented settlement")
		}
	}
	meter(30, m.pg)
	check := func(tokens, turns int64) {
		t.Helper()
		for range 2 {
			l := NewEngine(m).budgetFor(task.ID)
			if l == nil {
				t.Fatal("restart lost accounting")
			}
			if l.State().Unavailable || l.State().Spent != (agent.Spend{Tokens: tokens, Turns: turns}) {
				t.Fatalf("restart balance %+v", l.State())
			}
		}
	}
	setSyntheticDispatchBudget(t, "1000000")
	check(130, 5)
	// Simulate retention of only a subset of the original detail. The
	// subsequent receipt-less call must still be charged exactly once.
	if _, err := m.pg.Exec(`DELETE FROM llm_usage WHERE task_id=$1 AND input_tokens=60`, task.ID); err != nil {
		t.Fatal(err)
	}
	meter(17, nil)
	check(147, 6)
	// Force an actual insert failure after the trigger ran. Neither the
	// rolled-back receipt nor its row is required to settle known spend.
	if _, err := m.pg.Exec(`CREATE OR REPLACE FUNCTION test_deny_budget_usage() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'synthetic detail rollback'; END $$`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.pg.Exec(`DROP FUNCTION IF EXISTS test_deny_budget_usage() CASCADE`) })
	if _, err := m.pg.Exec(`CREATE TRIGGER test_deny_budget_usage AFTER INSERT ON llm_usage
	 FOR EACH ROW WHEN (NEW.model='fixture' AND NEW.task_id='` + task.ID + `') EXECUTE FUNCTION test_deny_budget_usage()`); err != nil {
		t.Fatal(err)
	}
	meter(9, m.pg)
	check(156, 7)
}

func checkpointFixture(t *testing.T) (*Manager, *Task, int64) {
	t.Helper()
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = m.Close() })
	row, err := m.pg.CreateTaskWithOptions("checkpoint fixture", "synthetic", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.pg.DeleteTask(row.ID) })
	task := &Task{ID: strconv.FormatInt(row.ID, 10), Store: m.pg.Exploration(row.ExplorationID)}
	m.mu.Lock()
	m.tasks[task.ID] = task
	m.mu.Unlock()
	return m, task, row.ID
}

func TestBudgetAdmissionFloorCannotCreateCapacity(t *testing.T) {
	cfg := defaultWorkerScaleConfig()
	cfg.MinWorkers, cfg.MaxWorkers = 128, 128
	caps, _, _ := allocateDemandAwareCaps(HostMetrics{CPUCores: 1, MemTotalBytes: 8 << 30, MemAvailableBytes: 4 << 30},
		true, make([]*Task, 3), nil, nil, nil, cfg)
	if caps[0]+caps[1]+caps[2] != 20 {
		t.Fatalf("resident floor exceeded admission cap: %v", caps)
	}
}

// No model, network client, or task step is installed. One synthetic usage
// event represents a single checked call in the checkpoint benchmark.
func BenchmarkBudgetAdmission(b *testing.B) {
	setSyntheticDispatchBudget(b, "5000000000")
	m, lease, err := NewActiveManager(b.Context(), b.TempDir(), "")
	if err != nil {
		b.Fatal(err)
	}
	defer lease.Close()
	defer m.Close()
	row, err := m.pg.CreateTaskWithOptions("budget benchmark", "synthetic", db.TaskCreateOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer m.pg.DeleteTask(row.ID)
	task := &Task{ID: strconv.FormatInt(row.ID, 10), Store: m.pg.Exploration(row.ExplorationID)}
	defer m.pg.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task.ID)
	e := NewEngine(m)
	e.dispatchLease = lease
	b.Run("IdlePoll", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if e.runWorkerStep(b.Context(), task, "empty", nil, nil) {
				b.Fatal("claimed work")
			}
		}
		if c, err := m.pg.LoadRunBudget(b.Context(), row.ID); err != nil || c.Revision != 0 {
			b.Fatal("empty poll wrote checkpoint", err)
		}
	})
	b.Run("Checkpoint", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			ctx, finish, err := e.reserveWorker(b.Context(), task.ID)
			if err != nil {
				b.Fatal(err)
			}
			if !agent.BudgetAllowsCall(ctx) {
				b.Fatal("admission denied")
			}
			meter := agent.IntentBudgetMeter(ctx)
			u := llm.Usage{InputTokens: 1}
			meter.Record(u)
			if err := m.pg.InsertLLMUsage(&db.LLMUsage{TaskID: task.ID, Worker: "worker", InputTokens: 1, Status: "ok"}); err != nil {
				b.Fatal(err)
			}
			meter.RecordStored(u)
			finish()
		}
		var size, rows int
		if err := m.pg.QueryRow(`SELECT count(*),coalesce(max(pg_column_size(b)),0) FROM task_run_budgets b WHERE task_id=$1`, row.ID).Scan(&rows, &size); err != nil || rows != 1 {
			b.Fatal("expected one checkpoint", err)
		}
		b.ReportMetric(float64(size), "row_bytes/task")
	})
}

func TestBudgetCheckpointPauseAndEmptyPollAreNotAccountingFailures(t *testing.T) {
	setSyntheticDispatchBudget(t, "200000")
	m, task, id := checkpointFixture(t)
	e := NewEngine(m)
	if e.runWorkerStep(t.Context(), task, "empty", nil, nil) {
		t.Fatal("empty task claimed work")
	}
	if got, err := m.pg.LoadRunBudget(t.Context(), id); err != nil || got.Revision != 0 {
		t.Fatal("poll touched durable budget", got, err)
	}
	ctx, release, err := e.reserveWorker(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	agent.IntentBudgetMeter(ctx).Record(llm.Usage{InputTokens: 30})
	if err := m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.reserveWorker(t.Context(), task.ID); !errors.Is(err, agent.ErrReservationInactive) {
		t.Fatal("pause lost to reservation", err)
	}
	release()
	checkpoint, err := m.pg.LoadRunBudget(t.Context(), id)
	if err != nil || checkpoint.InFlight != 0 || checkpoint.SpentTokens != 30 || checkpoint.Revision != 2 || e.budgetUnavailable(task.ID) {
		t.Fatalf("ordinary pause poisoned the account or lost a charge: %+v %v", checkpoint, err)
	}
}

func TestBudgetCheckpointRestartAndEstimateExcess(t *testing.T) {
	setSyntheticDispatchBudget(t, "100000")
	m, task, id := checkpointFixture(t)
	e := NewEngine(m)
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, finish, err := e.reserveWorker(parent, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	meter := agent.IntentBudgetMeter(ctx)
	if meter == nil {
		t.Fatal("missing meter")
	}
	u := llm.Usage{InputTokens: 40_000, OutputTokens: 10_004}
	meter.Record(u)
	if err := m.pg.InsertLLMUsage(&db.LLMUsage{TaskID: task.ID, Worker: "worker", InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	meter.RecordStored(u)
	t.Cleanup(func() { _, _ = m.pg.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task.ID) })
	meter.Record(llm.Usage{InputTokens: 55_000})
	st := e.budgetStatus(task.ID)
	if st.EstimateExceededRuns != 1 || st.EstimateExcessTokens != 55_004 || st.OverBudgetTokens != 5_004 || st.SpentTurns != 2 || agent.BudgetAllowsCall(ctx) {
		t.Fatalf("live excess or hard stop wrong: %+v", st)
	}
	// A new engine cannot inherit an old owner's unfinished work, even if
	// configuration now turns budgeting off.
	for _, policy := range []string{"100000", ""} {
		setSyntheticDispatchBudget(t, policy)
		restart := NewEngine(m)
		if _, _, err := restart.reserveWorker(t.Context(), task.ID); !errors.Is(err, errBudgetUnknown) {
			t.Fatalf("restart with %q: %v", policy, err)
		}
		if _, _, ok := restart.reservePlannerRound(t.Context(), task, true, false); ok {
			t.Fatal("final planner admitted with unknown usage")
		}
		got := restart.budgetStatus(task.ID)
		if !got.Unavailable || got.BlockedReason != "reservation_unconfirmed" || got.InFlight != 1 || got.ReservedTokens != 50_000 || got.AvailableTokens != nil {
			t.Fatalf("unreconciled hold hidden: %+v", got)
		}
	}
	cancel()
	finish()
	finish()
	setSyntheticDispatchBudget(t, "100000")
	checkpoint, err := m.pg.LoadRunBudget(t.Context(), id)
	if err != nil || checkpoint.InFlight != 0 || checkpoint.Revision != 2 || checkpoint.ExcessTokens != 55_004 || checkpoint.SpentTokens != 105_004 {
		t.Fatalf("settled twice or lost usage: %+v %v", checkpoint, err)
	}
	// Only partial detail survived. Never add it to already accounted usage,
	// or use it to shrink the lifetime floor.
	restart := NewEngine(m)
	if !restart.budgetBlocksClaim(task.ID) {
		t.Fatal("restart refunded usage")
	}
	st = restart.budgetStatus(task.ID)
	if st.Unavailable || st.SpentTokens != 105_004 || st.SpentTurns != 2 || st.EstimateExceededRuns != 1 || st.OverBudgetTokens != 5_004 {
		t.Fatalf("restored excess: %+v", st)
	}
}

func TestBudgetCheckpointConcurrentDrain(t *testing.T) {
	setSyntheticDispatchBudget(t, "1000000")
	m, task, id := checkpointFixture(t)
	e := NewEngine(m)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, finish, err := e.reserveWorker(t.Context(), task.ID)
			if err != nil {
				t.Error(err)
				return
			}
			defer finish()
			agent.IntentBudgetMeter(ctx).Record(llm.Usage{InputTokens: 30, OutputTokens: 10})
		}()
	}
	wg.Wait()
	got, err := m.pg.LoadRunBudget(t.Context(), id)
	if err != nil || got.Revision != 16 || got.SpentTokens != 320 || got.SpentTurns != 8 || got.InFlight != 0 || got.ReservedTokens != 0 {
		t.Fatalf("concurrent drain: %+v %v", got, err)
	}
}

func TestBudgetCheckpointFinalPendingAndWriteConflict(t *testing.T) {
	setSyntheticDispatchBudget(t, "200000")
	for _, conflict := range []bool{true, false} {
		m, task, id := checkpointFixture(t)
		e := NewEngine(m)
		_, meter, ok := e.reservePlannerRound(t.Context(), task, true, true)
		if !ok || meter == nil {
			t.Fatal("missing final reservation")
		}
		meter.Record(llm.Usage{InputTokens: 15})
		if conflict {
			if _, err := m.pg.Exec(`UPDATE task_run_budgets SET revision=revision+1 WHERE task_id=$1`, id); err != nil {
				t.Fatal(err)
			}
		}
		meter.Finish()
		if conflict {
			if !e.IsPaused(task.ID) || !task.lifecycleSnapshot().Paused {
				t.Fatal("write conflict left a live task")
			}
			got := e.budgetStatus(task.ID)
			if !got.Unavailable || got.BlockedReason != "checkpoint_write_unconfirmed" || got.InFlight != 1 {
				t.Fatalf("lost write not exposed: %+v", got)
			}
		}
		restart := NewEngine(m)
		if err := restart.budgetReadmissionError(task.ID, true); !errors.Is(err, errBudgetUnknown) {
			t.Fatal("restart reopened final round", err)
		}
		reason := "final_settlement_unconfirmed"
		if conflict {
			reason = "reservation_unconfirmed"
		}
		if got := restart.budgetStatus(task.ID); got.BlockedReason != reason {
			t.Fatalf("wrong recovery reason: %+v", got)
		}
		if conflict {
			s := &Server{ctx: t.Context(), m: m, engine: restart}
			if queued, err := s.admitPausedTask(task); queued || !errors.Is(err, errBudgetUnknown) || !task.lifecycleSnapshot().Paused {
				t.Fatalf("admission changed a paused task with a pending review: %v/%v", queued, err)
			}
		}
	}
}

func TestBudgetCheckpointLostOwnerWhilePersistingCanStillDrain(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	m, lease, err := NewActiveManager(t.Context(), t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	defer lease.Close()
	task, err := m.pg.CreateTaskWithOptions("ownership fixture", "synthetic", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e := NewEngine(m)
	e.dispatchLease = lease
	id := strconv.FormatInt(task.ID, 10)
	ctx, finish, err := e.reserveWorker(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	agent.IntentBudgetMeter(ctx).Record(llm.Usage{InputTokens: 31})
	// The second meter passed the first gate but ownership is lost
	// before it reaches the fenced reservation transaction.
	l := e.budgetFor(id)
	second := l.StartIntent()
	if second == nil {
		t.Fatal("missing second meter")
	}
	lease.Close()
	// Only the successor may remove the fixture. Prior usage still drains
	// on the old pool, even after the new epoch has become active.
	successor, _ := lifecycleOwner(t)
	defer successor.DeleteTask(task.ID)
	if err := second.Persist(); !errors.Is(err, db.ErrDispatchLost) {
		t.Fatalf("lost owner persisted reservation: %v", err)
	}
	second.Finish()
	finish()
	got, err := m.pg.LoadRunBudget(t.Context(), task.ID)
	if err != nil || got != (db.RunBudget{Revision: 2, SpentTokens: 31, SpentTurns: 1}) || l.State().Unavailable {
		t.Fatalf("charge could not drain after admission refused: %+v, %v", got, err)
	}
}

func TestDispatchLeaseBlocksExistingAndNewAdmissions(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	m, task, _ := checkpointFixture(t)
	lease, err := m.pg.AcquireDispatchLease(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	e := NewEngine(m)
	WithDispatchLease(lease)(&Server{engine: e})
	ctx, finish, err := e.reserveWorker(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	planCtx, meter, ok := e.reservePlannerRound(t.Context(), task, false, false)
	if !ok || meter == nil || !agent.BudgetAllowsCall(ctx) || !agent.BudgetAllowsCall(planCtx) {
		t.Fatal("healthy lease rejected")
	}
	defer meter.Finish()
	lease.Close()
	if agent.BudgetAllowsCall(ctx) || agent.BudgetAllowsCall(planCtx) {
		t.Fatal("retry allowed by stale lease")
	}
	if err := e.Run(t.Context(), task); !errors.Is(err, db.ErrDispatchLost) {
		t.Fatal("run admitted", err)
	}
	if _, _, err := e.reserveWorker(t.Context(), task.ID); !errors.Is(err, db.ErrDispatchLost) {
		t.Fatal("worker admitted", err)
	}
	if _, _, ok := e.reservePlannerRound(t.Context(), task, true, false); ok {
		t.Fatal("final admitted")
	}
}

func TestBudgetAdmissionRejectsStaleInvalidAndSpikeSamples(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	healthy := HostMetrics{CPUCores: 2, CPUEMA: 12, MemEMA: 40, MemTotalBytes: 8 << 30, MemAvailableBytes: 4 << 30}
	for _, kind := range []string{"cpu", "mem", "cgroup", "stale", "future", "incomplete", "invalid", "missing"} {
		t.Run(kind, func(t *testing.T) {
			now := time.Unix(300, 0)
			pm := &perfMonitor{hasSample: true}
			pm.latest.TimestampUnix = now.Unix()
			pm.latest.Host = healthy
			switch kind {
			case "cpu":
				pm.latest.Host.CPUPercent = 98
			case "mem":
				pm.latest.Host.MemPercent = 98
			case "cgroup":
				pm.latest.Host.CgroupMemLimitBytes = 2 << 30
				pm.latest.Host.CgroupMemUsedBytes = 3 << 30
			case "stale":
				pm.latest.TimestampUnix -= 60
			case "future":
				pm.latest.TimestampUnix += 60
			case "incomplete":
				pm.incompleteHost = true
			case "invalid":
				pm.latest.Host.MemEMA = math.NaN()
			case "missing":
				pm.hasSample = false
			}
			a := newWorkerAutoscaler(nil, pm)
			a.now = func() time.Time { return now }
			a.admissionConfig = defaultWorkerScaleConfig()
			a.admissionConfig.Mode = workerScaleModeFixed
			e := NewEngine(nil)
			e.workerAdmission = a
			if _, _, err := e.reserveWorker(t.Context(), "1"); !errors.Is(err, errWorkerPressure) {
				t.Fatal("worker admitted", err)
			}
			if _, _, ok := e.reservePlannerRound(t.Context(), &Task{ID: "1"}, false, false); ok {
				t.Fatal("planner admitted")
			}
			if got := a.Status(); got.DispatchLimit != 0 || got.DispatchBlockReason == "" || got.DispatchHeld != 0 {
				t.Fatalf("pressure not observable: %+v", got)
			}
			if kind == "missing" {
				return
			}
			pm.incompleteHost = false
			pm.latest.Host = healthy
			pm.latest.TimestampUnix = now.Unix()
			if a.planAllowed() {
				t.Fatal("no recovery interval")
			}
			now = now.Add(autoscalerScaleUpWait)
			if a.planAllowed() {
				t.Fatal("recovered by polling old sample")
			}
			pm.latest.TimestampUnix = now.Unix()
			if !a.planAllowed() {
				t.Fatal("fresh recovery sample rejected")
			}
		})
	}
}
