package server

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestTaskSettlementRejectsStaleGoalsAndRevisions(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	id := taskRef(t, task).TaskID
	pg := g.m.pg
	revision := func() int64 {
		r, err := pg.TaskWorkRevision(id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	settle := func(r int64, status string, want bool) {
		t.Helper()
		won, err := g.m.setTaskTerminal(task.ID, status, "", &r)
		if err != nil || won != want {
			t.Fatalf("revision %d expected win %v got %v err %v", r, want, won, err)
		}
	}
	initial := revision()
	gid, err := task.Store.AddNode(db.KindGoal, map[string]any{"text": "one"}, 0, "open", "user", nil)
	if err != nil {
		t.Fatal(err)
	}
	settle(initial, "done", false)
	settle(revision(), "done", false)
	if err := task.Store.SetNodeState(gid, "met"); err != nil {
		t.Fatal(err)
	}
	prior := revision()
	if err := task.Store.UpdateGoalPayload(gid, "different", ""); err != nil {
		t.Fatal(err)
	}
	if err := task.Store.SetNodeState(gid, "met"); err != nil {
		t.Fatal(err)
	}
	settle(prior, "done", false)
	settle(prior, "timeout", false)
	prior = revision()
	if err := g.m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	settle(revision(), "done", false)
	if err := g.m.SetTaskPaused(task.ID, false); err != nil {
		t.Fatal(err)
	}
	settle(prior, "done", false)
	if db.IsTerminal(task.lifecycleSnapshot().Status) {
		t.Fatal("stale result reached in-memory task")
	}
	settle(revision(), "done", true)
	settle(revision(), "timeout", false)
}

func TestTaskInitializationInterruptedBeforeGoalsIsNotRunnable(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{RequireInitialization: true})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	if err := g.s.engine.Run(t.Context(), task); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("run: %v", err)
	}
	attempt, err := pg.BeginTaskInitialization(tid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.BeginTaskInitialization(tid); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("second admission: %v", err)
	}
	if err := pg.ConfirmTaskInitialization(tid, attempt, 1); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("missing goal was treated as ready: %v", err)
	}
	revision, err := pg.TaskWorkRevision(tid)
	if err != nil {
		t.Fatal(err)
	}
	if won, err := pg.SettleTaskIfCurrent(tid, revision, "done", ""); err != nil || won {
		t.Fatalf("empty task completion: %v %v", won, err)
	}
	if mode, err := g.s.resumeAdmissionMode(task); err != nil || mode != "bootstrap" {
		t.Fatalf("recovery %s %v", mode, err)
	}
	if _, err := task.Store.AddNode(db.KindGoal, map[string]any{"text": "partial"}, 0, "open", "system", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := g.s.resumeAdmissionMode(task); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("unconfirmed partial goals: %v", err)
	}
	if err := pg.ConfirmTaskInitialization(tid, attempt, 1); err != nil {
		t.Fatal(err)
	}
	if mode, err := g.s.resumeAdmissionMode(task); err != nil || mode != "resume" {
		t.Fatalf("completed initialization %s %v", mode, err)
	}
}

func TestResumeResetFailureRollsBackAdmission(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	if err := g.m.SetTaskStatus(task.ID, "running"); err != nil {
		t.Fatal(err)
	}
	seedNeedsAttention(t, g, task)
	if err := g.m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	g.s.engine.paused.Store(task.ID, true)
	pg := g.m.pg
	name := fmt.Sprintf("test_refuse_reset_%d", task.ExpID)
	_, err := pg.Exec(fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'synthetic reset failure'; END $$;
 CREATE TRIGGER %s BEFORE DELETE ON planner_progress FOR EACH ROW WHEN (OLD.exploration_id=%d) EXECUTE FUNCTION %s()`, name, name, task.ExpID, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec("DROP FUNCTION IF EXISTS " + name + "() CASCADE") })
	if _, err := g.s.admitPausedTask(task); err == nil {
		t.Fatal("resume succeeded despite failed reset")
	}
	var paused bool
	if err := pg.QueryRowContext(context.Background(), `SELECT paused FROM tasks WHERE id=$1`, task.ID).Scan(&paused); err != nil || !paused || !task.lifecycleSnapshot().Paused || !g.s.engine.IsPaused(task.ID) || planningRows(t, g, task) != 1 {
		t.Fatalf("unpause escaped failed transaction: %t %v", paused, err)
	}
}
func TestTaskInitializationPreviousReceiptCannotWin(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{RequireInitialization: true})
	pg := g.m.pg
	id := taskRef(t, task).TaskID
	old, err := pg.BeginTaskInitialization(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.m.SetTaskPaused(task.ID, false); err != nil {
		t.Fatal(err)
	}
	current, err := pg.BeginTaskInitialization(id)
	if err != nil || current <= old {
		t.Fatalf("attempt: %d %v", current, err)
	}
	if _, err := task.Store.AddGoal(map[string]any{"text": "current"}, "goals"); err != nil {
		t.Fatal(err)
	}
	if err := pg.ConfirmTaskInitialization(id, old, 1); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("accepted stale receipt: %v", err)
	}
	if won, err := g.m.setTaskTerminal(task.ID, "failed", "", &old); err != nil || won {
		t.Fatalf("accepted stale failure: %t %v", won, err)
	}
	g.s.blockInitialization(task, old, errors.New("late"))
	if task.lifecycleSnapshot().Paused || g.s.engine.IsPaused(task.ID) {
		t.Fatal("late callback paused current attempt")
	}
	if _, err := task.Store.AddGoal(map[string]any{"text": "another"}, "human"); err != nil {
		t.Fatal(err)
	}
	if err := pg.ConfirmTaskInitialization(id, current, 1); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("accepted unrelated write: %v", err)
	}
	g.s.blockInitialization(task, current, errors.New("incomplete"))
	if !task.lifecycleSnapshot().Paused || !g.s.engine.IsPaused(task.ID) {
		t.Fatal("partial startup not held")
	}
	if _, err := pg.BeginTaskInitialization(id); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("reclaimed partial startup: %v", err)
	}
}
func TestAdmissionRejectsChangedPauseOrQueueWithSameStatus(t *testing.T) {
	g := newGateServer(t)
	for _, action := range []string{"paused", "queued", "initializing", "partial"} {
		t.Run(action, func(t *testing.T) {
			task := g.newTask(t, db.TaskCreateOptions{RequireInitialization: action == "initializing" || action == "partial"})
			before := task.lifecycleSnapshot()
			id := taskRef(t, task).TaskID
			var err error
			switch action {
			case "paused":
				err = g.m.ApplyTaskPause(task.ID)
			case "queued":
				err = g.m.EnqueueTask(task.ID, "bootstrap")
			case "initializing":
				_, err = g.m.pg.BeginTaskInitialization(id)
			case "partial":
				_, err = task.Store.AddGoal(map[string]any{"text": "review"}, "human")
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = g.m.applyTaskAdmission(task.ID, before, before.Status, false, "bootstrap", false, false); err == nil {
				t.Fatal("stale admission committed")
			}
			if err = g.m.applyTaskAdmission(task.ID, before, before.Status, false, "resume", false, false); err == nil {
				t.Fatal("stale resume committed")
			}
			var held bool
			if err = g.m.pg.QueryRow(`SELECT paused OR queued OR COALESCE(initialization_pending,false) FROM tasks WHERE id=$1`, id).Scan(&held); err != nil || !held {
				t.Fatalf("lost hold: %t %v", held, err)
			}
		})
	}
}

func TestTaskDetailAdmissionBarriers(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{RequireInitialization: true})
	id := taskRef(t, task).TaskID
	pg := g.m.pg
	check := func(pending, partial, settlement bool) {
		t.Helper()
		revision, err := pg.TaskWorkRevision(id)
		if err != nil {
			t.Fatal(err)
		}
		code, dto := g.do(t, "GET", "/api/tasks/"+task.ID, "")
		if code != 200 || dto["work_revision"] != i64s(revision) ||
			(dto["initialization_pending"] == true) != pending ||
			(dto["initialization_requires_review"] == true) != partial ||
			(dto["settlement_requires_review"] == true) != settlement {
			t.Fatalf("status=%d revision=%v init=%v partial=%v settlement=%v", code, dto["work_revision"], dto["initialization_pending"], dto["initialization_requires_review"], dto["settlement_requires_review"])
		}
	}
	check(true, false, false)
	if _, err := pg.BeginTaskInitialization(id); err != nil {
		t.Fatal(err)
	}
	if _, err := task.Store.AddNode(db.KindGoal, map[string]any{"text": "partial"}, 0, "open", "system", nil); err != nil {
		t.Fatal(err)
	}
	check(true, false, false)
	if err := g.m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	check(true, true, false)
	g.s.engine.settling.Store(task.ID, &settleMarker{active: true, review: deadlineReview})
	check(true, true, true)
	g.s.engine.settling.Delete(task.ID)
	snap, err := task.Store.PlanningSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{budgetReview, "ordinary planner failure"} {
		if err := task.Store.SavePlanningProgress(t.Context(), snap, "needs_attention", reason, nil); err != nil {
			t.Fatal(err)
		}
		check(true, true, reason == budgetReview)
	}
}

func TestAdmissionRefusesStaleManagerAndDatabaseSnapshots(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	id := taskRef(t, task).TaskID
	if err := g.m.SetTaskStatus(task.ID, "running"); err != nil {
		t.Fatal(err)
	}
	if err := g.m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.m.ApplyTaskAdmission(task.ID, "created", "running", false, "resume", false); err == nil {
		t.Fatal("stale manager snapshot admitted")
	}
	// Another writer has already changed the row since the manager snapshot.
	if _, err := g.m.pg.Exec(`UPDATE tasks SET status='done' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := g.m.ApplyTaskAdmission(task.ID, "running", "running", false, "resume", false); err == nil {
		t.Fatal("stale database snapshot admitted")
	}
	var status string
	var paused bool
	if err := g.m.pg.QueryRow(`SELECT status,paused FROM tasks WHERE id=$1`, id).Scan(&status, &paused); err != nil {
		t.Fatal(err)
	}
	if status != "done" || !paused || !task.lifecycleSnapshot().Paused {
		t.Fatalf("admission overwrote a later transition: %s paused=%v", status, paused)
	}
}

// An interrupted startup writes some goals and then stops: initialization stays
// pending and resume is blocked until a human reviews them. confirm_initialization
// releases that hold so the task can run again instead of being wedged forever.
func TestConfirmInitializationReleasesInterruptedStartup(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{RequireInitialization: true})
	id, err := g.m.pg.BeginTaskInitialization(taskRef(t, task).TaskID)
	if err != nil || id < 1 {
		t.Fatalf("begin initialization: %d %v", id, err)
	}
	if _, err := task.Store.AddGoal(map[string]any{"text": "reviewed goal"}, "system"); err != nil {
		t.Fatal(err)
	}
	if err := g.m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	// Resume is refused while the hold stands.
	if _, err := g.s.applyTaskControl(task, "resume"); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("resume with pending initialization: %v", err)
	}
	if _, err := g.s.applyTaskControl(task, "confirm_initialization"); err != nil {
		t.Fatalf("confirm_initialization: %v", err)
	}
	pending, hasGoals, err := g.m.pg.InitializationState(taskRef(t, task).TaskID)
	if err != nil || pending || !hasGoals {
		t.Fatalf("hold not released: pending=%v goals=%v err=%v", pending, hasGoals, err)
	}
	if mode, err := g.s.resumeAdmissionMode(task); err != nil || mode != "resume" {
		t.Fatalf("admission after confirm: %s %v", mode, err)
	}
	// A task with no open goal has nothing to review; the confirm must fail
	// rather than admit a task whose goals were never written.
	empty := g.newTask(t, db.TaskCreateOptions{RequireInitialization: true})
	if _, err := g.m.pg.BeginTaskInitialization(taskRef(t, empty).TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := g.s.applyTaskControl(empty, "confirm_initialization"); !errors.Is(err, db.ErrTaskInitializationPending) {
		t.Fatalf("confirmed a task with no goals: %v", err)
	}
}
