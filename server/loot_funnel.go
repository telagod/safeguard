package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/db"
)

func (s *Server) lootFunnelHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	q := r.URL.Query()
	var taskID int64
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" && raw != "all" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeErr(w, 400, "invalid task_id")
			return
		}
		taskID = v
	}
	resp, err := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{
		TaskID:   taskID,
		Stage:    strings.TrimSpace(q.Get("stage")),
		Category: strings.TrimSpace(q.Get("category")),
		Provider: strings.TrimSpace(q.Get("provider")),
		Query:    strings.TrimSpace(q.Get("q")),
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, resp)
}
