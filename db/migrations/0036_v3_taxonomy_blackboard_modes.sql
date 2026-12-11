-- Safeguard V3 Architecture: Taxonomy spine, Engagement modes, Typed Intelligence Blackboard & Surface Circuit Breaker (0036).

ALTER TABLE findings ADD COLUMN IF NOT EXISTS finding_category TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS intel_meta JSONB NOT NULL DEFAULT '{}'::jsonb;
CREATE INDEX IF NOT EXISTS idx_findings_category ON findings(finding_category, created_at DESC);

ALTER TABLE tasks ADD COLUMN IF NOT EXISTS engagement_mode TEXT NOT NULL DEFAULT 'hunt'
    CHECK (engagement_mode IN ('hunt','deepen','audit'));
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS seed_finding_ids JSONB NOT NULL DEFAULT '[]'::jsonb;

CREATE TABLE IF NOT EXISTS capability_handles (
    id                BIGSERIAL PRIMARY KEY,
    task_id           BIGINT REFERENCES tasks(id) ON DELETE CASCADE,
    source_finding_id BIGINT REFERENCES findings(id) ON DELETE SET NULL,
    kind              TEXT NOT NULL DEFAULT 'api_key' CHECK (kind IN ('api_key','cookie','jwt','sa_json','ssrf_primitive','ssh_key','session','other')),
    label             TEXT NOT NULL DEFAULT '',
    target_scope      TEXT NOT NULL DEFAULT '',
    secret_plain      TEXT NOT NULL DEFAULT '',
    capabilities      JSONB NOT NULL DEFAULT '{}'::jsonb,
    liveness          TEXT NOT NULL DEFAULT 'unverified' CHECK (liveness IN ('verified_live','quota_limited','observed_usable','unverified','revoked')),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_capability_handles_task ON capability_handles(task_id, liveness, id DESC);
CREATE INDEX IF NOT EXISTS idx_capability_handles_finding ON capability_handles(source_finding_id) WHERE source_finding_id IS NOT NULL;
DROP TRIGGER IF EXISTS trg_capability_handles_upd ON capability_handles;
CREATE TRIGGER trg_capability_handles_upd BEFORE UPDATE ON capability_handles
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS exploration_leads (
    id                   BIGSERIAL PRIMARY KEY,
    task_id              BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    asset_id             BIGINT REFERENCES assets(id) ON DELETE SET NULL,
    target_url           TEXT NOT NULL DEFAULT '',
    surface_category     TEXT NOT NULL DEFAULT '',
    finding_category     TEXT NOT NULL DEFAULT '',
    vulnclass            TEXT NOT NULL DEFAULT '',
    hypothesis           TEXT NOT NULL,
    ev_score             INTEGER NOT NULL DEFAULT 50,
    unlock_handle_id     BIGINT REFERENCES capability_handles(id) ON DELETE SET NULL,
    source_intent_id     BIGINT,
    dispatched_intent_id BIGINT,
    state                TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open','dispatched','done','dismissed')),
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_exploration_leads_task_ev ON exploration_leads(task_id, state, ev_score DESC, id DESC);
DROP TRIGGER IF EXISTS trg_exploration_leads_upd ON exploration_leads;
CREATE TRIGGER trg_exploration_leads_upd BEFORE UPDATE ON exploration_leads
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS dead_ends (
    id           BIGSERIAL PRIMARY KEY,
    task_id      BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    surface_key  TEXT NOT NULL,
    vulnclass    TEXT NOT NULL DEFAULT '*',
    blocker_kind TEXT NOT NULL DEFAULT 'zero_signal' CHECK (blocker_kind IN ('dead_key','waf','gate_constant','clean_verified','zero_signal','funnel_rejected')),
    strike_count INTEGER NOT NULL DEFAULT 1,
    cooled_off   BOOLEAN NOT NULL DEFAULT false,
    proof_ref    TEXT NOT NULL DEFAULT '',
    unlock_hint  TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_dead_ends_task_surface_class ON dead_ends(task_id, surface_key, vulnclass);
CREATE INDEX IF NOT EXISTS idx_dead_ends_task_cooled ON dead_ends(task_id, cooled_off, updated_at DESC);
DROP TRIGGER IF EXISTS trg_dead_ends_upd ON dead_ends;
CREATE TRIGGER trg_dead_ends_upd BEFORE UPDATE ON dead_ends
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
