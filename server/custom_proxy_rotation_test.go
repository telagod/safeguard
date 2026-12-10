package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

func boolPtr(v bool) *bool { return &v }

func TestCustomProxyRotationConfigValidation(t *testing.T) {
	cfg, err := validateProxyPoolRotationConfig(ProxyPoolRotationConfig{
		Mode:          " interval ",
		IntervalSec:   120,
		SkipUnhealthy: true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Mode != "interval" || cfg.IntervalSec != 120 || !cfg.SkipUnhealthy {
		t.Fatalf("normalized config = %+v", cfg)
	}

	cfg, err = validateProxyPoolRotationConfig(ProxyPoolRotationConfig{Mode: "", IntervalSec: 0})
	if err != nil {
		t.Fatalf("empty defaults error: %v", err)
	}
	if cfg.Mode != "off" || cfg.IntervalSec != defaultProxyRotateIntervalSec {
		t.Fatalf("defaulted config = %+v", cfg)
	}

	for _, bad := range []ProxyPoolRotationConfig{
		{Mode: "random", IntervalSec: 300},
		{Mode: "interval", IntervalSec: 10},
		{Mode: "interval", IntervalSec: 999999},
	} {
		if _, err := validateProxyPoolRotationConfig(bad); err == nil {
			t.Fatalf("expected error for invalid config %+v", bad)
		}
	}
}

func TestCustomProxySelectNextCandidate(t *testing.T) {
	entries := []db.ProxyPoolEntry{
		{ID: 1, Label: "p1", Address: "http://127.0.0.1:1001", Enabled: true, Active: true, LastCheckOK: boolPtr(true)},
		{ID: 2, Label: "p2-down", Address: "http://127.0.0.1:1002", Enabled: true, Active: false, LastCheckOK: boolPtr(false)},
		{ID: 3, Label: "p3-disabled", Address: "http://127.0.0.1:1003", Enabled: false, Active: false, LastCheckOK: boolPtr(true)},
		{ID: 4, Label: "p4", Address: "http://127.0.0.1:1004", Enabled: true, Active: false, LastCheckOK: nil},
	}

	// skipUnhealthy=true skips p2-down and disabled p3, advancing from p1 -> p4.
	next, count, ok := selectNextProxyPoolCandidate(entries, true)
	if !ok || count != 2 || next.ID != 4 {
		t.Fatalf("got next=%d count=%d ok=%v, want next=4 count=2 ok=true", next.ID, count, ok)
	}

	// skipUnhealthy=false includes p2-down and advances p1 -> p2.
	next, count, ok = selectNextProxyPoolCandidate(entries, false)
	if !ok || count != 3 || next.ID != 2 {
		t.Fatalf("got next=%d count=%d ok=%v, want next=2 count=3 ok=true", next.ID, count, ok)
	}

	// Active node unhealthy while another healthy node exists -> jumps to healthy node even if count=1.
	entries[0].LastCheckOK = boolPtr(false)
	next, count, ok = selectNextProxyPoolCandidate(entries, true)
	if !ok || count != 1 || next.ID != 4 || next.Active {
		t.Fatalf("expected switch to healthy non-active node 4, got next=%+v count=%d ok=%v", next, count, ok)
	}

	// When all enabled entries failed health checks, fallback still rotates among enabled entries.
	entries[3].LastCheckOK = boolPtr(false)
	next, count, ok = selectNextProxyPoolCandidate(entries, true)
	if !ok || count != 3 || next.ID != 2 {
		t.Fatalf("fallback expected next=2 count=3, got next=%d count=%d ok=%v", next.ID, count, ok)
	}

	// All disabled -> no candidate.
	for i := range entries {
		entries[i].Enabled = false
	}
	if _, _, ok := selectNextProxyPoolCandidate(entries, true); ok {
		t.Fatal("expected no candidate when all entries disabled")
	}
}

func TestCustomProxyProbeAddressSuccessAndHidesSecrets(t *testing.T) {
	var gotAuth string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Proxy-Authorization")
		_, _ = w.Write([]byte("198.51.100.42\n"))
	}))
	defer proxy.Close()

	oldURL := globalProxyTestURL
	globalProxyTestURL = "http://egress-check.test/"
	defer func() { globalProxyTestURL = oldURL }()

	addr := strings.Replace(proxy.URL, "http://", "http://u:topsecretpw@", 1)
	ok, latencyMS, ip, errMsg := probeProxyAddress(context.Background(), addr)
	if !ok || ip != "198.51.100.42" || errMsg != "" || latencyMS < 0 {
		t.Fatalf("probe failed: ok=%v latency=%d ip=%q err=%q", ok, latencyMS, ip, errMsg)
	}
	if gotAuth == "" {
		t.Fatal("expected Proxy-Authorization header to be forwarded")
	}

	// Unreachable proxy must fail without leaking credentials.
	ok, _, _, errMsg = probeProxyAddress(context.Background(), "http://u:topsecretpw@127.0.0.1:1")
	if ok || errMsg == "" {
		t.Fatalf("expected error for unreachable proxy, got ok=%v err=%q", ok, errMsg)
	}
	if strings.Contains(errMsg, "topsecretpw") {
		t.Fatalf("error message leaked credentials: %q", errMsg)
	}
}
