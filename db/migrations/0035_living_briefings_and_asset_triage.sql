-- Asset attack-surface triage status & priority indexing + Living Action Briefings model.

ALTER TABLE assets ADD COLUMN IF NOT EXISTS triage_status TEXT NOT NULL DEFAULT 'unprocessed'
    CHECK (triage_status IN ('unprocessed','processing','done','ignored'));
CREATE INDEX IF NOT EXISTS idx_assets_triage_status ON assets(triage_status);
CREATE INDEX IF NOT EXISTS idx_assets_triage_score ON assets(triage_score DESC);

ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS scope_key      TEXT NOT NULL DEFAULT '';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS risk_level      TEXT NOT NULL DEFAULT 'medium';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS asset_count     INTEGER NOT NULL DEFAULT 0;
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS finding_count   INTEGER NOT NULL DEFAULT 0;
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS asset_ids       JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS loot_items      JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS what_is_it      TEXT NOT NULL DEFAULT '';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS what_can_it_do  TEXT NOT NULL DEFAULT '';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS how_to_use      TEXT NOT NULL DEFAULT '';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS next_steps      TEXT NOT NULL DEFAULT '';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS generated_by    TEXT NOT NULL DEFAULT 'auto';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS revision        INTEGER NOT NULL DEFAULT 1;
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS change_summary  TEXT NOT NULL DEFAULT '';
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS history         JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE action_reports DROP CONSTRAINT IF EXISTS action_reports_status_check;
ALTER TABLE action_reports ADD CONSTRAINT action_reports_status_check
    CHECK (status IN ('draft','final','unread','read','archived'));
CREATE INDEX IF NOT EXISTS idx_action_reports_scope ON action_reports(scope_key) WHERE scope_key <> '';
