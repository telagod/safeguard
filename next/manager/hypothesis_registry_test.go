package manager

import (
	"testing"

	"github.com/telagod/safeguard/next/store"
)

func TestNormalizeHypSigAndTargetKeys(t *testing.T) {
	a := normalizeHypSig("rce", "后台 登录绕过（admin/login）", "https://t.example.com/a")
	b := normalizeHypSig("rce", "后台登录绕过 admin/login", "https://t.example.com/b")
	if a != b {
		t.Fatalf("expected normalized signature match, got %s vs %s", a, b)
	}
	ks := store.RegistryTargetKeys("HTTPS://Example.COM:443/login?x=1")
	if len(ks) == 0 || ks[0] != "example.com" {
		t.Fatalf("unexpected target keys: %v", ks)
	}
	ks2 := store.RegistryTargetKeys("https://example.com:8443/app")
	if len(ks2) < 2 || ks2[0] != "example.com:8443" || ks2[1] != "example.com" {
		t.Fatalf("expected host:port and bare host keys, got %v", ks2)
	}
}
