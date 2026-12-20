package sandbox

import (
	"slices"
	"testing"
)

func TestRunPolicyBindsDirectoryIndependentlyOfCommand(t *testing.T) {
	for _, pair := range [][2]string{{"", "/workspace/i3"}, {"i3", "/workspace/main"}, {"i3", "/workspace/i33"}, {"i3", "/workspace/i3/../i4"}, {"i03", ""}, {"main/..", ""}} {
		req := ExecRequest{RunDir: pair[0], Workdir: pair[1]}
		if err := req.applyRunPolicy(true); err == nil {
			t.Errorf("accepted %v", pair)
		}
	}
	r := ExecRequest{RunDir: "i3", Workdir: "/workspace", TimeoutMS: 200, Argv: []string{"true", "--restrict-run=i9"}}
	if err := r.applyRunPolicy(true); err != nil || r.Workdir != "/workspace/i3" {
		t.Fatalf("bound directory: %q %v", r.Workdir, err)
	}
	want := []string{"/usr/local/bin/safeguard-exec-wrap", "--restrict-run-v3=i3", "--cwd=.", "200", "--", "true", "--restrict-run=i9"}
	if !slices.Equal(r.wrapperCommand(), want) {
		t.Fatal("missing wrapper fence")
	}
	pod := kubeExecArgv(r, "127.0.0.1")
	if !slices.Equal(pod[len(pod)-len(want):], want) {
		t.Fatal("kube lost wrapper fence")
	}
	r.Workdir = "/workspace/i3/nested"
	if r.initialDirectory() != "/workspace" || r.wrapperCommand()[2] != "--cwd=nested" || kubeExecArgv(r, "127.0.0.1")[3] != "/workspace" {
		t.Fatal("runtime dereferenced untrusted working directory")
	}
	if err := r.applyRunPolicy(false); err != nil || r.wrapperCommand()[2] != "--" {
		t.Fatal("shared mode protocol changed")
	}
}

func TestRunPolicyRefusesUnboundExecAndSharedSidecar(t *testing.T) {
	b := &DockerBackend{cfg: DockerConfig{RestrictRunAccess: true}}
	if _, err := b.Exec(t.Context(), "7", ExecRequest{Argv: []string{"true"}}); err == nil {
		t.Fatal("unbound")
	}
	if _, err := b.MCP(t.Context(), "7", MCPRequest{}); err == nil {
		t.Fatal("task-wide sidecar")
	}
	k := &KubernetesBackend{cfg: KubeConfig{RestrictRunAccess: true}}
	if _, err := k.Exec(t.Context(), "7", ExecRequest{Argv: []string{"true"}}); err == nil {
		t.Fatal("unbound kube")
	}
}
