package server

import (
	"slices"
	"testing"
)

func TestTrimDefaultToolBindingsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)

	// Simulate an old DB: bind a few trimmed tools to the agents they used to
	// default to.
	if err := g.m.pg.AddAgentToToolBinding("worker", []string{"compute_totp", "knowledge_lookup", "ghidra"}); err != nil {
		t.Fatal(err)
	}
	if err := g.m.pg.AddAgentToToolBinding("auto", []string{"fofa_query", "report_finding"}); err != nil {
		t.Fatal(err)
	}
	if err := g.m.pg.AddAgentToToolBinding("mainagent", []string{"record_fact", "get_task_blackboard", "trigger_loot_verify"}); err != nil {
		t.Fatal(err)
	}
	if err := g.m.pg.AddAgentToToolBinding("pentest", []string{"list_companies", "run_verifier"}); err != nil {
		t.Fatal(err)
	}
	if err := g.m.pg.AddAgentToToolBinding("auto", []string{"generate_action_report", "list_agents", "get_finding_traffic"}); err != nil {
		t.Fatal(err)
	}
	if err := g.m.pg.AddAgentToToolBinding("planner", []string{"wait_for_lease"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.pg.Exec(`DELETE FROM settings WHERE key='tool_bindings_trim_v1'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = g.m.pg.Exec(`DELETE FROM settings WHERE key='tool_bindings_trim_v1'`) })

	g.s.trimDefaultToolBindingsV1()

	check := func(tool, agent string, wantBound bool) {
		t.Helper()
		row, err := g.m.pg.GetTool(tool)
		if err != nil || row == nil {
			t.Fatalf("get tool %s: %v", tool, err)
		}
		if got := slices.Contains(row.Agents, agent); got != wantBound {
			t.Fatalf("%s bound to %s = %v, want %v (agents=%v)", tool, agent, got, wantBound, row.Agents)
		}
	}
	check("compute_totp", "worker", false)
	check("knowledge_lookup", "worker", false)
	// Skill-gated tools are NOT trimmed: they stay bound and are deferred until
	// the matching skill loads.
	check("ghidra", "worker", true)
	check("fofa_query", "auto", false)
	check("report_finding", "auto", false)
	check("record_fact", "mainagent", false)
	// Mainagent keeps the loot/blackboard tools its prompt references.
	check("get_task_blackboard", "mainagent", true)
	check("trigger_loot_verify", "mainagent", true)
	// Pentest trims unused visible tools.
	check("list_companies", "pentest", false)
	check("run_verifier", "pentest", false)
	// Auto/reporter/planner trims.
	check("generate_action_report", "auto", false)
	check("generate_action_report", "reporter", false)
	check("list_agents", "auto", false)
	check("get_finding_traffic", "auto", false)
	check("wait_for_lease", "planner", false)
	check("wait_for_lease", "worker", true)
	// Untrimmed bindings stay intact.
	check("list_assets", "worker", true)
	check("record_fact", "worker", true)
}
