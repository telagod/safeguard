package agent

import "testing"

func TestSkipBroadPublicEgressCIDR(t *testing.T) {
	for _, tc := range []struct {
		kind, val string
		want      bool
	}{
		{"cidr", "0.0.0.0/0", true},
		{"cidr", "::/0", true},
		{"cidr", "1.0.0.0/5", true},
		{"cidr", "10.0.0.0/8", false}, // entirely private: still needs operator approval
		{"cidr", "192.168.1.0/24", false},
		{"cidr", "203.0.113.0/24", false}, // public-only entry still requires operator approval
		{"ip", "0.0.0.0/0", true},
		{"ip", "10.0.0.1", false},
		{"root_domain", "example.com", false},
	} {
		if got := skipBroadPublicEgressCIDR(tc.kind, tc.val); got != tc.want {
			t.Errorf("skipBroadPublicEgressCIDR(%q, %q) = %v, want %v", tc.kind, tc.val, got, tc.want)
		}
	}
}
