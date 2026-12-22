package server

import (
	"encoding/json"
	"testing"

	"github.com/telagod/safeguard/agent"
)

func TestRecordFactCompactRefresh(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s := &Server{m: m}
	seed := recordFactSeed(t)
	seedSchema, _ := json.Marshal(seed.Schema)
	seedAgents, _ := json.Marshal(seed.Agents)
	t.Cleanup(func() {
		_ = m.pg.UpsertToolForce("record_fact", seed.Desc, seedSchema, seedAgents)
		_, _ = m.pg.Exec(`DELETE FROM settings WHERE key='tool_schema_refresh_record_fact_compact_v1'`)
	})

	legacyFactsV2, legacyItemsV2 := agent.RecordFactCompactLegacyDescriptions()
	legacyTool, _, _ := agent.RecordFactLegacyDescriptions()
	prodDesc := legacyTool[len(legacyTool)-1]

	var old map[string]any
	if err := json.Unmarshal(seedSchema, &old); err != nil {
		t.Fatal(err)
	}
	facts := old["properties"].(map[string]any)["facts"].(map[string]any)
	facts["description"] = legacyFactsV2[0]
	items := facts["items"].(map[string]any)["properties"].(map[string]any)
	for name, d := range legacyItemsV2 {
		items[name].(map[string]any)["description"] = d
	}
	oldRaw, _ := json.Marshal(old)

	if err := m.pg.UpsertToolForce("record_fact", prodDesc, oldRaw, seedAgents); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.Exec(`DELETE FROM settings WHERE key='tool_schema_refresh_record_fact_compact_v1'`); err != nil {
		t.Fatal(err)
	}
	s.refreshRecordFactCompact()

	row, err := m.pg.GetTool("record_fact")
	if err != nil || row == nil {
		t.Fatalf("get record_fact: %v", err)
	}
	if row.Description != seed.Desc {
		t.Fatalf("description not compacted: %q", row.Description[:60])
	}
	var got map[string]any
	if err := json.Unmarshal(row.Schema, &got); err != nil {
		t.Fatal(err)
	}
	gotFacts := got["properties"].(map[string]any)["facts"].(map[string]any)
	seedFacts := seed.Schema["properties"].(map[string]any)["facts"].(map[string]any)
	if gotFacts["description"] != seedFacts["description"] {
		t.Fatalf("facts description not compacted: %v", gotFacts["description"])
	}
	gotItems := gotFacts["items"].(map[string]any)["properties"].(map[string]any)
	seedItems := seedFacts["items"].(map[string]any)["properties"].(map[string]any)
	for name, want := range seedItems {
		if gotItems[name].(map[string]any)["description"] != want.(map[string]any)["description"] {
			t.Fatalf("item %s description not compacted: %v", name, gotItems[name])
		}
	}

	// Operator-edited description survives; schema still compacts.
	if err := m.pg.UpsertToolForce("record_fact", "operator record_fact text", oldRaw, seedAgents); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.Exec(`DELETE FROM settings WHERE key='tool_schema_refresh_record_fact_compact_v1'`); err != nil {
		t.Fatal(err)
	}
	s.refreshRecordFactCompact()
	row, _ = m.pg.GetTool("record_fact")
	if row == nil || row.Description != "operator record_fact text" {
		t.Fatalf("operator description replaced: %v", row)
	}
}
