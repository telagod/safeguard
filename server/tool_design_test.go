package server

import (
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
)

// Consolidated platform tools must expose an action enum and say what each
// action does in the description (best practice: one tool per workflow, explicit
// action parameter, onboarding-style description).
func TestPlatformToolsUseActionEnums(t *testing.T) {
	s := &Server{}
	for _, tool := range []actool.CoreTool{s.toolManageSkill(), s.toolManageCustomTool(), s.toolManageMCP()} {
		props, _ := tool.InputSchema()["properties"].(map[string]any)
		action, _ := props["action"].(map[string]any)
		if action == nil {
			t.Errorf("%s: schema has no action property", tool.Name())
			continue
		}
		var n int
		switch enum := action["enum"].(type) {
		case []string:
			n = len(enum)
		case []any:
			n = len(enum)
		}
		if n < 2 {
			t.Errorf("%s: action enum has %d values, want at least 2", tool.Name(), n)
		}
		if !strings.Contains(tool.Description(), "action=") {
			t.Errorf("%s: description does not explain the action values", tool.Name())
		}
	}
}

// Host tools must have unique keys and non-empty descriptions: duplicates shadow
// each other in the registry, and an empty description leaves the model guessing.
func TestHostToolCatalogUniqueAndDescribed(t *testing.T) {
	s := &Server{}
	var tools []actool.CoreTool
	tools = append(tools, s.orchestrationTools()...)
	tools = append(tools, s.platformTools()...)
	tools = append(tools, s.findingRetestTools()...)
	tools = append(tools, s.lootVerifierTools()...)
	tools = append(tools,
		s.toolJSHarvest(), s.toolMPASpider(), s.toolWaybackCDX(),
		s.toolReportCapabilityGap(), s.toolListAgents(), s.toolDelegate(),
		s.toolGenerateActionReport(), s.toolSyncTaskBriefing(),
		s.toolMemorySearch(), s.toolMemoryRecord(),
	)
	seen := map[string]bool{}
	for _, tool := range tools {
		if tool.Name() == "" || strings.TrimSpace(tool.Description()) == "" {
			t.Errorf("tool %q has an empty name or description", tool.Name())
		}
		if seen[tool.Name()] {
			t.Errorf("duplicate host tool key %q", tool.Name())
		}
		seen[tool.Name()] = true
		if c := agent.ToolCategory(tool.Name()); c == "" || c == "other" {
			t.Errorf("host tool %q has no category (got %q)", tool.Name(), c)
		}
	}
}
