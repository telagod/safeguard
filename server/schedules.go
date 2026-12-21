package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/db"
)

// Legacy clients sent auto/true. The global workflow owns these choices.
// Reject other values instead of storing an override that would be ignored.
func supportedSchedulePolicy(agent string, funnel bool) bool {
	key := strings.TrimSpace(agent)
	return (key == "" || key == "auto") && funnel
}

const unsupportedSchedulePolicy = "schedule requires the default agent and global verification policy"

func (s *Server) executeScheduledJob(job *db.ScheduledJob) (*db.ScheduledJobRun, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	if !s.ownsDispatch() || (s.ctx != nil && s.ctx.Err() != nil) {
		return nil, db.ErrDispatchLost
	}
	if job == nil || db.ResolveIntervalMinutes(job.CronExpr, job.IntervalMinutes) == 0 {
		return nil, db.ErrInvalidScheduleInterval
	}
	if !supportedSchedulePolicy(job.AgentKey, job.VerifyFunnel) {
		return nil, db.ErrScheduleConflict
	}
	var opts db.TaskCreateOptions
	opts.RequireInitialization = true
	opts.Schedule = &db.ScheduledLaunch{Job: job}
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
		if errors.Is(err, db.ErrScheduleConflict) {
			return nil, err
		}
		run, saveErr := s.m.pg.RecordScheduledLaunchError(job, err)
		return run, errors.Join(err, saveErr)
	}
	run := opts.Schedule.Run
	if run == nil || run.TaskID == nil {
		return nil, errors.New("missing scheduled task receipt")
	}
	if len(opts.CollectionIDs) == 0 && len(opts.CompanyIDs) == 0 {
		// An unbound schedule ("All companies") sweeps the whole asset library.
		// Seed the registered companies as coverage-only task scope (the same
		// rows the planner adds on a scoped patrol) so the task has assets to
		// plan against instead of stalling with an empty scope.
		if ids, err := s.m.pg.ListCompanyIDs(); err != nil {
			log.Printf("[scheduler] job %d: list companies for sweep scope: %v", job.ID, err)
		} else {
			for _, id := range ids {
				if _, err := s.m.pg.Assets().AddAgentScope(*run.TaskID, "company", strconv.FormatInt(id, 10), "scheduled sweep: all companies", "agent"); err != nil {
					log.Printf("[scheduler] job %d: seed company %d sweep scope: %v", job.ID, id, err)
					break
				}
			}
		}
	}
	s.launchTask(task, desc+" "+job.GoalTemplate, true)
	go s.onHighValueAssetsDiscovered(*run.TaskID, 0, nil)
	return run, nil
}

// Never accept an unsupported time zone or calendar field and silently
// schedule something else.
func decodeSchedule(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, decodeMaxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("expected one schedule object")
	}
	return nil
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
	w.Header().Set("Cache-Control", "private, no-store")
	q, err := parseAssetQuery(r.URL.RawQuery)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if q.Has("view") && (len(q.Values["view"]) != 1 || q.Get("view") != "summary") {
		writeErr(w, http.StatusBadRequest, "invalid asset view")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	if q.Get("view") == "summary" {
		summary, err := pg.AssetPrioritySummary(r.Context(), q.companyID, q.taskID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "asset summary unavailable")
			return
		}
		writeJSON(w, http.StatusOK, summary)
		return
	}
	overview, err := pg.AssetCategorySummaries(q.companyID, q.taskID)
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
	q, err := parseAssetQuery(r.URL.RawQuery)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if q.taskID != 0 {
		writeErr(w, http.StatusBadRequest, "asset drift does not support task_id")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	unackOnly := strings.EqualFold(q.Get("unacknowledged_only"), "true") || q.Get("unacknowledged_only") == "1"
	limit := atoiDefault(q.Get("limit"), 100)
	events, err := pg.ListAssetDriftEvents(q.companyID, unackOnly, limit)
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
	if err := decodeSchedule(w, r, &req); err != nil {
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
	if !supportedSchedulePolicy(req.AgentKey, vf) {
		writeErr(w, 400, unsupportedSchedulePolicy)
		return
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

// A browser action applies to the job that was visible when the operator
// decided. Require If-Match and compare the same version in the write.
func (s *Server) reviewedSchedule(w http.ResponseWriter, r *http.Request) (*db.DB, *db.ScheduledJob) {
	pg := s.pg(w)
	if pg == nil {
		return nil, nil
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid schedule id")
		return nil, nil
	}
	job, err := pg.GetScheduledJob(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return nil, nil
	}
	if job == nil {
		writeErr(w, 404, "schedule not found")
		return nil, nil
	}
	if !reviewedTimestamp(w, r, job.UpdatedAt) {
		return nil, nil
	}
	return pg, job
}

func (s *Server) updateScheduleHandler(w http.ResponseWriter, r *http.Request) {
	pg, existing := s.reviewedSchedule(w, r)
	if existing == nil {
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
	if err := decodeSchedule(w, r, &req); err != nil {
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
		if strings.TrimSpace(*req.CronExpr) == "" && req.IntervalMinutes == nil {
			writeErr(w, 400, db.ErrInvalidScheduleInterval.Error())
			return
		}
		existing.CronExpr = *req.CronExpr
		existing.IntervalMinutes = 0
	}
	if req.IntervalMinutes != nil {
		if *req.IntervalMinutes <= 0 {
			writeErr(w, 400, db.ErrInvalidScheduleInterval.Error())
			return
		}
		if req.CronExpr == nil {
			existing.CronExpr = ""
		}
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
	if !supportedSchedulePolicy(existing.AgentKey, existing.VerifyFunnel) {
		writeErr(w, 400, unsupportedSchedulePolicy)
		return
	}
	updated, err := pg.UpdateScheduledJob(existing)
	if errors.Is(err, db.ErrScheduleConflict) {
		writeErr(w, 409, err.Error())
		return
	}
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteScheduleHandler(w http.ResponseWriter, r *http.Request) {
	pg, job := s.reviewedSchedule(w, r)
	if job == nil {
		return
	}
	if err := pg.DeleteReviewedScheduledJob(job); errors.Is(err, db.ErrScheduleConflict) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	} else if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "id": job.ID})
}

func (s *Server) runScheduleNowHandler(w http.ResponseWriter, r *http.Request) {
	_, job := s.reviewedSchedule(w, r)
	if job == nil {
		return
	}
	run, err := s.executeScheduledJob(job)
	if errors.Is(err, db.ErrDispatchLost) {
		writeErr(w, http.StatusServiceUnavailable, db.ErrDispatchLost.Error())
		return
	}
	if errors.Is(err, db.ErrScheduleConflict) {
		writeErr(w, 409, err.Error())
		return
	}
	if errors.Is(err, db.ErrInvalidScheduleInterval) {
		writeErr(w, 400, err.Error())
		return
	}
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
