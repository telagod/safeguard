package server

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

func dbTaskOptions() db.TaskCreateOptions { return db.TaskCreateOptions{} }

func TestUnconfirmedStopAutoRecoveryRetries(t *testing.T) {
	g := newGateServer(t)
	g.s.ctx = context.Background()
	task := g.newTask(t, dbTaskOptions())
	stub := &receiptSandbox{killErr: errors.New("runner unavailable")}
	g.s.engine.SetSandbox(stub, sandbox.ModeRequired, g.m.dir)
	if _, err := g.s.applyTaskControl(task, "pause"); !errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("pause err = %v, want stop_unconfirmed", err)
	}
	if !g.s.engine.StopUnconfirmed(task.ID) {
		t.Fatal("stop should be unconfirmed")
	}
	stub.killErr = nil
	stub.stopped = true
	if err := g.s.restorePausedStop(task); err != nil {
		t.Fatalf("auto recovery: %v", err)
	}
	if g.s.engine.StopUnconfirmed(task.ID) {
		t.Fatal("stop barrier was not cleared by recovery")
	}
	if got := g.s.resolvedTaskStatus(task); got != "paused" {
		t.Fatalf("status after recovery = %q, want paused", got)
	}
}

func TestForceRecoverClearsStaleTeardownHold(t *testing.T) {
	g := newGateServer(t)
	g.s.ctx = context.Background()
	task := g.newTask(t, dbTaskOptions())
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	if _, err := g.m.pg.Exec(`INSERT INTO sandbox_teardowns(task_id) VALUES ($1)`, tid); err != nil {
		t.Fatal(err)
	}
	if err := g.m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	g.s.engine.paused.Store(task.ID, true)
	g.s.engine.stopUnconfirmed.Store(task.ID, true)
	stub := &receiptSandbox{stopped: true}
	g.s.engine.SetSandbox(stub, sandbox.ModeRequired, g.m.dir)
	if _, err := g.s.forceRecoverTask(task, false); err != nil {
		t.Fatalf("force recover stale teardown: %v", err)
	}
	if g.s.engine.StopUnconfirmed(task.ID) {
		t.Fatal("stale teardown kept the stop barrier closed")
	}
	var count int
	if err := g.m.pg.QueryRow(`SELECT count(*) FROM sandbox_teardowns WHERE task_id=$1`, tid).Scan(&count); err != nil || count != 0 {
		t.Fatalf("teardown rows = %d err=%v", count, err)
	}
}

func TestForceRecoverClearsUnconfirmedStop(t *testing.T) {
	g := newGateServer(t)
	g.s.ctx = context.Background()
	task := g.newTask(t, dbTaskOptions())
	stub := &receiptSandbox{killErr: errors.New("runner unavailable")}
	g.s.engine.SetSandbox(stub, sandbox.ModeRequired, g.m.dir)
	if _, err := g.s.applyTaskControl(task, "pause"); !errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("pause err = %v, want stop_unconfirmed", err)
	}
	res, err := g.s.forceRecoverTask(task, false)
	if err != nil {
		t.Fatalf("force recover: %v", err)
	}
	if res.Status != "paused" || g.s.engine.StopUnconfirmed(task.ID) {
		t.Fatalf("force recover result=%+v stopUnconfirmed=%v", res, g.s.engine.StopUnconfirmed(task.ID))
	}
}
