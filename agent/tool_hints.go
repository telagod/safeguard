package agent

import (
	"strings"

	actool "github.com/Autumn-27/norma/tool"
)

// toolHint is code-owned model-facing guidance appended to a tool's description
// at assembly time. It keeps two things current without touching DB-edited
// descriptions:
//   - Routing: when a tool overlaps a neighbour, which one to use for what.
//   - Skill: the procedure (skill) that orchestrates the tool. The skill line is
//     appended only when that skill is visible to the calling agent, so an agent
//     without the skill is never told to load one it cannot see.
//
// For skill-gated tools (see server/skill_tools.go) the skill line also tells
// the model to load the skill first — that call unlocks the tool.
type toolHint struct {
	Routing   string // always appended when non-empty
	Skill     string // skill directory name; appended only when visible
	SkillNote string // one-line note after the skill name
}

var toolHints = map[string]toolHint{
	// Evidence pipeline (finding-evidence skill).
	"record_fact": {
		Routing:   "Use for exploration facts/conclusions (positive or negative); use report_finding for a confirmed vulnerability and emit_lead for a follow-up hypothesis.",
		Skill:     "finding-evidence",
		SkillNote: "load it for the evidence contract, confidence/source rules, and examples.",
	},
	"report_finding": {
		Routing:   "Report one confirmed result (credential|access|data|vulnerability) classified at report time — pass only that kind's fields; call once per kind + root cause (duplicates merge into the existing id as a same-source observation, bumping occurrence_count/sources). Use record_fact for observations, update_finding_intel to enrich an existing finding, and update_finding_report to write its report.",
		Skill:     "finding-evidence",
		SkillNote: "load it for the classification table, proof, traffic binding, and triage rules.",
	},
	"update_finding_intel": {
		Routing:   "Enriches an existing finding; it does not create one (use report_finding).",
		Skill:     "finding-evidence",
		SkillNote: "load it for the intel fields and evidence rules.",
	},
	"bind_finding_traffic": {
		Skill:     "finding-evidence",
		SkillNote: "load it for traffic binding roles, evidence_version, and proof rules.",
	},
	"update_finding_report": {
		Skill:     "finding-evidence",
		SkillNote: "load it for evidence_quotes, evidence_version, and PoE rules.",
	},
	"get_finding_traffic": {
		Skill:     "finding-evidence",
		SkillNote: "load it for evidence_version and binding rules.",
	},
	"prove_goal": {
		Skill:     "finding-evidence",
		SkillNote: "load it for the proof requirements (verified fact provenance or bound traffic).",
	},
	"emit_lead": {
		Routing: "Queues a hypothesis/lead for the planner; it is not a fact or finding. Use record_fact for observations and report_finding for confirmed vulnerabilities.",
	},
	"record_attack_edge": {
		Routing: "Records a kill-chain edge (enables/requires/proves/leads_to) between existing graph nodes; use record_capability for a single capability and record_fact for observations. Evidence-backed edges require evidence_refs.",
	},
	"list_attack_paths": {
		Routing: "Reads derived attack-path chains and their evidence status; use graph_overview for the full situational snapshot and node_detail for one node's payload.",
	},
	"poc_run": {
		Routing: "Runs a small Python/Bash PoC in the isolated worker sandbox and returns structured output; use Bash for ad-hoc commands and record_fact/report_finding for the conclusion.",
		Skill:   "exploit-dev", SkillNote: "load it for the deterministic PoC and evidence workflow.",
	},
	"memory_search": {
		Routing: "Search cross-task memory for reusable techniques/target notes; use knowledge_lookup for stable ATT&CK/WSTG/CWE ids and task_brief for this task's current state.",
	},
	"memory_record": {
		Routing: "Record a reusable cross-task memory with provenance; use record_fact for task-local observations and save_task_credential for secrets.",
	},
	"submit_intent_handoff": {
		Routing: "Call once before finishing the intent; do not use it to record findings or facts (use report_finding / record_fact).",
	},

	// Asset queries.
	"list_assets": {
		Routing: "Query the whole asset library by DSL; use list_untested_assets for in-scope assets not yet covered, ranked by triage score.",
	},
	"list_untested_assets": {
		Routing: "In-scope assets not yet covered by fact anchors, ranked by triage_score; use list_assets for arbitrary DSL queries over the whole library.",
	},

	// Trace/output queries.
	"get_worker_trace": {
		Routing: "Inspect one intent's execution steps; use search_all_worker_traces to find which intent has a keyword, and get_worker_output for only the final conclusion.",
	},
	"search_all_worker_traces": {
		Routing: "Keyword-search across other intents' traces; use get_worker_trace for one intent's full step list and get_worker_output for its final conclusion.",
	},
	"get_worker_output": {
		Routing: "Final conclusion of one intent only; use get_worker_trace for its execution steps.",
	},

	// Skill-gated tools: loading the skill unlocks the tool.
	"ghidra": {
		Skill: "ghidra", SkillNote: "load it to unlock this tool and follow the sidecar workflow.",
	},
	"ingest_scan_output": {
		Skill: "nuclei-scan", SkillNote: "load nuclei-scan or bbot-recon to unlock this tool and follow the scanner workflow.",
	},
	"js_harvest": {
		Skill: "api-recon", SkillNote: "load it to unlock this tool and follow the API recon workflow.",
	},
	"wayback_cdx": {
		Skill: "api-recon", SkillNote: "load it to unlock this tool and follow the API recon workflow.",
	},
	"mpa_spider": {
		Skill: "api-recon", SkillNote: "load it to unlock this tool and follow the API recon workflow.",
	},
	"route_extract": {
		Skill: "api-recon", SkillNote: "load it to unlock this tool and follow the API recon workflow.",
	},
	"traffic_blob": {
		Skill: "finding-evidence", SkillNote: "load it (or api-recon) to unlock this tool and follow the evidence workflow.",
	},
	"mcp_status": {
		Skill: "gsc-sast", SkillNote: "load gsc-sast or rea to unlock this tool and check MCP server health.",
	},
}

// withSkillHints wraps tools that have a hint, appending routing guidance and
// (when the skill is visible to this agent) the skill pointer. Tools without a
// hint are returned unchanged.
func withSkillHints(tools []actool.CoreTool, visibleSkills map[string]bool) []actool.CoreTool {
	out := make([]actool.CoreTool, len(tools))
	for i, t := range tools {
		h, ok := toolHints[t.Name()]
		if !ok {
			out[i] = t
			continue
		}
		var b strings.Builder
		b.WriteString(t.Description())
		if h.Routing != "" {
			b.WriteString("\n\n" + h.Routing)
		}
		if h.Skill != "" && visibleSkills[h.Skill] {
			note := h.SkillNote
			if note == "" {
				note = "load it for the full procedure."
			}
			b.WriteString("\n\nSkill: `" + h.Skill + "` — " + note)
		}
		if b.Len() == len(t.Description()) {
			out[i] = t
			continue
		}
		out[i] = &hintedTool{CoreTool: t, desc: b.String()}
	}
	return out
}

// hintedTool overrides only the model-facing description; every behavioral
// method (Prompt/IsReadOnly/IsConcurrencySafe/CheckPermissions/Name/Call)
// delegates to the wrapped tool.
type hintedTool struct {
	actool.CoreTool
	desc string
}

func (h *hintedTool) Description() string { return h.desc }

// AcceptsRawInput forwards the wrapped tool's opt-out of the harness schema
// check (record_fact validates its own input).
func (h *hintedTool) AcceptsRawInput() bool {
	r, ok := h.CoreTool.(interface{ AcceptsRawInput() bool })
	return ok && r.AcceptsRawInput()
}
