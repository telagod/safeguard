package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrSandboxRevocationPending = errors.New("sandbox policy revocation is not yet confirmed")

type SandboxRevocation struct {
	TaskID    int64
	SandboxID string
	Revision  int64
}

// CheckSandboxLease is read-only. A heartbeat must never register or
// reactivate a consumer, nor renew a grant after its source is retired.
func (d *DB) CheckSandboxLease(ctx context.Context, consumer string, revision int64) error {
	var valid bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM sandbox_policy_leases p JOIN tasks t ON t.id=p.task_id
 WHERE p.sandbox_id=$1 AND p.revision=$2 AND p.active
 AND (p.revoked_at IS NULL OR p.confirmed_at IS NOT NULL)
 AND t.deleted_at IS NULL AND (t.id::text<>p.sandbox_id OR (NOT t.paused AND NOT t.queued))
 AND NOT EXISTS (SELECT 1 FROM sandbox_teardowns d WHERE d.task_id=t.id))`, consumer, revision).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrSandboxRevocationPending
	}
	return nil
}

// Register before reading a policy. If an edit commits between that read and
// dispatch, the request still carries the older revision and the runner can
// reject it. A preview never registers a consumer.
func (d *DB) SandboxDispatchRevision(ctx context.Context, taskID int64, sandboxID string) (int64, error) {
	if taskID <= 0 || sandboxID == "" {
		return 0, ErrSandboxRevocationPending
	}
	// Registration is a write. A former owner cannot reactivate a retired
	// consumer even if a delayed policy read resumes after takeover.
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var revision int64
	err = tx.QueryRowContext(ctx, `SELECT * FROM sandbox_dispatch_revision($1,$2)`, taskID, sandboxID).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrSandboxRevocationPending
	}
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return revision, nil
}

// BeginSandboxStop marks registered consumers pending before any runner I/O.
// A positive hold is returned only for teardown of a live source task. It
// survives confirmations so a new consumer cannot race file staging or DELETE.
func (d *DB) BeginSandboxStop(ctx context.Context, taskID int64, teardown bool) (int64, error) {
	var hold int64
	err := d.QueryRowContext(ctx, `SELECT begin_sandbox_stop($1,$2)`, taskID, teardown).Scan(&hold)
	return hold, err
}

// AbortSandboxTeardown does not clear unconfirmed revocations. A successful
// delete/archive clears all holds, including those left by a crashed panel.
func (d *DB) AbortSandboxTeardown(ctx context.Context, taskID, hold int64) error {
	_, err := d.ExecContext(ctx, `DELETE FROM sandbox_teardowns WHERE task_id=$1 AND id=$2`, taskID, hold)
	return err
}

func (d *DB) PendingSandboxTeardowns(ctx context.Context) ([]int64, error) {
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT task_id FROM sandbox_teardowns ORDER BY task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (d *DB) PendingSandboxRevocations(ctx context.Context, taskID int64) ([]SandboxRevocation, error) {
	rows, err := d.QueryContext(ctx, `SELECT task_id,sandbox_id,revision FROM sandbox_policy_leases WHERE
 revoked_at IS NOT NULL AND confirmed_at IS NULL AND ($1::bigint=0 OR task_id=$1) ORDER BY task_id,sandbox_id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SandboxRevocation
	for rows.Next() {
		var entry SandboxRevocation
		if err := rows.Scan(&entry.TaskID, &entry.SandboxID, &entry.Revision); err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func (d *DB) ConfirmSandboxRevocation(ctx context.Context, r SandboxRevocation) error {
	// Two panels may obtain the same receipt. A duplicate is valid only
	// until reactivation, even though the next dispatch uses this revision.
	res, err := d.ExecContext(ctx, `UPDATE sandbox_policy_leases SET active=false,confirmed_at=COALESCE(confirmed_at,clock_timestamp())
 WHERE task_id=$1 AND sandbox_id=$2 AND revision=$3 AND revoked_at IS NOT NULL
 AND (confirmed_at IS NULL OR NOT active)`, r.TaskID, r.SandboxID, r.Revision)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrSandboxRevocationPending
	}
	return nil
}

func (d *DB) SandboxRevocationStatus(id int64) (pending bool, confirmed *time.Time, err error) {
	return d.SandboxRevocationStatusContext(context.Background(), id)
}

func (d *DB) SandboxRevocationStatusContext(ctx context.Context, id int64) (pending bool, confirmed *time.Time, err error) {
	err = d.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sandbox_policy_leases WHERE task_id=$1 AND revoked_at IS NOT NULL AND confirmed_at IS NULL)
 OR EXISTS(SELECT 1 FROM sandbox_teardowns WHERE task_id=$1),
 (SELECT max(confirmed_at) FROM sandbox_policy_leases WHERE task_id=$1)`, id).Scan(&pending, &confirmed)
	return
}

// PausedSandboxReceipt is for startup recovery only. Serialize with task
// resume and policy changes, then read the current lease in a fresh snapshot.
// A reactivated consumer can retain the old timestamps and revision, so the
// inactive bit as well as both receipt timestamps are required.
func (d *DB) PausedSandboxReceipt(ctx context.Context, id int64) (bool, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var task int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM tasks
 WHERE id=$1 AND deleted_at IS NULL AND paused AND NOT queued FOR SHARE`, id).Scan(&task)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrSandboxRevocationPending
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT lock_sandbox_policy($1,true)`, task); err != nil {
		return false, err
	}
	var confirmed, pending bool
	err = tx.QueryRowContext(ctx, `SELECT
 EXISTS (SELECT 1 FROM sandbox_policy_leases p
         WHERE p.task_id=$1 AND p.sandbox_id=p.task_id::text AND p.revision>0 AND NOT p.active
           AND p.revoked_at IS NOT NULL AND p.confirmed_at IS NOT NULL),
 EXISTS (SELECT 1 FROM sandbox_policy_leases WHERE task_id=$1 AND revoked_at IS NOT NULL AND confirmed_at IS NULL)
 OR EXISTS (SELECT 1 FROM sandbox_teardowns WHERE task_id=$1)`, task).Scan(&confirmed, &pending)
	if err != nil {
		return false, err
	}
	if pending {
		// The versioned watcher or cleanup retry owns the outstanding work.
		return false, ErrSandboxRevocationPending
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return confirmed, nil
}

// ClearSandboxTeardowns removes stale delete/archive holds for one task after
// its sandbox stop has been confirmed. Callers must verify no delete/archive is
// currently active and no policy revocation is still pending.
func (d *DB) ClearSandboxTeardowns(ctx context.Context, taskID int64) error {
	if taskID <= 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `DELETE FROM sandbox_teardowns WHERE task_id=$1`, taskID)
	return err
}
