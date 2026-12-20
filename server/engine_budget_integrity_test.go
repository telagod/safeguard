package server

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

func setSyntheticDispatchBudget(t testing.TB, tokens string) {
	t.Helper()
	t.Setenv("SAFEGUARD_TASK_BUDGET_TOKENS", tokens)
	for _, key := range []string{"SAFEGUARD_TASK_BUDGET_TURNS", "SAFEGUARD_INTENT_BUDGET_TOKENS", "SAFEGUARD_INTENT_BUDGET_TURNS", "SAFEGUARD_TASK_BUDGET_COST", "SAFEGUARD_TASK_BUDGET_USD", "SAFEGUARD_INTENT_BUDGET_COST", "SAFEGUARD_INTENT_BUDGET_USD"} {
		t.Setenv(key, "")
	}
}

func TestBudgetDispatchHostPressureAndRecovery(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	now := time.Unix(1000, 0)
	pm := &perfMonitor{hasSample: true}
	pm.latest.TimestampUnix = now.Unix()
	pm.latest.Host = HostMetrics{CPUCores: 1, MemTotalBytes: 8 << 30, MemAvailableBytes: 4 << 30}
	a := newWorkerAutoscaler(nil, pm)
	a.now = func() time.Time { return now }
	e := NewEngine(nil)
	e.workerAdmission = a
	_, drain, err := e.reserveWorker(t.Context(), "1")
	if err != nil {
		t.Fatal(err)
	}
	attempt := func(want bool) {
		t.Helper()
		pm.latest.TimestampUnix = now.Unix()
		for _, id := range []string{"1", "2", "3"} {
			called := false
			e.runWorkerStep(t.Context(), &Task{ID: id}, "fixture", nil, func(context.Context, *Task, string, *agent.Worker) bool { called = true; return false })
			if called != want {
				t.Fatalf("claim invoked=%t want %t", called, want)
			}
		}
	}
	pm.latest.Host.DiskPercent = 96
	attempt(false)
	if st := a.Status(); st.DispatchLimit != 0 || st.DispatchHeld != 1 {
		t.Fatalf("in-flight worker was not preserved: %+v", st)
	}
	drain()
	drain()
	pm.latest.Host.DiskPercent = 20
	attempt(false)
	now = now.Add(autoscalerScaleUpWait - time.Second)
	attempt(false)
	pm.latest.Host.DiskPercent = 96
	attempt(false)
	pm.latest.Host.DiskPercent = 20
	attempt(false)
	now = now.Add(autoscalerScaleUpWait)
	attempt(true)
	if st := a.Status(); st.DispatchHeld != 0 {
		t.Fatal("unclaimed steps leaked capacity")
	}
}

func TestBudgetDispatchGlobalCeiling(t *testing.T) {
	pm := &perfMonitor{hasSample: true}
	pm.latest.TimestampUnix = time.Now().Unix()
	pm.latest.Host = HostMetrics{CPUCores: 1, MemTotalBytes: 8 << 30, MemAvailableBytes: 4 << 30}
	a := newWorkerAutoscaler(nil, pm)
	cfg := defaultWorkerScaleConfig()
	cfg.MinWorkers, cfg.MaxWorkers = 128, 128
	a.admissionConfig = cfg
	held := make(chan func(), 64)
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if release, ok := a.tryPermit(); ok {
				held <- release
			}
		}()
	}
	wg.Wait()
	close(held)
	if len(held) != 20 {
		t.Fatalf("global permit holders=%d, want 20", len(held))
	}
	for release := range held {
		release()
	}
	if a.Status().DispatchHeld != 0 {
		t.Fatal("leaked permits")
	}
}

func TestBudgetDispatchClosedHistoryAndRetry(t *testing.T) {
	setSyntheticDispatchBudget(t, "100000")
	manager, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer manager.Close()
	if err := manager.pg.Close(); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(manager)
	task := &Task{ID: "9999"}
	if !e.budgetStop(t.Context(), task) || e.isSettling(task.ID) {
		t.Fatal("unavailable history allowed planning or triggered terminal action")
	}
	if _, _, err := e.reserveWorker(t.Context(), task.ID); !errors.Is(err, errBudgetUnknown) {
		t.Fatalf("unknown spend: %v", err)
	}
	if _, _, ok := e.reservePlannerRound(t.Context(), task, true, false); ok {
		t.Fatal("deadline-final call admitted without usage history")
	}
	if st := e.budgetStatus(task.ID); st == nil || !st.Unavailable || st.AvailableTokens != nil {
		t.Fatal("missing history presented as a usable balance")
	}
	fresh, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	e.m = fresh
	a, _ := e.budgets.Load(task.ID)
	a.(*budgetAccount).retryAt = time.Now().Add(-time.Second)
	if e.budgetBlocksClaim(task.ID) || e.budgetStatus(task.ID).Unavailable {
		t.Fatal("successful restore did not clear unavailable state")
	}
}

func TestBudgetDispatchDeadlineUsesFinalAllowance(t *testing.T) {
	setSyntheticDispatchBudget(t, "100000")
	e := NewEngine(nil)
	task := &Task{ID: "42"}
	ctx, m, ok := e.reservePlannerRound(t.Context(), task, true, false)
	if !ok || m == nil || m.Remaining().Tokens != 20_000 {
		t.Fatal("time-based settlement missing reserve")
	}
	m.Record(llm.Usage{InputTokens: 20_000})
	// No provider is installed. Any transport call here would panic.
	hooks := taskLLMStreamHooks{current: func(context.Context) (taskLLMSelection, error) { return taskLLMSelection{}, nil }}
	if _, _, _, err := completeTaskLLM(ctx, task.ID, llm.CompletionRequest{}, hooks); !errors.Is(err, agent.ErrTaskBudgetExhausted) {
		t.Fatalf("complete after exhaustion: %v", err)
	}
	var streamErr error
	for _, err := range streamTaskLLM(ctx, task.ID, llm.CompletionRequest{}, hooks) {
		streamErr = err
	}
	if !errors.Is(streamErr, agent.ErrTaskBudgetExhausted) {
		t.Fatalf("stream after exhaustion: %v", streamErr)
	}
	m.Finish()
	if _, _, ok := e.reservePlannerRound(t.Context(), task, true, true); ok {
		t.Fatal("simultaneous deadline and budget granted two final rounds")
	}
}

func TestBudgetDispatchRollbackWithoutClaim(t *testing.T) {
	setSyntheticDispatchBudget(t, "70000")
	e := NewEngine(nil)
	task := &Task{ID: "1"}
	run := func(context.Context, *Task, string, *agent.Worker) bool {
		if got := e.budgetStatus(task.ID); got == nil || got.ReservedTokens != 50_000 || got.AvailableTokens == nil || *got.AvailableTokens != 0 || got.WrapupTokens != 20_000 {
			t.Fatalf("incorrect pre-claim reservation: %+v", got)
		}
		if _, _, err := e.reserveWorker(t.Context(), task.ID); !errors.Is(err, agent.ErrTaskBudgetExhausted) {
			t.Fatal("second claim not blocked", err)
		}
		return false
	}
	for range 2 {
		e.runWorkerStep(t.Context(), task, "test", nil, run)
		if st := e.budgetFor(task.ID).State(); st.InFlight != 0 || st.Reserved != (agent.Spend{}) || st.Estimate.Tokens != 50_000 {
			t.Fatal("empty claim retained a reservation or changed the estimate")
		}
	}
}
