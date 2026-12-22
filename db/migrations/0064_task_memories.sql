-- Cross-task, scope-aware memory. Stores reusable techniques, target notes,
-- payloads, and lessons with provenance. Search uses PostgreSQL full-text
-- search so no vector extension is required.
CREATE TABLE IF NOT EXISTS task_memories (
    id                BIGSERIAL PRIMARY KEY,
    company_id        BIGINT REFERENCES companies(id) ON DELETE SET NULL,
    category          TEXT NOT NULL DEFAULT 'technique' CHECK (category IN ('technique','target','payload','lesson','tool','other')),
    title             TEXT NOT NULL,
    content           TEXT NOT NULL,
    source_task_id    BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    source_finding_id BIGINT REFERENCES findings(id) ON DELETE SET NULL,
    evidence_refs     JSONB NOT NULL DEFAULT '[]'::jsonb,
    confidence        TEXT NOT NULL DEFAULT 'observed' CHECK (confidence IN ('observed','inferred')),
    status            TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','retired')),
    created_by        TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    search            tsvector GENERATED ALWAYS AS (to_tsvector('simple', coalesce(title,'') || ' ' || coalesce(content,''))) STORED,
    UNIQUE NULLS NOT DISTINCT (company_id, title)
);
CREATE INDEX IF NOT EXISTS idx_task_memories_search ON task_memories USING GIN(search);
CREATE INDEX IF NOT EXISTS idx_task_memories_company ON task_memories(company_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_task_memories_source_task ON task_memories(source_task_id);
DROP TRIGGER IF EXISTS trg_task_memories_upd ON task_memories;
CREATE TRIGGER trg_task_memories_upd BEFORE UPDATE ON task_memories
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
