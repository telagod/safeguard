package server

import (
	"net/http"

	"github.com/telagod/safeguard/observability"
)

// systemTraces returns the most recent in-process spans. It is read-only and
// works even when tracing is disabled (enabled=false, empty spans).
func (s *Server) systemTraces(w http.ResponseWriter, r *http.Request) {
	limit := atoiDefault(r.URL.Query().Get("limit"), 100)
	if limit < 1 || limit > 500 {
		limit = 100
	}
	rec := observability.Default()
	spans := rec.Recent(limit)
	writeJSON(w, 200, map[string]any{
		"enabled": rec.Enabled(),
		"spans":   spans,
		"count":   len(spans),
	})
}
