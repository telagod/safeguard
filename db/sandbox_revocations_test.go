package db

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPausedSandboxReceiptRequiresCurrentSourceAndNoPendingWork(t *testing.T) {
	d := openTargetDB(t)
	task := targetTask(t, d, TaskCreateOptions{})
	id := strconv.FormatInt(task.ID, 10)
	ctx := t.Context()
	for _, consumer := range []string{id, "conversation-" + id} {
		if _, err := d.SandboxDispatchRevision(ctx, task.ID, consumer); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.SetPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	hold, err := d.BeginSandboxStop(ctx, task.ID, true)
	if err != nil || hold == 0 {
		t.Fatal("teardown", err)
	}
	rows, err := d.PendingSandboxRevocations(ctx, task.ID)
	if err != nil || len(rows) != 2 || rows[0].SandboxID != id {
		t.Fatal("expected source and conversation", err)
	}
	if err := d.ConfirmSandboxRevocation(ctx, rows[0]); err != nil {
		t.Fatal(err)
	}
	unknown := func() {
		t.Helper()
		if ok, err := d.PausedSandboxReceipt(ctx, task.ID); ok || !errors.Is(err, ErrSandboxRevocationPending) {
			t.Fatalf("expected a blocked recovery, got %t %v", ok, err)
		}
	}
	unknown()
	if err := d.ConfirmSandboxRevocation(ctx, rows[1]); err != nil {
		t.Fatal(err)
	}
	unknown() // A hold outlives even the final receipt.
	if err := d.AbortSandboxTeardown(ctx, task.ID, hold); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.PausedSandboxReceipt(ctx, task.ID); !ok || err != nil {
		t.Fatalf("lost confirmed receipt: %t %v", ok, err)
	}
	if err := d.SetPaused(task.ID, false); err != nil {
		t.Fatal(err)
	}
	unknown() // A live task cannot reuse a historical pause.
	if rev, err := d.SandboxDispatchRevision(ctx, task.ID, id); err != nil || rev != rows[0].Revision {
		t.Fatal("reactivation", err)
	}
	if err := d.SetPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.PausedSandboxReceipt(ctx, task.ID); ok || err != nil {
		t.Fatal("reactivation retained old receipt authority", err)
	}
	if _, err := d.BeginSandboxStop(ctx, task.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := d.ConfirmSandboxRevocation(ctx, rows[0]); !errors.Is(err, ErrSandboxRevocationPending) {
		t.Fatal("old receipt accepted after a new stop", err)
	}
	unknown()
}

// The narrowing statement has already scanned the leases, but is uncommitted.
// Neither a first dispatch nor reactivating a retired row may read old policy.
func TestSandboxDispatchWaitsForNarrowing(t *testing.T) {
	d := openTargetDB(t)
	task := targetTask(t, d, TaskCreateOptions{})
	unrelated := targetTask(t, d, TaskCreateOptions{})
	ctx := t.Context()
	id := strconv.FormatInt(task.ID, 10)
	if _, err := d.SandboxDispatchRevision(ctx, task.ID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := d.BeginSandboxStop(ctx, task.ID, false); err != nil {
		t.Fatal(err)
	}
	pending, err := d.PendingSandboxRevocations(ctx, task.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("stop: %v %v", pending, err)
	}
	if err := d.ConfirmSandboxRevocation(ctx, pending[0]); err != nil {
		t.Fatal(err)
	}
	if err := d.ConfirmSandboxRevocation(ctx, pending[0]); err != nil {
		t.Fatalf("duplicate before reactivation: %v", err)
	}
	for _, edit := range []string{"task", "global"} {
		t.Run(edit, func(t *testing.T) {
			tx, err := d.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if edit == "task" {
				_, err = tx.Exec(`INSERT INTO task_intercept_rules (task_id, enabled, action, kind, pattern)
					VALUES ($1,true,'block','exact_domain','retired.invalid')`, task.ID)
			} else {
				_, err = tx.Exec(`INSERT INTO settings(key,value) VALUES ('worker_public_egress_no_approval','true')
					ON CONFLICT(key) DO UPDATE SET value='true'`)
				if err == nil {
					_, err = tx.Exec(`UPDATE settings SET value='false' WHERE key='worker_public_egress_no_approval'`)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if edit == "task" {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if _, err := d.SandboxDispatchRevision(ctx, unrelated.ID, strconv.FormatInt(unrelated.ID, 10)); err != nil {
					t.Fatalf("unrelated task blocked by local edit: %v", err)
				}
			}
			for _, consumer := range []string{id, "derived-" + id} {
				dispatch, err := d.Begin()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := dispatch.Exec(`SET LOCAL lock_timeout='150ms'`); err != nil {
					dispatch.Rollback()
					t.Fatal(err)
				}
				var revision int64
				err = dispatch.QueryRow(`SELECT * FROM sandbox_dispatch_revision($1,$2)`, task.ID, consumer).Scan(&revision)
				dispatch.Rollback()
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
					t.Fatalf("%s: expected lock timeout, got revision=%d err=%v", consumer, revision, err)
				}
			}
		})
	}
	if _, err := d.SandboxDispatchRevision(ctx, task.ID, id); err != nil {
		t.Fatal(err)
	}
	if err := d.ConfirmSandboxRevocation(ctx, pending[0]); !errors.Is(err, ErrSandboxRevocationPending) {
		t.Fatalf("duplicate accepted after reactivation: %v", err)
	}
}

func TestSandboxNarrowingUsesApprovalNotSource(t *testing.T) {
	d := openTargetDB(t)
	task := targetTask(t, d, TaskCreateOptions{})
	if _, err := d.SandboxDispatchRevision(t.Context(), task.ID, strconv.FormatInt(task.ID, 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Assets().AddOperatorScope(task.ID, "subdomain", "only-while-approved.invalid", "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE task_scope SET approved_by_operator=false WHERE task_id=$1 AND source='manual'`, task.ID); err != nil {
		t.Fatal(err)
	}
	if pending, _, err := d.SandboxRevocationStatus(task.ID); err != nil || !pending {
		t.Fatalf("operator approval removed without revocation: pending=%t err=%v", pending, err)
	}
}

// Reverse ordering: a narrowing transaction which started before registration
// committed must see the newly committed lease in its post-lock UPDATE.
func TestSandboxNarrowingSeesConcurrentRegistration(t *testing.T) {
	d := openTargetDB(t)
	task := targetTask(t, d, TaskCreateOptions{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dispatch, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dispatch.Rollback()
	id := strconv.FormatInt(task.ID, 10)
	var revision int64
	if err := dispatch.QueryRow(`SELECT * FROM sandbox_dispatch_revision($1,$2)`, task.ID, id).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	edit, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer edit.Rollback()
	var pid int
	if err := edit.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := edit.ExecContext(ctx, `INSERT INTO task_intercept_rules (task_id, enabled, action, kind, pattern)
			VALUES ($1,true,'block','exact_domain','retired.invalid')`, task.ID)
		done <- err
	}()
	for {
		var blocked bool
		if err := dispatch.QueryRowContext(ctx, `SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))`, pid).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("narrowing completed before registration committed: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := dispatch.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(); err != nil {
		t.Fatal(err)
	}
	pending, err := d.PendingSandboxRevocations(ctx, task.ID)
	if err != nil || len(pending) != 1 || pending[0].Revision <= revision {
		t.Fatalf("missed registration: %v %v", pending, err)
	}
}

func TestSandboxTeardownHoldsOutliveConfirmations(t *testing.T) {
	d := openTargetDB(t)
	task := targetTask(t, d, TaskCreateOptions{})
	id := strconv.FormatInt(task.ID, 10)
	ctx := t.Context()
	for _, consumer := range []string{id, "derived-" + id} {
		if _, err := d.SandboxDispatchRevision(ctx, task.ID, consumer); err != nil {
			t.Fatal(err)
		}
	}
	hold, err := d.BeginSandboxStop(ctx, task.ID, true)
	if err != nil || hold == 0 {
		t.Fatalf("hold: %d %v", hold, err)
	}
	pending, err := d.PendingSandboxRevocations(ctx, task.ID)
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending: %v %v", pending, err)
	}
	second, err := d.BeginSandboxStop(ctx, task.ID, true)
	if err != nil || second == hold {
		t.Fatalf("second hold: %d %v", second, err)
	}
	for _, entry := range pending {
		if err := d.ConfirmSandboxRevocation(ctx, entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.AbortSandboxTeardown(ctx, task.ID, second); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SandboxDispatchRevision(ctx, task.ID, "new-"+id); !errors.Is(err, ErrSandboxRevocationPending) {
		t.Fatalf("concurrent teardown released: %v", err)
	}
	if err := d.AbortSandboxTeardown(ctx, task.ID, hold); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SandboxDispatchRevision(ctx, task.ID, "new-"+id); err != nil {
		t.Fatal(err)
	}
}
