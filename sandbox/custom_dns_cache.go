package sandbox

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	dnsCacheTTL        = 30 * time.Second
	dnsCacheMaxEntries = 1024
)

type dnsCacheEntry struct {
	addrs     []netip.Addr
	expiresAt time.Time
}

type hostDNSCache struct {
	mu      sync.RWMutex
	entries map[string]dnsCacheEntry
	ttl     time.Duration
	maxSize int
	now     func() time.Time
}

func newHostDNSCache(ttl time.Duration, maxSize int) *hostDNSCache {
	return &hostDNSCache{
		entries: map[string]dnsCacheEntry{},
		ttl:     ttl,
		maxSize: maxSize,
		now:     time.Now,
	}
}

var defaultDNSCache = newHostDNSCache(dnsCacheTTL, dnsCacheMaxEntries)

func cloneNetIPAddrs(src []netip.Addr) []netip.Addr {
	if len(src) == 0 {
		return nil
	}
	out := make([]netip.Addr, len(src))
	copy(out, src)
	return out
}

func (c *hostDNSCache) get(key string, now time.Time) ([]netip.Addr, bool) {
	c.mu.RLock()
	ent, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || !now.Before(ent.expiresAt) || len(ent.addrs) == 0 {
		return nil, false
	}
	return cloneNetIPAddrs(ent.addrs), true
}

func (c *hostDNSCache) put(key string, addrs []netip.Addr, now time.Time) {
	if len(addrs) == 0 {
		return
	}
	copied := cloneNetIPAddrs(addrs)
	c.mu.Lock()
	if len(c.entries) >= c.maxSize {
		for k, v := range c.entries {
			if !now.Before(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxSize {
			clear(c.entries)
		}
	}
	c.entries[key] = dnsCacheEntry{
		addrs:     copied,
		expiresAt: now.Add(c.ttl),
	}
	c.mu.Unlock()
}

func (c *hostDNSCache) lookup(
	ctx context.Context,
	host string,
	resolveFn func(context.Context, string, string) ([]netip.Addr, error),
) ([]netip.Addr, error) {
	key := toLowerFast(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if key == "" {
		return nil, nil
	}
	now := c.now()
	if addrs, ok := c.get(key, now); ok {
		return addrs, nil
	}
	addrs, err := resolveFn(ctx, "ip", key)
	if err != nil || len(addrs) == 0 {
		return addrs, err
	}
	c.put(key, addrs, c.now())
	return cloneNetIPAddrs(addrs), nil
}

func lookupCachedNetIP(ctx context.Context, host string) ([]netip.Addr, error) {
	return defaultDNSCache.lookup(ctx, host, net.DefaultResolver.LookupNetIP)
}
