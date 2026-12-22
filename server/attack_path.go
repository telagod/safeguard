package server

import (
	"log/slog"
	"net/http"
	"strconv"
)

// taskAttackPaths returns the task's evidence-aware attack-path graph: recorded
// edges plus derived chains (up to 4 edges) with their evidence status.
func (s *Server) taskAttackPaths(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 20)
	if limit < 1 || limit > 100 {
		limit = 20
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	task, err := pg.GetTask(id)
	if err != nil {
		slog.Error("[attack-paths] task lookup failed", "task_id", id, "err", err)
		writeErr(w, 500, "task lookup failed")
		return
	}
	if task == nil {
		writeErr(w, 404, "task not found")
		return
	}
	graph, err := pg.BuildAttackPaths(task.ExplorationID, limit)
	if err != nil {
		slog.Error("[attack-paths] build failed", "task_id", id, "err", err)
		writeErr(w, 500, "attack path query failed")
		return
	}
	writeJSON(w, 200, graph)
}
