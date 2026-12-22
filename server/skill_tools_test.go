package server

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/telagod/safeguard/agent"
)

func TestParseSkillToolMeta(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		tools []string
		gated []string
	}{
		{
			name:  "flow lists",
			raw:   "---\nname: x\ndescription: d\ntools: [a, b]\ngated-tools: [b]\n---\nbody",
			tools: []string{"a", "b"},
			gated: []string{"b"},
		},
		{
			name:  "comma scalar and alt key",
			raw:   "---\nname: x\ndescription: d\ntools: a, b\ngated_tools: b\n---\nbody",
			tools: []string{"a", "b"},
			gated: []string{"b"},
		},
		{
			name: "no tool fields",
			raw:  "---\nname: x\ndescription: d\n---\nbody",
		},
		{
			name: "no frontmatter",
			raw:  "just body",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseSkillToolMeta([]byte(c.raw))
			if !slices.Equal(got.Tools, c.tools) {
				t.Errorf("tools = %v, want %v", got.Tools, c.tools)
			}
			if !slices.Equal(got.GatedTools, c.gated) {
				t.Errorf("gated = %v, want %v", got.GatedTools, c.gated)
			}
		})
	}
}

// hostToolKeysForTest are the host tools that live in server/ (not in
// agent.BuiltinToolSeeds) but are still valid skill `tools:` entries.
var hostToolKeysForTest = []string{
	"add_task_hint", "ask_operator", "bind_finding_traffic", "create_custom_tool", "create_mcp",
	"create_skill", "delegate_agent", "delegate_parallel", "delete_assets_by_host", "dnslog",
	"fofa_query", "generate_action_report", "get_finding_retest_context", "get_finding_traffic",
	"get_task_blackboard", "get_task_graph", "get_task_node_detail", "get_task_worker_trace",
	"js_harvest", "list_agents", "list_finding_loot", "list_llm_profiles", "list_loot_funnel",
	"list_task_findings", "list_task_worker_traces", "list_tasks", "mcp_status", "mpa_spider",
	"pause_task", "probe_loot_http", "record_finding_retest_result", "record_loot_verification",
	"report_capability_gap", "run_verifier", "search_task_worker_traces", "shodan_query",
	"spawn_task", "sync_task_briefing", "traffic_ai_surface", "traffic_blob", "traffic_get",
	"traffic_messages", "traffic_search", "traffic_signals", "trigger_loot_verify",
	"update_custom_tool", "update_finding_report", "update_mcp", "update_skill_file", "wayback_cdx",
}

// Every shipped skill's tools:/gated-tools: must name real catalog tools, the
// gated set must be a subset of tools, and every gated tool must have a default
// binding (otherwise the skill could never unlock it).
func TestShippedSkillsDeclareValidTools(t *testing.T) {
	meta := loadSkillToolMeta(filepath.Join("..", "skills"))
	if len(meta) == 0 {
		t.Skip("no shipped skills dir")
	}
	known := map[string]bool{}
	for _, s := range agent.BuiltinToolSeeds() {
		known[s.Key] = true
	}
	for _, k := range hostToolKeysForTest {
		known[k] = true
	}
	gatedDeclared := map[string]bool{}
	for name, m := range meta {
		for _, tool := range m.Tools {
			if !known[tool] {
				t.Errorf("skill %s: tools entry %q is not a known catalog tool", name, tool)
			}
		}
		for _, tool := range m.GatedTools {
			if !slices.Contains(m.Tools, tool) {
				t.Errorf("skill %s: gated-tools entry %q is not listed in tools", name, tool)
			}
			if _, ok := skillGatedToolDefaultAgents[tool]; !ok {
				t.Errorf("skill %s: gated-tools entry %q has no default agent binding", name, tool)
			}
			gatedDeclared[tool] = true
		}
	}
	for tool := range skillGatedToolDefaultAgents {
		if !gatedDeclared[tool] {
			t.Errorf("skillGatedToolDefaultAgents has %q but no shipped skill gates it", tool)
		}
	}
	// The specialized playbooks must gate their tools.
	for skill, want := range map[string][]string{
		"ghidra":      {"ghidra_status", "ghidra_analyze", "ghidra_job", "ghidra_functions", "ghidra_decompile", "ghidra_strings", "ghidra_attack_surface"},
		"bbot-recon":  {"ingest_bbot"},
		"nuclei-scan": {"ingest_scan_output"},
		"api-recon":   {"js_harvest", "wayback_cdx", "mpa_spider", "route_extract"},
	} {
		m, ok := meta[skill]
		if !ok {
			t.Errorf("shipped skill %s missing", skill)
			continue
		}
		for _, tool := range want {
			if !slices.Contains(m.GatedTools, tool) {
				t.Errorf("skill %s: gated-tools missing %q (got %v)", skill, tool, m.GatedTools)
			}
		}
	}
}

func TestSkillGatedToolsFor(t *testing.T) {
	meta := map[string]skillToolMeta{
		"ghidra":     {Tools: []string{"ghidra_status", "ghidra_analyze"}, GatedTools: []string{"ghidra_status", "ghidra_analyze"}},
		"bbot-recon": {Tools: []string{"ingest_bbot"}, GatedTools: []string{"ingest_bbot"}},
	}
	got := skillGatedToolsFor([]string{"ghidra"}, meta)
	if len(got) != 2 || got["ghidra_status"] != "ghidra" || got["ghidra_analyze"] != "ghidra" {
		t.Fatalf("skillGatedToolsFor = %v", got)
	}
	if _, ok := got["ingest_bbot"]; ok {
		t.Fatalf("invisible skill's gated tool leaked: %v", got)
	}
}

// loadSkillToolMeta must not follow a SKILL.md symlink that leaves the skill
// root (same confinement as loadSkillsConfined).
func TestLoadSkillToolMetaSkipsEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(outside, []byte("---\nname: evil\ndescription: d\ntools: [record_fact]\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "evil"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "evil", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	meta := loadSkillToolMeta(root)
	if got := meta["evil"]; len(got.Tools) != 0 || len(got.GatedTools) != 0 {
		t.Fatalf("escaping symlink metadata was read: %+v", got)
	}
}
