package server

import (
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/telagod/safeguard/sandbox"
)

func TestTaskEgressProxyEndpoints(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{dir: dir, tasks: map[string]*Task{"7": {ID: "7"}, "8": {ID: "8"}}}
	ep := sandbox.EgressEndpoint{
		Host: "safeguard-egress-7", IP: "172.23.0.2", HTTPPort: 3128, SocksPort: 1080,
	}
	if err := sandbox.WriteEgressEndpoint(filepath.Join(dir, "egress-audit"), "7", ep); err != nil {
		t.Fatal(err)
	}
	got := m.taskEgressProxyEndpoints()
	want := []string{
		"http://safeguard-egress-7:3128",
		"socks5://safeguard-egress-7:1080",
		"http://safeguard-egress-8:3128",
		"socks5://safeguard-egress-8:1080",
		"http://172.23.0.2:3128",
		"socks5://172.23.0.2:1080",
	}
	if !slices.Equal(got, want) {
		sort.Strings(got)
		sort.Strings(want)
		if !slices.Equal(got, want) {
			t.Fatalf("taskEgressProxyEndpoints = %v, want %v", got, want)
		}
	}
}
