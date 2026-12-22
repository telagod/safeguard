package server

import (
	"slices"
	"testing"
)

func TestConsolidateLootToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg
	g.s.seedLootVerifierAgent()

	if _, err := pg.Exec(`INSERT INTO tools(key, system, description, schema, agents, enabled) VALUES
		('list_loot_funnel', true, 'legacy', '{}'::jsonb, '["auto","custom-x"]'::jsonb, true),
		('list_finding_loot', true, 'legacy', '{}'::jsonb, '["worker"]'::jsonb, true)
		ON CONFLICT (key) DO UPDATE SET agents=EXCLUDED.agents, enabled=true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM tools WHERE key IN ('list_loot_funnel','list_finding_loot')`)
		_, _ = pg.Exec(`UPDATE tools SET agents = agents - 'custom-x' WHERE key='list_loot'`)
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='loot_tools_consolidated_v1'`)
	})
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='loot_tools_consolidated_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.consolidateLootToolsV1()

	for _, oldKey := range []string{"list_loot_funnel", "list_finding_loot"} {
		if row, err := pg.GetTool(oldKey); err != nil || row != nil {
			t.Fatalf("legacy tool %s still present: row=%v err=%v", oldKey, row, err)
		}
	}
	row, err := pg.GetTool("list_loot")
	if err != nil || row == nil {
		t.Fatalf("list_loot missing: %v", err)
	}
	for _, want := range []string{"auto", "worker", "custom-x"} {
		if !slices.Contains(row.Agents, want) {
			t.Fatalf("list_loot agents = %v, want %s", row.Agents, want)
		}
	}
}
