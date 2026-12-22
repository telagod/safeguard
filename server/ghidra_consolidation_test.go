package server

import (
	"slices"
	"testing"
)

func TestConsolidateGhidraToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg

	if _, err := pg.Exec(`INSERT INTO tools(key, system, description, schema, agents, enabled) VALUES
		('ghidra_status', true, 'legacy', '{}'::jsonb, '["worker","custom-x"]'::jsonb, true),
		('ghidra_analyze', true, 'legacy', '{}'::jsonb, '["worker"]'::jsonb, true)
		ON CONFLICT (key) DO UPDATE SET agents=EXCLUDED.agents, enabled=true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM tools WHERE key IN ('ghidra_status','ghidra_analyze')`)
		_, _ = pg.Exec(`UPDATE tools SET agents = agents - 'custom-x' WHERE key='ghidra'`)
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='ghidra_tools_consolidated_v1'`)
	})
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='ghidra_tools_consolidated_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.consolidateGhidraToolsV1()

	for _, oldKey := range []string{"ghidra_status", "ghidra_analyze"} {
		if row, err := pg.GetTool(oldKey); err != nil || row != nil {
			t.Fatalf("legacy tool %s still present: row=%v err=%v", oldKey, row, err)
		}
	}
	row, err := pg.GetTool("ghidra")
	if err != nil || row == nil {
		t.Fatalf("ghidra missing: %v", err)
	}
	if !slices.Contains(row.Agents, "worker") || !slices.Contains(row.Agents, "custom-x") {
		t.Fatalf("ghidra agents = %v, want worker + custom-x", row.Agents)
	}
}
