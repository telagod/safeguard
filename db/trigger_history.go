package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Seed only missing cursors. A failed read/transaction must never initialize
// the scheduler to zero. The maximum drift ID includes every page.
func (d *DB) InitializeScheduler(ctx context.Context, coldStart bool) (time.Time, error) {
	var cutoff time.Time
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `
 WITH seeded AS (
   INSERT INTO scheduler_state(key,value) VALUES
   ('last_finding_id',(SELECT COALESCE(max(id),0)::text FROM exploration_nodes WHERE kind='finding')),
   ('last_toolcall_id',(SELECT COALESCE(max(id),0)::text FROM activity WHERE kind='tool_result')),
   ('last_taskcreate_id',(SELECT COALESCE(max(id),0)::text FROM tasks)),
   ('last_asset_drift_id',(SELECT COALESCE(max(id),0)::text FROM asset_drift_events)),
   ('fired_goals',(SELECT COALESCE(json_agg(id ORDER BY id)::text,'[]') FROM exploration_nodes WHERE kind='goal' AND state='met')),
   ('fired_timeouts',(SELECT COALESCE(json_agg(id ORDER BY id)::text,'[]') FROM tasks WHERE status='timeout'))
   ON CONFLICT (key) DO NOTHING
 )
 SELECT statement_timestamp()`).Scan(&cutoff)
	if err != nil {
		return time.Time{}, err
	}
	if coldStart {
		if _, err := tx.ExecContext(ctx, interruptScheduledClaims, true); err != nil {
			return time.Time{}, err
		}
		if _, err := closeInterruptedTriggerInputs(ctx, tx, cutoff); err != nil {
			return time.Time{}, err
		}
	}
	return cutoff, tx.Commit()
}

// TriggerDelivery contains references only. Unknown indicates that persistence
// of a conversation input has not been confirmed. No reader executes these rows.
type TriggerDelivery struct {
	ID              int64     `json:"id"`
	TriggerID       int64     `json:"trigger_id"`
	AgentKey        string    `json:"agent_key"`
	Revision        int64     `json:"subscription_revision"`
	EventKind       string    `json:"event_kind"`
	EventID         int64     `json:"event_id"`
	EventVersion    int64     `json:"event_version"`
	TaskID          int64     `json:"task_id"`
	Outcome         string    `json:"outcome"`
	Reason          string    `json:"reason"`
	ConversationID  *int64    `json:"conversation_id,omitempty"`
	InputActivityID *int64    `json:"input_activity_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func insertTriggerDelivery(tx *sql.Tx, r TriggerDelivery) (int64, error) {
	if r.Outcome == "unknown" {
		r.Reason = "awaiting_input"
	}
	var id int64
	err := tx.QueryRow(`
 INSERT INTO scheduler_deliveries(trigger_id,agent_key,subscription_revision,event_kind,event_id,task_id,event_version,outcome,reason)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
 ON CONFLICT DO NOTHING RETURNING id`, r.TriggerID, r.AgentKey, r.Revision, r.EventKind, r.EventID, r.TaskID, r.EventVersion, r.Outcome, r.Reason).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// AdvanceTriggerCursor is the only admission for event-driven deliveries. The
// caller may hand off only IDs returned by a successful commit. An ambiguous
// commit or a concurrent cursor winner always returns no permission.
func (d *DB) AdvanceTriggerCursor(key, prior, next string, events []TriggerDelivery) ([]int64, bool, error) {
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var advanced string
	err = tx.QueryRow(`UPDATE scheduler_state SET value=$3 WHERE key=$1 AND value=$2 RETURNING value`, key, prior, next).Scan(&advanced)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	ids := make([]int64, len(events))
	checked := map[int64]int64{}
	for i, event := range events {
		rev, ok := checked[event.TriggerID]
		if !ok {
			err := tx.QueryRow(`SELECT subscription_revision FROM agent_triggers WHERE id=$1 AND enabled AND agent_key=$2 FOR SHARE`, event.TriggerID, event.AgentKey).Scan(&rev)
			if err != nil && err != sql.ErrNoRows {
				return nil, false, err
			}
			checked[event.TriggerID] = rev
		}
		if rev == 0 || rev != event.Revision {
			event.Outcome, event.Reason = "skipped", "subscription_changed"
		}
		id, err := insertTriggerDelivery(tx, event)
		if err != nil {
			return nil, false, err
		}
		if event.Outcome == "unknown" {
			ids[i] = id
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return ids, true, nil
}

// ReserveTriggerInterval ties the existing due-time check to one audit row.
// last_fire is updated only by one caller with the same subscription snapshot.
func (d *DB) ReserveTriggerInterval(t *AgentTrigger, cutoff time.Time) (int64, error) {
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRow(`UPDATE agent_triggers SET last_fire=clock_timestamp()
 WHERE id=$1 AND subscription_revision=$2 AND agent_key=$3 AND enabled AND interval_sec>0
   AND last_fire IS NOT DISTINCT FROM $4::timestamptz
   AND (last_fire IS NULL OR last_fire + interval_sec*interval '1 second' <= clock_timestamp())
 RETURNING id`, t.ID, t.SubscriptionRevision, t.AgentKey, t.LastFire).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var previous int64
	due := t.ActiveSince
	if t.LastFire != nil {
		previous = t.LastFire.UnixMicro()
		due = t.LastFire.Add(time.Duration(t.IntervalSec) * time.Second)
	}
	record := TriggerDelivery{TriggerID: t.ID, AgentKey: t.AgentKey, Revision: t.SubscriptionRevision, EventKind: "interval", EventID: previous, Outcome: "unknown", Reason: "unconfirmed"}
	// An interval already overdue at startup, recovery or re-enablement is
	// consumed without a handoff. Future due times follow the regular cadence.
	if !due.After(cutoff) {
		record.Outcome, record.Reason = "skipped", "before_scan_cutoff"
	} else if due.Before(t.ActiveSince) {
		record.Outcome, record.Reason = "skipped", "before_subscription"
	}
	id, err = insertTriggerDelivery(tx, record)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if record.Outcome != "unknown" {
		return 0, nil
	}
	return id, nil
}

// TriggerDeliveryCurrent rechecks the subscription immediately before a queued
// item can create a conversation. Older queued items cannot outlive revocation.
func (d *DB) TriggerDeliveryCurrent(ids []int64) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	var n int
	err := d.QueryRow(`SELECT count(*) FROM scheduler_deliveries r JOIN agent_triggers t
  ON t.id=r.trigger_id AND t.agent_key=r.agent_key AND t.subscription_revision=r.subscription_revision
  WHERE r.id=ANY($1::bigint[]) AND r.outcome='unknown' AND r.reason='awaiting_input' AND t.enabled`, ids).Scan(&n)
	return n == len(ids), err
}

// A terminal outcome cannot be replaced by a later callback. A merged run
// acknowledges all of its events or none. "recorded" only confirms durable
// conversation input, never a completed agent run.
func (d *DB) FinishTriggerDeliveries(ids []int64, outcome, reason string, conversationID int64) error {
	if len(ids) == 0 {
		return nil
	}
	if outcome != "failed" && outcome != "skipped" && (outcome != "recorded" || conversationID <= 0) {
		return errors.New("invalid trigger outcome")
	}
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE scheduler_deliveries
 SET outcome=$2,reason=$3,conversation_id=NULLIF($4::bigint,0),
     updated_at=CASE WHEN outcome='unknown' THEN now() ELSE updated_at END
 WHERE id=ANY($1::bigint[]) AND ((outcome='unknown' AND $2 <> 'recorded') OR
   (outcome=$2 AND reason=$3 AND COALESCE(conversation_id,0)=$4))`, ids, outcome, reason, conversationID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return errors.New("trigger delivery already finalized or missing")
	}
	return tx.Commit()
}

func (d *DB) ListTriggerDeliveries(agentKey string, before int64, limit int) ([]TriggerDelivery, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := d.Query(`SELECT id,trigger_id,agent_key,subscription_revision,event_kind,event_id,event_version,
 task_id,outcome,reason,conversation_id,input_activity_id,created_at,updated_at
 FROM scheduler_deliveries WHERE agent_key=$1 AND ($2::bigint=0 OR id<$2) ORDER BY id DESC LIMIT $3`, agentKey, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TriggerDelivery{}
	for rows.Next() {
		var r TriggerDelivery
		if err := rows.Scan(&r.ID, &r.TriggerID, &r.AgentKey, &r.Revision, &r.EventKind, &r.EventID, &r.EventVersion,
			&r.TaskID, &r.Outcome, &r.Reason, &r.ConversationID, &r.InputActivityID, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
