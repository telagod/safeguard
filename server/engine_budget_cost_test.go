package server

import (
	"context"
	"database/sql"
	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/llmrec"
	"testing"
)

func syntheticCostProfile(t *testing.T, m *Manager, task *Task) string {
	t.Helper()
	name := "cost-fixture-" + task.ID
	id, err := m.pg.SaveProfile(&db.LLMProfile{Name: name, Format: "anthropic", Model: "fixture", APIKey: "fixture", PriceInputPerM: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task.ID)
		_, _ = m.pg.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id)
	})
	return name
}

func costCall(t *testing.T, ctx context.Context, pg *db.DB, profile, worker string, n int) {
	t.Helper()
	rec := llmrec.Wrap(checkpointUsageFixture{tokens: n}, pg, "fixture", profile, "", "", func() bool { return false })
	if _, _, _, err := rec.Complete(llmrec.WithWorker(ctx, worker), llm.CompletionRequest{}); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetCostCheckpointReceiptsAndRestart(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	t.Setenv("SAFEGUARD_TASK_BUDGET_COST", "0.10")
	t.Setenv("SAFEGUARD_INTENT_BUDGET_COST", "0.004")
	m, task, id := checkpointFixture(t)
	profile := syntheticCostProfile(t, m, task)
	ctx := t.Context()
	e := NewEngine(m)
	l := e.budgetFor(task.ID)
	if l == nil || !l.HasCostBudget() {
		t.Fatal("missing cost ledger")
	}
	pctx, planner, ok := e.reservePlannerRound(ctx, task, false, false)
	if !ok || planner == nil {
		t.Fatal("planner reservation")
	}
	wctx, release, err := e.reserveWorker(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	worker := agent.IntentBudgetMeter(wctx)
	if worker == nil {
		t.Fatal("worker reservation")
	}
	wctx = e.withRunMeter(wctx, task.ID, worker)
	costCall(t, pctx, m.pg, profile, "planner", 1000)
	costCall(t, wctx, m.pg, profile, "judge", 1250)
	if worker.Exhausted() {
		t.Fatal("worker exhausted before its cap")
	}
	// The receipt is absent on this call. Charge the provider result anyway.
	costCall(t, wctx, nil, profile, "worker", 750)
	if !worker.Exhausted() {
		t.Fatal("worker missed its own cap")
	}
	costCall(t, pctx, m.pg, profile+"-unpriced", "compactor", 13)
	b, err := m.pg.LoadRunBudget(ctx, id)
	if err != nil || !b.CostTracked || b.InFlight != 2 || b.DetailCostMicros != 4500 || b.DetailTurns != 3 {
		t.Fatalf("receipts %+v %v", b, err)
	}
	planner.Finish()
	release()
	b, err = m.pg.LoadRunBudget(ctx, id)
	if err != nil || b.InFlight != 0 || b.DetailCostMicros != 0 || b.SpentCostMicros != 6000 || b.SpentTokens != 3013 || b.SpentTurns != 4 {
		t.Fatalf("settled %+v %v", b, err)
	}
	status := e.budgetStatus(task.ID)
	if status == nil || status.SpentCostMicros != 6000 || status.AvailableCostMicros == nil || *status.AvailableCostMicros != 74000 || status.WrapupCostMicros != 20000 {
		t.Fatalf("budget metrics %+v", status)
	}
	// A profile edit must apply to future calls only, including unpriced calls.
	if _, err = m.pg.Exec(`UPDATE llm_profiles SET price_input_per_m=7 WHERE name=$1`, profile); err != nil {
		t.Fatal(err)
	}
	if cost, err := m.pg.TaskLLMSpendCostMicros(task.ID); err != nil || cost != 4500 {
		t.Fatalf("revalued old receipts %d %v", cost, err)
	}
	pctx, planner, ok = e.reservePlannerRound(ctx, task, false, false)
	if !ok {
		t.Fatal("second planner reservation")
	}
	b, err = m.pg.LoadRunBudget(ctx, id)
	if err != nil || b.ReservedCostMicros != 2000 {
		t.Fatalf("missing cost reservation %+v %v", b, err)
	}
	costCall(t, pctx, m.pg, profile, "planner", 1000)
	planner.Finish()
	if _, err = m.pg.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAFEGUARD_TASK_BUDGET_COST", "")
	t.Setenv("SAFEGUARD_INTENT_BUDGET_COST", "")
	e = NewEngine(m)
	if l = e.budgetFor(task.ID); l != nil {
		t.Fatalf("disabled budget still created a ledger: %+v", l.State())
	}
	pctx, planner, ok = e.reservePlannerRound(ctx, task, false, false)
	if !ok || planner != nil {
		t.Fatalf("disabled budget gated planner: ok=%v meter=%v", ok, planner)
	}
	// Usage is still recorded against the checkpoint when a task context is
	// present, so re-enabling a budget sees the charges made while disabled.
	costCall(t, llmrec.WithTaskID(pctx, task.ID), m.pg, profile, "planner", 1000)
	t.Setenv("SAFEGUARD_TASK_BUDGET_COST", "0.02")
	e = NewEngine(m)
	if s := e.budgetFor(task.ID).State(); s.Spent.CostMicros != 20000 || s.Dispatch || s.Plan || s.Unavailable {
		t.Fatalf("reopened exhausted budget %+v", s)
	}
}

func TestBudgetCostActivationPreservesEarlierTotals(t *testing.T) {
	setSyntheticDispatchBudget(t, "1000000")
	m, task, id := checkpointFixture(t)
	profile := syntheticCostProfile(t, m, task)
	ctx := t.Context()
	e := NewEngine(m)
	pctx, planner, ok := e.reservePlannerRound(ctx, task, false, false)
	if !ok {
		t.Fatal("legacy planner reservation")
	}
	costCall(t, pctx, m.pg, profile, "planner", 1200)
	costCall(t, pctx, nil, profile, "planner", 2300)
	planner.Finish()
	b, err := m.pg.LoadRunBudget(ctx, id)
	if err != nil || b.CostTracked || b.SpentTokens != 3500 {
		t.Fatalf("legacy %+v %v", b, err)
	}
	t.Setenv("SAFEGUARD_TASK_BUDGET_COST", "1")
	e = NewEngine(m)
	if s := e.budgetFor(task.ID).State(); s.Spent != (agent.Spend{Tokens: 3500, Turns: 2, CostMicros: 2400}) {
		t.Fatalf("history %+v", s)
	}
	pctx, planner, ok = e.reservePlannerRound(ctx, task, false, false)
	if !ok {
		t.Fatal("priced planner reservation")
	}
	costCall(t, pctx, m.pg, profile, "planner", 600)
	planner.Finish()
	b, err = m.pg.LoadRunBudget(ctx, id)
	if err != nil || !b.CostTracked || b.SpentCostMicros != 3600 || b.SpentTokens != 4100 || b.SpentTurns != 3 {
		t.Fatalf("activated %+v %v", b, err)
	}
}

func TestBudgetCostLookupFailureKeepsReservation(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	t.Setenv("SAFEGUARD_TASK_BUDGET_COST", "1")
	m, task, id := checkpointFixture(t)
	e := NewEngine(m)
	ctx, meter, ok := e.reservePlannerRound(t.Context(), task, false, false)
	if !ok || meter == nil {
		t.Fatal("planner not admitted")
	}
	account, _ := e.budgets.Load(task.ID)
	cp := account.(*budgetAccount).pricing
	if cp == nil {
		t.Fatal("cost lookup not bound")
	}
	// Open no connection. Simulate a price query failure independently
	// of the healthy reservation store and the provider response.
	closed, err := sql.Open("pgx", "host=/nonexistent dbname=fixture user=fixture sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err = closed.Close(); err != nil {
		t.Fatal(err)
	}
	cp.pg = &db.DB{DB: closed}
	costCall(t, ctx, nil, "cost-fixture", "planner", 12)
	cp.pg = m.pg
	meter.Finish()
	if !e.budgetUnavailable(task.ID) {
		t.Fatal("failed lookup silently charged zero")
	}
	b, err := m.pg.LoadRunBudget(t.Context(), id)
	if err != nil || b.InFlight != 1 || !b.CostTracked {
		t.Fatalf("lost hold %+v %v", b, err)
	}
	if state := NewEngine(m).budgetFor(task.ID).State(); !state.Unavailable {
		t.Fatal("restart admitted a task with unknown charges")
	}
}
