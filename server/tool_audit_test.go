package server

import (
	"testing"
)

func TestToolAuditEndpoint(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg

	if _, err := pg.Exec(`DELETE FROM tool_usage WHERE session_id='audit-test'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM tool_usage WHERE session_id='audit-test'`) })
	if _, err := pg.Exec(`INSERT INTO tool_usage(tool_key, agent_key, session_id, is_error, error_kind) VALUES
		('record_fact','worker','audit-test',false,''),
		('record_fact','worker','audit-test',true,'validation'),
		('list_assets','planner','audit-test',false,'')`); err != nil {
		t.Fatal(err)
	}

	code, out := g.do(t, "GET", "/api/tools/audit?days=30", "")
	if code != 200 {
		t.Fatalf("GET /api/tools/audit = %d: %v", code, out)
	}
	if got, _ := out["window_days"].(float64); got != 30 {
		t.Fatalf("window_days = %v, want 30", out["window_days"])
	}

	agents, _ := out["agents"].([]any)
	var worker map[string]any
	for _, raw := range agents {
		a, _ := raw.(map[string]any)
		if a["agent_key"] == "worker" {
			worker = a
		}
	}
	if worker == nil {
		t.Fatalf("worker missing from audit agents: %v", out["agents"])
	}
	if calls, _ := worker["calls"].(float64); calls < 2 {
		t.Errorf("worker calls = %v, want >= 2", worker["calls"])
	}
	if errs, _ := worker["errors"].(float64); errs < 1 {
		t.Errorf("worker errors = %v, want >= 1", worker["errors"])
	}
	if unused, _ := worker["unused_bound"].([]any); len(unused) > 0 {
		for _, u := range unused {
			if u == "record_fact" {
				t.Errorf("record_fact has calls but appears in unused_bound: %v", unused)
			}
		}
	}

	tools, _ := out["tools"].([]any)
	var recordFact map[string]any
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		if tool["key"] == "record_fact" {
			recordFact = tool
		}
	}
	if recordFact == nil {
		t.Fatalf("record_fact missing from audit tools")
	}
	if calls, _ := recordFact["calls"].(float64); calls < 2 {
		t.Errorf("record_fact calls = %v, want >= 2", recordFact["calls"])
	}
	if errs, _ := recordFact["errors"].(float64); errs < 1 {
		t.Errorf("record_fact errors = %v, want >= 1", recordFact["errors"])
	}
	if rate, _ := recordFact["error_rate"].(float64); rate <= 0 {
		t.Errorf("record_fact error_rate = %v, want > 0", recordFact["error_rate"])
	}
	if kinds, _ := recordFact["error_kinds"].(map[string]any); kinds["validation"] == nil {
		t.Errorf("record_fact error_kinds missing validation: %v", recordFact["error_kinds"])
	}

	if code, _ := g.do(t, "GET", "/api/tools/audit?days=0", ""); code != 400 {
		t.Errorf("days=0 status = %d, want 400", code)
	}
}
