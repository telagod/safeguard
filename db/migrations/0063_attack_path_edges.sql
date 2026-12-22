-- Evidence-backed attack-path edges. The exploration graph records lineage
-- (derived_from/yields/proves); this table records the kill-chain semantics
-- between capabilities, facts, findings, intents, goals, and assets.
CREATE TABLE IF NOT EXISTS attack_path_edges (
    id            BIGSERIAL PRIMARY KEY,
    task_id       BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    exploration_id BIGINT NOT NULL REFERENCES explorations(id) ON DELETE CASCADE,
    from_kind     TEXT NOT NULL CHECK (from_kind IN ('fact','finding','intent','goal','asset')),
    from_id       BIGINT NOT NULL,
    to_kind       TEXT NOT NULL CHECK (to_kind IN ('fact','finding','intent','goal','asset')),
    to_id         BIGINT NOT NULL,
    relation      TEXT NOT NULL CHECK (relation IN ('enables','requires','proves','leads_to')),
    evidence_refs JSONB NOT NULL DEFAULT '[]'::jsonb,
    confidence    TEXT NOT NULL DEFAULT 'inferred' CHECK (confidence IN ('observed','inferred')),
    status        TEXT NOT NULL DEFAULT 'hypothesis' CHECK (status IN ('hypothesis','evidence_backed','refuted')),
    note          TEXT NOT NULL DEFAULT '',
    created_by    TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (exploration_id, from_kind, from_id, to_kind, to_id, relation)
);
CREATE INDEX IF NOT EXISTS idx_attack_path_task ON attack_path_edges(task_id, exploration_id);
CREATE INDEX IF NOT EXISTS idx_attack_path_from ON attack_path_edges(exploration_id, from_kind, from_id);
CREATE INDEX IF NOT EXISTS idx_attack_path_to ON attack_path_edges(exploration_id, to_kind, to_id);
CREATE INDEX IF NOT EXISTS idx_attack_path_status ON attack_path_edges(task_id, status);
DROP TRIGGER IF EXISTS trg_attack_path_edges_upd ON attack_path_edges;
CREATE TRIGGER trg_attack_path_edges_upd BEFORE UPDATE ON attack_path_edges
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
