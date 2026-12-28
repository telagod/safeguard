package next_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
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

// TestServerCannotBypassSupervisorForRunMutations is a code-enforced boundary:
// next/server handlers must NEVER call Manager.Create/Stop/Extend/AddScope/
// UpdateDenyRules/UpdateProfiles/DeleteRun directly. All such calls go through
// agents.Facade (which enforces origin, audit attribution, and the optional
// strict_supervisor_dispatch mode). Only Supervisor and Facade touch RunController.
func TestServerCannotBypassSupervisorForRunMutations(t *testing.T) {
	files, err := filepath.Glob("server/*.go")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := map[string]bool{
		"Create": true, "Stop": true, "Extend": true, "AddScope": true,
		"UpdateDenyRules": true, "UpdateProfiles": true, "DeleteRun": true, "SteerRun": true,
	}
	for _, f := range files {
		fset := token.NewFileSet()
		astFile, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Walk call expressions for s.Manager.<Mutation>(...) expressions with parent chain s.Manager.<Method>.
		ast.Inspect(astFile, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !forbidden[sel.Sel.Name] {
				return true
			}
			if mgrSel, ok := sel.X.(*ast.SelectorExpr); ok {
				if id, ok := mgrSel.X.(*ast.Ident); ok && id.Name == "s" && mgrSel.Sel.Name == "Manager" {
					pos := fset.Position(call.Pos())
					t.Errorf("%s: direct call s.Manager.%s() forbidden; use s.Facade instead (only supervisor/facade may mutate runs)", pos, sel.Sel.Name)
				}
			}
			return true
		})
	}
}
