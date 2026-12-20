package db

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"
	"time"
)

func openLifecycleOwner(t *testing.T, ctx context.Context, dsn string) (*DB, *DispatchLease) {
	t.Helper()
	d, lease, err := OpenForDispatch(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lease.Close(); _ = d.Close() })
	// Only one checkout in addition to the pinned session. Lifecycle
	// transactions must not fetch a second connection under the row lock.
	d.SetMaxOpenConns(2)
	return d, lease
}

func TestDispatchLifecycleRejectsOldOwnerAndPreservesCharge(t *testing.T) {
	dsn := scratchDSN(t, "lifecycle_"+strconv.FormatInt(time.Now().UnixNano(), 16))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	old, lease := openLifecycleOwner(t, ctx, dsn)
	task, err := old.CreateTaskWithOptions("handoff", "synthetic", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id := task.ID
	rev, err := old.TaskWorkRevision(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.ReserveRunBudget(ctx, id, 0, 25, 2, 4, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := lease.conn.ExecContext(ctx, "SELECT pg_advisory_unlock_all()"); err != nil {
		t.Fatal(err)
	}
	next, _ := openLifecycleOwner(t, ctx, dsn)
	live := next.Exploration(task.ExplorationID)
	snapshot := PlanningSnapshot{Fingerprint: "synthetic"}
	if err := live.SavePlanningProgress(ctx, snapshot, "needs_attention", "successor", nil); err != nil {
		t.Fatal(err)
	}
	// Closing a previously reserved charge is permitted, even across
	// handoff. It must not confirm the task's terminal decision.
	if err := old.SettleRunBudget(ctx, id, 1, 25, 2, 20, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	if won, err := old.SettleTaskIfCurrent(id, rev, "timeout", EndReasonBudget); won || !errors.Is(err, ErrDispatchLost) {
		t.Fatal("old terminal CAS reached a task with an unchanged revision", won, err)
	}
	stale := old.Exploration(task.ExplorationID)
	for name, write := range map[string]func() error{
		"start":        func() error { _, err := old.BeginTaskInitialization(id); return err },
		"confirm":      func() error { return old.ConfirmTaskInitialization(id, 1, 1) },
		"pause":        func() error { return old.SetPaused(id, true) },
		"enqueue":      func() error { return old.Enqueue(id, "resume") },
		"dequeue":      func() error { return old.Dequeue(id, true) },
		"status":       func() error { return old.SetStatus(id, "failed") },
		"terminal":     func() error { _, err := old.SetTerminalStatusGuarded(id, "failed", ""); return err },
		"reason":       func() error { return old.ClearRunEndReason(id) },
		"stamp":        func() error { _, err := old.StampFirstRun(id, 30); return err },
		"extend":       func() error { _, _, err := old.ExtendTaskTimeout(id, 60); return err },
		"progress":     func() error { return stale.SavePlanningProgress(ctx, snapshot, "active", "", nil) },
		"retry record": func() error { return stale.RecordPlanningRetry(ctx, snapshot, "stale", time.Now()) },
		"reset":        func() error { return stale.ResetPlanningProgress(ctx) },
		"delete": func() error {
			_, err := old.DeleteTaskCascadePrepared(id, false, false, false, func(TaskDeletePreparation) error {
				t.Fatal("lost owner reached deletion preparation")
				return nil
			})
			return err
		},
	} {
		if err := write(); !errors.Is(err, ErrDispatchLost) {
			t.Errorf("old owner %s: %v", name, err)
		}
	}
	if p, err := live.PlanningProgress(ctx); err != nil || p.State != "needs_attention" || p.Reason != "successor" || p.Failures != 1 {
		t.Fatal("successor review overwritten", err)
	}
	want := RunBudget{Revision: 2, SpentTokens: 24, SpentTurns: 2, FinalPending: true}
	if got, err := next.LoadRunBudget(ctx, id); err != nil || got != want {
		t.Fatal("charge or final hold changed", got, err)
	}
	if won, err := next.SettleTaskIfCurrent(id, rev, "timeout", EndReasonBudget); err != nil || !won {
		t.Fatal("current owner could not settle", err)
	}
	want.FinalPending, want.Revision = false, 3
	if got, err := next.LoadRunBudget(ctx, id); err != nil || got != want {
		t.Fatal("terminal confirmation changed charge", got, err)
	}
}

func TestDispatchStartupRecoveryCannotChangeSuccessorRows(t *testing.T) {
	dsn := scratchDSN(t, "startup_"+strconv.FormatInt(time.Now().UnixNano(), 16))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	old, lease := openLifecycleOwner(t, ctx, dsn)
	if _, err := lease.conn.ExecContext(ctx, "SELECT pg_advisory_unlock_all()"); err != nil {
		t.Fatal(err)
	}
	next, _ := openLifecycleOwner(t, ctx, dsn)
	// Only database facts are needed. No conversation or retest is run.
	if _, err := next.ExecContext(ctx, `WITH fixtures AS (
		INSERT INTO findings(name) VALUES ('pending'),('running'),('completed') RETURNING id,name
	) INSERT INTO finding_retests(finding_id,status,snapshot)
	SELECT id,name,'{}' FROM fixtures`); err != nil {
		t.Fatal(err)
	}
	if err := old.RecoverFindingRetests(); !errors.Is(err, ErrDispatchLost) {
		t.Fatal("stale recovery was not refused", err)
	}
	var intact int
	if err := next.QueryRowContext(ctx, `SELECT count(*) FROM finding_retests r JOIN findings f ON f.id=r.finding_id
		WHERE r.status=f.name AND r.finished_at IS NULL AND r.error=''`).Scan(&intact); err != nil || intact != 3 {
		t.Fatal("successor retest state changed", intact, err)
	}
	if err := next.RecoverFindingRetests(); err != nil {
		t.Fatal(err)
	}
	if err := next.QueryRowContext(ctx, `SELECT count(*) FROM finding_retests r JOIN findings f ON f.id=r.finding_id
		WHERE (f.name IN ('pending','running') AND r.status='stopped' AND r.finished_at IS NOT NULL)
		   OR (f.name='completed' AND r.status='completed' AND r.finished_at IS NULL)`).Scan(&intact); err != nil || intact != 3 {
		t.Fatal("owner recovery did not preserve completed rows", intact, err)
	}

	task, err := next.CreateTaskWithOptions("startup", "synthetic", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live := next.Exploration(task.ExplorationID)
	stale := old.Exploration(task.ExplorationID)
	if _, err := next.ExecContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,state) VALUES ($1,'intent','running')`, task.ExplorationID); err != nil {
		t.Fatal(err)
	}
	if _, err := next.ExecContext(ctx, `INSERT INTO assets(type,domain,triage_category) VALUES ('root_domain','fixture.invalid','')`); err != nil {
		t.Fatal(err)
	}
	if err := live.EnqueueActivity(Activity{Kind: "text", Summary: "synthetic receipt"}, "fixture"); err != nil {
		t.Fatal(err)
	}
	if n, err := stale.ResetRunningIntents(); n != 0 || !errors.Is(err, ErrDispatchLost) {
		t.Fatal("old process changed a claim", n, err)
	}
	if n, err := old.EnsureAssetsTriaged(); n != 0 || !errors.Is(err, ErrDispatchLost) {
		t.Fatal("old process wrote a startup batch", n, err)
	}
	if n, err := stale.FlushActivityOutbox(); n != 0 || !errors.Is(err, ErrDispatchLost) {
		t.Fatal("old process consumed an activity receipt", n, err)
	}
	if n, err := live.ResetRunningIntents(); err != nil || n != 1 {
		t.Fatal("active recovery did not find original receipt", n, err)
	}
	if n, err := live.ResetRunningIntents(); err != nil || n != 0 {
		t.Fatal("idle recovery changed state", n, err)
	}
	if n, err := next.EnsureAssetsTriaged(); err != nil || n != 1 {
		t.Fatal("active recovery did not find the original batch", n, err)
	}
	// Simultaneous flushes of the same snapshot must append one row.
	type outcome struct {
		n   int
		err error
	}
	results := make(chan outcome, 4)
	for range cap(results) {
		go func() {
			n, err := live.FlushActivityOutbox()
			results <- outcome{n, err}
		}()
	}
	var total int
	for range cap(results) {
		select {
		case <-ctx.Done():
			t.Fatal("flush blocked on a nested checkout")
		case result := <-results:
			if result.err != nil {
				t.Error(result.err)
			}
			total += result.n
		}
	}
	if err := next.QueryRowContext(ctx, `SELECT count(*) FROM activity WHERE exploration_id=$1 AND summary='synthetic receipt'`, task.ExplorationID).Scan(&intact); err != nil || intact != 1 || total != 1 {
		t.Fatal("activity missing or replayed", intact, total, err)
	}
}

// A lifecycle change that already owns the epoch must finish before the
// successor activates, even if the session lock disappears mid-transaction.
func TestDispatchLifecycleHandoffWaitsForCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dsn := scratchDSN(t, "transition_"+strconv.FormatInt(time.Now().UnixNano(), 16))
	d, lease, err := OpenForDispatch(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	defer lease.Close()
	task, err := d.CreateTaskWithOptions("handoff", "fixture", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var next *DispatchLease
	done := make(chan error, 1)
	err = d.CommitTaskTransition(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE tasks SET paused=true WHERE id=$1", task.ID); err != nil {
			return err
		}
		lease.Close()
		next, err = d.AcquireDispatchLease(ctx)
		if err != nil {
			return err
		}
		go func() { done <- next.activate(ctx) }()
		for {
			select {
			case err := <-done:
				t.Fatalf("owner activated before transition committed: %v", err)
			default:
			}
			var waiting bool
			if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))", next.pid).Scan(&waiting); err != nil {
				return err
			}
			if waiting {
				return nil
			}
		}
	})
	if next != nil {
		defer next.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var paused bool
	if err := d.QueryRowContext(ctx, "SELECT paused FROM tasks WHERE id=$1", task.ID).Scan(&paused); err != nil || !paused {
		t.Fatal("successor missed prior transition", err)
	}
}
