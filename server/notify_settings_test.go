package server

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestNotifyGlobalSettingsRejectPartialAndStaleEdits(t *testing.T) {
	f := newNotifyFixture(t)
	baseline := f.settings(t)
	for _, key := range []string{settingNotifyPublicBaseURL, settingNotifyDigestMinutes, settingNotifySummaryMaxRunes, settingNotifyAssetsMaxShown} {
		value, ok, err := f.pg.GetSetting(key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if ok {
				if err := f.pg.SetSetting(key, value); err != nil {
					t.Error(err)
				}
			} else if _, err := f.pg.Exec(`DELETE FROM settings WHERE key=$1`, key); err != nil {
				t.Error(err)
			}
		})
	}
	const prefix = `{"notify_enabled":false,"notify_public_base_url":"https://example.test/foo/",`
	for _, field := range []string{`"notify_digest_interval_min":-1`, `"notify_assets_max_shown":51`, `"notify_summary_max_runes":4001`} {
		if res := f.request("PUT", "/api/settings", prefix+field+"}"); res.Code != 400 || f.settings(t) != baseline {
			t.Fatalf("partial change from invalid field, status %d", res.Code)
		}
	}
	for _, bad := range []string{"http://", "https:///no-host", "///", "https://user@example.test", "https://example.test?arg=1", "https://example.test/path#frag"} {
		body := fmt.Sprintf(`{"notify_enabled":false,"notify_public_base_url":%q}`, bad)
		if res := f.request("PUT", "/api/settings", body); res.Code != 400 || f.settings(t) != baseline {
			t.Fatalf("bad link accepted, status %d", res.Code)
		}
	}
	meta := func() map[string]any {
		r := f.request("GET", "/api/notify/meta", "")
		var payload map[string]any
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &payload) != nil {
			t.Fatalf("notification settings unavailable, status %d", r.Code)
		}
		return payload
	}
	if meta()["settings_revision"] != baseline.Revision() {
		t.Fatal("missing initial settings revision")
	}
	body := fmt.Sprintf(`{"notify_revision":%q,"notify_public_base_url":"https://example.test/foo/","notify_digest_interval_min":31,"notify_summary_max_runes":0,"notify_assets_max_shown":1}`, baseline.Revision())
	if r := f.request("PUT", "/api/settings", body); r.Code != 200 {
		t.Fatalf("save status %d", r.Code)
	}
	changed := f.settings(t)
	got := meta()
	if changed == baseline || got["settings_revision"] != changed.Revision() || got["public_base_url"] != "https://example.test/foo" || got["digest_interval_min"] != "31" || got["summary_max_runes"] != float64(0) || got["assets_max_shown"] != float64(1) {
		t.Fatal("meta missing new values")
	}
	for _, revision := range []string{"", baseline.Revision()} {
		stale := fmt.Sprintf(`{"notify_revision":%q,"notify_enabled":false,"notify_assets_max_shown":0}`, revision)
		if r := f.request("PUT", "/api/settings", stale); r.Code != 412 || f.settings(t) != changed {
			t.Fatalf("stale edit applied, status %d", r.Code)
		}
	}
}
