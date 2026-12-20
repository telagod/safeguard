package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

// A lease can be reclaimed while a worker is preparing a message. A durable
// fence is then committed before any external send. Fenced rows can only leave
// sending through a receipt or a manual hold, even if the process crashes.
// claim_version increases on every claim, independently of the retry budget.

// MaxNotifyAttempts is the maximum number of attempts for one delivery (including the first).
// Defined here rather than in the delivery engine: it is a policy of the state machine
// itself; the engine is just the executor.
const MaxNotifyAttempts = 3

// MaxDigestBatchSize is the maximum number of deliveries merged into one digest batch.
//
// The reason it exists is resources: if a digest period sweeps up tens of thousands of
// findings (entirely possible — one full scan can do it), an unbounded claim would read
// every row into memory, render one overlong message, and have most of it cut off by the
// channel's length limit — wasting memory and **silently losing** the truncated findings.
// With a bound, the overflow stays in the database as the next batch and goes out naturally
// in the next period; nothing is lost.
//
// Why 500: it is the order of magnitude that, once rendered, still "has readable content"
// within WeCom's 4096-byte limit; any larger value just moves the truncation point later.
const MaxDigestBatchSize = 500

// NotificationDelivery is one delivery job, including the channel config and event
// snapshot needed for rendering.
type NotificationDelivery struct {
	ClaimVersion   int64           `json:"-"`
	Unconfirmed    bool            `json:"-"`
	ReviewDecision string          `json:"-"`
	ReviewActor    string          `json:"-"`
	ReviewReason   string          `json:"-"`
	ReviewedAt     *time.Time      `json:"-"`
	ID             int64           `json:"id"`
	EventID        int64           `json:"event_id"`
	ChannelID      int64           `json:"channel_id"`
	Held           bool            `json:"held"`
	State          string          `json:"state"`
	Attempts       int             `json:"attempts"`
	NextAttemptAt  time.Time       `json:"next_attempt_at"`
	LastError      string          `json:"last_error"`
	BatchID        *int64          `json:"batch_id,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	SentAt         *time.Time      `json:"sent_at,omitempty"`
	Snapshot       json.RawMessage `json:"snapshot,omitempty"`
	// Join-loaded render context, not serialized to JSON (the server layer assembles the DTO).
	Channel *NotificationChannel `json:"-"`
	// FindingID/EventKind come from the event, letting the history list jump straight to the finding details.
	FindingID int64  `json:"finding_id,string"`
	EventKind string `json:"event_kind"`
	// ChannelName/ChannelKind are redundant fields for list display, saving the frontend a second query.
	ChannelName     string `json:"channel_name"`
	ChannelKind     string `json:"channel_kind"`
	HistoryTitle    string `json:"-"`
	HistorySeverity string `json:"-"`
}

const notificationDeliveryCols = `d.id, d.event_id, d.channel_id, d.state, d.attempts, d.next_attempt_at,
       d.last_error, d.batch_id, d.created_at, d.sent_at,d.held,d.claim_version`

// joinedDeliveryQuery is the uniform read shape for delivery rows: delivery + event
// snapshot + channel config. Rendering one message needs all three; querying them
// separately would cost three round trips.
const joinedDeliveryQuery = `SELECT ` + notificationDeliveryCols + `,
       e.snapshot, e.kind, e.finding_id,
       c.id, c.name, c.kind, c.enabled, c.config, c.mode, c.filter, c.rate_per_min
FROM notification_deliveries d
JOIN notification_events e ON e.id = d.event_id
JOIN notification_channels c ON c.id = d.channel_id`

func scanNotificationDelivery(sc interface{ Scan(...any) error }) (*NotificationDelivery, error) {
	var (
		dl        NotificationDelivery
		lastErr   sql.NullString
		batchID   sql.NullInt64
		sentAt    sql.NullTime
		snapshot  []byte
		eventKind string
		channel   NotificationChannel
		chEnabled bool
	)
	if err := sc.Scan(&dl.ID, &dl.EventID, &dl.ChannelID, &dl.State, &dl.Attempts, &dl.NextAttemptAt,
		&lastErr, &batchID, &dl.CreatedAt, &sentAt, &dl.Held, &dl.ClaimVersion,
		&snapshot, &eventKind, &dl.FindingID,
		&channel.ID, &channel.Name, &channel.Kind, &chEnabled, &channel.Config, &channel.Mode, &channel.Filter, &channel.RatePerMin); err != nil {
		return nil, err
	}
	cfg, err := openSecret(colNotifConfig, string(channel.Config))
	if err != nil {
		return nil, err
	}
	channel.Config = json.RawMessage(cfg)
	dl.LastError = lastErr.String
	if batchID.Valid {
		dl.BatchID = &batchID.Int64
	}
	if sentAt.Valid {
		dl.SentAt = &sentAt.Time
	}
	dl.Snapshot = json.RawMessage(snapshot)
	dl.EventKind = eventKind
	dl.ChannelName = channel.Name
	dl.ChannelKind = channel.Kind
	channel.Enabled = &chEnabled
	dl.Channel = &channel
	return &dl, nil
}

// claimQuery describes one claim: first select and lock candidates per sel, then set
// them to sending and extend the lease. The lease position in sel is a $n placeholder
// supplied by the caller.
type claimQuery struct {
	sql  string
	args []any
}

// ClaimRealtimeDeliveries claims a batch of due realtime deliveries for one channel, at most limit rows.
//
// Deliberately claims **per channel** instead of "claim a global batch then pick what to
// send": the rate-limit gate is maintained per channel inside the delivery engine, and
// only by knowing how many this channel can still send this round before claiming exactly
// that many rows does rate limiting avoid consuming retry attempts. If reversed — claim
// first, drop later — rows blocked by the rate limit would already have been counted once
// in attempts, the 3-attempt budget would burn on pure waiting, and they would end up failed.
//
// Only expired local preparation can be reclaimed. Once the external send
// is fenced, expiry moves the delivery to review. A concurrent disable holds
// the row and invalidates the claimed audience.
func (d *DB) ClaimRealtimeDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	return d.claimDeliveries(ctx, lease, claimQuery{
		sql: `SELECT dd.id FROM notification_deliveries dd
JOIN notification_channels c ON c.id = dd.channel_id
WHERE dd.channel_id = $1 AND dd.state IN ($2,$3) AND dd.next_attempt_at <= now()
  AND c.enabled AND c.mode = $4 AND NOT dd.held AND dd.send_fenced_at IS NULL AND dd.audience_version=c.audience_version
ORDER BY dd.next_attempt_at, dd.id
FOR UPDATE OF dd SKIP LOCKED
LIMIT $5`,
		args: []any{channelID, NotifyStatePending, NotifyStateSending, NotifyModeRealtime, limit},
	}, nil)
}

// DigestBatchDue reports whether the channel has accumulated a due batch: there are
// pending deliveries, and the **oldest one** has reached the digest period in age.
//
// The decision is based on the oldest delivery's age rather than the wall clock: a freshly
// created channel does not immediately emit a one-item "digest" just because it aligned to
// an hour boundary, and a long-backlogged batch does not wait yet another round.
//
// Separate from ClaimDigestBatch because the semantics differ: this function only answers
// "should it send", while claiming takes **all** of the channel's pending rows (including
// those not yet of age) — otherwise one period would be split into multiple messages and
// the digest would be pointless.
func (d *DB) DigestBatchDue(ctx context.Context, channelID int64, minAge time.Duration) (bool, error) {
	var due bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM notification_deliveries d
  JOIN notification_channels c ON c.id = d.channel_id
  WHERE d.channel_id = $1 AND d.state IN ($2,$3) AND c.enabled AND c.mode='digest'
 AND NOT d.held AND d.send_fenced_at IS NULL AND d.audience_version=c.audience_version
  GROUP BY d.channel_id
  HAVING min(d.created_at) <= now() - make_interval(secs => $4)
)`, channelID, NotifyStatePending, NotifyStateSending, int64(minAge.Seconds())).Scan(&due)
	return due, err
}

// ClaimDigestBatch claims the channel's currently due pending deliveries as one digest
// batch, at most MaxDigestBatchSize rows per batch.
//
// All deliveries in one batch share a batch_id, using the smallest id in the set as the
// batch number (stable, readable, no extra sequence needed). Retries use COALESCE to keep
// the original batch number, so "these N went out together" stays true across retries.
//
// Takes the first N rows by ascending id rather than random rows: the earliest-produced
// deliveries go out first, so under a backlog there is no starvation where "new findings
// go first and old findings queue forever".
func (d *DB) ClaimDigestBatch(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	// limit is a **memory bound**; the caller passes MaxDigestBatchSize. Clamp again here
	// in case the caller passes something larger.
	//
	// Deliberately does not accept a "rate-limit allowance" as the batch size: rate limiting
	// counts messages — one batch sends one message and consumes one token, deducted by
	// takeTokens in the server layer — a different dimension from "how many findings fit in
	// one batch". There was once an attempt to make rate_per_min apply to digest by passing
	// the per-round request budget in as the batch size; the result was a rate=20/min channel
	// packing only 1 finding per batch, degrading digest into realtime pushes with digest
	// wording. To change rate limiting, change takeTokens' want; do not touch this.
	if limit > MaxDigestBatchSize {
		limit = MaxDigestBatchSize
	}
	out, err := d.claimDeliveries(ctx, lease, claimQuery{
		sql: `SELECT dd.id FROM notification_deliveries dd
JOIN notification_channels c ON c.id = dd.channel_id
WHERE dd.channel_id = $1 AND dd.state IN ($2,$3) AND dd.next_attempt_at <= now() AND c.enabled
 AND c.mode='digest' AND NOT dd.held AND dd.send_fenced_at IS NULL AND dd.audience_version=c.audience_version
ORDER BY dd.id
FOR UPDATE OF dd SKIP LOCKED
LIMIT $4`,
		args: []any{channelID, NotifyStatePending, NotifyStateSending, limit},
	}, func(tx *sql.Tx, ids []int64) error {
		batchID := ids[0]
		for _, id := range ids {
			if id < batchID {
				batchID = id
			}
		}
		ph, idArgs := placeholders(2, ids)
		_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET batch_id = COALESCE(batch_id, $1)
WHERE id IN (`+ph+`)`, append([]any{batchID}, idArgs...)...)
		return err
	})
	return out, err
}

// claimDeliveries performs "select + set sending with extended lease + read full rows",
// all in one transaction. postClaim is an optional extra step (digest batches use it to write batch_id).
func (d *DB) claimDeliveries(ctx context.Context, lease time.Duration, cq claimQuery, postClaim func(*sql.Tx, []int64) error) ([]*NotificationDelivery, error) {
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after a successful commit

	ids, err := selectForClaim(ctx, tx, cq.sql, cq.args...)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, tx.Commit()
	}
	// Set sending and push next_attempt_at into the future: that future moment is the lease
	// expiry, so "lease not expired" and "not yet retry time" share one condition expression
	// and no extra column is needed.
	ph, idArgs := placeholders(3, ids)
	if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, claim_version=claim_version+1, attempts=attempts+1, next_attempt_at=now()+make_interval(secs => $2)
WHERE id IN (`+ph+`)`,
		append([]any{NotifyStateSending, lease.Seconds()}, idArgs...)...); err != nil {
		return nil, err
	}
	if postClaim != nil {
		if err := postClaim(tx, ids); err != nil {
			return nil, err
		}
	}
	out, err := loadDeliveriesTx(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func selectForClaim(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func loadDeliveriesTx(ctx context.Context, tx *sql.Tx, ids []int64) ([]*NotificationDelivery, error) {
	ph, args := placeholders(1, ids)
	rows, err := tx.QueryContext(ctx, joinedDeliveryQuery+` WHERE d.id IN (`+ph+`) ORDER BY d.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationDelivery{}
	for rows.Next() {
		dl, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dl)
	}
	return out, rows.Err()
}

// RetryNotificationDelivery manually resends one delivery: reset to pending, zero the
// retry counter, make it due immediately. Zeroing the counter is deliberate — a human
// clicking "resend" means the cause of the earlier failures has been handled, and there
// is no reason to keep limiting it by the old count.
func (d *DB) RetryNotificationDelivery(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$2, attempts=0, next_attempt_at=now(), last_error=''
WHERE id=$1 AND state IN ($3,$4) AND NOT held AND send_fenced_at IS NULL AND EXISTS(
 SELECT 1 FROM notification_channels c WHERE c.id=notification_deliveries.channel_id
 AND c.enabled AND c.audience_version=notification_deliveries.audience_version)`, id, NotifyStatePending, NotifyStateFailed, NotifyStateSkipped)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("delivery %d is held, missing, or not eligible for resend to the current recipient", id)
	}
	return nil
}

// NotificationDeliveryFilter is the query condition for delivery history.
type NotificationDeliveryFilter struct {
	PendingReview bool
	ChannelID     int64
	State         string
	EventKind     string
}

func (f NotificationDeliveryFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.ChannelID > 0 {
		args = append(args, f.ChannelID)
		conds = append(conds, fmt.Sprintf("d.channel_id=$%d", len(args)))
	}
	if f.State != "" {
		args = append(args, f.State)
		conds = append(conds, fmt.Sprintf("d.state=$%d", len(args)))
	}
	if f.PendingReview {
		conds = append(conds, notificationPendingReview)
	}
	if f.EventKind != "" {
		args = append(args, f.EventKind)
		conds = append(conds, fmt.Sprintf("e.kind=$%d", len(args)))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// Keep credentials and the full, potentially large snapshot on the send path.
// This query is also usable when an old channel's credentials cannot be opened.
const notificationHistoryQuery = `SELECT ` + notificationDeliveryCols + `,
       e.kind, e.finding_id, c.name, c.kind,
       COALESCE(NULLIF(e.snapshot->>'name',''),e.snapshot->>'vulnclass',''),
       COALESCE(e.snapshot->>'severity',''),
       d.held AND d.send_fenced_at IS NOT NULL AND r.delivery_id IS NULL,
       COALESCE(r.decision,''),COALESCE(r.actor,''),COALESCE(r.reason,''),r.reviewed_at
FROM notification_deliveries d
JOIN notification_events e ON e.id = d.event_id
JOIN notification_channels c ON c.id = d.channel_id
LEFT JOIN notification_delivery_reviews r ON r.delivery_id=d.id`

// ListNotificationDeliveries returns display fields only, newest first.
func (d *DB) ListNotificationDeliveries(ctx context.Context, f NotificationDeliveryFilter, page, pageSize int) ([]*NotificationDelivery, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 200 || page-1 > math.MaxInt/pageSize {
		return nil, 0, fmt.Errorf("invalid notification history page size or offset")
	}
	where, args := f.where()

	var total int
	count := `SELECT count(*) FROM notification_deliveries d`
	if f.EventKind != "" {
		count += ` JOIN notification_events e ON e.id=d.event_id`
	}
	if err := d.QueryRowContext(ctx, count+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	q := fmt.Sprintf("%s%s ORDER BY d.id DESC LIMIT $%d OFFSET $%d",
		notificationHistoryQuery, where, len(args)+1, len(args)+2)
	rows, err := d.QueryContext(ctx, q, append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*NotificationDelivery{}
	for rows.Next() {
		dl := new(NotificationDelivery)
		if err := rows.Scan(&dl.ID, &dl.EventID, &dl.ChannelID, &dl.State, &dl.Attempts, &dl.NextAttemptAt,
			&dl.LastError, &dl.BatchID, &dl.CreatedAt, &dl.SentAt, &dl.Held, &dl.ClaimVersion,
			&dl.EventKind, &dl.FindingID, &dl.ChannelName, &dl.ChannelKind, &dl.HistoryTitle, &dl.HistorySeverity,
			&dl.Unconfirmed, &dl.ReviewDecision, &dl.ReviewActor, &dl.ReviewReason, &dl.ReviewedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, dl)
	}
	return out, total, rows.Err()
}

// truncateNotifyError truncates an error message to the length the column accepts.
// Channel response bodies can be very long (especially when a generic webhook hits a
// self-hosted service); not truncating would bloat the history list payload.
func truncateNotifyError(msg string) string {
	const max = 500
	if len(msg) <= max {
		return msg
	}
	// Back off to a character boundary so we do not leave half a UTF-8 character for the frontend to render as mojibake.
	cut := max
	for cut > 0 && !isUTF8Start(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}

func isUTF8Start(b byte) bool { return b&0xC0 != 0x80 }

// placeholders generates $n placeholder strings starting at start plus the matching
// args, for use in IN (...). E.g. start=3, ids=[7,8] → "$3,$4", [7,8].
func placeholders(start int, ids []int64) (string, []any) {
	ph := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids))
	for i, id := range ids {
		ph = append(ph, fmt.Sprintf("$%d", start+i))
		args = append(args, id)
	}
	return strings.Join(ph, ","), args
}
