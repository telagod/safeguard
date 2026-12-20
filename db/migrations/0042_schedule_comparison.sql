-- A launch is not a measurement. Leave historical payloads intact for audit,
-- but never use launch-time counts from pre-upgrade runs as a baseline.
ALTER TABLE scheduled_job_runs
  ADD COLUMN IF NOT EXISTS comparison_status TEXT NOT NULL DEFAULT 'incomparable',
  ADD COLUMN IF NOT EXISTS no_longer_observed INTEGER NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS comparison_scope JSONB,
  ADD COLUMN IF NOT EXISTS observations JSONB,
  ADD COLUMN IF NOT EXISTS comparison_checked_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS superseded_status TEXT,
  ADD COLUMN IF NOT EXISTS superseded_completed_at TIMESTAMPTZ;
UPDATE scheduled_job_runs SET comparison_status='error' WHERE status='error';
CREATE UNIQUE INDEX IF NOT EXISTS scheduled_one_pending
  ON scheduled_job_runs(job_id) WHERE comparison_status='pending';
CREATE INDEX IF NOT EXISTS scheduled_pending_task
  ON scheduled_job_runs(task_id) WHERE comparison_status='pending';

-- A task ID can be reused across runs. Preserve its first terminal outcome
-- in the transaction that would otherwise hide it from the receipt reader.
-- Do not take a scheduled_jobs lock here. Settlement locks job then receipt,
-- reads tasks via MVCC and skips a receipt held by a concurrent transition.
CREATE OR REPLACE FUNCTION safeguard_schedule_superseded() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE scheduled_job_runs SET superseded_status=OLD.status, superseded_completed_at=OLD.completed_at
  WHERE task_id=OLD.id AND comparison_status='pending' AND superseded_status IS NULL;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_schedule_superseded ON tasks;
CREATE TRIGGER trg_schedule_superseded AFTER UPDATE OF status ON tasks
  FOR EACH ROW WHEN (OLD.status IN ('done','failed','timeout') AND OLD.status IS DISTINCT FROM NEW.status)
  EXECUTE FUNCTION safeguard_schedule_superseded();

-- Do not silently turn a calendar expression into a daily interval. Keep the
-- old expression available for review and require an explicit interval edit.
UPDATE scheduled_jobs SET enabled=false, last_status='invalid_interval'
WHERE interval_minutes NOT BETWEEN 1 AND 525600 OR (
  btrim(cron_expr)<>'' AND NOT (
    (regexp_replace(btrim(cron_expr), '[[:space:]]+', ' ', 'g')='0 * * * *' AND interval_minutes=60)
    OR (interval_minutes IN (1,2,3,4,5,6,10,12,15,20,30) AND
        regexp_replace(btrim(cron_expr), '[[:space:]]+', ' ', 'g')='*/'||interval_minutes||' * * * *')
    OR (interval_minutes IN (60,120,180,240,360,480,720) AND
        regexp_replace(btrim(cron_expr), '[[:space:]]+', ' ', 'g')='0 */'||(interval_minutes/60)||' * * *')
  )
);
-- A deleted scope owner must not turn an existing bound schedule into an
-- unrestricted one via ON DELETE SET NULL.
CREATE OR REPLACE FUNCTION safeguard_schedule_scope_lost() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF (OLD.company_id IS NOT NULL AND NEW.company_id IS NULL)
     OR (OLD.collection_id IS NOT NULL AND NEW.collection_id IS NULL) THEN
    NEW.enabled := false;
    NEW.last_status := 'scope_lost';
  END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS trg_schedule_scope_lost ON scheduled_jobs;
CREATE TRIGGER trg_schedule_scope_lost BEFORE UPDATE OF company_id, collection_id ON scheduled_jobs
  FOR EACH ROW EXECUTE FUNCTION safeguard_schedule_scope_lost();
