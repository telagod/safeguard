-- A reference to the actual user input. No payload is copied into the ledger.
-- Keep the reference after an operator deletes a conversation.
ALTER TABLE scheduler_deliveries ADD COLUMN IF NOT EXISTS input_activity_id BIGINT;
CREATE INDEX IF NOT EXISTS scheduler_awaiting_input_idx ON scheduler_deliveries (created_at)
    WHERE outcome='unknown' AND reason='awaiting_input';
