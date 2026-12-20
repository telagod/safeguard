package server

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/telagod/safeguard/sandbox"
)

func TestTaskEgressProxyEndpoints(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{dir: dir, tasks: map[string]*Task{"7": {ID: "7"}, "8": {ID: "8"}}}
	root := filepath.Join(dir, "egress-audit")
	if got := m.taskEgressProxyEndpoints(7); len(got) != 0 {
		t.Fatalf("unverified runner identity: %v", got)
	}
	if _, err := sandbox.DockerDeploymentID(root, "panel"); err != nil {
		t.Fatal(err)
	}
	ep := sandbox.EgressEndpoint{
		Host: "safeguard-egress-7", IP: "172.23.0.2", HTTPPort: 3128, SocksPort: 1080,
	}
	if err := sandbox.WriteEgressEndpoint(filepath.Join(dir, "egress-audit"), "7", ep); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64][]string{
		7: {"http://safeguard-egress-panel-7:3128", "socks5://safeguard-egress-panel-7:1080"},
		8: {"http://safeguard-egress-panel-8:3128", "socks5://safeguard-egress-panel-8:1080"},
		9: nil, 0: nil,
	} {
		if got := m.taskEgressProxyEndpoints(id); !slices.Equal(got, want) {
			t.Errorf("task %d endpoints %v, want %v", id, got, want)
		}
	}
}
