-- Keep existing choices, including a deliberate 'all'. Merging remains
-- bounded by task and policy in every mode.
ALTER TABLE agents ALTER COLUMN trigger_merge_mode SET DEFAULT 'by_task';

-- This is an audit record, never a work queue. No event body, arguments or
-- model output are retained. IDs survive deletion of the original objects.
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS subscription_revision BIGINT NOT NULL DEFAULT 1;
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS active_since TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp();
CREATE TABLE IF NOT EXISTS scheduler_deliveries (
    id BIGSERIAL PRIMARY KEY,
    trigger_id BIGINT NOT NULL,
    agent_key TEXT NOT NULL,
    subscription_revision BIGINT NOT NULL,
    event_kind TEXT NOT NULL,
    event_id BIGINT NOT NULL,
    task_id BIGINT NOT NULL DEFAULT 0,
    event_version BIGINT NOT NULL DEFAULT 0,
    outcome TEXT NOT NULL DEFAULT 'unknown'
        CHECK (outcome IN ('unknown','failed','skipped','recorded')),
    reason TEXT NOT NULL DEFAULT 'unconfirmed',
    conversation_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Even an edited subscription cannot replay an already consumed event.
    UNIQUE (trigger_id, event_kind, event_id, task_id, event_version)
);
CREATE INDEX IF NOT EXISTS scheduler_deliveries_agent_history ON scheduler_deliveries(agent_key, id DESC);
