-- Automatic claims have a receipt before becoming tasks. Manual and legacy
-- runs have no invented deadline. Preserve the phase and rate independently.
ALTER TABLE scheduled_jobs ADD COLUMN IF NOT EXISTS eligible_after TIMESTAMPTZ;
ALTER TABLE scheduled_job_runs
    ADD COLUMN IF NOT EXISTS scheduled_for TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS skipped_intervals BIGINT NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX IF NOT EXISTS scheduled_once_per_slot
    ON scheduled_job_runs(job_id,scheduled_for) WHERE scheduled_for IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS scheduled_one_reserved
    ON scheduled_job_runs(job_id) WHERE comparison_status='reserved';
CREATE INDEX IF NOT EXISTS scheduled_due
    ON scheduled_jobs(next_run_at,id) WHERE enabled;
CREATE INDEX IF NOT EXISTS scheduled_reserved
    ON scheduled_jobs(eligible_after,id) WHERE last_status='claimed';

-- A pre-upgrade claim has no trustworthy due timestamp. Do not replay it or
-- count it as a completed run.
INSERT INTO scheduled_job_runs(job_id,status,comparison_status,started_at,finished_at,error_text)
SELECT id,'interrupted','error',COALESCE(last_run_at,now()),now(),
       'Legacy claim without an atomic launch receipt. Outcome unknown.'
FROM scheduled_jobs j WHERE last_status='claimed' AND NOT EXISTS (
    SELECT 1 FROM scheduled_job_runs r WHERE r.job_id=j.id AND r.comparison_status IN ('reserved','pending'));
UPDATE scheduled_jobs j SET last_status='interrupted' WHERE last_status='claimed' AND NOT EXISTS (
    SELECT 1 FROM scheduled_job_runs r WHERE r.job_id=j.id AND r.comparison_status IN ('reserved','pending'));

-- The scheduler has no independent agent selection or funnel override.
-- Preserve unsupported options for inspection, require an explicit edit.
UPDATE scheduled_jobs SET enabled=false,
    last_status=CASE WHEN last_status IN ('scope_lost','invalid_interval') THEN last_status ELSE 'unsupported_policy' END
WHERE (btrim(agent_key) NOT IN ('','auto') OR NOT verify_funnel) AND last_status<>'unsupported_policy';

-- A reviewed edit, scope deletion or recovery invalidates a reservation. Task
-- creation consumes the reservation first, so a committed launch never matches.
CREATE OR REPLACE FUNCTION safeguard_cancel_schedule_claim() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE scheduled_job_runs SET status='interrupted',comparison_status='error',finished_at=clock_timestamp(),
      error_text=CASE WHEN NEW.last_status='interrupted'
                     THEN 'Claim interrupted or expired before task creation'
                     ELSE 'Plan or scope changed before task creation' END
      WHERE job_id=OLD.id AND comparison_status='reserved';
    RETURN NULL;
END
$$;
DROP TRIGGER IF EXISTS trg_cancel_schedule_claim ON scheduled_jobs;
CREATE TRIGGER trg_cancel_schedule_claim AFTER UPDATE ON scheduled_jobs
    FOR EACH ROW WHEN (OLD.last_status='claimed')
    EXECUTE FUNCTION safeguard_cancel_schedule_claim();
