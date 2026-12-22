package server

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestTrimOtherAgentsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg

	keys := []string{"generate_action_report", "list_agents", "get_finding_traffic", "wait_for_lease"}
	type saved struct {
		key    string
		agents []byte
	}
	var savedRows []saved
	for _, k := range keys {
		row, err := pg.GetTool(k)
		if err != nil {
			t.Fatal(err)
		}
		if row == nil {
			continue
		}
		raw, _ := json.Marshal(row.Agents)
		savedRows = append(savedRows, saved{key: k, agents: raw})
	}
	t.Cleanup(func() {
		for _, s := range savedRows {
			_, _ = pg.Exec(`UPDATE tools SET agents=$1::jsonb WHERE key=$2`, string(s.agents), s.key)
		}
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='other_agents_tools_trim_v1'`)
	})

	if err := pg.AddAgentToToolBinding("auto", []string{"generate_action_report", "list_agents", "get_finding_traffic"}); err != nil {
		t.Fatal(err)
	}
	if err := pg.AddAgentToToolBinding("reporter", []string{"generate_action_report"}); err != nil {
		t.Fatal(err)
	}
	if err := pg.AddAgentToToolBinding("planner", []string{"wait_for_lease"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='other_agents_tools_trim_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.trimOtherAgentsV1()

	check := func(tool, agent string, want bool) {
		t.Helper()
		row, err := pg.GetTool(tool)
		if err != nil || row == nil {
			t.Fatalf("get %s: %v", tool, err)
		}
		if got := slices.Contains(row.Agents, agent); got != want {
			t.Errorf("%s bound to %s = %v, want %v (agents=%v)", tool, agent, got, want, row.Agents)
		}
	}
	check("generate_action_report", "auto", false)
	check("generate_action_report", "reporter", false)
	check("list_agents", "auto", false)
	check("get_finding_traffic", "auto", false)
	check("wait_for_lease", "planner", false)
	check("wait_for_lease", "worker", true)
}

func TestTrimPlannerSkillsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg
	ag, err := pg.GetAgentByKey("planner")
	if err != nil || ag == nil {
		t.Fatalf("planner missing: %v", err)
	}
	orig, _ := pg.AgentSkillNames(ag.ID)
	t.Cleanup(func() {
		_ = pg.SetAgentSkillVisibility(ag.ID, orig)
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='planner_skills_trim_v1'`)
	})
	for _, skill := range []string{"rea", "finding-evidence"} {
		if err := pg.ToggleSkillVisibility(ag.ID, skill, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='planner_skills_trim_v1'`); err != nil {
		t.Fatal(err)
	}
	g.s.trimPlannerSkillsV1()
	names, _ := pg.AgentSkillNames(ag.ID)
	if slices.Contains(names, "rea") {
		t.Fatalf("planner still sees niche skill rea: %v", names)
	}
	if !slices.Contains(names, "finding-evidence") {
		t.Fatalf("planner lost core skill finding-evidence: %v", names)
	}
}

func TestTrimLowFreqToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg
	keys := []string{"record_capability", "add_task_scope", "list_llm_profiles"}
	type saved struct {
		key    string
		agents []byte
	}
	var savedRows []saved
	for _, k := range keys {
		row, err := pg.GetTool(k)
		if err != nil {
			t.Fatal(err)
		}
		if row == nil {
			continue
		}
		raw, _ := json.Marshal(row.Agents)
		savedRows = append(savedRows, saved{key: k, agents: raw})
	}
	t.Cleanup(func() {
		for _, s := range savedRows {
			_, _ = pg.Exec(`UPDATE tools SET agents=$1::jsonb WHERE key=$2`, string(s.agents), s.key)
		}
		_, _ = pg.Exec(`DELETE FROM settings WHERE key='low_freq_tools_trim_v1'`)
	})
	if err := pg.AddAgentToToolBinding("planner", []string{"record_capability", "add_task_scope"}); err != nil {
		t.Fatal(err)
	}
	if err := pg.AddAgentToToolBinding("auto", []string{"list_llm_profiles"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='low_freq_tools_trim_v1'`); err != nil {
		t.Fatal(err)
	}
	g.s.trimLowFreqToolsV1()
	check := func(tool, agent string, want bool) {
		t.Helper()
		row, err := pg.GetTool(tool)
		if err != nil || row == nil {
			t.Fatalf("get %s: %v", tool, err)
		}
		if got := slices.Contains(row.Agents, agent); got != want {
			t.Errorf("%s bound to %s = %v, want %v (agents=%v)", tool, agent, got, want, row.Agents)
		}
	}
	check("record_capability", "planner", false)
	check("add_task_scope", "planner", false)
	check("list_llm_profiles", "auto", false)
}
