package db

import (
	"runtime"
	"sync"
	"time"
	"weak"
)

const agentCacheTTL = 5 * time.Second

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

type dbReadCache struct {
	mu       sync.RWMutex
	agents   map[string]agentCacheEntry
	settings map[string]settingCacheEntry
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
		agents:   map[string]agentCacheEntry{},
		settings: map[string]settingCacheEntry{},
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

func (d *DB) getCachedAgent(key string, now time.Time) (*Agent, bool, bool) {
	c := readCacheFor(d)
	if c == nil {
		return nil, false, false
	}
	c.mu.RLock()
	ent, ok := c.agents[key]
	c.mu.RUnlock()
	if !ok || now.After(ent.expiresAt) {
		return nil, false, false
	}
	return cloneAgent(ent.agent), ent.found, true
}

func (d *DB) putCachedAgent(key string, a *Agent, now time.Time) {
	c := readCacheFor(d)
	if c == nil {
		return
	}
	c.mu.Lock()
	c.agents[key] = agentCacheEntry{
		agent:     cloneAgent(a),
		found:     a != nil,
		expiresAt: now.Add(agentCacheTTL),
	}
	c.mu.Unlock()
}

func (d *DB) invalidateAgentCache() {
	c := readCacheFor(d)
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.agents)
	c.mu.Unlock()
}

func (d *DB) invalidateSettingCache(keys ...string) {
	c := readCacheFor(d)
	if c == nil {
		return
	}
	c.mu.Lock()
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
	c.mu.RUnlock()
	if hit && now.Before(ent.expiresAt) {
		return ent.value, ent.ok, nil
	}

	val, ok, err := d.GetSetting(key)
	if err != nil {
		return "", false, err
	}
	c.mu.Lock()
	c.settings[key] = settingCacheEntry{
		value:     val,
		ok:        ok,
		expiresAt: time.Now().Add(ttl),
	}
	c.mu.Unlock()
	return val, ok, nil
}
