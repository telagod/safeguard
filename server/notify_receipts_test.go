package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/notify"
)

func notificationReceiptFixture(t *testing.T, count int) (*notifyFixture, int64, []*db.NotificationDelivery) {
	t.Helper()
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	id := f.createChannel(t, map[string]any{"name": "receipt fixture", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": hook.URL}})
	for i := 0; i < count; i++ {
		f.record(t, fmt.Sprintf("receipt fixture %d", i), "high")
	}
	ctx := t.Context()
	if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
		t.Fatal(err)
	}
	available, err := f.pg.DueNotificationChannels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ch := range available {
		if ch.ID == id {
			found = true
			if len(ch.Config) != 0 {
				t.Fatal("poll loaded credentials")
			}
		}
	}
	if !found {
		t.Fatal("due channel missing")
	}
	claimed, err := f.pg.ClaimRealtimeDeliveries(ctx, id, count, time.Minute)
	if err != nil || len(claimed) != count {
		t.Fatalf("claims %d err %v", len(claimed), err)
	}
	return f, id, claimed
}

func TestNotifyLostAcknowledgementCannotReplay(t *testing.T) {
	f, channel, ds := notificationReceiptFixture(t, 2)
	ctx := t.Context()
	version := f.channel(t, channel).UpdatedAt
	sendCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	calls := 0
	err := f.pg.WithNotificationAudience(sendCtx, ds, func(ch *db.NotificationChannel) int {
		calls++
		var marked int
		if err := f.pg.QueryRow(`SELECT count(*) FROM notification_deliveries WHERE channel_id=$1 AND send_fenced_at IS NOT NULL`, channel).Scan(&marked); err != nil || marked != 2 {
			t.Fatalf("pre-send fence not visible %d %v", marked, err)
		}
		cancel() // remote accepted, local receipt transaction is now lost
		return 2
	})
	if err == nil || calls != 1 {
		t.Fatalf("expected a lost receipt %d %v", calls, err)
	}
	if _, err := f.pg.Exec(`UPDATE notification_deliveries SET next_attempt_at=now()-interval '1 minute' WHERE channel_id=$1`, channel); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.DeleteNotificationChannel(ctx, channel, version); !errors.Is(err, db.ErrNotificationReviewRequired) {
		t.Fatalf("deleted while fenced: %v", err)
	}
	if got, err := f.pg.ClaimRealtimeDeliveries(ctx, channel, 10, time.Minute); err != nil || len(got) != 0 {
		t.Fatalf("reclaimed ambiguous delivery %d %v", len(got), err)
	}
	if n, err := f.pg.SweepUnconfirmedNotifications(ctx); err != nil || n < 2 {
		t.Fatalf("sweep %d %v", n, err)
	}
	if err := f.pg.WithNotificationAudience(ctx, ds, func(*db.NotificationChannel) int { calls++; return 2 }); !errors.Is(err, db.ErrNotificationClaimChanged) || calls != 1 {
		t.Fatal("duplicate callback ran")
	}
	got, total, err := f.pg.ListNotificationDeliveries(ctx, db.NotificationDeliveryFilter{ChannelID: channel, PendingReview: true}, 1, 50)
	if err != nil || total != 2 || len(got) != 2 {
		t.Fatalf("history %d %v", total, err)
	}
	checkTotals := func(want int) {
		t.Helper()
		summary, err := f.pg.NotificationStatsSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, total, err := f.pg.ListNotificationDeliveries(ctx, db.NotificationDeliveryFilter{PendingReview: true}, 1, 1)
		if err != nil || summary.PendingReview != total || summary.PendingReview < want || f.channel(t, channel).HeldCount != int64(want) {
			t.Fatalf("overview %d, all outstanding %d, channel expected %d, err %v", summary.PendingReview, total, want, err)
		}
	}
	checkTotals(2)
	for i, d := range got {
		if !d.Held || !d.Unconfirmed || d.SentAt != nil {
			t.Fatal("ambiguous outcome misrepresented")
		}
		if f.pg.RetryNotificationDelivery(ctx, d.ID) == nil {
			t.Fatal("accepted retry of unknown receipt")
		}
		decision := "received"
		if i == 1 {
			decision = "closed"
		}
		if err := f.pg.ReviewNotificationDelivery(ctx, d.ID, d.ClaimVersion, decision, "verified locally", "reviewer"); err != nil {
			t.Fatal(err)
		}
		if err := f.pg.ReviewNotificationDelivery(ctx, d.ID, d.ClaimVersion, decision, "duplicate", "reviewer"); !errors.Is(err, db.ErrNotificationReviewChanged) {
			t.Fatalf("second review %v", err)
		}
		if f.pg.RetryNotificationDelivery(ctx, d.ID) == nil {
			t.Fatal("review authorized new send")
		}
		checkTotals(1 - i)
	}
	t.Cleanup(func() { f.pg.Exec(`DELETE FROM notification_delivery_reviews WHERE channel_id=$1`, channel) })
	if f.channel(t, channel).HeldCount != 0 {
		t.Fatal("reviewed items counted as outstanding")
	}
	if err := f.pg.DeleteNotificationChannel(ctx, channel, version); err != nil {
		t.Fatal(err)
	}
	var retained int
	if err := f.pg.QueryRow(`SELECT count(*) FROM notification_delivery_reviews WHERE channel_id=$1`, channel).Scan(&retained); err != nil || retained != 2 {
		t.Fatalf("review retention %d %v", retained, err)
	}
}

func TestNotifyClaimVersionCannotBeReused(t *testing.T) {
	f, channel, ds := notificationReceiptFixture(t, 2)
	ctx := t.Context()
	if err := f.pg.FailUnsentNotifications(ctx, ds[:1], "render failed"); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.RetryNotificationDelivery(ctx, ds[0].ID); err != nil {
		t.Fatal(err)
	}
	replacement, err := f.pg.ClaimRealtimeDeliveries(ctx, channel, 1, time.Minute)
	if err != nil || len(replacement) != 1 || replacement[0].Attempts != ds[0].Attempts || replacement[0].ClaimVersion <= ds[0].ClaimVersion {
		t.Fatalf("expected new version %v", err)
	}
	if err := f.pg.WithNotificationAudience(ctx, ds, func(*db.NotificationChannel) int { t.Fatal("stale group sent"); return 1 }); !errors.Is(err, db.ErrNotificationClaimChanged) {
		t.Fatalf("stale error %v", err)
	}
	if err := f.pg.FailUnsentNotifications(ctx, ds[:1], "late failure"); err != nil {
		t.Fatal(err)
	}
	valid := []*db.NotificationDelivery{ds[1], replacement[0]}
	calls := 0
	if err := f.pg.WithNotificationAudience(ctx, valid, func(*db.NotificationChannel) int { calls++; return 1 }); err != nil || calls != 1 {
		t.Fatalf("partial fence leaked %d %v", calls, err)
	}
	rows, _, err := f.pg.ListNotificationDeliveries(ctx, db.NotificationDeliveryFilter{ChannelID: channel}, 1, 2)
	if err != nil || len(rows) != 2 || rows[0].State != "sent" || rows[1].State != "pending" || rows[1].Attempts != 0 {
		t.Fatal("receipt prefix or deferred suffix incorrect", err)
	}
}

func TestNotifyAmbiguousPeerAndReviewAPI(t *testing.T) {
	f := newNotifyFixture(t)
	var count atomic.Int64
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		count.Add(1)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer hook.Close()
	id := f.createChannel(t, map[string]any{"name": "missing receipt", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": hook.URL}})
	t.Cleanup(func() { f.pg.Exec(`DELETE FROM notification_delivery_reviews WHERE channel_id=$1`, id) })
	f.record(t, "missing receipt", "high")
	f.deliver(t, id, "")
	f.deliver(t, id, "")
	if count.Load() != 1 {
		t.Fatalf("ambiguous send retried %d times", count.Load())
	}
	w := f.request("GET", fmt.Sprintf("/api/notify/deliveries?channel_id=%d&pending_review=true", id), "")
	var history struct {
		Deliveries []notifyDeliveryDTO `json:"deliveries"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history.Deliveries) != 1 {
		t.Fatalf("review list status %d", w.Code)
	}
	d := history.Deliveries[0]
	if !d.Unconfirmed || !d.Held || d.ReviewRevision == "" {
		t.Fatal("missing review permission")
	}
	if got := f.channelRequest(t, "DELETE", fmt.Sprintf("/api/notify/channels/%d", id), "", f.channelTag(t, id)); got.Code != 409 {
		t.Fatalf("delete status %d", got.Code)
	}
	token, err := signJWT(f.s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	review := func(body string, headers ...string) int {
		req := httptest.NewRequest("POST", fmt.Sprintf("/api/notify/deliveries/%d/review", d.ID), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		for _, hdr := range headers {
			req.Header.Add("If-Match", hdr)
		}
		rr := httptest.NewRecorder()
		f.s.Handler().ServeHTTP(rr, req)
		return rr.Code
	}
	body := `{"decision":"closed","reason":"checked with recipient"}`
	tag := strconv.Quote(d.ReviewRevision)
	for i, tc := range []struct {
		headers []string
		payload string
		code    int
	}{
		{nil, body, 428}, {[]string{"*"}, body, 412}, {[]string{tag, tag}, body, 412}, {[]string{`"999"`}, body, 412},
		{[]string{tag}, `{"decision":"received","reason":""}`, 400}, {[]string{tag}, body + "{}", 400},
		{[]string{tag}, body, 200}, {[]string{tag}, body, 412},
	} {
		if got := review(tc.payload, tc.headers...); got != tc.code {
			t.Fatalf("review case %d status %d want %d", i, got, tc.code)
		}
	}
	got, _, err := f.pg.ListNotificationDeliveries(t.Context(), db.NotificationDeliveryFilter{ChannelID: id}, 1, 1)
	if err != nil || len(got) != 1 || got[0].ReviewDecision != "closed" || got[0].ReviewActor == "" || got[0].ReviewedAt == nil || got[0].SentAt != nil || got[0].Unconfirmed {
		t.Fatalf("missing independent manual receipt %v", err)
	}
}

func TestNotificationHistoryRejectsAmbiguousFilters(t *testing.T) {
	for _, q := range []string{
		"page_size=0", "page=-1", "page=0", "page_size=201", "page=9223372036854775807&page_size=200",
		"page=1&page=2", "page_size=1&page_size=2", "channel_id=0", "channel_id=-4", "channel_id=4&channel_id=5",
		"channel_id=%zz", "channel_id=4x", "channel_id=", "channel_id=9223372036854775808", "channel_id=1;pending_review=true",
		"pending_review=true&pending_review=false", "pending_review=yes", "pending_review=", "event_kind=x&event_kind=y", "state=x&state=y",
	} {
		w := httptest.NewRecorder()
		(&Server{}).notifyListDeliveries(w, httptest.NewRequest(http.MethodGet, "/api/notify/deliveries?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("query %s returned %d", q, w.Code)
		}
	}
}

func TestNotificationHistoryPageLimits(t *testing.T) {
	for _, tc := range []struct {
		raw        string
		page, size int
	}{{"", 1, 50}, {"?page=4&page_size=200", 4, 200}, {"?page_size=1", 1, 1}} {
		_, page, size, ok := historyQuery(httptest.NewRequest(http.MethodGet, "/api/notify/deliveries"+tc.raw, nil), 1, "page_size")
		if !ok || page != tc.page || size != tc.size {
			t.Errorf("query %s parsed as %d,%d (valid %v)", tc.raw, page, size, ok)
		}
	}
}
