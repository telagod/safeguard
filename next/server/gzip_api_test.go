package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzipAPIMiddleware(t *testing.T) {
	s := &Server{}
	h := s.gzipAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"payload": strings.Repeat("a", 5000)})
	}))

	// 1. Accept-Encoding: gzip -> compressed body round-trips.
	req := httptest.NewRequest("GET", "/api/runs", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res := rec.Result()
	if res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", res.Header.Get("Content-Encoding"))
	}
	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	raw, _ := io.ReadAll(gz)
	if !bytes.Contains(raw, bytes.Repeat([]byte("a"), 100)) {
		t.Fatalf("decompressed body mismatch: %s", raw[:min(80, len(raw))])
	}

	// 2. Stream path must never be wrapped.
	req2 := httptest.NewRequest("GET", "/api/chats/x/stream", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if got := rec2.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("stream path should not be gzipped, got %q", got)
	}

	// 3. Client without gzip -> identity body.
	req3 := httptest.NewRequest("GET", "/api/runs", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if got := rec3.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("expected identity when gzip not accepted, got %q", got)
	}
}
