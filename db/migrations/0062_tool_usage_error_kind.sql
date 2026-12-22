-- Coarse error classification for tool-design audits (validation, permission,
-- network, internal, tool, timeout, canceled). No arguments or output stored.
ALTER TABLE tool_usage ADD COLUMN IF NOT EXISTS error_kind TEXT NOT NULL DEFAULT '';
