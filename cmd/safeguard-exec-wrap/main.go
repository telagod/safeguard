//go:build unix

// Command safeguard-exec-wrap serves three roles inside safeguard-worker containers:
//  1. `--init-v2`: runs as PID 1 inside the worker container, reaping all orphaned
//     children (including setsid/nohup/double-fork descendants) on SIGCHLD until
//     SIGTERM/SIGINT.
//  2. `--kill-uid <uid>`: executed as uid 10001 by safeguard-runner on Kill() (keeps --cap-drop ALL intact without CAP_KILL); checks /proc
//     directly (trusting zero agent-writable state), sends SIGTERM then SIGKILL to
//     every process owned by <uid> other than PID 1 and the killer itself, and
//     exits 0 only when verified zero matching processes remain.
//  3. `[--restrict-run-v3=<leaf> --cwd=<relative>] <timeout_ms> -- <argv...>`: executes argv directly (zero shell
//     interpolation) in its own process group, enforcing timeout_ms (SIGTERM ->
//     5s -> SIGKILL, exit 124).
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/telagod/safeguard/sandbox/leasepolicy"
)

func main() {
	os.Exit(run())
}

func run() int {
	if len(os.Args) == 2 && os.Args[1] == "--init-v2" {
		return runInit()
	}
	if len(os.Args) == 3 && os.Args[1] == "--kill-uid" {
		uid, err := strconv.Atoi(strings.TrimSpace(os.Args[2]))
		if err != nil || uid <= 0 {
			fmt.Fprintln(os.Stderr, "usage: safeguard-exec-wrap --kill-uid <uid>")
			return 2
		}
		return killUID(uid)
	}
	args := os.Args[1:]
	var leaf, sub string
	var restrict bool
	if len(args) > 0 {
		switch {
		case args[0] == "--shared-v2":
			args = args[1:]
		case strings.HasPrefix(args[0], "--restrict-run-v3="):
			if len(args) < 5 || !strings.HasPrefix(args[1], "--cwd=") {
				return 2
			}
			restrict = true
			leaf = strings.TrimPrefix(args[0], "--restrict-run-v3=")
			sub = strings.TrimPrefix(args[1], "--cwd=")
			args = args[2:]
		case strings.HasPrefix(args[0], "--restrict-run"):
			fmt.Fprintln(os.Stderr, "run isolation unavailable: unsupported worker protocol")
			return 125
		}
	}
	if len(args) < 3 || args[1] != "--" {
		fmt.Fprintln(os.Stderr, "usage: safeguard-exec-wrap [--shared-v2 | --restrict-run-v3=<leaf> --cwd=<relative>] <timeout_ms> -- <argv...>")
		return 2
	}
	// The runner resolves default timeouts before invoking the worker.
	// Never interpret a misplaced isolation flag as a default timeout.
	timeoutMS, err := strconv.Atoi(args[0])
	if err != nil || timeoutMS <= 0 || timeoutMS > leasepolicy.MaxTimeoutMS {
		fmt.Fprintln(os.Stderr, "invalid worker timeout")
		return 2
	}
	if restrict {
		if err := restrictRun("/workspace", leaf, sub, 0, 10001); err != nil {
			fmt.Fprintln(os.Stderr, "run isolation unavailable:", err)
			return 125
		}
	}
	argv := args[2:]

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 127
	}
	pgid := cmd.Process.Pid

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	timer := time.NewTimer(time.Duration(timeoutMS) * time.Millisecond)
	defer timer.Stop()

	select {
	case err := <-waitCh:
		code := exitCodeFrom(err)
		terminateOrphanGroup(pgid, 500*time.Millisecond)
		return code
	case <-timer.C:
		terminateGroup(pgid, waitCh, 5*time.Second)
		return 124
	case <-sigCh:
		terminateGroup(pgid, waitCh, 5*time.Second)
		return 143
	}
}

// terminateOrphanGroup terminates any lingering background processes left in pgid
// after the foreground command exits normally (zero overhead when none exist).
func terminateOrphanGroup(pgid int, grace time.Duration) {
	if pgid <= 0 {
		return
	}
	if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

// runInit runs as PID 1 inside the worker container, reaping any orphaned
// children via Wait4(-1, WNOHANG) so zombies never accumulate or block Kill().
func runInit() int {
	chldCh := make(chan os.Signal, 16)
	termCh := make(chan os.Signal, 2)
	signal.Notify(chldCh, syscall.SIGCHLD)
	signal.Notify(termCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(chldCh)
	defer signal.Stop(termCh)

	reap := func() {
		for {
			var ws syscall.WaitStatus
			pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
			if pid <= 0 || err != nil {
				break
			}
		}
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	// Bound detached descendants even if the runner and the container
	// management API both become unavailable. PID 1 exiting retires this
	// PID namespace. Production workers use a non-restarting container.
	lifetime := time.NewTimer(leasepolicy.ContainerLifetime)
	defer lifetime.Stop()
	for {
		select {
		case <-lifetime.C:
			return 124
		case <-chldCh:
			reap()
		case <-ticker.C:
			reap()
		case <-termCh:
			reap()
			return 0
		}
	}
}

func terminateGroup(pgid int, waitCh <-chan error, grace time.Duration) {
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	select {
	case <-waitCh:
		return
	case <-time.After(grace):
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		<-waitCh
	}
}

// killUID checks /proc directly (never reading any agent-writable state) and
// terminates every non-zombie process belonging to targetUID except PID 1 and
// os.Getpid(). Sends SIGTERM, polls up to 2s, then loops SIGKILL until verified
// zero matching processes remain (exits 1 if any survive).
func killUID(targetUID int) int {
	self := os.Getpid()
	selfPGID := syscall.Getpgrp()

	pids, err := findProcessesByUID("/proc", targetUID, self)
	if err != nil {
		return 1
	}
	if len(pids) == 0 {
		return 0
	}
	for _, pid := range pids {
		if pgid, err := syscall.Getpgid(pid); err == nil && pgid > 1 && pgid != selfPGID {
			_ = syscall.Kill(-pgid, syscall.SIGTERM)
		}
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}

	// Poll up to 2s so cooperative processes exit cleanly while hostile trap '' TERM
	// daemons still get SIGKILLed and verified dead well within the 5s SLA.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		remaining, err := findProcessesByUID("/proc", targetUID, self)
		if err != nil {
			return 1
		}
		if len(remaining) == 0 {
			return 0
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Escalate to SIGKILL in rounds to defeat fork/respawn loops.
	for round := 0; round < 20; round++ {
		rem, err := findProcessesByUID("/proc", targetUID, self)
		if err != nil {
			return 1
		}
		if len(rem) == 0 {
			return 0
		}
		for _, pid := range rem {
			if pgid, err := syscall.Getpgid(pid); err == nil && pgid > 1 && pgid != selfPGID {
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			}
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(30 * time.Millisecond)
	}

	rem, err := findProcessesByUID("/proc", targetUID, self)
	if err != nil {
		return 1
	}
	if len(rem) > 0 {
		fmt.Fprintf(os.Stderr, "kill-uid %d: surviving pids=%v\n", targetUID, rem)
		return 1
	}
	return 0
}

// findProcessesByUID returns all non-zombie PIDs (excluding PID 1 and excludePID)
// whose /proc/<pid>/status Uid line contains targetUID.
func findProcessesByUID(root string, targetUID, excludePID int) ([]int, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(root, "self", "status")); err != nil {
		return nil, err
	}
	var out []int
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 1 || pid == excludePID {
			continue
		}
		statRaw, err := os.ReadFile(filepath.Join(root, name, "stat"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s := string(statRaw)
		rparen := strings.LastIndexByte(s, ')')
		if rparen < 0 || rparen+2 >= len(s) {
			return nil, errors.New("invalid process state")
		}
		fields := strings.Fields(s[rparen+2:])
		if len(fields) == 0 {
			return nil, errors.New("missing process state")
		}
		if fields[0] == "Z" || fields[0] == "X" {
			continue
		}
		statusRaw, err := os.ReadFile(filepath.Join(root, name, "status"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found, matched := false, false
		for _, line := range strings.Split(string(statusRaw), "\n") {
			if strings.HasPrefix(line, "Uid:") {
				uids := strings.Fields(line[4:])
				if len(uids) != 4 {
					return nil, errors.New("invalid process identity")
				}
				found = true
				for _, uf := range uids {
					u, err := strconv.Atoi(uf)
					if err != nil {
						return nil, err
					}
					if u == targetUID {
						matched = true
						break
					}
				}
				break
			}
		}
		if !found {
			return nil, errors.New("missing process identity")
		}
		if matched {
			out = append(out, pid)
		}
	}
	return out, nil
}

func exitCodeFrom(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 1
}
