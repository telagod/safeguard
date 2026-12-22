package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

func testTool(name, desc string) actool.CoreTool {
	return actool.Build(actool.Spec{Name: name, Description: desc})
}

func TestWithSkillHints(t *testing.T) {
	base := []actool.CoreTool{
		testTool("record_fact", "orig"),
		testTool("ghidra_status", "orig"),
		testTool("unrelated", "orig"),
	}
	// Skill visible: routing + skill line.
	out := withSkillHints(base, map[string]bool{"finding-evidence": true, "ghidra": true})
	if d := out[0].Description(); !strings.Contains(d, "Use for exploration facts") || !strings.Contains(d, "Skill: `finding-evidence`") {
		t.Errorf("record_fact hint missing: %q", d)
	}
	if d := out[1].Description(); !strings.Contains(d, "Skill: `ghidra`") {
		t.Errorf("ghidra hint missing: %q", d)
	}
	if out[2].Description() != "orig" {
		t.Errorf("unrelated tool changed: %q", out[2].Description())
	}
	// Skill not visible: routing stays, skill line is omitted.
	out = withSkillHints(base, nil)
	if d := out[0].Description(); !strings.Contains(d, "Use for exploration facts") || strings.Contains(d, "Skill:") {
		t.Errorf("record_fact without visible skill: %q", d)
	}
	if out[1].Description() != "orig" {
		t.Errorf("ghidra hint must not appear without the skill: %q", out[1].Description())
	}
}

func TestAugmentToolsDefersOnlyPresentSkillGatedTools(t *testing.T) {
	oldAug, oldResolve := ToolAugment(), ToolResolve()
	t.Cleanup(func() {
		SetToolAugment(oldAug)
		SetToolResolve(oldResolve)
	})
	SetToolResolve(nil)
	SetToolAugment(func(context.Context, string) ([]actool.CoreTool, DeferredInfo, func()) {
		return nil, DeferredInfo{
			SkillGated:    map[string]string{"ghidra_status": "ghidra", "not_present": "ghidra"},
			VisibleSkills: map[string]bool{"ghidra": true},
		}, nil
	})
	base := []actool.CoreTool{
		testTool("ghidra_status", "orig"),
		testTool("record_fact", "orig"),
	}
	out, def, cleanup := AugmentTools(context.Background(), "worker", base)
	defer cleanup()
	if !slices.Contains(def.Deferred, "ghidra_status") {
		t.Errorf("present gated tool not deferred: %v", def.Deferred)
	}
	if slices.Contains(def.Deferred, "not_present") {
		t.Errorf("absent gated tool must not be deferred: %v", def.Deferred)
	}
	for _, tool := range out {
		if tool.Name() == "ghidra_status" && !strings.Contains(tool.Description(), "Skill: `ghidra`") {
			t.Errorf("gated tool missing skill hint: %q", tool.Description())
		}
	}
}
