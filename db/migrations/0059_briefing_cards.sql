-- AI-curated briefing cards. One card is the AI's judgment of one finding (or
-- one extracted secret inside it): whether it is confirmed valid, what kind of
-- result it is, what it means, its proof, and its value. The briefing page
-- shows only confirmed/limited cards; rejected/unverified cards stay for audit.
CREATE TABLE IF NOT EXISTS briefing_cards (
    id                BIGSERIAL PRIMARY KEY,
    finding_id        BIGINT NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    dedup_key         TEXT NOT NULL,
    secret_sha16      TEXT NOT NULL DEFAULT '',
    verdict           TEXT NOT NULL CHECK (verdict IN ('confirmed','limited','rejected','unverified')),
    kind              TEXT NOT NULL DEFAULT 'other',
    category          TEXT NOT NULL DEFAULT '',
    provider          TEXT NOT NULL DEFAULT '',
    title             TEXT NOT NULL DEFAULT '',
    what              TEXT NOT NULL DEFAULT '',
    capability        TEXT NOT NULL DEFAULT '',
    evidence          TEXT NOT NULL DEFAULT '',
    target            TEXT NOT NULL DEFAULT '',
    secret_plain      TEXT NOT NULL DEFAULT '',
    verify_cmd        TEXT NOT NULL DEFAULT '',
    value             TEXT NOT NULL DEFAULT 'low' CHECK (value IN ('high','medium','low')),
    value_reason      TEXT NOT NULL DEFAULT '',
    confidence        TEXT NOT NULL DEFAULT 'medium' CHECK (confidence IN ('high','medium','low')),
    next_step         TEXT NOT NULL DEFAULT '',
    reason            TEXT NOT NULL DEFAULT '',
    input_fingerprint TEXT NOT NULL DEFAULT '',
    model             TEXT NOT NULL DEFAULT '',
    language          TEXT NOT NULL DEFAULT '',
    curated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (finding_id, dedup_key)
);
CREATE INDEX IF NOT EXISTS idx_briefing_cards_verdict ON briefing_cards(verdict);
CREATE INDEX IF NOT EXISTS idx_briefing_cards_finding ON briefing_cards(finding_id);
CREATE INDEX IF NOT EXISTS idx_briefing_cards_updated ON briefing_cards(updated_at DESC);
DROP TRIGGER IF EXISTS trg_briefing_cards_upd ON briefing_cards;
CREATE TRIGGER trg_briefing_cards_upd BEFORE UPDATE ON briefing_cards
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
