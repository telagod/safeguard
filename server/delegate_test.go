package server

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

func TestConsolidateDelegateToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg
	g.s.seedOrchestrationTools()

	if _, err := pg.Exec(`INSERT INTO tools(key, system, description, schema, agents, enabled) VALUES
		('delegate_agent', true, 'legacy', '{}'::jsonb, '["auto","custom-x"]'::jsonb, true),
		('delegate_parallel', true, 'legacy', '{}'::jsonb, '["auto"]'::jsonb, true)
		ON CONFLICT (key) DO UPDATE SET agents=EXCLUDED.agents, enabled=true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM tools WHERE key IN ('delegate_agent','delegate_parallel')`)
		_, _ = pg.Exec(`UPDATE tools SET agents = agents - 'custom-x' WHERE key='delegate'`)
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='delegate_tools_consolidated_v1'`)
	})
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='delegate_tools_consolidated_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.consolidateDelegateToolsV1()

	for _, oldKey := range []string{"delegate_agent", "delegate_parallel"} {
		if row, err := pg.GetTool(oldKey); err != nil || row != nil {
			t.Fatalf("legacy tool %s still present: row=%v err=%v", oldKey, row, err)
		}
	}
	row, err := pg.GetTool("delegate")
	if err != nil || row == nil {
		t.Fatalf("delegate missing: %v", err)
	}
	if !slices.Contains(row.Agents, "auto") || !slices.Contains(row.Agents, "custom-x") {
		t.Fatalf("delegate agents = %v, want auto + custom-x", row.Agents)
	}
}

func TestDelegateRejectsInvalidTaskCount(t *testing.T) {
	s := &Server{}
	tool := s.toolDelegate()
	for _, in := range []string{`{"tasks":[]}`, `{"tasks":[{},{},{},{},{}]}`} {
		res, err := tool.Call(context.Background(), json.RawMessage(in), nil)
		if err != nil || !res.IsError {
			t.Fatalf("input %s: err=%v res=%+v, want an error result", in, err, res)
		}
	}
}
