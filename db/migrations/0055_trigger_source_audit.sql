-- A sequence number is allocated before commit. The scheduler can see the
-- next row while a lower ID is still uncommitted. Record only matching
-- subscriptions, in the writer's transaction. These are audit references,
-- never input to a run. A normal scan discards them after its receipt commits.
CREATE TABLE IF NOT EXISTS scheduler_source_marks (
    event_kind TEXT NOT NULL,
    event_id BIGINT NOT NULL,
    trigger_id BIGINT NOT NULL,
    task_id BIGINT NOT NULL,
    subscription_revision BIGINT NOT NULL,
    agent_key TEXT NOT NULL,
    PRIMARY KEY (event_kind, event_id, trigger_id, task_id)
);

-- Legacy tool_names is JSON in a text field. A malformed subscription must
-- never prevent the source activity from being stored.
CREATE OR REPLACE FUNCTION safeguard_audit_tool_match(names TEXT, tool_name TEXT)
RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE STRICT AS $$
BEGIN
    IF names = '' THEN RETURN FALSE; END IF;
    RETURN EXISTS (
        SELECT 1 FROM jsonb_array_elements(names::jsonb) AS x(v)
        WHERE jsonb_typeof(v)='string' AND lower(v #>> '{}')=lower(tool_name)
    );
EXCEPTION WHEN data_exception THEN
    RETURN FALSE;
END
$$;

CREATE OR REPLACE FUNCTION safeguard_mark_trigger_source() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    topic TEXT := TG_ARGV[0];
    owner_id BIGINT := 0;
    tool_key TEXT;
BEGIN
    IF topic='task_create' THEN
        owner_id := NEW.id;
    ELSIF topic IN ('finding','tool_call') THEN
        IF topic='tool_call' THEN
            tool_key := NEW.tool;
            IF NOT EXISTS (SELECT 1 FROM agent_triggers WHERE enabled AND on_tool_call
                           AND active_since < NEW.created_at) THEN RETURN NULL; END IF;
        END IF;
        SELECT id INTO owner_id FROM tasks
            WHERE exploration_id=NEW.exploration_id AND deleted_at IS NULL;
        IF NOT FOUND THEN RETURN NULL; END IF;
    END IF;

    INSERT INTO scheduler_source_marks(event_kind,event_id,trigger_id,task_id,subscription_revision,agent_key)
    SELECT topic, NEW.id, id, owner_id, subscription_revision, agent_key
    FROM agent_triggers
    WHERE enabled AND active_since < NEW.created_at AND
        CASE topic
            WHEN 'task_create' THEN on_task_create
            WHEN 'finding' THEN on_finding
            WHEN 'asset_drift' THEN on_asset_drift
            WHEN 'tool_call' THEN on_tool_call AND safeguard_audit_tool_match(tool_names,tool_key)
            ELSE FALSE
        END
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS trg_audit_task_create ON tasks;
CREATE TRIGGER trg_audit_task_create AFTER INSERT ON tasks
    FOR EACH ROW WHEN (NEW.deleted_at IS NULL)
    EXECUTE FUNCTION safeguard_mark_trigger_source('task_create');
DROP TRIGGER IF EXISTS trg_audit_finding ON exploration_nodes;
CREATE TRIGGER trg_audit_finding AFTER INSERT ON exploration_nodes
    FOR EACH ROW WHEN (NEW.kind='finding')
    EXECUTE FUNCTION safeguard_mark_trigger_source('finding');
DROP TRIGGER IF EXISTS trg_audit_tool_call ON activity;
CREATE TRIGGER trg_audit_tool_call AFTER INSERT ON activity
    FOR EACH ROW WHEN (NEW.kind='tool_result' AND NEW.tool<>''
                       AND NOT (NEW.is_error AND NEW.tool='report_finding'))
    EXECUTE FUNCTION safeguard_mark_trigger_source('tool_call');
DROP TRIGGER IF EXISTS trg_audit_asset_drift ON asset_drift_events;
CREATE TRIGGER trg_audit_asset_drift AFTER INSERT ON asset_drift_events
    FOR EACH ROW EXECUTE FUNCTION safeguard_mark_trigger_source('asset_drift');
