//go:build linux

package tools

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// ptyShellEnvVar is the environment variable that tags every process spawned
// by a particular persistent shell (inherited by all descendants). It lets the
// host sweep stray descendants that moved to their own process group/session.
const ptyShellEnvVar = "__KERNEL_BASH_SHELL_ID"

var ptyShellSeq atomic.Uint64

func nextPTYShellSeq() uint64 { return ptyShellSeq.Add(1) }

// supportsWaitNoReap reports whether waitNoReapExited can detect process
// exit without reaping it (so the pid stays reserved during cleanup).
func supportsWaitNoReap() bool { return true }

// waitNoReapExited reports whether pid has terminated without reaping it.
// On Linux this uses waitid(P_PID, ..., WEXITED|WNOHANG|WNOWAIT), which
// leaves the zombie in place so the pid/pgid cannot be recycled before the
// caller finishes process-group cleanup. If waitid fails unexpectedly it
// falls back to a non-reaping kill(0) liveness probe.
func waitNoReapExited(pid int) bool {
	if pid <= 0 {
		return true
	}
	var info unix.Siginfo
	err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
	if err == nil {
		// Siginfo.Code != 0 means the child is waitable (CLD_EXITED,
		// CLD_KILLED, CLD_DUMPED); with WNOWAIT it stays a zombie.
		return info.Code != 0
	}
	if err == unix.EINTR {
		return false
	}
	if err == unix.ECHILD {
		// Not our child or already reaped: treat as exited so callers do not
		// signal a potentially recycled pid.
		return true
	}
	return unix.Kill(pid, 0) == unix.ESRCH
}

// sweepSessionDescendants kills processes that were spawned by the shell
// identified by leaderPID/spawnSeq but may have left the shell's process
// group or session (e.g. interactive bash job control or setsid). It must be
// called while the leader pid is still unreaped so the pid cannot be reused.
func sweepSessionDescendants(leaderPID int, spawnSeq uint64, grace time.Duration) {
	if leaderPID <= 0 {
		return
	}
	deadline := time.Now().Add(grace)
	for {
		targets := sessionDescendants(leaderPID, spawnSeq)
		if len(targets) == 0 {
			return
		}
		for _, t := range targets {
			_ = unix.Kill(t, unix.SIGKILL)
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// sessionDescendants returns PIDs of processes that are in the same session
// as leaderPID, have leaderPID (or a marked process) as an ancestor, or carry
// the shell's unique environment marker.
func sessionDescendants(leaderPID int, spawnSeq uint64) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	type procInfo struct {
		pid, ppid, pgrp, sid int
	}
	var procs []procInfo
	for _, e := range entries {
		name := e.Name()
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 || pid == self {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", name, "stat"))
		if err != nil {
			continue
		}
		s := string(data)
		// Format: pid (comm) state ppid pgrp session ...
		closeParen := strings.LastIndexByte(s, ')')
		if closeParen < 0 || closeParen+2 >= len(s) {
			continue
		}
		fields := strings.Fields(s[closeParen+2:])
		if len(fields) < 4 {
			continue
		}
		ppid, _ := strconv.Atoi(fields[1])
		pgrp, _ := strconv.Atoi(fields[2])
		sid, _ := strconv.Atoi(fields[3])
		procs = append(procs, procInfo{pid: pid, ppid: ppid, pgrp: pgrp, sid: sid})
	}
	marked := map[int]bool{}
	for _, p := range procs {
		if p.pid == leaderPID {
			continue
		}
		if p.sid == leaderPID || p.pgrp == leaderPID {
			marked[p.pid] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for _, p := range procs {
			if marked[p.pid] || p.pid == leaderPID {
				continue
			}
			if marked[p.ppid] || p.ppid == leaderPID {
				marked[p.pid] = true
				changed = true
			}
		}
	}
	if spawnSeq != 0 {
		want := ptyShellEnvVar + "=" + strconv.FormatUint(spawnSeq, 10)
		for _, p := range procs {
			if p.pid == leaderPID || marked[p.pid] {
				continue
			}
			env, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(p.pid), "environ"))
			if err != nil {
				continue
			}
			for _, kv := range strings.Split(string(env), "\x00") {
				if kv == want {
					marked[p.pid] = true
					break
				}
			}
		}
	}
	out := make([]int, 0, len(marked))
	for pid := range marked {
		out = append(out, pid)
	}
	return out
}
