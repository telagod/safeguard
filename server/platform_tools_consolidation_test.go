package server

import (
	"slices"
	"testing"
)

// consolidatePlatformToolsV1 copies legacy create/update bindings onto the
// consolidated manage_* tools and removes the legacy rows.
func TestConsolidatePlatformToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg

	g.s.seedOrchestrationTools() // ensure manage_* rows exist

	if _, err := pg.Exec(`INSERT INTO tools(key, system, description, schema, agents, enabled) VALUES
		('create_skill', true, 'legacy', '{}'::jsonb, '["auto","custom-x"]'::jsonb, true),
		('update_skill_file', true, 'legacy', '{}'::jsonb, '["auto"]'::jsonb, true)
		ON CONFLICT (key) DO UPDATE SET agents=EXCLUDED.agents, enabled=true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM tools WHERE key IN ('create_skill','update_skill_file')`)
		_, _ = pg.Exec(`UPDATE tools SET agents = agents - 'custom-x' WHERE key='manage_skill'`)
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='platform_tools_consolidated_v1'`)
	})
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='platform_tools_consolidated_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.consolidatePlatformToolsV1()

	for _, oldKey := range []string{"create_skill", "update_skill_file"} {
		if row, err := pg.GetTool(oldKey); err != nil || row != nil {
			t.Fatalf("legacy tool %s still present: row=%v err=%v", oldKey, row, err)
		}
	}
	row, err := pg.GetTool("manage_skill")
	if err != nil || row == nil {
		t.Fatalf("manage_skill missing: %v", err)
	}
	if !slices.Contains(row.Agents, "auto") || !slices.Contains(row.Agents, "custom-x") {
		t.Fatalf("manage_skill agents = %v, want auto + custom-x", row.Agents)
	}
}
