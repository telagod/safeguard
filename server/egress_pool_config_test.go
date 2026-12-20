package server

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

func TestProxyPoolStickyModeAndRunnerIDs(t *testing.T) {
	cfg, err := validateProxyPoolRotationConfig(ProxyPoolRotationConfig{Mode: " sticky ", IntervalSec: 300})
	if err != nil || cfg.Mode != proxyRotateModeSticky {
		t.Fatalf("sticky config = (%+v, %v), want sticky accepted", cfg, err)
	}
	ok := true
	entries := []db.ProxyPoolEntry{
		{ID: 11, Label: "a", Address: "http://a.example:3128", Enabled: true, LastCheckOK: &ok},
		{ID: 12, Label: "b", Address: "http://b.example:3128", Enabled: false, LastCheckOK: &ok},
		{ID: 13, Label: "c", Address: "http://c.example:3128", Enabled: true},
	}
	urls, raw, ids := eligibleProxyRunnerList(entries, true)
	if len(urls) != 2 || len(raw) != 2 || len(ids) != 2 || ids[0] != "11" || ids[1] != "13" {
		t.Fatalf("runner list = urls=%v raw=%v ids=%v", urls, raw, ids)
	}
	if raw[0] != "http://a.example:3128" || raw[1] != "http://c.example:3128" {
		t.Fatalf("raw proxies = %v", raw)
	}

	picker := newStickyProxyPicker(urls)
	reqA := mustProxyRequest(t, "http://same.example/one")
	reqA2 := mustProxyRequest(t, "http://same.example/two")
	reqB := mustProxyRequest(t, "http://other.example/")
	ua, err := picker(reqA)
	if err != nil {
		t.Fatal(err)
	}
	ua2, err := picker(reqA2)
	if err != nil || ua2.String() != ua.String() {
		t.Fatalf("sticky picker changed host assignment: %v vs %v err=%v", ua, ua2, err)
	}
	ub, err := picker(reqB)
	if err != nil {
		t.Fatal(err)
	}
	if ub.String() != urls[1].String() && ub.String() != urls[0].String() {
		t.Fatalf("unexpected picker URL %v", ub)
	}
}

func mustProxyRequest(t *testing.T, raw string) *http.Request {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.URL = u
	return req
}

func TestRouterProxyConfigHelperDoesNotLeakSecrets(t *testing.T) {
	raw, err := sandbox.EgressRouterProxyURL("http://router.example:8790", "secret", "task-9")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host != "router.example:8790" || u.User.Username() != "task-9" {
		t.Fatalf("router URL = %q err=%v", raw, err)
	}
	pass, _ := u.User.Password()
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("task-9:"+pass))
	if id, ok := sandbox.ParseEgressRouterProxyAuth(auth, "secret"); !ok || id != "task-9" {
		t.Fatalf("round-trip router auth = (%q,%v)", id, ok)
	}
	if strings.Contains(raw, "pool") || strings.Contains(raw, "s3cret") {
		t.Fatalf("router URL leaked unexpected info: %q", raw)
	}
}
