package agent

import "testing"

func TestBuiltinToolsHaveCategories(t *testing.T) {
	for _, seed := range BuiltinToolSeeds() {
		if c := ToolCategory(seed.Key); c == "" || c == "other" {
			t.Errorf("tool %s has no category (got %q)", seed.Key, c)
		}
	}
	if got := ToolCategory("traffic_search"); got != "traffic" {
		t.Errorf("traffic_search category = %q, want traffic", got)
	}
	if got := ToolCategory("unknown_tool_xyz"); got != "other" {
		t.Errorf("unknown tool category = %q, want other", got)
	}
}
