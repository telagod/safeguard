package sandbox

import (
	"context"
	"net/netip"
	"testing"
)

func TestPublicEgressPolicyAndDenyRules(t *testing.T) {
	ctx := context.Background()
	pol, err := NewEgressPolicy("42", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pol.AllowPublicEgress = true
	if err := pol.SetDenyRules([]EgressDenyRule{
		{Kind: "fuzzy_domain", Pattern: ".gov.cn"},
		{Kind: "domain_suffix", Pattern: "*.blocked.org"},
		{Kind: "exact_domain", Pattern: "secret.example.com."},
		{Kind: "exact_ip", Pattern: "8.8.4.4"},
		{Kind: "cidr", Pattern: "198.51.100.0/24"},
		{Kind: "fuzzy_ip", Pattern: "203.0.113."},
	}); err != nil {
		t.Fatal(err)
	}
	pol.Resolver = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "public.example.com":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "internal.example.com":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("169.254.169.254")}, nil
		case "mixed.example.com":
			return []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("93.184.216.34")}, nil
		case "blockedip.example.com":
			return []netip.Addr{netip.MustParseAddr("198.51.100.42")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
		}
	}

	if !pol.HostInScope("public.example.com") || !pol.HostInScope("8.8.8.8") {
		t.Fatal("expected public host/IP in scope when AllowPublicEgress is true")
	}
	for _, blocked := range []string{
		"www.gov.cn", "sub.blocked.org", "secret.example.com",
		"8.8.4.4", "198.51.100.5", "203.0.113.9",
		"127.0.0.1", "10.0.0.1", "172.16.5.5", "192.168.1.1", "169.254.169.254", "100.100.100.200", "::1", "fe80::1",
	} {
		if pol.HostInScope(blocked) {
			t.Errorf("HostInScope(%q) = true, want false", blocked)
		}
		if _, err := pol.ResolveAndCheck(ctx, blocked); err == nil {
			t.Errorf("ResolveAndCheck(%q) succeeded, want denied", blocked)
		}
	}

	if addr, err := pol.ResolveAndCheck(ctx, "public.example.com"); err != nil || addr.String() != "93.184.216.34" {
		t.Fatalf("ResolveAndCheck(public.example.com) = %v, %v", addr, err)
	}
	if addr, err := pol.ResolveAndCheck(ctx, "8.8.8.8"); err != nil || addr.String() != "8.8.8.8" {
		t.Fatalf("ResolveAndCheck(8.8.8.8) = %v, %v", addr, err)
	}
	if err := pol.CheckURL(ctx, "https://public.example.com/path"); err != nil {
		t.Fatalf("CheckURL(public) = %v", err)
	}
	if err := pol.CheckURL(ctx, "https://www.gov.cn/"); err == nil {
		t.Fatal("CheckURL(gov.cn) succeeded despite block rule")
	}
	if err := pol.CheckURL(ctx, "https://mixed.example.com/"); err == nil {
		t.Fatal("CheckURL(mixed) succeeded despite private answer")
	}
	if err := pol.CheckURL(ctx, "https://blockedip.example.com/"); err == nil {
		t.Fatal("CheckURL(blockedip) succeeded despite CIDR block rule")
	}
	if _, err := pol.ResolveAndCheck(ctx, "internal.example.com"); err == nil {
		t.Fatal("ResolveAndCheck(internal) succeeded despite private answers")
	}
	if _, err := pol.ResolveAndCheck(ctx, "blockedip.example.com"); err == nil {
		t.Fatal("ResolveAndCheck(blockedip) succeeded despite CIDR block rule")
	}

	// Explicit scope allowlist still cannot override an operator deny rule.
	scoped, err := NewEgressPolicy("42", []string{"secret.example.com"}, []string{"198.51.100.0/24"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := scoped.SetDenyRules(pol.DenyRules); err != nil {
		t.Fatal(err)
	}
	if scoped.AllowsDomain("secret.example.com") {
		t.Fatal("AllowsDomain allowed explicitly blocked domain")
	}
	if _, err := scoped.ResolveAndCheck(ctx, "198.51.100.7"); err == nil {
		t.Fatal("ResolveAndCheck allowed explicitly blocked IP")
	}
}

func TestPrefixOverlapsDefaultDenied(t *testing.T) {
	for _, overlap := range []string{
		"0.0.0.0/0", "10.0.0.0/8", "1.0.0.0/5", "192.168.1.0/24",
		"169.254.0.0/16", "100.64.0.0/10", "127.0.0.1/32",
		"::/0", "fc00::/7", "fe80::/10", "2001:db8::/32",
	} {
		pfx := netip.MustParsePrefix(overlap)
		if !PrefixOverlapsDefaultDenied(pfx) {
			t.Errorf("PrefixOverlapsDefaultDenied(%s) = false, want true", overlap)
		}
	}
	for _, pub := range []string{"8.8.8.0/24", "1.1.1.0/24", "203.0.113.0/24", "2606:4700::/32"} {
		pfx := netip.MustParsePrefix(pub)
		if PrefixOverlapsDefaultDenied(pfx) {
			t.Errorf("PrefixOverlapsDefaultDenied(%s) = true, want false", pub)
		}
	}
}

func TestEgressPolicyFingerprintBackwardCompat(t *testing.T) {
	base := scopeFingerprint([]string{"b.example", "a.example"}, []string{"1.1.1.0/24"})
	fp, err := egressPolicyFingerprint([]string{"b.example", "a.example"}, []string{"1.1.1.0/24"}, false, nil)
	if err != nil || fp != base {
		t.Fatalf("default fingerprint = %q (err=%v), want %q", fp, err, base)
	}
	fpPub, err := egressPolicyFingerprint([]string{"b.example", "a.example"}, []string{"1.1.1.0/24"}, true, []EgressDenyRule{{Kind: "fuzzy_domain", Pattern: ".gov.cn"}})
	if err != nil || fpPub == base {
		t.Fatalf("public egress fingerprint = %q (err=%v), want distinct", fpPub, err)
	}
}

func TestPrefixWithinDefaultDenied(t *testing.T) {
	for _, raw := range []string{
		"10.0.0.0/8", "172.16.0.0/12", "192.168.1.0/24", "127.0.0.1/32",
		"100.64.0.0/10", "169.254.0.0/16", "224.0.0.0/4", "0.0.0.0/8",
		"fc00::/7", "fe80::/10", "2001:db8::/32", "::1/128", "::ffff:10.0.0.0/104",
		"64:ff9b::/96",
	} {
		if !PrefixWithinDefaultDenied(netip.MustParsePrefix(raw)) {
			t.Errorf("PrefixWithinDefaultDenied(%s) = false, want true", raw)
		}
	}
	for _, raw := range []string{
		"0.0.0.0/0", "::/0", "1.0.0.0/5", "8.8.8.0/24", "2001:4860::/32",
		"64:ff9b::/95",
	} {
		if PrefixWithinDefaultDenied(netip.MustParsePrefix(raw)) {
			t.Errorf("PrefixWithinDefaultDenied(%s) = true, want false (spans public space)", raw)
		}
	}
}
