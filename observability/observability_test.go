package observability

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDisabledRecorderIsNoop(t *testing.T) {
	r := NewRecorder(Config{})
	ctx, span := r.StartSpan(context.Background(), "x", nil)
	if span != nil || ctx == nil {
		t.Fatalf("disabled recorder returned span=%v ctx=%v", span, ctx)
	}
	r.EndSpan(span, "ok", nil)
	if got := r.Recent(10); len(got) != 0 {
		t.Fatalf("disabled recorder recorded %d spans", len(got))
	}
}

func TestRecorderParentChildAndRecent(t *testing.T) {
	r := NewRecorder(Config{Enabled: true, MaxSpans: 3})
	defer r.Close()
	ctx, parent := r.StartSpan(context.Background(), "parent", map[string]any{"task_id": 7})
	childCtx, child := r.StartSpan(ctx, "child", map[string]any{"tool": "record_fact"})
	if child.TraceID != parent.TraceID {
		t.Fatalf("child trace %q != parent trace %q", child.TraceID, parent.TraceID)
	}
	if child.ParentSpanID != parent.SpanID {
		t.Fatalf("child parent %q != parent span %q", child.ParentSpanID, parent.SpanID)
	}
	r.EndSpan(child, "error", errors.New("boom"))
	r.EndSpan(parent, "ok", nil)
	if childCtx == nil {
		t.Fatal("child context nil")
	}
	spans := r.Recent(10)
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	if spans[0].Name != "parent" || spans[1].Name != "child" {
		t.Fatalf("recent order = %q, %q", spans[0].Name, spans[1].Name)
	}
	if spans[1].Status != "error" || spans[1].Attributes["error"] != "boom" {
		t.Fatalf("child status/error = %+v", spans[1])
	}

	// Ring buffer keeps the newest MaxSpans.
	for i := 0; i < 5; i++ {
		_, s := r.StartSpan(context.Background(), "extra", nil)
		r.EndSpan(s, "ok", nil)
	}
	spans = r.Recent(10)
	if len(spans) != 3 {
		t.Fatalf("ring spans = %d, want 3", len(spans))
	}
	if spans[0].Name != "extra" {
		t.Fatalf("newest span = %q", spans[0].Name)
	}
}

func TestRecorderWritesJSONLAndOTLP(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "traces.jsonl")
	gotOTLP := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" {
			t.Errorf("OTLP path = %q", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		select {
		case gotOTLP <- body:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	r := NewRecorder(Config{Enabled: true, Endpoint: srv.URL, FilePath: filePath})
	defer r.Close()
	_, span := r.StartSpan(context.Background(), "tool.record_fact", map[string]any{"tool": "record_fact"})
	r.EndSpan(span, "ok", nil)

	select {
	case body := <-gotOTLP:
		raw, _ := json.Marshal(body)
		if !json.Valid(raw) {
			t.Fatalf("invalid OTLP JSON: %s", raw)
		}
		if len(body["resourceSpans"].([]any)) != 1 {
			t.Fatalf("OTLP body missing resourceSpans: %v", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OTLP export did not arrive")
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	var line Span
	if err := json.Unmarshal([]byte(string(raw)), &line); err != nil {
		t.Fatalf("trace file line: %v (%q)", err, raw)
	}
	if line.Name != "tool.record_fact" || line.TraceID == "" || line.SpanID == "" {
		t.Fatalf("trace file span = %+v", line)
	}
}
