package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/telagod/safeguard/notify"
)

func notificationSettingsTestDB(t *testing.T) *DB {
	t.Helper()
	d := notifyTestDB(t)
	// Save and restore just this group even when other notification tests run
	// in the same scratch database. Start with the implicit defaults.
	old := map[string]string{}
	for _, k := range notificationSettingKeys {
		v, ok, err := d.GetSetting(k)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			old[k] = v
		}
	}
	clear := func() {
		if _, err := d.Exec(`DELETE FROM settings WHERE key=ANY($1::text[])`, notificationSettingKeys); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() {
		clear()
		for k, v := range old {
			if err := d.SetSetting(k, v); err != nil {
				t.Error(err)
			}
		}
	})
	clear()
	return d
}

func TestNotificationSettingsOneWriterPerReviewedValue(t *testing.T) {
	d := notificationSettingsTestDB(t)
	ctx := t.Context()
	before, err := d.NotificationSettings(ctx)
	if err != nil || !before.Enabled {
		t.Fatal("implicit settings", err)
	}
	rev := before.Revision()
	patches := []map[string]string{
		{NotifyBaseURLKey: "https://a.test", NotifyAssetsKey: "1"},
		{NotifyBaseURLKey: "https://b.test", NotifyAssetsKey: "2"},
	}
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, p := range patches {
		go func() { <-start; results <- d.UpdateNotificationSettings(ctx, &rev, p) }()
	}
	close(start)
	var ok, stale int
	for range patches {
		switch err := <-results; {
		case err == nil:
			ok++
		case errors.Is(err, ErrNotificationSettingsChanged):
			stale++
		default:
			t.Fatal(err)
		}
	}
	after, err := d.NotificationSettings(ctx)
	if err != nil || ok != 1 || stale != 1 || rev == after.Revision() || !after.Enabled ||
		!((after.BaseURL == "https://a.test" && after.AssetsShown == "1") || (after.BaseURL == "https://b.test" && after.AssetsShown == "2")) {
		t.Fatal("settings were not atomically replaced", err)
	}
	if err := d.UpdateNotificationSettings(ctx, nil, map[string]string{"unrelated": "x"}); err == nil {
		t.Fatal("accepted unrelated setting")
	}
}

func TestNotificationSettingsRollbackIncludesImplicitDefault(t *testing.T) {
	d := notificationSettingsTestDB(t)
	if _, err := d.Exec(`ALTER TABLE settings ADD CONSTRAINT test_notify_settings_group
 CHECK (key <> 'notify_summary_max_runes' OR value <> '47') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := d.Exec(`ALTER TABLE settings DROP CONSTRAINT test_notify_settings_group`); err != nil {
			t.Error(err)
		}
	})
	if err := d.UpdateNotificationSettings(t.Context(), nil, map[string]string{NotifyEnabledKey: "false", NotifySummaryKey: "47", NotifyDigestKey: "7"}); err == nil {
		t.Fatal("write with rejected field succeeded")
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM settings WHERE key=ANY($1::text[])`, notificationSettingKeys).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial settings persisted", count, err)
	}
}

func TestNotificationSettingsRecheckedBeforeDelivery(t *testing.T) {
	d := notificationSettingsTestDB(t)
	ctx := t.Context()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, "{}")
	addOwnedNotificationEvent(t, d)
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	claim := func() []*NotificationDelivery {
		got, err := d.ClaimRealtimeDeliveries(ctx, ch.ID, 1, time.Minute)
		if err != nil || len(got) != 1 {
			t.Fatal("claim", len(got), err)
		}
		return got
	}
	original, err := d.NotificationSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first := claim()
	if err := d.UpdateNotificationSettings(ctx, nil, map[string]string{NotifySummaryKey: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.DeliverRenderedNotification(ctx, first, original, func(*NotificationChannel) NotificationReceipt {
		t.Fatal("stale settings reached transport")
		return NotificationReceipt{}
	}); err != nil {
		t.Fatal(err)
	}
	second := claim()
	if second[0].ID != first[0].ID || second[0].Attempts != first[0].Attempts || second[0].ClaimVersion <= first[0].ClaimVersion {
		t.Fatal("stale render consumed a retry or changed identity")
	}
	fresh, err := d.NotificationSettings(ctx)
	if err != nil || fresh.SummaryRunes != "1" {
		t.Fatal("read updated settings", err)
	}
	called := false
	if err := d.DeliverRenderedNotification(ctx, second, fresh, func(*NotificationChannel) NotificationReceipt {
		called = true
		deadline, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		if err := d.UpdateNotificationSettings(deadline, nil, map[string]string{NotifyEnabledKey: "false"}); err == nil || deadline.Err() == nil {
			t.Error("write passed locked render", err)
		}
		return NotificationReceipt{Delivered: 1}
	}); err != nil || !called {
		t.Fatal("fresh render", called, err)
	}
	if err := d.UpdateNotificationSettings(ctx, nil, map[string]string{NotifyEnabledKey: "false"}); err != nil {
		t.Fatal(err)
	}
}
