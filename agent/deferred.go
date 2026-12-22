package agent

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

// deferredSystem builds an agent's system-prompt segments and cache boundary from
// its DeferredInfo. When globally-available MCP tools are present, their names + a
// "prefer core tools" instruction render into a <available-deferred-tools> block
// placed as the LAST system-prompt segment, with DynamicBoundary set so the whole
// (session-fixed) system prompt — including the block — is cached (design doc
// §2.1 / C1). Skill-gated MCP names are NOT in this block; they surface when their
// skill loads. With no global block the system prompt is the single session-fixed
// segment; boundary 1 (== len) keeps it cacheable instead of disabling the cache
// breakpoint entirely (#809: planner/mainagent/chat rebilled the whole prompt
// every round on instances without global MCP servers).
func deferredSystem(sysText string, def DeferredInfo) (system []string, boundary int) {
	// Put the skill routing rule at the very top of the system prompt (not the
	// tail): the worker prompt is ~26KB and a skill hint buried after the intent
	// payload is ignored by the model. It is identical for every run of an agent,
	// so keeping it in the prefix costs no extra cache.
	if def.SkillIndex != "" {
		sysText = strings.TrimPrefix(def.SkillIndex, "\n\n") + "\n\n" + sysText
	}
	sysText += def.FindingGuidance + def.DNSLogGuidance
	block := actool.RenderDeferredToolsBlock(def.GlobalNames)
	if block == "" {
		s := []string{sysText}
		return s, len(s)
	}
	system = []string{sysText, block}
	boundary = len(system) // b >= len → whole system prompt cached (SDK guard)
	return system, boundary
}

// skillIndexMax bounds the names-only skill index. Skills are meant to be few and
// short-named; the bound only exists so an agent with a hundred skills cannot push
// its own instructions out of the prompt.
const skillIndexMax = 1200

// SkillRoutingRule is the mandatory-routing instruction shared by both skill
// system-prompt blocks.
const skillRoutingRule = "**Skills available to you (MANDATORY routing)** — before exploring any weakness class or hand-rolling a procedure, check this list. When a skill matches your intent, your FIRST action must be to call the Skill tool (`Skill {\"name\": \"<skill>\"}`) and follow its phases; where the skill and your own plan disagree, the skill wins. Loading a skill also unlocks the specialized tools it declares."

// SkillIndexBlock renders the agent's skills as a names-only system-prompt block.
// Kept for callers without descriptions; SkillRoutingBlock adds one-line triggers.
//
// The Skill tool's own description already carries the listing, but a description is
// only read once the model decides to open the tool: on a live run with 36 skills
// assigned, the agent called Skill zero times across 485 trace records while the
// listing sat unread in one tool description — a system prompt is what every turn
// looks at. Returns "" for an agent without skills, so its prompt is unchanged.
func SkillIndexBlock(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var b strings.Builder
	shown := 0
	for _, n := range sorted {
		sep := 0
		if shown > 0 {
			sep = 2 // ", "
		}
		if b.Len()+sep+len(n) > skillIndexMax {
			break
		}
		if shown > 0 {
			b.WriteString(", ")
		}
		b.WriteString(n)
		shown++
	}
	tail := ""
	if hidden := len(sorted) - shown; hidden > 0 {
		tail = fmt.Sprintf(" (+%d more, all listed in the Skill tool)", hidden)
	}
	return "\n\n" + skillRoutingRule + "\n" + b.String() + tail
}

// SkillSummary is the prompt-facing subset of one visible skill: its invoke name
// plus its one-line trigger description.
type SkillSummary struct {
	Name        string
	Description string
}

const (
	// skillRoutingMax bounds the detailed routing block. Once the budget is hit,
	// remaining skills degrade to name-only so they stay invokable. The Skill
	// meta-tool no longer repeats the listing (it was duplicated in the tool
	// description), so this block is the single discovery surface and gets the
	// larger budget.
	skillRoutingMax     = 8000
	skillRoutingDescMax = 220 // runes per clipped description
)

// SkillRoutingBlock renders the visible skills with clipped trigger descriptions
// and a mandatory-routing rule. Names are never dropped; long descriptions are
// clipped and later entries degrade to name-only past skillRoutingMax.
func SkillRoutingBlock(skills []SkillSummary) string {
	if len(skills) == 0 {
		return ""
	}
	sorted := append([]SkillSummary(nil), skills...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	var b strings.Builder
	b.WriteString("\n\n")
	b.WriteString(skillRoutingRule)
	for _, s := range sorted {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			continue
		}
		line := "- " + name
		if desc := shortSkillDescription(s.Description); desc != "" {
			withDesc := line + ": " + desc
			if b.Len()+1+len(withDesc) <= skillRoutingMax {
				line = withDesc
			}
		}
		b.WriteByte('\n')
		b.WriteString(line)
	}
	return b.String()
}

// shortSkillDescription folds whitespace and clips a skill description to
// skillRoutingDescMax runes, appending an ellipsis when clipped.
func shortSkillDescription(desc string) string {
	desc = strings.Join(strings.Fields(desc), " ")
	if desc == "" {
		return ""
	}
	r := []rune(desc)
	if len(r) <= skillRoutingDescMax {
		return desc
	}
	return string(r[:skillRoutingDescMax]) + "…"
}

// seedUnlockFromHistory replays prior Skill() invocations in the conversation so
// their skill-gated MCPs are re-unlocked on a resumed session (design doc C2). The
// main agent builds a fresh session each turn; its in-memory unlock set would
// otherwise reset, leaving the model able to see a skill-revealed tool name yet
// unable to call it. No-op when unlockSkill is nil (no deferred tools).
func seedUnlockFromHistory(msgs []llm.Message, unlockSkill func(string)) {
	if unlockSkill == nil {
		return
	}
	for _, m := range msgs {
		for _, b := range m.ToolUses() {
			if b.Name != "Skill" {
				continue
			}
			var in struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(b.Input, &in) == nil && in.Name != "" {
				unlockSkill(in.Name)
			}
		}
	}
}
