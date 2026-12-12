package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
)

func (s *Server) evolutionRadarHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 30)
	radar, err := pg.BuildEvolutionRadar(r.Context(), limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, radar)
}

func (s *Server) listCapabilityGapsHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	rows, err := pg.ListCapabilityGaps(q.Get("status"), atoiDefault(q.Get("limit"), 50))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"gaps": rows, "count": len(rows)})
}

func (s *Server) createCapabilityGapHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req db.CapabilityGap
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	saved, err := pg.ReportCapabilityGap(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, saved)
}

func (s *Server) patchCapabilityGapHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid capability gap id")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	updated, err := pg.UpdateCapabilityGapStatus(id, req.Status)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if updated == nil {
		writeErr(w, 404, "capability gap not found")
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) toolReportCapabilityGap() actool.CoreTool {
	desc := "Record a missing tool, verifier pack, protocol decoder, or security skill gap observed during testing into the Evolution Radar so operators can prioritize platform upgrades. Repeated reports of the same title/category increment occurrence count cleanly."
	schema := objSchema(map[string]any{
		"category":                   strParam("Gap category: 'tool' | 'verifier' | 'skill' | 'target_access'"),
		"title":                      strParam("Short normalized title describing the missing capability"),
		"detail":                     strParam("Observed blocker context, error snippet, or protocol/target pattern"),
		"suggested_tool_or_verifier": strParam("Proposed tool name, YAML verifier key, or skill to add"),
	}, "title")
	return wrTool("report_capability_gap", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			Category                string `json:"category"`
			Title                   string `json:"title"`
			Detail                  string `json:"detail"`
			SuggestedToolOrVerifier string `json:"suggested_tool_or_verifier"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		if s == nil || s.m == nil || s.m.pg == nil {
			return actool.Errorf("database unavailable"), nil
		}
		var taskIDPtr *int64
		if scope, ok := intercept.TargetScopeFromContext(ctx); ok && strings.TrimSpace(scope.TaskID) != "" {
			if tid, err := strconv.ParseInt(scope.TaskID, 10, 64); err == nil && tid > 0 {
				taskIDPtr = &tid
			}
		}
		gap, err := s.m.pg.ReportCapabilityGap(&db.CapabilityGap{
			TaskID:                  taskIDPtr,
			AgentKey:                "agent",
			Category:                in.Category,
			Title:                   in.Title,
			Detail:                  in.Detail,
			SuggestedToolOrVerifier: in.SuggestedToolOrVerifier,
		})
		if err != nil {
			return actool.Errorf("report_capability_gap: " + err.Error()), nil
		}
		return jsonResult(gap)
	})
}
