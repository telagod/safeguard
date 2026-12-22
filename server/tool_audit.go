package server

import (
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/telagod/safeguard/db"
)

// Tool-design audit: a read-only baseline over the tool_usage/skill_usage
// ledgers. It answers the questions the design rules care about:
//   - which bound tools are unused in the window (trim/defer candidates);
//   - which tools fail most often (description/schema/error-message problems);
//   - how many tools each agent actually sees vs has deferred;
//   - which skills are used and which names agents wished existed.
type toolAuditAgent struct {
	AgentKey       string   `json:"agent_key"`
	Bound          int      `json:"bound"`
	Visible        int      `json:"visible"`
	Deferred       int      `json:"deferred"`
	Calls          int      `json:"calls"`
	Errors         int      `json:"errors"`
	UnusedBound    []string `json:"unused_bound"`
	UnusedVisible  []string `json:"unused_visible"`
	UnusedDeferred []string `json:"unused_deferred"`
}

type toolAuditTool struct {
	Key        string         `json:"key"`
	Agents     []string       `json:"agents"`
	Enabled    bool           `json:"enabled"`
	Calls      int            `json:"calls"`
	Errors     int            `json:"errors"`
	ErrorRate  float64        `json:"error_rate"`
	ErrorKinds map[string]int `json:"error_kinds,omitempty"`
}

type toolAuditResponse struct {
	WindowDays    int              `json:"window_days"`
	GeneratedAt   time.Time        `json:"generated_at"`
	Agents        []toolAuditAgent `json:"agents"`
	Tools         []toolAuditTool  `json:"tools"`
	Skills        []db.SkillStat   `json:"skills"`
	MissingSkills []db.SkillStat   `json:"missing_skills"`
}

func (s *Server) pgToolAudit(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, 400, "days must be an integer between 1 and 365")
			return
		}
		days = n
	}
	since := time.Now().AddDate(0, 0, -days)
	stats, err := pg.ToolUsageStats(since)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	errorKinds, err := pg.ToolUsageErrorKinds(since)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	errorKindsByTool := map[string]map[string]int{}
	for _, ek := range errorKinds {
		if errorKindsByTool[ek.ToolKey] == nil {
			errorKindsByTool[ek.ToolKey] = map[string]int{}
		}
		errorKindsByTool[ek.ToolKey][ek.ErrorKind] += ek.Calls
	}
	tools, err := pg.ListTools()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	agents, err := pg.ListAgents()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	callsByAgentTool := map[string]map[string]int{}
	errorsByAgentTool := map[string]map[string]int{}
	callsByTool := map[string]int{}
	errorsByTool := map[string]int{}
	callsByAgent := map[string]int{}
	errorsByAgent := map[string]int{}
	for _, st := range stats {
		if callsByAgentTool[st.AgentKey] == nil {
			callsByAgentTool[st.AgentKey] = map[string]int{}
			errorsByAgentTool[st.AgentKey] = map[string]int{}
		}
		callsByAgentTool[st.AgentKey][st.ToolKey] += st.Calls
		errorsByAgentTool[st.AgentKey][st.ToolKey] += st.Errors
		callsByTool[st.ToolKey] += st.Calls
		errorsByTool[st.ToolKey] += st.Errors
		callsByAgent[st.AgentKey] += st.Calls
		errorsByAgent[st.AgentKey] += st.Errors
	}

	skillMeta := loadSkillToolMeta(s.skillDir)
	outAgents := make([]toolAuditAgent, 0, len(agents))
	for _, a := range agents {
		names, _ := pg.AgentSkillNames(a.ID)
		gated := map[string]bool{}
		for _, name := range names {
			for _, tool := range skillMeta[name].GatedTools {
				gated[tool] = true
			}
		}
		row := toolAuditAgent{
			AgentKey:       a.Key,
			Calls:          callsByAgent[a.Key],
			Errors:         errorsByAgent[a.Key],
			UnusedBound:    []string{},
			UnusedVisible:  []string{},
			UnusedDeferred: []string{},
		}
		for _, t := range tools {
			if !t.Enabled || !slices.Contains(t.Agents, a.Key) || t.Kind == "shell" {
				continue
			}
			row.Bound++
			if t.Deferred || gated[t.Key] {
				row.Deferred++
			} else {
				row.Visible++
			}
			if callsByAgentTool[a.Key][t.Key] == 0 {
				row.UnusedBound = append(row.UnusedBound, t.Key)
				if t.Deferred || gated[t.Key] {
					row.UnusedDeferred = append(row.UnusedDeferred, t.Key)
				} else {
					row.UnusedVisible = append(row.UnusedVisible, t.Key)
				}
			}
		}
		sort.Strings(row.UnusedBound)
		sort.Strings(row.UnusedVisible)
		sort.Strings(row.UnusedDeferred)
		outAgents = append(outAgents, row)
	}
	sort.Slice(outAgents, func(i, j int) bool { return outAgents[i].AgentKey < outAgents[j].AgentKey })

	outTools := make([]toolAuditTool, 0, len(tools))
	for _, t := range tools {
		calls := callsByTool[t.Key]
		errs := errorsByTool[t.Key]
		rate := 0.0
		if calls > 0 {
			rate = float64(errs) / float64(calls)
		}
		agents := t.Agents
		if agents == nil {
			agents = []string{}
		}
		outTools = append(outTools, toolAuditTool{
			Key: t.Key, Agents: agents, Enabled: t.Enabled,
			Calls: calls, Errors: errs, ErrorRate: rate,
			ErrorKinds: errorKindsByTool[t.Key],
		})
	}
	sort.Slice(outTools, func(i, j int) bool { return outTools[i].Key < outTools[j].Key })

	skills, _ := pg.SkillStats()
	missing, _ := pg.MissingSkillStats(20)
	if skills == nil {
		skills = []db.SkillStat{}
	}
	if missing == nil {
		missing = []db.SkillStat{}
	}
	writeJSON(w, 200, toolAuditResponse{
		WindowDays:    days,
		GeneratedAt:   time.Now().UTC(),
		Agents:        outAgents,
		Tools:         outTools,
		Skills:        skills,
		MissingSkills: missing,
	})
}

type taskToolAuditAgent struct {
	AgentKey string `json:"agent_key"`
	Calls    int    `json:"calls"`
	Errors   int    `json:"errors"`
}

type taskToolAuditResponse struct {
	TaskID    int64                  `json:"task_id"`
	Calls     int                    `json:"calls"`
	Errors    int                    `json:"errors"`
	ErrorRate float64                `json:"error_rate"`
	Tools     []db.ToolUsageTaskStat `json:"tools"`
	Agents    []taskToolAuditAgent   `json:"agents"`
}

// taskToolAudit reports per-task tool selection/usage: which tools each agent
// called, error counts/kinds, and totals. It is the task-level evaluation view
// over the tool_usage ledger.
func (s *Server) taskToolAudit(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	tid, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid task id")
		return
	}
	if t, err := pg.GetTask(tid); err != nil {
		writeErr(w, 500, err.Error())
		return
	} else if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	stats, err := pg.ToolUsageTaskStats(tid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	resp := taskToolAuditResponse{TaskID: tid, Tools: stats, Agents: []taskToolAuditAgent{}}
	byAgent := map[string]*taskToolAuditAgent{}
	var order []string
	for _, st := range stats {
		resp.Calls += st.Calls
		resp.Errors += st.Errors
		a := byAgent[st.AgentKey]
		if a == nil {
			a = &taskToolAuditAgent{AgentKey: st.AgentKey}
			byAgent[st.AgentKey] = a
			order = append(order, st.AgentKey)
		}
		a.Calls += st.Calls
		a.Errors += st.Errors
	}
	if resp.Calls > 0 {
		resp.ErrorRate = float64(resp.Errors) / float64(resp.Calls)
	}
	for _, k := range order {
		resp.Agents = append(resp.Agents, *byAgent[k])
	}
	sort.Slice(resp.Agents, func(i, j int) bool { return resp.Agents[i].AgentKey < resp.Agents[j].AgentKey })
	writeJSON(w, 200, resp)
}
