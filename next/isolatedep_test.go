package next_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestNextHasNoLegacyImports enforces that next/ and cmd/safeguard-next never
// pull in the legacy server/, db/, agent/, intercept/, guard/ or traffic/
// packages.
func TestNextHasNoLegacyImports(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "./next/...", "../cmd/safeguard-next").CombinedOutput()
	if err != nil {
		// Fall back to running from the module root.
		out, err = exec.Command("go", "-C", "..", "list", "-deps", "./next/...", "./cmd/safeguard-next").CombinedOutput()
		if err != nil {
			t.Skipf("go list unavailable: %v (%s)", err, out)
		}
	}
	legacy := []string{
		"github.com/telagod/safeguard/server",
		"github.com/telagod/safeguard/db",
		"github.com/telagod/safeguard/agent",
		"github.com/telagod/safeguard/intercept",
		"github.com/telagod/safeguard/guard",
		"github.com/telagod/safeguard/traffic",
	}
	for _, line := range strings.Split(string(out), "\n") {
		p := strings.TrimSpace(line)
		for _, l := range legacy {
			if p == l || strings.HasPrefix(p, l+"/") {
				t.Errorf("next imports legacy package %s", p)
			}
		}
	}
}
