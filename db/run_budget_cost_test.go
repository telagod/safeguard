package db

import (
	"errors"
	"strconv"
	"testing"
)

func TestRunBudgetCostReviewAndReceiptGuards(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	ctx := t.Context()
	task := strconv.FormatInt(id, 10)
	priced, _ := costProfiles(t, d)
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task) })
	floor := int64(500)
	if err := d.ReserveRunBudgetWithCost(ctx, id, 0, 100, 1, 12, 1, false, 900, &floor); err != nil {
		t.Fatal(err)
	}
	if err := d.ReserveRunBudget(ctx, id, 1, 1, 1, 0, 0, false); !errors.Is(err, ErrRunBudgetConflict) {
		t.Fatalf("dropped pricing %v", err)
	}
	if err := d.InsertLLMUsage(&LLMUsage{TaskID: task, Worker: "planner", InputTokens: 700, ProfileName: priced, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleRunBudgetWithCost(ctx, id, 1, 100, 1, 700, 1, 600, 0, 700, 1, RunCostSettlement{Tracked: true, Held: 900, Actual: 1400, Detail: 1399}); !errors.Is(err, ErrRunBudgetConflict) {
		t.Fatalf("mismatched receipt %v", err)
	}
	b, err := d.LoadRunBudget(ctx, id)
	if err != nil || !b.CostTracked || b.InFlight != 1 || b.SpentCostMicros != 500 || b.DetailCostMicros != 1400 || b.ReservedCostMicros != 900 {
		t.Fatalf("pending %+v %v", b, err)
	}
	if err = d.SetPaused(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec(`SELECT review_task_run_budget($1,1,712,2,'cost-check')`, id); err == nil {
		t.Fatal("unpriced review waived a cost hold")
	}
	if _, err = d.Exec(`SELECT review_task_run_budget($1,1,712,2,'cost-check',1899)`, id); err == nil {
		t.Fatal("partial cost review refunded usage")
	}
	if _, err = d.Exec(`SELECT review_task_run_budget($1,1,712,2,'cost-check',1900)`, id); err != nil {
		t.Fatal(err)
	}
	if b, err = d.LoadRunBudget(ctx, id); err != nil || b.InFlight != 0 || b.DetailCostMicros != 0 || b.ReservedCostMicros != 0 || b.SpentCostMicros != 1900 || b.Revision != 2 {
		t.Fatalf("review %+v %v", b, err)
	}
	var audit bool
	if err = d.QueryRow(`SELECT prior_reserved_cost_micros=900 AND prior_spent_cost_micros=500 AND prior_detail_cost_micros=1400 AND reviewed_cost_micros=1900 FROM task_run_budget_reviews WHERE task_id=$1 AND prior_revision=1`, id).Scan(&audit); err != nil || !audit {
		t.Fatalf("incomplete audit %v", err)
	}
	if err = d.InsertLLMUsage(&LLMUsage{TaskID: task, Worker: "judge", InputTokens: 50, ProfileName: priced, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if b, err = d.LoadRunBudget(ctx, id); err != nil || b.SpentCostMicros != 2000 || b.Revision != 3 {
		t.Fatalf("idle charge %+v %v", b, err)
	}
}

func TestRunUsageCostAndSnapshots(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	priced, free := costProfiles(t, d)
	ctx := t.Context()
	task := strconv.FormatInt(id, 10)
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task) })
	for _, tc := range []struct {
		profile                    string
		in, out, read, write, cost int64
		priced                     bool
	}{
		{priced, 100, 10, 20, 40, 224, true},
		{priced, 1, 0, 20, 1, 7, true},
		{priced, -2, -1, 0, -1, 0, true},
		{free, 100, 10, 20, 40, 0, false},
		{priced + "-missing", 100, 10, 20, 40, 0, false},
	} {
		n, ok, err := d.RunUsageCost(ctx, tc.profile, tc.in, tc.out, tc.read, tc.write)
		if err != nil || n != tc.cost || ok != tc.priced {
			t.Fatalf("price %+v got %d %v %v", tc, n, ok, err)
		}
	}
	for _, n := range []int64{0, 230} {
		if err := d.InsertLLMUsage(&LLMUsage{TaskID: task, Worker: "planner", InputTokens: 100, ProfileName: priced, Status: "ok", CostMicros: &n}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.InsertLLMUsage(&LLMUsage{TaskID: task, Worker: "planner", InputTokens: 30, ProfileName: priced, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if tokens, turns, cost, err := d.TaskLLMSpendWithCostContext(ctx, task); err != nil || tokens != 230 || turns != 3 || cost != 290 {
		t.Fatalf("totals %d %d %d %v", tokens, turns, cost, err)
	}
}

func TestRunBudgetCostRecoveryOnRecreatedUsageTable(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	// Shadow the real table on a single connection. Simulate a legacy
	// table without dropping any application table or trigger.
	d.SetMaxOpenConns(1)
	if _, err := d.Exec(`CREATE TEMP TABLE llm_usage (LIKE public.llm_usage INCLUDING DEFAULTS);
 ALTER TABLE pg_temp.llm_usage DROP COLUMN cost_micros`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := d.EnsureLLMUsageTable(); err != nil {
			t.Fatal(err)
		}
	}
	floor, cost := int64(0), int64(44)
	if err := d.ReserveRunBudgetWithCost(t.Context(), id, 0, 100, 1, 0, 0, false, 50, &floor); err != nil {
		t.Fatal(err)
	}
	if err := d.InsertLLMUsage(&LLMUsage{TaskID: strconv.FormatInt(id, 10), Worker: "planner", InputTokens: 22, CostMicros: &cost, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	b, err := d.LoadRunBudget(t.Context(), id)
	if err != nil || b.DetailCostMicros != cost || b.DetailTurns != 1 {
		t.Fatalf("missing repaired receipt %+v %v", b, err)
	}
}
