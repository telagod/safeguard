package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/db"
)

func (s *Server) executeScheduledJob(job *db.ScheduledJob) (*db.ScheduledJobRun, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	prevTaskID, err := s.m.pg.PreviousScheduledTaskID(job.ID)
	if err != nil {
		return nil, err
	}
	var opts db.TaskCreateOptions
	opts.Name = "[Schedule] " + job.Name
	if job.CollectionID != nil && *job.CollectionID > 0 {
		opts.CollectionIDs = []int64{*job.CollectionID}
	}
	if job.CompanyID != nil && *job.CompanyID > 0 {
		opts.CompanyIDs = []int64{*job.CompanyID}
	}
	desc := fmt.Sprintf("Scheduled sweep #%d (%s)", job.ID, job.Name)
	task, err := s.m.CreateTaskWithOptions(desc, job.GoalTemplate, opts)
	if err != nil {
		failRun, _ := s.m.pg.RecordScheduledJobRun(&db.ScheduledJobRun{
			JobID:     job.ID,
			Status:    "error",
			ErrorText: err.Error(),
		})
		return failRun, err
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	s.launchTask(task, desc+" "+job.GoalTemplate, true)
	go s.onHighValueAssetsDiscovered(tid, 0, nil)

	diff, _ := s.m.pg.ComputeFindingDiff(prevTaskID, tid)
	driftCount := 0
	if evs, derr := s.m.pg.NewAssetDriftSince(0, 50); derr == nil {
		for _, ev := range evs {
			if !ev.Acknowledged {
				driftCount++
			}
		}
	}
	return s.m.pg.RecordScheduledJobRun(&db.ScheduledJobRun{
		JobID:              job.ID,
		TaskID:             &tid,
		Status:             "launched",
		NewFindings:        len(diff.New),
		ResolvedFindings:   len(diff.Resolved),
		PersistingFindings: len(diff.Persisting),
		DriftEvents:        driftCount,
		FindingDiff:        &diff,
	})
}

func (s *Server) batchTriageAssetsHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		CompanyID         int64 `json:"company_id"`
		IncludeOverridden bool  `json:"include_overridden"`
		Limit             int   `json:"limit"`
	}
	_ = decode(w, r, &req)
	n, err := pg.BatchTriageAssets(req.CompanyID, req.IncludeOverridden, req.Limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if n > 0 {
		go s.onHighValueAssetsDiscovered(0, req.CompanyID, nil)
	}
	writeJSON(w, 200, map[string]any{"triaged": n})
}

func (s *Server) assetCategoriesHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	var companyID, taskID int64
	if raw := strings.TrimSpace(q.Get("company_id")); raw != "" {
		companyID, _ = strconv.ParseInt(raw, 10, 64)
	}
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" {
		taskID, _ = strconv.ParseInt(raw, 10, 64)
	}
	overview, err := pg.AssetCategorySummaries(companyID, taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, overview)
}

func (s *Server) overrideAssetTriageHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid asset id")
		return
	}
	var req struct {
		Category     *string `json:"triage_category"`
		Score        *int    `json:"triage_score"`
		Reason       *string `json:"triage_reason"`
		TriageStatus *string `json:"triage_status"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.UpdateAssetTriage(id, req.Category, req.Score, req.Reason, req.TriageStatus); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	out := map[string]any{"ok": true, "asset_id": id}
	if req.Category != nil {
		out["triage_category"] = db.NormalizeTriageCategory(*req.Category)
	}
	if req.Score != nil {
		out["triage_score"] = *req.Score
	}
	if req.TriageStatus != nil {
		out["triage_status"] = db.ValidTriageStatus(*req.TriageStatus)
	}
	writeJSON(w, 200, out)
}

func (s *Server) listAssetDriftHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	var companyID int64
	if raw := strings.TrimSpace(q.Get("company_id")); raw != "" {
		companyID, _ = strconv.ParseInt(raw, 10, 64)
	}
	unackOnly := strings.EqualFold(q.Get("unacknowledged_only"), "true") || q.Get("unacknowledged_only") == "1"
	limit := atoiDefault(q.Get("limit"), 100)
	events, err := pg.ListAssetDriftEvents(companyID, unackOnly, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"events": events, "count": len(events)})
}

func (s *Server) ackAssetDriftHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid drift event id")
		return
	}
	if err := pg.AckAssetDriftEvent(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"acknowledged": true, "id": id})
}

func (s *Server) listSchedulesHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	jobs, err := pg.ListScheduledJobs()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"schedules": jobs, "count": len(jobs)})
}

func (s *Server) createScheduleHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Name            string `json:"name"`
		Enabled         *bool  `json:"enabled"`
		CronExpr        string `json:"cron_expr"`
		IntervalMinutes int    `json:"interval_minutes"`
		CollectionID    *int64 `json:"collection_id"`
		CompanyID       *int64 `json:"company_id"`
		AgentKey        string `json:"agent_key"`
		GoalTemplate    string `json:"goal_template"`
		VerifyFunnel    *bool  `json:"verify_funnel"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	vf := true
	if req.VerifyFunnel != nil {
		vf = *req.VerifyFunnel
	}
	created, err := pg.CreateScheduledJob(&db.ScheduledJob{
		Name:            req.Name,
		Enabled:         enabled,
		CronExpr:        req.CronExpr,
		IntervalMinutes: req.IntervalMinutes,
		CollectionID:    req.CollectionID,
		CompanyID:       req.CompanyID,
		AgentKey:        req.AgentKey,
		GoalTemplate:    req.GoalTemplate,
		VerifyFunnel:    vf,
	})
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, created)
}

func (s *Server) updateScheduleHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid schedule id")
		return
	}
	existing, err := pg.GetScheduledJob(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if existing == nil {
		writeErr(w, 404, "schedule not found")
		return
	}
	var req struct {
		Name            *string `json:"name"`
		Enabled         *bool   `json:"enabled"`
		CronExpr        *string `json:"cron_expr"`
		IntervalMinutes *int    `json:"interval_minutes"`
		CollectionID    *int64  `json:"collection_id"`
		CompanyID       *int64  `json:"company_id"`
		AgentKey        *string `json:"agent_key"`
		GoalTemplate    *string `json:"goal_template"`
		VerifyFunnel    *bool   `json:"verify_funnel"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Name != nil {
		existing.Name = *req.Name
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if req.CronExpr != nil {
		existing.CronExpr = *req.CronExpr
	}
	if req.IntervalMinutes != nil {
		existing.IntervalMinutes = *req.IntervalMinutes
	}
	if req.CollectionID != nil {
		existing.CollectionID = req.CollectionID
	}
	if req.CompanyID != nil {
		existing.CompanyID = req.CompanyID
	}
	if req.AgentKey != nil {
		existing.AgentKey = *req.AgentKey
	}
	if req.GoalTemplate != nil {
		existing.GoalTemplate = *req.GoalTemplate
	}
	if req.VerifyFunnel != nil {
		existing.VerifyFunnel = *req.VerifyFunnel
	}
	updated, err := pg.UpdateScheduledJob(existing)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteScheduleHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid schedule id")
		return
	}
	if err := pg.DeleteScheduledJob(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
}

func (s *Server) runScheduleNowHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid schedule id")
		return
	}
	job, err := pg.GetScheduledJob(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if job == nil {
		writeErr(w, 404, "schedule not found")
		return
	}
	run, err := s.executeScheduledJob(job)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 202, run)
}

func (s *Server) listScheduleRunsHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid schedule id")
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 50)
	runs, err := pg.ListScheduledJobRuns(id, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"runs": runs, "count": len(runs)})
}
