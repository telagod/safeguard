package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestCustomTokenUsageOverviewNilPGAndNonNullArrays(t *testing.T) {
	s := &Server{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tokens/usage/overview?range=24h&profile=colab", nil)
	s.customTokenUsageOverview(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, needle := range []string{`"series":[]`, `"profiles":[]`, `"by_model":[]`, `"by_worker":[]`} {
		if !strings.Contains(body, needle) {
			t.Fatalf("missing %s in response: %s", needle, body)
		}
	}

	var got db.TokenUsageOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Range != "24h" || got.Granularity != "hour" || got.Profile != "colab" {
		t.Fatalf("unexpected header metadata: %+v", got)
	}
}

func TestCustomTokenUsageOverviewCacheLifecycle(t *testing.T) {
	s := &Server{}
	now := time.Unix(1_700_000_000, 0)

	ovA := db.EmptyTokenUsageOverview("7d", "colab")
	ovA.Summary.TotalTokens = 12345
	ovB := db.EmptyTokenUsageOverview("7d", "qwen")
	ovB.Summary.TotalTokens = 67890
	ov24 := db.EmptyTokenUsageOverview("24h", "colab")
	ov24.Summary.TotalTokens = 111

	s.putCachedTokenUsage("7d", "colab", ovA, now)
	s.putCachedTokenUsage("7d", "qwen", ovB, now)
	s.putCachedTokenUsage("24h", "colab", ov24, now)

	if got, ok := s.getCachedTokenUsage("7d", "colab", now.Add(tokenUsageCacheTTL-time.Millisecond)); !ok || got.Summary.TotalTokens != 12345 {
		t.Fatalf("cache hit (7d, colab) = (%+v, %v)", got, ok)
	}
	if got, ok := s.getCachedTokenUsage("7d", "qwen", now.Add(2*time.Second)); !ok || got.Summary.TotalTokens != 67890 {
		t.Fatalf("cache isolation (7d, qwen) = (%+v, %v)", got, ok)
	}
	if got, ok := s.getCachedTokenUsage("24h", "colab", now.Add(2*time.Second)); !ok || got.Summary.TotalTokens != 111 {
		t.Fatalf("cache isolation (24h, colab) = (%+v, %v)", got, ok)
	}

	if _, ok := s.getCachedTokenUsage("7d", "colab", now.Add(tokenUsageCacheTTL)); ok {
		t.Fatal("expected cache miss once TTL reached")
	}

	// Verify bounded eviction above tokenUsageCacheMaxEntries.
	for i := range tokenUsageCacheMaxEntries + 5 {
		item := db.EmptyTokenUsageOverview("30d", string(rune('a'+i)))
		s.putCachedTokenUsage("30d", item.Profile, item, now.Add(time.Duration(i)*time.Millisecond))
	}
	c := tokenUsageCacheFor(s)
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	if n > tokenUsageCacheMaxEntries {
		t.Fatalf("cache size = %d, want <= %d", n, tokenUsageCacheMaxEntries)
	}
}
