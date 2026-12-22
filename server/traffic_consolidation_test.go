package server

import (
	"slices"
	"testing"
)

func TestConsolidateTrafficToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg

	if _, err := pg.Exec(`INSERT INTO tools(key, system, description, schema, agents, enabled) VALUES
		('traffic_signals', true, 'legacy', '{}'::jsonb, '["worker","custom-x"]'::jsonb, true),
		('traffic_ai_surface', true, 'legacy', '{}'::jsonb, '["worker"]'::jsonb, true)
		ON CONFLICT (key) DO UPDATE SET agents=EXCLUDED.agents, enabled=true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM tools WHERE key IN ('traffic_signals','traffic_ai_surface')`)
		_, _ = pg.Exec(`UPDATE tools SET agents = agents - 'custom-x' WHERE key='traffic_analyze'`)
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='traffic_tools_consolidated_v1'`)
	})
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='traffic_tools_consolidated_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.consolidateTrafficToolsV1()

	for _, oldKey := range []string{"traffic_signals", "traffic_ai_surface"} {
		if row, err := pg.GetTool(oldKey); err != nil || row != nil {
			t.Fatalf("legacy tool %s still present: row=%v err=%v", oldKey, row, err)
		}
	}
	row, err := pg.GetTool("traffic_analyze")
	if err != nil || row == nil {
		t.Fatalf("traffic_analyze missing: %v", err)
	}
	if !slices.Contains(row.Agents, "worker") || !slices.Contains(row.Agents, "custom-x") {
		t.Fatalf("traffic_analyze agents = %v, want worker + custom-x", row.Agents)
	}
}
