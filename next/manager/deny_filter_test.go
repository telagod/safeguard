package manager

import (
	"testing"

	"github.com/telagod/safeguard/next/store"
)

func TestFilterBotDenyRulesStripsGlobalKillSwitch(t *testing.T) {
	in := []store.EgressRule{
		{Kind: "cidr", Pattern: "0.0.0.0/0"},
		{Kind: "cidr", Pattern: "::/0"},
		{Kind: "fuzzy_domain", Pattern: "*"},
		{Kind: "domain_suffix", Pattern: "example.com"},
	}
	out := FilterBotDenyRules(in)
	if len(out) != 1 || out[0].Pattern != "example.com" {
		t.Fatalf("expected only example.com kept, got %+v", out)
	}
}
