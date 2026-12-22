-- Conversation inbox: lifecycle, triage/outcome, token/cost stats, branch and
-- task links, and message-level search. The chat page no longer downloads every
-- thread on each poll; these columns power server-side pagination, smart views,
-- archive/trash, AI triage, and resume recaps.

ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_activity_at TIMESTAMPTZ;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_activity_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_activity_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_activity_error BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_message_preview TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_read_activity_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS turn_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS error_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS total_input_tokens BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS total_output_tokens BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS total_cache_read_tokens BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS total_cache_write_tokens BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS cost_micros BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS outcome_summary TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS outcome_next_steps TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS outcome_tags TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS outcome_analyzed_at TIMESTAMPTZ;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS outcome_cursor BIGINT NOT NULL DEFAULT 0;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS deleted_by TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS purge_after TIMESTAMPTZ;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS snoozed_until TIMESTAMPTZ;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS parent_conversation_id BIGINT REFERENCES conversations(id) ON DELETE SET NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS branch_from_activity_id BIGINT;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS branch_label TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS branch_root_id BIGINT;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS task_id BIGINT REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS merged_into_id BIGINT REFERENCES conversations(id) ON DELETE SET NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS title_source TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_run_status TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS last_run_error TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_conversations_live ON conversations(last_activity_at DESC, id DESC)
    WHERE deleted_at IS NULL AND archived_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_archived ON conversations(archived_at DESC, id DESC)
    WHERE deleted_at IS NULL AND archived_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_trash ON conversations(deleted_at DESC, id DESC)
    WHERE deleted_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_agent_live ON conversations(agent_key, last_activity_at DESC, id DESC)
    WHERE deleted_at IS NULL AND archived_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_outcome ON conversations(outcome) WHERE outcome <> '';
CREATE INDEX IF NOT EXISTS idx_conversations_task ON conversations(task_id, updated_at DESC) WHERE task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_parent ON conversations(parent_conversation_id, created_at)
    WHERE parent_conversation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_tags ON conversations USING GIN(outcome_tags);
CREATE INDEX IF NOT EXISTS idx_conversations_purge ON conversations(purge_after)
    WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL;

-- Backfill the denormalised inbox columns once for existing threads.
UPDATE conversations c SET
    last_activity_at = COALESCE((SELECT max(a.created_at) FROM conversation_activities a WHERE a.conversation_id = c.id), c.updated_at),
    last_activity_id = COALESCE((SELECT a.id FROM conversation_activities a WHERE a.conversation_id = c.id ORDER BY a.id DESC LIMIT 1), 0),
    last_activity_kind = COALESCE((SELECT a.kind FROM conversation_activities a WHERE a.conversation_id = c.id ORDER BY a.id DESC LIMIT 1), ''),
    last_activity_error = COALESCE((SELECT a.is_error FROM conversation_activities a WHERE a.conversation_id = c.id ORDER BY a.id DESC LIMIT 1), false),
    last_message_preview = COALESCE((
        SELECT left(COALESCE(NULLIF(a.summary, ''), NULLIF(a.detail, ''), ''), 240)
        FROM conversation_activities a
        WHERE a.conversation_id = c.id AND a.kind IN ('user', 'text', 'result')
        ORDER BY a.id DESC LIMIT 1
    ), ''),
    turn_count = (SELECT count(*) FROM conversation_activities a WHERE a.conversation_id = c.id AND a.kind = 'user'),
    error_count = (SELECT count(*) FROM conversation_activities a WHERE a.conversation_id = c.id AND a.is_error),
    total_input_tokens = COALESCE((SELECT sum(a.input_tokens) FROM conversation_activities a WHERE a.conversation_id = c.id AND a.kind = 'result'), 0),
    total_output_tokens = COALESCE((SELECT sum(a.output_tokens) FROM conversation_activities a WHERE a.conversation_id = c.id AND a.kind = 'result'), 0),
    total_cache_read_tokens = COALESCE((SELECT sum(a.cache_read_tokens) FROM conversation_activities a WHERE a.conversation_id = c.id AND a.kind = 'result'), 0),
    total_cache_write_tokens = COALESCE((SELECT sum(a.cache_write_tokens) FROM conversation_activities a WHERE a.conversation_id = c.id AND a.kind = 'result'), 0)
WHERE c.last_activity_at IS NULL;

-- Keep the denormalised stats current for every activity insert, regardless of
-- which code path (chat turn, trigger, retest, side question) wrote the step.
CREATE OR REPLACE FUNCTION sync_conversation_activity_stats() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE conversations SET
        last_activity_at = GREATEST(COALESCE(last_activity_at, NEW.created_at), NEW.created_at),
        last_activity_id = NEW.id,
        last_activity_kind = COALESCE(NEW.kind, ''),
        last_activity_error = COALESCE(NEW.is_error, false),
        last_message_preview = CASE
            WHEN NEW.kind IN ('user', 'text', 'result') AND COALESCE(NEW.summary, '') <> '' THEN left(NEW.summary, 240)
            ELSE last_message_preview
        END,
        turn_count = turn_count + CASE WHEN NEW.kind = 'user' THEN 1 ELSE 0 END,
        error_count = error_count + CASE WHEN NEW.is_error THEN 1 ELSE 0 END,
        total_input_tokens = total_input_tokens + CASE WHEN NEW.kind = 'result' THEN COALESCE(NEW.input_tokens, 0) ELSE 0 END,
        total_output_tokens = total_output_tokens + CASE WHEN NEW.kind = 'result' THEN COALESCE(NEW.output_tokens, 0) ELSE 0 END,
        total_cache_read_tokens = total_cache_read_tokens + CASE WHEN NEW.kind = 'result' THEN COALESCE(NEW.cache_read_tokens, 0) ELSE 0 END,
        total_cache_write_tokens = total_cache_write_tokens + CASE WHEN NEW.kind = 'result' THEN COALESCE(NEW.cache_write_tokens, 0) ELSE 0 END
    WHERE id = NEW.conversation_id;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_conversation_activity_stats ON conversation_activities;
CREATE TRIGGER trg_conversation_activity_stats AFTER INSERT ON conversation_activities
    FOR EACH ROW EXECUTE FUNCTION sync_conversation_activity_stats();

-- Message-level search index. A trigger keeps it in sync for every activity
-- insert/update; the table is intentionally separate from the activity row so
-- large tool details are bounded to 8 KiB for indexing.
CREATE TABLE IF NOT EXISTS conversation_search (
    activity_id     BIGINT PRIMARY KEY REFERENCES conversation_activities(id) ON DELETE CASCADE,
    conversation_id BIGINT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    kind            TEXT NOT NULL DEFAULT '',
    summary         TEXT NOT NULL DEFAULT '',
    detail_text     TEXT NOT NULL DEFAULT '',
    search          tsvector GENERATED ALWAYS AS (
        to_tsvector('simple', coalesce(summary, '') || ' ' || coalesce(detail_text, ''))
    ) STORED
);
CREATE INDEX IF NOT EXISTS idx_conversation_search_conv ON conversation_search(conversation_id, activity_id);
CREATE INDEX IF NOT EXISTS idx_conversation_search_fts ON conversation_search USING GIN(search);

CREATE OR REPLACE FUNCTION sync_conversation_search() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind IN ('user', 'text', 'result', 'tool_result', 'intent') THEN
        INSERT INTO conversation_search(activity_id, conversation_id, kind, summary, detail_text)
        VALUES (NEW.id, NEW.conversation_id, COALESCE(NEW.kind, ''), COALESCE(NEW.summary, ''), left(COALESCE(NEW.detail, ''), 8000))
        ON CONFLICT (activity_id) DO UPDATE SET
            kind = EXCLUDED.kind,
            summary = EXCLUDED.summary,
            detail_text = EXCLUDED.detail_text;
    ELSE
        DELETE FROM conversation_search WHERE activity_id = NEW.id;
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_conversation_search ON conversation_activities;
CREATE TRIGGER trg_conversation_search AFTER INSERT OR UPDATE OF kind, summary, detail ON conversation_activities
    FOR EACH ROW EXECUTE FUNCTION sync_conversation_search();

INSERT INTO conversation_search(activity_id, conversation_id, kind, summary, detail_text)
SELECT id, conversation_id, COALESCE(kind, ''), COALESCE(summary, ''), left(COALESCE(detail, ''), 8000)
FROM conversation_activities
WHERE kind IN ('user', 'text', 'result', 'tool_result', 'intent')
ON CONFLICT (activity_id) DO NOTHING;

-- Attribute LLM spend to the owning conversation. llm_usage is created by
-- migration 0002, so it exists by the time this migration runs.
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS conversation_id BIGINT;
CREATE INDEX IF NOT EXISTS idx_llm_usage_conversation ON llm_usage(conversation_id)
    WHERE conversation_id IS NOT NULL;

CREATE OR REPLACE FUNCTION sync_conversation_cost() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.conversation_id IS NOT NULL THEN
        UPDATE conversations SET cost_micros = cost_micros + COALESCE(NEW.cost_micros, 0)
        WHERE id = NEW.conversation_id;
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_llm_usage_conversation_cost ON llm_usage;
CREATE TRIGGER trg_llm_usage_conversation_cost AFTER INSERT ON llm_usage
    FOR EACH ROW EXECUTE FUNCTION sync_conversation_cost();
