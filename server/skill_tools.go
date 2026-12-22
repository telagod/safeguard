package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"
	"gopkg.in/yaml.v3"
)

// Skill ↔ tool coordination lives in SKILL.md frontmatter:
//
//	tools:        built-in/host tools this skill orchestrates (documentation +
//	              the tool list rendered into the skill guidance)
//	gated-tools:  the subset whose schemas are withheld until the skill loads
//	              (progressive disclosure; the tool is unlocked by Skill())
//
// Both accept a YAML list or a comma-separated scalar. Unknown keys are ignored
// by norma's skill parser, so these fields are additive and backwards compatible.
type skillToolMeta struct {
	Tools      []string
	GatedTools []string
}

// yamlStringList accepts either a YAML sequence or a comma-separated scalar.
type yamlStringList []string

func (l *yamlStringList) UnmarshalYAML(v *yaml.Node) error {
	var s string
	if err := v.Decode(&s); err == nil {
		*l = splitToolList(s)
		return nil
	}
	var seq []string
	if err := v.Decode(&seq); err == nil {
		out := make([]string, 0, len(seq))
		for _, p := range seq {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		*l = out
	}
	return nil
}

func splitToolList(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(strings.Trim(p, `"' `)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type skillToolFrontmatter struct {
	Tools         yamlStringList `yaml:"tools"`
	GatedTools    yamlStringList `yaml:"gated-tools"`
	GatedToolsAlt yamlStringList `yaml:"gated_tools"`
}

// parseSkillToolMeta reads tools/gated-tools from a SKILL.md's YAML frontmatter.
// Malformed frontmatter degrades to empty metadata (matching norma's parser).
func parseSkillToolMeta(raw []byte) skillToolMeta {
	s := string(raw)
	if !strings.HasPrefix(s, "---") {
		return skillToolMeta{}
	}
	rest := strings.TrimLeft(strings.TrimPrefix(s, "---"), "\r\n")
	i := strings.Index(rest, "\n---")
	if i < 0 {
		return skillToolMeta{}
	}
	var fm skillToolFrontmatter
	if err := yaml.Unmarshal([]byte(rest[:i]), &fm); err != nil {
		return skillToolMeta{}
	}
	gated := fm.GatedTools
	if len(gated) == 0 {
		gated = fm.GatedToolsAlt
	}
	return skillToolMeta{Tools: []string(fm.Tools), GatedTools: []string(gated)}
}

// loadSkillToolMeta scans dir and returns metadata keyed by skill directory name
// (the same key agent_skill_visibility uses). Missing/unreadable dirs yield an
// empty map; a broken skill file is skipped rather than failing the whole scan.
func loadSkillToolMeta(dir string) map[string]skillToolMeta {
	out := map[string]skillToolMeta{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		name := e.Name()
		rel := ""
		switch {
		case e.IsDir():
			rel = filepath.Join(name, "SKILL.md")
		case strings.HasSuffix(name, ".md"):
			rel = name
			name = strings.TrimSuffix(name, ".md")
		default:
			continue
		}
		// Same symlink confinement as loadSkillsConfined: never follow a SKILL.md
		// symlink that leaves the skill root.
		cp, err := resolveWithinRoot(dir, rel, false)
		if err != nil || !cp.exists {
			continue
		}
		raw, err := os.ReadFile(cp.realPath)
		if err != nil {
			continue
		}
		out[name] = parseSkillToolMeta(raw)
	}
	return out
}

// skillGatedToolDefaultAgents is the default binding for every tool listed in a
// shipped skill's gated-tools. The tool stays bound to these agents but its
// schema is withheld until the skill loads. The one-time migration
// bindSkillGatedToolsV1 applies this map to existing DBs; BuiltinToolSeeds and
// seedOrchestrationTools apply it to fresh DBs.
var skillGatedToolDefaultAgents = map[string][]string{
	"ghidra_status":         {"worker", "pentest"},
	"ghidra_analyze":        {"worker", "pentest"},
	"ghidra_job":            {"worker", "pentest"},
	"ghidra_functions":      {"worker", "pentest"},
	"ghidra_decompile":      {"worker", "pentest"},
	"ghidra_strings":        {"worker", "pentest"},
	"ghidra_attack_surface": {"worker", "pentest"},
	"ingest_bbot":           {"worker", "pentest"},
	"ingest_scan_output":    {"worker", "pentest"},
	"js_harvest":            {"worker", "pentest"},
	"wayback_cdx":           {"worker", "pentest"},
	"mpa_spider":            {"worker", "pentest"},
	"route_extract":         {"worker", "pentest"},
}

// skillGatedToolsFor builds the tool→skill map for the skills visible to one
// agent. Only tools declared in gated-tools are included; the skill name is the
// directory name (what agent_skill_visibility stores).
func skillGatedToolsFor(skills []string, meta map[string]skillToolMeta) map[string]string {
	out := map[string]string{}
	for _, name := range skills {
		for _, tool := range meta[name].GatedTools {
			if tool = strings.TrimSpace(tool); tool != "" {
				out[tool] = name
			}
		}
	}
	return out
}

// skillToolWithMeta wraps the Skill meta-tool and appends the invoked skill's
// declared `tools:` list to the privileged guidance message. The skill body
// explains the procedure; this block names the exact tools it orchestrates so
// the model does not have to infer them from prose.
type skillToolWithMeta struct {
	actool.CoreTool
	reg  *skill.Registry
	meta map[string]skillToolMeta
}

func (s skillToolWithMeta) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	res, err := s.CoreTool.Call(ctx, in, tc)
	if err != nil || res.IsError || s.reg == nil {
		return res, err
	}
	var args struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(in, &args) != nil || strings.TrimSpace(args.Name) == "" {
		return res, err
	}
	sk, ok := s.reg.Get(args.Name)
	if !ok {
		return res, err
	}
	key := sk.Name
	if sk.Dir != "" {
		key = filepath.Base(sk.Dir)
	}
	tools := s.meta[key].Tools
	if len(tools) == 0 {
		return res, err
	}
	var b strings.Builder
	b.WriteString("\n\n## Tools for this skill\n\n")
	for i, tool := range tools {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("`")
		b.WriteString(tool)
		b.WriteString("`")
	}
	b.WriteString("\n\nUse these tools as the procedure above directs. A tool listed in gated-tools is schema-deferred: this Skill call unlocked it; discover its schema with SearchExtraTools and invoke it with ExecuteExtraTool.")
	block := b.String()
	for i := range res.Extra {
		if len(res.Extra[i].Content) > 0 && res.Extra[i].Content[0].Type == llm.BlockText {
			res.Extra[i].Content[0].Text += block
			break
		}
	}
	return res, err
}
