package server

import (
	"context"
	"testing"

	"github.com/telagod/safeguard/observability"
)

func TestSystemTracesEndpoint(t *testing.T) {
	skipWithoutDSN(t)
	rec := observability.NewRecorder(observability.Config{Enabled: true, MaxSpans: 10})
	observability.SetDefault(rec)
	t.Cleanup(func() {
		rec.Close()
		observability.ResetDefaultForTest()
	})
	_, span := rec.StartSpan(context.Background(), "test.span", map[string]any{"k": "v"})
	rec.EndSpan(span, "ok", nil)

	g := newGateServer(t)
	code, out := g.do(t, "GET", "/api/system/traces?limit=5", "")
	if code != 200 {
		t.Fatalf("GET system traces = %d: %v", code, out)
	}
	if enabled, _ := out["enabled"].(bool); !enabled {
		t.Fatalf("enabled = %v, want true", out["enabled"])
	}
	spans, _ := out["spans"].([]any)
	if len(spans) != 1 {
		t.Fatalf("spans = %v, want 1", out["spans"])
	}
	first, _ := spans[0].(map[string]any)
	if first["name"] != "test.span" {
		t.Fatalf("span name = %v", first["name"])
	}
}
