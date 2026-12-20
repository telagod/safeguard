package server

import "net/http"

func (s *Server) interceptPendingOverview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	preview := r.URL.RawQuery == "preview=1"
	if r.URL.RawQuery != "" && !preview {
		writeErr(w, http.StatusBadRequest, "Invalid preview parameter")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	total, pending, err := pg.PendingInterceptOverview(r.Context(), preview)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "Approval queue unavailable")
		return
	}
	result := map[string]any{"total": total}
	if preview {
		result["pending"] = pending
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) interceptTaskPendingSummary(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	summary, err := pg.TaskInterceptPendingSummary(r.Context(), r.PathValue("taskID"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
