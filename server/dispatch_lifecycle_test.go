package server

import (
	"errors"
	"strconv"
	"testing"

	"github.com/telagod/safeguard/db"
)

func lifecycleOwner(t *testing.T) (*db.DB, *db.DispatchLease) {
	t.Helper()
	skipWithoutDSN(t)
	dsn, _, err := db.DSN()
	if err != nil {
		t.Fatal(err)
	}
	pg, lease, err := db.OpenForDispatch(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lease.Close(); _ = pg.Close() })
	pg.SetMaxOpenConns(2) // One pinned session and one available checkout.
	return pg, lease
}

func TestDispatchLateTaskCallbacksLeaveSuccessorUnchanged(t *testing.T) {
	old, lease := lifecycleOwner(t)
	row, err := old.CreateTaskWithOptions("handoff", "synthetic", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(row.ID, 10)
	task := &Task{ID: id, ExpID: row.ExplorationID, Status: row.Status, Store: old.Exploration(row.ExplorationID)}
	m := &Manager{pg: old, tasks: map[string]*Task{id: task}}
	if err := m.ApplyTaskPause(id); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyTaskAdmission(id, row.Status, "running", false, "resume", false); err != nil {
		t.Fatal(err)
	}
	lease.Close()
	now, _ := lifecycleOwner(t)
	defer now.DeleteTask(row.ID)
	progress := now.Exploration(row.ExplorationID)
	if err := progress.SavePlanningProgress(t.Context(), db.PlanningSnapshot{Fingerprint: "new"}, "needs_attention", "successor", nil); err != nil {
		t.Fatal(err)
	}
	// Simulate delayed callbacks from a still-running old engine. No
	// engine loops or external providers are started.
	e := NewEngine(m)
	e.dispatchLease = lease
	marker := &settleMarker{active: true, deadline: true}
	e.settling.Store(id, marker)
	e.blockSettlement(task, marker, "lost owner")
	if !e.IsPaused(id) {
		t.Fatal("old engine did not stop locally")
	}
	account := &budgetAccount{}
	e.budgets.Store(id, account)
	e.blockBudgetFailure(id, account)
	if err := m.ApplyTaskPause(id); !errors.Is(err, db.ErrDispatchLost) {
		t.Fatal("stale pause", err)
	}
	if err := m.EnqueueTask(id, "resume"); !errors.Is(err, db.ErrDispatchLost) {
		t.Fatal("stale queue change", err)
	}
	if err := m.applyTaskAdmission(id, task.lifecycleSnapshot(), "running", false, "resume", false, true); !errors.Is(err, db.ErrDispatchLost) {
		t.Fatal("stale reset and admission", err)
	}
	if state := task.lifecycleSnapshot(); state.Paused || state.Queued || state.Status != "running" || task.planResets.Load() != 0 {
		t.Fatal("rejected transaction was published to the task handle")
	}
	var intact bool
	if err := now.QueryRow(`SELECT NOT paused AND NOT queued AND status='running' AND completed_at IS NULL
		AND NOT EXISTS(SELECT 1 FROM activity a WHERE a.exploration_id=t.exploration_id AND a.is_error)
		FROM tasks t WHERE id=$1`, row.ID).Scan(&intact); err != nil || !intact {
		t.Fatal("old callback modified the current task", err)
	}
	if p, err := progress.PlanningProgress(t.Context()); err != nil || p.Reason != "successor" || p.Fingerprint != "new" || p.Failures != 1 {
		t.Fatal("current review overwritten", err)
	}
}
