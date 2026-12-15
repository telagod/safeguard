package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/skill"
)

// TestCustomSkillsIntegrity verifies that skills/ matches the 7 Xiao1an/ARTEX-God
// skills and that every SKILL.md frontmatter parses cleanly with matching name,
// non-empty description, and ScopeSentry MCP gating on scopesentry.
func TestCustomSkillsIntegrity(t *testing.T) {
	reg, err := skill.LoadDir(filepath.Join("..", "skills"))
	if err != nil {
		t.Fatalf("LoadDir(../skills): %v", err)
	}
	want := []string{
		"ai-key-valuation",
		"api-recon",
		"artex-auth-rce",
		"business-logic-exploit",
		"deep-penetration",
		"iot-protocols",
		"lateral-movement",
		"mqtt-iov",
		"playwright-cli",
		"post-exploit-getshell",
		"satcom-recon",
		"scopesentry",
	}
	var got []string
	var hasScopeSentryMCP bool
	for _, sk := range reg.List() {
		dirName := filepath.Base(sk.Dir)
		got = append(got, dirName)
		if sk.Name != dirName {
			t.Errorf("skill dir %q has mismatched frontmatter name %q", dirName, sk.Name)
		}
		if strings.TrimSpace(sk.Description) == "" {
			t.Errorf("skill %q has empty description", dirName)
		}
		if dirName == "scopesentry" && slices.Contains(sk.MCPs, "ScopeSentry") {
			hasScopeSentryMCP = true
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("skills mismatch: got %v, want %v", got, want)
	}
	if !hasScopeSentryMCP {
		t.Fatalf("scopesentry skill must declare mcps: ScopeSentry")
	}
}
