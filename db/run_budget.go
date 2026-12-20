package db

import (
	"context"
	"database/sql"
	"errors"
)

// RunBudget is a compact checkpoint, not a second copy of usage events.
// Spent excludes reservations still in flight. Unconfirmed reservations are
// never reclaimed on startup, even when the policy changes.
type RunBudget struct {
	Revision, InFlight                                                      int64
	ReservedTokens, ReservedTurns                                           int64
	SpentTokens, SpentTurns                                                 int64
	DetailTokens, DetailTurns                                               int64
	ExcessTokens, ExcessTurns, ExcessRuns                                   int64
	FinalPending                                                            bool
	CostTracked                                                             bool
	ReservedCostMicros, SpentCostMicros, DetailCostMicros, ExcessCostMicros int64
}

var ErrRunBudgetConflict = errors.New("task budget checkpoint changed or task no longer active")

func (d *DB) LoadRunBudget(ctx context.Context, id int64) (RunBudget, error) {
	var b RunBudget
	err := d.QueryRowContext(ctx, `SELECT revision,in_flight,reserved_tokens,reserved_turns,
 spent_tokens,spent_turns,detail_tokens,detail_turns,excess_tokens,excess_turns,excess_runs,final_pending,
 spent_cost_micros IS NOT NULL,COALESCE(spent_cost_micros,0),reserved_cost_micros,detail_cost_micros,excess_cost_micros
 FROM task_run_budgets WHERE task_id=$1`, id).Scan(&b.Revision, &b.InFlight, &b.ReservedTokens, &b.ReservedTurns,
		&b.SpentTokens, &b.SpentTurns, &b.DetailTokens, &b.DetailTurns, &b.ExcessTokens, &b.ExcessTurns, &b.ExcessRuns, &b.FinalPending,
		&b.CostTracked, &b.SpentCostMicros, &b.ReservedCostMicros, &b.DetailCostMicros, &b.ExcessCostMicros)
	if errors.Is(err, sql.ErrNoRows) {
		return RunBudget{}, nil
	}
	return b, err
}

// ReserveRunBudget fences stale snapshots. Take the task lock before touching
// the budget row, in the same order as pause, archive, and terminal updates.
// A missing row is only valid on the first reservation.
func (d *DB) ReserveRunBudget(ctx context.Context, id, revision, tokens, turns, spentTokens, spentTurns int64, final bool) error {
	return d.ReserveRunBudgetWithCost(ctx, id, revision, tokens, turns, spentTokens, spentTurns, final, 0, nil)
}

// ReserveRunBudgetWithCost turns on lifetime cost tracking at first use.
// Passing nil for the imported floor is valid only for an unpriced task.
func (d *DB) ReserveRunBudgetWithCost(ctx context.Context, id, revision, tokens, turns, spentTokens, spentTurns int64, final bool, heldCost int64, spentCost *int64) error {
	if revision < 0 || tokens < 0 || turns < 0 || spentTokens < 0 || spentTurns < 0 ||
		heldCost < 0 || (spentCost == nil && heldCost != 0) || (spentCost != nil && *spentCost < 0) {
		return ErrRunBudgetConflict
	}
	const active = `WITH active AS (
 SELECT id FROM tasks WHERE id=$1 AND deleted_at IS NULL AND NOT paused AND NOT queued
 AND status NOT IN ('done','failed','timeout') AND initialization_pending IS NOT TRUE FOR SHARE
) `
	// Hold the current owner's epoch through the reservation commit. A
	// takeover sees any unresolved hold and cannot issue a replacement.
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var res sql.Result
	if revision == 0 {
		res, err = tx.ExecContext(ctx, active+`INSERT INTO task_run_budgets
 (task_id,revision,in_flight,reserved_tokens,reserved_turns,spent_tokens,spent_turns,final_pending,reserved_cost_micros,spent_cost_micros)
 SELECT id,1,1,$2,$3,$4,$5,$6,$7,$8 FROM active ON CONFLICT (task_id) DO NOTHING`,
			id, tokens, turns, spentTokens, spentTurns, final, heldCost, spentCost)
	} else {
		res, err = tx.ExecContext(ctx, active+`UPDATE task_run_budgets b
 SET revision=revision+1,in_flight=in_flight+1,
 reserved_tokens=reserved_tokens+$2,reserved_turns=reserved_turns+$3,
 spent_tokens=GREATEST(spent_tokens,$4),spent_turns=GREATEST(spent_turns,$5),
 reserved_cost_micros=reserved_cost_micros+$8,spent_cost_micros=GREATEST(spent_cost_micros,$9::bigint),
 final_pending=$6,updated_at=now()
 FROM active WHERE b.task_id=active.id AND b.revision=$7 AND NOT b.final_pending
 AND (b.spent_cost_micros IS NULL OR $9::bigint IS NOT NULL)`,
			id, tokens, turns, spentTokens, spentTurns, final, revision, heldCost, spentCost)
	}
	if err := checkBudgetWrite(res, err); err != nil {
		return err
	}
	return tx.Commit()
}

// SettleRunBudget must also work while a task is paused or draining. This
// update never takes a task lock. Any error leaves the hold for review.
func (d *DB) SettleRunBudget(ctx context.Context, id, revision, heldTokens, heldTurns, tokens, turns, excessTokens, excessTurns int64) error {
	return d.SettleRunBudgetWithDetail(ctx, id, revision, heldTokens, heldTurns, tokens, turns, excessTokens, excessTurns, 0, 0)
}

// SettleRunBudgetWithDetail charges every call, including detail insert
// failures. Only subtract detail whose commit was actually acknowledged.
// An unmatched receipt or an unexplained remainder preserves the hold.
func (d *DB) SettleRunBudgetWithDetail(ctx context.Context, id, revision, heldTokens, heldTurns, tokens, turns, excessTokens, excessTurns, detailTokens, detailTurns int64) error {
	return d.SettleRunBudgetWithCost(ctx, id, revision, heldTokens, heldTurns, tokens, turns, excessTokens, excessTurns, detailTokens, detailTurns, RunCostSettlement{})
}

// RunCostSettlement is in millionths of the configured currency unit.
// Tracked distinguishes a zero-priced call from an unpriced checkpoint.
type RunCostSettlement struct {
	Tracked                      bool
	Held, Actual, Excess, Detail int64
}

// SettleRunBudgetWithCost commits all three dimensions with one revision check.
func (d *DB) SettleRunBudgetWithCost(ctx context.Context, id, revision, heldTokens, heldTurns, tokens, turns, excessTokens, excessTurns, detailTokens, detailTurns int64, cost RunCostSettlement) error {
	if cost.Held < 0 || cost.Actual < 0 || cost.Excess < 0 || cost.Detail < 0 || cost.Detail > cost.Actual ||
		(!cost.Tracked && (cost.Held != 0 || cost.Actual != 0 || cost.Excess != 0)) ||
		heldTokens < 0 || heldTurns < 0 || tokens < 0 || turns < 0 || excessTokens < 0 || excessTurns < 0 ||
		detailTokens < 0 || detailTokens > tokens || detailTurns < 0 || detailTurns > turns {
		return ErrRunBudgetConflict
	}
	res, err := d.ExecContext(ctx, `UPDATE task_run_budgets SET revision=revision+1,in_flight=in_flight-1,
 reserved_tokens=reserved_tokens-$3,reserved_turns=reserved_turns-$4,
 spent_tokens=spent_tokens+$5,spent_turns=spent_turns+$6,
 detail_tokens=detail_tokens-$9,detail_turns=detail_turns-$10,
 excess_tokens=excess_tokens+$7,excess_turns=excess_turns+$8,
 reserved_cost_micros=reserved_cost_micros-$11,spent_cost_micros=spent_cost_micros+$12,
 excess_cost_micros=excess_cost_micros+$13,detail_cost_micros=detail_cost_micros-$14,
 excess_runs=excess_runs+CASE WHEN $7::bigint>0 OR $8::bigint>0 OR $13::bigint>0 THEN 1 ELSE 0 END, updated_at=now()
 WHERE task_id=$1 AND revision=$2 AND in_flight>0 AND reserved_tokens >= $3 AND reserved_turns >= $4
 AND detail_tokens >= $9 AND detail_turns >= $10
 AND (spent_cost_micros IS NOT NULL)=$15 AND reserved_cost_micros >= $11 AND detail_cost_micros >= $14
 AND (in_flight>1 OR (detail_tokens=$9 AND detail_turns=$10 AND detail_cost_micros=$14 AND reserved_cost_micros=$11))`,
		id, revision, heldTokens, heldTurns, tokens, turns, excessTokens, excessTurns, detailTokens, detailTurns, cost.Held, cost.Actual, cost.Excess, cost.Detail, cost.Tracked)
	return checkBudgetWrite(res, err)
}

func checkBudgetWrite(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrRunBudgetConflict
	}
	return nil
}
