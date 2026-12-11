-- V2 Gated Verification Funnel: builtin + encrypted custom YAML verifiers,
-- verification_runs audit trail with POE traffic_evidence_snapshots linkage,
-- and findings funnel stage / verdict / value_tier columns.

CREATE TABLE IF NOT EXISTS verifiers (
    id          BIGSERIAL PRIMARY KEY,
    key         TEXT NOT NULL UNIQUE CHECK (key ~ '^[a-z0-9][a-z0-9_.-]{0,95}$'),
    name        TEXT NOT NULL,
    category    TEXT NOT NULL DEFAULT 'general',
    kind        TEXT NOT NULL CHECK (kind IN ('builtin','yaml')),
    yaml_body   TEXT NOT NULL DEFAULT '',
    enabled     BOOLEAN NOT NULL DEFAULT true,
    builtin     BOOLEAN NOT NULL DEFAULT false,
    timeout_ms  INTEGER NOT NULL DEFAULT 10000,
    description TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
DROP TRIGGER IF EXISTS trg_verifiers_upd ON verifiers;
CREATE TRIGGER trg_verifiers_upd BEFORE UPDATE ON verifiers
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS verification_runs (
    id                   BIGSERIAL PRIMARY KEY,
    finding_id           BIGINT REFERENCES findings(id) ON DELETE CASCADE,
    task_id              BIGINT REFERENCES tasks(id) ON DELETE CASCADE,
    verifier_key         TEXT NOT NULL,
    gate_stage           SMALLINT NOT NULL DEFAULT 1,
    verdict              TEXT NOT NULL CHECK (verdict IN ('confirmed','rejected','inconclusive','error')),
    liveness             TEXT NOT NULL DEFAULT '',
    value_tier           TEXT NOT NULL DEFAULT '',
    provider             TEXT NOT NULL DEFAULT '',
    reason               TEXT NOT NULL DEFAULT '',
    request_summary      TEXT NOT NULL DEFAULT '',
    response_status      INTEGER NOT NULL DEFAULT 0,
    response_excerpt     TEXT NOT NULL DEFAULT '',
    evidence_snapshot_id TEXT REFERENCES traffic_evidence_snapshots(id) ON DELETE SET NULL,
    duration_ms          INTEGER NOT NULL DEFAULT 0,
    metadata             JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_vruns_finding ON verification_runs(finding_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_vruns_task    ON verification_runs(task_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_vruns_verdict ON verification_runs(verdict, created_at DESC);

ALTER TABLE findings ADD COLUMN IF NOT EXISTS funnel_stage   SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS funnel_verdict TEXT NOT NULL DEFAULT 'unverified';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS funnel_reason  TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS verifier_key   TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS value_tier     TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS verified_at    TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_findings_funnel ON findings(funnel_verdict, created_at DESC);
