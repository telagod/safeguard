package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestKubeProxyDNSCheck(t *testing.T) {
	tmp := t.TempDir()
	// Capture arguments instead of performing a lookup on the test host.
	if err := os.WriteFile(filepath.Join(tmp, "getent"), []byte("#!/bin/sh\nprintf '%s %s' \"$1\" \"$2\"\nexit \"$STATUS\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, namespace, config, want string
		lookupFails                   bool
	}{
		{"default", "lab", "search lab.svc.cluster.local svc.cluster.local cluster.local", "hosts kubernetes.default.svc.cluster.local.", false},
		{"custom", "lab", "nameserver 10.0.0.10\nsearch other.invalid\tlab.svc.internal.example. svc.internal.example\noptions ndots:1", "hosts kubernetes.default.svc.internal.example.", false},
		{"namespace named svc", "svc", "search svc.svc.cluster.local svc.cluster.local", "hosts kubernetes.default.svc.cluster.local.", false},
		{"failed lookup", "lab", "search lab.svc.example", "hosts kubernetes.default.svc.example.", true},
		{"wrong namespace", "lab", "search other.svc.example corp.example", "", false},
		{"commented out", "lab", "search example # lab.svc.invalid", "", false},
		{"invalid suffix", "lab", "search lab.svc.bad..name", "", false},
		{"unavailable", "lab", "options ndots:1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "resolv.conf")
			if err := os.WriteFile(path, []byte(tc.config+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "bash", "-ec", kubeProxyDNSCheck, "cluster-dns", tc.namespace, path)
			status := "0"
			if tc.lookupFails {
				status = "2"
			}
			cmd.Env = []string{"PATH=" + tmp, "STATUS=" + status}
			got, err := cmd.CombinedOutput()
			wantSuccess := tc.want != "" && !tc.lookupFails
			if string(got) != tc.want || (err == nil) != wantSuccess {
				t.Fatalf("DNS probe returned %q (%v), want %q, success=%v", got, err, tc.want, wantSuccess)
			}
		})
	}
}
