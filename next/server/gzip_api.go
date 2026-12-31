package server

import (
	"compress/gzip"
	"net/http"
	"strings"
	"sync"
)

var apiGzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed)
		return w
	},
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	ct := g.Header().Get("Content-Type")
	// Compress JSON and text payloads only; never wrap binary downloads (zip, files) or SSE.
	if (strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "text/plain")) &&
		code >= 200 && code != http.StatusNoContent {
		g.Header().Set("Content-Encoding", "gzip")
		g.Header().Add("Vary", "Accept-Encoding")
		g.Header().Del("Content-Length")
		g.gz = apiGzipPool.Get().(*gzip.Writer)
		g.gz.Reset(g.ResponseWriter)
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(nil)
		apiGzipPool.Put(g.gz)
		g.gz = nil
	}
}

// Unwrap lets http.ResponseController (used by SSE and streaming handlers) reach
// the underlying writer even if a route was misclassified.
func (g *gzipResponseWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func gzipAcceptedByClient(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		part = strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if part == "gzip" || part == "*" {
			return true
		}
	}
	return false
}

func skipGzipPath(p string) bool {
	if strings.HasSuffix(p, "/stream") || strings.HasSuffix(p, "/export-zip") || strings.HasSuffix(p, "/download") {
		return true
	}
	// File content downloads (attachments) may be binary images/zips.
	if strings.HasPrefix(p, "/api/uploads/") {
		return true
	}
	return false
}

// gzipAPI compresses JSON API responses on the fly (large endpoints like
// /api/credentials and /api/runs shrink 5-10x before crossing Caddy or direct clients).
func (s *Server) gzipAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || !strings.HasPrefix(r.URL.Path, "/api/") ||
			!gzipAcceptedByClient(r) || skipGzipPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.close()
		next.ServeHTTP(gw, r)
	})
}
