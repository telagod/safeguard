package agent

import (
	"context"
	"testing"
)

func TestSandboxIntentKeepsSchedulerAssignment(t *testing.T) {
	parent := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", RunDir: "main"})
	left, right := WithSandboxIntent(parent, 8), WithSandboxIntent(parent, 9)
	for j, ctx := range []context.Context{parent, left, right} {
		info, _, err := SandboxDispatchInfo(ctx)
		if err != nil || info.RunDir != []string{"main", "i8", "i9"}[j] || info.TaskID != "7" {
			t.Fatalf("identity %d: %q %v", j, info.RunDir, err)
		}
	}
}
