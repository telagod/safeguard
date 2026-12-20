package db

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestDispatchHandoffDoesNotRecoverSuccessorWork(t *testing.T) {
	dsn := scratchDSN(t, fmt.Sprintf("owner_%x", time.Now().UnixNano()))
	ctx := t.Context()
	open := func() (*DB, *DispatchLease) {
		t.Helper()
		d, l, err := OpenForDispatch(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close(); _ = d.Close() })
		return d, l
	}
	old, lease := open()
	if _, err := old.InitializeScheduler(ctx, true); err != nil {
		t.Fatal(err)
	}
	if d, l, err := OpenForDispatch(ctx, dsn); !errors.Is(err, ErrDispatchBusy) {
		if l != nil {
			l.Close()
		}
		if d != nil {
			_ = d.Close()
		}
		t.Fatalf("duplicate active panel: %v", err)
	}
	previous, _ := triggerInputFixture(t, old)
	// The old process has not yet observed that its pinned session lost the
	// lock. Its pool still works and its scheduler may be waiting to initialize.
	if _, err := lease.conn.ExecContext(ctx, `SELECT pg_advisory_unlock_all()`); err != nil {
		t.Fatal(err)
	}
	next, owner := open()
	if owner.epoch <= lease.epoch {
		t.Fatal("takeover did not advance the database epoch")
	}
	if _, err := next.InitializeScheduler(ctx, true); err != nil {
		t.Fatal(err)
	}
	fresh, _ := triggerInputFixture(t, next)
	past := time.Now().UTC().Add(-time.Minute)
	job, err := next.CreateScheduledJob(&ScheduledJob{Name: "receipt", GoalTemplate: "fixture", Enabled: true, VerifyFunnel: true, IntervalMinutes: 120, NextRunAt: &past})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := next.ClaimDueScheduledJobs(1)
	if err != nil || len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Fatal("successor could not claim", err)
	}
	if _, err := old.InitializeScheduler(ctx, true); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale recovery ran: %v", err)
	}
	if _, err := old.ClaimDueScheduledJobs(1); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale claim: %v", err)
	}
	if _, err := old.ClaimRealtimeDeliveries(ctx, 1, 1, time.Minute); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale notification claim: %v", err)
	}
	if _, err := old.ClaimDigestBatch(ctx, 1, 1, time.Minute); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale digest claim: %v", err)
	}
	if err := old.FinishTriggerDeliveries(fresh.DeliveryIDs, "failed", "stale_callback", 0); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale trigger callback: %v", err)
	}
	if _, err := old.SandboxDispatchRevision(ctx, job.ID, "synthetic"); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale registration: %v", err)
	}
	if err := old.RecoverTaskArchiveJobs(); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale archive recovery: %v", err)
	}
	if _, err := old.CreateTaskWithOptions("synthetic", "no work", TaskCreateOptions{}); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale task creation: %v", err)
	}
	if _, _, err := old.AdvanceTriggerCursor("last_taskcreate_id", "0", "1", nil); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale cursor: %v", err)
	}
	if _, err := old.RecordTriggerInput(ctx, fresh); !errors.Is(err, ErrDispatchLost) {
		t.Fatalf("stale input: %v", err)
	}
	if _, err := next.InitializeScheduler(ctx, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		in     TriggerInput
		reason string
	}{{previous, "interrupted_before_input"}, {fresh, "awaiting_input"}} {
		rows, err := next.ListTriggerDeliveries(c.in.AgentKey, 0, 4)
		if err != nil || len(rows) != 1 || rows[0].Reason != c.reason {
			t.Errorf("want %s, got %+v: %v", c.reason, rows, err)
		}
	}
	if runs, err := next.ListScheduledJobRuns(job.ID, 2); err != nil || len(runs) != 1 || runs[0].Status != "claimed" {
		t.Fatalf("successor reservation changed: %+v %v", runs, err)
	}
	if _, err := next.RecordTriggerInput(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if err := owner.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchEpochWaitsForPriorTransaction(t *testing.T) {
	dsn := scratchDSN(t, fmt.Sprintf("barrier_%x", time.Now().UnixNano()))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d, old, err := OpenForDispatch(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	defer old.Close()
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var holder int
	if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&holder); err != nil {
		t.Fatal(err)
	}
	old.Close()
	next, err := d.AcquireDispatchLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	result := make(chan error, 1)
	go func() { result <- next.activate(ctx) }()
	// Verify that this transaction really blocks takeover, without relying
	// on a particular goroutine schedule or a fixed sleep.
	for {
		select {
		case err := <-result:
			t.Fatalf("takeover bypassed pending write: %v", err)
		default:
		}
		var blocked bool
		err := d.QueryRowContext(ctx, `SELECT $1::int=ANY(pg_blocking_pids($2))`, holder, next.pid).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if next.epoch <= old.epoch {
		t.Fatal("missing epoch transition")
	}
}

func TestDispatchConcurrentCheckClosesPermanently(t *testing.T) {
	dsn := scratchDSN(t, fmt.Sprintf("checks_%x", time.Now().UnixNano()))
	d, l, err := OpenForDispatch(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	defer l.Close()
	for _, live := range []bool{true, false} {
		if !live {
			if _, err := l.conn.ExecContext(t.Context(), "SELECT pg_advisory_unlock_all()"); err != nil {
				t.Fatal(err)
			}
		}
		start := make(chan struct{})
		var g sync.WaitGroup
		for range 80 {
			g.Go(func() {
				<-start
				if err := l.Check(); live != (err == nil) {
					t.Errorf("live=%t check=%v", live, err)
				}
			})
		}
		close(start)
		g.Wait()
	}
}
