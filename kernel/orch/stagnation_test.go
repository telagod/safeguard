package orch

import (
	"testing"
	"time"
)

func newWatchdogTestOrch(t *testing.T) (*Orch, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	o := &Orch{
		cfg: Config{
			WorkDir:                 dir,
			StagnationNoProgress:    45 * time.Minute,
			StagnationHardExit:      2 * time.Hour,
			StagnationNudgeInterval: 10 * time.Minute,
			SandboxStallTimeouts:    6,
			SandboxStallWindow:      30 * time.Minute,
			SandboxErrorBurst:       8,
		},
		nowFn: func() time.Time { return now },
	}
	l, err := LoadOrCreateLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	o.ledger = l
	o.stagLastProgress = now
	return o, &now
}

func TestStagnationSoftNudgeThenHardExit(t *testing.T) {
	o, now := newWatchdogTestOrch(t)
	// 44m idle: nothing yet.
	*now = now.Add(44 * time.Minute)
	if exit, nudge := o.checkStagnation(); exit != "" || nudge != "" {
		t.Fatalf("44m idle should be silent, got exit=%q nudge=%q", exit, nudge)
	}
	// 46m idle: soft nudge emitted.
	*now = now.Add(2 * time.Minute)
	exit, nudge := o.checkStagnation()
	if exit != "" || nudge == "" {
		t.Fatalf("46m idle should emit soft nudge, got exit=%q nudge=%q", exit, nudge)
	}
	// Within nudge interval: no repeat nudge.
	*now = now.Add(5 * time.Minute)
	if exit, nudge2 := o.checkStagnation(); exit != "" || nudge2 != "" {
		t.Fatalf("repeat nudge within interval should be suppressed, got exit=%q nudge=%q", exit, nudge2)
	}
	// 2h idle: hard graceful exit.
	*now = time.Date(2026, 1, 1, 14, 1, 0, 0, time.UTC)
	exit, _ = o.checkStagnation()
	if exit != "stagnation" {
		t.Fatalf("2h idle should request stagnation exit, got %q", exit)
	}
	if ok, why := o.GracefulExitRequested(); !ok || why != "stagnation" {
		t.Fatalf("GracefulExitRequested = %v %q", ok, why)
	}
}

func TestStagnationProgressResetsTimers(t *testing.T) {
	o, now := newWatchdogTestOrch(t)
	*now = now.Add(50 * time.Minute)
	if exit, nudge := o.checkStagnation(); exit != "" || nudge == "" {
		t.Fatalf("expected soft nudge at 50m, got %q %q", exit, nudge)
	}
	o.NoteProgress("verified")
	*now = now.Add(30 * time.Minute) // only 30m since progress
	if exit, nudge := o.checkStagnation(); exit != "" || nudge != "" {
		t.Fatalf("progress should reset timers, got exit=%q nudge=%q", exit, nudge)
	}
	if st := o.StagnationSnapshot(); st.ProgressSignals == 0 {
		t.Fatalf("ProgressSignals should be > 0: %+v", st)
	}
}

func TestSandboxStallTimeoutBurstExits(t *testing.T) {
	o, now := newWatchdogTestOrch(t)
	timeoutContent := "Your command timed out after 300 seconds. Below is partial output:\n...\nThe persistent bash shell state was preserved."
	for i := 0; i < 5; i++ {
		o.recordSandboxOutcome(timeoutContent, false)
		*now = now.Add(2 * time.Minute)
	}
	// 5 timeouts is below the 6 threshold.
	if exit, _ := o.checkStagnation(); exit != "" {
		t.Fatalf("5 timeouts should not trip stall, got %q", exit)
	}
	o.recordSandboxOutcome(timeoutContent, false)
	*now = now.Add(1 * time.Minute)
	if exit, _ := o.checkStagnation(); exit != "sandbox_stalled" {
		t.Fatalf("6 timeouts in 30m should trip sandbox_stalled, got %q", exit)
	}
}

func TestSandboxStallBackendErrorBurstExits(t *testing.T) {
	o, now := newWatchdogTestOrch(t)
	for i := 0; i < 8; i++ {
		o.recordSandboxOutcome("runner error: no such container", true)
	}
	*now = now.Add(1 * time.Minute)
	if exit, _ := o.checkStagnation(); exit != "sandbox_stalled" {
		t.Fatalf("8 consecutive backend errors should trip sandbox_stalled, got %q", exit)
	}
}

func TestSuccessfulBashResetsStallAndCountsProgress(t *testing.T) {
	o, now := newWatchdogTestOrch(t)
	timeoutContent := "Your command timed out after 300 seconds. Below is partial output:\nok"
	o.recordSandboxOutcome(timeoutContent, false)
	o.recordSandboxOutcome(timeoutContent, false)
	if st := o.StagnationSnapshot(); st.ConsecTimeouts != 2 {
		t.Fatalf("expected 2 consecutive timeouts, got %+v", st)
	}
	o.recordSandboxOutcome("real output line", false)
	if st := o.StagnationSnapshot(); st.ConsecTimeouts != 0 {
		t.Fatalf("successful bash should reset consecutive timeouts, got %+v", st)
	}
	*now = now.Add(10 * time.Minute)
}
