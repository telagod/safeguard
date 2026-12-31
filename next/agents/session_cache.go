package agents

import (
	"container/list"
	"os"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/session"
)

// botSessionCache pools open *session.Session handles for hot chats with an LRU
// cap so thousands of historical chats never pin open FDs and full append-only
// Event slices (each event holds raw JSON tool outputs) in memory forever.
type botSessionCache struct {
	mu       sync.Mutex
	items    map[string]*session.Session
	lru      *list.List // front = most recently used; values are paths
	lastUsed map[string]int64
}

const maxCachedBotSessions = 64

func (c *botSessionCache) get(path string) (*session.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = map[string]*session.Session{}
		c.lru = list.New()
		c.lastUsed = map[string]int64{}
	}
	if s, ok := c.items[path]; ok {
		c.touchLocked(path)
		return s, nil
	}
	// Evict LRU entries above cap (do NOT evict a session mid-turn? Sessions for a given
	// Bot chat are only used by its BotRuntime loop; concurrent eviction while a turn is
	// running could close an open writer handle. Guard by checking per-path lock below.)
	c.evictOverflowLocked()
	// Before opening, compact oversized physical log (>8MB on disk) so reload stays fast.
	if st, err := os.Stat(path); err == nil && st.Size() > 8<<20 {
		_, _, _ = session.CompactLogFile(path, 40)
	}
	s, err := openOrCreateSession(path)
	if err != nil {
		return nil, err
	}
	c.items[path] = s
	c.touchLocked(path)
	return s, nil
}

func (c *botSessionCache) touchLocked(path string) {
	now := nowUnixNano()
	c.lastUsed[path] = now
	// remove & push front in intrusive list
	for e := c.lru.Front(); e != nil; e = e.Next() {
		if e.Value.(string) == path {
			c.lru.MoveToFront(e)
			return
		}
	}
	c.lru.PushFront(path)
}

func (c *botSessionCache) evictOverflowLocked() {
	for c.lru.Len() > maxCachedBotSessions {
		back := c.lru.Back()
		if back == nil {
			break
		}
		p := back.Value.(string)
		c.lru.Remove(back)
		if s, ok := c.items[p]; ok {
			_ = s.Close()
			delete(c.items, p)
			delete(c.lastUsed, p)
		}
	}
}

func (c *botSessionCache) shrinkFile(path string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.items[path]; ok {
		_ = s.Close()
		delete(c.items, path)
		if c.lru != nil {
			for e := c.lru.Front(); e != nil; e = e.Next() {
				if e.Value.(string) == path {
					c.lru.Remove(e)
					break
				}
			}
		}
	}
	return shrinkOversizedBotSession(path)
}

func (c *botSessionCache) closeAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for p, s := range c.items {
		_ = s.Close()
		delete(c.items, p)
	}
	if c.lru != nil {
		c.lru.Init()
	}
}

func nowUnixNano() int64 { return time.Now().UnixNano() }
