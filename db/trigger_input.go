package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrTriggerInputConflict = errors.New("trigger delivery already settled or its subscription or source changed")

// TriggerInput is local to this handoff. Only the conversation owns the message.
type TriggerInput struct {
	DeliveryIDs                             []int64
	AgentKey                                string
	TaskID, FindingID                       int64
	Title, Summary, Message, FindingContext string
	TargetGate                              bool
}

func insertConversation(tx *sql.Tx, key, title string, gate bool, findingID int64, contextKey string) (Conversation, error) {
	return scanConv(tx.QueryRow(`INSERT INTO conversations(agent_key, title, llm_profile_id, target_gate, finding_id, finding_context_key)
 VALUES ($1,$2,NULL,$3,NULLIF($4::bigint,0),$5) RETURNING `+convCols, key, title, gate, max(findingID, 0), strings.TrimSpace(contextKey)))
}

// RecordTriggerInput persists the thread, its first message and all of the
// merged receipts in one transaction. Only the owner of a successful commit
// may continue. An ambiguous commit must never result in a second handoff.
func (d *DB) RecordTriggerInput(ctx context.Context, input TriggerInput) (*Conversation, error) {
	if input.AgentKey == "" || input.TaskID < 0 || input.FindingID < 0 || len(input.DeliveryIDs) == 0 || strings.TrimSpace(input.Message) == "" {
		return nil, ErrTriggerInputConflict
	}
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Recheck the actual subscription under locks, including the agent key
	// and the source task. A preflight check alone would race an edit or a
	// second callback. Lock receipt IDs in order for overlapping batches.
	rows, err := tx.QueryContext(ctx, `SELECT d.id FROM scheduler_deliveries d
 JOIN agent_triggers t ON (t.id,t.agent_key,t.subscription_revision)=(d.trigger_id,d.agent_key,d.subscription_revision)
 JOIN agents a ON a.key=d.agent_key
 WHERE d.id=ANY($1::bigint[]) AND d.outcome='unknown' AND d.reason='awaiting_input'
 AND t.enabled AND a.enabled AND d.agent_key=$2 AND d.task_id=$3
 ORDER BY d.id FOR SHARE OF a,t FOR UPDATE OF d`, input.DeliveryIDs, input.AgentKey, input.TaskID)
	if err != nil {
		return nil, err
	}
	n := 0
	for rows.Next() {
		n++
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if n != len(input.DeliveryIDs) {
		return nil, ErrTriggerInputConflict
	}
	if input.TaskID > 0 {
		var gate bool
		err := tx.QueryRowContext(ctx, `SELECT target_gate FROM tasks WHERE id=$1 AND deleted_at IS NULL FOR SHARE`, input.TaskID).Scan(&gate)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTriggerInputConflict
		}
		if err != nil {
			return nil, err
		}
		// A scope narrowed while queued must not produce an ungated thread.
		input.TargetGate = input.TargetGate || gate
	}
	if input.FindingID > 0 {
		var owner int64
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(task_id,0) FROM findings WHERE id=$1 FOR SHARE`, input.FindingID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTriggerInputConflict
		}
		if err != nil {
			return nil, err
		}
		if owner != input.TaskID {
			return nil, ErrTriggerInputConflict
		}
	}
	c, err := insertConversation(tx, input.AgentKey, input.Title, input.TargetGate, input.FindingID, input.FindingContext)
	if err != nil {
		return nil, err
	}
	activity, err := appendConvActivity(tx, c.ID, Activity{Worker: input.AgentKey, Kind: "user", Summary: input.Summary, Detail: input.Message})
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE scheduler_deliveries SET outcome='recorded', reason='conversation_input_recorded',
 conversation_id=$2,input_activity_id=$3,updated_at=clock_timestamp()
 WHERE id=ANY($1::bigint[]) AND outcome='unknown' AND reason='awaiting_input'`, input.DeliveryIDs, c.ID, activity)
	if err != nil {
		return nil, err
	}
	if count, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if count != int64(len(input.DeliveryIDs)) {
		return nil, ErrTriggerInputConflict
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &c, nil
}

// closeInterruptedTriggerInputs runs once at cold start, before the new
// scheduler can accept work. New-format pending receipts cannot have a
// committed conversation. Unknown legacy rows carry no such guarantee.
func closeInterruptedTriggerInputs(ctx context.Context, tx *sql.Tx, before time.Time) (int64, error) {
	if before.IsZero() {
		return 0, errors.New("missing trigger recovery cutoff")
	}
	res, err := tx.ExecContext(ctx, `UPDATE scheduler_deliveries SET outcome='failed', reason='interrupted_before_input',
 updated_at=clock_timestamp() WHERE outcome='unknown' AND reason='awaiting_input'
 AND conversation_id IS NULL AND input_activity_id IS NULL AND created_at<$1`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
