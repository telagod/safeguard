package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
)

// jsonResult marshals v to a JSON tool result.
func jsonResult(v any) (actool.Result, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(string(b)), nil
}

// This file implements the P2 "cross-task orchestration tool set" (docs/benchmark-orchestration §2 P2). These are host tools — they need
// access to the Manager (any task's Store), the Engine (pause), and the task-creation flow, so they live in the server layer.
// Read tools redirect "the existing per-task tools" to run against the destination task's store (build a temporary ToolSet
// and Call its corresponding tool), reusing exactly the same logic; control tools (spawn/pause) call Manager/Engine directly.
// Like the traffic tools, they are seeded into the tools table and bound per agent (visible only to agents they are bound to).

// hostTools is the runtime host-tool provider fed to ToolAugment: traffic tools
// (gated by capture) + cross-task orchestration tools + user-defined custom tools.
// The second return is the names of custom tools flagged `deferred` (schema
// withheld, routed via SearchExtraTools/ExecuteExtraTool). Per-agent binding still
// decides who actually sees any of them.
//
//nolint:unused // used as the hostTools provider in wireAgentAugment
func (s *Server) hostTools() ([]actool.CoreTool, map[string][]string) {
	tools := append(s.m.HostTools(), s.orchestrationTools()...)
	tools = append(tools, s.dnslogTool())
	tools = append(tools, s.findingRetestTools()...)
	tools = append(tools, s.lootVerifierTools()...)
	tools = append(tools, s.platformTools()...) // platform operation tools (create/edit skills/tools/MCP, for Auto)
	if on, key, _ := s.m.Shodan(); on && strings.TrimSpace(key) != "" {
		tools = append(tools, s.toolShodanQuery())
	}
	if on, _, key, _ := s.m.Fofa(); on && strings.TrimSpace(key) != "" {
		tools = append(tools, s.toolFofaQuery())
	}
	if s.verifierDispatcher != nil {
		tools = append(tools, s.toolRunVerifier())
	}
	tools = append(tools, s.toolJSHarvest(), s.toolMPASpider(), s.toolWaybackCDX(), s.toolReportCapabilityGap(), s.toolListAgents(), s.toolDelegate(), s.toolGenerateActionReport(), s.toolSyncTaskBriefing(), s.toolMemorySearch(), s.toolMemoryRecord())
	custom, err := s.customTools()
	if err != nil {
		log.Printf("[custom-tool] load failed: %v", err)
		return tools, nil
	}
	tools = append(tools, custom...)
	// deferred custom tools → name -> its bound agent keys. ToolAugment turns a
	// name into a deferred entry only for agents it's actually bound to (so we don't
	// advertise a tool the per-agent binding will drop from the callable set).
	deferred := map[string][]string{}
	rows, _ := s.m.pg.ListCustomTools()
	for _, t := range rows {
		if t.Deferred && t.Enabled {
			deferred[t.Key] = t.Agents
		}
	}
	return tools, deferred
}

// orchestrationTools returns the cross-task tool set. Bound per-agent via the
// tools table (default: no binding — opt-in for orchestration agents).
func (s *Server) orchestrationTools() []actool.CoreTool {
	return []actool.CoreTool{
		s.toolListTasks(),
		s.toolListLLMProfiles(),
		s.toolSpawnTask(),
		s.toolPauseTask(),
		s.toolGetTaskGraph(),
		s.toolGetTaskBlackboard(),
		s.toolListTaskFindings(),
		s.toolAddHint(),
		s.toolGetWorkerTrace(),
		s.toolListWorkerTraces(),
		s.toolSearchWorkerTraces(),
		s.toolGetTaskNodeDetail(),
		s.toolUpdateFindingReport(),
		s.toolGetFindingTraffic(),
		s.toolBindFindingTraffic(),
	}
}

// --- schema helpers ---

func strParam(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

// parseProfileID reads an LLM profile id from a tool arg that may arrive as a JSON
// number (5) or a numeric string ("5"); returns 0 when absent/unparseable.
func parseProfileID(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		v, _ := strconv.ParseInt(strings.TrimSpace(str), 10, 64)
		return v
	}
	return 0
}

func objSchema(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		req := make([]any, len(required))
		for i, r := range required {
			req[i] = r
		}
		m["required"] = req
	}
	return m
}

func roTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		ReadOnly:   func(json.RawMessage) bool { return true },
		Concurrent: func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

func wrTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

// delegateToTask resolves the `task_id` in the input, builds a ToolSet bound to
// that task's store, strips task_id, and calls the chosen per-task tool — so the
// cross-task read reuses the exact in-task logic against another task.
func (s *Server) delegateToTask(ctx context.Context, in json.RawMessage, pick func(*agent.ToolSet) actool.CoreTool) (actool.Result, error) {
	var head struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(in, &head)
	if strings.TrimSpace(head.TaskID) == "" {
		return actool.Errorf("task_id is required"), nil
	}
	t, ok := s.m.Task(head.TaskID)
	if !ok {
		return actool.Errorf("task not found: " + head.TaskID), nil
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(in, &m)
	delete(m, "task_id")
	inner, _ := json.Marshal(m)
	tsx := agent.NewToolSet(t.Store, "orchestrator")
	if s.m.Assets() != nil {
		tsx.SetAssetStore(s.m.Assets(), s.m.Assets().Companies())
	}
	tsx.SetNotify(t.Notify)                                // generic wake-up (write ops without a dedicated callback go through it; no-op for read tools)
	tsx.SetResumeTask(func() { s.reviveTaskFromAgent(t) }) // set_goals → pulls a completed/paused task back to running (never timed-out/settling/budget-exhausted)
	tsx.SetNotifyGoal(t.NotifyGoal)                        // set_goals → records a goal-added trigger and wakes the planner
	tsx.SetNotifyHint(t.NotifyHint)                        // add_hint → records an "orchestrator added N strategic hints: ..." entry and wakes the planner
	return pick(tsx).Call(ctx, inner, nil)
}

// buildDomainReg extends buildDomainReg(as) with task_id-delegating wrappers
// for set_goals and set_constraints so task-less orchestration agents (Auto)
// can manage goals and constraints on existing tasks via the same tool keys
// without colliding with per-task MainAgent/Goals instances.
func (s *Server) buildDomainReg() map[string]actool.CoreTool {
	reg := buildDomainReg(s.m.Assets())
	if reg == nil {
		reg = make(map[string]actool.CoreTool)
	}
	ts := agent.NewToolSet(nil, "")
	sg := ts.SetGoalsTool()
	reg["set_goals"] = wrTool("set_goals", sg.Description(), sg.InputSchema(), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		return s.delegateToTask(ctx, in, (*agent.ToolSet).SetGoalsTool)
	})
	sc := ts.SetConstraintsTool()
	reg["set_constraints"] = wrTool("set_constraints", sc.Description(), sc.InputSchema(), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		return s.delegateToTask(ctx, in, (*agent.ToolSet).SetConstraintsTool)
	})
	return reg
}

// --- tools ---

func (s *Server) toolListTasks() actool.CoreTool {
	return roTool("list_tasks",
		"List all tasks (id/description/goal/status/run duration/parent task/LLM profile). The orchestration agent uses it to keep the big picture, see which tasks have been stuck too long, and which LLM each task uses. Run duration: running = created→now, terminal = created→last activity (seconds). llm_profile: the profile name used by the task's planner/worker; (active profile) = follows the global active one.",
		objSchema(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			lastAct, _ := s.m.PG().LastActivityAll()
			// id -> name to resolve each task's pinned LLM profile.
			profName := map[int64]string{}
			if profs, err := s.m.pg.ListProfiles(); err == nil {
				for _, p := range profs {
					profName[p.ID] = p.Name
				}
			}
			out := make([]map[string]any, 0)
			for _, t := range s.m.List() {
				status := s.deriveTaskStatus(t)
				end := lastAct[t.ExpID]
				if live := s.engine.LastActivity(t.ID); live > end {
					end = live
				}
				dur := int64(0)
				if status == "running" {
					dur = time.Now().Unix() - t.CreatedAt
				} else if end > t.CreatedAt {
					dur = end - t.CreatedAt
				}
				row := map[string]any{"id": t.ID, "description": t.Description, "goal": t.Goal, "status": status, "run_seconds": dur}
				if t.ParentRef != "" {
					row["parent_ref"] = t.ParentRef
				}
				llmState := t.llmStateSnapshot()
				if llmState.ProfileID == nil {
					row["llm_profile"] = "(active profile)"
				} else if n, ok := profName[*llmState.ProfileID]; ok {
					row["llm_profile"] = n
				} else {
					row["llm_profile"] = fmt.Sprintf("#%d(deleted)", *llmState.ProfileID)
				}
				out = append(out, row)
			}
			return jsonResult(out)
		})
}

// toolListLLMProfiles lists the available LLM profiles (name/model/active) so an
// orchestration agent can pick one for spawn_task's llm_profile. Never leaks keys.
func (s *Server) toolListLLMProfiles() actool.CoreTool {
	return roTool("list_llm_profiles",
		"List the available LLM profiles: id, name, model, format, and whether one is the currently active profile. Use the id for spawn_task's llm_profile_id parameter to give a subtask its own LLM (e.g. a cheap model for enumeration, a strong model for probing). Never includes API keys.",
		objSchema(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			profs, err := s.m.pg.ListProfiles()
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			out := make([]map[string]any, 0, len(profs))
			for _, p := range profs {
				out = append(out, map[string]any{
					"id": p.ID, "name": p.Name, "model": p.Model, "format": p.Format, "is_active": p.IsDefault,
				})
			}
			return jsonResult(map[string]any{"profiles": out})
		})
}

func (s *Server) toolSpawnTask() actool.CoreTool {
	return wrTool("spawn_task",
		"Create and start an assessment task; returns task_id.",
		objSchema(map[string]any{
			"description":            strParam("short task title"),
			"goal":                   strParam("task objective"),
			"parent_ref":             strParam("optional parent task id"),
			"source_task_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": fmt.Sprintf("read-only inherited source task ids (max %d)", db.MaxTaskSourceCount)},
			"company_ids":            map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": fmt.Sprintf("linked company ids (max %d; populates task_scope)", db.MaxTaskCompanyCount)},
			"collection_ids":         map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": fmt.Sprintf("linked collection ids (max %d; populates task_scope)", db.MaxTaskCollectionCount)},
			"llm_profile_id":         map[string]any{"type": "integer", "description": "LLM profile id override (defaults to parent/active)"},
			"timeout_seconds":        map[string]any{"type": "integer", "description": "task timeout in seconds (0 = unlimited)"},
			"plan_heartbeat_seconds": map[string]any{"type": "integer", "description": "planner heartbeat interval in seconds (default 600)"},
			"seed_first_intent":      map[string]any{"type": "boolean", "description": "true to enqueue immediate seed intent without waiting for planner round 1"},
			"engagement_mode":        map[string]any{"type": "string", "enum": []string{"hunt", "deepen", "audit"}, "description": "engagement mode: hunt|deepen|audit"},
			"category_id":            map[string]any{"type": "integer", "description": "task category id"},
		}, "description", "goal"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Description          string          `json:"description"`
				Goal                 string          `json:"goal"`
				ParentRef            string          `json:"parent_ref"`
				SourceTaskIDs        []string        `json:"source_task_ids"`
				CompanyIDs           []int64         `json:"company_ids"`
				CollectionIDs        []int64         `json:"collection_ids"`
				LLMProfileID         json.RawMessage `json:"llm_profile_id"`
				TimeoutSeconds       int             `json:"timeout_seconds"`
				PlanHeartbeatSeconds int             `json:"plan_heartbeat_seconds"`
				SeedFirstIntent      bool            `json:"seed_first_intent"`
				EngagementMode       string          `json:"engagement_mode"`
				CategoryID           *int64          `json:"category_id"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Description) == "" {
				a.Description = "Unnamed task"
			}
			if strings.TrimSpace(a.Goal) == "" {
				return actool.Errorf("goal is required"), nil
			}
			if a.TimeoutSeconds < 0 {
				a.TimeoutSeconds = 0
			}
			// Read-only source-task inheritance: count cap + each id valid/deduped/existing, the same validation rules as HTTP task creation.
			if len(a.SourceTaskIDs) > db.MaxTaskSourceCount {
				return actool.Errorf(fmt.Sprintf("at most %d source tasks may be selected", db.MaxTaskSourceCount)), nil
			}
			sourceIDs := make([]int64, 0, len(a.SourceTaskIDs))
			seenSources := map[int64]bool{}
			for _, raw := range a.SourceTaskIDs {
				id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
				if err != nil || id <= 0 || seenSources[id] {
					return actool.Errorf("invalid or duplicate source task id"), nil
				}
				if _, ok := s.m.Task(strconv.FormatInt(id, 10)); !ok {
					return actool.Errorf(fmt.Sprintf("source task #%d not found", id)), nil
				}
				seenSources[id] = true
				sourceIDs = append(sourceIDs, id)
			}
			companyIDs, err := db.NormalizeTaskCompanyIDs(a.CompanyIDs)
			if err != nil {
				return actool.Errorf(fmt.Sprintf("invalid linked companies: at most %d valid companies may be selected", db.MaxTaskCompanyCount)), nil
			}
			collectionIDs, err := db.NormalizeTaskCollectionIDs(a.CollectionIDs)
			if err != nil {
				return actool.Errorf(fmt.Sprintf("invalid linked collections: at most %d valid collections may be selected", db.MaxTaskCollectionCount)), nil
			}
			// LLM profile resolution: explicit id > inherit parent's pin > active(nil).
			var pin *int64
			if id := parseProfileID(a.LLMProfileID); id > 0 {
				if _, ok := s.loadProfileConfig(id); !ok {
					return actool.Errorf(fmt.Sprintf("LLM profile #%d not found or not usable (no API key for the key-requiring formats)", id)), nil
				}
				pin = &id
			} else if a.ParentRef != "" {
				if pt, ok := s.m.Task(a.ParentRef); ok {
					pin = pt.LLMProfileID
				}
			}
			var llmIDs []int64
			if pin != nil {
				llmIDs = []int64{*pin}
			}
			// Target gate: a child spawned from a gated scope is gated too, and keeps
			// the block rules of the calling task. Read from the caller's scope, never
			// from parent_ref (optional and written by the model). Pins and allow rules
			// are never copied. Gate-off caller or no scope: created as before.
			// The caller id is read whether or not the gate is on (#841, review
			// 6154399166): it is the trust boundary for company-grant inheritance,
			// and a chat session (ConversationID, no TaskID) leaves it 0 so nothing
			// is auto-approved for the child.
			var gate *bool
			var blockRules []db.TaskInterceptRuleInput
			var callerID int64
			if scope, ok := intercept.TargetScopeFromContext(ctx); ok {
				if id, err := strconv.ParseInt(scope.TaskID, 10, 64); err == nil && id > 0 {
					callerID = id
				}
				if scope.Enabled != nil && scope.Enabled() {
					on := true
					gate = &on
					if callerID > 0 {
						block, _, err := s.m.Assets().TaskInterceptRulesSplit(callerID)
						if err != nil {
							return actool.Errorf("read the block rules of the calling task: " + err.Error()), nil
						}
						for _, r := range block {
							blockRules = append(blockRules, db.TaskInterceptRuleInput{Enabled: r.Enabled, Action: r.Action, Kind: r.Kind, Pattern: r.Pattern, Note: r.Note})
						}
					}
				}
			}
			var parentTask *Task
			if a.ParentRef != "" {
				if pt, ok := s.m.Task(a.ParentRef); ok {
					parentTask = pt
				}
			}
			if parentTask == nil && callerID > 0 {
				if pt, ok := s.m.Task(strconv.FormatInt(callerID, 10)); ok {
					parentTask = pt
				}
			}
			mode := strings.TrimSpace(a.EngagementMode)
			if mode != "" && !db.ValidEngagementMode(mode) {
				return actool.Errorf("engagement_mode must be hunt, deepen, or audit"), nil
			}
			if mode == "" && parentTask != nil {
				mode = db.NormalizeEngagementMode(parentTask.EngagementMode)
			}
			catID := a.CategoryID
			if catID == nil && parentTask != nil {
				lc := parentTask.lifecycleSnapshot()
				catID = cloneInt64Ptr(lc.CategoryID)
			}
			t, err := s.m.CreateTaskWithOptions(a.Description, a.Goal, db.TaskCreateOptions{
				RequireInitialization:   true,
				CategoryID:              catID,
				EngagementMode:          mode,
				SourceTaskIDs:           sourceIDs,
				CompanyIDs:              companyIDs,
				CompanyScopeByAgent:     true,
				CompanyScopeCallerID:    callerID,
				CollectionIDs:           collectionIDs,
				CollectionScopeByAgent:  true,
				CollectionScopeCallerID: callerID,
				LLMProfileIDs:           llmIDs,
				TimeoutSeconds:          a.TimeoutSeconds,
				PlanHeartbeatSeconds:    a.PlanHeartbeatSeconds,
				InterceptRules:          blockRules,
				TargetGate:              gate,
			})
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if a.ParentRef != "" {
				t.ParentRef = a.ParentRef
				if id, e := strconv.ParseInt(t.ID, 10, 64); e == nil {
					_ = s.m.PG().SetParentRef(id, a.ParentRef)
				}
			}
			// Shared post-create flow: HTTP task creation (server.go createTask) reuses this same launchTask:
			// seed + a visibly-in-background goal decomposition (round 0 / LLM steps / per-goal) + engine.Run.
			// seed_first_intent defaults to false (the standard plan-then-execute flow); simple tasks may enable it to issue one work test directly.
			s.launchTask(t, a.Description+" "+a.Goal, a.SeedFirstIntent)
			return actool.Text(fmt.Sprintf("task created: %s", t.ID)), nil
		})
}

func (s *Server) toolPauseTask() actool.CoreTool {
	return wrTool("pause_task", "Pause the given task by stopping its active planner and worker loops while preserving all graph progress and artifacts. Reversible via operator resume or adding a new goal with set_goals.",
		objSchema(map[string]any{"task_id": strParam("the id of the task to pause")}, "task_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				TaskID string `json:"task_id"`
			}
			_ = json.Unmarshal(in, &a)
			t, ok := s.m.Task(a.TaskID)
			if !ok {
				return actool.Errorf("task not found: " + a.TaskID), nil
			}
			if _, err := s.applyTaskControlWithCause(t, "pause", agent.AbortPausedByOrchestrator); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("task paused: " + a.TaskID), nil
		})
}

func (s *Server) toolGetTaskGraph() actool.CoreTool {
	return roTool("get_task_graph", "Read the exploration-graph overview of the given task (same as graph_overview: asset counts / frontier / findings / coverage etc.), selecting the task via task_id.",
		objSchema(map[string]any{"task_id": strParam("task id")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).GraphOverviewTool)
		})
}

func (s *Server) toolGetTaskBlackboard() actool.CoreTool {
	return roTool("get_task_blackboard",
		"Inspect shared V3 task blackboard state (capability_handles, open_leads, cooled_off_dead_ends, and task_credentials with plaintext credentials). task_id defaults to the active/source task when omitted.",
		objSchema(map[string]any{
			"task_id": map[string]any{"type": "integer", "description": "Task ID (optional when called within a task or linked finding session)"},
			"section": map[string]any{"type": "string", "enum": []string{"all", "handles", "leads", "dead_ends", "credentials"}, "description": "Blackboard section filter (default: all)"},
			"limit":   map[string]any{"type": "integer", "description": "Max items per section (default 20, max 50)"},
		}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if s == nil || s.m == nil || s.m.pg == nil {
				return actool.Errorf("database unavailable"), nil
			}
			var a struct {
				TaskID  json.RawMessage `json:"task_id"`
				Section string          `json:"section"`
				Limit   int             `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			tid := parseProfileID(a.TaskID)
			if tid <= 0 {
				if ri := agent.RunInfoFrom(ctx); ri.TaskID > 0 {
					tid = ri.TaskID
				} else if src := agent.SourceTasksFrom(ctx); len(src) == 1 && src[0] > 0 {
					tid = src[0]
				}
			}
			if tid <= 0 {
				return actool.Errorf("task_id is required when not running inside a single task context"), nil
			}
			sec := strings.ToLower(strings.TrimSpace(a.Section))
			if sec == "" {
				sec = "all"
			}
			limit := a.Limit
			if limit <= 0 {
				limit = 20
			} else if limit > 50 {
				limit = 50
			}
			pg := s.m.pg
			out := map[string]any{"task_id": tid, "section": sec}

			if sec == "all" || sec == "handles" {
				handles, herr := pg.ListCapabilityHandles(tid, true)
				if herr == nil {
					if len(handles) > limit {
						handles = handles[:limit]
					}
					hList := make([]map[string]any, 0, len(handles))
					for _, h := range handles {
						hList = append(hList, map[string]any{
							"id":                h.ID,
							"task_id":           h.TaskID,
							"kind":              h.Kind,
							"label":             h.Label,
							"target_scope":      h.TargetScope,
							"liveness":          h.Liveness,
							"secret_plain":      h.SecretPlain,
							"secret_masked":     h.SecretMasked,
							"capabilities":      h.Capabilities,
							"source_finding_id": h.SourceFindingID,
						})
					}
					out["capability_handles"] = hList
				}
			}
			if sec == "all" || sec == "leads" {
				if leads, lerr := pg.ListExplorationLeads(tid, "open", limit); lerr == nil {
					out["open_leads"] = leads
				}
			}
			if sec == "all" || sec == "dead_ends" {
				if des, derr := pg.ListDeadEnds(tid, true, limit); derr == nil {
					out["cooled_off_dead_ends"] = des
				}
			}
			if sec == "all" || sec == "credentials" {
				if creds, cerr := pg.TaskCredentials(tid); cerr == nil {
					if len(creds) > limit {
						creds = creds[:limit]
					}
					cList := make([]map[string]any, 0, len(creds))
					for _, c := range creds {
						m := map[string]any{
							"id":           c.ID,
							"domain":       c.Domain,
							"username":     c.Username,
							"password":     c.Password,
							"source":       c.Source,
							"has_password": c.Password != "",
						}
						if c.Note != "" {
							m["note"] = c.Note
						}
						cList = append(cList, m)
					}
					out["task_credentials"] = cList
				}
			}
			return jsonResult(out)
		})
}

func (s *Server) toolListTaskFindings() actool.CoreTool {
	return roTool("list_task_findings", "Read the confirmed weaknesses of the given task (with flags/PoCs; each carries id/task_id/intent_id/vulnclass/severity/summary/status), selecting the task via task_id.",
		objSchema(map[string]any{"task_id": strParam("task id")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).ListFindingsTool)
		})
}

func (s *Server) toolAddHint() actool.CoreTool {
	return wrTool("add_task_hint", "Inject a strategic hint into the given task (that task's planner will read it when generating intents next round).\n"+
		"★Batch first: submit several hints at once in the hints array (returns an ids array, same length and order as hints, failed entries id=0); for a single hint, omit hints and pass the top-level text directly.",
		objSchema(map[string]any{
			"task_id":      strParam("task id"),
			"hints":        map[string]any{"type": "array", "description": "[Prefer this] Array of hints; each element has the same fields as the top level (text/asset_ids/traffic_refs).", "items": objSchema(map[string]any{"text": strParam("hint text"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "traffic_refs": agent.HintTrafficSchema()})},
			"text":         strParam("[single] hint text"),
			"traffic_refs": agent.HintTrafficSchema(),
			"asset_ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "anchored asset ids (optional, 0/1/many; asset ids within that task)"},
		}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).AddHintTool)
		})
}

func (s *Server) toolGetWorkerTrace() actool.CoreTool {
	return roTool("get_task_worker_trace",
		"View how one work (intent) in the given task ran: get_task_worker_trace(task_id, intent_id) shows step summaries; then pass step_ids=[...] to fetch the full content of those steps (at most 5 per call; passing more returns only the first 5).",
		objSchema(map[string]any{
			"task_id":   strParam("task id"),
			"intent_id": map[string]any{"type": "integer", "description": "intent id (the work within that task)"},
			"step_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "optional: step ids to fetch full content for (at most 5 per call; passing more returns only the first 5, the rest are listed in omitted_step_ids)"},
		}, "task_id", "intent_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).GetWorkerTraceTool)
		})
}

func (s *Server) toolListWorkerTraces() actool.CoreTool {
	return roTool("list_task_worker_traces", "List which works (intents) have run in the given task + each one's step count, to find which works are worth reviewing (then use get_task_worker_trace).",
		objSchema(map[string]any{"task_id": strParam("task id")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).ListWorkerTracesTool)
		})
}

func (s *Server) toolSearchWorkerTraces() actool.CoreTool {
	return roTool("search_task_worker_traces", "Search the execution traces of all works in the given task by keyword (returns matching step summaries + intent_id).",
		objSchema(map[string]any{"task_id": strParam("task id"), "q": strParam("search keyword")}, "task_id", "q"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).SearchWorkerTracesTool)
		})
}

func (s *Server) toolGetTaskNodeDetail() actool.CoreTool {
	return roTool("get_task_node_detail",
		"Read the full content of one exploration-graph node in the given task (finding/fact/intent/goal: summary + details/evidence/PoC). id is the exploration node id (e.g. as returned by report_finding, or the id in list_task_findings). Use it to fetch a weakness's full evidence before writing its report.",
		objSchema(map[string]any{
			"task_id": strParam("task id"),
			"id":      map[string]any{"type": "integer", "description": "exploration-graph node id (not an asset id)"},
		}, "task_id", "id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).NodeDetailTool)
		})
}

// toolUpdateFindingReport writes/overwrites a finding's detailed Markdown report.
// finding_id is the id report_finding returned ("finding recorded: <id>", the
// finding node id). The write is keyed by node_id, so ownership comes from the
// run's task (RunInfo / SourceTasks), never the arguments: only the finding's
// own task may write it, inherited findings stay read-only, and an unknown
// caller task fails closed.
func (s *Server) toolUpdateFindingReport() actool.CoreTool {
	return wrTool("update_finding_report",
		"Write/update the [detailed report] of a registered weakness (full Markdown text, replaces the old content wholesale). Pass as finding_id the id report_finding returned (the number in \"finding recorded: <id>\"). A report should cover: weakness overview, impact and harm, reproduction steps, evidence/PoC, and fix recommendations.",
		objSchema(map[string]any{
			"finding_id":       map[string]any{"type": "integer", "description": "destination weakness id (the id returned by report_finding)"},
			"report":           strParam("full report text, Markdown format"),
			"evidence_version": map[string]any{"type": "integer", "description": "evidence version returned by get_finding_traffic; prevents the report from overwriting newer evidence changes"},
			"poe_level":        map[string]any{"type": "integer", "description": "proof level 0-4: 1 error/timing/response variation, 2 structural manipulation, 3 actual data extracted, 4 critical impact. L3 is the minimum for verified. Omit or 0 when not proven."},
			"evidence_quotes":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "exact lines copied from a bound proof/verification response body (get_finding_traffic). Never from memory; the server checks each one verbatim after whitespace normalization."},
		}, "finding_id", "report"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				EvidenceVersion *int64          `json:"evidence_version"`
				FindingID       json.RawMessage `json:"finding_id"`
				Report          string          `json:"report"`
				PoELevel        *int            `json:"poe_level"`
				EvidenceQuotes  []string        `json:"evidence_quotes"`
			}
			_ = json.Unmarshal(in, &a)
			nodeID := parseProfileID(a.FindingID) // reuses the "number or numeric string" parser
			if nodeID <= 0 {
				return actool.Errorf("invalid finding_id"), nil
			}
			poe := 0
			if a.PoELevel != nil {
				poe = *a.PoELevel
			}
			if poe < 0 || poe > 4 {
				return actool.Errorf(fmt.Sprintf("invalid poe_level %d (want 0-4)", poe)), nil
			}
			notFound := actool.Errorf(fmt.Sprintf("no weakness record found for finding_id=%d (register it with report_finding first)", nodeID))
			findingID, err := s.m.pg.FindingIDByNodeID(nodeID)
			if errors.Is(err, sql.ErrNoRows) {
				return notFound, nil
			}
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			// The write below is keyed by node id and task-agnostic; refuse it
			// unless the finding belongs to the caller's task (the source task
			// of this run). Inherited findings stay read-only here as in the
			// traffic tools, and an unknown caller task fails closed.
			finding, err := s.m.pg.GetFinding(findingID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if finding == nil {
				return notFound, nil
			}
			if err := s.findingReportWritableByCaller(ctx, finding); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			// Check the captured version first, then commit the report and its
			// assessment under one guard. A concurrent edit invalidates both.
			status, note := s.assessFindingVerification(ctx, findingID, poe, a.EvidenceQuotes)
			applied, err := s.m.pg.SaveAssessedReport(ctx, finding, a.Report, a.EvidenceVersion, status, poe, note)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if !applied {
				return actool.Text(fmt.Sprintf("finding %d report updated. Quote check %s recorded separately. Independent assessment retained.", nodeID, status)), nil
			}
			msg := fmt.Sprintf("finding %d report updated (%d chars)\nverification: %s", nodeID, len(a.Report), status)
			if status == db.VerificationVerified {
				msg += fmt.Sprintf(" (POE L%d)", poe)
			} else {
				msg += " - " + note + "\nwarning: the report is saved but the finding is not verified. To reach verified, declare poe_level 3 or 4 and pass exact quotes copied from a bound proof/verification response body."
			}
			return actool.Text(msg), nil
		})
}

// deriveTaskStatus mirrors listTasks' status derivation for the list_tasks tool.
func (s *Server) deriveTaskStatus(t *Task) string {
	lifecycle := t.lifecycleSnapshot()
	switch {
	case isTerminalStatus(lifecycle.Status):
		return lifecycle.Status
	case lifecycle.Paused || s.engine.IsPaused(t.ID):
		return "paused"
	case s.engine.ReadyFor(t) && s.engine.Started(t.ID):
		return "running"
	}
	return "created"
}

// orchestrationToolSeeds seeds the cross-task tools into the tools table so they
// are bindable per-agent (default: bound to nobody — opt-in for orchestration
// agents). First-insert only, like the traffic seeds.
func (s *Server) seedOrchestrationTools() {
	// task-op + platform tools default-bind to the built-in Auto agent (it exists to
	// operate the platform). SeedTool takes effect on first insert; rows already seeded in old DBs get the binding backfilled by seedAutoDefaultBindings.
	autoAgents, _ := json.Marshal([]string{"auto"})
	for _, t := range s.orchestrationTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings := autoAgents
		if t.Name() == "bind_finding_traffic" {
			bindings = json.RawMessage(`["reporter"]`)
		} else if t.Name() == "get_task_blackboard" {
			bindings = json.RawMessage(`["auto","planner","worker","mainagent"]`)
		}
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, bindings)
	}
	for _, t := range s.platformTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings := autoAgents
		if t.Name() == "mcp_status" {
			// health visibility is for the executor; other agents opt in
			bindings = json.RawMessage(`["worker"]`)
		}
		if t.Name() == "ask_operator" {
			// operator input requests are an executor concern (captcha/OTP walls)
			bindings = json.RawMessage(`["worker","pentest"]`)
		}
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, bindings)
	}
	{
		st := s.toolShodanQuery()
		schema, _ := json.Marshal(st.InputSchema())
		bindings := json.RawMessage(`["worker","planner"]`)
		_ = s.m.PG().SeedTool(st.Name(), st.Description(), schema, bindings)
	}
	{
		ft := s.toolFofaQuery()
		schema, _ := json.Marshal(ft.InputSchema())
		bindings := json.RawMessage(`[]`)
		_ = s.m.PG().SeedTool(ft.Name(), ft.Description(), schema, bindings)
	}
	{
		vt := s.toolRunVerifier()
		schema, _ := json.Marshal(vt.InputSchema())
		bindings := json.RawMessage(`["worker"]`)
		_ = s.m.PG().SeedTool(vt.Name(), vt.Description(), schema, bindings)
	}
	for _, rt := range []actool.CoreTool{s.toolJSHarvest(), s.toolMPASpider(), s.toolWaybackCDX()} {
		schema, _ := json.Marshal(rt.InputSchema())
		// Skill-gated by api-recon: bound to the executors, schema withheld until
		// the skill loads.
		bindings := json.RawMessage(`["worker","pentest"]`)
		_ = s.m.PG().SeedTool(rt.Name(), rt.Description(), schema, bindings)
	}
	{
		gt := s.toolReportCapabilityGap()
		schema, _ := json.Marshal(gt.InputSchema())
		bindings := json.RawMessage(`["worker","planner"]`)
		_ = s.m.PG().SeedTool(gt.Name(), gt.Description(), schema, bindings)
	}
	for _, dt := range []actool.CoreTool{s.toolListAgents(), s.toolDelegate()} {
		schema, _ := json.Marshal(dt.InputSchema())
		bindings := json.RawMessage(`["auto"]`)
		if dt.Name() != "list_agents" {
			bindings = json.RawMessage(`[]`)
		}
		_ = s.m.PG().SeedTool(dt.Name(), dt.Description(), schema, bindings)
	}
	for _, bt := range []actool.CoreTool{s.toolGenerateActionReport(), s.toolSyncTaskBriefing()} {
		schema, _ := json.Marshal(bt.InputSchema())
		bindings := json.RawMessage(`["auto","reporter"]`)
		if bt.Name() == "sync_task_briefing" {
			bindings = json.RawMessage(`[]`)
		}
		_ = s.m.PG().SeedTool(bt.Name(), bt.Description(), schema, bindings)
	}
	for _, mt := range []actool.CoreTool{s.toolMemorySearch(), s.toolMemoryRecord()} {
		schema, _ := json.Marshal(mt.InputSchema())
		bindings := json.RawMessage(`["worker","planner","pentest"]`)
		_ = s.m.PG().SeedTool(mt.Name(), mt.Description(), schema, bindings)
	}
	s.seedMemoryToolBindings()
	s.refreshBuiltinToolSchemas()
	s.seedAutoDefaultBindings()
	s.seedAutoGoalConstraintBindings()
	s.seedPlannerDefaultBindings()
	s.seedPlannerListAssetsBinding()
	s.seedCompanyScopeRebind()
	s.seedWorkerReadToolsUnbind()  // list_facts/list_companies/list_worker_traces unbound from worker's defaults (one-time)
	s.seedWorkerReadbackRebind()   // repairs an old migration's wrong removal: re-binds search_all_worker_traces/get_worker_trace/node_detail back onto worker (one-time)
	s.seedTaskCredentialBindings() // save/list_task_credential onto worker + assessment (one-time, #3)
	s.healListTaskCredentialsSchema()
	s.seedAutoReportFindingBinding()
	s.unbindGoalMetDefault()
	s.reseedGoalsPrompt()             // goals prompt gains the "extract operation constraints" step → old DBs append a new default version (one-time)
	s.reseedMainAgentPrompt()         // mainagent prompt updated to orchestration-only (no shell/file/HTTP tools) → old DBs append a new default version (one-time)
	s.reseedAutoPrompt()              // auto prompt hardened with explicit spawn_task(seed_first_intent=true) dispatch rules (one-time)
	s.reseedPlannerPrompt()           // planner prompt: rewrites the "zero intents" justification rules + adds quantitative acceptance checks (one-time)
	s.reseedWorkerPrompt()            // worker prompt: evidence quotes output lines only, the command goes in detail (one-time)
	s.seedReporterAgent()             // seeds the "report writer" agent + tool bindings + finding trigger (one-time)
	s.upgradeReporterTriggerMessage() // backfill migration for old DBs: makes the reporter send evidence_version back (one-time)
	s.seedBlackboardToolBinding()
	s.upgradeReporterPromptForLoot()
	s.upgradeMainAgentPromptForLootBlackboard()
	s.upgradePromptsForDeepPenetration()
	s.refreshBuiltinDefaultPrompts()
	s.seedFindingTrafficTools() // adds optional evidence params and read-only evidence tools, preserving user config
	s.seedFindingWorkflowTools()
	s.seedFindingVerificationSchema() // S1: poe_level / evidence_quotes on update_finding_report, added once per DB
	s.seedFindingEvidenceSchema()     // optional counterevidence / confidence_rationale on report_finding, added once per DB
	s.seedFactInputSchema()           // restore record_fact single/batch contracts
	s.seedFactSourceSchema()          // source enum on record_fact, added once per DB
	s.refreshRecordFactContract()     // record_fact publishes the current contract texts (one-time per flag)
	s.refreshRecordFactCompact()      // record_fact uses the compact description/schema texts (one-time)
	s.seedTaskScopeDescription()      // add_task_scope: "coverage scope, not enforced" replaces the authorization-boundary text
	s.seedReopenIntentBinding()       // reopen_intent: resume an interrupted intent in place (one-time)
	// Note: assessment's default tool bindings need no migration — BuiltinToolSeeds already seeds
	// list_assets/insert_assets/report_finding/list_findings/list_companies together with
	// assessment at fresh initialization (no old DBs exist in this project, so no migration).
}

// seedFactSourceSchema adds the source property (closed enum) to the record_fact
// schema of existing databases (SeedTool is first-insert only, and ToolResolve
// serves the stored schema, so without this the model would never see the enum).
// Idempotent: the property is added only when the stored schema lacks it, and user
// edits are preserved.
func (s *Server) seedFactSourceSchema() {
	for _, seed := range agent.BuiltinToolSeeds() {
		if seed.Key != "record_fact" {
			continue
		}
		raw, err := json.Marshal(seed.Schema)
		if err != nil {
			log.Printf("[facts] record_fact schema: %v", err)
			return
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return
		}
		var properties map[string]json.RawMessage
		if err := json.Unmarshal(obj["properties"], &properties); err != nil {
			return
		}
		// The source enum lives on the facts[] items (facts-only contract); the
		// top level has no fact fields any more.
		var facts map[string]json.RawMessage
		var items map[string]json.RawMessage
		var itemProps map[string]json.RawMessage
		if err := json.Unmarshal(properties["facts"], &facts); err != nil {
			return
		}
		if err := json.Unmarshal(facts["items"], &items); err != nil {
			return
		}
		if err := json.Unmarshal(items["properties"], &itemProps); err != nil || len(itemProps["source"]) == 0 {
			return
		}
		_, err = s.m.pg.Exec(`UPDATE tools SET schema=jsonb_set(schema,ARRAY['properties','facts','items','properties','source'],$1::jsonb,true),updated_at=now()
WHERE key='record_fact' AND system AND (schema->'properties'->'facts'->'items') ? 'properties'
  AND NOT(COALESCE(schema->'properties'->'facts'->'items'->'properties','{}'::jsonb) ? 'source')`, string(itemProps["source"]))
		if err != nil {
			log.Printf("[facts] upgrade record_fact.source: %v", err)
		}
		return
	}
}

// oldTaskScopeDescription is the add_task_scope description as seeded up to commit
// 0dc8bdf, which called task_scope the task's authorization boundary. Kept verbatim:
// seedTaskScopeDescription replaces only a row that still holds exactly this text.
const oldTaskScopeDescription = "Add test scope to [this task] — this is the task's authorization boundary, and also the denominator of asset test coverage.\n" +
	"Supported kinds: company (all assets under the company) / root_domain (a whole root domain, including all subdomains) / subdomain (a single precise subdomain) / ip / cidr / icp / keyword.\n" +
	"Note: hosts a worker touches one by one are [automatically] added to the scope by the system (precise subdomains); this tool is for [deliberate widening] — pulling in a whole root domain / whole company, or adding a specific subdomain/IP.\n" +
	"value: for company pass the company name or id (the company must already exist); for root_domain/subdomain pass a domain; for ip/cidr pass an IP or range; for icp/keyword pass an ICP number or company keyword.\n" +
	"Always give reason explaining the basis (auditable). Use the entries array for multiple entries."

// seedTaskScopeDescription brings the add_task_scope description of existing
// databases to the code text (SeedTool is first-insert only, and ToolResolve serves
// the stored description, so without this the model would keep reading
// "authorization boundary"). Idempotent: only a system row still holding the old
// seeded text is replaced; an absent row or an operator-edited text is left alone.
func (s *Server) seedTaskScopeDescription() {
	for _, seed := range agent.BuiltinToolSeeds() {
		if seed.Key != "add_task_scope" {
			continue
		}
		previousCoverageDescription := strings.Replace(seed.Desc,
			"it is the denominator of asset test coverage; this tool does not grant network access. In Docker mode the proxy enforces operator-approved scope; use network_access for a network approval request.",
			"it is the denominator of asset test coverage; nothing blocks a tool call outside it.", 1)
		_, err := s.m.pg.Exec(`UPDATE tools SET description=$1,updated_at=now()
WHERE key='add_task_scope' AND system AND description IN ($2,$3)`, seed.Desc, oldTaskScopeDescription, previousCoverageDescription)
		if err != nil {
			log.Printf("[tools] upgrade add_task_scope description: %v", err)
		}
		return
	}
}

// seedReopenIntentBinding inserts the reopen_intent tool row on existing DBs and
// binds it to the planner (one-time). SeedTool is first-insert only, so a new
// built-in tool never reaches an old database without this.
func (s *Server) seedReopenIntentBinding() {
	const flag = "reopen_intent_binding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, seed := range agent.BuiltinToolSeeds() {
		if seed.Key != "reopen_intent" {
			continue
		}
		schema, _ := json.Marshal(seed.Schema)
		agents, _ := json.Marshal(seed.Agents)
		if err := s.m.pg.SeedTool(seed.Key, seed.Desc, schema, agents); err != nil {
			log.Printf("[tools] seed %s failed: %v", seed.Key, err)
			return
		}
		_ = s.m.pg.SetSetting(flag, "true")
		return
	}
}

// refreshBuiltinToolSchemas propagates code schema/description changes on the
// orchestration + platform tools into already-seeded rows ONCE per version flag —
// SeedTool is first-insert-only, so a new param (e.g. spawn_task's llm_profile) never
// reaches an old DB otherwise. Preserves each tool's agent binding + enabled flag.
// Bump the flag whenever these tools' schemas/descriptions change in code.
func (s *Server) refreshBuiltinToolSchemas() {
	const flag = "tool_schema_refresh_v12_efficiency"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	tools := append(s.orchestrationTools(), s.platformTools()...)
	tools = append(tools, s.lootVerifierTools()...)
	for _, t := range tools {
		schema, _ := json.Marshal(t.InputSchema())
		if err := s.m.pg.RefreshToolDefaults(t.Name(), t.Description(), schema); err != nil {
			log.Printf("[tools] refresh %s schema failed: %v", t.Name(), err)
		}
	}
	// Also refresh some built-in agent tools to the code defaults:
	//   - goal_met: the description seeded in old DBs carries the misleading "end this planning round", making the planner treat it as
	//     a way to "end an empty round" and wrongly declare the whole task done right after start.
	//   - insert_assets: new related param (marks whether the asset relates to the current task and decides whether it counts toward coverage),
	//     SeedTool is first-insert-only, so schemas already seeded in old DBs would otherwise miss this new param.
	//   - list_facts: now paginated with new limit/before/q params; the empty schema already seeded in old DBs would otherwise
	//     show "no parameters" on the tools page, and the model would never see those param descriptions.
	refreshBuiltin := map[string]bool{
		"goal_met":              true,
		"insert_assets":         true,
		"list_facts":            true,
		"report_finding":        true,
		"record_coverage":       true,
		"set_goals":             true,
		"add_intent":            true,
		"list_untested_assets":  true,
		"emit_lead":             true,
		"submit_intent_handoff": true,
		"update_finding_intel":  true,
	}
	for _, sd := range agent.BuiltinToolSeeds() {
		if sd.Key == "record_fact" {
			legacyDesc, _, _ := agent.RecordFactLegacyDescriptions()
			if row, rerr := s.m.pg.GetTool("record_fact"); rerr == nil && row != nil && row.System && slices.Contains(legacyDesc, row.Description) {
				schema, _ := json.Marshal(sd.Schema)
				if err := s.m.pg.RefreshToolDefaults(sd.Key, sd.Desc, schema); err != nil {
					log.Printf("[tools] refresh record_fact desc failed: %v", err)
				}
			}
			continue
		}
		if !refreshBuiltin[sd.Key] {
			continue
		}
		schema, _ := json.Marshal(sd.Schema)
		if err := s.m.pg.RefreshToolDefaults(sd.Key, sd.Desc, schema); err != nil {
			log.Printf("[tools] refresh %s desc failed: %v", sd.Key, err)
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
	log.Printf("[tools] refreshed orchestration/platform tool schemas to code defaults (one-time)")
}

// unbindGoalMetDefault removes goal_met's default "planner" binding ONCE (guarded by
// a settings flag), so existing DBs match the new default of NO agent. goal_met bypasses
// per-goal prove_goal to declare the whole task done — powerful/risky and redundant with
// the prove_goal→auto-complete path — so it ships unbound; users can re-bind it per agent
// in the UI. A user's own binding to another agent is untouched (we only strip planner).
func (s *Server) unbindGoalMetDefault() {
	const flag = "goal_met_unbind_default_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("planner", "goal_met"); err != nil {
		log.Printf("[tools] failed to unbind goal_met from planner: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// reseedGoalsPrompt refreshes the goals decomposer's prompt to [the current code default] — the default body gained the step
// "extract operation constraints (set_constraints) before decomposing goals", and SeedPromptIfEmpty is first-insert-only, so old DBs
// with an existing version 1 never got it. Here we use version management to [append a new version] and switch to it (ResetPromptToDefault),
// old versions stay in history, and users who customized can recover from the version record. settings flag guard → done only once;
// bump this flag whenever the default changes again. Fresh DBs need nothing (SeedPromptIfEmpty already seeds the latest default).
func (s *Server) reseedGoalsPrompt() {
	const flag = "goals_prompt_constraint_step_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // attempt only once regardless of outcome
	a, err := s.m.pg.GetAgentByKey("goals")
	if err != nil || a == nil {
		return // fresh DB without agent rows yet: seedPrompts seeds the latest default directly, this migration is unnecessary
	}
	tmpl := agent.BuiltinPromptSeeds()["goals"]
	if tmpl == "" {
		return
	}
	// Fresh DB: seedPrompts already seeded the latest default → the current version equals the code default, no duplicate version needed.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] failed to refresh goals prompt to the new default: %v", err)
		return
	}
	log.Printf("[prompts] goals prompt: appended a new default version (adds the extract-constraints step, one-time)")
}

// reseedMainAgentPrompt refreshes the mainagent prompt to [the current code default] — the default body gained the guidance "after all goals are
// met, when injecting an intent directly via add_intent, ask the human whether to register it as a formal goal", and SeedPromptIfEmpty is first-insert
// only, so versions already in old DBs never got it. Version management [appends a new version] and switches to it (ResetPromptToDefault); old versions stay
// in history, and users who customized can recover from the version record. settings flag guard → done only once. Fresh DBs need nothing
// (SeedPromptIfEmpty already seeds the latest default). Structurally identical to reseedGoalsPrompt.
func (s *Server) reseedMainAgentPrompt() {
	const flag = "mainagent_prompt_orchestrator_v2"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // attempt only once regardless of outcome
	a, err := s.m.pg.GetAgentByKey("mainagent")
	if err != nil || a == nil {
		return // fresh DB without agent rows yet: seedPrompts seeds the latest default directly, this migration is unnecessary
	}
	tmpl := agent.BuiltinPromptSeeds()["mainagent"]
	if tmpl == "" {
		return
	}
	// Fresh DB: seedPrompts already seeded the latest default → the current version equals the code default, no duplicate version needed.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] failed to refresh mainagent prompt to the new default: %v", err)
		return
	}
	log.Printf("[prompts] mainagent prompt: appended a new default version (orchestration-only rules, one-time)")
}

// reseedAutoPrompt refreshes the Auto agent prompt to the hardened orchestration
// default on existing DBs (once per flag; old versions remain in prompt history).
func (s *Server) reseedAutoPrompt() {
	const flag = "auto_prompt_orchestrator_v2"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }()
	a, err := s.m.pg.GetAgentByKey("auto")
	if err != nil || a == nil {
		return
	}
	tmpl := agent.BuiltinPromptSeeds()["auto"]
	if tmpl == "" {
		return
	}
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] failed to refresh auto prompt to the new default: %v", err)
		return
	}
	log.Printf("[prompts] auto prompt: appended a new default version (explicit dispatch rules, one-time)")
}

// reseedPlannerPrompt refreshes the planner prompt to [the current code default] — the default body was slimmed down and "restraint" demoted to
// dedup-only, adding "depth over coverage" and the "hard floor: with unmet goals and no running intents, output is mandatory", and bounding the re-check of negative conclusions.
// Bump the flag below (currently v2) whenever the default changes materially so existing old DBs refresh once more. SeedPromptIfEmpty is first-insert-only; versions already in old DBs never got it, so version management
// [appends a new version] and switches to it (ResetPromptToDefault); old versions stay in history, and users who customized can recover from the version record.
// settings flag guard → done only once. Fresh DBs need nothing (SeedPromptIfEmpty already seeds the latest default). Structurally identical to
// reseedGoalsPrompt.
func (s *Server) reseedPlannerPrompt() {
	const flag = "planner_prompt_compact_realistic_v2"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // attempt only once regardless of outcome
	a, err := s.m.pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		return // fresh DB without agent rows yet: seedPrompts seeds the latest default directly, this migration is unnecessary
	}
	tmpl := agent.BuiltinPromptSeeds()["planner"]
	if tmpl == "" {
		return
	}
	// Fresh DB: seedPrompts already seeded the latest default → the current version equals the code default, no duplicate version needed.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] failed to refresh planner prompt to the new default: %v", err)
		return
	}
	log.Printf("[prompts] planner prompt: appended a new default version (slimmed rework + restraint demoted to dedup + depth-first + bounded negative re-checks, one-time)")
}

// reseedWorkerPrompt refreshes the worker prompt to [the current code default] — the record_fact section of the default body dropped the whole "for negative conclusions,
// write observations + tentative readings" sentence and decoupled confidence (observed/inferred) from "whether this intent's options are exhausted" (these easily mislead the planner),
// and tightened per-item facts arrays to the rare exception of "fully independent of each other, impossible to merge". v5: evidence quotes output lines only
// and the command goes in detail, matching the provenance check. Bump the flag so existing old DBs refresh once more.
// SeedPromptIfEmpty is first-insert-only; versions already in old DBs never got it, so version management [appends a new version] and switches to it; old versions stay in history and can be recovered.
// settings flag guard → done only once. Fresh DBs need nothing. Structurally identical to reseedGoalsPrompt.
func (s *Server) reseedWorkerPrompt() {
	const flag = "worker_prompt_compact_v5"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // attempt only once regardless of outcome
	a, err := s.m.pg.GetAgentByKey("worker")
	if err != nil || a == nil {
		return // fresh DB without agent rows yet: seedPrompts seeds the latest default directly, this migration is unnecessary
	}
	tmpl := agent.BuiltinPromptSeeds()["worker"]
	if tmpl == "" {
		return
	}
	// Fresh DB: seedPrompts already seeded the latest default → the current version equals the code default, no duplicate version needed.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] failed to refresh worker prompt to the new default: %v", err)
		return
	}
	log.Printf("[prompts] worker prompt: appended a new default version (evidence quotes output lines only, the command goes in detail, one-time)")
}

// reporterToolCallMessage must unconditionally require reading get_finding_traffic once before writing the report.
// That tool is read-only and "does not depend on the capture switch": manually bound evidence is readable whether auto-binding is on or off. If this said
// "read only when auto-binding is enabled", with the default-off config the reporter would not pass evidence_version,
// SetFindingReportVersionByNodeID would then write -1 with legacy semantics, and the weakness details and Markdown export
// would be stuck on "evidence changed, report needs updating" forever, with no UI entry able to clear it.
const reporterToolCallMessage = "A weakness was just registered via report_finding. Read finding_id (the standalone weakness record ID) and finding_node_id (the exploration node ID) from the returned JSON, " +
	"then read the current evidence list and its version with get_finding_traffic(finding_id) first (an empty list is normal — write the report as usual); " +
	"if your run instructions enable auto-binding, verify and associate this weakness's traffic before reading. Use finding_node_id for node details." +
	"Finally call update_finding_report(finding_id=finding_node_id, report, evidence_version=the version actually read) to save; " +
	"evidence_version must be passed, or the report will be permanently marked as needing an update. Do not mix up the two kinds of id."

// Legacy trigger message (0.3.8 and earlier). Only records still matching it verbatim are migrated/overwritten; user-modified ones stay as-is.
const reporterToolCallMessageV1 = "A weakness was just registered via report_finding. Take finding_id out of the trigger context" +
	" (the number in the tool's returned \"finding recorded: <id>\") and the task id, write that weakness's detailed report per your duties," +
	" and finally call update_finding_report(finding_id, report) to save it."

// upgradeReporterTriggerMessage refreshes reporter trigger messages that still carry the default copy in old DBs to the new version.
// seedReporterAgent is guarded by reporter_agent_seed_v1 and only writes the trigger when creating the agent, so
// upgraded DBs never got the new copy — seedFindingTrafficTools backfilled the tool schema with
// evidence_version, but nothing told the reporter to use it. One-time, and it only overwrites unmodified copy.
func (s *Server) upgradeReporterTriggerMessage() {
	const flag = "reporter_trigger_evidence_version_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // attempt once
	triggers, err := s.m.pg.ListTriggersFor("reporter")
	if err != nil {
		log.Printf("[reporter] failed to read triggers: %v", err)
		return
	}
	for _, t := range triggers {
		if !t.OnToolCall || t.ToolCallMessage != reporterToolCallMessageV1 {
			continue // user-modified or not a finding trigger — leave it alone.
		}
		t.ToolCallMessage = reporterToolCallMessage
		if err := s.m.pg.UpdateTrigger(t); err != nil {
			log.Printf("[reporter] failed to upgrade trigger message: %v", err)
			return
		}
		log.Printf("[reporter] trigger message upgraded to read and return evidence_version")
	}
}

// seedReporterAgent presets a "report writer" custom agent (builtin=false, editable/deletable in the UI):
// it binds update_finding_report + the task-query tools and carries a trigger that fires "whenever report_finding is called"
// — every registered weakness wakes it to write the detailed report. One-time (settings flag guard): once the user deletes it, it is never recreated.
// Dependency: the orchestration tools were seeded via SeedTool just above this function, so the binding can attach.
func (s *Server) seedReporterAgent() {
	const flag = "reporter_agent_seed_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // attempt only once regardless of outcome

	if exist, _ := s.m.pg.GetAgentByKey("reporter"); exist != nil {
		return // key already taken (user created it) — do not overwrite
	}
	a, err := s.m.pg.CreateAgent("reporter", "Report writer",
		"Detailed weakness report writing: triggers automatically when a weakness is found, fetches evidence and execution traces, then writes a Markdown report and writes it back.")
	if err != nil {
		log.Printf("[reporter] failed to create agent: %v", err)
		return
	}
	if err := s.m.pg.SeedPromptIfEmpty(a.ID, agent.ReporterDefaultPrompt); err != nil {
		log.Printf("[reporter] seed prompt failed: %v", err)
	}
	// Trigger run policy: parallel + none — one report per weakness, several findings concurrently each writing its own.
	// merge must be none: otherwise (default all) a wave of findings merges into one run and parallelism is pointless.
	// maxParallel=5: at most 5 report sessions at once, avoiding a burst of too many LLM calls.
	if err := s.m.pg.SetAgentTriggerBehavior("reporter", "parallel", "none", 5); err != nil {
		log.Printf("[reporter] failed to set trigger run policy: %v", err)
	}
	// Bind the tools it needs: report writing + reading evidence/execution traces/situation.
	if err := s.m.pg.AddAgentToToolBinding("reporter", []string{
		"update_finding_report", "get_task_node_detail", "list_task_findings",
		"get_task_worker_trace", "list_task_worker_traces", "search_task_worker_traces",
		"get_task_graph",
	}); err != nil {
		log.Printf("[reporter] failed to bind tools: %v", err)
	}
	// Trigger: fires whenever report_finding is called (the tool returns "finding recorded: <id>" carrying the finding_id,
	// and the task id is also in the trigger message).
	if _, err := s.m.pg.CreateTrigger(&db.AgentTrigger{
		AgentKey:        "reporter",
		Enabled:         true,
		OnToolCall:      true,
		ToolNames:       []string{"report_finding"},
		ToolCallMessage: reporterToolCallMessage,
	}); err != nil {
		log.Printf("[reporter] failed to create trigger: %v", err)
	}
	log.Printf("[reporter] seeded the 'report writer' agent + finding trigger")
}

func (s *Server) seedBlackboardToolBinding() {
	const flag = "blackboard_tool_linkage_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, agentKey := range []string{"auto", "planner", "worker", "mainagent"} {
		if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"get_task_blackboard"}); err != nil {
			log.Printf("[blackboard] bind tool for %s failed: %v", agentKey, err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

func (s *Server) upgradeReporterPromptForLoot() {
	const flag = "reporter_loot_intel_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }()
	a, err := s.m.pg.GetAgentByKey(db.ReporterAgentKey)
	if err != nil || a == nil {
		return
	}
	_ = s.m.pg.AddAgentToToolBinding(db.ReporterAgentKey, []string{"list_loot"})
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && (cur == "" || cur == agent.PreviousReporterDefaultPrompt) {
		if _, err := s.m.pg.ResetPromptToDefault(a.ID, agent.ReporterDefaultPrompt); err != nil {
			log.Printf("[reporter] upgrade prompt for loot failed: %v", err)
		}
	}
}

func (s *Server) upgradeMainAgentPromptForLootBlackboard() {
	const flag = "mainagent_prompt_loot_blackboard_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }()
	a, err := s.m.pg.GetAgentByKey("mainagent")
	if err != nil || a == nil {
		return
	}
	tmpl := agent.BuiltinPromptSeeds()["mainagent"]
	if tmpl == "" {
		return
	}
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && (cur == "" || cur == agent.PreviousMainAgentDefaultTmpl) {
		if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
			log.Printf("[mainagent] upgrade prompt for loot/blackboard failed: %v", err)
		}
	}
}

// upgradePromptsForDeepPenetration appends a new built-in default prompt version
// for planner, worker, and pentest ONCE on existing DBs ONLY when their active
// prompt is still empty or matches the previous built-in default verbatim.
func (s *Server) upgradePromptsForDeepPenetration() {
	const flag = "deep_penetration_prompts_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }()
	seeds := agent.BuiltinPromptSeeds()
	targets := []struct {
		key  string
		prev string
	}{
		{"planner", agent.PreviousPlannerDefaultTmpl},
		{"worker", agent.PreviousWorkerDefaultTmpl},
		{"pentest", agent.PreviousPentestDefaultTmpl},
	}
	for _, tgt := range targets {
		a, err := s.m.pg.GetAgentByKey(tgt.key)
		if err != nil || a == nil {
			continue
		}
		tmpl := seeds[tgt.key]
		if tmpl == "" {
			continue
		}
		cur, note, err := s.m.pg.CurrentPromptMeta(a.ID)
		if err != nil {
			continue
		}
		// Upgrade when the active prompt is empty, equals the immediately previous
		// code default, OR is still the untouched system-seeded default ("built-in
		// default") whose text drifted across several code versions. User-edited
		// prompts carry a different/empty note and are left alone.
		if cur == "" || cur == tgt.prev || (cur != tmpl && strings.TrimSpace(note) == "built-in default") {
			if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
				log.Printf("[%s] upgrade prompt for deep penetration failed: %v", tgt.key, err)
			}
		}
	}
}

// refreshBuiltinDefaultPrompts upgrades any built-in agent whose active prompt is
// still a system-managed default body (note "built-in default" or the system
// "restore to built-in default" action) to the current code default. Prompt edits
// are never touched. Runs once per flag so DBs seeded or restored by an older
// image don't stay stale across restarts.
func (s *Server) refreshBuiltinDefaultPrompts() {
	// v7: planner prompt lost its dangling "hard floor at the top" reference.
	const flag = "builtin_prompt_refresh_v7"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }()
	seeds := agent.BuiltinPromptSeeds()
	for key, tmpl := range seeds {
		if tmpl == "" {
			continue
		}
		a, err := s.m.pg.GetAgentByKey(key)
		if err != nil || a == nil {
			continue
		}
		cur, note, err := s.m.pg.CurrentPromptMeta(a.ID)
		if err != nil || cur == "" || cur == tmpl {
			continue
		}
		note = strings.TrimSpace(note)
		if note != "built-in default" && note != "restore to built-in default" {
			continue // user-edited prompt
		}
		if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
			log.Printf("[%s] refresh built-in default prompt failed: %v", key, err)
			continue
		}
		log.Printf("[prompts] refreshed %s built-in default prompt to current version", key)
	}
}

// seedAutoReportFindingBinding adds "auto" to report_finding's binding ONCE so
// conversation-context agents can call it without requiring an intent_id.
func (s *Server) seedAutoReportFindingBinding() {
	const flag = "auto_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("auto", []string{"report_finding"}); err != nil {
		log.Printf("[auto] report_finding default binding failed: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerDefaultBindings adds "planner" to report_finding's binding ONCE
// (guarded by a settings flag), so existing DBs — whose report_finding row was
// seeded as worker-only — also let the planner record findings. Fresh DBs already
// get it via PlannerTools(); this only backfills without overriding a user unbind.
func (s *Server) seedPlannerDefaultBindings() {
	const flag = "planner_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"report_finding"}); err != nil {
		log.Printf("[planner] report_finding default binding failed: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerListAssetsBinding adds "planner" to list_assets's binding ONCE
// (guarded by a settings flag), so existing DBs — whose list_assets row was seeded
// as auto/assessment-only — also let the planner query the asset store by DSL. Fresh
// DBs already get it via PlannerTools(); this only backfills without overriding a
// user unbind.
func (s *Server) seedPlannerListAssetsBinding() {
	const flag = "planner_list_assets_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"list_assets"}); err != nil {
		log.Printf("[planner] list_assets default binding failed: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedCompanyScopeRebind changes add_company_scope's default binding ONCE on
// existing DBs (guarded by a settings flag): the tool moves off worker and onto
// planner — defining a company's asset scope is a planning/main/auto concern, not
// something a worker does mid-exploration. Fresh DBs already get planner via
// PlannerTools() and lack worker via WorkerTools(); this only backfills old rows.
// One-shot + flag-guarded so a user who later re-binds worker isn't overridden.
func (s *Server) seedCompanyScopeRebind() {
	const flag = "company_scope_rebind_v1" // worker→planner default-binding switch
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"add_company_scope"}); err != nil {
		log.Printf("[planner] add_company_scope default binding failed: %v", err)
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("worker", "add_company_scope"); err != nil {
		log.Printf("[worker] failed to unbind add_company_scope: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedWorkerReadToolsUnbind strips the read-context tools off worker's default
// binding ONCE on existing DBs (guarded by a settings flag): a worker executes one
// intent and writes back — reading facts/companies and listing all workers' traces is
// a planning/main concern, not the executor's. Fresh DBs already lack these via
// WorkerTools(); this only backfills old rows without overriding a user who
// deliberately re-binds worker. Each RemoveAgentFromTool is per-tool +
// membership-guarded, so planner/mainagent bindings of the same tool are untouched.
//
// NOTE: search_all_worker_traces / get_worker_trace / node_detail are intentionally NOT
// unbound — worker owns them for cross-work look-back + node drill-down (see WorkerTools).
// They used to be in this list back when worker lacked them; seedWorkerReadbackRebind
// repairs DBs whose old run stripped them.
func (s *Server) seedWorkerReadToolsUnbind() {
	const flag = "worker_readtools_unbind_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, k := range []string{
		"list_facts", "list_companies", "list_worker_traces",
	} {
		if err := s.m.pg.RemoveAgentFromTool("worker", k); err != nil {
			log.Printf("[worker] failed to unbind %s from worker: %v", k, err)
			return // on error the flag is not set; retried on next startup
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// trimDefaultToolBindingsV1 applies agent.DefaultToolBindingTrim() ONCE on
// existing DBs: specialized or zero-usage tools stay in the catalog (manually
// bindable in the UI) but are removed from agents' default bindings so each
// agent's toolset stays lean. Fresh DBs already get the trimmed defaults from
// BuiltinToolSeeds and the seed functions; the flag preserves any later manual
// re-binding. Each RemoveAgentFromTool is per-tool + membership-guarded.
func (s *Server) trimDefaultToolBindingsV1() {
	const flag = "tool_bindings_trim_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for toolKey, agents := range agent.DefaultToolBindingTrim() {
		for _, agentKey := range agents {
			if err := s.m.pg.RemoveAgentFromTool(agentKey, toolKey); err != nil {
				log.Printf("[tools] trim %s from %s failed: %v", toolKey, agentKey, err)
				return // on error the flag is not set; retried on next startup
			}
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// trimTrafficAnalyzeDefaultV1 removes the seed-time worker binding from
// traffic_analyze ONCE on existing DBs. The old traffic_signals/ai_surface tools
// were unbound by default (trimmed); fresh DBs get the same through
// DefaultToolBindingTrim, but DBs whose trim flag predates traffic_analyze need
// this one-shot.
func (s *Server) trimTrafficAnalyzeDefaultV1() {
	const flag = "traffic_analyze_trim_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("worker", "traffic_analyze"); err != nil {
		log.Printf("[tools] trim traffic_analyze from worker failed: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// consolidateLootToolsV1 replaces list_loot_funnel + list_finding_loot with the
// single list_loot tool. Runs once on existing DBs.
func (s *Server) consolidateLootToolsV1() {
	const flag = "loot_tools_consolidated_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, oldKey := range []string{"list_loot_funnel", "list_finding_loot"} {
		oldRow, err := s.m.pg.GetTool(oldKey)
		if err != nil {
			log.Printf("[tools] consolidate %s: %v", oldKey, err)
			return
		}
		if oldRow == nil {
			continue
		}
		for _, agentKey := range oldRow.Agents {
			if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"list_loot"}); err != nil {
				log.Printf("[tools] consolidate bind %s -> list_loot: %v", oldKey, err)
				return
			}
		}
		if _, err := s.m.pg.Exec(`DELETE FROM tools WHERE key=$1 AND system`, oldKey); err != nil {
			log.Printf("[tools] consolidate delete %s: %v", oldKey, err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// consolidateTrafficToolsV1 replaces traffic_signals + traffic_ai_surface with
// the single traffic_analyze tool. Runs once on existing DBs.
func (s *Server) consolidateTrafficToolsV1() {
	const flag = "traffic_tools_consolidated_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, oldKey := range []string{"traffic_signals", "traffic_ai_surface"} {
		oldRow, err := s.m.pg.GetTool(oldKey)
		if err != nil {
			log.Printf("[tools] consolidate %s: %v", oldKey, err)
			return
		}
		if oldRow == nil {
			continue
		}
		for _, agentKey := range oldRow.Agents {
			if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"traffic_analyze"}); err != nil {
				log.Printf("[tools] consolidate bind %s -> traffic_analyze: %v", oldKey, err)
				return
			}
		}
		if _, err := s.m.pg.Exec(`DELETE FROM tools WHERE key=$1 AND system`, oldKey); err != nil {
			log.Printf("[tools] consolidate delete %s: %v", oldKey, err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// consolidateGhidraToolsV1 replaces the seven ghidra_* tools with the single
// action-enum ghidra tool. Runs once on existing DBs.
func (s *Server) consolidateGhidraToolsV1() {
	const flag = "ghidra_tools_consolidated_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	oldKeys := []string{
		"ghidra_status", "ghidra_analyze", "ghidra_job", "ghidra_functions",
		"ghidra_decompile", "ghidra_strings", "ghidra_attack_surface",
	}
	for _, oldKey := range oldKeys {
		oldRow, err := s.m.pg.GetTool(oldKey)
		if err != nil {
			log.Printf("[tools] consolidate %s: %v", oldKey, err)
			return
		}
		if oldRow == nil {
			continue
		}
		for _, agentKey := range oldRow.Agents {
			if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"ghidra"}); err != nil {
				log.Printf("[tools] consolidate bind %s -> ghidra: %v", oldKey, err)
				return
			}
		}
		if _, err := s.m.pg.Exec(`DELETE FROM tools WHERE key=$1 AND system`, oldKey); err != nil {
			log.Printf("[tools] consolidate delete %s: %v", oldKey, err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// consolidateDelegateToolsV1 replaces delegate_agent + delegate_parallel with the
// single delegate tool (tasks array, 1-4 items). Runs once on existing DBs.
func (s *Server) consolidateDelegateToolsV1() {
	const flag = "delegate_tools_consolidated_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, oldKey := range []string{"delegate_agent", "delegate_parallel"} {
		oldRow, err := s.m.pg.GetTool(oldKey)
		if err != nil {
			log.Printf("[tools] consolidate %s: %v", oldKey, err)
			return
		}
		if oldRow == nil {
			continue
		}
		for _, agentKey := range oldRow.Agents {
			if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"delegate"}); err != nil {
				log.Printf("[tools] consolidate bind %s -> delegate: %v", oldKey, err)
				return
			}
		}
		if _, err := s.m.pg.Exec(`DELETE FROM tools WHERE key=$1 AND system`, oldKey); err != nil {
			log.Printf("[tools] consolidate delete %s: %v", oldKey, err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// trimLowFreqToolsV1 removes the remaining low-frequency defaults ONCE on
// existing DBs: planner record_capability/add_task_scope, auto list_llm_profiles.
func (s *Server) trimLowFreqToolsV1() {
	const flag = "low_freq_tools_trim_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	trims := map[string][]string{
		"record_capability": {"planner"},
		"add_task_scope":    {"planner"},
		"list_llm_profiles": {"auto"},
	}
	for toolKey, agents := range trims {
		for _, agentKey := range agents {
			if err := s.m.pg.RemoveAgentFromTool(agentKey, toolKey); err != nil {
				log.Printf("[tools] trim %s from %s failed: %v", toolKey, agentKey, err)
				return
			}
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// trimPlannerSkillsV1 narrows the planner's default skill visibility to the core
// planning playbooks ONCE on existing DBs (fresh DBs get the same from
// builtinSkillVisibility). Niche playbooks remain visible to worker/pentest.
func (s *Server) trimPlannerSkillsV1() {
	const flag = "planner_skills_trim_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	ag, err := s.m.pg.GetAgentByKey("planner")
	if err != nil || ag == nil {
		return
	}
	for _, skill := range []string{
		"artex-auth-rce", "edr-bypass-re", "gsc-sast", "iot-protocols", "mqtt-iov",
		"patch-diff", "rea", "satcom-recon", "third-party-code-review",
	} {
		if err := s.m.pg.ToggleSkillVisibility(ag.ID, skill, false); err != nil {
			log.Printf("[skills] trim planner skill %s failed: %v", skill, err)
			return // flag not set; retried on next startup
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// trimOtherAgentsV1 applies the auto/planner/reporter default-binding trim ONCE
// on existing DBs (fresh DBs get the same through DefaultToolBindingTrim).
func (s *Server) trimOtherAgentsV1() {
	const flag = "other_agents_tools_trim_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	trims := map[string][]string{
		"generate_action_report": {"auto", "reporter"},
		"list_agents":            {"auto"},
		"get_finding_traffic":    {"auto"},
		"wait_for_lease":         {"planner"},
	}
	for toolKey, agents := range trims {
		for _, agentKey := range agents {
			if err := s.m.pg.RemoveAgentFromTool(agentKey, toolKey); err != nil {
				log.Printf("[tools] trim %s from %s failed: %v", toolKey, agentKey, err)
				return // flag not set; retried on next startup
			}
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// trimMainPentestToolsV1 applies the mainagent/pentest default-binding trim
// ONCE on existing DBs and binds the loot/blackboard tools the mainagent prompt
// references. Fresh DBs get the same through DefaultToolBindingTrim and the seed
// functions. finding-evidence is disabled for mainagent because it no longer
// carries the record/report tools that skill orchestrates.
func (s *Server) trimMainPentestToolsV1() {
	const flag = "main_pentest_tools_trim_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for toolKey, agents := range agent.DefaultToolBindingTrim() {
		for _, agentKey := range agents {
			if agentKey != "mainagent" && agentKey != "pentest" {
				continue
			}
			if err := s.m.pg.RemoveAgentFromTool(agentKey, toolKey); err != nil {
				log.Printf("[tools] trim %s from %s failed: %v", toolKey, agentKey, err)
				return // flag not set; retried on next startup
			}
		}
	}
	if err := s.m.pg.AddAgentToToolBinding("mainagent", []string{"get_task_blackboard", "list_loot", "trigger_loot_verify"}); err != nil {
		log.Printf("[tools] bind mainagent loot/blackboard tools failed: %v", err)
		return
	}
	if ag, err := s.m.pg.GetAgentByKey("mainagent"); err == nil && ag != nil {
		if err := s.m.pg.ToggleSkillVisibility(ag.ID, "finding-evidence", false); err != nil {
			log.Printf("[tools] disable finding-evidence for mainagent failed: %v", err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// consolidateIngestToolsV1 replaces ingest_bbot with ingest_scan_output
// (format=bbot-jsonl). Runs once on existing DBs.
func (s *Server) consolidateIngestToolsV1() {
	const flag = "ingest_tools_consolidated_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	oldRow, err := s.m.pg.GetTool("ingest_bbot")
	if err != nil {
		log.Printf("[tools] consolidate ingest_bbot: %v", err)
		return
	}
	if oldRow != nil {
		for _, agentKey := range oldRow.Agents {
			if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"ingest_scan_output"}); err != nil {
				log.Printf("[tools] consolidate bind ingest_bbot -> ingest_scan_output: %v", err)
				return
			}
		}
		if _, err := s.m.pg.Exec(`DELETE FROM tools WHERE key='ingest_bbot' AND system`); err != nil {
			log.Printf("[tools] consolidate delete ingest_bbot: %v", err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// consolidatePlatformToolsV1 replaces the six create/update platform tools with
// three action-enum tools (manage_skill, manage_custom_tool, manage_mcp). Runs
// once on existing DBs: new rows are seeded by seedOrchestrationTools; bindings
// on the old rows are copied to the replacement; old rows are deleted (their
// handlers are gone from code).
func (s *Server) consolidatePlatformToolsV1() {
	const flag = "platform_tools_consolidated_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	pairs := []struct{ oldKey, newKey string }{
		{"create_skill", "manage_skill"},
		{"update_skill_file", "manage_skill"},
		{"create_custom_tool", "manage_custom_tool"},
		{"update_custom_tool", "manage_custom_tool"},
		{"create_mcp", "manage_mcp"},
		{"update_mcp", "manage_mcp"},
	}
	for _, p := range pairs {
		oldRow, err := s.m.pg.GetTool(p.oldKey)
		if err != nil {
			log.Printf("[tools] consolidate %s: %v", p.oldKey, err)
			return // flag not set; retried on next startup
		}
		if oldRow == nil {
			continue
		}
		for _, agentKey := range oldRow.Agents {
			if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{p.newKey}); err != nil {
				log.Printf("[tools] consolidate bind %s -> %s: %v", p.oldKey, p.newKey, err)
				return
			}
		}
		if _, err := s.m.pg.Exec(`DELETE FROM tools WHERE key=$1 AND system`, p.oldKey); err != nil {
			log.Printf("[tools] consolidate delete %s: %v", p.oldKey, err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// bindSkillGatedToolsV1 binds the skill-gated tools to their default agents ONCE
// (guarded by a settings flag). These tools stay bound but their schemas are
// withheld until the matching skill loads (see server/skill_tools.go). Fresh DBs
// get the bindings from BuiltinToolSeeds / seedOrchestrationTools; existing DBs
// may have had them trimmed or never bound (e.g. mpa_spider, pentest ghidra).
func (s *Server) bindSkillGatedToolsV1() {
	const flag = "skill_gated_tools_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for toolKey, agents := range skillGatedToolDefaultAgents {
		for _, agentKey := range agents {
			if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{toolKey}); err != nil {
				log.Printf("[tools] skill-gated bind %s to %s failed: %v", toolKey, agentKey, err)
				return // flag not set; retried on next startup
			}
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedWorkerReadbackRebind re-binds the cross-work look-back / drill-down tools onto
// worker ONCE (guarded by a settings flag): an earlier seedWorkerReadToolsUnbind wrongly
// stripped search_all_worker_traces / get_worker_trace / node_detail from worker after
// they had been added to WorkerTools(), so any DB that ran that migration lost them.
// Fresh DBs already have them via WorkerTools() and this is a harmless no-op there.
// One-shot + flag-guarded so a user who later deliberately unbinds them isn't overridden.
// seedTaskCredentialBindings binds the task-credential tools onto worker and
// assessment ONCE (guarded by a settings flag), so existing DBs seeded before #3
// still get them — fresh DBs already have them via WorkerTools()/the assessment
// catalog seed. A user who deliberately unbinds them is not overridden.
func (s *Server) seedTaskCredentialBindings() {
	const flag = "task_credential_bindings_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, agentKey := range []string{"worker", "pentest"} {
		if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"save_task_credential", "list_task_credentials"}); err != nil {
			log.Printf("[%s] task-credential default binding failed: %v", agentKey, err)
			return // flag not set; retried on next startup
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// healListTaskCredentialsSchema repairs the list_task_credentials row seeded by
// older builds, whose schema carried "required": [""] — strict providers reject
// it, which fails every worker run. SeedTool is first-insert-only, so the code fix
// alone never reaches an already-seeded row. Only that exact malformed value on
// that one key matches, and only the "required" key is dropped: the rest of the
// schema, the description, bindings and enabled flag are untouched. A healed row
// no longer matches, so this needs no settings flag and is a no-op afterwards.
func (s *Server) healListTaskCredentialsSchema() {
	if _, err := s.m.pg.Exec(`UPDATE tools SET schema = schema - 'required', updated_at=now() WHERE key='list_task_credentials' AND schema->'required' = '[""]'::jsonb`); err != nil {
		log.Printf("[tools] heal list_task_credentials schema failed: %v", err)
	}
}

func (s *Server) seedWorkerReadbackRebind() {
	const flag = "worker_readback_rebind_v2" // v2: adds node_detail
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("worker", []string{
		"search_all_worker_traces", "get_worker_trace", "node_detail",
	}); err != nil {
		log.Printf("[worker] failed to re-bind look-back/detail tools: %v", err)
		return // on error the flag is not set; retried on next startup
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedAutoDefaultBindings adds "auto" to the task-op + platform tools' bindings
// ONCE (guarded by a settings flag), so existing DBs whose tool rows were seeded
// before Auto existed still give Auto its default toolset — without re-adding it
// after a user deliberately unbinds.
func (s *Server) seedAutoDefaultBindings() {
	const flag = "auto_default_bindings_v3" // v3: replaces old asset tool names, adds insert_assets/add_company_scope
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	keys := make([]string, 0, len(platformToolKeys)+12)
	for _, t := range s.orchestrationTools() {
		keys = append(keys, t.Name())
	}
	keys = append(keys, platformToolKeys...)
	// Task-goal tools: Auto adds goals/constraints to existing tasks.
	keys = append(keys, "set_goals", "set_constraints")
	if err := s.m.pg.AddAgentToToolBinding("auto", keys); err != nil {
		log.Printf("[auto] default binding failed: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedAutoGoalConstraintBindings binds set_goals and set_constraints onto "auto"
// and refreshes their stored schemas (adding the optional task_id property) ONCE
// on existing DBs. Fresh DBs already get both from BuiltinToolSeeds().
func (s *Server) seedAutoGoalConstraintBindings() {
	const flag = "auto_goal_constraint_bindings_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("auto", []string{"set_goals", "set_constraints"}); err != nil {
		log.Printf("[auto] set_goals/set_constraints default binding failed: %v", err)
		return
	}
	refresh := map[string]bool{"set_goals": true, "set_constraints": true}
	for _, sd := range agent.BuiltinToolSeeds() {
		if !refresh[sd.Key] {
			continue
		}
		schema, _ := json.Marshal(sd.Schema)
		if err := s.m.pg.RefreshToolDefaults(sd.Key, sd.Desc, schema); err != nil {
			log.Printf("[tools] refresh %s schema failed: %v", sd.Key, err)
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}
