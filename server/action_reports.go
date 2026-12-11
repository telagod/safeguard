package server

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/db"
)

func (s *Server) listActionReportsHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var findingID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("finding_id")); raw != "" {
		findingID, _ = strconv.ParseInt(raw, 10, 64)
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 50)
	rows, err := pg.ListActionReports(findingID, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"reports": rows, "count": len(rows)})
}

func (s *Server) getActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid report id")
		return
	}
	rep, err := pg.GetActionReport(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if rep == nil {
		writeErr(w, 404, "action report not found")
		return
	}
	writeJSON(w, 200, rep)
}

func (s *Server) createActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req db.ActionReport
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	created, err := pg.CreateActionReport(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, created)
}

func (s *Server) generateFindingActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	fid, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid finding id")
		return
	}
	var req struct {
		Audience string `json:"audience"`
	}
	_ = decode(w, r, &req)

	f, err := pg.GetFinding(fid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	var bindings []db.FindingTrafficBinding
	_ = pg.WithEvidenceTx(r.Context(), func(tx *sql.Tx) error {
		if ft, ferr := db.FindingTrafficTx(tx, fid); ferr == nil && ft != nil {
			bindings = ft.Bindings
		}
		return nil
	})
	var latestRun *db.VerificationRun
	if runs, rerr := pg.ListVerificationRuns(0, fid, "", 1); rerr == nil && len(runs) > 0 {
		latestRun = runs[0]
	}

	built := db.BuildActionReportFromFinding(f, bindings, latestRun, req.Audience)
	created, err := pg.CreateActionReport(built)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, created)
}

func (s *Server) updateActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid report id")
		return
	}
	existing, err := pg.GetActionReport(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if existing == nil {
		writeErr(w, 404, "action report not found")
		return
	}
	var req db.ActionReport
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	req.ID = id
	if strings.TrimSpace(req.Title) == "" {
		req.Title = existing.Title
	}
	if strings.TrimSpace(req.Audience) == "" {
		req.Audience = existing.Audience
	}
	if strings.TrimSpace(req.Severity) == "" {
		req.Severity = existing.Severity
	}
	if strings.TrimSpace(req.BodyMD) == "" {
		req.BodyMD = existing.BodyMD
	}
	if strings.TrimSpace(req.Status) == "" {
		req.Status = existing.Status
	}
	updated, err := pg.UpdateActionReport(&req)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid report id")
		return
	}
	if err := pg.DeleteActionReport(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
}
