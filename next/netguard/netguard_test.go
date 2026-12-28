package netguard

import (
	"context"
	"net/netip"
	"testing"
)

func TestIsPublicIP(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":         true,
		"1.1.1.1":         true,
		"2606:4700::1111": true,
		"127.0.0.1":       false,
		"10.0.0.1":        false,
		"172.16.5.5":      false,
		"192.168.1.1":     false,
		"169.254.169.254": false,
		"100.64.0.1":      false,
		"0.0.0.0":         false,
		"192.0.2.1":       false,
		"::1":             false,
		"fe80::1":         false,
	}
	for s, want := range cases {
		ip := netip.MustParseAddr(s)
		if got := IsPublicIP(ip); got != want {
			t.Errorf("IsPublicIP(%s)=%v want %v", s, got, want)
		}
	}
}

func TestValidateURLLoopbackBlockedUnlessAllowed(t *testing.T) {
	g := New()
	if _, err := g.ValidateURL(context.Background(), "http://127.0.0.1:11434/v1"); err == nil {
		t.Fatal("loopback URL should be rejected by default")
	}
	g.AllowEndpoint("127.0.0.1:11434")
	if _, err := g.ValidateURL(context.Background(), "http://127.0.0.1:11434/v1"); err != nil {
		t.Fatalf("allow-listed endpoint should pass: %v", err)
	}
	if _, err := g.ValidateURL(context.Background(), "ftp://8.8.8.8/"); err == nil {
		t.Fatal("ftp scheme should be rejected")
	}
	if _, err := g.ValidateURL(context.Background(), "http://169.254.169.254/latest/meta-data"); err == nil {
		t.Fatal("metadata IP should be rejected")
	}
}

func TestValidateProxyURL(t *testing.T) {
	g := New()
	if _, err := g.ValidateProxyURL(context.Background(), "socks5://8.8.8.8:1080"); err != nil {
		t.Fatalf("public socks proxy should pass: %v", err)
	}
	if _, err := g.ValidateProxyURL(context.Background(), "http://10.1.2.3:8080"); err == nil {
		t.Fatal("private proxy should be rejected without allow-list")
	}
	if _, err := g.ValidateProxyURL(context.Background(), "socks5://8.8.8.8"); err == nil {
		t.Fatal("proxy without port should be rejected")
	}
}

func TestDialContextBlocksNonPublicLiteral(t *testing.T) {
	g := New()
	_, err := g.DialContext(context.Background(), "tcp", "127.0.0.1:1")
	if err == nil {
		t.Fatal("dial to loopback should be blocked")
	}
}
