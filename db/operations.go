package db

import (
	"database/sql"
	"encoding/json"
	"time"
)

// BatchOperation is the durable receipt for one bulk action.
type BatchOperation struct {
	ID             int64           `json:"id"`
	Actor          string          `json:"actor"`
	Entity         string          `json:"entity"`
	Action         string          `json:"action"`
	Scope          json.RawMessage `json:"scope"`
	Params         json.RawMessage `json:"params"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Status         string          `json:"status"`
	Total          int             `json:"total"`
	Done           int             `json:"done"`
	Succeeded      int             `json:"succeeded"`
	Failed         int             `json:"failed"`
	Skipped        int             `json:"skipped"`
	Undoable       bool            `json:"undoable"`
	UndoDeadline   *time.Time      `json:"undo_deadline,omitempty"`
	UndoneAt       *time.Time      `json:"undone_at,omitempty"`
	Error          string          `json:"error,omitempty"`
	Summary        json.RawMessage `json:"summary"`
	CreatedAt      time.Time       `json:"created_at"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
}

type BatchOperationItem struct {
	ID          int64           `json:"id"`
	OperationID int64           `json:"operation_id"`
	EntityID    string          `json:"entity_id"`
	EntityLabel string          `json:"entity_label"`
	Status      string          `json:"status"`
	Error       string          `json:"error,omitempty"`
	Before      json.RawMessage `json:"before,omitempty"`
	After       json.RawMessage `json:"after,omitempty"`
	Receipt     json.RawMessage `json:"receipt,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

const batchOperationCols = `id, actor, entity, action, scope, params, idempotency_key, status, total, done, succeeded, failed, skipped,
undoable, undo_deadline, undone_at, error, summary, created_at, started_at, completed_at`

func scanBatchOperation(row interface{ Scan(...any) error }) (*BatchOperation, error) {
	var o BatchOperation
	var scope, params, summary []byte
	err := row.Scan(&o.ID, &o.Actor, &o.Entity, &o.Action, &scope, &params, &o.IdempotencyKey, &o.Status,
		&o.Total, &o.Done, &o.Succeeded, &o.Failed, &o.Skipped, &o.Undoable, &o.UndoDeadline, &o.UndoneAt,
		&o.Error, &summary, &o.CreatedAt, &o.StartedAt, &o.CompletedAt)
	if err != nil {
		return nil, err
	}
	o.Scope = json.RawMessage(scope)
	o.Params = json.RawMessage(params)
	o.Summary = json.RawMessage(summary)
	return &o, nil
}

// CreateBatchOperation inserts one operation. When the same actor reuses an
// idempotency key, the existing operation is returned instead of a duplicate.
func (d *DB) CreateBatchOperation(op *BatchOperation) (*BatchOperation, error) {
	scope := op.Scope
	if len(scope) == 0 {
		scope = json.RawMessage(`{}`)
	}
	params := op.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	summary := op.Summary
	if len(summary) == 0 {
		summary = json.RawMessage(`{}`)
	}
	row := d.QueryRow(`INSERT INTO batch_operations(actor, entity, action, scope, params, idempotency_key, status, total, undoable, summary)
VALUES ($1,$2,$3,$4,$5,$6,'queued',$7,$8,$9)
ON CONFLICT (actor, idempotency_key) WHERE idempotency_key <> '' DO NOTHING
RETURNING `+batchOperationCols, op.Actor, op.Entity, op.Action, scope, params, op.IdempotencyKey, op.Total, op.Undoable, summary)
	created, err := scanBatchOperation(row)
	if err == sql.ErrNoRows && op.IdempotencyKey != "" {
		return d.GetBatchOperationByIdempotency(op.Actor, op.IdempotencyKey)
	}
	return created, err
}

func (d *DB) GetBatchOperation(id int64) (*BatchOperation, error) {
	o, err := scanBatchOperation(d.QueryRow(`SELECT `+batchOperationCols+` FROM batch_operations WHERE id=$1`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return o, err
}

func (d *DB) GetBatchOperationByIdempotency(actor, key string) (*BatchOperation, error) {
	o, err := scanBatchOperation(d.QueryRow(`SELECT `+batchOperationCols+` FROM batch_operations WHERE actor=$1 AND idempotency_key=$2`, actor, key))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return o, err
}

func (d *DB) ListBatchOperations(limit int, beforeID int64) ([]*BatchOperation, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := d.Query(`SELECT `+batchOperationCols+` FROM batch_operations
WHERE ($1 <= 0 OR id < $1) ORDER BY id DESC LIMIT $2`, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*BatchOperation{}
	for rows.Next() {
		o, err := scanBatchOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (d *DB) MarkBatchOperationRunning(id int64) error {
	_, err := d.Exec(`UPDATE batch_operations SET status='running', started_at=COALESCE(started_at, now()) WHERE id=$1`, id)
	return err
}

func (d *DB) UpdateBatchOperationProgress(id int64, done, succeeded, failed, skipped int) error {
	_, err := d.Exec(`UPDATE batch_operations SET done=$2, succeeded=$3, failed=$4, skipped=$5 WHERE id=$1`, id, done, succeeded, failed, skipped)
	return err
}

func (d *DB) FinishBatchOperation(id int64, status, errMsg string, summary json.RawMessage, undoable bool, undoDeadline *time.Time) error {
	if len(summary) == 0 {
		summary = json.RawMessage(`{}`)
	}
	_, err := d.Exec(`UPDATE batch_operations SET status=$2, error=$3, summary=$4, undoable=$5, undo_deadline=$6,
completed_at=CASE WHEN $2 IN ('completed','partial','failed','cancelled') THEN now() ELSE completed_at END WHERE id=$1`,
		id, status, errMsg, summary, undoable, undoDeadline)
	return err
}

func (d *DB) MarkBatchOperationUndone(id int64) error {
	_, err := d.Exec(`UPDATE batch_operations SET undone_at=now(), status='undone' WHERE id=$1`, id)
	return err
}

func (d *DB) RecoverInterruptedBatchOperations() error {
	_, err := d.Exec(`UPDATE batch_operations SET status='failed', error='interrupted by server restart', completed_at=now()
WHERE status IN ('queued','running')`)
	return err
}

func (d *DB) AddBatchOperationItems(opID int64, items []BatchOperationItem) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO batch_operation_items(operation_id, entity_id, entity_label, status)
VALUES ($1,$2,$3,'pending')`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, it := range items {
		if _, err := stmt.Exec(opID, it.EntityID, it.EntityLabel); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) ListBatchOperationItems(opID int64, status string, beforeID int64, limit int) ([]*BatchOperationItem, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.Query(`SELECT id, operation_id, entity_id, entity_label, status, error, before, after, receipt, created_at, updated_at
FROM batch_operation_items
WHERE operation_id=$1 AND ($2='' OR status=$2) AND ($3 <= 0 OR id > $3)
ORDER BY id ASC LIMIT $4`, opID, status, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*BatchOperationItem{}
	for rows.Next() {
		var it BatchOperationItem
		var before, after, receipt []byte
		if err := rows.Scan(&it.ID, &it.OperationID, &it.EntityID, &it.EntityLabel, &it.Status, &it.Error, &before, &after, &receipt, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, err
		}
		it.Before = json.RawMessage(before)
		it.After = json.RawMessage(after)
		it.Receipt = json.RawMessage(receipt)
		out = append(out, &it)
	}
	return out, rows.Err()
}

func (d *DB) UpdateBatchOperationItem(id int64, status, errMsg string, before, after, receipt json.RawMessage) error {
	if len(receipt) == 0 {
		receipt = json.RawMessage(`{}`)
	}
	_, err := d.Exec(`UPDATE batch_operation_items SET status=$2, error=$3, before=$4, after=$5, receipt=$6 WHERE id=$1`,
		id, status, errMsg, nullableJSON(before), nullableJSON(after), receipt)
	return err
}

func nullableJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

// ResetFailedBatchOperationItems marks failed items pending again for a retry.
func (d *DB) ResetFailedBatchOperationItems(opID int64) (int64, error) {
	res, err := d.Exec(`UPDATE batch_operation_items SET status='pending', error='' WHERE operation_id=$1 AND status='failed'`, opID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (d *DB) ResetBatchOperationForRetry(opID int64, failed int) error {
	_, err := d.Exec(`UPDATE batch_operations SET status='queued', failed=0, done=GREATEST(0, done-$2), completed_at=NULL, error='' WHERE id=$1`, opID, failed)
	return err
}

func (d *DB) MarkBatchOperationItemsUndone(opID int64) error {
	_, err := d.Exec(`UPDATE batch_operation_items SET status='undone' WHERE operation_id=$1 AND status='succeeded'`, opID)
	return err
}

// BatchPlan stores an AI-generated batch plan awaiting confirmation.
type BatchPlan struct {
	ID             int64           `json:"id"`
	Actor          string          `json:"actor"`
	Utterance      string          `json:"utterance"`
	Entity         string          `json:"entity"`
	Action         string          `json:"action"`
	Filter         json.RawMessage `json:"filter"`
	Params         json.RawMessage `json:"params"`
	Explanation    string          `json:"explanation"`
	Risk           string          `json:"risk"`
	EstimatedCount int             `json:"estimated_count"`
	Token          string          `json:"token"`
	ExpiresAt      time.Time       `json:"expires_at"`
	UsedAt         *time.Time      `json:"used_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

func (d *DB) CreateBatchPlan(p *BatchPlan) (*BatchPlan, error) {
	if len(p.Filter) == 0 {
		p.Filter = json.RawMessage(`{}`)
	}
	if len(p.Params) == 0 {
		p.Params = json.RawMessage(`{}`)
	}
	out := &BatchPlan{}
	err := d.QueryRow(`INSERT INTO batch_plans(actor, utterance, entity, action, filter, params, explanation, risk, estimated_count, token, expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
RETURNING id, actor, utterance, entity, action, filter, params, explanation, risk, estimated_count, token, expires_at, used_at, created_at`,
		p.Actor, p.Utterance, p.Entity, p.Action, p.Filter, p.Params, p.Explanation, p.Risk, p.EstimatedCount, p.Token, p.ExpiresAt).
		Scan(&out.ID, &out.Actor, &out.Utterance, &out.Entity, &out.Action, &out.Filter, &out.Params, &out.Explanation, &out.Risk, &out.EstimatedCount, &out.Token, &out.ExpiresAt, &out.UsedAt, &out.CreatedAt)
	return out, err
}

func (d *DB) GetBatchPlanByToken(token string) (*BatchPlan, error) {
	p := &BatchPlan{}
	err := d.QueryRow(`SELECT id, actor, utterance, entity, action, filter, params, explanation, risk, estimated_count, token, expires_at, used_at, created_at
FROM batch_plans WHERE token=$1`, token).Scan(&p.ID, &p.Actor, &p.Utterance, &p.Entity, &p.Action, &p.Filter, &p.Params, &p.Explanation, &p.Risk, &p.EstimatedCount, &p.Token, &p.ExpiresAt, &p.UsedAt, &p.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return p, err
}

func (d *DB) MarkBatchPlanUsed(id int64) error {
	_, err := d.Exec(`UPDATE batch_plans SET used_at=now() WHERE id=$1`, id)
	return err
}
