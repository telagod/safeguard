package manager

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/workspace"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// TestStrictRunnerRealIsolation runs against a REAL run_isolation=required
// safeguard-runner container. Enable via env:
//
//	NEXT_SANDBOX_URL=http://<ip>:8789
//	NEXT_SANDBOX_TOKEN=...
//	NEXT_SANDBOX_WS_ROOT=/abs/host/tasks   (same path mounted into runner)
//	NEXT_SANDBOX_AU_ROOT=/abs/host/audit
func TestStrictRunnerRealIsolation(t *testing.T) {
	runnerURL := os.Getenv("NEXT_SANDBOX_URL")
	if runnerURL == "" {
		t.Skip("NEXT_SANDBOX_URL not set; skipping real strict runner test")
	}
	wsRoot := os.Getenv("NEXT_SANDBOX_WS_ROOT")
	auRoot := os.Getenv("NEXT_SANDBOX_AU_ROOT")
	token := os.Getenv("NEXT_SANDBOX_TOKEN")

	prodCli, err := prodsandbox.NewPolicyClient(prodsandbox.PanelConfig{
		RunnerURL: runnerURL, RunnerToken: token, RunIsolation: prodsandbox.ModeRequired,
	}, func(ctx context.Context, id string, rev int64) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	h, err := prodCli.Health(ctx)
	if err != nil || h.RunIsolation != prodsandbox.ModeRequired {
		t.Fatalf("runner is not strict required mode: %+v err=%v", h, err)
	}

	taskID := "spiketask01"
	leaf := "i101" // non-main RunDir!
	if err := workspace.PrepareTaskRun(wsRoot, auRoot, taskID, leaf); err != nil {
		t.Fatalf("PrepareTaskRun: %v", err)
	}

	// Scope: allow ONLY example.com (and its subdomains), NOT public egress.
	b, err := orch.NewBackend(orch.BackendConfig{
		TaskID:            taskID,
		RunDir:            leaf,
		RootDir:           "/workspace/" + leaf,
		ProdClient:        prodCli,
		PolicyRevision:    1,
		ScopeDomains:      []string{"example.com"},
		ScopeCIDRs:        nil,
		AllowPublicEgress: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Log("=== 1. Allowed scope command ===")
	res, err := b.Exec(ctx, orch.ExecRequest{
		Argv:      []string{"bash", "-c", "echo HOME=$HOME TMPDIR=$TMPDIR && pwd && curl -s -o /dev/null -w 'HTTP_CODE=%{http_code}\\n' https://example.com/"},
		Workdir:   "/workspace/" + leaf,
		TimeoutMS: 60000,
	})
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	t.Logf("exit=%d timedOut=%v out:\n%s\nerr:\n%s", res.ExitCode, res.TimedOut, res.Stdout, res.Stderr)
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "HTTP_CODE=200") {
		t.Fatalf("expected HTTP_CODE=200 for in-scope example.com, got exit=%d out=%s err=%s", res.ExitCode, res.Stdout, res.Stderr)
	}

	t.Log("=== 2. Out-of-scope domain must be blocked by egress proxy ===")
	res2, err := b.Exec(ctx, orch.ExecRequest{
		Argv:      []string{"bash", "-c", "curl -s -m 15 https://www.baidu.com/ ; echo BAIDU_EXIT=$?"},
		Workdir:   "/workspace/" + leaf,
		TimeoutMS: 30000,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("out-of-scope output:\n%s\nerr:\n%s", res2.Stdout, res2.Stderr)
	if strings.Contains(res2.Stdout, "BAIDU_EXIT=0") {
		t.Fatalf("CRITICAL: out-of-scope baidu.com was reachable from sandbox! %s", res2.Stdout)
	}

	t.Log("=== 3. Landlock must block reading other dirs outside run leaf ===")
	// Prepare a sibling run leaf i102 and plant a canary file inside it.
	if err := workspace.PrepareTaskRun(wsRoot, auRoot, taskID, "i102"); err != nil {
		t.Fatal(err)
	}
	// Write canary via sandbox using a second Backend with leaf=i102? Since sibling leaf belongs to uid 0:10001 mode 02770,
	// a different task's leaf (taskID2) has different mount. Let's create a second task's leaf:
	otherTask := "spiketask02"
	_ = workspace.PrepareTaskRun(wsRoot, auRoot, otherTask, "i101")
	res3, err := b.Exec(ctx, orch.ExecRequest{
		Argv:      []string{"bash", "-c", "cat /etc/shadow 2>&1; echo SHADOW_RC=$?; ls /workspace/ ; ls /root 2>&1; echo LS_RC=$?"},
		Workdir:   "/workspace/" + leaf,
		TimeoutMS: 20000,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("landlock check output:\n%s\nerr:\n%s", res3.Stdout, res3.Stderr)
	if strings.Contains(res3.Stdout, "root:") && strings.Contains(res3.Stdout, ":0:") {
		t.Fatalf("CRITICAL: /etc/shadow was readable from sandbox!")
	}
}
