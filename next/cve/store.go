package cve

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CacheStore persists CVE records and external index blobs in Postgres
// (v2_cve_cache, created idempotently by EnsureSchema) with an in-memory map
// used simultaneously for fast reads and when Store is nil (unit tests).
type CacheStore struct {
	pool *pgxpool.Pool
	mu   sync.RWMutex
	mem  map[string]cacheItem
}

type cacheItem struct {
	data      []byte
	expiresAt time.Time
}

func NewCacheStore(pool *pgxpool.Pool) *CacheStore {
	return &CacheStore{pool: pool, mem: map[string]cacheItem{}}
}

func (c *CacheStore) EnsureSchema(ctx context.Context) error {
	if c.pool == nil {
		return nil
	}
	_, err := c.pool.Exec(ctx, `
CREATE TABLE IF NOT EXISTS v2_cve_cache (
    cache_key   TEXT PRIMARY KEY,
    payload     JSONB NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_v2_cve_cache_expires ON v2_cve_cache (expires_at);
`)
	return err
}

func (c *CacheStore) Get(ctx context.Context, key string, dst any) bool {
	now := time.Now()
	c.mu.RLock()
	it, ok := c.mem[key]
	c.mu.RUnlock()
	if ok && it.expiresAt.After(now) {
		if json.Unmarshal(it.data, dst) == nil {
			return true
		}
	}
	if c.pool != nil {
		var raw []byte
		var exp time.Time
		err := c.pool.QueryRow(ctx, `SELECT payload, expires_at FROM v2_cve_cache WHERE cache_key=$1`, key).Scan(&raw, &exp)
		if err == nil && exp.After(now) {
			if json.Unmarshal(raw, dst) == nil {
				c.mu.Lock()
				c.mem[key] = cacheItem{data: raw, expiresAt: exp}
				c.mu.Unlock()
				return true
			}
		}
	}
	return false
}

func (c *CacheStore) Put(ctx context.Context, key string, val any, ttl time.Duration) {
	b, err := json.Marshal(val)
	if err != nil {
		return
	}
	exp := time.Now().Add(ttl)
	c.mu.Lock()
	c.mem[key] = cacheItem{data: b, expiresAt: exp}
	c.mu.Unlock()
	if c.pool != nil {
		_, _ = c.pool.Exec(ctx, `INSERT INTO v2_cve_cache (cache_key, payload, expires_at, updated_at)
VALUES ($1, $2::jsonb, $3, now())
ON CONFLICT (cache_key) DO UPDATE SET payload=EXCLUDED.payload, expires_at=EXCLUDED.expires_at, updated_at=now()`, key, string(b), exp)
	}
}

// PurgeExpired cleans expired cache rows.
func (c *CacheStore) PurgeExpired(ctx context.Context) {
	if c.pool != nil {
		_, _ = c.pool.Exec(ctx, `DELETE FROM v2_cve_cache WHERE expires_at < now() - interval '1 day'`)
	}
}
