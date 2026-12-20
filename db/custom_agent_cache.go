package db

import (
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"
)

const (
	agentCacheTTL             = 5 * time.Second
	lootFunnelCacheTTL        = 15 * time.Second
	lootFunnelCacheMaxEntries = 64
)

type agentCacheEntry struct {
	agent     *Agent
	found     bool
	expiresAt time.Time
}

type settingCacheEntry struct {
	value     string
	ok        bool
	expiresAt time.Time
}

type lootFunnelCacheEntry struct {
	resp      *LootFunnelResponse
	expiresAt time.Time
}

type dbReadCache struct {
	mu                sync.RWMutex
	agentGeneration   uint64
	settingGeneration uint64
	agents            map[string]agentCacheEntry
	settings          map[string]settingCacheEntry
	lootFunnel        map[LootFunnelFilter]lootFunnelCacheEntry
}

var (
	dbReadCachesMu sync.Mutex
	dbReadCaches   = map[weak.Pointer[DB]]*dbReadCache{}
)

func readCacheFor(d *DB) *dbReadCache {
	if d == nil {
		return nil
	}
	wp := weak.Make(d)
	dbReadCachesMu.Lock()
	defer dbReadCachesMu.Unlock()
	if c := dbReadCaches[wp]; c != nil {
		return c
	}
	c := &dbReadCache{
		agents:     map[string]agentCacheEntry{},
		settings:   map[string]settingCacheEntry{},
		lootFunnel: map[LootFunnelFilter]lootFunnelCacheEntry{},
	}
	dbReadCaches[wp] = c
	runtime.AddCleanup(d, func(key weak.Pointer[DB]) {
		dbReadCachesMu.Lock()
		delete(dbReadCaches, key)
		dbReadCachesMu.Unlock()
	}, wp)
	return c
}

func cloneAgent(a *Agent) *Agent {
	if a == nil {
		return nil
	}
	cp := *a
	if a.LLMProfileID != nil {
		v := *a.LLMProfileID
		cp.LLMProfileID = &v
	}
	return &cp
}

func (d *DB) getCachedAgent(key string, now time.Time) (*Agent, bool, bool, uint64) {
	c := readCacheFor(d)
	if c == nil {
		return nil, false, false, 0
	}
	c.mu.RLock()
	ent, ok := c.agents[key]
	generation := c.agentGeneration
	c.mu.RUnlock()
	if !ok || now.After(ent.expiresAt) {
		return nil, false, false, generation
	}
	return cloneAgent(ent.agent), ent.found, true, generation
}

// A read that started before invalidation cannot repopulate the cache
// with a superseded policy, including a cached negative lookup.
func (d *DB) putCachedAgent(key string, a *Agent, now time.Time, generation uint64) bool {
	c := readCacheFor(d)
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.agentGeneration {
		return false
	}
	c.agents[key] = agentCacheEntry{
		agent:     cloneAgent(a),
		found:     a != nil,
		expiresAt: now.Add(agentCacheTTL),
	}
	return true
}

func (d *DB) invalidateAgentCache() {
	c := readCacheFor(d)
	if c == nil {
		return
	}
	c.mu.Lock()
	c.agentGeneration++
	clear(c.agents)
	c.mu.Unlock()
}

func (d *DB) invalidateSettingCache(keys ...string) {
	c := readCacheFor(d)
	if c == nil {
		return
	}
	c.mu.Lock()
	c.settingGeneration++
	if len(keys) == 0 {
		clear(c.settings)
	} else {
		for _, k := range keys {
			delete(c.settings, k)
		}
	}
	c.mu.Unlock()
}

// GetSettingCached returns GetSetting(key) backed by a short-TTL per-DB cache
// invalidated on writes via SetSetting/InsertSettingIfAbsent/RotatePassword.
func (d *DB) GetSettingCached(key string, ttl time.Duration) (string, bool, error) {
	if ttl <= 0 {
		return d.GetSetting(key)
	}
	c := readCacheFor(d)
	if c == nil {
		return d.GetSetting(key)
	}
	now := time.Now()
	c.mu.RLock()
	ent, hit := c.settings[key]
	generation := c.settingGeneration
	c.mu.RUnlock()
	if hit && now.Before(ent.expiresAt) {
		return ent.value, ent.ok, nil
	}

	val, ok, err := d.GetSetting(key)
	if err != nil {
		return "", false, err
	}
	if !c.cacheSetting(key, settingCacheEntry{value: val, ok: ok, expiresAt: now.Add(ttl)}, generation) {
		// A write may have finished while the query was in flight. Do not
		// revive its previous value (or a miss) for another full TTL. Bound
		// contention to one uncached read instead of a retry loop.
		return d.GetSetting(key)
	}
	return val, ok, nil
}

// Generation is checked under the same lock as the insertion. A single
// counter also fences negative lookups without per-key generation state.
func (c *dbReadCache) cacheSetting(key string, entry settingCacheEntry, generation uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.settingGeneration {
		return false
	}
	c.settings[key] = entry
	return true
}

func normalizeLootFunnelCacheKey(f LootFunnelFilter) LootFunnelFilter {
	return LootFunnelFilter{
		TaskID:    f.TaskID,
		FindingID: f.FindingID,
		Stage:     strings.ToLower(strings.TrimSpace(f.Stage)),
		Category:  strings.TrimSpace(f.Category),
		Provider:  strings.TrimSpace(f.Provider),
		Origin:    strings.ToLower(strings.TrimSpace(f.Origin)),
		Query:     strings.ToLower(strings.TrimSpace(f.Query)),
	}
}

func cloneLootFunnelResponse(src *LootFunnelResponse) *LootFunnelResponse {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Categories != nil {
		cp.Categories = make([]LootCategoryBucket, len(src.Categories))
		for i, cat := range src.Categories {
			cp.Categories[i] = cat
			if cat.Providers != nil {
				cp.Categories[i].Providers = slices.Clone(cat.Providers)
			}
		}
	}
	if src.Items != nil {
		cp.Items = make([]LootFunnelItem, len(src.Items))
		for i, it := range src.Items {
			cp.Items[i] = it
			if it.FindingIDs != nil {
				cp.Items[i].FindingIDs = slices.Clone(it.FindingIDs)
			}
			if it.TaskID != nil {
				v := *it.TaskID
				cp.Items[i].TaskID = &v
			}
		}
	}
	if src.AgentQueue != nil {
		aq := *src.AgentQueue
		if src.AgentQueue.ActiveKeys != nil {
			aq.ActiveKeys = slices.Clone(src.AgentQueue.ActiveKeys)
		}
		cp.AgentQueue = &aq
	}
	return &cp
}

func (d *DB) getCachedLootFunnel(filter LootFunnelFilter, now time.Time) (*LootFunnelResponse, bool) {
	c := readCacheFor(d)
	if c == nil {
		return nil, false
	}
	key := normalizeLootFunnelCacheKey(filter)
	c.mu.RLock()
	ent, ok := c.lootFunnel[key]
	c.mu.RUnlock()
	if !ok || now.After(ent.expiresAt) || ent.resp == nil {
		return nil, false
	}
	return cloneLootFunnelResponse(ent.resp), true
}

func (d *DB) putCachedLootFunnel(filter LootFunnelFilter, resp *LootFunnelResponse, now time.Time) {
	if resp == nil {
		return
	}
	c := readCacheFor(d)
	if c == nil {
		return
	}
	key := normalizeLootFunnelCacheKey(filter)
	cloned := cloneLootFunnelResponse(resp)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lootFunnel == nil {
		c.lootFunnel = map[LootFunnelFilter]lootFunnelCacheEntry{}
	}
	for k, ent := range c.lootFunnel {
		if now.After(ent.expiresAt) {
			delete(c.lootFunnel, k)
		}
	}
	if _, exists := c.lootFunnel[key]; !exists && len(c.lootFunnel) >= lootFunnelCacheMaxEntries {
		var oldestKey LootFunnelFilter
		var oldestExp time.Time
		first := true
		for k, ent := range c.lootFunnel {
			if first || ent.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = ent.expiresAt
				first = false
			}
		}
		if !first {
			delete(c.lootFunnel, oldestKey)
		}
	}
	c.lootFunnel[key] = lootFunnelCacheEntry{
		resp:      cloned,
		expiresAt: now.Add(lootFunnelCacheTTL),
	}
}

// InvalidateLootFunnelCache clears cached BuildLootFunnel snapshots for this DB
// after any finding, verification, or loot key write.
func (d *DB) InvalidateLootFunnelCache() {
	c := readCacheFor(d)
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.lootFunnel)
	c.mu.Unlock()
}
