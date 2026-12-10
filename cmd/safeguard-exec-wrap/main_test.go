//go:build unix

package main

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestExecWrapNormalCommandFastAndClean(t *testing.T) {
	bin := t.TempDir() + "/safeguard-exec-wrap"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build safeguard-exec-wrap: %v\n%s", err, out)
	}

	start := time.Now()
	out, err := exec.Command(bin, "5000", "--", "sh", "-c", "echo ok").CombinedOutput()
	if err != nil {
		t.Fatalf("exec normal command failed: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("unexpected output %q, want %q", string(out), "ok")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("normal command took too long: %v", elapsed)
	}
}

func TestExecWrapTerminatesOrphanChildrenOnNormalExit(t *testing.T) {
	bin := t.TempDir() + "/safeguard-exec-wrap"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build safeguard-exec-wrap: %v\n%s", err, out)
	}

	out, err := exec.Command(bin, "5000", "--", "sh", "-c", "sleep 30 & echo $!").Output()
	if err != nil {
		t.Fatalf("exec with background child failed: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || pid <= 0 {
		t.Fatalf("expected child PID on stdout, got %q (err=%v)", string(out), err)
	}

	// Poll briefly in case PID 1 is asynchronously reaping the just-killed child.
	deadline := time.Now().Add(1 * time.Second)
	for {
		kerr := syscall.Kill(pid, 0)
		if errors.Is(kerr, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("orphan child pid %d survived normal exit of safeguard-exec-wrap (kill err=%v)", pid, kerr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
