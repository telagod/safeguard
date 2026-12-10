package server

import (
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/telagod/safeguard/db"
)

const (
	tokenUsageCacheTTL        = 10 * time.Second
	tokenUsageCacheMaxEntries = 32
)

type tokenUsageCacheEntry struct {
	data      *db.TokenUsageOverview
	expiresAt time.Time
}

type tokenUsageCache struct {
	mu      sync.Mutex
	entries map[string]tokenUsageCacheEntry
}

var (
	tokenUsageCachesMu sync.Mutex
	tokenUsageCaches   = map[weak.Pointer[Server]]*tokenUsageCache{}
)

func tokenUsageCacheFor(s *Server) *tokenUsageCache {
	if s == nil {
		return nil
	}
	wp := weak.Make(s)
	tokenUsageCachesMu.Lock()
	defer tokenUsageCachesMu.Unlock()
	if c := tokenUsageCaches[wp]; c != nil {
		return c
	}
	c := &tokenUsageCache{
		entries: map[string]tokenUsageCacheEntry{},
	}
	tokenUsageCaches[wp] = c
	runtime.AddCleanup(s, func(key weak.Pointer[Server]) {
		tokenUsageCachesMu.Lock()
		delete(tokenUsageCaches, key)
		tokenUsageCachesMu.Unlock()
	}, wp)
	return c
}

func tokenUsageCacheKey(rangeKey, profile string) string {
	return rangeKey + "\x00" + profile
}

func (s *Server) getCachedTokenUsage(rangeKey, profile string, now time.Time) (*db.TokenUsageOverview, bool) {
	c := tokenUsageCacheFor(s)
	if c == nil {
		return nil, false
	}
	key := tokenUsageCacheKey(rangeKey, profile)
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(ent.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return ent.data, ent.data != nil
}

func (s *Server) putCachedTokenUsage(rangeKey, profile string, data *db.TokenUsageOverview, now time.Time) {
	c := tokenUsageCacheFor(s)
	if c == nil || data == nil {
		return
	}
	key := tokenUsageCacheKey(rangeKey, profile)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= tokenUsageCacheMaxEntries {
		for k, ent := range c.entries {
			if !now.Before(ent.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= tokenUsageCacheMaxEntries {
			var oldestKey string
			var oldestTime time.Time
			for k, ent := range c.entries {
				if oldestKey == "" || ent.expiresAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = ent.expiresAt
				}
			}
			if oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[key] = tokenUsageCacheEntry{
		data:      data,
		expiresAt: now.Add(tokenUsageCacheTTL),
	}
}

// customTokenUsageOverview serves GET /api/tokens/usage/overview with a 10s
// bounded response cache scoped by (range, profile). Sourced exclusively from
// the always-on llm_usage ledger + archived task summaries.
func (s *Server) customTokenUsageOverview(w http.ResponseWriter, r *http.Request) {
	rangeKey, _, _, _ := db.NormalizeTokenUsageRange(r.URL.Query().Get("range"))
	profile := strings.TrimSpace(r.URL.Query().Get("profile"))

	if s == nil || s.m == nil || s.m.PG() == nil {
		writeJSON(w, 200, db.EmptyTokenUsageOverview(rangeKey, profile))
		return
	}

	now := time.Now()
	if cached, ok := s.getCachedTokenUsage(rangeKey, profile, now); ok {
		writeJSON(w, 200, cached)
		return
	}

	overview, err := s.m.PG().TokenUsageOverview(rangeKey, profile)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.putCachedTokenUsage(rangeKey, profile, overview, time.Now())
	writeJSON(w, 200, overview)
}
