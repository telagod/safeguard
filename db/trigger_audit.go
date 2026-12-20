package db

import "context"

// ReconcileTriggerSources only closes the audit trail. It never returns
// delivery IDs or advances a cursor. In particular an event that committed
// behind the watermark cannot be replayed by a later poll or a restart.
// Removing a mark and recording a gap must commit or roll back together.
func (d *DB) ReconcileTriggerSources(ctx context.Context) (int64, error) {
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
 WITH bounds AS (
  SELECT k.kind,s.value::bigint AS watermark
  FROM (VALUES ('task_create','last_taskcreate_id'),('finding','last_finding_id'),
       ('tool_call','last_toolcall_id'),('asset_drift','last_asset_drift_id')) k(kind,key)
  JOIN scheduler_state s ON s.key=k.key
 ), batch AS (
  SELECT m.ctid FROM scheduler_source_marks m JOIN bounds b ON b.kind=m.event_kind
  WHERE m.event_id<=b.watermark
  ORDER BY m.event_kind,m.event_id,m.trigger_id,m.task_id
  LIMIT 2048 FOR UPDATE OF m SKIP LOCKED
 ), swept AS (
  DELETE FROM scheduler_source_marks m USING batch b WHERE m.ctid=b.ctid
  RETURNING m.*
 )
 INSERT INTO scheduler_deliveries(trigger_id,agent_key,subscription_revision,event_kind,event_id,task_id,outcome,reason)
 SELECT m.trigger_id,m.agent_key,m.subscription_revision,m.event_kind,m.event_id,m.task_id,'skipped',
  CASE WHEN EXISTS(SELECT 1 FROM agent_triggers t WHERE t.id=m.trigger_id AND t.enabled
         AND t.subscription_revision=m.subscription_revision AND t.agent_key=m.agent_key)
       THEN 'cursor_passed' ELSE 'subscription_changed' END
 FROM swept m
 WHERE NOT EXISTS (SELECT 1 FROM scheduler_deliveries d WHERE
   (d.trigger_id,d.event_kind,d.event_id,d.task_id,d.event_version)=
   (m.trigger_id,m.event_kind,m.event_id,m.task_id,0))
 ON CONFLICT DO NOTHING`)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}
