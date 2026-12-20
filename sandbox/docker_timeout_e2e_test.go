package sandbox

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A real Engine is needed to prove the kernel kills a detached child, not just
// that the runner requests removal. The child writes a canary and performs no
// network activity. Build the worker/proxy images before opting in.
func TestDockerTimeoutRemovesDetachedChild(t *testing.T) {
	if os.Getenv("SAFEGUARD_SANDBOX_DOCKER_TEST") != "1" {
		t.Skip("requires live Docker and built sandbox images")
	}
	const id = "timeout"
	cfg := liveDockerConfig(t, id)
	d := startLiveDocker(t, cfg, id)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if res, err := d.exec(ctx, id, ExecRequest{Argv: []string{"/bin/sh", "-c", "exit 0"}, Workdir: "/workspace/main", TimeoutMS: 5000}); err != nil || res.ExitCode != 0 {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	worker, _, _ := d.ids(t, id)
	script := `import subprocess,sys,time
child="import time; f=open('/workspace/main/timeout-canary','ab',buffering=0); [(f.write(b'x'),time.sleep(.05)) for _ in range(200)]"
subprocess.Popen([sys.executable,'-c',child],start_new_session=True,stdin=subprocess.DEVNULL,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
time.sleep(10)`
	res, err := d.exec(ctx, id, ExecRequest{Argv: []string{"python3", "-c", script}, Workdir: "/workspace/main", TimeoutMS: 1000})
	if err != nil || !res.TimedOut {
		t.Fatalf("response=%+v error=%v", res, err)
	}
	requireLiveContainer(t, d.backend, worker, http.StatusNotFound)
	before, err := os.ReadFile(filepath.Join(cfg.WorkspaceRoot, id, "main", "timeout-canary"))
	if err != nil || len(before) == 0 {
		t.Fatalf("child never ran: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	after, err := os.ReadFile(filepath.Join(cfg.WorkspaceRoot, id, "main", "timeout-canary"))
	if err != nil || len(after) != len(before) {
		t.Fatalf("child continued after timeout: %v", err)
	}
}

// A command that exits 124 by itself must not be treated as the runner's
// timeout: the worker, and with it the task's background jobs, stays.
func TestDockerCommandExit124KeepsWorker(t *testing.T) {
	if os.Getenv("SAFEGUARD_SANDBOX_DOCKER_TEST") != "1" {
		t.Skip("requires live Docker and built sandbox images")
	}
	const id = "exit124"
	cfg := liveDockerConfig(t, id)
	d := startLiveDocker(t, cfg, id)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if res, err := d.exec(ctx, id, ExecRequest{Argv: []string{"/bin/sh", "-c", "exit 0"}, Workdir: "/workspace/main", TimeoutMS: 5000}); err != nil || res.ExitCode != 0 {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	worker, _, _ := d.ids(t, id)
	res, err := d.exec(ctx, id, ExecRequest{Argv: []string{"timeout", "1", "sleep", "5"}, Workdir: "/workspace/main", TimeoutMS: 30000})
	if err != nil || res.ExitCode != 124 || res.TimedOut {
		t.Fatalf("response=%+v error=%v", res, err)
	}
	requireLiveContainer(t, d.backend, worker, http.StatusOK)
}
