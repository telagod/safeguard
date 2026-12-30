package server

import (
	"github.com/telagod/safeguard/next/store"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) handleListRunMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	limit := 100
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 {
		limit = l
	}
	msgs, err := s.Store.ListRunMessages(r.Context(), id, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if msgs == nil {
		msgs = []*store.RunMessage{}
	}
	writeJSON(w, 200, map[string]any{"items": msgs})
}

func (s *Server) handleSendRunMessageAPI(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager not configured")
		return
	}
	id := r.PathValue("id")
	var in struct {
		Message string `json:"message"`
		Text    string `json:"text"`
		Mode    string `json:"mode"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	msg := strings.TrimSpace(in.Message)
	if msg == "" {
		msg = strings.TrimSpace(in.Text)
	}
	rm, err := s.Manager.SendRunMessage(r.Context(), id, "", msg, in.Mode)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": rm})
}
