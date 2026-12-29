package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAHandlerServesAssetsWithValidators(t *testing.T) {
	big := strings.Repeat("console.log('safeguard');\n", 200)
	fsys := http.FS(fstest.MapFS{
		"index.html":                 {Data: []byte("<!doctype html><div id=root></div>")},
		"runs/index.html":            {Data: []byte("<html>runs page</html>")},
		"_next/static/chunks/a.js":   {Data: []byte(big)},
		"_next/static/chunks/b.css":  {Data: []byte("body{}")},
		"models/index.html":          {Data: []byte("<html>models</html>")},
		"icon.svg":                   {Data: []byte("<svg/>")},
		"_next/static/chunks/c.json": {Data: []byte(`{"ok":true}`)},
	})
	h := spaHandler(fsys)

	// Exact file: immutable + gzip + ETag; If-None-Match → 304.
	req := httptest.NewRequest("GET", "/_next/static/chunks/a.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("asset status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != immutableValue {
		t.Errorf("Cache-Control = %q", got)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("expected gzip encoding")
	}
	etag := rec.Header().Get("ETag")
	if etag == "" || !strings.HasSuffix(etag, `-gzip"`) {
		t.Errorf("unexpected etag %q", etag)
	}
	req2 := httptest.NewRequest("GET", "/_next/static/chunks/a.js", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Errorf("conditional status = %d, want 304", rec2.Code)
	}

	// No gzip support → raw bytes and raw etag.
	req3 := httptest.NewRequest("GET", "/_next/static/chunks/a.js", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Header().Get("Content-Encoding") != "" || rec3.Body.Len() != len(big) {
		t.Errorf("raw body len=%d enc=%q", rec3.Body.Len(), rec3.Header().Get("Content-Encoding"))
	}
	if rec3.Header().Get("ETag") == etag || rec3.Header().Get("ETag") == "" {
		t.Errorf("raw etag should differ from gzip etag: %q vs %q", rec3.Header().Get("ETag"), etag)
	}

	// Route dir → <p>/index.html (trailing slash export), not immutable.
	req4 := httptest.NewRequest("GET", "/runs", nil)
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != 200 || !strings.Contains(rec4.Body.String(), "runs page") {
		t.Errorf("route dir: status=%d body=%q", rec4.Code, rec4.Body.String())
	}
	if got := rec4.Header().Get("Cache-Control"); got != revalidateValue {
		t.Errorf("html Cache-Control = %q", got)
	}

	// Unknown path → SPA fallback to index.html.
	req5 := httptest.NewRequest("GET", "/does/not/exist", nil)
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != 200 || !strings.Contains(rec5.Body.String(), "id=root") {
		t.Errorf("fallback: status=%d body=%q", rec5.Code, rec5.Body.String())
	}
	body, _ := io.ReadAll(rec5.Result().Body)
	if len(body) == 0 {
		t.Error("empty fallback body")
	}

	// HEAD works and carries no body.
	req6 := httptest.NewRequest("HEAD", "/icon.svg", nil)
	rec6 := httptest.NewRecorder()
	h.ServeHTTP(rec6, req6)
	if rec6.Code != 200 || rec6.Body.Len() != 0 {
		t.Errorf("HEAD: status=%d bodylen=%d", rec6.Code, rec6.Body.Len())
	}
}

// A missing build asset (or any file-like path) must 404, never fall back to
// index.html: serving HTML with a 200 for /_next/static/*.js breaks caching and
// masks deploy mismatches.
func TestSPAHandlerMissingAssetIs404(t *testing.T) {
	fsys := http.FS(fstest.MapFS{
		"index.html":               {Data: []byte("<!doctype html><div id=root></div>")},
		"_next/static/chunks/a.js": {Data: []byte("ok")},
	})
	h := spaHandler(fsys)

	for _, p := range []string{"/_next/static/chunks/stale.js", "/logo.webp", "/favicon.ico"} {
		req := httptest.NewRequest("GET", p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "id=root") {
			t.Errorf("%s leaked index.html on 404", p)
		}
	}
	// Extension-less SPA routes still fall back to index.html.
	req := httptest.NewRequest("GET", "/runs/abc", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "id=root") {
		t.Errorf("spa route: status=%d", rec.Code)
	}
}

func TestSPAHandlerRSCPayloadShortCache(t *testing.T) {
	fsys := http.FS(fstest.MapFS{"index.html": {Data: []byte("html")}, "chat/index.txt": {Data: []byte("0:{\"r\":1}")}})
	h := spaHandler(fsys)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/chat/index.txt?_rsc=abc", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	cc := rec.Header().Get("Cache-Control")
	if !strings.Contains(cc, "public") || strings.Contains(cc, "no-cache") {
		t.Fatalf("RSC payload should be cacheable, got %q", cc)
	}
}
