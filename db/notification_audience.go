package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/telagod/safeguard/notify"
)

const heldNotificationReason = "Held: notification recipient or event scope has changed or cannot be verified"

var ErrNotificationChannelChanged = errors.New("notification channel changed, refresh and review it before continuing")

// Notification destinations include recipients as well as transport endpoints
// (for example a Telegram chat or an email address). Omit only fields known to
// be credential-only so password rotation can use the existing delivery queue.
func notificationAudience(ch *NotificationChannel) (string, notify.Filter, error) {
	var filter notify.Filter
	dec := json.NewDecoder(bytes.NewReader(ch.Filter))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&filter); err != nil || filter.Validate() != nil || string(bytes.TrimSpace(ch.Filter)) == "null" {
		return "", filter, errors.New("invalid notification filter")
	}
	for _, ids := range [][]int64{filter.TaskIDs, filter.AssetIDs} {
		for _, id := range ids {
			if id <= 0 {
				return "", filter, errors.New("invalid notification filter id")
			}
		}
	}
	filter.TaskIDs = sortedUniqueInt64(filter.TaskIDs)
	filter.AssetIDs = sortedUniqueInt64(filter.AssetIDs)
	for _, terms := range []*[]string{&filter.VulnClassInclude, &filter.VulnClassExclude} {
		slices.Sort(*terms)
		*terms = slices.Compact(*terms)
		if len(*terms) == 0 {
			*terms = nil
		}
	}
	var cfg map[string]any
	decoder := json.NewDecoder(bytes.NewReader(ch.Config))
	decoder.UseNumber()
	if err := decoder.Decode(&cfg); err != nil || cfg == nil {
		return "", filter, errors.New("invalid notification configuration")
	}
	switch ch.Kind {
	case notify.KindEmail:
		delete(cfg, "password")
	case notify.KindTelegram:
		delete(cfg, "bot_token")
	case notify.KindDingTalk, notify.KindFeishu:
		delete(cfg, "secret")
	}
	raw, err := json.Marshal([]any{ch.Kind, ch.Mode, filter, cfg})
	if err != nil {
		return "", filter, err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), filter, nil
}

func (d *DB) updateNotificationChannel(ctx context.Context, c *NotificationChannel, sealed string) (int64, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	old, err := scanNotificationChannel(tx.QueryRowContext(ctx, `SELECT `+notificationChannelLockedCols+` FROM notification_channels WHERE id=$1 FOR UPDATE`, c.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotificationChannelNotFound
	}
	if err != nil {
		return 0, err
	}
	if c.UpdatedAt.IsZero() || !old.UpdatedAt.Equal(c.UpdatedAt) {
		return 0, ErrNotificationChannelChanged
	}
	prev, _, prevErr := notificationAudience(old)
	next, _, err := notificationAudience(c)
	if err != nil {
		return 0, err
	}
	changed := prevErr != nil || prev != next || c.IsEnabled() != old.IsEnabled()
	var updated NotificationChannel
	err = tx.QueryRowContext(ctx, `UPDATE notification_channels
 SET name=$2,kind=$3,enabled=$4,config=$5,mode=$6,filter=$7,rate_per_min=$8,
     audience_version=audience_version+CASE WHEN $9 THEN 1 ELSE 0 END,
     audience_since=CASE WHEN $9 THEN clock_timestamp() ELSE audience_since END
 WHERE id=$1 RETURNING updated_at,audience_version,audience_since`, c.ID, c.Name, c.Kind, c.IsEnabled(), sealed, c.Mode, string(c.Filter), c.RatePerMin, changed).Scan(&updated.UpdatedAt, &updated.AudienceVersion, &updated.AudienceSince)
	if err != nil {
		return 0, err
	}
	// The timestamp trigger uses transaction time. A clock adjustment or
	// equal timestamps must never make an old validator valid again.
	if !updated.UpdatedAt.After(old.UpdatedAt) {
		return 0, ErrNotificationChannelChanged
	}
	if changed {
		reason := heldNotificationReason
		if !c.IsEnabled() {
			reason = "channel disabled"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET held=true,
 state=CASE WHEN state IN ('pending','sending') THEN 'skipped' ELSE state END,
 last_error=CASE WHEN state IN ('pending','sending') THEN $2 ELSE last_error END
 WHERE channel_id=$1 AND NOT held AND state IN ('pending','sending','failed','skipped')`, c.ID, reason); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	c.UpdatedAt, c.AudienceVersion, c.AudienceSince = updated.UpdatedAt, updated.AudienceVersion, updated.AudienceSince
	return c.ID, nil
}

// WithNotificationAudience checks the current channel, claim and event ownership
// under the channel's read lock. A configuration update cannot race the bounded
// send callback. The callback receives the current credentials, never a stale
// copy from the dispatcher's earlier channel listing.
func (d *DB) WithNotificationAudience(ctx context.Context, deliveries []*NotificationDelivery, send func(*NotificationChannel) int) error {
	return d.DeliverToNotificationAudience(ctx, deliveries, func(ch *NotificationChannel) NotificationReceipt {
		return NotificationReceipt{Delivered: send(ch)}
	})
}

// DeliverToNotificationAudience retains the current recipient and scope locks
// through receipt storage. Failures after the initial fence cannot be replayed.
func (d *DB) DeliverToNotificationAudience(ctx context.Context, deliveries []*NotificationDelivery, send func(*NotificationChannel) NotificationReceipt) error {
	return d.deliverToNotificationAudience(ctx, deliveries, nil, send)
}

// DeliverRenderedNotification also checks the settings snapshot from which
// this message was rendered. A stale render goes back to pending before I/O.
func (d *DB) DeliverRenderedNotification(ctx context.Context, deliveries []*NotificationDelivery, rendered NotificationSettings, send func(*NotificationChannel) NotificationReceipt) error {
	return d.deliverToNotificationAudience(ctx, deliveries, &rendered, send)
}

func (d *DB) deliverToNotificationAudience(ctx context.Context, deliveries []*NotificationDelivery, rendered *NotificationSettings, send func(*NotificationChannel) NotificationReceipt) error {
	if len(deliveries) == 0 {
		return nil
	}
	if err := d.fenceNotificationClaims(ctx, deliveries); err != nil {
		return err
	}
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	channel, err := scanNotificationChannel(tx.QueryRowContext(ctx, `SELECT `+notificationChannelLockedCols+` FROM notification_channels WHERE id=$1 FOR SHARE`, deliveries[0].ChannelID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	settings, err := lockedNotificationSettings(ctx, tx, false)
	if err != nil {
		return err
	}
	hash, filter, scopeErr := notificationAudience(channel)
	claimed := make(map[int64]*NotificationDelivery, len(deliveries))
	ids := make([]int64, 0, len(deliveries))
	taskIDs := make([]int64, 0, len(deliveries))
	for _, dl := range deliveries {
		if dl.ChannelID != channel.ID || claimed[dl.ID] != nil {
			return errors.New("inconsistent notification delivery group")
		}
		ids = append(ids, dl.ID)
		claimed[dl.ID] = dl
		var owner struct {
			TaskID int64 `json:"task_id"`
		}
		if json.Unmarshal(dl.Snapshot, &owner) == nil && owner.TaskID > 0 {
			taskIDs = append(taskIDs, owner.TaskID)
		}
	}
	// Archive compaction locks tasks before findings. Use the same order,
	// including for digests that cover several tasks. The subsequent check
	// rejects changed or deleted owners absent from this locked set.
	live := make(map[int64]bool, len(taskIDs))
	if len(taskIDs) > 0 {
		tasks, err := tx.QueryContext(ctx, `SELECT id FROM tasks
			WHERE id=ANY($1::bigint[]) AND deleted_at IS NULL ORDER BY id FOR SHARE`, taskIDs)
		if err != nil {
			return err
		}
		for tasks.Next() {
			var taskID int64
			if err := tasks.Scan(&taskID); err != nil {
				tasks.Close()
				return err
			}
			live[taskID] = true
		}
		if err := errors.Join(tasks.Err(), tasks.Close()); err != nil {
			return err
		}
	}
	// Re-check the event snapshot used for rendering and the owning finding.
	// A missing or reassigned finding may no longer be sent to the old audience.
	rows, err := tx.QueryContext(ctx, `SELECT d.id,d.attempts,d.claim_version,d.audience_version,d.audience_hash,
 e.id,e.kind,e.finding_id,e.snapshot,f.id,COALESCE(f.task_id,0),f.asset_ids
 FROM notification_deliveries d JOIN notification_events e ON e.id=d.event_id
 LEFT JOIN LATERAL (SELECT id,task_id,asset_ids FROM findings WHERE id=e.finding_id FOR SHARE) f ON true
 WHERE d.id=ANY($1::bigint[]) AND d.channel_id=$2 AND d.state='sending' AND NOT d.held
 AND d.send_fenced_at IS NOT NULL AND d.next_attempt_at>clock_timestamp() ORDER BY d.id FOR UPDATE OF d FOR SHARE OF e`, ids, channel.ID)
	if err != nil {
		return err
	}
	var hold, ready []int64
	for rows.Next() {
		var id, claimVersion, version, eventID, fid, taskID int64
		var attempts int
		var eventKind, fingerprint string
		var raw, assetJSON []byte
		var liveID sql.NullInt64
		if err := rows.Scan(&id, &attempts, &claimVersion, &version, &fingerprint, &eventID, &eventKind, &fid, &raw, &liveID, &taskID, &assetJSON); err != nil {
			rows.Close()
			return err
		}
		dl := claimed[id]
		if claimVersion != dl.ClaimVersion || attempts != dl.Attempts {
			continue
		}
		var snap notify.Snapshot
		var assets []int64
		if scopeErr != nil || !channel.IsEnabled() || version != channel.AudienceVersion || fingerprint != hash ||
			eventID != dl.EventID || eventKind != dl.EventKind || fid != dl.FindingID || !bytes.Equal(raw, dl.Snapshot) ||
			!liveID.Valid || (taskID != 0 && !live[taskID]) || json.Unmarshal(raw, &snap) != nil || snap.FindingID != fid || snap.TaskID != taskID ||
			json.Unmarshal(assetJSON, &assets) != nil || !slices.Equal(sortedUniqueInt64(snap.AssetIDs), sortedUniqueInt64(assets)) ||
			(snap.Kind != "" && snap.Kind != eventKind) {
			hold = append(hold, id)
			continue
		}
		snap.Kind = eventKind
		if !notify.Match(filter, snap) {
			hold = append(hold, id)
			continue
		}
		ready = append(ready, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(hold) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state='skipped',held=true,send_fenced_at=NULL,last_error=$2 WHERE id=ANY($1::bigint[])`, hold, heldNotificationReason); err != nil {
			return err
		}
	}
	if !settings.Enabled || (rendered != nil && *rendered != settings) || len(ready) != len(deliveries) {
		// A digest cannot reuse rendered content after a member is held.
		// Return surviving members to pending for a fresh render, free of charge.
		if len(ready) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries
 SET state='pending',send_fenced_at=NULL,attempts=GREATEST(attempts-1,0),next_attempt_at=now()
 WHERE id=ANY($1::bigint[])`, ready); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Write a positive receipt before the channel lock is released. A
	// channel edit must only hold the unsent suffix of a segmented digest.
	// Preserve the original render order, which may differ from lock order.
	if err := settleNotificationReceipt(ctx, tx, deliveries, ids, send(channel)); err != nil {
		return err
	}
	return tx.Commit()
}

// HoldNotificationClaims shortens the wait for review after receipt storage
// fails. The durable send fence already prevents retries if this update fails.
func (d *DB) HoldNotificationClaims(ctx context.Context, deliveries []*NotificationDelivery) error {
	ids, versions, err := notificationClaims(deliveries)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE notification_deliveries d SET state='skipped',held=true,last_error=$3
		FROM unnest($1::bigint[], $2::bigint[]) AS c(id,version)
		WHERE d.id=c.id AND d.claim_version=c.version AND d.state='sending' AND NOT d.held AND d.send_fenced_at IS NOT NULL`, ids, versions, unconfirmedNotificationReason)
	return err
}

// holdArchivedNotifications runs after the task and its findings have been
// locked, in the same transaction that compacts them. Close undispatched
// events without deriving new deliveries. A concurrent fan-out either skips
// these locked events or commits first and its deliveries are held below.
func holdArchivedNotifications(tx *sql.Tx, taskID int64) error {
	if _, err := tx.Exec(`UPDATE notification_events e SET fanned_out=true
		WHERE NOT e.fanned_out AND (e.snapshot->>'task_id'=$1::bigint::text OR
		    EXISTS(SELECT 1 FROM findings f WHERE f.id=e.finding_id AND f.task_id=$1))`, taskID); err != nil {
		return fmt.Errorf("close archived notification events: %w", err)
	}
	_, err := tx.Exec(`UPDATE notification_deliveries d
		SET held=true,
			state=CASE WHEN d.state IN ('pending','sending') THEN 'skipped' ELSE d.state END,
			last_error=CASE WHEN d.state IN ('pending','sending') THEN 'Held: task archived' ELSE d.last_error END
		FROM notification_events e
		WHERE d.event_id=e.id AND NOT d.held AND d.state IN ('pending','sending','failed','skipped')
		  AND (e.snapshot->>'task_id'=$1::bigint::text OR
		    EXISTS(SELECT 1 FROM findings f WHERE f.id=e.finding_id AND f.task_id=$1))`, taskID)
	if err != nil {
		return fmt.Errorf("hold archived notification deliveries: %w", err)
	}
	return nil
}
