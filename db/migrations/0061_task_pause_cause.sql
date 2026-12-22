-- Persist why a task was paused so startup can auto-resume only tasks paused by
-- a platform outage (sandbox runner / proxy pool), never operator pauses.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS pause_cause TEXT NOT NULL DEFAULT '';
-- Backfill existing paused tasks interrupted by a sandbox runner outage from
-- their activity trail.
UPDATE tasks t SET pause_cause='sandbox_unavailable'
WHERE t.paused AND t.pause_cause='' AND t.deleted_at IS NULL
  AND EXISTS (
    SELECT 1 FROM activity a
    WHERE a.exploration_id=t.exploration_id
      AND a.summary LIKE '%sandbox runner is unavailable%'
  );
