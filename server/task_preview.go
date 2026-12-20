package server

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
)

const taskPreviewDescriptionLimit = 160

// An explicit projection keeps task goals, sources, profile details and the
// planner's private review reason out of the dashboard response.
type taskPreviewDTO struct {
	ID                           string `json:"id"`
	Name                         string `json:"name"`
	Description                  string `json:"description"`
	Status                       string `json:"status"`
	CreatedAt                    string `json:"created_at"`
	CreatedUnix                  int64  `json:"created_unix"`
	LastActivity                 int64  `json:"last_activity_unix"`
	Queued                       bool   `json:"queued"`
	GoalsTotal                   int    `json:"goals_total"`
	GoalsMet                     int    `json:"goals_met"`
	InFlight                     int    `json:"in_flight"`
	InitializationRequiresReview bool   `json:"initialization_requires_review"`
	SettlementRequiresReview     bool   `json:"settlement_requires_review"`
}

func (s *Server) taskPreview(w http.ResponseWriter, r *http.Request, q url.Values) {
	w.Header().Set("Cache-Control", "private, no-store")
	companyID, valid := previewCompany(q)
	if !valid {
		writeErr(w, http.StatusBadRequest, "invalid task preview filters")
		return
	}
	if s.m == nil || s.m.PG() == nil || s.engine == nil {
		writeErr(w, http.StatusServiceUnavailable, "task preview unavailable")
		return
	}

	list := s.m.List()
	scoped := list[:0]
	ids := make([]int64, 0, len(list))
	for _, task := range list {
		if companyID != 0 && !slices.Contains(task.lifecycleSnapshot().CompanyIDs, companyID) {
			continue
		}
		id, err := strconv.ParseInt(task.ID, 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, http.StatusServiceUnavailable, "task preview unavailable")
			return
		}
		scoped = append(scoped, task)
		ids = append(ids, id)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	metrics, err := s.m.PG().TaskPreviewMetricsByID(ctx, ids)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "task preview unavailable")
		return
	}
	items := make([]taskPreviewDTO, 0, len(scoped))
	for i, task := range scoped {
		m, ok := metrics[ids[i]]
		if !ok {
			// A task can disappear between the manager snapshot and the read.
			continue
		}
		base := taskDTO(task, s.resolvedTaskStatus(task))
		if companyID != 0 && !slices.Contains(base.CompanyIDs, companyID) {
			continue
		}
		items = append(items, s.taskPreviewItem(task, base, m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": items})
}

func (s *Server) taskPreviewItem(task *Task, base TaskDTO, m db.TaskPreviewMetrics) taskPreviewDTO {
	// Match getTask's admission hints. The control path still validates again.
	pending := m.InitializationPending || task.lifecycleSnapshot().QueueMode == "bootstrap"
	settlement := s.engine.localSettlementReview(task.ID) != "" ||
		(base.Paused && task.Store != nil && requiresSettlementReview(m.Planning))
	return taskPreviewDTO{
		ID:                           base.ID,
		Name:                         truncateRunes(base.Name, taskPreviewDescriptionLimit),
		Description:                  truncateRunes(strings.TrimSpace(base.Description), taskPreviewDescriptionLimit),
		Status:                       base.Status,
		CreatedAt:                    base.CreatedAt,
		CreatedUnix:                  base.CreatedUnix,
		LastActivity:                 max(m.LastActivity, s.engine.LastActivity(task.ID)),
		Queued:                       base.Queued,
		GoalsTotal:                   m.Goals.Total,
		GoalsMet:                     m.Goals.Met,
		InFlight:                     m.RunningIntents,
		InitializationRequiresReview: base.Paused && pending && m.Goals.Total > 0,
		SettlementRequiresReview:     settlement,
	}
}
