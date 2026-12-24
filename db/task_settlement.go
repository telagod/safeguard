package db

import (
	"context"
	"database/sql"
	"errors"
)

var ErrTaskInitializationPending = errors.New("task initialization is incomplete; review before resuming")

// TaskWorkSnapshot reads the settlement revision and bootstrap evidence
// together. The revision is a fence for a decision, not a run counter.
type TaskWorkSnapshot struct {
	Revision              int64
	InitializationPending bool
	HasGoals              bool
}

func (d *DB) TaskWorkSnapshot(ctx context.Context, id int64) (TaskWorkSnapshot, error) {
	var state TaskWorkSnapshot
	err := d.QueryRowContext(ctx, `SELECT COALESCE(work_revision,0),COALESCE(initialization_pending,false),
 EXISTS(SELECT 1 FROM exploration_nodes WHERE exploration_id=t.exploration_id AND kind='goal')
 FROM tasks t WHERE id=$1 AND deleted_at IS NULL`, id).Scan(&state.Revision, &state.InitializationPending, &state.HasGoals)
	return state, err
}

// InitializationState distinguishes an interrupted startup from a task
// intentionally created without a planner. Partial goal writes do not count
// as a receipt for completed initialization.
func (d *DB) InitializationState(id int64) (pending bool, hasGoals bool, err error) {
	state, err := d.TaskWorkSnapshot(context.Background(), id)
	return state.InitializationPending, state.HasGoals, err
}

// BeginTaskInitialization serializes decomposers across admissions. Attempts
// are retired by a durable pause, queue, terminal transition or confirmation.
// A crashed or partially written attempt is never silently claimed as ready.
func (d *DB) BeginTaskInitialization(id int64) (int64, error) {
	var attempt int64
	const begin = `UPDATE tasks t SET initialization_pending=true,
 work_revision=COALESCE(work_revision,0)+1,initialization_attempt=COALESCE(work_revision,0)+1
 WHERE id=$1 AND deleted_at IS NULL AND NOT paused AND NOT queued
 AND status NOT IN ('done','failed','timeout') AND initialization_attempt IS NULL
 AND initialization_pending IS DISTINCT FROM FALSE
 AND NOT EXISTS(SELECT 1 FROM exploration_nodes WHERE exploration_id=t.exploration_id AND kind='goal')
 AND NOT EXISTS(SELECT 1 FROM sandbox_teardowns WHERE task_id=t.id)
 AND NOT EXISTS(SELECT 1 FROM sandbox_policy_leases WHERE task_id=t.id AND revoked_at IS NOT NULL AND confirmed_at IS NULL)
 RETURNING initialization_attempt`
	err := d.CommitTaskTransition(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(begin, id).Scan(&attempt)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrTaskInitializationPending
	}
	if err != nil {
		return 0, err
	}
	return attempt, nil
}

// Goal insertion advances work_revision once per goal. Any other work
// change, even edit followed by undo, invalidates this particular receipt.
func (d *DB) ConfirmTaskInitialization(id, attempt int64, submitted int) error {
	if attempt < 1 || submitted < 1 {
		return ErrTaskInitializationPending
	}
	res, err := d.execDispatch(`UPDATE tasks t SET initialization_pending=false
 WHERE id=$1 AND deleted_at IS NULL AND NOT paused AND NOT queued
 AND status NOT IN ('done','failed','timeout') AND initialization_pending
 AND initialization_attempt=$2 AND work_revision=$2::bigint+$3::bigint
 AND (SELECT COUNT(*) FROM exploration_nodes WHERE exploration_id=t.exploration_id AND kind='goal' AND state='open')=$3
 AND NOT EXISTS(SELECT 1 FROM sandbox_teardowns WHERE task_id=t.id)
 AND NOT EXISTS(SELECT 1 FROM sandbox_policy_leases WHERE task_id=t.id AND revoked_at IS NOT NULL AND confirmed_at IS NULL)`, id, attempt, submitted)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrTaskInitializationPending
	}
	return nil
}

// ConfirmReviewedInitialization is the operator's recovery path out of an
// interrupted startup whose goals were written but never confirmed: it releases
// the initialization hold when at least one open goal exists, so the task can be
// resumed. It never rewrites goals or the work revision.
func (d *DB) ConfirmReviewedInitialization(id int64) error {
	if id <= 0 {
		return ErrTaskInitializationPending
	}
	res, err := d.execDispatch(`UPDATE tasks t SET initialization_pending=false, initialization_attempt=NULL
 WHERE id=$1 AND deleted_at IS NULL AND status NOT IN ('done','failed','timeout')
 AND (initialization_pending OR initialization_attempt IS NOT NULL)
 AND EXISTS(SELECT 1 FROM exploration_nodes n WHERE n.exploration_id=t.exploration_id AND n.kind='goal' AND n.state='open')
 AND NOT EXISTS (SELECT 1 FROM sandbox_policy_leases WHERE task_id=t.id AND revoked_at IS NOT NULL AND confirmed_at IS NULL)
 AND NOT EXISTS (SELECT 1 FROM sandbox_teardowns WHERE task_id=t.id)`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrTaskInitializationPending
	}
	return nil
}

func (d *DB) TaskWorkRevision(taskID int64) (int64, error) {
	var rev int64
	err := d.QueryRow(`SELECT COALESCE(work_revision,0) FROM tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&rev)
	return rev, err
}

// SettleTaskIfCurrent is a single compare-and-set. All reads that informed
// the terminal decision are bounded by the caller's captured work revision.
func (d *DB) SettleTaskIfCurrent(id, revision int64, status, endReason string) (bool, error) {
	if status != "done" && status != "timeout" && status != "failed" {
		return false, errors.New("invalid terminal state")
	}
	res, err := d.execDispatch(`UPDATE tasks t SET status=$3,completed_at=COALESCE(completed_at,now()),end_reason=$4
 WHERE id=$1 AND COALESCE(work_revision,0)=$2 AND deleted_at IS NULL AND NOT paused AND NOT queued
 AND status NOT IN ('done','failed','timeout')
 AND NOT EXISTS (SELECT 1 FROM sandbox_policy_leases WHERE task_id=t.id AND revoked_at IS NOT NULL AND confirmed_at IS NULL)
 AND NOT EXISTS (SELECT 1 FROM sandbox_teardowns WHERE task_id=t.id)
 AND ($3<>'done' OR (
   NOT COALESCE(initialization_pending,false)
   AND NOT EXISTS (SELECT 1 FROM exploration_nodes n WHERE n.exploration_id=t.exploration_id
      AND ((n.kind='goal' AND n.state='open') OR (n.kind='intent' AND n.state IN ('open','running'))))
   AND (t.task_mode<>'coverage' OR NOT EXISTS
      (SELECT 1 FROM coverage_frontier WHERE task_id=t.id AND NOT requires_device AND state IN ('untested','running')))
 ))`, id, revision, status, endReason)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
