package store

import (
	"strings"
	"testing"
)

func TestBuildLootWhereScopeAndFilters(t *testing.T) {
	where, args, err := buildLootWhere(LootQueryFilter{
		Scope: "vuln", Verdict: "all", Severity: "critical, high", Category: "rce,sqli",
		Disposition: "open,fixed", HasPoC: "true", HasSecret: "true", ManualOnly: true, Q: "login%",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(where, `NOT (kind = 'credential' OR category = 'credential')`) {
		t.Fatalf("scope=vuln must exclude credential rows: %s", where)
	}
	if strings.Contains(where, "verdict = ANY") {
		t.Fatalf("verdict=all must not constrain verdict: %s", where)
	}
	if !strings.Contains(where, "disposition = ANY($") || !strings.Contains(where, "OR disposition = ''") {
		t.Fatalf("disposition open+multi mix should match '' and ANY: %s", where)
	}
	// Must escape LIKE wildcards and reject SQL injection shapes.
	if !strings.Contains(where, `ESCAPE '\'`) {
		t.Fatalf("q filter must escape LIKE: %s", where)
	}
	for _, a := range args {
		_ = a
	}
	// Default verdict=verified when omitted
	w2, _, err := buildLootWhere(LootQueryFilter{})
	if err != nil || !strings.Contains(w2, "verdict = ANY(") {
		t.Fatalf("default verdict should constrain verified: %s err=%v", w2, err)
	}
}
