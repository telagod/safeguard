package server

import (
	"slices"
	"testing"
)

func TestConsolidateIngestToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg

	if _, err := pg.Exec(`INSERT INTO tools(key, system, description, schema, agents, enabled) VALUES
		('ingest_bbot', true, 'legacy', '{}'::jsonb, '["worker","custom-x"]'::jsonb, true)
		ON CONFLICT (key) DO UPDATE SET agents=EXCLUDED.agents, enabled=true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM tools WHERE key='ingest_bbot'`)
		_, _ = pg.Exec(`UPDATE tools SET agents = agents - 'custom-x' WHERE key='ingest_scan_output'`)
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='ingest_tools_consolidated_v1'`)
	})
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='ingest_tools_consolidated_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.consolidateIngestToolsV1()

	if row, err := pg.GetTool("ingest_bbot"); err != nil || row != nil {
		t.Fatalf("legacy ingest_bbot still present: row=%v err=%v", row, err)
	}
	row, err := pg.GetTool("ingest_scan_output")
	if err != nil || row == nil {
		t.Fatalf("ingest_scan_output missing: %v", err)
	}
	if !slices.Contains(row.Agents, "worker") || !slices.Contains(row.Agents, "custom-x") {
		t.Fatalf("ingest_scan_output agents = %v, want worker + custom-x", row.Agents)
	}
}
