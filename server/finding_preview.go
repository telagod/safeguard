package server

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type findingPreviewDTO struct {
	FindingID       string `json:"finding_id"`
	TaskID          string `json:"task_id"`
	Name            string `json:"name"`
	VulnClass       string `json:"vulnclass"`
	Severity        string `json:"severity"`
	Summary         string `json:"summary"`
	TS              string `json:"ts"`
	TaskDescription string `json:"task_description"`
}

func (s *Server) findingPreview(w http.ResponseWriter, r *http.Request, q url.Values) {
	w.Header().Set("Cache-Control", "private, no-store")
	companyID, valid := previewCompany(q)
	if !valid {
		writeErr(w, http.StatusBadRequest, "invalid finding preview filters")
		return
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "finding preview unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := s.m.pg.RecentFindingPreviews(ctx, companyID)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "finding preview unavailable")
		return
	}
	items := make([]findingPreviewDTO, 0, len(rows))
	for _, row := range rows {
		item := findingPreviewDTO{
			FindingID:       i64s(row.ID),
			Name:            row.Name,
			VulnClass:       row.VulnClass,
			Severity:        row.Severity,
			Summary:         row.Summary,
			TS:              rfc3339(row.CreatedAt),
			TaskDescription: row.TaskDescription,
		}
		if row.TaskID != nil {
			item.TaskID = i64s(*row.TaskID)
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
