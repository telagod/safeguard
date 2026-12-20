package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/notify"
)

const (
	settingNotifyEnabled         = db.NotifyEnabledKey
	settingNotifyPublicBaseURL   = db.NotifyBaseURLKey
	settingNotifyDigestMinutes   = db.NotifyDigestKey
	settingNotifySummaryMaxRunes = db.NotifySummaryKey
	settingNotifyAssetsMaxShown  = db.NotifyAssetsKey
)

const (
	// A tick is a polling interval. Channel latency and earlier batches
	// determine when an individual delivery can start.
	notifyTick = 3 * time.Second
	// A claim covers local preparation. After the durable send fence is
	// stored, expiry requires review instead of granting another attempt.
	notifyLease = 3 * time.Minute
	// notifyFanOutPerTick limits the number of events fanned out per tick, so that
	// enabling a channel for the first time does not expand the entire historical
	// backlog into delivery tasks in one go.
	notifyFanOutPerTick = 200
	// notifyDefaultDigestMinutes is the default digest period.
	notifyDefaultDigestMinutes = 30
	// notifySummaryMaxRunesCap / notifyAssetsMaxShownCap are the upper bounds the
	// settings API accepts for the two render limits.
	notifySummaryMaxRunesCap = 4000
	notifyAssetsMaxShownCap  = 50
	// notifyUnlimitedBurstPerTick is the per-tick delivery cap when a channel has
	// no rate limit configured. It exists to prevent "one channel configured as
	// unlimited + a single scan finding thousands of weaknesses" from dragging
	// a single tick into a long blocking loop.
	notifyUnlimitedBurstPerTick = 50
	// notifyMaxSendsPerChannelPerTick is the maximum number of deliveries per tick
	// for a single channel.
	//
	// Five serial sends leave 30 seconds of headroom within the three-minute
	// lease. Expiry before the fence would consume an attempt without sending.
	// TestNotifyTickBudgetFitsWithinLease checks that there is headroom.
	notifyMaxSendsPerChannelPerTick = 5
	// notifySendTimeout is the timeout for a single delivery. It also determines
	// the value of the constant above; the two multiplied together must not exceed
	// notifyLease, see TestNotifyTickBudgetFitsWithinLease.
	notifySendTimeout = 30 * time.Second
)

// notifyBackoff is the backoff sequence for failed-delivery retries, indexed by
// the number of attempts already made. 3 chances (including the first attempt)
// correspond to db.MaxNotifyAttempts; the two must be changed together.
var notifyBackoff = []time.Duration{
	time.Second,
	5 * time.Second,
	30 * time.Second,
}

// Notifier is the delivery engine for weakness notifications.
//
// It runs as an independent goroutine alongside the Scheduler (see server.New).
// It deliberately does not reuse the Scheduler's tick: delivery's realtimeness
// requirement (3 seconds) differs from the trigger's business cadence, and their
// failures must not affect each other — a stuck delivery must not impact agent
// triggering.
type Notifier struct {
	s  *Server
	pg *db.DB

	// mu guards buckets. The number of channels is small and contention is low,
	// so a single mutex is enough; a finer-grained structure is not worth it.
	mu      sync.Mutex
	buckets map[int64]*notifyBucket
}

// notifyBucket is the token bucket for a single channel.
//
// A token bucket is used instead of a sliding window of "count then reset each
// minute", because the latter has terrible boundary effects: sending the full 20
// messages at the end of a window and another 20 right after means 40 messages in
// one second from the platform's perspective, which gets rate-limited; a token
// bucket refills at a constant rate and inherently avoids such bursts.
type notifyBucket struct {
	tokens   float64
	lastFill time.Time
}

func newNotifier(s *Server) *Notifier {
	return &Notifier{s: s, pg: s.m.pg, buckets: map[int64]*notifyBucket{}}
}

// Run loops until ctx ends. Started once by server.New.
func (n *Notifier) Run(ctx context.Context) {
	if n.pg == nil {
		return
	}
	t := time.NewTicker(notifyTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.step(ctx)
		}
	}
}

// step runs one round: first fan out new events, then deliver due tasks.
//
// Failure of any step only logs and never interrupts the loop — a failure in the
// notification system must never escalate into a process-level problem. Every
// tick is independent, and the next round will naturally retry.
func (n *Notifier) step(ctx context.Context) {
	if ctx.Err() != nil || !n.s.ownsDispatch() {
		return
	}
	if _, err := n.pg.SweepUnconfirmedNotifications(ctx); err != nil {
		log.Printf("[notify] cannot move expired acknowledgements to review: %v", err)
		return
	}
	settings, err := n.pg.NotificationSettings(ctx)
	if err != nil {
		log.Printf("[notify] failed to read notification settings: %v", err)
		return
	}
	if !settings.Enabled {
		return
	}
	if _, _, err := n.pg.FanOutPendingEvents(ctx, notifyFanOutPerTick); err != nil {
		log.Printf("[notify] failed to fan out events: %v", err)
		return
	}
	channels, err := n.pg.DueNotificationChannels(ctx)
	if err != nil {
		log.Printf("[notify] failed to read channels: %v", err)
		return
	}
	if len(channels) == 0 {
		return
	}
	for _, ch := range channels {
		if !ch.IsEnabled() {
			continue
		}
		// The token bucket is metered in **messages** (equivalent to HTTP requests),
		// not weaknesses. In realtime mode the two are the same (one message per
		// weakness); in digest mode a whole batch of weaknesses becomes one
		// message, so it consumes only one token.
		//
		// Both modes ask the token bucket first and then claim within that allowance —
		// the order must not be reversed, otherwise deliveries blocked by rate limiting
		// would already have consumed retry attempts.
		now := time.Now()
		if ch.Mode == db.NotifyModeDigest {
			tokens, claimLimit := digestTickPlan()
			if n.takeTokens(ch.ID, ch.RatePerMin, tokens, now) <= 0 {
				continue
			}
			n.stepDigest(ctx, ch, claimLimit, settings)
			continue
		}
		allow := n.takeTokens(ch.ID, ch.RatePerMin, notifyMaxSendsPerChannelPerTick, now)
		if allow <= 0 {
			continue
		}
		n.stepRealtime(ctx, ch, allow, settings)
	}
}

// digestTickPlan returns the token consumption and batch-size upper bound for a
// digest channel in this tick.
//
// The two return values are **two different dimensions**, which is exactly why
// this is a separate function:
//
//   - tokens is the number of messages. A batch of weaknesses becomes one
//     message and one HTTP request, so it is always 1. rate_per_min therefore
//     still applies to digests (at most this many digest messages per minute).
//   - claimLimit is how many weaknesses a batch may hold at most. It is
//     bounded only by memory and is unrelated to the request budget.
//
// A previous version, in order to make rate_per_min apply to digests, passed the
// per-tick request budget (notifyMaxSendsPerChannelPerTick, derived backwards
// from the lease) directly as the batch size. The consequence was that a channel
// with rate_per_min=20 only refilled 1 token in a 3-second tick, so every digest
// message carried just 1 weakness — the digest degenerated into "realtime
// delivery with digest wording", readers received a stream of "1 new weakness
// in the last 30 minutes", and db.MaxDigestBatchSize was never reachable.
//
// This symptom is hard to catch in end-to-end tests (existing cases all pass a
// large enough limit to stepDigest manually, bypassing the allowance calculation
// in step), so the decision is pinned down here directly by
// TestDigestTickPlanDecouplesBatchSizeFromSendBudget.
func digestTickPlan() (tokens, claimLimit int) {
	return 1, db.MaxDigestBatchSize
}

// stepRealtime claims and delivers a channel's realtime tasks, one message per
// weakness.
func (n *Notifier) stepRealtime(ctx context.Context, ch *db.NotificationChannel, allow int, settings db.NotificationSettings) {
	deliveries, err := n.pg.ClaimRealtimeDeliveries(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] failed to claim realtime deliveries channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}

	limits := notificationRenderLimits(settings)
	baseURL := trimTrailingSlash(settings.BaseURL)
	for _, dl := range deliveries {
		msg, err := n.renderSingle(ctx, dl, baseURL, limits)
		if err != nil {
			// A render failure is a local data problem; retrying will not help.
			_ = n.pg.FailUnsentNotifications(ctx, []*db.NotificationDelivery{dl}, err.Error())
			continue
		}
		n.send(ctx, msg, []*db.NotificationDelivery{dl}, settings)
	}
}

// stepDigest aggregates a channel's pending deliveries into one message and sends
// it when the batch is due.
func (n *Notifier) stepDigest(ctx context.Context, ch *db.NotificationChannel, allow int, settings db.NotificationSettings) {
	window := time.Duration(notificationIntervalMinutes(settings)) * time.Minute
	due, err := n.pg.DigestBatchDue(ctx, ch.ID, window)
	if err != nil {
		log.Printf("[notify] failed to check digest batch channel=%d: %v", ch.ID, err)
		return
	}
	if !due {
		return
	}
	deliveries, err := n.pg.ClaimDigestBatch(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] failed to claim digest batch channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}

	msg, included, err := n.renderBatch(ctx, deliveries, trimTrailingSlash(settings.BaseURL), int(window.Minutes()), notificationRenderLimits(settings))
	if err != nil {
		_ = n.pg.FailUnsentNotifications(ctx, deliveries, err.Error())
		return
	}
	// Deliveries whose snapshots were broken and did not make it into the message
	// must be marked failed explicitly. Otherwise they stay outside `included`,
	// entering neither the message nor the failure list — when the send succeeds,
	// the later batch marking would miss them, and they would stay in `sending`
	// forever until their leases expire and they get reclaimed over and over.
	if skipped := excludeDeliveries(deliveries, included); len(skipped) > 0 {
		reason := "event snapshot could not be parsed; this weakness cannot be rendered into a message"
		if fErr := n.pg.FailUnsentNotifications(ctx, skipped, reason); fErr != nil {
			log.Printf("[notify] failed to mark broken-snapshot deliveries failed channel=%s ids=%v: %v", ch.Kind, deliveryIDs(skipped), fErr)
		}
		log.Printf("[notify] skipped %d deliveries with unparseable snapshots channel=%d", len(skipped), ch.ID)
	}
	// Only pass those that made it into the message to send: included[i]
	// corresponds strictly to msg.Items[i], and send relies on this correspondence
	// to attribute "the channel reported fitting the first K entries" to the
	// correct delivery rows.
	n.send(ctx, msg, included, settings)
}

// Only a positive prefix or an explicit rejection can release the send fence.
// A timeout or an invalid acknowledgement must never trigger automatic replay.
func (n *Notifier) send(ctx context.Context, msg notify.Message, deliveries []*db.NotificationDelivery, settings db.NotificationSettings) {
	if ctx.Err() != nil || !n.s.ownsDispatch() {
		return
	}
	sendCtx, cancel := context.WithTimeout(ctx, notifySendTimeout)
	defer cancel()
	attempted := false
	guardErr := n.pg.DeliverRenderedNotification(sendCtx, deliveries, settings, func(live *db.NotificationChannel) db.NotificationReceipt {
		channel, cfg, ok := n.adapt(live)
		if !ok {
			return db.NotificationReceipt{Rejected: true, Permanent: true, Reason: fmt.Sprintf("channel type %q is not registered", live.Kind)}
		}
		if sendCtx.Err() != nil || !n.s.ownsDispatch() {
			return db.NotificationReceipt{}
		}
		attempted = true
		delivered, err := channel.Send(sendCtx, cfg, msg)
		if err == nil {
			return db.NotificationReceipt{Delivered: delivered}
		}
		if delivered != 0 || (!notify.IsPermanent(err) && !notify.SafeToRetry(err)) {
			return db.NotificationReceipt{}
		}
		return db.NotificationReceipt{Rejected: true, Permanent: notify.IsPermanent(err), Reason: err.Error(), Backoff: notifyBackoff}
	})
	if guardErr != nil {
		log.Printf("[notify] failed to verify audience or record receipt ids=%v: %v", deliveryIDs(deliveries), guardErr)
		// If we never entered the callback, another owner may already be
		// sending this batch. Let the sweep reconcile any expired fences.
		if attempted {
			if err := n.pg.HoldNotificationClaims(ctx, deliveries); err != nil {
				log.Printf("[notify] unable to hold unconfirmed deliveries ids=%v: %v", deliveryIDs(deliveries), err)
			}
		}
	}
}

// excludeDeliveries returns the items in all that are not in keep (compared by
// pointer identity). Used to find deliveries that "did not make it into the
// message" — they must be handled explicitly and must not be left in a gray zone.
func excludeDeliveries(all, keep []*db.NotificationDelivery) []*db.NotificationDelivery {
	inKeep := make(map[*db.NotificationDelivery]bool, len(keep))
	for _, dl := range keep {
		inKeep[dl] = true
	}
	var out []*db.NotificationDelivery
	for _, dl := range all {
		if !inKeep[dl] {
			out = append(out, dl)
		}
	}
	return out
}

// adapt resolves the channel implementation and parses its configuration.
// Returning ok=false means the type is not registered; deliveries should be
// marked failed directly instead of retried indefinitely.
func (n *Notifier) adapt(ch *db.NotificationChannel) (notify.Channel, map[string]any, bool) {
	channel, ok := notify.Get(ch.Kind)
	if !ok {
		return nil, nil, false
	}
	var cfg map[string]any
	if len(ch.Config) > 0 {
		// When config parsing fails, fall back to an empty map: the channel's own
		// Validate will report "which field is missing", an error far more
		// actionable for the user than a JSON parse error.
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return channel, cfg, true
}

// renderSingle renders a single-weakness message.
func (n *Notifier) renderSingle(ctx context.Context, dl *db.NotificationDelivery, baseURL string, limits notify.Limits) (notify.Message, error) {
	snap, err := parseSnapshot(dl)
	if err != nil {
		return notify.Message{}, err
	}
	item, err := n.itemFor(ctx, snap, baseURL)
	if err != nil {
		return notify.Message{}, err
	}
	return notify.Message{Items: []notify.Item{item}, HomeURL: baseURL, Limits: &limits}, nil
}

// renderBatch renders a digest message. Snapshots are parsed one by one — a
// single broken one only skips that entry and must not sink the whole digest.
//
// The return value included corresponds **strictly one-to-one** with msg.Items
// (the i-th delivery ↔ the i-th item). This correspondence is a hard requirement:
// the caller marks the first K deliveries as sent based on "the channel reported
// fitting the first K entries". If a broken snapshot were skipped here without
// removing the skipped delivery from included, the indices would shift — a broken
// entry that should have failed would be marked sent, and a good entry would be
// misjudged as undelivered. The broken ones are marked failed explicitly by the
// caller, see stepDigest.
func (n *Notifier) renderBatch(ctx context.Context, deliveries []*db.NotificationDelivery, baseURL string, windowMinutes int, limits notify.Limits) (notify.Message, []*db.NotificationDelivery, error) {
	items := make([]notify.Item, 0, len(deliveries))
	included := make([]*db.NotificationDelivery, 0, len(deliveries))
	for _, dl := range deliveries {
		snap, err := parseSnapshot(dl)
		if err != nil {
			// A broken snapshot goes neither into the message nor into included —
			// handling it is the caller's responsibility (explicitly marking it
			// failed, rather than sneaking it through among the "sent" ones).
			log.Printf("[notify] skipping unparseable snapshot in digest batch delivery=%d: %v", dl.ID, err)
			continue
		}
		item, err := n.itemFor(ctx, snap, baseURL)
		if err != nil {
			return notify.Message{}, nil, err
		}
		items = append(items, item)
		included = append(included, dl)
	}
	if len(items) == 0 {
		return notify.Message{}, nil, fmt.Errorf("all %d deliveries in the digest batch failed to parse", len(deliveries))
	}
	return notify.Message{
		Items:         items,
		Batch:         true,
		WindowMinutes: windowMinutes,
		HomeURL:       baseURL,
		Limits:        &limits,
	}, included, nil
}

// itemFor renders an event snapshot into a notification item, also resolving
// asset names and the detail back-link.
func (n *Notifier) itemFor(ctx context.Context, snap notify.Snapshot, baseURL string) (notify.Item, error) {
	assets, err := n.pg.NotificationAssetNames(ctx, snap.AssetIDs)
	if err != nil {
		// Failing to resolve asset names must not block delivery: missing names is
		// far less severe than missing the notification — the message just has one
		// fewer asset line.
		log.Printf("[notify] failed to resolve asset names finding=%d: %v", snap.FindingID, err)
	}
	item := notify.Item{
		FindingID:  snap.FindingID,
		Name:       snap.Name,
		VulnClass:  snap.VulnClass,
		Severity:   snap.Severity,
		Summary:    snap.Summary,
		Assets:     assets,
		FromStatus: snap.FromStatus,
		ToStatus:   snap.ToStatus,
	}
	if baseURL != "" {
		// The detail page route is in web/src/app/(main)/function/findings/detail/page.tsx;
		// it reads the finding id from the `id` query parameter.
		item.DetailURL = fmt.Sprintf("%s/function/findings/detail?id=%d", baseURL, snap.FindingID)
	}
	return item, nil
}

// takeTokens takes **at most want** tokens from the channel's token bucket and
// returns the number actually taken.
//
// One token = one message (one HTTP request). In realtime mode the caller passes
// as many as it needs; in digest mode a whole batch of weaknesses sends only
// one message, so pass 1.
//
// The bucket capacity is the channel's per-minute limit and refills at a constant
// rate. ratePerMin<=0 means no rate limit, in which case a finite but
// sufficiently large value is returned, to prevent a single tick from being
// dragged down by unlimited backlog.
//
// The `want` cap is necessary: without it the only option would be draining the
// whole bucket, while the caller has its own per-tick cap — the extra tokens are
// both unusable and gone before the next refill. Accumulated burst capacity would
// be forever unreachable, and even "no pending deliveries this round" would still
// be charged.
func (n *Notifier) takeTokens(channelID int64, ratePerMin, want int, now time.Time) int {
	if want <= 0 {
		return 0
	}
	if ratePerMin <= 0 {
		return min(want, notifyUnlimitedBurstPerTick)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.buckets[channelID]
	if b == nil {
		b = &notifyBucket{tokens: float64(ratePerMin), lastFill: now}
		n.buckets[channelID] = b
	}
	// Refill by real elapsed time at a rate of ratePerMin/60 per second.
	if elapsed := now.Sub(b.lastFill).Seconds(); elapsed > 0 {
		b.tokens = minF(float64(ratePerMin), b.tokens+elapsed*float64(ratePerMin)/60)
		b.lastFill = now
	}
	// Add a tiny epsilon before truncating: the token count is accumulated in
	// floating point, and two half refills can yield 0.5 + 0.5 = 0.9999999999,
	// which a plain int() would truncate to 0 — a mathematically full bucket that
	// yields no token. 1e-9 is far smaller than one token and will not let a real
	// shortfall through.
	take := min(int(b.tokens+1e-9), want)
	if take <= 0 {
		return 0
	}
	b.tokens -= float64(take)
	return take
}

func notificationIntervalMinutes(settings db.NotificationSettings) int {
	n, err := strconv.Atoi(strings.TrimSpace(settings.DigestMinutes))
	if err != nil || n < 1 || n > 1440 {
		return notifyDefaultDigestMinutes
	}
	return n
}

func notificationRenderLimits(settings db.NotificationSettings) notify.Limits {
	return notify.Limits{
		SummaryRunes: notifyLimitValue(settings.SummaryRunes, settings.SummaryRunes != "", notify.DefaultMaxSummaryRunes, notifySummaryMaxRunesCap),
		AssetsShown:  notifyLimitValue(settings.AssetsShown, settings.AssetsShown != "", notify.DefaultMaxAssetsShown, notifyAssetsMaxShownCap),
	}
}

// notifyLimitValue resolves one stored render limit: def when the key is unset,
// unparseable, or outside [0, max]. 0 is a valid value (no truncation), which is
// why "unset" is carried by ok and not by the number.
func notifyLimitValue(v string, ok bool, def, max int) int {
	if !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > max {
		return def
	}
	return n
}

// parseSnapshot parses the snapshot of the event a delivery corresponds to.
func parseSnapshot(dl *db.NotificationDelivery) (notify.Snapshot, error) {
	var snap notify.Snapshot
	if len(dl.Snapshot) == 0 {
		return snap, fmt.Errorf("event snapshot of delivery %d is empty", dl.ID)
	}
	if err := json.Unmarshal(dl.Snapshot, &snap); err != nil {
		return snap, fmt.Errorf("failed to parse event snapshot of delivery %d: %w", dl.ID, err)
	}
	if snap.Kind == "" {
		// The event kind is authoritative on the event row; the copy in the
		// snapshot may have been written by an older version.
		snap.Kind = dl.EventKind
	}
	return snap, nil
}

func deliveryIDs(deliveries []*db.NotificationDelivery) []int64 {
	out := make([]int64, 0, len(deliveries))
	for _, dl := range deliveries {
		out = append(out, dl.ID)
	}
	return out
}

func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
