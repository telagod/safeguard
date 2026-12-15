package intercept

import (
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestTargetGatePublicEgressNoApproval(t *testing.T) {
	g := newGate(t)
	g.ic.publicEgressOverride = func() bool { return true }
	g.res.set("public.example.com", "93.184.216.34")
	g.res.set("internal.example.com", "10.0.0.5")
	g.res.set("blocked.gov.cn", "203.0.113.20")
	g.res.set("blockedip.example.com", "198.51.100.77")
	g.store.rules = []db.AssetInterceptRule{
		{Enabled: true, Kind: "fuzzy_domain", Pattern: ".gov.cn"},
		{Enabled: true, Kind: "cidr", Pattern: "198.51.100.0/24"},
	}

	// 1. Public domain & public IP pass WebFetch/CheckTargets with zero approval request.
	g.passes("public domain WebFetch", g.fetch("https://public.example.com/api"))
	g.passes("public IP WebFetch", g.fetch("http://8.8.8.8/"))

	// 2. RuntimeEgress Bash passes public domain even when a block rule forces classic scan.
	rctx := WithRuntimeEgress(g.ctx())
	reqs, res := g.ic.CheckTargets(rctx, g.scope, "Bash", []byte(`{"command":"curl https://public.example.com/"}`))
	if res.Code != "" || len(reqs) != 0 {
		t.Fatalf("runtime-egress Bash public domain = (%+v, %+v), want pass", reqs, res)
	}

	// 3. Operator block rules (domain & resolved IP CIDR) STILL hard-block!
	if v := g.fetch("https://blocked.gov.cn/"); v.res.Code != TargetRuleBlocked {
		t.Fatalf("blocked .gov.cn WebFetch = %+v, want TargetRuleBlocked", v.res)
	}
	if _, res := g.ic.CheckTargets(rctx, g.scope, "Bash", []byte(`{"command":"curl https://blocked.gov.cn/"}`)); res.Code != TargetRuleBlocked {
		t.Fatalf("blocked .gov.cn Bash = %+v, want TargetRuleBlocked", res)
	}
	if v := g.fetch("https://blockedip.example.com/"); v.res.Code != TargetRuleBlocked {
		t.Fatalf("blocked CIDR WebFetch = %+v, want TargetRuleBlocked", v.res)
	}

	// 4. Loopback / private / metadata IPs (and domains resolving to them) STILL stay gated!
	for _, priv := range []string{"http://127.0.0.1/", "http://10.0.0.1/", "http://169.254.169.254/latest/meta-data/", "https://internal.example.com/"} {
		v := g.fetch(priv)
		if v.res.Code != "" || len(v.reqs) == 0 {
			t.Fatalf("private/internal destination %s was not gated: %+v", priv, v)
		}
	}

	// 5. Env kill-switch forces no-approval off immediately.
	t.Setenv("SAFEGUARD_WORKER_PUBLIC_EGRESS_NO_APPROVAL", "0")
	v := g.fetch("https://public.example.com/api")
	if v.res.Code != "" || len(v.reqs) != 1 || v.reqs[0].Reason != "no_pin" {
		t.Fatalf("kill-switch did not re-enable target gate: %+v", v)
	}
}
