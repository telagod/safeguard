package server

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/telagod/safeguard/db"
)

// ---------- P3 agent triggers (custom agents only) ----------

func (s *Server) pgListTriggers(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	var before int64
	if err != nil || len(q["before_delivery_id"]) > 1 {
		writeErr(w, 400, "invalid delivery cursor")
		return
	}
	if q.Has("before_delivery_id") {
		raw := q.Get("before_delivery_id")
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before <= 0 || raw != strconv.FormatInt(before, 10) {
			writeErr(w, 400, "invalid delivery cursor")
			return
		}
	}
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	trs, err := pg.ListTriggersFor(a.Key)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	rows, err := pg.ListTriggerDeliveries(a.Key, before, 51)
	if err != nil {
		writeErr(w, 500, "trigger delivery history unavailable")
		return
	}
	var next int64
	if len(rows) > 50 {
		rows = rows[:50]
		next = rows[len(rows)-1].ID
	}
	writeJSON(w, 200, map[string]any{"triggers": trs, "deliveries": rows, "before_delivery_id": next})
}

type triggerReq struct {
	Enabled            bool     `json:"enabled"`
	IntervalSec        int      `json:"interval_sec"`
	OnFinding          bool     `json:"on_finding"`
	OnGoalMet          bool     `json:"on_goal_met"`
	OnTaskTimeout      bool     `json:"on_task_timeout"`
	OnToolCall         bool     `json:"on_tool_call"`
	OnTaskCreate       bool     `json:"on_task_create"`
	OnAssetDrift       bool     `json:"on_asset_drift"`
	IntervalMessage    string   `json:"interval_message"`
	FindingMessage     string   `json:"finding_message"`
	GoalMessage        string   `json:"goal_message"`
	TaskTimeoutMessage string   `json:"task_timeout_message"`
	ToolCallMessage    string   `json:"tool_call_message"`
	TaskCreateMessage  string   `json:"task_create_message"`
	AssetDriftMessage  string   `json:"asset_drift_message"`
	ToolNames          []string `json:"tool_names"`
}

// validateTrigger enforces the shared trigger rules for create/update:
// at least one condition, and on_tool_call requires a non-empty tool set.
func validateTrigger(req *triggerReq) string {
	if req.IntervalSec < 0 || req.IntervalSec > 2147483647 {
		return "invalid trigger interval"
	}
	if req.IntervalSec == 0 && !req.OnFinding && !req.OnGoalMet && !req.OnTaskTimeout && !req.OnToolCall && !req.OnTaskCreate && !req.OnAssetDrift {
		return "select at least one trigger condition (interval/finding/goal met/task timeout/tool call/task create/asset drift)"
	}
	if req.OnToolCall && len(req.ToolNames) == 0 {
		return "tool-call trigger requires selecting at least one tool"
	}
	return ""
}

func (s *Server) pgCreateTrigger(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	if a.Builtin {
		writeErr(w, 400, "triggers are only supported for custom agents")
		return
	}
	var req triggerReq
	if _, err := decodeAgentSettings(w, r, &req, "interval_sec"); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if msg := validateTrigger(&req); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	tr, err := pg.CreateTrigger(&db.AgentTrigger{
		AgentKey: a.Key, Enabled: req.Enabled, IntervalSec: req.IntervalSec,
		OnFinding: req.OnFinding, OnGoalMet: req.OnGoalMet, OnTaskTimeout: req.OnTaskTimeout, OnToolCall: req.OnToolCall, OnTaskCreate: req.OnTaskCreate, OnAssetDrift: req.OnAssetDrift,
		IntervalMessage: req.IntervalMessage, FindingMessage: req.FindingMessage,
		GoalMessage: req.GoalMessage, TaskTimeoutMessage: req.TaskTimeoutMessage,
		ToolCallMessage: req.ToolCallMessage, TaskCreateMessage: req.TaskCreateMessage, AssetDriftMessage: req.AssetDriftMessage, ToolNames: req.ToolNames,
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, tr)
}

func (s *Server) pgUpdateTrigger(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad trigger id")
		return
	}
	var req triggerReq
	if _, err := decodeAgentSettings(w, r, &req, "interval_sec"); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if msg := validateTrigger(&req); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	version, ok := reviewedVersion(w, r, 1)
	if !ok {
		return
	}
	if err := pg.UpdateTrigger(&db.AgentTrigger{
		SubscriptionRevision: version, ID: id, Enabled: req.Enabled, IntervalSec: req.IntervalSec,
		OnFinding: req.OnFinding, OnGoalMet: req.OnGoalMet, OnTaskTimeout: req.OnTaskTimeout, OnToolCall: req.OnToolCall, OnTaskCreate: req.OnTaskCreate, OnAssetDrift: req.OnAssetDrift,
		IntervalMessage: req.IntervalMessage, FindingMessage: req.FindingMessage,
		GoalMessage: req.GoalMessage, TaskTimeoutMessage: req.TaskTimeoutMessage,
		ToolCallMessage: req.ToolCallMessage, TaskCreateMessage: req.TaskCreateMessage, AssetDriftMessage: req.AssetDriftMessage, ToolNames: req.ToolNames,
	}); errors.Is(err, db.ErrTriggerChanged) {
		writeErr(w, http.StatusPreconditionFailed, err.Error())
		return
	} else if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) pgDeleteTrigger(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad trigger id")
		return
	}
	version, ok := reviewedVersion(w, r, 1)
	if !ok {
		return
	}
	if err := pg.DeleteReviewedTrigger(id, version); errors.Is(err, db.ErrTriggerChanged) {
		writeErr(w, http.StatusPreconditionFailed, err.Error())
		return
	} else if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": id})
}
