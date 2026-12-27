-- Multi-level validation and same-source aggregation.
--
-- qualification is the deterministic gate outcome for a finding:
--   unverified = not yet evaluated / transient failure
--   qualified  = passed every validation level (live + callable model + spend > $5,
--                or proven high-value non-credential finding)
--   sealed     = evaluated and below the bar; preserved and excluded from usable
--                loot, briefings and active counts ("封存")
--
-- occurrence_count / first_seen_at / last_seen_at / sources record how many
-- same-source reports were merged into one finding. result_key is the stable
-- source identity; each source row stores the normalized observation.

ALTER TABLE findings ADD COLUMN IF NOT EXISTS qualification TEXT NOT NULL DEFAULT 'unverified';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS qualification_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS qualification_detail JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS occurrence_count INTEGER NOT NULL DEFAULT 1;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS first_seen_at TIMESTAMPTZ DEFAULT now();
ALTER TABLE findings ADD COLUMN IF NOT EXISTS last_seen_at TIMESTAMPTZ DEFAULT now();
ALTER TABLE findings ADD COLUMN IF NOT EXISTS sources JSONB NOT NULL DEFAULT '[]'::jsonb;

UPDATE findings SET first_seen_at = created_at, last_seen_at = created_at
WHERE first_seen_at IS NULL;
UPDATE findings SET first_seen_at = created_at WHERE first_seen_at IS NULL;
UPDATE findings SET last_seen_at = created_at WHERE last_seen_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_findings_qualification ON findings(qualification)
    WHERE qualification <> 'unverified';
CREATE INDEX IF NOT EXISTS idx_findings_status_qualification ON findings(status, qualification);
