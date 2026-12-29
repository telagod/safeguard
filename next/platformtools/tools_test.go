package platformtools

import (
	"testing"

	"github.com/telagod/safeguard/next/store"
)

func TestScopeCheck(t *testing.T) {
	r := &store.Run{ScopeDomains: []string{"example.com"}, ScopeCIDRs: []string{"10.10.0.0/16"}, AllowPublicEgress: false}
	if err := ScopeCheck(r, "https://api.example.com/a"); err != nil {
		t.Fatalf("in-scope domain rejected: %v", err)
	}
	if err := ScopeCheck(r, "http://10.10.2.3:8080/"); err != nil {
		t.Fatalf("in-scope CIDR rejected: %v", err)
	}
	if err := ScopeCheck(r, "https://evil.test/"); err == nil {
		t.Fatal("out-of-scope domain must be rejected")
	}
}

func TestAssetNormalizeDedup(t *testing.T) {
	a1, err := normalizeAsset(AssetInput{Type: "subdomain", Domain: "API.Example.COM", Port: 80})
	if err != nil || a1.Domain != "api.example.com" || a1.RootDomain != "example.com" || a1.DedupKey != "subdomain:api.example.com" {
		t.Fatalf("unexpected normalization: %+v err=%v", a1, err)
	}
	svc, _ := normalizeAsset(AssetInput{Type: "service", URL: "https://api.example.com/v1", Port: 443})
	if svc.Type != "service" || svc.Port != 443 || svc.RootDomain != "example.com" {
		t.Fatalf("url service normalization wrong: %+v", svc)
	}
}
