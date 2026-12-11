-- Actionable POE-backed vulnerability reports, Evolution Radar capability gap ledger,
-- and hierarchical multi-agent delegation span tracking.

CREATE TABLE IF NOT EXISTS action_reports (
    id               BIGSERIAL PRIMARY KEY,
    finding_id       BIGINT REFERENCES findings(id) ON DELETE CASCADE,
    task_id          BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    title            TEXT NOT NULL,
    audience         TEXT NOT NULL DEFAULT 'bug_bounty' CHECK (audience IN ('bug_bounty','blue_team','executive')),
    severity         TEXT NOT NULL DEFAULT 'medium',
    cvss_vector      TEXT NOT NULL DEFAULT '',
    cvss_score       NUMERIC(3,1) NOT NULL DEFAULT 0.0,
    reproduction_md  TEXT NOT NULL DEFAULT '',
    impact_md        TEXT NOT NULL DEFAULT '',
    remediation_md   TEXT NOT NULL DEFAULT '',
    body_md          TEXT NOT NULL DEFAULT '',
    poe_snapshot_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    status           TEXT NOT NULL DEFAULT 'draft',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_action_reports_finding ON action_reports(finding_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_action_reports_task    ON action_reports(task_id, id DESC);
DROP TRIGGER IF EXISTS trg_action_reports_upd ON action_reports;
CREATE TRIGGER trg_action_reports_upd BEFORE UPDATE ON action_reports
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS capability_gaps (
    id                         BIGSERIAL PRIMARY KEY,
    task_id                    BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    agent_key                  TEXT NOT NULL DEFAULT '',
    category                   TEXT NOT NULL DEFAULT 'tool',
    title                      TEXT NOT NULL,
    detail                     TEXT NOT NULL DEFAULT '',
    suggested_tool_or_verifier TEXT NOT NULL DEFAULT '',
    occurrences                INTEGER NOT NULL DEFAULT 1,
    status                     TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','planned','resolved','ignored')),
    last_seen_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_capability_gaps_dedup ON capability_gaps (LOWER(title), category);
CREATE INDEX IF NOT EXISTS idx_capability_gaps_status ON capability_gaps(status, occurrences DESC, last_seen_at DESC);

CREATE TABLE IF NOT EXISTS agent_delegation_spans (
    id             BIGSERIAL PRIMARY KEY,
    span_id        TEXT NOT NULL UNIQUE,
    parent_span_id TEXT NOT NULL DEFAULT '',
    task_id        BIGINT REFERENCES tasks(id) ON DELETE CASCADE,
    caller_agent   TEXT NOT NULL DEFAULT '',
    callee_agent   TEXT NOT NULL,
    objective      TEXT NOT NULL,
    status         TEXT NOT NULL DEFAULT 'running',
    result_summary TEXT NOT NULL DEFAULT '',
    duration_ms    INTEGER NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at    TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_delegation_spans_task ON agent_delegation_spans(task_id, id DESC);
