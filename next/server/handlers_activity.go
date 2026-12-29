package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// GET /api/activity?limit=&bot_id=&kind=
func (s *Server) handleListActivity(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	items, err := s.Store.ListActivities(r.Context(), botID, kind, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "count": len(items),
		"autonomy_mode": s.Agents.AutonomyMode(r.Context()),
	})
}

// GET /api/activity/stream  (SSE realtime activities)
func (s *Server) handleActivityStream(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	if _, err := w.Write([]byte(": connected\n\n")); err != nil {
		return
	}
	flusher.Flush()

	ch := make(chan map[string]any, 128)
	cs := s.Agents.ActivityState()
	cs.Subscribe(ch)
	defer cs.Unsubscribe(ch)

	// Initial snapshot so a freshly opened page is immediately populated.
	if items, err := s.Store.ListActivities(r.Context(), strings.TrimSpace(r.URL.Query().Get("bot_id")), strings.TrimSpace(r.URL.Query().Get("kind")), 80); err == nil {
		b, _ := json.Marshal(map[string]any{"type": "snapshot", "items": items})
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n\n"))
		flusher.Flush()
	}

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-ch:
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := w.Write([]byte("data: ")); err != nil {
				return
			}
			if _, err := w.Write(b); err != nil {
				return
			}
			if _, err := w.Write([]byte("\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
