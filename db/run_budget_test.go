package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"strconv"
	"testing"
	"time"
)

func syntheticBudgetTask(t *testing.T) (*DB, int64) {
	t.Helper()
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTaskWithOptions("budget fixture", "synthetic", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM task_archives WHERE task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})
	return d, task.ID
}

func TestRunBudgetOfflineReviewPreservesChargesAndPause(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	if err := d.ReserveRunBudget(t.Context(), id, 0, 30, 3, 4, 1, false); err != nil {
		t.Fatal(err)
	}
	review := func(rev, tokens, turns int64, ref string) error {
		t.Helper()
		var next int64
		err := d.QueryRow(`SELECT review_task_run_budget($1,$2,$3,$4,$5)`, id, rev, tokens, turns, ref).Scan(&next)
		if err == nil && next != rev+1 {
			t.Fatalf("review revision=%d", next)
		}
		return err
	}
	if err := review(1, 72, 8, "ticket-A"); err == nil {
		t.Fatal("reviewed a running task")
	}
	if err := d.SetPaused(id, true); err != nil {
		t.Fatal(err)
	}
	lease, err := d.AcquireDispatchLease(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := review(1, 72, 8, "ticket-A"); err == nil {
		t.Fatal("reviewed while panel active")
	}
	lease.Close()
	if review(1, 33, 5, "ticket-A") == nil || review(1, 72, 3, "ticket-A") == nil || review(2, 72, 8, "ticket-A") == nil || review(1, 72, 8, "") == nil {
		t.Fatal("accepted a refund, stale version or missing receipt")
	}
	idText := strconv.FormatInt(id, 10)
	if err := d.InsertLLMUsage(&LLMUsage{TaskID: idText, Worker: "judge", InputTokens: 71, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, idText) })
	if review(1, 74, 8, "ticket-A") == nil {
		t.Fatal("refunded recorded detail")
	}
	if err := review(1, 75, 8, "ticket-A"); err != nil {
		t.Fatal(err)
	}
	if review(1, 72, 8, "ticket-A") == nil || review(2, 72, 8, "ticket-B") == nil {
		t.Fatal("reviewed twice")
	}
	var ok bool
	err = d.QueryRow(`SELECT t.paused AND NOT t.queued AND b.in_flight=0 AND b.revision=2 AND b.spent_tokens=75 AND b.spent_turns=8
 AND r.prior_revision=1 AND r.prior_in_flight=1 AND r.prior_reserved_tokens=30 AND r.prior_spent_tokens=4
 AND r.receipt_ref='ticket-A' AND r.reviewed_tokens=75 AND r.reviewed_turns=8 AND r.prior_detail_tokens=71
 FROM tasks t JOIN task_run_budgets b ON b.task_id=t.id JOIN task_run_budget_reviews r ON r.task_id=t.id WHERE t.id=$1`, id).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("review lost audit data, auto-resumed or refunded charges", err)
	}
	if err := d.DeleteTask(id); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM task_run_budget_reviews WHERE task_id=$1)
 AND NOT EXISTS(SELECT 1 FROM task_run_budgets WHERE task_id=$1)`, id).Scan(&ok); err != nil || !ok {
		t.Fatal("hard delete leaked budget data", err)
	}
}

func TestDispatchLeaseRejectsSecondOwnerAndBrokenSession(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	for _, lost := range []string{"connection", "lock"} {
		t.Run(lost, func(t *testing.T) {
			lease, err := d.AcquireDispatchLease(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			if err := lease.Check(); err != nil {
				t.Fatal(err)
			}
			if next, err := d.AcquireDispatchLease(t.Context()); !errors.Is(err, ErrDispatchBusy) {
				if next != nil {
					next.Close()
				}
				t.Fatalf("second owner admitted: %v", err)
			}
			// Touch only this test's pinned session. The underlying database
			// and the rest of its pool stay available.
			if lost == "connection" {
				_ = lease.conn.Raw(func(any) error { return driver.ErrBadConn })
			} else if _, err := lease.conn.ExecContext(t.Context(), `SELECT pg_advisory_unlock_all()`); err != nil {
				t.Fatal(err)
			}
			if !errors.Is(lease.Check(), ErrDispatchLost) {
				t.Fatal("broken session still admitted work")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := lease.Watch(ctx); !errors.Is(err, ErrDispatchLost) {
				t.Fatalf("loss not signalled: %v", err)
			}
			next, err := d.AcquireDispatchLease(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			if lease.Check() == nil || next.Check() != nil {
				t.Fatal("old owner reconnected")
			}
		})
	}
}

func TestRunUsageWithoutBudgetDoesNotCreateCheckpoint(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	ctx := t.Context()
	task := strconv.FormatInt(id, 10)
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, task) })
	for _, lane := range []string{"planner", "worker", "judge", "compactor"} {
		if err := d.InsertLLMUsage(&LLMUsage{TaskID: task, Worker: lane, InputTokens: 10, Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := d.LoadRunBudget(ctx, id); err != nil || b != (RunBudget{}) {
		t.Fatalf("unbudgeted usage created a checkpoint: %+v %v", b, err)
	}
	tokens, turns, err := d.TaskLLMSpendContext(ctx, task)
	if err != nil || tokens != 40 || turns != 4 {
		t.Fatalf("usage history %d tokens / %d turns: %v", tokens, turns, err)
	}
	if err := d.ReserveRunBudget(ctx, id, 0, 20, 1, tokens, turns, false); err != nil {
		t.Fatal(err)
	}
	if b, err := d.LoadRunBudget(ctx, id); err != nil || b.SpentTokens != 40 || b.SpentTurns != 4 || b.InFlight != 1 {
		t.Fatalf("first budget reservation lost earlier usage: %+v %v", b, err)
	}
}

func TestRunBudgetLostOwnershipRejectsNewUsesButAcceptsPriorCharges(t *testing.T) {
	ctx := t.Context()
	// The stale handle cannot delete the task after loss of ownership.
	dsn := scratchDSN(t, "lost_"+strconv.FormatInt(time.Now().UnixNano(), 16))
	d, lease, err := OpenForDispatch(ctx, dsn)
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	defer lease.Close()
	task, err := d.CreateTaskWithOptions("accounting fixture", "synthetic", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReserveRunBudget(ctx, task.ID, 0, 30, 3, 4, 1, false); err != nil {
		t.Fatal(err)
	}
	// Lose ownership without notifying the application. A working pool alone
	// cannot authorize another reservation, even before the next heartbeat.
	if _, err := lease.conn.ExecContext(ctx, `SELECT pg_advisory_unlock_all()`); err != nil {
		t.Fatal(err)
	}
	if err := d.ReserveRunBudget(ctx, task.ID, 1, 20, 1, 4, 1, false); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale reservation result: %v", err)
	}
	if err := d.SettleRunBudget(ctx, task.ID, 1, 30, 3, 18, 2, 0, 0); err != nil {
		t.Fatal(err)
	}
	got, err := d.LoadRunBudget(ctx, task.ID)
	if err != nil || got != (RunBudget{Revision: 2, SpentTokens: 22, SpentTurns: 3}) {
		t.Fatalf("prior charge lost or duplicated: %+v, %v", got, err)
	}
}

func TestRunBudgetConcurrentStaleAdmissionAndFinalCAS(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	res := make(chan error, 2)
	for range 2 {
		go func() { res <- d.ReserveRunBudget(t.Context(), id, 0, 30, 3, 4, 1, false) }()
	}
	a, b := <-res, <-res
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), ErrRunBudgetConflict) {
		t.Fatalf("initial reservation results: %v / %v", a, b)
	}
	if err := d.SettleRunBudget(t.Context(), id, 1, 30, 3, 38, 4, 8, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleRunBudget(t.Context(), id, 1, 30, 3, 38, 4, 8, 1); !errors.Is(err, ErrRunBudgetConflict) {
		t.Fatal("duplicate settlement", err)
	}
	if err := d.ReserveRunBudget(t.Context(), id, 2, 10, 1, 0, 0, true); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleRunBudget(t.Context(), id, 3, 10, 1, 8, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := d.ReserveRunBudget(t.Context(), id, 4, 10, 1, 0, 0, false); !errors.Is(err, ErrRunBudgetConflict) {
		t.Fatal("final pending admitted a new hold", err)
	}
	rev, err := d.TaskWorkRevision(id)
	if err != nil {
		t.Fatal(err)
	}
	if won, err := d.SettleTaskIfCurrent(id, rev+1, "timeout", ""); won || err != nil {
		t.Fatal("stale task CAS", err)
	}
	c, err := d.LoadRunBudget(t.Context(), id)
	if err != nil || !c.FinalPending || c.Revision != 4 || c.SpentTokens != 50 || c.SpentTurns != 6 || c.ExcessRuns != 1 || c.ExcessTokens != 8 || c.ExcessTurns != 1 {
		t.Fatalf("lost or refunded hold: %+v %v", c, err)
	}
	if won, err := d.SettleTaskIfCurrent(id, rev, "timeout", ""); !won || err != nil {
		t.Fatal("current CAS", err)
	}
	c, err = d.LoadRunBudget(t.Context(), id)
	if err != nil || c.FinalPending || c.Revision != 5 || c.SpentTokens != 50 {
		t.Fatalf("terminal ack: %+v %v", c, err)
	}
}

func TestRunBudgetArchiveRestoreAndPermanentDeletion(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	if err := d.ReserveRunBudget(t.Context(), id, 0, 50, 10, 23, 1, false); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPaused(id, true); err != nil {
		t.Fatal(err)
	}
	if err := d.ReserveRunBudget(t.Context(), id, 1, 50, 10, 23, 1, false); !errors.Is(err, ErrRunBudgetConflict) {
		t.Fatal("paused claim admitted", err)
	}
	before, err := d.LoadRunBudget(t.Context(), id)
	if err != nil || before.InFlight != 1 {
		t.Fatal("missing hold", err)
	}
	check := func(want RunBudget) {
		t.Helper()
		if got, err := d.LoadRunBudget(t.Context(), id); err != nil || got != want {
			t.Fatalf("checkpoint=%+v want=%+v err=%v", got, want, err)
		}
	}
	for _, restore := range []bool{true, false} {
		job := archiveHistoryClaim(t, d, id)
		snapshot, err := d.SnapshotTaskArchive(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
			t.Fatal(err)
		}
		check(before)
		if restore {
			archiveHistoryRestore(t, d, job, snapshot)
			if err := d.CompleteTaskArchiveRestore(job); err != nil {
				t.Fatal(err)
			}
			check(before)
			continue
		}
		if _, err := d.QueueTaskArchiveDelete(job); err != nil {
			t.Fatal(err)
		}
		if claim, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claim == nil || claim.ID != job || claim.State != Deleting {
			t.Fatal("delete claim", err)
		}
		if err := d.DeleteTaskArchiveStub(job); err != nil {
			t.Fatal(err)
		}
		check(RunBudget{})
	}
}

func TestRunBudgetTerminalConfirmsFinalWhileWorkerDrains(t *testing.T) {
	for _, terminalFirst := range []bool{true, false} {
		d, id := syntheticBudgetTask(t)
		ctx := t.Context()
		if err := d.ReserveRunBudget(ctx, id, 0, 30, 3, 0, 0, false); err != nil {
			t.Fatal(err)
		}
		if err := d.ReserveRunBudget(ctx, id, 1, 10, 1, 0, 0, true); err != nil {
			t.Fatal(err)
		}
		if err := d.SettleRunBudget(ctx, id, 2, 10, 1, 6, 1, 0, 0); err != nil {
			t.Fatal(err)
		}
		rev, err := d.TaskWorkRevision(id)
		if err != nil {
			t.Fatal(err)
		}
		terminal := func() {
			if won, err := d.SettleTaskIfCurrent(id, rev, "timeout", ""); err != nil || !won {
				t.Fatal("terminal CAS", won, err)
			}
		}
		if terminalFirst {
			terminal()
			b, err := d.LoadRunBudget(ctx, id)
			if err != nil || b.FinalPending || b.InFlight != 1 || b.Revision != 3 || b.ReservedTokens != 30 || b.SpentTokens != 6 {
				t.Fatalf("worker hold changed %+v %v", b, err)
			}
			if err := d.ReserveRunBudget(ctx, id, 3, 50, 2, 0, 0, false); !errors.Is(err, ErrRunBudgetConflict) {
				t.Fatal("terminal reopened", err)
			}
		}
		if err := d.SettleRunBudget(ctx, id, 3, 30, 3, 21, 2, 0, 0); err != nil {
			t.Fatal(err)
		}
		if !terminalFirst {
			terminal()
		}
		b, err := d.LoadRunBudget(ctx, id)
		if err != nil || b.FinalPending || b.InFlight != 0 || b.ReservedTokens != 0 || b.SpentTokens != 27 || b.SpentTurns != 3 {
			t.Fatalf("terminalFirst=%t %+v %v", terminalFirst, b, err)
		}
	}
}

func TestRunBudgetReviewOutOfOrderDetailAndArchiveReplay(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	ctx := t.Context()
	textID := strconv.FormatInt(id, 10)
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, textID) })
	if err := d.ReserveRunBudget(ctx, id, 0, 20, 1, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	charge := func(tokens int) {
		t.Helper()
		if err := d.InsertLLMUsage(&LLMUsage{TaskID: textID, Worker: "planner", InputTokens: tokens, Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	charge(60)
	if err := d.SetPaused(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`SELECT review_task_run_budget($1,1,100,4,'review-A')`, id); err != nil {
		t.Fatal(err)
	}
	// One transaction already owns an older ID, then a newer one commits.
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var early int64
	if err := tx.QueryRow(`SELECT nextval(pg_get_serial_sequence('llm_usage','id'))`).Scan(&early); err != nil {
		t.Fatal(err)
	}
	charge(20)
	if _, err := tx.Exec(`INSERT INTO llm_usage(id,task_id,worker,input_tokens) VALUES($1,$2,'judge',10)`, early, textID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		b, err := d.LoadRunBudget(ctx, id)
		if err != nil || b.SpentTokens != 130 || b.SpentTurns != 6 || b.DetailTokens != 0 || b.InFlight != 0 {
			t.Fatalf("lost or duplicated detail %+v %v", b, err)
		}
	}
	check()
	job := archiveHistoryClaim(t, d, id)
	snapshot, err := d.SnapshotTaskArchive(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	check()
	archiveHistoryRestore(t, d, job, snapshot)
	if err := d.CompleteTaskArchiveRestore(job); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, textID); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestRunBudgetUnmatchedDetailRequiresExplicitReview(t *testing.T) {
	d, id := syntheticBudgetTask(t)
	ctx := t.Context()
	textID := strconv.FormatInt(id, 10)
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, textID) })
	if err := d.ReserveRunBudget(ctx, id, 0, 10, 1, 100, 4, false); err != nil {
		t.Fatal(err)
	}
	if err := d.InsertLLMUsage(&LLMUsage{TaskID: textID, Worker: "worker", InputTokens: 30, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleRunBudget(ctx, id, 1, 10, 1, 30, 1, 20, 0); !errors.Is(err, ErrRunBudgetConflict) {
		t.Fatal("unacknowledged detail cleared", err)
	}
	if _, err := d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, textID); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPaused(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`SELECT review_task_run_budget($1,1,129,5,'review-A')`, id); err == nil {
		t.Fatal("review omitted spend above reservation")
	}
	if _, err := d.Exec(`SELECT review_task_run_budget($1,1,130,5,'review-A')`, id); err != nil {
		t.Fatal(err)
	}
}
