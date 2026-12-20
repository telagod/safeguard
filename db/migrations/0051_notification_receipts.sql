-- A lease only covers local work. Commit this fence before invoking a
-- transport. A crash after that point requires explicit reconciliation.
ALTER TABLE notification_deliveries
    ADD COLUMN IF NOT EXISTS claim_version BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS send_fenced_at TIMESTAMPTZ;

-- Previous binaries could be anywhere between claim and acknowledgement.
UPDATE notification_deliveries
SET state='skipped', held=true, send_fenced_at=clock_timestamp(),
    last_error='Held: delivery acknowledgement unknown before upgrade'
WHERE state='sending' AND claim_version=0;

CREATE INDEX IF NOT EXISTS idx_notification_unconfirmed
    ON notification_deliveries(next_attempt_at,id)
    WHERE state='sending' AND send_fenced_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notification_pending_reviews
    ON notification_deliveries(id DESC) WHERE held;

-- A channel can eventually be removed along with its delivery history.
-- Keep a minimal, independent audit trail, without credentials or payloads.
CREATE TABLE IF NOT EXISTS notification_delivery_reviews (
    delivery_id BIGINT PRIMARY KEY,
    event_id BIGINT NOT NULL,
    channel_id BIGINT NOT NULL,
    claim_version BIGINT NOT NULL,
    was_unconfirmed BOOLEAN NOT NULL,
    decision TEXT NOT NULL CHECK (decision IN ('closed','received')),
    reason TEXT NOT NULL,
    actor TEXT NOT NULL,
    reviewed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CHECK (decision <> 'received' OR was_unconfirmed)
);

CREATE INDEX IF NOT EXISTS idx_notification_claimable
    ON notification_deliveries (channel_id, next_attempt_at, id)
    WHERE state IN ('pending','sending') AND NOT held AND send_fenced_at IS NULL;
