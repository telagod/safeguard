package server

import (
	"strconv"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestTaskToolAuditEndpoint(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	pg := g.m.pg
	if _, err := pg.Exec(`DELETE FROM tool_usage WHERE task_id=$1 AND session_id='task-audit-test'`, tid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM tool_usage WHERE task_id=$1 AND session_id='task-audit-test'`, tid)
	})
	if _, err := pg.Exec(`INSERT INTO tool_usage(tool_key, agent_key, task_id, session_id, is_error, error_kind) VALUES
		('record_fact','worker',$1,'task-audit-test',false,''),
		('record_fact','worker',$1,'task-audit-test',true,'validation'),
		('list_assets','planner',$1,'task-audit-test',false,'')`, tid); err != nil {
		t.Fatal(err)
	}

	code, out := g.do(t, "GET", "/api/tasks/"+task.ID+"/tool-audit", "")
	if code != 200 {
		t.Fatalf("GET task tool-audit = %d: %v", code, out)
	}
	if calls, _ := out["calls"].(float64); calls != 3 {
		t.Fatalf("calls = %v, want 3", out["calls"])
	}
	if errs, _ := out["errors"].(float64); errs != 1 {
		t.Fatalf("errors = %v, want 1", out["errors"])
	}
	tools, _ := out["tools"].([]any)
	found := false
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		if tool["tool_key"] == "record_fact" && tool["agent_key"] == "worker" {
			found = true
			if calls, _ := tool["calls"].(float64); calls != 2 {
				t.Errorf("record_fact calls = %v, want 2", tool["calls"])
			}
			if kinds, _ := tool["error_kinds"].(map[string]any); kinds["validation"] == nil {
				t.Errorf("record_fact error_kinds missing validation: %v", tool["error_kinds"])
			}
		}
	}
	if !found {
		t.Fatalf("record_fact/worker missing from tools: %v", out["tools"])
	}
	if code, _ := g.do(t, "GET", "/api/tasks/999999999/tool-audit", ""); code != 404 {
		t.Errorf("missing task status = %d, want 404", code)
	}
}
