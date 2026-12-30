package cve

import (
	"context"
	"testing"
	"time"
)

func TestCacheStoreMemoryTTL(t *testing.T) {
	cs := NewCacheStore(nil)
	ctx := context.Background()
	cs.Put(ctx, "k", map[string]string{"a": "1"}, 50*time.Millisecond)
	var v map[string]string
	if !cs.Get(ctx, "k", &v) || v["a"] != "1" {
		t.Fatalf("expected hit before ttl, got %v", v)
	}
	time.Sleep(70 * time.Millisecond)
	if cs.Get(ctx, "k", &v) {
		t.Fatalf("expected miss after ttl")
	}
}
