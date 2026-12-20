package server

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

type receiptSandbox struct {
	stubSandboxClient
	killErr error
	stopped bool
}

func (r *receiptSandbox) Kill(context.Context, string) (sandbox.KillResponse, error) {
	return sandbox.KillResponse{Killed: r.stopped}, r.killErr
}

func TestUnconfirmedStopIsDurablyPausedAndRetryable(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	ctl := "/api/tasks/" + task.ID + "/control"
	stub := &receiptSandbox{killErr: errors.New("blocked")}
	g.s.engine.SetSandbox(stub, sandbox.ModeRequired, g.m.dir)
	for _, action := range []string{"pause", "resume", "resume_planning", "pause"} {
		code, body := g.do(t, "POST", ctl, `{"action":"`+action+`"}`)
		if code != 409 || body["status"] != "stop_unconfirmed" || body["paused"] != true {
			t.Fatalf("%s: got %d %v", action, code, body)
		}
		if !task.lifecycleSnapshot().Paused || !g.s.engine.IsPaused(task.ID) || g.s.resolvedTaskStatus(task) != "stop_unconfirmed" {
			t.Fatal("task was released after an unconfirmed stop")
		}
		var paused bool
		if err := g.m.pg.QueryRow("SELECT paused FROM tasks WHERE id=$1", task.ID).Scan(&paused); err != nil || !paused {
			t.Fatalf("pause not persisted: %t, %v", paused, err)
		}
		stub.killErr = nil // A 200 with an empty receipt must also fail.
	}
	stub.stopped = true
	code, body := g.do(t, "POST", ctl, `{"action":"pause"}`)
	if code != 200 || body["status"] != "paused" || !task.lifecycleSnapshot().Paused || g.s.engine.StopUnconfirmed(task.ID) {
		t.Fatalf("retry failed %d %v", code, body)
	}
}

func TestTaskStopWaitsForInFlightWork(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	if !g.s.engine.beginTaskOperation(task.ID) {
		t.Fatal("operation rejected")
	}
	ctl := "/api/tasks/" + task.ID + "/control"
	code, body := g.do(t, "POST", ctl, `{"action":"pause"}`)
	if code != 200 || body["status"] != "stopping" || g.s.resolvedTaskStatus(task) != "stopping" {
		t.Fatalf("pause prematurely confirmed: %d %v", code, body)
	}
	if code, _ = g.do(t, "POST", ctl, `{"action":"resume"}`); code == 200 {
		t.Fatal("resumed during drain")
	}
	g.s.engine.decInflight(task.ID)
	if got := g.s.resolvedTaskStatus(task); got != "paused" {
		t.Fatalf("state after drain: %s", got)
	}
}

func TestDeleteCleanupErrorKeepsTaskForRetry(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	stub := &archiveSandboxClient{deleteFn: func(context.Context, string) error { return errors.New("synthetic cleanup error") }}
	g.s.sandboxMode = sandbox.ModeRequired
	g.s.sandboxClient = stub
	g.s.engine.SetSandbox(stub, sandbox.ModeRequired, g.m.dir)
	path := "/api/tasks/" + task.ID
	if code, body := g.do(t, http.MethodDelete, path, "{}"); code != 503 {
		t.Fatalf("unexpected delete %d %v", code, body)
	}
	if _, ok := g.m.Task(task.ID); !ok || g.s.engine.IsDeleting(task.ID) || !g.s.engine.IsPaused(task.ID) {
		t.Fatal("cleanup error did not leave a retryable pause")
	}
	var count int
	if err := g.m.pg.QueryRow("SELECT count(*) FROM tasks WHERE id=$1 AND deleted_at IS NULL", task.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("task missing: %d %v", count, err)
	}
	stub.deleteFn = func(context.Context, string) error { return nil }
	if code, body := g.do(t, http.MethodDelete, path, "{}"); code != 200 {
		t.Fatalf("retry: %d %v", code, body)
	}
}

func TestFailedRunnerAdmissionCannotWakePausedLoops(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	if err := g.m.SetTaskStatus(task.ID, "running"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.s.applyTaskControl(task, "pause"); err != nil {
		t.Fatal(err)
	}
	// Force the resume path of a previously admitted task, not first-run bootstrap.
	task.updateLifecycle(func(st *taskLifecycleState) { st.FirstRunAt = 1 })
	on, lim := g.m.ConcurrencyLimit()
	defer g.m.SetConcurrency(on, lim)
	if err := g.m.SetConcurrency(false, defaultConcurrencyLimit); err != nil {
		t.Fatal(err)
	}
	stub := &stubSandboxClient{healthEr: sandbox.ErrRunnerUnavailable}
	g.s.sandboxClient, g.s.sandboxMode = stub, sandbox.ModeRequired
	g.s.engine.SetSandbox(stub, sandbox.ModeRequired, g.m.dir)
	g.s.engine.started.Store(task.ID, true)
	defer g.s.engine.started.Delete(task.ID)
	if _, err := g.s.applyTaskControl(task, "resume"); err == nil {
		t.Fatal("runner failure acknowledged as running")
	}
	if !task.lifecycleSnapshot().Paused || !g.s.engine.IsPaused(task.ID) || g.s.occupiesConcurrencySlot(task) {
		t.Fatal("runner failure lifted a barrier or consumed a slot")
	}
}
