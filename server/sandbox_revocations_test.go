package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

type revocationAttempt struct {
	id       string
	revision int64
}

type teardownSandbox struct {
	stubSandboxClient
	failID  string
	seen    []revocationAttempt
	observe func(context.Context)
}

func (r *teardownSandbox) Revoke(ctx context.Context, id string, revision int64) (sandbox.RevocationReceipt, error) {
	if r.observe != nil {
		r.observe(ctx)
	}
	r.seen = append(r.seen, revocationAttempt{id, revision})
	if id == r.failID {
		revision--
	}
	return sandbox.RevocationReceipt{Deleted: true, Revision: revision, Consumer: id}, nil
}

func TestSandboxTeardownRecoveryWithoutOutstandingReceipts(t *testing.T) {
	for _, mode := range []string{sandbox.ModeRequired, sandbox.ModeOff} {
		t.Run(mode, func(t *testing.T) {
			g := newGateServer(t)
			task := g.newTask(t, db.TaskCreateOptions{})
			tid := taskRef(t, task).TaskID
			pg := g.m.pg
			if hold, err := pg.BeginSandboxStop(t.Context(), tid, true); err != nil || hold == 0 {
				t.Fatalf("interrupted teardown: %d %v", hold, err)
			}
			if entries, err := pg.PendingSandboxRevocations(t.Context(), tid); err != nil || len(entries) != 0 {
				t.Fatalf("unexpected consumer: %v %v", entries, err)
			}
			// Recovery must recognize a durable hold without a runner. In local
			// mode it must never require one to finish the operation.
			g.s.engine.SetSandbox(nil, mode, g.m.dir)
			g.s.sandboxClient, g.s.sandboxMode = nil, mode
			g.s.restoreTaskRuntimes()
			if g.s.resolvedTaskStatus(task) != "stop_unconfirmed" || !g.s.engine.IsPaused(task.ID) || g.s.engine.Started(task.ID) {
				t.Fatalf("unexpected recovered state: %s", g.s.resolvedTaskStatus(task))
			}
			persisted, err := pg.GetTask(tid)
			if err != nil || persisted == nil || !persisted.Paused {
				t.Fatalf("interrupted task not durably paused: %v %v", persisted, err)
			}
			path := "/api/tasks/" + task.ID
			if mode == sandbox.ModeRequired {
				if code, body := g.do(t, http.MethodDelete, path, "{}"); code != http.StatusServiceUnavailable {
					t.Fatalf("cleanup without runner: %d %v", code, body)
				}
				runner := &teardownSandbox{}
				g.s.engine.SetSandbox(runner, mode, g.m.dir)
				g.s.sandboxClient = runner
			}
			if _, err := g.s.applyTaskControl(task, "pause"); !errors.Is(err, errStopUnconfirmed) {
				t.Fatalf("ordinary pause cleared interrupted cleanup: %v", err)
			}
			if _, err := g.s.applyTaskControl(task, "resume"); !errors.Is(err, errStopUnconfirmed) {
				t.Fatalf("interrupted task resumed: %v", err)
			}
			if code, body := g.do(t, http.MethodDelete, path, "{}"); code != http.StatusOK {
				t.Fatalf("cleanup retry: %d %v", code, body)
			}
			if pending, _, err := pg.SandboxRevocationStatus(tid); err != nil || pending || g.s.engine.StopUnconfirmed(task.ID) {
				t.Fatalf("retry left a hold: %t %v", pending, err)
			}
		})
	}
}

func TestSandboxDeleteDrainsEveryConsumerBeforeCommit(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	derived := "conversation-" + task.ID
	for _, id := range []string{task.ID, derived} {
		if _, err := pg.SandboxDispatchRevision(t.Context(), tid, id); err != nil {
			t.Fatal(err)
		}
	}
	// With only one connection this check also detects a runner call made
	// inside a database transaction.
	pg.SetMaxOpenConns(1)
	runner := &teardownSandbox{failID: derived, observe: func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err := pg.SandboxDispatchRevision(ctx, tid, "late-"+task.ID)
		if !errors.Is(err, db.ErrSandboxRevocationPending) {
			t.Fatalf("teardown admitted dispatch or held connection: %v", err)
		}
	}}
	g.s.engine.SetSandbox(runner, sandbox.ModeRequired, g.m.dir)
	g.s.sandboxClient, g.s.sandboxMode = runner, sandbox.ModeRequired
	path := "/api/tasks/" + task.ID
	if code, body := g.do(t, http.MethodDelete, path, "{}"); code != 503 {
		t.Fatalf("delete: %d %v", code, body)
	}
	pending, err := pg.PendingSandboxRevocations(t.Context(), tid)
	if err != nil || len(pending) != 1 || pending[0].SandboxID != derived || len(runner.seen) != 2 {
		t.Fatalf("lost derived receipt: %v %v, attempts %v", pending, err, runner.seen)
	}
	if _, ok := g.m.Task(task.ID); !ok || !g.s.engine.StopUnconfirmed(task.ID) {
		t.Fatal("unconfirmed cleanup lost task or cleared stop state")
	}
	runner.failID = ""
	if code, body := g.do(t, http.MethodDelete, path, "{}"); code != 200 {
		t.Fatalf("retry: %d %v", code, body)
	}
	if len(runner.seen) != 3 || runner.seen[2].id != derived || runner.seen[2].revision != pending[0].Revision {
		t.Fatalf("unexpected retry: %v", runner.seen)
	}
	deletes := len(runner.deletes)
	if code, body := g.do(t, http.MethodDelete, path, "{}"); code != 200 || len(runner.deletes) != deletes || len(runner.kills) != 0 {
		t.Fatalf("repeated delete touched runner: %d %v", code, body)
	}
}

func TestSandboxArchiveWaitsForDerivedReceipt(t *testing.T) {
	s, task, tid, file := newArchiveSandboxFixture(t)
	derived := "conversation-" + task.ID
	pg := s.m.pg
	if _, err := pg.SandboxDispatchRevision(t.Context(), tid, derived); err != nil {
		t.Fatal(err)
	}
	runner := &teardownSandbox{failID: derived}
	s.sandboxClient = runner
	s.engine.SetSandbox(runner, sandbox.ModeRequired, s.m.dir)
	if _, err := pg.QueueTaskArchive(tid); err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); !errors.Is(err, db.ErrSandboxRevocationPending) {
		t.Fatalf("archive: %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("workspace moved without derived receipt", err)
	}
	if _, err := pg.SandboxDispatchRevision(t.Context(), tid, "late-"+task.ID); !errors.Is(err, db.ErrSandboxRevocationPending) {
		t.Fatalf("dispatch resumed without derived receipt: %v", err)
	}
	// An orphaned hold must be consumed by a successful archive retry.
	if _, err := pg.BeginSandboxStop(t.Context(), tid, true); err != nil {
		t.Fatal(err)
	}
	runner.failID = ""
	job, err := pg.QueueTaskArchive(tid)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	if len(runner.seen) != 2 || runner.seen[0] != runner.seen[1] || len(runner.deletes) != 1 || runner.deletes[0] != task.ID {
		t.Fatalf("unexpected archive cleanup: %v %v", runner.seen, runner.deletes)
	}
	if _, err := pg.QueueTaskArchiveRestore(job.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SandboxDispatchRevision(t.Context(), tid, derived); err != nil {
		t.Fatalf("restored task retained stale hold: %v", err)
	}
}

func TestSandboxPauseRetiresOnlyRegisteredTask(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	old, err := pg.SandboxDispatchRevision(t.Context(), tid, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	derived := "conversation-" + task.ID
	other, err := pg.SandboxDispatchRevision(t.Context(), tid, derived)
	if err != nil {
		t.Fatal(err)
	}
	runner := &teardownSandbox{}
	g.s.engine.SetSandbox(runner, sandbox.ModeRequired, g.m.dir)
	g.s.sandboxClient, g.s.sandboxMode = runner, sandbox.ModeRequired
	if _, err := g.s.applyTaskControl(task, "pause"); err != nil {
		t.Fatal(err)
	}
	if len(runner.seen) != 1 || runner.seen[0].id != task.ID || runner.seen[0].revision <= old || len(runner.kills) != 0 {
		t.Fatalf("pause failed to retire source only: %v %v", runner.seen, runner.kills)
	}
	if _, err := pg.SandboxDispatchRevision(t.Context(), tid, task.ID); !errors.Is(err, db.ErrSandboxRevocationPending) {
		t.Fatalf("dispatch admitted while paused: %v", err)
	}
	if revision, err := pg.SandboxDispatchRevision(t.Context(), tid, derived); err != nil || revision != other {
		t.Fatalf("unrelated consumer retired: %d %v", revision, err)
	}
	// A delayed watcher can finish after the explicit pause and resume.
	if err := g.m.SetTaskPaused(task.ID, false); err != nil {
		t.Fatal(err)
	}
	renewed, err := pg.SandboxDispatchRevision(t.Context(), tid, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.s.engine.confirmStop(task.ID, true); err != nil {
		t.Fatal(err)
	}
	if revision, err := pg.SandboxDispatchRevision(t.Context(), tid, task.ID); err != nil || revision != renewed || len(runner.seen) != 1 || len(runner.kills) != 0 {
		t.Fatalf("delayed watcher affected a replacement: %d %v, stops %v %v", revision, err, runner.seen, runner.kills)
	}
}

func TestRestorePausedStopReusesOnlyCurrentReceipt(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	id := taskRef(t, task).TaskID
	pg := g.m.pg
	if _, err := pg.SandboxDispatchRevision(t.Context(), id, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.m.SetTaskPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	fresh := func(ctx context.Context, r *teardownSandbox) *Server {
		s := &Server{m: g.m, engine: NewEngine(g.m), ctx: ctx}
		s.engine.SetSandbox(r, sandbox.ModeRequired, g.m.dir)
		return s
	}
	runner := &teardownSandbox{}
	s := fresh(t.Context(), runner)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- s.restorePausedStop(task) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if len(runner.seen) != 1 || len(runner.kills) != 0 || s.engine.StopUnconfirmed(task.ID) {
		t.Fatal("concurrent reload duplicated a stop")
	}
	if err := fresh(t.Context(), runner).restorePausedStop(task); err != nil || len(runner.seen) != 1 || len(runner.kills) != 0 {
		t.Fatal("restart repeated a confirmed stop", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stale := fresh(ctx, runner)
	if err := stale.restorePausedStop(task); err == nil || !stale.engine.StopUnconfirmed(task.ID) || len(runner.kills) != 0 {
		t.Fatal("failed receipt lookup must keep the stop unconfirmed", err)
	}
	if err := g.m.SetTaskPaused(task.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SandboxDispatchRevision(t.Context(), id, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := fresh(t.Context(), runner).restorePausedStop(task); err != nil || len(runner.seen) != 1 || len(runner.kills) != 0 {
		t.Fatal("late reload affected a replacement", err)
	}
}

func TestRestorePausedStopNeedsVerificationWithoutSourceReceipt(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	id := taskRef(t, task).TaskID
	pg := g.m.pg
	ctx := t.Context()
	if _, err := pg.SandboxDispatchRevision(ctx, id, "conversation-"+task.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.m.SetTaskPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	hold, err := pg.BeginSandboxStop(ctx, id, true)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pg.PendingSandboxRevocations(ctx, id)
	if err != nil || len(rows) != 1 || rows[0].SandboxID == task.ID {
		t.Fatal("missing derived lease", err)
	}
	if err := pg.ConfirmSandboxRevocation(ctx, rows[0]); err != nil {
		t.Fatal(err)
	}
	if err := pg.AbortSandboxTeardown(ctx, id, hold); err != nil {
		t.Fatal(err)
	}
	s := &Server{m: g.m, engine: NewEngine(g.m), ctx: ctx}
	runner := &receiptSandbox{}
	s.engine.SetSandbox(runner, sandbox.ModeRequired, g.m.dir)
	if err := s.restorePausedStop(task); err == nil || !s.engine.StopUnconfirmed(task.ID) {
		t.Fatal("derived receipt or missing source was treated as a confirmed stop")
	}
	runner.stopped = true
	if err := s.restorePausedStop(task); err != nil || s.engine.StopUnconfirmed(task.ID) {
		t.Fatal("verified legacy stop was rejected", err)
	}
}

type revocationSandbox struct {
	stubSandboxClient
	revoked []revocationAttempt
	stale   bool
}

func (r *revocationSandbox) Revoke(ctx context.Context, id string, revision int64) (sandbox.RevocationReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revoked = append(r.revoked, revocationAttempt{id, revision})
	if r.stale {
		revision--
	}
	return sandbox.RevocationReceipt{Deleted: true, Revision: revision, Consumer: id}, nil
}

func TestRevocationFencesDerivedSandboxesAndStaleReceipts(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	ctx := t.Context()
	runner := &revocationSandbox{stale: true}
	g.s.engine.SetSandbox(runner, sandbox.ModeRequired, g.m.dir)
	g.s.sandboxClient, g.s.sandboxMode = runner, sandbox.ModeRequired
	rt, err := pg.Assets().CreateTaskInterceptRule(tid, "allow", "exact_domain", "allowed.invalid", "fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, consumer := range []string{task.ID, "conversation-" + task.ID} {
		if _, err := pg.SandboxDispatchRevision(ctx, tid, consumer); err != nil {
			t.Fatal(err)
		}
	}
	path := fmt.Sprintf("/api/tasks/%s/intercept-rules/%d", task.ID, rt.ID)
	code, payload := g.do(t, "DELETE", path, "")
	if code != 409 || payload["saved"] != true || payload["revocation_pending"] != true || !g.s.engine.StopUnconfirmed(task.ID) {
		t.Fatalf("stale revocation: %d %+v", code, payload)
	}
	if len(runner.revoked) != 2 {
		t.Fatalf("derived consumers: %v", runner.revoked)
	}
	before, err := pg.PendingSandboxRevocations(ctx, tid)
	if err != nil || len(before) != 2 {
		t.Fatalf("lost revocations: %v %v", before, err)
	}
	if _, err := pg.SandboxDispatchRevision(ctx, tid, "another-"+task.ID); !errors.Is(err, db.ErrSandboxRevocationPending) {
		t.Fatalf("dispatch during revoke: %v", err)
	}
	if _, err := pg.Assets().CreateTaskInterceptRule(tid, "block", "exact_domain", "blocked.invalid", "", true); err != nil {
		t.Fatal(err)
	}
	if err := pg.ConfirmSandboxRevocation(ctx, before[0]); !errors.Is(err, db.ErrSandboxRevocationPending) {
		t.Fatalf("confirmed stale generation: %v", err)
	}
	runner.stale = false
	// A new engine has no in-memory revocation state. It must still be able
	// to find both consumers without waiting for another execution.
	fresh := &Server{m: g.m, engine: NewEngine(g.m), ctx: ctx, sandboxClient: runner, sandboxMode: sandbox.ModeRequired}
	fresh.engine.SetSandbox(runner, sandbox.ModeRequired, g.m.dir)
	if err := fresh.drainPolicyRevocations(0); err != nil {
		t.Fatal(err)
	}
	if len(runner.revoked) != 4 || !task.lifecycleSnapshot().Paused || fresh.engine.StopUnconfirmed(task.ID) {
		t.Fatal("unexpected recovery")
	}
	pending, at, err := pg.SandboxRevocationStatus(tid)
	if pending || at == nil || err != nil {
		t.Fatalf("status: %v %v %v", pending, at, err)
	}
}

func TestSandboxRevocationNarrowingOnly(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	if _, err := pg.SandboxDispatchRevision(t.Context(), tid, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Assets().AddOperatorScope(tid, "subdomain", "unit.invalid", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Assets().CreateTaskInterceptRule(tid, "allow", "exact_domain", "unit.invalid", "", true); err != nil {
		t.Fatal(err)
	}
	if err := pg.SetSetting("worker_public_egress_no_approval", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.SetSetting("worker_public_egress_no_approval", "false") })
	if p, _, err := pg.SandboxRevocationStatus(tid); err != nil || p {
		t.Fatalf("expansion interrupted consumer %v %v", p, err)
	}
	if err := pg.SetSetting("worker_public_egress_no_approval", "false"); err != nil {
		t.Fatal(err)
	}
	if p, _, err := pg.SandboxRevocationStatus(tid); err != nil || !p {
		t.Fatalf("lost public revocation %v %v", p, err)
	}
}
