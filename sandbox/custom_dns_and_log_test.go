package sandbox

import (
	"context"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCustomDNSCacheHitTTLCopyAndMockBypass(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := newHostDNSCache(30*time.Second, 16)
	cache.now = func() time.Time { return now }

	var calls atomic.Int32
	resolve := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		calls.Add(1)
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}

	got1, err := cache.lookup(context.Background(), "Example.COM.", resolve)
	if err != nil || len(got1) != 1 || got1[0].String() != "93.184.216.34" {
		t.Fatalf("first lookup = (%v, %v)", got1, err)
	}
	got1[0] = netip.MustParseAddr("127.0.0.1") // mutating returned slice must not taint cache

	got2, err := cache.lookup(context.Background(), "example.com", resolve)
	if err != nil || len(got2) != 1 || got2[0].String() != "93.184.216.34" {
		t.Fatalf("cached lookup = (%v, %v)", got2, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("resolve calls = %d, want 1", calls.Load())
	}

	// Expiry past TTL triggers fresh lookup.
	now = now.Add(31 * time.Second)
	if _, err := cache.lookup(context.Background(), "example.com", resolve); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("resolve calls after TTL = %d, want 2", calls.Load())
	}

	// EgressPolicy with explicit p.Resolver must bypass defaultDNSCache every time.
	var customCalls atomic.Int32
	pol, err := NewEgressPolicy("t-dns", []string{"api.example.com"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pol.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		customCalls.Add(1)
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	for range 3 {
		if _, err := pol.ResolveAndCheck(context.Background(), "api.example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if customCalls.Load() != 3 {
		t.Fatalf("explicit EgressPolicy.Resolver calls = %d, want 3 (must bypass cache)", customCalls.Load())
	}
}

func TestCustomUpstreamTransportPoolingAndPrune(t *testing.T) {
	store := NewUpstreamProxyStore("")
	u1, _ := url.Parse("http://127.0.0.1:18081")
	u2, _ := url.Parse("http://127.0.0.1:18082")

	tr1a := store.transportFor(u1)
	tr1b := store.transportFor(u1)
	if tr1a == nil || tr1a != tr1b {
		t.Fatalf("expected reused transport for identical proxy URL (%p != %p)", tr1a, tr1b)
	}
	tr2 := store.transportFor(u2)
	if tr2 == nil || tr2 == tr1a {
		t.Fatalf("expected distinct transport per proxy URL")
	}

	store.pruneTransports([]*url.URL{u2})
	store.trMu.Lock()
	_, hasU1 := store.transports[u1.String()]
	_, hasU2 := store.transports[u2.String()]
	store.trMu.Unlock()
	if hasU1 || !hasU2 {
		t.Fatalf("pruneTransports state unexpected: hasU1=%v hasU2=%v", hasU1, hasU2)
	}
}

func TestCustomEgressLogRotation(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "egress.jsonl")
	l := NewEgressLogger("t-rot", logPath, io.Discard)
	l.mu.Lock()
	l.maxBytes = 256
	l.mu.Unlock()

	for range 20 {
		l.Log(EgressLogEntry{
			Host:     strings.Repeat("a", 30) + ".example.com",
			Port:     443,
			Protocol: "connect",
			Decision: "allow",
			Bytes:    100,
		})
	}
	l.Close()

	cur, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat current log: %v", err)
	}
	rot, err := os.Stat(logPath + ".1")
	if err != nil {
		t.Fatalf("expected rotated log .1: %v", err)
	}
	if cur.Size() >= 256 {
		t.Fatalf("current log size = %d, expected < 256 after rotation", cur.Size())
	}
	if rot.Size() < 256 {
		t.Fatalf("rotated backup size = %d, expected >= 256", rot.Size())
	}
}
