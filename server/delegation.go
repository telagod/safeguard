package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
)

type delegationCtxKey struct{}

type delegationFrame struct {
	SpanID string
	Caller string
	Depth  int
}

const maxDelegationDepth = 3

func withDelegationFrame(ctx context.Context, frame delegationFrame) context.Context {
	return context.WithValue(ctx, delegationCtxKey{}, frame)
}

func currentDelegationFrame(ctx context.Context) delegationFrame {
	if f, ok := ctx.Value(delegationCtxKey{}).(delegationFrame); ok {
		return f
	}
	return delegationFrame{}
}

func newSpanID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "sp-" + hex.EncodeToString(b[:])
}

func (s *Server) listTaskDelegationsHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	tid, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid task id")
		return
	}
	spans, err := pg.ListTaskDelegations(tid, atoiDefault(r.URL.Query().Get("limit"), 50))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"spans": spans, "count": len(spans)})
}

func (s *Server) toolListAgents() actool.CoreTool {
	desc := "List enabled agents configured on the SAFEGUARD platform (builtin and custom specialist agents) that can be invoked with delegate_agent or delegate_parallel."
	schema := objSchema(map[string]any{})
	return roTool("list_agents", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		if s == nil || s.m == nil || s.m.pg == nil {
			return actool.Errorf("database unavailable"), nil
		}
		agents, err := s.m.pg.ListAgents()
		if err != nil {
			return actool.Errorf("list_agents: " + err.Error()), nil
		}
		type item struct {
			Key         string `json:"key"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Builtin     bool   `json:"builtin"`
		}
		out := make([]item, 0, len(agents))
		for _, a := range agents {
			out = append(out, item{Key: a.Key, Name: a.Name, Description: a.Description, Builtin: a.Builtin})
		}
		return jsonResult(map[string]any{"agents": out, "count": len(out)})
	})
}

type delegationResult struct {
	SpanID     string `json:"span_id"`
	AgentKey   string `json:"agent_key"`
	Status     string `json:"status"`
	DurationMS int    `json:"duration_ms"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
}

func (s *Server) executeDelegatedSubtask(ctx context.Context, calleeKey, objective string) delegationResult {
	start := time.Now()
	spanID := newSpanID()
	parent := currentDelegationFrame(ctx)
	if parent.Depth >= maxDelegationDepth {
		return delegationResult{SpanID: spanID, AgentKey: calleeKey, Status: "failed", Error: fmt.Sprintf("delegation depth limit (%d) reached", maxDelegationDepth)}
	}
	caller := parent.Caller
	if caller == "" {
		caller = "orchestrator"
	}

	var taskIDPtr *int64
	if scope, ok := intercept.TargetScopeFromContext(ctx); ok && strings.TrimSpace(scope.TaskID) != "" {
		if tid, err := strconv.ParseInt(scope.TaskID, 10, 64); err == nil && tid > 0 {
			taskIDPtr = &tid
		}
	}

	callee := strings.TrimSpace(calleeKey)
	if callee == "" || strings.TrimSpace(objective) == "" {
		return delegationResult{SpanID: spanID, AgentKey: callee, Status: "failed", Error: "agent_key and objective are required"}
	}
	if s == nil || s.m == nil || s.m.pg == nil {
		return delegationResult{SpanID: spanID, AgentKey: callee, Status: "failed", Error: "database unavailable"}
	}
	a, err := s.m.pg.GetAgentByKey(callee)
	if err != nil || a == nil {
		return delegationResult{SpanID: spanID, AgentKey: callee, Status: "failed", Error: "agent not found: " + callee}
	}

	_ = s.m.pg.StartDelegationSpan(&db.DelegationSpan{
		SpanID:       spanID,
		ParentSpanID: parent.SpanID,
		TaskID:       taskIDPtr,
		CallerAgent:  caller,
		CalleeAgent:  callee,
		Objective:    objective,
	})

	finish := func(status, summary string) delegationResult {
		dur := int(time.Since(start).Milliseconds())
		_ = s.m.pg.FinishDelegationSpan(spanID, status, summary, dur)
		res := delegationResult{SpanID: spanID, AgentKey: callee, Status: status, DurationMS: dur}
		if status == "failed" {
			res.Error = summary
		} else {
			res.Output = summary
		}
		return res
	}

	pseudoConv := &db.Conversation{AgentKey: callee}
	ca := s.resolveChatAgent(pseudoConv)
	if ca == nil {
		return finish("failed", s.chatUnavailableReason())
	}

	// Strictly inherit caller target scope / gate without widening reach.
	childCtx := withDelegationFrame(ctx, delegationFrame{SpanID: spanID, Caller: callee, Depth: parent.Depth + 1})
	maxTurns := s.agentMaxTurns(callee)
	if maxTurns <= 0 || maxTurns > 15 {
		maxTurns = 12
	}
	maxDur := time.Duration(s.agentRunSeconds(callee)) * time.Second
	if maxDur <= 0 || maxDur > 3*time.Minute {
		maxDur = 2 * time.Minute
	}
	sessionID := "dlg-" + spanID
	reply, cerr := ca.Chat(childCtx, callee, sessionID, objective, maxTurns, maxDur, a.WebSearch, nil)
	if cerr != nil {
		return finish("failed", cerr.Error())
	}
	return finish("completed", reply)
}

func (s *Server) toolDelegateAgent() actool.CoreTool {
	desc := "Delegate a scoped sub-objective synchronously to a specialist agent (tracing span_id/parent_span_id in agent_delegation_spans and strictly inheriting caller target scope/egress)."
	schema := objSchema(map[string]any{
		"agent_key": strParam("Target agent key from list_agents"),
		"objective": strParam("Clear scoped objective and expected structured deliverable"),
	}, "agent_key", "objective")
	return wrTool("delegate_agent", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			AgentKey  string `json:"agent_key"`
			Objective string `json:"objective"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		res := s.executeDelegatedSubtask(ctx, in.AgentKey, in.Objective)
		return jsonResult(res)
	})
}

func (s *Server) toolDelegateParallel() actool.CoreTool {
	desc := "Fan out up to 4 independent scoped sub-objectives across specialist agents in parallel, returning per-agent span results once all finish. Strictly inherits parent target scope."
	schema := objSchema(map[string]any{
		"tasks": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"agent_key": strParam("Target agent key"),
					"objective": strParam("Scoped objective"),
				},
				"required": []string{"agent_key", "objective"},
			},
			"description": "List of 1-4 parallel delegation tasks",
		},
	}, "tasks")
	return wrTool("delegate_parallel", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			Tasks []struct {
				AgentKey  string `json:"agent_key"`
				Objective string `json:"objective"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		if len(in.Tasks) == 0 || len(in.Tasks) > 4 {
			return actool.Errorf("tasks must contain between 1 and 4 items"), nil
		}
		results := make([]delegationResult, len(in.Tasks))
		var wg sync.WaitGroup
		for i, item := range in.Tasks {
			wg.Add(1)
			go func(idx int, key, obj string) {
				defer wg.Done()
				results[idx] = s.executeDelegatedSubtask(ctx, key, obj)
			}(i, item.AgentKey, item.Objective)
		}
		wg.Wait()
		return jsonResult(map[string]any{"results": results, "count": len(results)})
	})
}
