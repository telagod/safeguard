package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/db"
)

// listResultsHandler serves GET /api/results: the unified Results workbench.
// Results are findings rows classified at agent report time; the AI briefing
// curator is no longer consulted for kind or state.
func (s *Server) listResultsHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	var taskID int64
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" && raw != "all" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeErr(w, 400, "invalid task_id")
			return
		}
		taskID = v
	}
	includeClosed := false
	if raw := strings.ToLower(strings.TrimSpace(q.Get("include_closed"))); raw == "true" || raw == "1" {
		includeClosed = true
	}
	resp, err := pg.ListResults(db.ResultFilter{
		Kind:          strings.TrimSpace(q.Get("kind")),
		State:         strings.TrimSpace(q.Get("state")),
		Query:         strings.TrimSpace(q.Get("q")),
		TaskID:        taskID,
		IncludeClosed: includeClosed,
	})
	if err != nil {
		switch {
		case errors.Is(err, db.ErrInvalidResultKind), errors.Is(err, db.ErrInvalidResultState):
			writeErr(w, 400, err.Error())
		default:
			writeErr(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, resp)
}

// patchResultHandler serves PATCH /api/results/{id}. Every field is optional;
// omitted fields are preserved. The operating user is recorded from the
// authenticated session, falling back to "operator".
func (s *Server) patchResultHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "invalid result id")
		return
	}
	var patch db.ResultPatch
	if err := decode(w, r, &patch); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	actor := strings.TrimSpace(s.approver(r))
	if actor == "" {
		actor = "operator"
	}
	updated, err := pg.MarkResult(id, patch, actor)
	if err != nil {
		switch {
		case errors.Is(err, db.ErrFindingNotFound):
			writeErr(w, 404, "result not found")
		case errors.Is(err, db.ErrResultEmptyPatch), errors.Is(err, db.ErrInvalidResultDisposition):
			writeErr(w, 400, err.Error())
		default:
			writeErr(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, updated)
}
