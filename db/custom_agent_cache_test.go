package db

import (
	"testing"
	"time"
)

func TestCustomAgentCacheMemoryAndInvalidation(t *testing.T) {
	d := &DB{}
	now := time.Unix(1_700_000_000, 0)
	profID := int64(42)
	src := &Agent{ID: 7, Key: "worker", Name: "Worker", MaxTurns: 10, LLMProfileID: &profID}

	d.putCachedAgent("worker", src, now, 0)
	// Mutating src or profID after put must not taint cache.
	profID = 99
	src.Name = "tampered-src"

	got, found, hit, _ := d.getCachedAgent("worker", now.Add(2*time.Second))
	if !hit || !found || got == nil || got.Name != "Worker" || got.LLMProfileID == nil || *got.LLMProfileID != 42 {
		t.Fatalf("getCachedAgent = (%+v, found=%v, hit=%v)", got, found, hit)
	}
	// Mutating returned clone must not taint next hit.
	*got.LLMProfileID = 77
	got2, found2, hit2, _ := d.getCachedAgent("worker", now.Add(3*time.Second))
	if !hit2 || !found2 || got2 == nil || got2.LLMProfileID == nil || *got2.LLMProfileID != 42 {
		t.Fatalf("clone isolation failed: (%+v, found=%v, hit=%v)", got2, found2, hit2)
	}

	// Missing agent entry caches cleanly as found=false, hit=true.
	d.putCachedAgent("missing-role", nil, now, 0)
	gotMiss, foundMiss, hitMiss, _ := d.getCachedAgent("missing-role", now.Add(time.Second))
	if !hitMiss || foundMiss || gotMiss != nil {
		t.Fatalf("missing cache = (%+v, found=%v, hit=%v), want (nil, false, true)", gotMiss, foundMiss, hitMiss)
	}

	// Expiry beyond agentCacheTTL misses.
	if _, _, hitExpired, _ := d.getCachedAgent("worker", now.Add(agentCacheTTL+time.Millisecond)); hitExpired {
		t.Fatal("expected cache miss after TTL")
	}

	// Write invalidation clears entries immediately.
	d.invalidateAgentCache()
	if _, _, hitAfterInv, _ := d.getCachedAgent("worker", now.Add(time.Second)); hitAfterInv {
		t.Fatal("expected cache miss after invalidateAgentCache")
	}
}

func TestAgentCacheLateReadCannotRestoreOldPolicy(t *testing.T) {
	d := &DB{}
	now := time.Unix(1700000000, 0)
	_, _, _, previous := d.getCachedAgent("test", now)
	d.invalidateAgentCache()
	_, _, _, current := d.getCachedAgent("test", now)
	if !d.putCachedAgent("test", &Agent{TriggerMaxParallel: 2}, now, current) {
		t.Fatal("new read rejected")
	}
	for _, late := range []*Agent{{TriggerMaxParallel: 0}, nil} {
		if d.putCachedAgent("test", late, now, previous) {
			t.Fatal("stale lookup overwrote the new limit")
		}
		cached, found, hit, _ := d.getCachedAgent("test", now)
		if !hit || !found || cached.TriggerMaxParallel != 2 {
			t.Fatal("limit no longer cached")
		}
	}
}

func TestCustomAgentAndSettingCachePG(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	ag, err := d.GetAgentByKey("worker")
	if err != nil || ag == nil {
		t.Fatalf("GetAgentByKey(worker) = (%v, %v)", ag, err)
	}
	origMaxTurns := ag.MaxTurns
	t.Cleanup(func() {
		_ = d.SetAgentMaxTurns("worker", origMaxTurns)
	})

	wantTurns := origMaxTurns + 7
	if err := d.SetAgentMaxTurns("worker", wantTurns); err != nil {
		t.Fatalf("SetAgentMaxTurns: %v", err)
	}
	ag3, err := d.GetAgentByKey("worker")
	if err != nil || ag3 == nil || ag3.MaxTurns != wantTurns {
		t.Fatalf("expected invalidated cache to reflect MaxTurns=%d, got %+v (err=%v)", wantTurns, ag3, err)
	}

	key := "custom_cache_test_key"
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, key) })
	if err := d.SetSetting(key, "v1"); err != nil {
		t.Fatalf("SetSetting v1: %v", err)
	}
	if v, ok, err := d.GetSettingCached(key, 5*time.Second); err != nil || !ok || v != "v1" {
		t.Fatalf("GetSettingCached v1 = (%q, %v, %v)", v, ok, err)
	}
	if _, err := d.Exec(`UPDATE settings SET value='v_raw' WHERE key=$1`, key); err != nil {
		t.Fatalf("raw SQL update: %v", err)
	}
	if vRaw, ok, err := d.GetSetting(key); err != nil || !ok || vRaw != "v_raw" {
		t.Fatalf("uncached GetSetting = (%q, %v, %v), want v_raw", vRaw, ok, err)
	}
	if vCached, ok, err := d.GetSettingCached(key, 5*time.Second); err != nil || !ok || vCached != "v1" {
		t.Fatalf("GetSettingCached should hit v1 within TTL, got (%q, %v, %v)", vCached, ok, err)
	}
	if err := d.SetSetting(key, "v2"); err != nil {
		t.Fatalf("SetSetting v2: %v", err)
	}
	if v2, ok, err := d.GetSettingCached(key, 5*time.Second); err != nil || !ok || v2 != "v2" {
		t.Fatalf("GetSettingCached after SetSetting = (%q, %v, %v), want v2", v2, ok, err)
	}
}

func TestLootFunnelCacheMemoryCloneAndInvalidation(t *testing.T) {
	d := &DB{}
	now := time.Unix(1_700_000_000, 0)
	tid := int64(11)
	filter := LootFunnelFilter{TaskID: 11, Stage: " USABLE ", Query: " OpenAI "}
	src := &LootFunnelResponse{
		Summary: LootFunnelSummary{UniqueItems: 1, VerifiedLive: 1},
		Categories: []LootCategoryBucket{{
			Category:  FindingCatAILLMKeys,
			Total:     1,
			Providers: []LootProviderBucket{{Provider: "openai", Total: 1, Live: 1}},
		}},
		Items: []LootFunnelItem{{
			DedupKey:   "sec:abc",
			FindingID:  77,
			FindingIDs: []int64{77, 78},
			TaskID:     &tid,
		}},
		TotalItems: 1,
	}

	d.putCachedLootFunnel(filter, src, now)
	// Mutate caller's src after put; cache must be isolated.
	src.Items[0].Verifying = true
	src.Items[0].FindingIDs[0] = 999
	*src.Items[0].TaskID = 88

	got, hit := d.getCachedLootFunnel(LootFunnelFilter{TaskID: 11, Stage: "usable", Query: "openai"}, now.Add(2*time.Second))
	if !hit || got == nil || len(got.Items) != 1 || got.Items[0].Verifying || got.Items[0].FindingIDs[0] != 77 || *got.Items[0].TaskID != 11 {
		t.Fatalf("cache hit damaged by caller mutation: hit=%v got=%+v", hit, got)
	}
	// Mutate returned clone; subsequent hit must still be clean.
	got.Items[0].Verifying = true
	got.Categories[0].Providers[0].Total = 42
	got2, hit2 := d.getCachedLootFunnel(filter, now.Add(3*time.Second))
	if !hit2 || got2 == nil || got2.Items[0].Verifying || got2.Categories[0].Providers[0].Total != 1 {
		t.Fatalf("clone isolation failed on second read: hit=%v got=%+v", hit2, got2)
	}

	if _, hitExp := d.getCachedLootFunnel(filter, now.Add(lootFunnelCacheTTL+time.Millisecond)); hitExp {
		t.Fatal("expected loot funnel cache miss after TTL")
	}

	d.InvalidateLootFunnelCache()
	if _, hitInv := d.getCachedLootFunnel(filter, now.Add(time.Second)); hitInv {
		t.Fatal("expected cache miss after InvalidateLootFunnelCache")
	}
}

func TestSettingCacheRejectsReadsPrecedingInvalidation(t *testing.T) {
	d := &DB{}
	c := readCacheFor(d)
	now := time.Now()
	current := settingCacheEntry{ok: true, value: "saved", expiresAt: now.Add(time.Minute)}
	for _, keys := range [][]string{{"policy"}, nil} {
		generation := c.settingGeneration
		d.invalidateSettingCache(keys...)
		if !c.cacheSetting("policy", current, c.settingGeneration) {
			t.Fatal("fresh read was rejected")
		}
		for _, old := range []settingCacheEntry{{ok: true, value: "old", expiresAt: current.expiresAt}, {expiresAt: current.expiresAt}} {
			if c.cacheSetting("policy", old, generation) {
				t.Fatal("pre-write result was cached")
			}
			value, found, err := d.GetSettingCached("policy", time.Minute)
			if err != nil || !found || value != "saved" {
				t.Fatal("fresh setting was displaced")
			}
		}
	}
}
