package server

import (
	"testing"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/sandbox"
)

func TestAutoResumeSandboxPausedTask(t *testing.T) {
	m, s, task := newSandboxPauseTestTask(t)
	defer restoreConcurrencySetting(t, m)()
	if err := m.SetConcurrency(false, defaultConcurrencyLimit); err != nil {
		t.Fatal(err)
	}
	s.sandboxMode = sandbox.ModeRequired
	s.sandboxClient = &stubSandboxClient{health: sandbox.HealthResponse{OK: true, Docker: true}}

	s.pauseTaskForSandboxFailure(task.ID, sandbox.ErrRunnerUnavailable)
	if !s.engine.IsPaused(task.ID) {
		t.Fatal("task was not paused")
	}
	s.autoResumeInterruptedTasks()
	if s.engine.IsPaused(task.ID) || task.lifecycleSnapshot().Paused {
		t.Fatal("outage-paused task was not auto-resumed")
	}
	stored, err := m.pg.GetTask(mustTaskID(t, task.ID))
	if err != nil || stored == nil || stored.Paused || stored.PauseCause != "" {
		t.Fatalf("stored task after auto-resume = %+v err=%v", stored, err)
	}
}

func TestAutoResumeLeavesOperatorPause(t *testing.T) {
	m, s, task := newSandboxPauseTestTask(t)
	defer restoreConcurrencySetting(t, m)()
	if err := m.SetConcurrency(false, defaultConcurrencyLimit); err != nil {
		t.Fatal(err)
	}
	s.sandboxMode = sandbox.ModeRequired
	s.sandboxClient = &stubSandboxClient{health: sandbox.HealthResponse{OK: true, Docker: true}}

	if _, err := s.applyTaskControlWithCause(task, "pause", agent.AbortPausedByUser); err != nil {
		t.Fatal(err)
	}
	s.autoResumeInterruptedTasks()
	if !s.engine.IsPaused(task.ID) || !task.lifecycleSnapshot().Paused {
		t.Fatal("operator pause was auto-resumed")
	}
}

func TestAutoResumeThrottleSkipsRecentlyAttempted(t *testing.T) {
	m, s, task := newSandboxPauseTestTask(t)
	defer restoreConcurrencySetting(t, m)()
	if err := m.SetConcurrency(false, defaultConcurrencyLimit); err != nil {
		t.Fatal(err)
	}
	s.sandboxMode = sandbox.ModeRequired
	s.sandboxClient = &stubSandboxClient{health: sandbox.HealthResponse{OK: true, Docker: true}}

	s.pauseTaskForSandboxFailure(task.ID, sandbox.ErrRunnerUnavailable)
	last := map[int64]time.Time{mustTaskID(t, task.ID): time.Now()}
	s.autoResumeInterruptedTasksThrottled(last)
	if !s.engine.IsPaused(task.ID) {
		t.Fatal("throttled task was resumed")
	}
	delete(last, mustTaskID(t, task.ID))
	s.autoResumeInterruptedTasksThrottled(last)
	if s.engine.IsPaused(task.ID) || task.lifecycleSnapshot().Paused {
		t.Fatal("task was not resumed after throttle expired")
	}
}
