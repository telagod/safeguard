package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
)

// memoryScope resolves the current task's company scope for cross-task memory.
// A task with no company sees only generic memories; a task with one company
// sees generic + that company's memories; a multi-company task sees all of its
// companies. A non-task caller sees generic memories only.
func (s *Server) memoryScope(ctx context.Context) (taskID int64, companyIDs []int64, err error) {
	if scope, ok := intercept.TargetScopeFromContext(ctx); ok && strings.TrimSpace(scope.TaskID) != "" {
		if tid, perr := strconv.ParseInt(strings.TrimSpace(scope.TaskID), 10, 64); perr == nil && tid > 0 {
			taskID = tid
		}
	}
	if taskID <= 0 {
		return 0, nil, nil
	}
	if s == nil || s.m == nil || s.m.pg == nil {
		return taskID, nil, nil
	}
	task, err := s.m.pg.GetTask(taskID)
	if err != nil {
		return taskID, nil, err
	}
	if task != nil {
		companyIDs = append(companyIDs, task.CompanyIDs...)
	}
	return taskID, companyIDs, nil
}

func (s *Server) toolMemorySearch() actool.CoreTool {
	desc := "Search the platform's cross-task memory for reusable techniques, target notes, payloads, and lessons. Results are scoped to the current task's companies plus generic memories; each result carries its source task/finding and evidence refs. Use it before re-deriving a known technique, and cite the memory id in a fact when you reuse it."
	schema := objSchema(map[string]any{
		"query": strParam("keywords or phrase to search (empty returns the most recently updated memories)"),
		"limit": map[string]any{"type": "integer", "description": "maximum results (default 10, max 50)"},
	}, "query")
	return roTool("memory_search", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		if s == nil || s.m == nil || s.m.pg == nil {
			return actool.Errorf("database unavailable"), nil
		}
		var in struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("invalid arguments: " + err.Error()), nil
			}
		}
		taskID, companyIDs, err := s.memoryScope(ctx)
		if err != nil {
			return actool.Errorf("memory_search: " + err.Error()), nil
		}
		memories, err := s.m.pg.SearchTaskMemories(companyIDs, in.Query, in.Limit)
		if err != nil {
			return actool.Errorf("memory_search: " + err.Error()), nil
		}
		return jsonResult(map[string]any{
			"memories": memories,
			"count":    len(memories),
			"scope": map[string]any{
				"task_id":     taskID,
				"company_ids": companyIDs,
				"global_only": len(companyIDs) == 0,
			},
		})
	})
}

func (s *Server) toolMemoryRecord() actool.CoreTool {
	desc := "Record a reusable cross-task memory (technique, target note, payload, lesson, or tool note) with provenance. The memory is scoped to the current task's single company, or generic when the task has no company; a multi-company task must pass company_id. Use evidence_refs (traffic/fact/finding ids) and source_finding_id when the memory derives from a confirmed result. Do not store secrets or raw credentials here; use save_task_credential for those."
	schema := objSchema(map[string]any{
		"title":             strParam("short, stable title (unique within the scope)"),
		"content":           strParam("the reusable knowledge: when it applies, what worked, what failed, and the boundary"),
		"category":          map[string]any{"type": "string", "enum": []string{"technique", "target", "payload", "lesson", "tool", "other"}, "description": "memory category (default technique)"},
		"confidence":        map[string]any{"type": "string", "enum": []string{"observed", "inferred"}, "description": "observed (directly verified) or inferred (reasoned)"},
		"evidence_refs":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "optional evidence references, e.g. traffic:<id>, fact:<id>, finding:<id>"},
		"source_finding_id": map[string]any{"type": "integer", "description": "optional finding id that proves this memory"},
		"company_id":        map[string]any{"type": "integer", "description": "optional company scope; required only when the task has multiple companies"},
	}, "title", "content")
	return wrTool("memory_record", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		if s == nil || s.m == nil || s.m.pg == nil {
			return actool.Errorf("database unavailable"), nil
		}
		var in struct {
			Title           string   `json:"title"`
			Content         string   `json:"content"`
			Category        string   `json:"category"`
			Confidence      string   `json:"confidence"`
			EvidenceRefs    []string `json:"evidence_refs"`
			SourceFindingID int64    `json:"source_finding_id"`
			CompanyID       int64    `json:"company_id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		taskID, companyIDs, err := s.memoryScope(ctx)
		if err != nil {
			return actool.Errorf("memory_record: " + err.Error()), nil
		}
		if taskID <= 0 {
			return actool.Errorf("memory_record requires a task context"), nil
		}
		var companyID *int64
		switch {
		case in.CompanyID > 0:
			allowed := false
			for _, cid := range companyIDs {
				if cid == in.CompanyID {
					allowed = true
					break
				}
			}
			if !allowed {
				return actool.Errorf(fmt.Sprintf("company_id %d is not linked to this task", in.CompanyID)), nil
			}
			v := in.CompanyID
			companyID = &v
		case len(companyIDs) == 1:
			v := companyIDs[0]
			companyID = &v
		case len(companyIDs) > 1:
			return actool.Errorf("task has multiple companies; pass company_id to scope the memory"), nil
		}
		var sourceFindingID *int64
		if in.SourceFindingID > 0 {
			v := in.SourceFindingID
			sourceFindingID = &v
		}
		mem, err := s.m.pg.UpsertTaskMemory(db.TaskMemoryInput{
			CompanyID:       companyID,
			Category:        in.Category,
			Title:           in.Title,
			Content:         in.Content,
			SourceTaskID:    &taskID,
			SourceFindingID: sourceFindingID,
			EvidenceRefs:    in.EvidenceRefs,
			Confidence:      in.Confidence,
			CreatedBy:       "agent",
		})
		if err != nil {
			return actool.Errorf("memory_record: " + err.Error()), nil
		}
		return jsonResult(mem)
	})
}

// seedMemoryToolBindings adds the memory tools to the executor/planner agents
// on existing DBs once. New DBs get the same bindings from seedOrchestrationTools.
func (s *Server) seedMemoryToolBindings() {
	const flag = "memory_tools_bind_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, agentKey := range []string{"worker", "planner", "pentest"} {
		if err := s.m.pg.AddAgentToToolBinding(agentKey, []string{"memory_search", "memory_record"}); err != nil {
			return
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}
