package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
)

// A skill's gated-tools are deferred (schema withheld) for an agent that can see
// the skill, and invoking the Skill meta-tool unlocks them.
func TestSkillGatedToolDeferredUntilSkillLoads(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	pg := g.m.pg

	skillDir := t.TempDir()
	const skillName = "t-gated"
	if err := os.MkdirAll(filepath.Join(skillDir, skillName), 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: t-gated\ndescription: gated test skill\ntools: [record_fact, probe_loot_http]\ngated-tools: [record_fact]\n---\nbody"
	if err := os.WriteFile(filepath.Join(skillDir, skillName, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	wireAgentAugment(pg, skillDir, nil, ExecPrivilege{}, nil)
	t.Cleanup(func() { agent.SetToolAugment(nil) })

	ag, _ := pg.GetAgentByKey("worker")
	if ag == nil {
		t.Fatal("worker agent missing")
	}
	orig, _ := pg.AgentSkillNames(ag.ID)
	if err := pg.SetAgentSkillVisibility(ag.ID, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.SetAgentSkillVisibility(ag.ID, orig) })
	if err := pg.ToggleSkillVisibility(ag.ID, skillName, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pg.ToggleSkillVisibility(ag.ID, skillName, false)
		_, _ = pg.Exec(`DELETE FROM skill_usage WHERE skill=$1`, skillName)
	})
	if err := pg.AddAgentToToolBinding("worker", []string{"record_fact"}); err != nil {
		t.Fatal(err)
	}

	base := []actool.CoreTool{actool.Build(actool.Spec{Name: "record_fact", Description: "orig"})}
	out, def, cleanup := agent.AugmentTools(context.Background(), "worker", base)
	defer cleanup()

	if !slices.Contains(def.Deferred, "record_fact") {
		t.Fatalf("gated tool not deferred: %v", def.Deferred)
	}
	if def.SkillGated["record_fact"] != skillName {
		t.Fatalf("SkillGated = %v, want %q", def.SkillGated, skillName)
	}
	if !def.VisibleSkills[skillName] {
		t.Fatalf("VisibleSkills = %v, want %q", def.VisibleSkills, skillName)
	}

	var skillTool actool.CoreTool
	for _, tool := range out {
		if tool.Name() == "Skill" {
			skillTool = tool
		}
	}
	if skillTool == nil {
		t.Fatal("Skill meta-tool missing")
	}
	if skillTool.Prompt() != "" || strings.Contains(skillTool.Description(), "Available skills:") {
		t.Fatalf("Skill tool still repeats the skill listing: desc=%q prompt=%q", skillTool.Description(), skillTool.Prompt())
	}
	res, err := skillTool.Call(context.Background(), json.RawMessage(`{"name":"t-gated"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("Skill call failed: err=%v res=%+v", err, res)
	}
	if def.Unlock == nil || !def.Unlock.Has("record_fact") {
		t.Fatalf("gated tool not unlocked after skill load")
	}
	if !strings.Contains(res.Flatten(), "record_fact") {
		t.Fatalf("skill load did not reveal the gated tool: %q", res.Flatten())
	}
	if len(res.Extra) == 0 || !strings.Contains(res.Extra[0].Text(), "## Tools for this skill") {
		t.Fatalf("skill guidance missing declared tools block: %+v", res.Extra)
	}
	if strings.Contains(res.Extra[0].Text(), "probe_loot_http") {
		t.Fatalf("skill guidance lists a tool not bound to worker: %s", res.Extra[0].Text())
	}
}

func TestBindSkillGatedToolsV1(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)

	// Simulate an old DB where the gated tools were trimmed/unbound.
	for _, agentKey := range []string{"worker", "pentest"} {
		if err := g.m.pg.RemoveAgentFromTool(agentKey, "ghidra"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.m.pg.Exec(`DELETE FROM settings WHERE key='skill_gated_tools_v1'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = g.m.pg.Exec(`DELETE FROM settings WHERE key='skill_gated_tools_v1'`)
	})

	g.s.bindSkillGatedToolsV1()

	row, err := g.m.pg.GetTool("ghidra")
	if err != nil || row == nil {
		t.Fatalf("get ghidra: %v", err)
	}
	for _, agentKey := range []string{"worker", "pentest"} {
		if !slices.Contains(row.Agents, agentKey) {
			t.Errorf("ghidra not bound to %s after migration: %v", agentKey, row.Agents)
		}
	}
}
