-- Per-profile HTTP status-code error handling rules (overlaid onto the global
-- llm_retry_policy.error_rules at runtime).

ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS retry_error_rules JSONB NOT NULL DEFAULT '[]'::jsonb;
