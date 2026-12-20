-- Old reports and older task archives have no recorded selection statistics.
ALTER TABLE action_reports ADD COLUMN IF NOT EXISTS scope_stats JSONB;

-- Keep only a version and a recipient fingerprint in delivery history.
-- Unsent pre-migration rows have no verifiable recipient binding.
ALTER TABLE notification_channels ADD COLUMN IF NOT EXISTS audience_version BIGINT NOT NULL DEFAULT 1;
ALTER TABLE notification_channels ADD COLUMN IF NOT EXISTS audience_since TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp();
ALTER TABLE notification_deliveries ADD COLUMN IF NOT EXISTS audience_version BIGINT NOT NULL DEFAULT 0;
ALTER TABLE notification_deliveries ADD COLUMN IF NOT EXISTS audience_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE notification_deliveries ADD COLUMN IF NOT EXISTS held BOOLEAN NOT NULL DEFAULT false;
UPDATE notification_deliveries
SET state='skipped', held=true, last_error='Held: recipient and scope were not recorded before migration'
WHERE audience_version=0 AND NOT held AND state IN ('pending','sending','failed','skipped');
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_channel_held
    ON notification_deliveries(channel_id) WHERE held;
