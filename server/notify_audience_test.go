package server

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/notify"
)

func TestNotifyAudienceChangeHoldsRetryAndDigest(t *testing.T) {
	for _, mode := range []string{db.NotifyModeRealtime, db.NotifyModeDigest} {
		t.Run(mode, func(t *testing.T) {
			f := newNotifyFixture(t)
			prior, next := newFakeWebhook(t), newFakeWebhook(t)
			chID := f.createChannel(t, map[string]any{"name": "fixture", "kind": notify.KindDingTalk, "mode": mode, "config": map[string]any{"webhook": prior.URL}})
			ctx := context.Background()
			f.record(t, "synthetic event", "high")
			if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
				t.Fatal(err)
			}
			if got := f.channel(t, chID).PendingCount; got != 1 {
				t.Fatalf("pending=%d", got)
			}
			var deliveryID int64
			if err := f.pg.QueryRow(`SELECT id FROM notification_deliveries WHERE channel_id=$1`, chID).Scan(&deliveryID); err != nil {
				t.Fatal(err)
			}
			var claimed []*db.NotificationDelivery
			var err error
			if mode == db.NotifyModeRealtime {
				claimed, err = f.pg.ClaimRealtimeDeliveries(ctx, chID, 1, time.Minute)
			} else {
				f.agePendingBatch(t, chID)
				claimed, err = f.pg.ClaimDigestBatch(ctx, chID, 1, time.Minute)
			}
			if err != nil || len(claimed) != 1 || claimed[0].ID != deliveryID {
				t.Fatal("claim", err)
			}
			if mode == db.NotifyModeRealtime {
				if err := f.pg.DeliverToNotificationAudience(ctx, claimed, func(*db.NotificationChannel) db.NotificationReceipt {
					return db.NotificationReceipt{Rejected: true, Reason: "synthetic retry", Backoff: []time.Duration{0}}
				}); err != nil {
					t.Fatal(err)
				}
			}
			// This event is still waiting for fan-out when the recipient changes.
			unassigned := f.record(t, "before update", "high")
			ch := f.channel(t, chID)
			ch.Config, _ = json.Marshal(map[string]any{"webhook": next.URL})
			if _, err := f.pg.SaveNotificationChannel(ctx, ch); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
				t.Fatal(err)
			}
			current := f.channel(t, chID)
			var historical bool
			if err := f.pg.QueryRow(`SELECT fanned_out AND NOT EXISTS (
				SELECT 1 FROM notification_deliveries d WHERE d.event_id=e.id AND d.channel_id=$2)
				FROM notification_events e WHERE e.finding_id=$1`, unassigned, chID).Scan(&historical); err != nil || !historical {
				t.Fatal("unassigned event acquired a new recipient", err)
			}
			if current.PendingCount != 0 || current.HeldCount != 1 {
				t.Fatalf("pending=%d held=%d", current.PendingCount, current.HeldCount)
			}
			if err := f.pg.RetryNotificationDelivery(ctx, deliveryID); err == nil {
				t.Fatal("held delivery manually resent")
			}
			if err := f.pg.WithNotificationAudience(ctx, claimed, func(*db.NotificationChannel) int { t.Fatal("stale receipt reached callback"); return 1 }); err != db.ErrNotificationClaimChanged {
				t.Fatal("stale completion accepted", err)
			}
			var state, reason string
			if err := f.pg.QueryRow(`SELECT state,last_error FROM notification_deliveries WHERE id=$1`, deliveryID).Scan(&state, &reason); err != nil || state != db.NotifyStateSkipped || reason == "" {
				t.Fatal("stale completion overwrote held state", err)
			}
			if mode == db.NotifyModeRealtime {
				f.n.stepRealtime(ctx, current, 10, f.settings(t))
			} else {
				f.n.stepDigest(ctx, current, 10, f.settings(t))
			}
			if next.count() != 0 || prior.count() != 0 {
				t.Fatal("old content reached a receiver")
			}
			f.record(t, "after update", "high")
			if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
				t.Fatal(err)
			}
			if mode == db.NotifyModeRealtime {
				f.n.stepRealtime(ctx, current, 10, f.settings(t))
			} else {
				f.agePendingBatch(t, chID)
				f.n.stepDigest(ctx, current, 10, f.settings(t))
			}
			if next.count() != 1 || prior.count() != 0 {
				t.Fatal("current delivery did not follow the new recipient")
			}
		})
	}
}

func TestNotifyAudienceRecheckedAfterClaim(t *testing.T) {
	for _, change := range []string{"destination", "filter", "disabled", "credential", "ownership", "master"} {
		t.Run(change, func(t *testing.T) {
			f := newNotifyFixture(t)
			hook := newFakeWebhook(t)
			id := f.createChannel(t, map[string]any{"name": "fixture", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": hook.URL}})
			ctx := context.Background()
			fid := f.record(t, "synthetic event", "high")
			if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
				t.Fatal(err)
			}
			claimed, err := f.pg.ClaimRealtimeDeliveries(ctx, id, 10, time.Minute)
			if err != nil || len(claimed) != 1 {
				t.Fatalf("claim=%d: %v", len(claimed), err)
			}
			settings := f.settings(t)
			msg, err := f.n.renderSingle(ctx, claimed[0], "", notificationRenderLimits(settings))
			if err != nil {
				t.Fatal(err)
			}
			ch := f.channel(t, id)
			old := ch.AudienceVersion
			switch change {
			case "destination":
				next := newFakeWebhook(t)
				ch.Config, _ = json.Marshal(map[string]any{"webhook": next.URL})
				t.Cleanup(func() {
					if next.count() != 0 {
						t.Error("new receiver saw pre-change event")
					}
				})
			case "filter":
				ch.Filter = json.RawMessage(`{"min_severity":"critical"}`)
			case "disabled":
				off := false
				ch.Enabled = &off
			case "credential":
				ch.Config, _ = json.Marshal(map[string]any{"webhook": hook.URL, "secret": "synthetic-rotation"})
			case "ownership":
				if _, err := f.pg.Exec(`UPDATE findings SET task_id=NULL WHERE id=$1`, fid); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _, _ = f.pg.DeleteFinding(fid) })
			case "master":
				if err := f.pg.SetBool(settingNotifyEnabled, false); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = f.pg.SetBool(settingNotifyEnabled, true) })
			}
			if _, err := f.pg.SaveNotificationChannel(ctx, ch); err != nil {
				t.Fatal(err)
			}
			f.n.send(ctx, msg, claimed, settings)
			got := f.channel(t, id)
			if change == "credential" {
				if hook.count() != 1 || got.AudienceVersion != old || got.HeldCount != 0 {
					t.Fatal("credential-only rotation lost delivery")
				}
			} else if hook.count() != 0 || (change != "master" && got.HeldCount != 1) {
				t.Fatalf("unexpected sends=%d held=%d", hook.count(), got.HeldCount)
			}
			if change == "master" && got.PendingCount != 1 {
				t.Fatal("master switch did not preserve pending delivery")
			}
		})
	}
}

func TestNotifyPatchPreservesRestrictionsAndRejectsAmbiguousFilters(t *testing.T) {
	f := newNotifyFixture(t)
	receiver := newFakeWebhook(t)
	id := f.createChannel(t, map[string]any{
		"name": "fixture", "kind": notify.KindDingTalk,
		"config": map[string]any{"webhook": receiver.URL},
		"filter": map[string]any{"task_ids": []int64{f.taskID}, "asset_ids": []int64{17}},
	})
	path := fmt.Sprintf("/api/notify/channels/%d", id)
	version := f.channelTag(t, id)
	for _, invalid := range []string{
		`{"filter":{"task_id":[1]}}`, `{"filter":{"task_ids":[-1]}}`, `{"filter":{"asset_ids":[0]}}`,
		`{"filter":null}`, `{"filter":{"task_ids":null}}`,
		`{"filter":{"task_ids":[1],"task_ids":[]}}`, `{"filter":{},"filter":{}}`, `{"filter":{}} {}`,
	} {
		if w := f.channelRequest(t, "PATCH", path, invalid, version); w.Code != 400 {
			t.Fatalf("invalid filter accepted, status=%d", w.Code)
		}
	}
	if w := f.channelRequest(t, "PATCH", path, `{"filter":{"min_severity":"high"}}`, version); w.Code != 200 {
		t.Fatalf("valid partial patch failed, status=%d", w.Code)
	}
	got := notify.ParseFilter(f.channel(t, id).Filter)
	if got.MinSeverity != "high" || len(got.TaskIDs) != 1 || got.TaskIDs[0] != f.taskID || len(got.AssetIDs) != 1 || got.AssetIDs[0] != 17 {
		t.Fatal("partial patch broadened notification scope")
	}
	if w := f.channelRequest(t, "PATCH", path, `{"filter":{"task_ids":[],"min_severity":""}}`, f.channelTag(t, id)); w.Code != 200 {
		t.Fatalf("explicit scope update failed, status=%d", w.Code)
	}
	got = notify.ParseFilter(f.channel(t, id).Filter)
	if got.MinSeverity != "" || len(got.TaskIDs) != 0 || len(got.AssetIDs) != 1 || got.AssetIDs[0] != 17 {
		t.Fatal("explicit removal did not preserve the remaining scope")
	}
}

func TestNotifyReceiptProtectsRecipientAndOwnership(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	id := f.createChannel(t, map[string]any{"name": "fixture", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": hook.URL}})
	ctx := t.Context()
	fid := f.record(t, "receipt fixture", "high")
	if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.pg.ClaimRealtimeDeliveries(ctx, id, 1, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim count=%d, err=%v", len(claimed), err)
	}
	called := false
	err = f.pg.WithNotificationAudience(ctx, claimed, func(_ *db.NotificationChannel) int {
		called = true
		// Another connection must see all relevant rows locked through
		// acknowledgement. No transport or real notification is involved.
		for table, key := range map[string]int64{
			"notification_channels":   id,
			"notification_events":     claimed[0].EventID,
			"notification_deliveries": claimed[0].ID,
			"findings":                fid,
			"tasks":                   f.taskID,
		} {
			var unlocked bool
			if err := f.pg.QueryRow(`SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id=$1 FOR UPDATE SKIP LOCKED)`, key).Scan(&unlocked); err != nil || unlocked {
				t.Fatalf("unprotected %s during delivery: %v", table, err)
			}
		}
		return 1
	})
	if err != nil || !called {
		t.Fatalf("receipt guard failed: %v", err)
	}
	if err := f.pg.HoldNotificationClaims(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.SetNotificationChannelEnabled(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	var sent bool
	if err := f.pg.QueryRow(`SELECT state='sent' AND NOT held AND sent_at IS NOT NULL FROM notification_deliveries WHERE id=$1`, claimed[0].ID).Scan(&sent); err != nil || !sent {
		t.Fatal("confirmed delivery overwritten by a late result or channel edit", err)
	}
}
