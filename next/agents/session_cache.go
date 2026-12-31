package agents

import (
	"os"
	"sync"

	"github.com/telagod/safeguard/kernel/session"
)

// botSessionCache pools open *session.Session handles per JSONL path so Bot turns
// never re-read and re-parse multi-megabyte append-only logs on every turn.
// Session.Append is internally guarded by s.mu, and each Bot chat session is only
// driven sequentially by its BotRuntime turn loop.
type botSessionCache struct {
	mu    sync.Mutex
	items map[string]*session.Session
}

func (c *botSessionCache) get(path string) (*session.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = map[string]*session.Session{}
	}
	if s, ok := c.items[path]; ok {
		return s, nil
	}
	// Before (re)opening, compact oversized physical log (>8MB on disk) once so
	// startup/reload stays fast and disk footprint stays bounded.
	if st, err := os.Stat(path); err == nil && st.Size() > 8<<20 {
		_, _, _ = session.CompactLogFile(path, 40)
	}
	s, err := openOrCreateSession(path)
	if err != nil {
		return nil, err
	}
	c.items[path] = s
	return s, nil
}

func (c *botSessionCache) closeAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for p, s := range c.items {
		_ = s.Close()
		delete(c.items, p)
	}
}

// shrinkFile runs shrinkOversizedBotSession under the cache lock and closes any
// pooled handle for path BEFORE on-disk rewrite so no writer keeps appending to
// an unlinked inode after atomic rename.
func (c *botSessionCache) shrinkFile(path string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.items[path]; ok {
		_ = s.Close()
		delete(c.items, path)
	}
	return shrinkOversizedBotSession(path)
}
