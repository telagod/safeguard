package sandbox

import (
	"slices"
	"testing"
)

func TestExactScopeRoundTrip(t *testing.T) {
	req := ExecRequest{Argv: []string{"example"}, ScopeDomains: []string{"=only.invalid", "suffix.invalid", "=*.bad.invalid", "=bad.invalid,other.invalid", "="}}
	if err := ValidateExecRequest(&req); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(req.ScopeDomains, []string{"=only.invalid", "suffix.invalid"}) {
		t.Fatalf("unexpected validated scope %v", req.ScopeDomains)
	}
	p, err := NewEgressPolicy("1", req.ScopeDomains, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	assert := func() {
		t.Helper()
		for domain, want := range map[string]bool{"ONLY.INVALID.": true, "sub.only.invalid": false, "suffix.invalid": true, "sub.suffix.invalid": true, "unrelated.invalid": false} {
			if got := p.AllowsDomain(domain); got != want {
				t.Errorf("%q allowed=%t, want %t", domain, got, want)
			}
		}
	}
	assert()
	p.domainSet = nil // exercise the non-indexed policy as well
	assert()
	if scopeFingerprint([]string{"only.invalid"}, nil) == scopeFingerprint([]string{"=only.invalid"}, nil) {
		t.Fatal("narrower policy must invalidate a suffix proxy")
	}
	if err := p.SetDenyRules([]EgressDenyRule{{Kind: "exact_domain", Pattern: "only.invalid"}}); err != nil {
		t.Fatal(err)
	}
	if p.AllowsDomain("only.invalid") {
		t.Fatal("explicit deny lost against exact grant")
	}
}
