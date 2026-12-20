-- Never infer a historical authorization or source version from today's
-- finding. A legacy support remains readable in history, ineligible for reuse
-- until a normal extraction checks the current source.
ALTER TABLE rsi_lesson_evidence ADD COLUMN IF NOT EXISTS source_digest BYTEA;
-- Only a withdrawal performed by disposition processing can be undone by
-- a subsequent reversal. Unknown/manual withdrawals stay out of extraction.
ALTER TABLE rsi_lesson_evidence ADD COLUMN IF NOT EXISTS disposition_withdrawal BOOLEAN;
CREATE INDEX IF NOT EXISTS idx_lesson_evidence_source_history
  ON rsi_lesson_evidence(source_kind,source_id,id DESC);
CREATE INDEX IF NOT EXISTS idx_lesson_usage_injected_task
  ON rsi_lesson_usage(task_id,lesson_id) WHERE mode='inject';
