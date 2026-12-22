package db

import (
	"strings"
	"testing"
)

// A start that stopped after the rule inserts and before the settings flag runs the
// seed again on the next start: it must succeed and must not duplicate a rule.
func TestSeedPersistenceApprovalRulesIsIdempotent(t *testing.T) {
	d := openTargetDB(t) // Open already ran the seed once
	names := []string{
		"[built-in] Persistent change: custom tool",
		"[built-in] Persistent change: MCP server",
		"[built-in] Persistent change: skill",
	}
	for range 2 {
		if _, err := d.Exec(`DELETE FROM settings WHERE key = 'intercept_persistence_rules_v1'`); err != nil {
			t.Fatal(err)
		}
		if err := d.seedPersistenceApprovalRules(); err != nil {
			t.Fatalf("seed re-run failed: %v", err)
		}
	}
	for _, name := range names {
		var n int
		if err := d.QueryRow(`SELECT count(*) FROM intercept_rules WHERE name = $1`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%q: %d rows, want 1", name, n)
		}
	}
	if v, _, _ := d.GetSetting("intercept_persistence_rules_v1"); v != "done" {
		t.Errorf("settings flag = %q, want done", v)
	}
}

// V2 widens the built-in patterns to the consolidated manage_* tools, but only
// when the stored pattern is still the V1 default (operator edits survive).
func TestSeedPersistenceApprovalRulesV2WidensPatterns(t *testing.T) {
	d := openTargetDB(t)
	const ruleName = "[built-in] Persistent change: custom tool"
	var orig string
	if err := d.QueryRow(`SELECT pattern FROM intercept_rules WHERE name=$1`, ruleName).Scan(&orig); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`UPDATE intercept_rules SET pattern=$1 WHERE name=$2`, orig, ruleName)
		_, _ = d.Exec(`DELETE FROM settings WHERE key='intercept_persistence_rules_v2'`)
	})

	// Reset to the V1 pattern and re-run V2.
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1 WHERE name=$2`, `^(?:create_custom_tool|update_custom_tool)$`, ruleName); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM settings WHERE key='intercept_persistence_rules_v2'`); err != nil {
		t.Fatal(err)
	}
	if err := d.seedPersistenceApprovalRulesV2(); err != nil {
		t.Fatalf("V2 seed: %v", err)
	}
	var got string
	if err := d.QueryRow(`SELECT pattern FROM intercept_rules WHERE name=$1`, ruleName).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "manage_custom_tool") {
		t.Fatalf("V2 pattern = %q, want manage_custom_tool included", got)
	}

	// An operator-edited pattern must not be overwritten.
	const edited = `^my-custom-pattern$`
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1 WHERE name=$2`, edited, ruleName); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM settings WHERE key='intercept_persistence_rules_v2'`); err != nil {
		t.Fatal(err)
	}
	if err := d.seedPersistenceApprovalRulesV2(); err != nil {
		t.Fatalf("V2 seed after edit: %v", err)
	}
	if err := d.QueryRow(`SELECT pattern FROM intercept_rules WHERE name=$1`, ruleName).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != edited {
		t.Fatalf("operator-edited pattern was overwritten: %q", got)
	}
}
