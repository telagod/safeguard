package server

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/telagod/safeguard/db"
)

func scopeReviewRevision(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if len(r.Header.Values("If-Match")) == 0 {
		writeErr(w, http.StatusPreconditionRequired, "scope review requires If-Match")
		return 0, false
	}
	header := r.Header.Get("If-Match")
	tag, tagErr := strconv.Unquote(header)
	revision, revErr := strconv.ParseInt(tag, 10, 64)
	if len(r.Header.Values("If-Match")) != 1 || tagErr != nil || revErr != nil || revision <= 0 || header != strconv.Quote(strconv.FormatInt(revision, 10)) {
		writeErr(w, http.StatusPreconditionFailed, "invalid scope review revision")
		return 0, false
	}
	return revision, true
}

func (s *Server) regrantTaskScope(w http.ResponseWriter, r *http.Request, task int64, kind, value, reason string) {
	revision, ok := scopeReviewRevision(w, r)
	if !ok {
		return
	}
	ts, err := s.m.pg.RegrantScope(r.Context(), task, revision, kind, value, reason, s.approvalActor(r))
	switch {
	case errors.Is(err, db.ErrScopeReviewChanged):
		writeErr(w, http.StatusPreconditionFailed, err.Error())
	case errors.Is(err, db.ErrScopeReviewInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case err != nil:
		log.Printf("[sandbox] task %d regrant %d failed: %v", task, revision, err)
		writeErr(w, 500, "new scope approval failed")
	default:
		log.Printf("[sandbox] task %d scope %d: new operator grant after rejection %d", task, ts.ID, revision)
		writeJSON(w, 200, ts)
	}
}

func (s *Server) taskScopeReview(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok || s.m.pg == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	task, err := strconv.ParseInt(t.ID, 10, 64)
	scope, scopeErr := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err != nil || scopeErr != nil || task <= 0 || scope <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid task or scope")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		detail, err := s.m.pg.ScopeReview(r.Context(), task, scope)
		if errors.Is(err, db.ErrScopeReviewChanged) {
			writeErr(w, 404, err.Error())
			return
		}
		if err != nil {
			writeErr(w, 500, "could not read scope review")
			return
		}
		w.Header().Set("ETag", strconv.Quote(detail.Revision))
		writeJSON(w, 200, detail)
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	revision, ok := scopeReviewRevision(w, r)
	if !ok {
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
		writeErr(w, 400, "invalid scope decision")
		return
	}
	err = s.m.pg.DecideScopeReview(r.Context(), task, scope, revision, req.Decision, req.Reason, s.approvalActor(r))
	switch {
	case errors.Is(err, db.ErrScopeReviewChanged):
		writeErr(w, http.StatusPreconditionFailed, err.Error())
		return
	case errors.Is(err, db.ErrScopeReviewInvalid):
		writeErr(w, 400, err.Error())
		return
	case errors.Is(err, db.ErrScopeReviewEmpty):
		writeErr(w, 409, err.Error())
		return
	case err != nil:
		log.Printf("[sandbox] scope review %d (%d/%d): %v", revision, task, scope, err)
		writeErr(w, 500, "scope review failed")
		return
	}
	log.Printf("[sandbox] task %d scope %d review %d: %s", task, scope, revision, req.Decision)
	if !s.confirmScopeEdit(w, task) {
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
