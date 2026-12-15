package agent

import (
	"strings"
	"testing"

	"github.com/telagod/safeguard/sandbox"
)

func TestWorkerEgressRotationPrompt(t *testing.T) {
	prev := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(prev) })

	block := workerEgressRotationBlock()
	for _, want := range []string{"Egress IP rotation", "NEW TCP/HTTP connection", "429", "requests.Session", "seq 1 20"} {
		if !strings.Contains(block, want) {
			t.Fatalf("egress rotation block missing %q:\n%s", want, block)
		}
	}
	staticPart, _ := workerSystemParts("127.0.0.1:8788", "/ca.pem", "/data", "/data/tasks/1/i1")
	if !strings.Contains(staticPart, "**Egress IP rotation & rate-limit handling (sandbox)**") {
		t.Fatalf("sandbox worker system prompt missing egress rotation block")
	}
}
