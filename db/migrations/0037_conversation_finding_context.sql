-- Direct single-finding / single-briefing conversation linking (0037).

ALTER TABLE conversations ADD COLUMN IF NOT EXISTS finding_id BIGINT REFERENCES findings(id) ON DELETE SET NULL;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS finding_context_key TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_conversations_finding ON conversations(finding_id, updated_at DESC) WHERE finding_id IS NOT NULL;
