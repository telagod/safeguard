package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNotificationChannelBusy    = errors.New("notification channel is in use, review its current status before deleting")
	ErrNotificationReviewRequired = errors.New("review outstanding or in-flight notification deliveries before deleting this channel")
	ErrNotificationReviewChanged  = errors.New("delivery changed, is not on hold, or has already been reviewed")
	ErrNotificationClaimChanged   = errors.New("notification claim is stale or already in use")
)

const unconfirmedNotificationReason = "Held: delivery acknowledgement could not be confirmed"

// NotificationReceipt covers a prefix of the rendered group. Only a proven
// rejection is safe to retry. The zero value is deliberately ambiguous.
type NotificationReceipt struct {
	Delivered int
	Rejected  bool
	Permanent bool
	Reason    string
	Backoff   []time.Duration
}

func notificationClaims(ds []*NotificationDelivery) ([]int64, []int64, error) {
	ids := make([]int64, 0, len(ds))
	versions := make([]int64, 0, len(ds))
	seen := make(map[int64]bool, len(ds))
	for _, dl := range ds {
		if dl == nil || dl.ChannelID != ds[0].ChannelID || seen[dl.ID] || dl.ClaimVersion < 1 {
			return nil, nil, ErrNotificationClaimChanged
		}
		seen[dl.ID] = true
		ids = append(ids, dl.ID)
		versions = append(versions, dl.ClaimVersion)
	}
	return ids, versions, nil
}

// Commit independently of the receipt transaction. Even if the receipt
// transaction rolls back after a successful send, the lease is no longer
// sufficient to acquire or resend any part of this group.
func (d *DB) fenceNotificationClaims(ctx context.Context, ds []*NotificationDelivery) error {
	ids, versions, err := notificationClaims(ds)
	if err != nil {
		return err
	}
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var channelID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM notification_channels WHERE id=$1 FOR SHARE`, ds[0].ChannelID).Scan(&channelID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE notification_deliveries d SET send_fenced_at=clock_timestamp()
		FROM unnest($1::bigint[],$2::bigint[]) AS c(id,version)
		WHERE d.id=c.id AND d.channel_id=$3 AND d.claim_version=c.version
		  AND d.state='sending' AND NOT d.held AND d.send_fenced_at IS NULL
		  AND d.next_attempt_at>clock_timestamp()`, ids, versions, channelID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != int64(len(ds)) {
		return ErrNotificationClaimChanged
	}
	return tx.Commit()
}

// SweepUnconfirmedNotifications never releases a fence. An active send holds
// the delivery row until its receipt is committed, so skip it without waiting.
func (d *DB) SweepUnconfirmedNotifications(ctx context.Context) (int64, error) {
	res, err := d.ExecContext(ctx, `WITH expired AS (
		SELECT id FROM notification_deliveries WHERE state='sending'
		AND send_fenced_at IS NOT NULL AND next_attempt_at<=now()
		ORDER BY next_attempt_at,id LIMIT 500 FOR UPDATE SKIP LOCKED
	) UPDATE notification_deliveries d SET state='skipped',held=true,last_error=$1
	FROM expired WHERE d.id=expired.id`, unconfirmedNotificationReason)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// FailUnsentNotifications is only for local rendering failures, before any
// external attempt. The old attempt counter can be reset, the version cannot.
func (d *DB) FailUnsentNotifications(ctx context.Context, ds []*NotificationDelivery, reason string) error {
	ids, versions, err := notificationClaims(ds)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE notification_deliveries d SET state='failed', last_error=$3
		FROM unnest($1::bigint[],$2::bigint[]) AS c(id,version)
		WHERE d.id=c.id AND d.claim_version=c.version AND d.state='sending' AND NOT d.held AND d.send_fenced_at IS NULL`, ids, versions, truncateNotifyError(reason))
	return err
}

// Persist a manual resolution as a separate fact. Never fabricate the original
// sent_at timestamp, authorize a retry, or rebind the event to a new audience.
func (d *DB) ReviewNotificationDelivery(ctx context.Context, id, version int64, decision, reason, actor string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 || strings.TrimSpace(actor) == "" || (decision != "closed" && decision != "received") {
		return errors.New("invalid delivery review")
	}
	res, err := d.ExecContext(ctx, `INSERT INTO notification_delivery_reviews(
		delivery_id,event_id,channel_id,claim_version,was_unconfirmed,decision,reason,actor)
		SELECT id,event_id,channel_id,claim_version,send_fenced_at IS NOT NULL,$3,$4,$5
		FROM notification_deliveries
		WHERE id=$1 AND claim_version=$2 AND held AND state IN ('skipped','failed')
		AND ($3='closed' OR send_fenced_at IS NOT NULL)
		FOR UPDATE ON CONFLICT (delivery_id) DO NOTHING`, id, version, decision, reason, actor)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrNotificationReviewChanged
	}
	return nil
}

func settleNotificationReceipt(ctx context.Context, tx *sql.Tx, ds []*NotificationDelivery, ids []int64, r NotificationReceipt) error {
	if r.Delivered > 0 && r.Delivered <= len(ids) && !r.Rejected {
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='sent',sent_at=clock_timestamp(),last_error='',send_fenced_at=NULL
			WHERE id=ANY($1::bigint[])`, ids[:r.Delivered]); err != nil {
			return err
		}
		if r.Delivered == len(ids) {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries
			SET state='pending',attempts=GREATEST(attempts-1,0),next_attempt_at=now(),send_fenced_at=NULL,
			    last_error='Message length limit reached, remaining entries queued for the next batch'
			WHERE id=ANY($1::bigint[])`, ids[r.Delivered:])
		return err
	}
	if !r.Rejected || r.Delivered != 0 {
		_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='skipped',held=true,last_error=$2
			WHERE id=ANY($1::bigint[])`, ids, unconfirmedNotificationReason)
		return err
	}
	// All rows are locked. Apply the original per-entry retry budget in one
	// statement even when the digest includes entries of different ages.
	delays := make([]float64, len(ds))
	for i, dl := range ds {
		if len(r.Backoff) > 0 && dl.Attempts >= 0 {
			delays[i] = r.Backoff[min(dl.Attempts, len(r.Backoff)-1)].Seconds()
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries d SET send_fenced_at=NULL,
		state=CASE WHEN $3 OR attempts>=$4 THEN 'failed' ELSE 'pending' END,
		next_attempt_at=clock_timestamp()+make_interval(secs=>c.delay),
		last_error=CASE WHEN NOT $3 AND attempts>=$4 THEN $6 ELSE $5 END
		FROM unnest($1::bigint[],$2::float8[]) AS c(id,delay) WHERE d.id=c.id`,
		ids, delays, r.Permanent || len(r.Backoff) == 0, MaxNotifyAttempts, truncateNotifyError(r.Reason),
		truncateNotifyError(fmt.Sprintf("still failing after %d attempts: %s", MaxNotifyAttempts, r.Reason)))
	return err
}
