-- Durable batch operations, AI batch plans, conversation recaps and triage runs.
-- One operation row is the receipt for every bulk action across tasks, findings,
-- assets, conversations, archives and worker sessions; per-item rows hold the
-- before/after snapshot used by undo and CSV export.

CREATE TABLE IF NOT EXISTS batch_operations (
    id               BIGSERIAL PRIMARY KEY,
    actor            TEXT NOT NULL DEFAULT '',
    entity           TEXT NOT NULL,
    action           TEXT NOT NULL,
    scope            JSONB NOT NULL DEFAULT '{}'::jsonb,
    params           JSONB NOT NULL DEFAULT '{}'::jsonb,
    idempotency_key  TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'queued',
    total            INTEGER NOT NULL DEFAULT 0,
    done             INTEGER NOT NULL DEFAULT 0,
    succeeded        INTEGER NOT NULL DEFAULT 0,
    failed           INTEGER NOT NULL DEFAULT 0,
    skipped          INTEGER NOT NULL DEFAULT 0,
    undoable         BOOLEAN NOT NULL DEFAULT false,
    undo_deadline    TIMESTAMPTZ,
    undone_at        TIMESTAMPTZ,
    error            TEXT NOT NULL DEFAULT '',
    summary          JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at       TIMESTAMPTZ,
    completed_at     TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_batch_operations_idem
    ON batch_operations(actor, idempotency_key)
    WHERE idempotency_key <> '';
CREATE INDEX IF NOT EXISTS idx_batch_operations_recent ON batch_operations(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_batch_operations_status ON batch_operations(status, created_at DESC);

CREATE TABLE IF NOT EXISTS batch_operation_items (
    id            BIGSERIAL PRIMARY KEY,
    operation_id  BIGINT NOT NULL REFERENCES batch_operations(id) ON DELETE CASCADE,
    entity_id     TEXT NOT NULL,
    entity_label  TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'pending',
    error         TEXT NOT NULL DEFAULT '',
    before        JSONB,
    after         JSONB,
    receipt       JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_batch_operation_items_op ON batch_operation_items(operation_id, status, id);
DROP TRIGGER IF EXISTS trg_batch_operation_items_upd ON batch_operation_items;
CREATE TRIGGER trg_batch_operation_items_upd BEFORE UPDATE ON batch_operation_items
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS batch_plans (
    id              BIGSERIAL PRIMARY KEY,
    actor           TEXT NOT NULL DEFAULT '',
    utterance       TEXT NOT NULL DEFAULT '',
    entity          TEXT NOT NULL,
    action          TEXT NOT NULL,
    filter          JSONB NOT NULL DEFAULT '{}'::jsonb,
    params          JSONB NOT NULL DEFAULT '{}'::jsonb,
    explanation     TEXT NOT NULL DEFAULT '',
    risk            TEXT NOT NULL DEFAULT 'low',
    estimated_count INTEGER NOT NULL DEFAULT 0,
    token           TEXT NOT NULL UNIQUE,
    expires_at      TIMESTAMPTZ NOT NULL,
    used_at         TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS conversation_recaps (
    conversation_id  BIGINT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
    activity_cursor  BIGINT NOT NULL DEFAULT 0,
    summary          TEXT NOT NULL DEFAULT '',
    next_step        TEXT NOT NULL DEFAULT '',
    suggested_prompt TEXT NOT NULL DEFAULT '',
    open_questions   TEXT NOT NULL DEFAULT '',
    model            TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS conversation_triage_runs (
    id             BIGSERIAL PRIMARY KEY,
    status         TEXT NOT NULL DEFAULT 'running',
    model          TEXT NOT NULL DEFAULT '',
    llm_profile_id BIGINT,
    filter         JSONB NOT NULL DEFAULT '{}'::jsonb,
    total          INTEGER NOT NULL DEFAULT 0,
    processed      INTEGER NOT NULL DEFAULT 0,
    error          TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at   TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS conversation_triage_items (
    id              BIGSERIAL PRIMARY KEY,
    run_id          BIGINT NOT NULL REFERENCES conversation_triage_runs(id) ON DELETE CASCADE,
    conversation_id BIGINT NOT NULL,
    action          TEXT NOT NULL,
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    reason          TEXT NOT NULL DEFAULT '',
    confidence      TEXT NOT NULL DEFAULT '',
    accepted        BOOLEAN NOT NULL DEFAULT true,
    applied_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_conversation_triage_items_run ON conversation_triage_items(run_id, id);

-- Soft delete for findings so batch delete is reversible from Trash.
ALTER TABLE findings ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS deleted_by TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS purge_after TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_findings_deleted ON findings(deleted_at DESC, id DESC)
    WHERE deleted_at IS NOT NULL;

-- Provenance link for memories promoted from a conversation.
ALTER TABLE task_memories ADD COLUMN IF NOT EXISTS source_conversation_id BIGINT;
CREATE INDEX IF NOT EXISTS idx_task_memories_source_conversation ON task_memories(source_conversation_id)
    WHERE source_conversation_id IS NOT NULL;
