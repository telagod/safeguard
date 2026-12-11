-- Asset attack-surface auto-triage, Postgres-trigger drift detection (plus on_asset_drift triggers),
-- and recurring collection/company scheduled sweeps with cross-run finding diffs.

ALTER TABLE assets ADD COLUMN IF NOT EXISTS triage_category TEXT NOT NULL DEFAULT '';
ALTER TABLE assets ADD COLUMN IF NOT EXISTS triage_score    SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE assets ADD COLUMN IF NOT EXISTS triage_reason   TEXT NOT NULL DEFAULT '';
ALTER TABLE assets ADD COLUMN IF NOT EXISTS triage_override BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE assets ADD COLUMN IF NOT EXISTS triaged_at      TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_assets_triage ON assets(triage_category, triage_score DESC);

CREATE TABLE IF NOT EXISTS asset_drift_events (
    id           BIGSERIAL PRIMARY KEY,
    asset_id     BIGINT REFERENCES assets(id) ON DELETE CASCADE,
    company_id   BIGINT REFERENCES companies(id) ON DELETE SET NULL,
    drift_kind   TEXT NOT NULL CHECK (drift_kind IN ('new_asset','port_change','status_change','tech_change','title_change')),
    field_name   TEXT NOT NULL DEFAULT '',
    old_value    TEXT NOT NULL DEFAULT '',
    new_value    TEXT NOT NULL DEFAULT '',
    severity     TEXT NOT NULL DEFAULT 'info',
    acknowledged BOOLEAN NOT NULL DEFAULT false,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_asset_drift_time ON asset_drift_events(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_asset_drift_asset ON asset_drift_events(asset_id, created_at DESC);

CREATE OR REPLACE FUNCTION trg_fn_asset_drift() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO asset_drift_events(asset_id, company_id, drift_kind, field_name, old_value, new_value, severity)
        VALUES (
            NEW.id,
            NEW.company_id,
            'new_asset',
            'asset',
            '',
            COALESCE(NULLIF(NEW.url,''), NULLIF(NEW.domain,''), NULLIF(NEW.ip,''), NEW.type),
            'info'
        );
        RETURN NEW;
    END IF;

    IF OLD.status_code IS DISTINCT FROM NEW.status_code THEN
        INSERT INTO asset_drift_events(asset_id, company_id, drift_kind, field_name, old_value, new_value, severity)
        VALUES (
            NEW.id,
            NEW.company_id,
            'status_change',
            'status_code',
            COALESCE(OLD.status_code::text, ''),
            COALESCE(NEW.status_code::text, ''),
            CASE WHEN NEW.status_code = 200 AND COALESCE(OLD.status_code, 0) IN (401, 403, 404, 502, 503) THEN 'high' ELSE 'low' END
        );
    END IF;

    IF COALESCE(OLD.page_title,'') IS DISTINCT FROM COALESCE(NEW.page_title,'') THEN
        INSERT INTO asset_drift_events(asset_id, company_id, drift_kind, field_name, old_value, new_value, severity)
        VALUES (NEW.id, NEW.company_id, 'title_change', 'page_title', COALESCE(OLD.page_title,''), COALESCE(NEW.page_title,''), 'info');
    END IF;

    IF OLD.open_ports::text IS DISTINCT FROM NEW.open_ports::text THEN
        INSERT INTO asset_drift_events(asset_id, company_id, drift_kind, field_name, old_value, new_value, severity)
        VALUES (NEW.id, NEW.company_id, 'port_change', 'open_ports', OLD.open_ports::text, NEW.open_ports::text, 'medium');
    END IF;

    IF OLD.technologies IS DISTINCT FROM NEW.technologies THEN
        INSERT INTO asset_drift_events(asset_id, company_id, drift_kind, field_name, old_value, new_value, severity)
        VALUES (NEW.id, NEW.company_id, 'tech_change', 'technologies', array_to_string(OLD.technologies, ','), array_to_string(NEW.technologies, ','), 'low');
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_assets_drift ON assets;
CREATE TRIGGER trg_assets_drift
    AFTER INSERT OR UPDATE OF status_code, page_title, open_ports, technologies ON assets
    FOR EACH ROW EXECUTE FUNCTION trg_fn_asset_drift();

ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS on_asset_drift BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS asset_drift_message TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS scheduled_jobs (
    id               BIGSERIAL PRIMARY KEY,
    name             TEXT NOT NULL,
    enabled          BOOLEAN NOT NULL DEFAULT true,
    cron_expr        TEXT NOT NULL DEFAULT '',
    interval_minutes INTEGER NOT NULL DEFAULT 1440,
    collection_id    BIGINT REFERENCES asset_collections(id) ON DELETE SET NULL,
    company_id       BIGINT REFERENCES companies(id) ON DELETE SET NULL,
    agent_key        TEXT NOT NULL DEFAULT 'auto',
    goal_template    TEXT NOT NULL,
    verify_funnel    BOOLEAN NOT NULL DEFAULT true,
    last_run_at      TIMESTAMPTZ,
    next_run_at      TIMESTAMPTZ,
    last_status      TEXT NOT NULL DEFAULT 'idle',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
DROP TRIGGER IF EXISTS trg_scheduled_jobs_upd ON scheduled_jobs;
CREATE TRIGGER trg_scheduled_jobs_upd BEFORE UPDATE ON scheduled_jobs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS scheduled_job_runs (
    id                  BIGSERIAL PRIMARY KEY,
    job_id              BIGINT NOT NULL REFERENCES scheduled_jobs(id) ON DELETE CASCADE,
    task_id             BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    status              TEXT NOT NULL DEFAULT 'running',
    new_findings        INTEGER NOT NULL DEFAULT 0,
    resolved_findings   INTEGER NOT NULL DEFAULT 0,
    persisting_findings INTEGER NOT NULL DEFAULT 0,
    drift_events        INTEGER NOT NULL DEFAULT 0,
    finding_diff        JSONB NOT NULL DEFAULT '{}'::jsonb,
    error_text          TEXT NOT NULL DEFAULT '',
    started_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at         TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_sched_runs_job ON scheduled_job_runs(job_id, id DESC);
