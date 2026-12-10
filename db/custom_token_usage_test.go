package db

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCustomTokenUsageRangeNormalizationAndEmptyJSON(t *testing.T) {
	now := time.Date(2026, 12, 10, 18, 45, 0, 0, time.UTC)

	tests := []struct {
		in      string
		wantKey string
		gran    string
		days    int
		hasSin  bool
		sinStr  string
	}{
		{"24h", "24h", "hour", 0, true, "2026-12-09T19:00:00Z"},
		{"7d", "7d", "day", 7, true, "2026-12-04T00:00:00Z"},
		{"30d", "30d", "day", 30, true, "2026-11-11T00:00:00Z"},
		{"90d", "90d", "day", 0, true, "2026-09-12T00:00:00Z"},
		{"365d", "365d", "day", 0, true, "2025-12-11T00:00:00Z"},
		{"all", "all", "day", 0, false, ""},
		{"bogus", "30d", "day", 30, true, "2026-11-11T00:00:00Z"},
	}

	for _, tc := range tests {
		key, gran, since, days := normalizeTokenUsageRangeAt(tc.in, now)
		if key != tc.wantKey || gran != tc.gran || days != tc.days {
			t.Fatalf("range(%q) = (%q,%q,%d), want (%q,%q,%d)", tc.in, key, gran, days, tc.wantKey, tc.gran, tc.days)
		}
		if tc.hasSin {
			if since == nil || since.Format(time.RFC3339) != tc.sinStr {
				t.Fatalf("range(%q) since = %v, want %s", tc.in, since, tc.sinStr)
			}
		} else if since != nil {
			t.Fatalf("range(%q) since = %v, want nil", tc.in, since)
		}
	}

	empty := EmptyTokenUsageOverview("7d", "")
	raw, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, needle := range []string{`"series":[]`, `"profiles":[]`, `"by_model":[]`, `"by_worker":[]`} {
		if !strings.Contains(js, needle) {
			t.Fatalf("empty overview JSON missing %s: %s", needle, js)
		}
	}
}

func TestCustomTokenUsageGapFillAndMath(t *testing.T) {
	if got := calcUncachedInput(100, 120, 10); got != 0 {
		t.Fatalf("disjoint uncached clamp = %d, want 0", got)
	}
	if got := calcUncachedInput(1000, 600, 100); got != 300 {
		t.Fatalf("uncached = %d, want 300", got)
	}
	if got := calcCacheHitRate(120, 100); got != 100 {
		t.Fatalf("clamped hit rate = %v, want 100", got)
	}
	if got := calcCacheHitRate(754, 1000); got != 75.4 {
		t.Fatalf("hit rate = %v, want 75.4", got)
	}

	now := time.Date(2026, 12, 10, 18, 45, 0, 0, time.UTC)
	hourly := fillHourlyTokenBuckets(map[string]rawSeriesBucket{
		"2026-12-10T18:00:00Z": {ts: "2026-12-10T18:00:00Z", input: 1000, cacheRead: 600, output: 100, calls: 2},
	}, now, 24)
	if len(hourly) != 24 {
		t.Fatalf("hourly len = %d, want 24", len(hourly))
	}
	if hourly[0].Ts != "2026-12-09T19:00:00Z" || hourly[23].Ts != "2026-12-10T18:00:00Z" {
		t.Fatalf("hourly endpoints = (%s, %s)", hourly[0].Ts, hourly[23].Ts)
	}
	if hourly[23].UncachedInput != 400 || hourly[23].TotalTokens != 1100 {
		t.Fatalf("last hour bucket = %+v", hourly[23])
	}

	daily := fillDailyTokenBuckets(map[string]rawSeriesBucket{
		"2026-12-08": {ts: "2026-12-08", input: 500, cacheRead: 200, output: 50, calls: 1, errorCalls: 1},
	}, now, 7)
	if len(daily) != 7 {
		t.Fatalf("daily len = %d, want 7", len(daily))
	}
	if daily[0].Ts != "2026-12-04" || daily[6].Ts != "2026-12-10" {
		t.Fatalf("daily endpoints = (%s, %s)", daily[0].Ts, daily[6].Ts)
	}
	if daily[4].Ts != "2026-12-08" || daily[4].UncachedInput != 300 || daily[4].ErrorCalls != 1 {
		t.Fatalf("day 4 bucket = %+v", daily[4])
	}
}

func TestCustomTokenUsageOverviewPG(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	sfx := time.Now().UnixNano()
	profA := fmt.Sprintf("t-tu-a-%d", sfx)
	profB := fmt.Sprintf("t-tu-b-%d", sfx)
	task1 := fmt.Sprintf("t-tu-task-1-%d", sfx)
	task2 := fmt.Sprintf("t-tu-task-2-%d", sfx)

	pidA, err := d.SaveProfile(&LLMProfile{
		Name: profA, Format: "openai", Model: "m-fast", APIKey: "k",
		PriceInputPerM: 2.0, PriceOutputPerM: 4.0, PriceCacheReadPerM: 0.2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, pidA) })

	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id IN ($1, $2)`, task1, task2)
	})

	now := time.Now().UTC()
	rows := []struct {
		taskID, worker, model, profile, status string
		in, out, cr, cw, lat                   int
		ts                                     time.Time
	}{
		{task1, "worker", "m-fast", profA, "ok", 1_000_000, 100_000, 600_000, 0, 1000, now.Add(-1 * time.Hour)},
		{task1, "planner", "m-smart", profA, "error", 500_000, 50_000, 200_000, 50_000, 3000, now.Add(-2 * time.Hour)},
		{task2, "judge", "m-fast", profB, "ok", 200_000, 20_000, 100_000, 0, 500, now.Add(-48 * time.Hour)},
		{task2, "", "", "", "ok", 10_000, 2_000, 0, 0, 400, now.Add(-48 * time.Hour)},
	}
	for _, r := range rows {
		if _, err := d.Exec(`
INSERT INTO llm_usage(task_id, worker, model, profile_name, latency_ms, input_tokens, output_tokens, cache_read, cache_write, status, ts)
VALUES ($1, NULLIF($2,''), NULLIF($3,''), NULLIF($4,''), $5, $6, $7, $8, $9, $10, $11)`,
			r.taskID, r.worker, r.model, r.profile, r.lat, r.in, r.out, r.cr, r.cw, r.status, r.ts,
		); err != nil {
			t.Fatal(err)
		}
	}

	ovA, err := d.TokenUsageOverview("24h", profA)
	if err != nil {
		t.Fatal(err)
	}
	if ovA.Granularity != "hour" || len(ovA.Series) != 24 {
		t.Fatalf("24h ov = (%s, len=%d)", ovA.Granularity, len(ovA.Series))
	}
	if ovA.Summary.TotalTokens != 1_650_000 || ovA.Summary.Calls != 2 || ovA.Summary.ErrorCalls != 1 || ovA.Summary.Tasks != 1 || ovA.Summary.AvgLatencyMs != 2000 {
		t.Fatalf("profA summary = %+v", ovA.Summary)
	}
	if ovA.Summary.CostEur == nil {
		t.Fatal("profA summary cost_eur is nil, want priced")
	}
	// fresh = 1.5M - 0.8M - 0.05M = 0.65M -> 0.65*2 + 0.15*4 + 0.8*0.2 = 1.3 + 0.6 + 0.16 = 2.06 EUR
	if *ovA.Summary.CostEur < 2.05 || *ovA.Summary.CostEur > 2.07 {
		t.Fatalf("profA cost_eur = %v, want 2.06", *ovA.Summary.CostEur)
	}
	if len(ovA.ByModel) != 2 || len(ovA.ByWorker) != 2 {
		t.Fatalf("profA breakdown sizes = (%d models, %d workers)", len(ovA.ByModel), len(ovA.ByWorker))
	}

	ovUnnamed, err := d.TokenUsageOverview("7d", TokenUsageUnnamedProfile)
	if err != nil {
		t.Fatal(err)
	}
	if len(ovUnnamed.Series) != 7 {
		t.Fatalf("7d len = %d, want 7", len(ovUnnamed.Series))
	}
	// Note: if parallel tests inserted unnamed rows, check >= 12000 tokens and fallback keys present.
	if ovUnnamed.Summary.TotalTokens < 12_000 {
		t.Fatalf("unnamed summary = %+v", ovUnnamed.Summary)
	}
	foundUnknownModel := false
	for _, m := range ovUnnamed.ByModel {
		if m.Key == "(unknown)" {
			foundUnknownModel = true
		}
	}
	if !foundUnknownModel {
		t.Fatalf("expected (unknown) model bucket in unnamed overview: %+v", ovUnnamed.ByModel)
	}
	foundOtherWorker := false
	for _, w := range ovUnnamed.ByWorker {
		if w.Key == "other" {
			foundOtherWorker = true
		}
	}
	if !foundOtherWorker {
		t.Fatalf("expected other worker bucket in unnamed overview: %+v", ovUnnamed.ByWorker)
	}

	ovAll, err := d.TokenUsageOverview("all", "")
	if err != nil {
		t.Fatal(err)
	}
	if ovAll.AllTime.TotalTokens < 1_882_000 {
		t.Fatalf("all-time total = %d, want >= 1882000", ovAll.AllTime.TotalTokens)
	}
}
